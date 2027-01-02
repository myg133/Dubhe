package ir

import (
	"log"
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
	sid   int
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
	sid, serr := strconv.Atoi(fields[3])
	if serr != nil {
		return procStat{}, false
	}
	return procStat{pid: pid, ppid: ppid, pgrp: pgrp, sid: sid, start: fields[19]}, true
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

type procGroupVerdict struct {
	members []procStat
	skipped int
	kill    bool
	reason  string
}

func callerGroupConflict(root int) (bool, string) {
	self := os.Getpid()
	selfStat, ok := readProcStat(self)
	if !ok {
		return true, "caller identity unavailable"
	}
	if root <= 1 || root == self || root == selfStat.pgrp || root == selfStat.sid {
		return true, "caller process group"
	}
	return false, ""
}

func verifyRootGroupLeader(root int, identity string, stats []procStat) string {
	for _, st := range stats {
		if st.pid != root {
			continue
		}
		if st.start != identity {
			return "root pid reused"
		}
		if st.pgrp != root || st.sid != root {
			return "root is not group leader"
		}
		return ""
	}
	return ""
}

func collectGroupMembers(root int, rootStart uint64, stats []procStat) ([]procStat, int) {
	self := os.Getpid()
	members := make([]procStat, 0)
	skipped := 0
	for _, st := range stats {
		if st.pid == self || st.pid == root {
			continue
		}
		if st.pgrp != root && st.sid != root {
			continue
		}
		start, err := strconv.ParseUint(st.start, 10, 64)
		if st.pgrp != root || st.sid != root || err != nil || start < rootStart {
			skipped++
			continue
		}
		members = append(members, st)
	}
	return members, skipped
}

func verifyProcGroup(root int, identity string, stats []procStat) procGroupVerdict {
	if identity == "" {
		return procGroupVerdict{reason: "missing identity"}
	}
	rootStart, perr := strconv.ParseUint(identity, 10, 64)
	if perr != nil || rootStart == 0 {
		return procGroupVerdict{reason: "invalid identity"}
	}
	if conflict, reason := callerGroupConflict(root); conflict {
		return procGroupVerdict{reason: reason}
	}
	if reason := verifyRootGroupLeader(root, identity, stats); reason != "" {
		return procGroupVerdict{reason: reason}
	}
	members, skipped := collectGroupMembers(root, rootStart, stats)
	return procGroupVerdict{members: members, skipped: skipped, kill: skipped == 0}
}

func procGroupMembers(root int, identity string, stats []procStat) []procStat {
	return verifyProcGroup(root, identity, stats).members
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
	verdict := verifyProcGroup(root, identity, stats)
	if verdict.kill {
		_ = syscall.Kill(-root, syscall.SIGKILL)
	} else if verdict.skipped > 0 {
		log.Printf("ir: process tree group kill skipped for pid %d: %d unverified members", root, verdict.skipped)
	} else {
		log.Printf("ir: process tree group kill skipped for pid %d: %s", root, verdict.reason)
	}
	targets := append(desc, verdict.members...)
	killProcessList(targets)
	if identity != "" {
		if cur, ok := readProcStat(root); ok && cur.start == identity && cur.pid != os.Getpid() {
			_ = syscall.Kill(root, syscall.SIGKILL)
		}
	}
	return nil
}
