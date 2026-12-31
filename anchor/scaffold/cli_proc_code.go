package scaffold

const generatedCLIProcWindowsGo = `package anchor

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

func cliInitProcessTracking() {}

func cliTestNewSessionCommand(exe string, args []string) *exec.Cmd {
	return exec.Command(exe, args...)
}

func cliApplyProcessAttrs(cmd *exec.Cmd, caps []uintptr) error {
	if len(caps) > 0 {
		return errors.New("capability_unsupported")
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= 0x00000200
	return nil
}

func cliProcessIdentity(p *os.Process) string {
	if p == nil {
		return ""
	}
	return strconv.Itoa(p.Pid)
}

func cliKillProcessTree(p *os.Process, identity string) error {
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

func cliSudoSupported() bool {
	return false
}

func cliCapsSupported() bool {
	return false
}

func sqlCredentialFileSecure(info os.FileInfo) bool {
	return true
}
`

const generatedCLIProcLinuxGo = `package anchor

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

func cliInitProcessTracking() {
	_, _, _ = syscall.RawSyscall6(syscall.SYS_PRCTL, 36, 1, 0, 0, 0, 0)
}

func cliTestNewSessionCommand(exe string, args []string) *exec.Cmd {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

func cliApplyProcessAttrs(cmd *exec.Cmd, caps []uintptr) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	if len(caps) > 0 {
		cmd.SysProcAttr.AmbientCaps = append([]uintptr(nil), caps...)
	}
	return nil
}

type cliProcStatEntry struct {
	pid   int
	ppid  int
	start string
}

func cliReadProcStat(pid int) (cliProcStatEntry, bool) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return cliProcStatEntry{}, false
	}
	s := string(raw)
	idx := strings.LastIndex(s, ")")
	if idx < 0 || idx+2 > len(s) {
		return cliProcStatEntry{}, false
	}
	fields := strings.Fields(s[idx+2:])
	if len(fields) < 20 {
		return cliProcStatEntry{}, false
	}
	ppid, perr := strconv.Atoi(fields[1])
	if perr != nil {
		return cliProcStatEntry{}, false
	}
	return cliProcStatEntry{pid: pid, ppid: ppid, start: fields[19]}, true
}

func cliProcessIdentity(p *os.Process) string {
	if p == nil {
		return ""
	}
	entry, ok := cliReadProcStat(p.Pid)
	if !ok {
		return ""
	}
	return entry.start
}

func cliLinuxAlive(pid int, identity string) bool {
	if identity == "" {
		return false
	}
	entry, ok := cliReadProcStat(pid)
	return ok && entry.start == identity
}

func cliLinuxDescendants(root int, rootStart string) []cliProcStatEntry {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	children := map[int][]cliProcStatEntry{}
	rootFound := false
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		pid, perr := strconv.Atoi(ent.Name())
		if perr != nil {
			continue
		}
		entry, ok := cliReadProcStat(pid)
		if !ok {
			continue
		}
		if pid == root && entry.start == rootStart {
			rootFound = true
		}
		children[entry.ppid] = append(children[entry.ppid], entry)
	}
	if !rootFound {
		return nil
	}
	out := []cliProcStatEntry{}
	queue := append([]cliProcStatEntry(nil), children[root]...)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		out = append(out, cur)
		queue = append(queue, children[cur.pid]...)
	}
	return out
}

func cliKillProcessTree(p *os.Process, identity string) error {
	if p == nil {
		return nil
	}
	if !cliLinuxAlive(p.Pid, identity) {
		return nil
	}
	desc := cliLinuxDescendants(p.Pid, identity)
	_ = syscall.Kill(-p.Pid, syscall.SIGKILL)
	for _, entry := range desc {
		if cur, ok := cliReadProcStat(entry.pid); ok && cur.start == entry.start {
			_ = syscall.Kill(entry.pid, syscall.SIGKILL)
		}
	}
	if cur, ok := cliReadProcStat(p.Pid); ok && cur.start == identity {
		_ = syscall.Kill(p.Pid, syscall.SIGKILL)
	}
	return nil
}

func cliSudoSupported() bool {
	return true
}

func cliCapsSupported() bool {
	return true
}

func sqlCredentialFileSecure(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	if int(stat.Uid) != os.Getuid() {
		return false
	}
	return info.Mode().Perm()&0o077 == 0
}
`

const generatedCLIProcDarwinGo = `package anchor

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func cliInitProcessTracking() {}

func cliTestNewSessionCommand(exe string, args []string) *exec.Cmd {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

func cliApplyProcessAttrs(cmd *exec.Cmd, caps []uintptr) error {
	if len(caps) > 0 {
		return errors.New("capability_unsupported")
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	return nil
}

func cliProcessIdentity(p *os.Process) string {
	return ""
}

func cliKillProcessTree(p *os.Process, identity string) error {
	if p == nil {
		return nil
	}
	if err := p.Signal(syscall.Signal(0)); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		return err
	}
	err := syscall.Kill(-p.Pid, syscall.SIGKILL)
	killErr := p.Kill()
	if err != nil && killErr != nil {
		return errors.New("kill_failed")
	}
	return nil
}

func cliSudoSupported() bool {
	return true
}

func cliCapsSupported() bool {
	return false
}

func sqlCredentialFileSecure(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	if int(stat.Uid) != os.Getuid() {
		return false
	}
	return info.Mode().Perm()&0o077 == 0
}
`
