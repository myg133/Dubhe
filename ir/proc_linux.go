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
	cmd.SysProcAttr.Setpgid = true
	return nil
}

type procStat struct {
	pid   int
	ppid  int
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
	return procStat{pid: pid, ppid: ppid, start: fields[19]}, true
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

func procDescendants(root int, rootStart string) []procStat {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	children := map[int][]procStat{}
	rootFound := false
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
		if pid == root && st.start == rootStart {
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

func killProcessTree(p *os.Process, identity string) error {
	if p == nil {
		return nil
	}
	if !procAlive(p.Pid, identity) {
		return nil
	}
	desc := procDescendants(p.Pid, identity)
	_ = syscall.Kill(-p.Pid, syscall.SIGKILL)
	for _, d := range desc {
		if cur, ok := readProcStat(d.pid); ok && cur.start == d.start {
			_ = syscall.Kill(d.pid, syscall.SIGKILL)
		}
	}
	if cur, ok := readProcStat(p.Pid); ok && cur.start == identity {
		_ = syscall.Kill(p.Pid, syscall.SIGKILL)
	}
	return nil
}
