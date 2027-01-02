package ir

import "syscall"

func testProcessAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

func testKillProcess(pid int) {
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
