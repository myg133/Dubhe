package ir

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"unsafe"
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

func snapshotProcesses() []syscall.ProcessEntry32 {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer syscall.CloseHandle(snap)
	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := syscall.Process32First(snap, &entry); err != nil {
		return nil
	}
	out := []syscall.ProcessEntry32{}
	for err == nil {
		out = append(out, entry)
		entry = syscall.ProcessEntry32{Size: uint32(unsafe.Sizeof(entry))}
		err = syscall.Process32Next(snap, &entry)
	}
	return out
}

func descendantPIDs(root uint32) []uint32 {
	entries := snapshotProcesses()
	children := map[uint32][]uint32{}
	for _, e := range entries {
		children[e.ParentProcessID] = append(children[e.ParentProcessID], e.ProcessID)
	}
	seen := map[uint32]bool{root: true}
	out := []uint32{root}
	queue := []uint32{root}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		for _, child := range children[pid] {
			if seen[child] {
				continue
			}
			seen[child] = true
			out = append(out, child)
			queue = append(queue, child)
		}
	}
	return out
}

func killPIDList(pids []uint32) {
	self := uint32(os.Getpid())
	for i := len(pids) - 1; i >= 0; i-- {
		if pids[i] == self {
			continue
		}
		proc, err := os.FindProcess(int(pids[i]))
		if err == nil {
			_ = proc.Kill()
		}
	}
}

func taskkillFallback(pid int) {
	sysRoot := os.Getenv("SystemRoot")
	if sysRoot == "" {
		sysRoot = "C:\\Windows"
	}
	taskkill := filepath.Join(sysRoot, "System32", "taskkill.exe")
	if info, err := os.Stat(taskkill); err != nil || info.IsDir() {
		return
	}
	kill := exec.Command(taskkill, "/PID", strconv.Itoa(pid), "/T", "/F")
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = kill.Run()
}

func killProcessTree(p *os.Process, identity string) error {
	if p == nil {
		return nil
	}
	pids := descendantPIDs(uint32(p.Pid))
	killPIDList(pids)
	taskkillFallback(p.Pid)
	_ = p.Kill()
	return nil
}
