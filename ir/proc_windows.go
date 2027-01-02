package ir

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

func applyProcessGroup(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= 0x00000200
	cmd.SysProcAttr.HideWindow = true
	return nil
}

func processIdentity(p *os.Process) string {
	if p == nil {
		return ""
	}
	return strconv.Itoa(p.Pid)
}

func killProcessTree(p *os.Process, identity string) error {
	if p == nil {
		return nil
	}
	sysRoot := os.Getenv("SystemRoot")
	if sysRoot == "" {
		sysRoot = "C:\\Windows"
	}
	taskkill := filepath.Join(sysRoot, "System32", "taskkill.exe")
	if info, err := os.Stat(taskkill); err != nil || info.IsDir() {
		_ = p.Kill()
		return nil
	}
	kill := exec.Command(taskkill, "/PID", strconv.Itoa(p.Pid), "/T", "/F")
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := kill.Run(); err != nil {
		_ = p.Kill()
	}
	return nil
}
