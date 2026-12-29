package selfanchor

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"agentos/core/certmonitor"
	"agentos/core/store"
)

func (a *Anchor) runReadTool(name string, args map[string]any) (any, error) {
	switch name {
	case ToolStatus:
		return a.toolStatus(), nil
	case ToolProcesses:
		return a.toolProcesses(), nil
	case ToolDisk:
		return a.toolDisk(), nil
	case ToolLogTail:
		return a.toolLogTail(args)
	default:
		return nil, fmt.Errorf("unknown_tool: %s", name)
	}
}

func (a *Anchor) toolStatus() map[string]any {
	nowMs := a.nowFn().UnixMilli()
	processes := a.toolProcesses()
	disk := a.toolDisk()
	certs := map[string]any{"configured": false, "ok": 0, "warning": 0, "critical": 0, "certs": []any{}}
	if a.certReport != nil {
		rep := a.certReport()
		list := []map[string]any{}
		ok, warn, crit := 0, 0, 0
		for _, c := range rep.Certs {
			list = append(list, map[string]any{"name": c.Name, "role": c.Role, "status": c.Status, "days_remaining": c.DaysRemaining})
			switch c.Status {
			case "ok":
				ok++
			case "warning":
				warn++
			default:
				crit++
			}
		}
		certs = map[string]any{"configured": true, "ok": ok, "warning": warn, "critical": crit, "certs": list}
	}
	sources := map[string]any{
		"process": a.sa.Sources.Process.IsEnabled(), "port": a.sa.Sources.Port.IsEnabled(),
		"disk": a.sa.Sources.Disk.IsEnabled(), "log": a.sa.Sources.Log.IsEnabled(),
		"cert": a.certReport != nil, "store": a.sa.Sources.Store.IsEnabled(),
	}
	return map[string]any{
		"type": "self.status", "touchpoint_id": a.sa.TouchpointID, "version": "r18-self-anchor",
		"pid": a.pid, "boot_id": a.bootID, "started_at_ms": a.startedAtMs, "uptime_ms": nowMs - a.startedAtMs,
		"connected_gateway": a.connID != "", "sensitivity": "S1",
		"components": map[string]any{
			"agentd":    map[string]any{"alive": true, "pid": a.pid, "boot_id": a.bootID},
			"processes": processes, "disk": disk, "certificates": certs,
			"store": map[string]any{"driver": a.cfg.Storage.Driver, "reachable": a.storeReachable(), "path_alias": "core.db"},
		},
		"sources": sources,
	}
}

func (a *Anchor) storeReachable() bool {
	if a.st == nil {
		return false
	}
	err := a.st.View(func(tx *store.Tx) error { return nil })
	return err == nil
}

func (a *Anchor) toolProcesses() map[string]any {
	list := []map[string]any{}
	for _, spec := range a.sa.Sources.Process.Processes {
		alive, pid := a.processProbe(spec.Name)
		role := spec.Role
		if role == "" {
			role = spec.Name
		}
		st := "unavailable"
		if alive {
			st = "alive"
		}
		list = append(list, map[string]any{"name": spec.Name, "role": role, "alive": alive, "pid": pid, "state": st, "started_at_ms": 0})
	}
	return map[string]any{"type": "self.processes", "processes": list, "count": len(list)}
}

func (a *Anchor) diskStats() map[string]any {
	nowMs := a.nowFn().UnixMilli()
	a.diskMu.Lock()
	if a.diskCache != nil && nowMs-a.diskAt >= 0 && nowMs-a.diskAt < 1500 {
		cp := a.diskCache
		a.diskMu.Unlock()
		return cp
	}
	a.diskMu.Unlock()
	dataDir := a.cfg.DataDir
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		abs = dataDir
	}
	total, free, derr := a.diskFreeFn(abs)
	out := map[string]any{"path_alias": "data_dir", "total_bytes": total, "free_bytes": free, "used_bytes": uint64(0), "used_pct": 0.0, "level": "ok", "error": ""}
	if total > free {
		used := total - free
		pct := float64(used) * 100 / float64(total)
		out["used_bytes"] = used
		out["used_pct"] = float64(int(pct*10+0.5)) / 10
		if pct >= a.sa.Sources.Disk.CriticalPct {
			out["level"] = "critical"
		} else if pct >= a.sa.Sources.Disk.WarnPct {
			out["level"] = "warn"
		}
	}
	if derr != nil {
		out["error"] = derr.Error()
	}
	a.diskMu.Lock()
	a.diskAt = nowMs
	a.diskCache = out
	a.diskMu.Unlock()
	return out
}

func (a *Anchor) toolDisk() map[string]any {
	d := a.diskStats()
	dataDir := a.cfg.DataDir
	dirBytes, dirErr := dirSize(dataDir)
	logBytes := int64(0)
	for _, lf := range a.sa.Sources.Log.LogFiles {
		if info, err := os.Stat(lf.Path); err == nil && !info.IsDir() {
			logBytes += info.Size()
		}
	}
	storeBytes := int64(0)
	if a.st != nil {
		if info, err := os.Stat(a.st.Path()); err == nil && !info.IsDir() {
			storeBytes = info.Size()
		}
	}
	out := map[string]any{
		"type": "self.disk", "volume": d, "var_dir_bytes": dirBytes,
		"logs_dir_bytes": logBytes, "store_bytes": storeBytes,
		"warn_pct": a.sa.Sources.Disk.WarnPct, "critical_pct": a.sa.Sources.Disk.CriticalPct,
	}
	if dirErr != nil {
		out["var_dir_error"] = dirErr.Error()
	}
	return out
}

var secretLinePattern = regexp.MustCompile(`(?i)(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|authorization)(\s*[:=]\s*|\s+)([^\s"',;]+)`)

var bearerLinePattern = regexp.MustCompile(`(?i)\b((?:authorization\s*[:=]\s*)?bearer)\s+[a-z0-9._~+/=-]{6,}`)

func redactLogLine(line string) string {
	line = bearerLinePattern.ReplaceAllString(line, "$1 [redacted]")
	return secretLinePattern.ReplaceAllString(line, "$1$2[redacted]")
}

func (a *Anchor) toolLogTail(args map[string]any) (any, error) {
	name, _ := args["name"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("invalid_params: name is required")
	}
	var target *configLogFile
	for i := range a.sa.Sources.Log.LogFiles {
		lf := a.sa.Sources.Log.LogFiles[i]
		if lf.Name == name {
			target = &configLogFile{Name: lf.Name, Path: lf.Path}
			break
		}
	}
	if target == nil {
		return nil, errors.New("invalid_params: log name not in whitelist")
	}
	lines := 50
	if v, ok := args["lines"].(float64); ok {
		lines = int(v)
	}
	if lines < 1 {
		lines = 1
	}
	if lines > 200 {
		lines = 200
	}
	maxBytes := int64(65536)
	if v, ok := args["max_bytes"].(float64); ok {
		maxBytes = int64(v)
	}
	if maxBytes < 1 {
		maxBytes = 1
	}
	if maxBytes > 65536 {
		maxBytes = 65536
	}
	lst, err := os.Lstat(target.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{"type": "self.log_tail", "name": name, "exists": false, "lines": []string{}, "truncated": false, "size_bytes": 0}, nil
		}
		return nil, fmt.Errorf("log_read_failed: %v", err)
	}
	if lst.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("log_path_rejected: symlink")
	}
	if !lst.Mode().IsRegular() {
		return nil, errors.New("log_path_rejected: not regular file")
	}
	f, err := os.Open(target.Path)
	if err != nil {
		return nil, fmt.Errorf("log_read_failed: %v", err)
	}
	defer f.Close()
	size := lst.Size()
	start := size - maxBytes
	truncated := false
	if start < 0 {
		start = 0
	}
	if start > 0 {
		truncated = true
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, fmt.Errorf("log_read_failed: %v", err)
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return nil, fmt.Errorf("log_read_failed: %v", err)
	}
	text := string(buf)
	parts := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if start > 0 && len(parts) > 0 {
		parts = parts[1:]
	}
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	outLines := make([]string, 0, len(parts))
	for _, line := range parts {
		if len(line) > 2048 {
			line = line[:2048]
			truncated = true
		}
		outLines = append(outLines, redactLogLine(line))
	}
	if size > maxBytes || len(text) > int(maxBytes) {
		truncated = true
	}
	return map[string]any{"type": "self.log_tail", "name": name, "exists": true, "lines": outLines, "truncated": truncated, "size_bytes": size}, nil
}

type configLogFile struct {
	Name string
	Path string
}

func dirSize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			total += info.Size()
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return total, err
	}
	return total, nil
}

func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func sortStrings(list []string) []string {
	out := append([]string(nil), list...)
	sort.Strings(out)
	return out
}

func certPriority(state string) string {
	switch state {
	case "critical", "expired", "unreadable":
		return "CRITICAL"
	default:
		return "HIGH"
	}
}

func certReportSummary(rep certmonitor.Report) map[string]any {
	out := map[string]any{"checked_at_ms": rep.CheckedAtMs, "warn_days": rep.WarnDays, "certs": len(rep.Certs)}
	return out
}
