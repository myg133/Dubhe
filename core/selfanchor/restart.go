package selfanchor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

type ProcessRestartPrimitive struct {
	ConfigPath string
}

func (p *ProcessRestartPrimitive) Available() (bool, string) {
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return false, "executable path unavailable"
	}
	base := strings.ToLower(filepath.Base(exe))
	if !strings.Contains(base, "agentd") {
		return false, "not running as managed agentd binary"
	}
	return true, ""
}

func (p *ProcessRestartPrimitive) Trigger(ctx context.Context, req RestartRequest) error {
	if req.Target != RestartTarget {
		return errors.New("unsupported restart target")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{"-restart-relay-parent", strconv.Itoa(os.Getpid())}
	args = append(args, os.Args[1:]...)
	cmd := exec.Command(exe, args...)
	if cwd, cerr := os.Getwd(); cerr == nil {
		cmd.Dir = cwd
	}
	cmd.Env = os.Environ()
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = nil
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}
