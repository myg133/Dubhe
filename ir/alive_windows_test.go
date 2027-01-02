package ir

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func systemTool(name string) string {
	sysRoot := os.Getenv("SystemRoot")
	if sysRoot == "" {
		sysRoot = "C:\\Windows"
	}
	return filepath.Join(sysRoot, "System32", name)
}

func testProcessAlive(pid int) bool {
	out, err := exec.Command(systemTool("tasklist.exe"), "/FI", "PID eq "+strconv.Itoa(pid), "/NH").Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), strconv.Itoa(pid))
}

func testKillProcess(pid int) {
	_ = exec.Command(systemTool("taskkill.exe"), "/PID", strconv.Itoa(pid), "/T", "/F").Run()
}
