package ir

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentos/tool"
	"gopkg.in/yaml.v3"
)

type outputBudget struct {
	mu        sync.Mutex
	remaining int
	truncated bool
}

func (b *outputBudget) take(p []byte) []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.remaining <= 0 {
		if len(p) > 0 {
			b.truncated = true
		}
		return nil
	}
	if len(p) > b.remaining {
		n := b.remaining
		b.remaining = 0
		b.truncated = true
		return p[:n]
	}
	b.remaining -= len(p)
	return p
}

func (b *outputBudget) isTruncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}

type limitedWriter struct {
	budget *outputBudget
	buf    *bytes.Buffer
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	part := w.budget.take(p)
	if len(part) > 0 {
		w.buf.Write(part)
	}
	return len(p), nil
}

func (c *cliExec) invoke(ctx context.Context, args map[string]any, resolve CredentialResolver) *tool.Result {
	if err := verifyExecutableHash(c.executable, c.sha256); err != nil {
		return failure("command_not_allowed", "executable hash mismatch")
	}
	argv, err := c.buildArgs(args)
	if err != nil {
		return resultFromError(err)
	}
	env, secrets, err := c.buildEnv(ctx, resolve)
	if err != nil {
		return resultFromError(err)
	}
	res, err := c.runProcess(ctx, argv, env)
	if err != nil {
		return resultFromError(err)
	}
	stdout := c.redactText(string(res.stdout), secrets)
	stderr := c.redactText(string(res.stderr), secrets)
	if res.exitCode != 0 {
		return failure("command_failed", "exit code "+strconv.Itoa(res.exitCode))
	}
	return c.formatOutput(stdout, stderr, res.truncated)
}

func (c *cliExec) formatOutput(stdout, stderr string, truncated bool) *tool.Result {
	outputType := c.tool.Output
	if outputType == "" {
		outputType = CliOutputText
	}
	switch outputType {
	case CliOutputJSON:
		if truncated {
			return failure("invalid_json_output", "json output truncated")
		}
		trimmed := strings.TrimSpace(stdout)
		if trimmed == "" {
			return failure("invalid_json_output", "stdout is empty")
		}
		var parsed any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			return failure("invalid_json_output", "stdout is not valid json")
		}
		return &tool.Result{
			Content:           []map[string]any{{"type": "text", "text": stdout}},
			StructuredContent: parsed,
		}
	case CliOutputYAML:
		if truncated {
			return failure("invalid_yaml_output", "yaml output truncated")
		}
		if strings.TrimSpace(stdout) == "" {
			return failure("invalid_yaml_output", "stdout is empty")
		}
		var parsed any
		if err := yaml.Unmarshal([]byte(stdout), &parsed); err != nil {
			return failure("invalid_yaml_output", "stdout is not valid yaml")
		}
		normalized, err := normalizeYAMLValue(parsed)
		if err != nil {
			return failure("invalid_yaml_output", "stdout is not valid yaml")
		}
		return &tool.Result{
			Content:           []map[string]any{{"type": "text", "text": stdout}},
			StructuredContent: normalized,
		}
	case CliOutputNone:
		return &tool.Result{
			Content:           []map[string]any{{"type": "text", "text": ""}},
			StructuredContent: map[string]any{"exit_code": 0, "truncated": truncated},
		}
	default:
		text := stdout
		if truncated {
			text += "\n[truncated]"
		}
		return &tool.Result{
			Content: []map[string]any{{"type": "text", "text": text}},
			StructuredContent: map[string]any{
				"exit_code": 0, "stdout": stdout, "stderr": stderr, "truncated": truncated,
			},
		}
	}
}

func normalizeYAMLValue(v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *cliExec) buildEnv(ctx context.Context, resolve CredentialResolver) ([]string, []string, error) {
	envMap := map[string]string{}
	for _, name := range c.envAllowlist {
		if val, ok := os.LookupEnv(name); ok {
			envMap[name] = val
		}
	}
	var secrets []string
	if c.credentialEnv != nil {
		if resolve == nil {
			return nil, nil, fail("credential_missing", "credential provider not configured")
		}
		val, err := resolve(ctx, c.credentialEnv.Connection, c.credentialEnv.Name)
		if err != nil || strings.TrimSpace(val) == "" {
			return nil, nil, fail("credential_missing", "credential unavailable")
		}
		envMap[c.credentialEnv.Env] = val
		secrets = append(secrets, val)
	}
	names := make([]string, 0, len(envMap))
	for name := range envMap {
		names = append(names, name)
	}
	sort.Strings(names)
	env := make([]string, 0, len(names))
	for _, name := range names {
		env = append(env, name+"="+envMap[name])
	}
	return env, secrets, nil
}

type positionalArg struct {
	pos int
	val string
}

func (c *cliExec) buildArgs(args map[string]any) ([]string, error) {
	argv := append([]string{c.executable}, c.tool.Subcommand...)
	positional := []positionalArg{}
	for i := range c.tool.Args {
		arg := &c.tool.Args[i]
		val, present := args[arg.Name]
		if !present || val == nil {
			if arg.Required {
				return nil, fail("invalid_params", "missing required argument %q", arg.Name)
			}
			continue
		}
		if arg.Flag != "" {
			tokens, err := buildFlagTokens(arg.Flag, val, argType(arg), arg.Repeatable)
			if err != nil {
				return nil, err
			}
			argv = append(argv, tokens...)
			continue
		}
		p, err := positionalToken(arg, val)
		if err != nil {
			return nil, err
		}
		positional = append(positional, p)
	}
	argv = appendPositionals(argv, positional)
	if len(argv) > 256 {
		return nil, fail("invalid_params", "argument count exceeds limit")
	}
	return argv, nil
}

func positionalToken(arg *CliArg, val any) (positionalArg, error) {
	if arg.Position == nil {
		return positionalArg{}, nil
	}
	if _, ok := val.([]any); ok {
		return positionalArg{}, fail("invalid_params", "positional argument %q cannot be an array", arg.Name)
	}
	tok, err := valueToken(val, argType(arg))
	if err != nil {
		return positionalArg{}, err
	}
	return positionalArg{pos: *arg.Position, val: tok}, nil
}

func appendPositionals(argv []string, positional []positionalArg) []string {
	sort.SliceStable(positional, func(i, j int) bool { return positional[i].pos < positional[j].pos })
	for _, p := range positional {
		argv = append(argv, p.val)
	}
	return argv
}

func argType(arg *CliArg) string {
	if len(arg.Schema.JSONSchema) > 0 {
		var m map[string]any
		if err := json.Unmarshal(arg.Schema.JSONSchema, &m); err == nil {
			if s, ok := m["type"].(string); ok && s != "" {
				return s
			}
		}
	}
	return schemaTypeToMCP(arg.Schema.Name)
}

func buildFlagTokens(flag string, val any, typ string, repeatable bool) ([]string, error) {
	if arr, ok := val.([]any); ok {
		if !repeatable {
			return nil, fail("invalid_params", "array argument requires repeatable flag")
		}
		out := []string{}
		for _, item := range arr {
			tokens, err := oneFlagTokens(flag, item, typ)
			if err != nil {
				return nil, err
			}
			out = append(out, tokens...)
		}
		return out, nil
	}
	return oneFlagTokens(flag, val, typ)
}

func oneFlagTokens(flag string, val any, typ string) ([]string, error) {
	if b, ok := val.(bool); ok {
		if b {
			return []string{flag}, nil
		}
		return nil, nil
	}
	tok, err := valueToken(val, typ)
	if err != nil {
		return nil, err
	}
	return []string{flag, tok}, nil
}

func valueToken(val any, typ string) (string, error) {
	s, err := scalarString(val)
	if err != nil {
		return "", fail("invalid_params", "argument must be scalar")
	}
	if len(s) > 4096 || strings.ContainsAny(s, "\x00\r\n") {
		return "", fail("invalid_params", "argument contains control characters")
	}
	if strings.HasPrefix(s, "-") {
		if typ != "integer" && typ != "number" {
			return "", fail("invalid_params", "argument value must not start with -")
		}
		if _, perr := strconv.ParseFloat(s, 64); perr != nil {
			return "", fail("invalid_params", "argument value must not start with -")
		}
	}
	return s, nil
}

func (c *cliExec) redactText(text string, secrets []string) string {
	for _, re := range c.redact {
		text = re.ReplaceAllString(text, "[REDACTED]")
	}
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[REDACTED]")
		}
	}
	return text
}

type procResult struct {
	stdout    []byte
	stderr    []byte
	exitCode  int
	truncated bool
}

func (c *cliExec) runProcess(ctx context.Context, argv []string, env []string) (procResult, error) {
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(c.timeoutMs)*time.Millisecond)
	defer cancel()
	budget := &outputBudget{remaining: c.maxOutput}
	stdoutBuf := &bytes.Buffer{}
	stderrBuf := &bytes.Buffer{}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = c.cwd
	cmd.Env = env
	cmd.Stdout = &limitedWriter{budget: budget, buf: stdoutBuf}
	cmd.Stderr = &limitedWriter{budget: budget, buf: stderrBuf}
	cmd.WaitDelay = 2 * time.Second
	if err := applyProcessGroup(cmd); err != nil {
		return procResult{}, fail("ir_error", "exec setup failed")
	}
	if err := cmd.Start(); err != nil {
		return procResult{}, fail("command_not_allowed", "exec failed")
	}
	identity := processIdentity(cmd.Process)
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	waitErr, timedOut := waitWithTimeout(runCtx, cmd, identity, waitCh)
	if timedOut {
		return procResult{}, fail("tool_timeout", "command timed out")
	}
	return collectProcessResult(waitErr, stdoutBuf.Bytes(), stderrBuf.Bytes(), budget.isTruncated())
}

func waitWithTimeout(ctx context.Context, cmd *exec.Cmd, identity string, waitCh <-chan error) (error, bool) {
	select {
	case err := <-waitCh:
		if ctx.Err() != nil {
			return err, true
		}
		return err, false
	case <-ctx.Done():
		_ = killProcessTree(cmd.Process, identity)
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case err := <-waitCh:
			return err, true
		case <-timer.C:
			_ = killProcessTree(cmd.Process, identity)
			return errors.New("process_killed"), true
		}
	}
}

func collectProcessResult(waitErr error, stdout, stderr []byte, truncated bool) (procResult, error) {
	res := procResult{stdout: stdout, stderr: stderr, truncated: truncated}
	if waitErr == nil {
		return res, nil
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		res.exitCode = exitErr.ExitCode()
		return res, nil
	}
	return procResult{}, fail("ir_error", "exec failed")
}
