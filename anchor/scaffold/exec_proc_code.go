package scaffold

const generatedExecProcessGo = `package anchor

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"time"
)

type cliOutputBudget struct {
	mu        sync.Mutex
	remaining int
	exceeded  bool
	cancel    context.CancelFunc
}

func (b *cliOutputBudget) consume(p []byte) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.remaining <= 0 {
		b.exceeded = true
		if b.cancel != nil {
			b.cancel()
		}
		return 0
	}
	if len(p) > b.remaining {
		n := b.remaining
		b.remaining = 0
		b.exceeded = true
		if b.cancel != nil {
			b.cancel()
		}
		return n
	}
	b.remaining -= len(p)
	return len(p)
}

func (b *cliOutputBudget) isExceeded() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.exceeded
}

type cliStreamWriter struct {
	budget *cliOutputBudget
	buf    *bytes.Buffer
}

func (w *cliStreamWriter) Write(p []byte) (int, error) {
	n := w.budget.consume(p)
	if n > 0 {
		w.buf.Write(p[:n])
	}
	return len(p), nil
}

func cliFilteredEnv(names []string) []string {
	env := make([]string, 0, len(names))
	for _, name := range names {
		if val, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+val)
		}
	}
	return env
}

type execProcessSpec struct {
	Path      string
	Args      []string
	Dir       string
	Env       []string
	Stdin     []byte
	TimeoutMs int
	MaxOutput int
	Caps      []uintptr
}

type execProcessResult struct {
	Stdout    []byte
	Stderr    []byte
	ElapsedMs int64
	ExitCode  int
}

func execRunProcess(spec execProcessSpec) (execProcessResult, string) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(spec.TimeoutMs)*time.Millisecond)
	defer cancel()
	budget := &cliOutputBudget{remaining: spec.MaxOutput, cancel: cancel}
	stdoutBuf := &bytes.Buffer{}
	stderrBuf := &bytes.Buffer{}
	proc := exec.Command(spec.Path, spec.Args...)
	proc.Dir = spec.Dir
	if spec.Env != nil {
		proc.Env = spec.Env
	}
	if spec.Stdin != nil {
		proc.Stdin = bytes.NewReader(spec.Stdin)
	}
	proc.Stdout = &cliStreamWriter{budget: budget, buf: stdoutBuf}
	proc.Stderr = &cliStreamWriter{budget: budget, buf: stderrBuf}
	proc.WaitDelay = 2 * time.Second
	if err := cliApplyProcessAttrs(proc, spec.Caps); err != nil {
		return execProcessResult{}, "exec_failed"
	}
	if err := proc.Start(); err != nil {
		return execProcessResult{}, "exec_failed"
	}
	identity := cliProcessIdentity(proc.Process)
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- proc.Wait()
	}()
	var runErr error
	select {
	case runErr = <-waitCh:
	case <-ctx.Done():
		select {
		case runErr = <-waitCh:
		default:
			_ = cliKillProcessTree(proc.Process, identity)
			timer := time.NewTimer(5 * time.Second)
			select {
			case runErr = <-waitCh:
				timer.Stop()
			case <-timer.C:
				_ = cliKillProcessTree(proc.Process, identity)
				runErr = errors.New("process_killed")
			}
		}
	}
	res := execProcessResult{Stdout: stdoutBuf.Bytes(), Stderr: stderrBuf.Bytes(), ElapsedMs: time.Since(start).Milliseconds()}
	if budget.isExceeded() {
		return res, "output_limit"
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return res, "timeout"
	}
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			return res, "exit_nonzero"
		}
		return res, "exec_failed"
	}
	return res, ""
}
`
