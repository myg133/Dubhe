package ir

import (
	"log"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"unsafe"
)

const (
	processQueryLimitedInformation = 0x1000
	processTerminate               = 0x0001
)

func applyProcessGroup(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= 0x00000200
	cmd.SysProcAttr.HideWindow = true
	return nil
}

func creationTimeFromHandle(h syscall.Handle) (uint64, bool) {
	var creation, exit, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return 0, false
	}
	value := uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime)
	if value == 0 {
		return 0, false
	}
	return value, true
}

func processCreationTime(pid uint32) (uint64, bool) {
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, pid)
	if err != nil {
		return 0, false
	}
	defer syscall.CloseHandle(h)
	return creationTimeFromHandle(h)
}

func processIdentity(p *os.Process) string {
	if p == nil {
		return ""
	}
	created, ok := processCreationTime(uint32(p.Pid))
	if !ok {
		return ""
	}
	return strconv.FormatUint(created, 10)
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

func terminateVerifiedProcess(pid uint32, rootCreation uint64) bool {
	h, err := syscall.OpenProcess(processQueryLimitedInformation|processTerminate, false, pid)
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	created, ok := creationTimeFromHandle(h)
	if !ok || created < rootCreation {
		return false
	}
	return syscall.TerminateProcess(h, 1) == nil
}

func processTreeChildren(entries []syscall.ProcessEntry32, root uint32) (map[uint32][]uint32, bool) {
	children := map[uint32][]uint32{}
	rootPresent := false
	for _, e := range entries {
		children[e.ParentProcessID] = append(children[e.ParentProcessID], e.ProcessID)
		if e.ProcessID == root {
			rootPresent = true
		}
	}
	return children, rootPresent
}

func killVerifiedDescendants(root uint32, rootCreation uint64, children map[uint32][]uint32) {
	type procNode struct {
		pid      uint32
		creation uint64
	}
	self := uint32(os.Getpid())
	queue := []procNode{{pid: root, creation: rootCreation}}
	seen := map[uint32]bool{root: true, self: true}
	order := []uint32{}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, child := range children[cur.pid] {
			if seen[child] {
				continue
			}
			created, ok := processCreationTime(child)
			if !ok || created < cur.creation {
				log.Printf("ir: process tree child %d skipped: identity not verifiable", child)
				continue
			}
			seen[child] = true
			order = append(order, child)
			queue = append(queue, procNode{pid: child, creation: created})
		}
	}
	for i := len(order) - 1; i >= 0; i-- {
		if !terminateVerifiedProcess(order[i], rootCreation) {
			log.Printf("ir: process tree child %d could not be terminated", order[i])
		}
	}
}

func killProcessTree(p *os.Process, identity string) error {
	if p == nil {
		return nil
	}
	root := uint32(p.Pid)
	rootCreation, perr := strconv.ParseUint(identity, 10, 64)
	if perr != nil || rootCreation == 0 {
		log.Printf("ir: process tree kill for pid %d skipped descendants: missing or invalid identity", root)
		_ = p.Kill()
		return nil
	}
	children, rootPresent := processTreeChildren(snapshotProcesses(), root)
	if rootPresent {
		created, ok := processCreationTime(root)
		if !ok || created != rootCreation {
			log.Printf("ir: process tree kill for pid %d skipped: root pid reused", root)
			_ = p.Kill()
			return nil
		}
	}
	killVerifiedDescendants(root, rootCreation, children)
	_ = p.Kill()
	return nil
}
