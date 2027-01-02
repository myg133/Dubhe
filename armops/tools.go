package armops

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Runtime struct {
	FS          FS
	CollectDisk func(mount string) (DiskStatus, error)
	Now         func() time.Time
	Logs        []LogSpec
	Units       []UnitSpec
}

func (r Runtime) fs() FS {
	if r.FS == nil {
		return OSFS{}
	}
	return r.FS
}

func (r Runtime) nowTime() time.Time {
	if r.Now == nil {
		return time.Now()
	}
	return r.Now()
}

func (r Runtime) disk(mount string) (DiskStatus, error) {
	if r.CollectDisk == nil {
		return DiskStatus{}, errors.New("disk collector unavailable")
	}
	return r.CollectDisk(mount)
}

func (r Runtime) logSpecs() []LogSpec {
	if r.Logs == nil {
		return LogWhitelist
	}
	return r.Logs
}

func (r Runtime) unitSpecs() []UnitSpec {
	if r.Units == nil {
		return UnitWhitelist
	}
	return r.Units
}

func (r Runtime) Invoke(toolName string, args map[string]any) (map[string]any, error) {
	if args == nil {
		args = map[string]any{}
	}
	switch toolName {
	case "armops.host_status":
		return r.hostStatus(args)
	case "armops.mem_disk_status":
		return r.memDiskStatus(args)
	case "armops.proc_list":
		return r.procList(args)
	case "armops.service_status":
		return r.serviceStatus(args)
	case "armops.log_tail":
		return r.logTail(args)
	case "armops.power_net_status":
		return r.powerNetStatus(args)
	default:
		return nil, fmt.Errorf("unknown tool: %s", toolName)
	}
}

func armArgString(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func armArgInt64(m map[string]any, key string) (int64, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case string:
		i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i, err == nil
	}
	return 0, false
}

func armCapLimit(args map[string]any, key string, def, max int) int {
	limit := def
	if n, ok := armArgInt64(args, key); ok && n > 0 {
		limit = int(n)
	}
	if limit > max {
		limit = max
	}
	return limit
}

func armRejectUnknown(args map[string]any, allowed ...string) error {
	if len(args) == 0 {
		return nil
	}
	allowedSet := map[string]bool{}
	for _, k := range allowed {
		allowedSet[k] = true
	}
	for k := range args {
		if !allowedSet[k] {
			return fmt.Errorf("invalid_params: unknown argument %q", k)
		}
	}
	return nil
}

func (r Runtime) hostStatus(args map[string]any) (map[string]any, error) {
	if err := armRejectUnknown(args); err != nil {
		return nil, err
	}
	fs := r.fs()
	mem, _ := ReadMemStatus(fs)
	load, _ := ReadLoadAvg(fs)
	procs := CollectProcs(fs, ProcRoot)
	return map[string]any{
		"load": load, "uptime_sec": ReadUptimeSec(fs), "cpu_count": ReadCPUs(fs),
		"proc_count": len(procs), "memory": mem,
	}, nil
}

func (r Runtime) memDiskStatus(args map[string]any) (map[string]any, error) {
	if err := armRejectUnknown(args, "top"); err != nil {
		return nil, err
	}
	top := armCapLimit(args, "top", DefaultTopProcesses, MaxTopProcessLimit)
	fs := r.fs()
	mem, _ := ReadMemStatus(fs)
	disk, derr := r.disk("/")
	procs := CollectProcs(fs, ProcRoot)
	out := map[string]any{
		"memory": mem, "top_processes": TopProcs(procs, top),
		"top_limit": top, "proc_count": len(procs),
	}
	if derr != nil {
		out["disk_error"] = derr.Error()
	} else {
		out["disk"] = disk
	}
	return out, nil
}

func (r Runtime) procList(args map[string]any) (map[string]any, error) {
	if err := armRejectUnknown(args, "limit", "sort"); err != nil {
		return nil, err
	}
	limit := armCapLimit(args, "limit", DefaultProcListLimit, MaxProcListLimit)
	sortBy := armArgString(args, "sort")
	if sortBy == "" {
		sortBy = "rss"
	}
	if sortBy != "rss" && sortBy != "pid" {
		return nil, fmt.Errorf("invalid_params: sort must be rss or pid")
	}
	procs := CollectProcs(r.fs(), ProcRoot)
	sorted := SortProcs(procs, sortBy)
	total := len(sorted)
	if len(sorted) > limit {
		sorted = sorted[:limit]
	}
	return map[string]any{
		"total": total, "count": len(sorted), "truncated": total > len(sorted),
		"limit": limit, "sort": sortBy, "processes": sorted,
	}, nil
}

func (r Runtime) serviceStatus(args map[string]any) (map[string]any, error) {
	if err := armRejectUnknown(args, "name"); err != nil {
		return nil, err
	}
	name := armArgString(args, "name")
	procs := CollectProcs(r.fs(), ProcRoot)
	units, err := CollectServiceStatusWithSpecs(r.fs(), procs, r.unitSpecs(), name)
	if err != nil {
		return nil, err
	}
	return map[string]any{"count": len(units), "units": units, "source": "proc-comm+init.d"}, nil
}

func (r Runtime) logTail(args map[string]any) (map[string]any, error) {
	if err := armRejectUnknown(args, "name", "lines"); err != nil {
		return nil, err
	}
	name := armArgString(args, "name")
	if name == "" {
		return nil, fmt.Errorf("invalid_params: name is required")
	}
	lines := armCapLimit(args, "lines", DefaultLogLines, MaxLogLines)
	res, err := ReadLogTailWithSpecs(r.fs(), r.logSpecs(), name, lines)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"name": res.Name, "path": res.Path, "size_bytes": res.SizeBytes,
		"count": res.Count, "total_lines": res.TotalInFile, "truncated": res.Truncated,
		"redacted_lines": res.Redacted, "lines": res.Lines,
	}, nil
}

func (r Runtime) powerNetStatus(args map[string]any) (map[string]any, error) {
	if err := armRejectUnknown(args); err != nil {
		return nil, err
	}
	fs := r.fs()
	return map[string]any{
		"battery": CollectBattery(fs, SysRoot),
		"power":   CollectPowerState(fs, SysRoot),
		"net":     CollectNetState(fs, SysRoot, NetDevPath),
		"ts_ms":   r.nowTime().UnixMilli(),
	}, nil
}

func ResolveLogSpecs(allowed []string) ([]LogSpec, error) {
	if allowed == nil {
		return append([]LogSpec(nil), LogWhitelist...), nil
	}
	if len(allowed) == 0 {
		return nil, errors.New("allowed_logs whitelist must not be empty")
	}
	byPath := map[string]LogSpec{}
	for _, spec := range LogWhitelist {
		byPath[spec.Path] = spec
	}
	out := make([]LogSpec, 0, len(allowed))
	seen := map[string]bool{}
	for _, p := range allowed {
		spec, ok := byPath[p]
		if !ok {
			return nil, fmt.Errorf("unknown log path %s", p)
		}
		if seen[p] {
			return nil, fmt.Errorf("duplicate log path %s", p)
		}
		seen[p] = true
		out = append(out, spec)
	}
	return out, nil
}

func ResolveUnitSpecs(allowed []string) ([]UnitSpec, error) {
	if allowed == nil {
		return append([]UnitSpec(nil), UnitWhitelist...), nil
	}
	if len(allowed) == 0 {
		return nil, errors.New("allowed_services whitelist must not be empty")
	}
	byName := map[string]UnitSpec{}
	for _, spec := range UnitWhitelist {
		byName[spec.Name] = spec
	}
	out := make([]UnitSpec, 0, len(allowed))
	seen := map[string]bool{}
	for _, name := range allowed {
		spec, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("unknown service %s", name)
		}
		if seen[name] {
			return nil, fmt.Errorf("duplicate service %s", name)
		}
		seen[name] = true
		out = append(out, spec)
	}
	return out, nil
}
