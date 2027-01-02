package ir

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

func applyProcessGroup(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
	return nil
}

type procStat struct {
	pid   int
	ppid  int
	pgrp  int
	start string
}

func readProcStat(pid int) (procStat, bool) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return procStat{}, false
	}
	s := string(raw)
	idx := strings.LastIndex(s, ")")
	if idx < 0 || idx+2 > len(s) {
		return procStat{}, false
	}
	fields := strings.Fields(s[idx+2:])
	if len(fields) < 20 {
		return procStat{}, false
	}
	ppid, perr := strconv.Atoi(fields[1])
	if perr != nil {
		return procStat{}, false
	}
	pgrp, grerr := strconv.Atoi(fields[2])
	if grerr != nil {
		return procStat{}, false
	}
	return procStat{pid: pid, ppid: ppid, pgrp: pgrp, start: fields[19]}, true
}

func processIdentity(p *os.Process) string {
	if p == nil {
		return ""
	}
	st, ok := readProcStat(p.Pid)
	if !ok {
		return ""
	}
	return st.start
}

func procAlive(pid int, identity string) bool {
	if identity == "" {
		return false
	}
	st, ok := readProcStat(pid)
	return ok && st.start == identity
}

func scanProcStats() []procStat {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	out := make([]procStat, 0, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		pid, perr := strconv.Atoi(ent.Name())
		if perr != nil {
			continue
		}
		st, ok := readProcStat(pid)
		if !ok {
			continue
		}
		out = append(out, st)
	}
	return out
}

func procDescendants(root int, rootStart string, stats []procStat) []procStat {
	children := map[int][]procStat{}
	rootFound := false
	for _, st := range stats {
		if st.pid == root && st.start == rootStart {
			rootFound = true
		}
		children[st.ppid] = append(children[st.ppid], st)
	}
	if !rootFound {
		return nil
	}
	out := []procStat{}
	queue := append([]procStat(nil), children[root]...)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		out = append(out, cur)
		queue = append(queue, children[cur.pid]...)
	}
	return out
}

func procGroupMembers(root int, identity string, stats []procStat) []procStat {
	out := []procStat{}
	for _, st := range stats {
		if st.pgrp != root {
			continue
		}
		if st.pid == root && identity != "" && st.start != identity {
			continue
		}
		out = append(out, st)
	}
	return out
}

func killProcessList(stats []procStat) {
	seen := map[int]bool{}
	self := os.Getpid()
	for _, st := range stats {
		if st.pid == self || seen[st.pid] {
			continue
		}
		seen[st.pid] = true
		if cur, ok := readProcStat(st.pid); ok && cur.start == st.start {
			_ = syscall.Kill(st.pid, syscall.SIGKILL)
		}
	}
}

func killProcessTree(p *os.Process, identity string) error {
	if p == nil {
		return nil
	}
	root := p.Pid
	stats := scanProcStats()
	desc := procDescendants(root, identity, stats)
	group := procGroupMembers(root, identity, stats)
	_ = syscall.Kill(-root, syscall.SIGKILL)
	targets := append(desc, group...)
	killProcessList(targets)
	if identity != "" {
		if cur, ok := readProcStat(root); ok && cur.start == identity {
			_ = syscall.Kill(root, syscall.SIGKILL)
		}
	}
	return nil
}
