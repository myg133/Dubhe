package osops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

type File interface {
	io.ReaderAt
	io.Closer
	Stat() (os.FileInfo, error)
}

type FS interface {
	Open(name string) (File, error)
	ReadFile(name string) ([]byte, error)
	ReadDir(name string) ([]os.DirEntry, error)
	Lstat(name string) (os.FileInfo, error)
}

type OSFS struct{}

func (OSFS) Open(name string) (File, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (OSFS) ReadFile(name string) ([]byte, error)       { return os.ReadFile(name) }
func (OSFS) ReadDir(name string) ([]os.DirEntry, error) { return os.ReadDir(name) }
func (OSFS) Lstat(name string) (os.FileInfo, error)     { return os.Lstat(name) }

type FSStat struct {
	Bsize  int64
	Blocks uint64
	Bfree  uint64
	Bavail uint64
}

type StatFSFunc func(path string) (FSStat, error)

type JournalQuery struct {
	Unit        string
	Units       []string
	SinceMs     int64
	UntilMs     int64
	Limit       int
	AfterCursor string
}

type UnitDetail struct {
	Unit                   string
	IsActive               string
	LoadState              string
	ActiveState            string
	SubState               string
	UnitFileState          string
	NRestarts              string
	MainPID                string
	ActiveEnterTimestamp   string
	InactiveEnterTimestamp string
	StatusLine             string
}

type MemoryInfo struct {
	TotalKiB     int64
	UsedKiB      int64
	FreeKiB      int64
	SharedKiB    int64
	BuffCacheKiB int64
	AvailableKiB int64
	SwapTotalKiB int64
	SwapUsedKiB  int64
	SwapFreeKiB  int64
}

func (m MemoryInfo) FreeMap() map[string]string {
	return map[string]string{
		"total_kib":      strconv.FormatInt(m.TotalKiB, 10),
		"used_kib":       strconv.FormatInt(m.UsedKiB, 10),
		"free_kib":       strconv.FormatInt(m.FreeKiB, 10),
		"shared_kib":     strconv.FormatInt(m.SharedKiB, 10),
		"buff_cache_kib": strconv.FormatInt(m.BuffCacheKiB, 10),
		"available_kib":  strconv.FormatInt(m.AvailableKiB, 10),
		"swap_total_kib": strconv.FormatInt(m.SwapTotalKiB, 10),
		"swap_used_kib":  strconv.FormatInt(m.SwapUsedKiB, 10),
		"swap_free_kib":  strconv.FormatInt(m.SwapFreeKiB, 10),
	}
}

func (m MemoryInfo) SummaryMap() map[string]any {
	return map[string]any{
		"total_kib":      m.TotalKiB,
		"available_kib":  m.AvailableKiB,
		"used_kib":       m.UsedKiB,
		"free_kib":       m.FreeKiB,
		"buff_cache_kib": m.BuffCacheKiB,
		"shared_kib":     m.SharedKiB,
		"used_pct":       UsedPct(m.TotalKiB, m.AvailableKiB),
		"available_pct":  PercentOf(m.AvailableKiB, m.TotalKiB),
		"swap_total_kib": m.SwapTotalKiB,
		"swap_used_kib":  m.SwapUsedKiB,
		"swap_free_kib":  m.SwapFreeKiB,
		"swap_used_pct":  PercentOf(m.SwapUsedKiB, m.SwapTotalKiB),
	}
}

func MemoryInfoFromFreeMap(raw map[string]string) MemoryInfo {
	total := parseKiB(raw["total_kib"])
	avail := parseKiB(raw["available_kib"])
	swapTotal := parseKiB(raw["swap_total_kib"])
	swapFree := parseKiB(raw["swap_free_kib"])
	return MemoryInfo{
		TotalKiB: total, AvailableKiB: avail,
		UsedKiB: parseKiB(raw["used_kib"]), FreeKiB: parseKiB(raw["free_kib"]),
		SharedKiB: parseKiB(raw["shared_kib"]), BuffCacheKiB: parseKiB(raw["buff_cache_kib"]),
		SwapTotalKiB: swapTotal, SwapUsedKiB: parseKiB(raw["swap_used_kib"]), SwapFreeKiB: swapFree,
	}
}

func parseKiB(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

type System interface {
	QueryJournal(ctx context.Context, q JournalQuery) ([]JournalRecord, error)
	UnitStatus(ctx context.Context, unit string) (UnitDetail, error)
	FailedUnits(ctx context.Context) ([]FailedUnit, error)
	ServiceUnits(ctx context.Context) ([]ServiceUnit, error)
	HostDisk(ctx context.Context) (map[string]string, error)
	HostMemory(ctx context.Context) (MemoryInfo, error)
	TopProcesses(ctx context.Context, limit int) ([]ProcessRSS, error)
	PacmanInstalled(ctx context.Context) ([]PacmanPackage, error)
	PacmanInfo(ctx context.Context, pkg string) (map[string]string, error)
	PacmanSearch(ctx context.Context, query string) ([]PacmanPackage, error)
	PacmanUpgrades(ctx context.Context) ([]PacmanUpgrade, error)
}

var defaultSystemFactory func() System

func DefaultSystem() System {
	if defaultSystemFactory == nil {
		return nil
	}
	return defaultSystemFactory()
}

type UnitPolicy struct {
	Enforce bool
	Allowed map[string]bool
}

func (p UnitPolicy) Allow(unit string) bool {
	if !p.Enforce {
		return true
	}
	return p.Allowed[unit]
}

type Service struct {
	Sys   System
	Now   func() time.Time
	Units UnitPolicy
}

func (s Service) nowTime() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}

func ArgString(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func ArgInt64(m map[string]any, key string) (int64, bool) {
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

func CapLimit(args map[string]any, key string, def, max int) int {
	limit := def
	if n, ok := ArgInt64(args, key); ok && n > 0 {
		limit = int(n)
	}
	if limit > max {
		limit = max
	}
	return limit
}

func (s Service) checkUnit(unit string) error {
	if !ValidUnitName(unit) {
		return errors.New("unit is required and must be a valid systemd unit name")
	}
	if !s.Units.Allow(unit) {
		return fmt.Errorf("unit_not_allowed: %s", unit)
	}
	return nil
}

func (s Service) requireSys() error {
	if s.Sys == nil {
		return errors.New("system reader unavailable")
	}
	return nil
}

func (s Service) Invoke(ctx context.Context, toolName string, args map[string]any) (map[string]any, error) {
	if args == nil {
		args = map[string]any{}
	}
	if err := s.requireSys(); err != nil {
		return nil, err
	}
	switch toolName {
	case "osops.query_journal":
		return s.queryJournal(ctx, args)
	case "osops.unit_status":
		return s.unitStatus(ctx, args)
	case "osops.failed_units":
		return s.failedUnits(ctx)
	case "osops.host_status":
		return s.hostStatus(ctx)
	case "osops.service_list":
		return s.serviceList(ctx, args)
	case "osops.disk_mem_status":
		return s.diskMemStatus(ctx, args)
	case "osops.pacman_query":
		return s.pacmanQuery(ctx, args)
	default:
		return nil, fmt.Errorf("unknown tool: %s", toolName)
	}
}

func journalBounds(args map[string]any, nowMs int64) (int64, int64, int, error) {
	untilMs, ok := ArgInt64(args, "until_ms")
	if !ok || untilMs <= 0 {
		untilMs = nowMs
	}
	if untilMs > nowMs {
		untilMs = nowMs
	}
	sinceMs, ok := ArgInt64(args, "since_ms")
	if !ok || sinceMs <= 0 {
		sinceMs = untilMs - DefaultJournalWindowMs
	}
	if sinceMs >= untilMs {
		return 0, 0, 0, errors.New("since_ms must be earlier than until_ms")
	}
	if untilMs-sinceMs > MaxJournalWindowMs {
		sinceMs = untilMs - MaxJournalWindowMs
	}
	limit := DefaultJournalLimit
	if n, ok := ArgInt64(args, "limit"); ok && n > 0 {
		limit = int(n)
	}
	if limit > MaxJournalLimit {
		limit = MaxJournalLimit
	}
	return sinceMs, untilMs, limit, nil
}

func (s Service) queryJournal(ctx context.Context, args map[string]any) (map[string]any, error) {
	unit := ArgString(args, "unit")
	if err := s.checkUnit(unit); err != nil {
		return nil, err
	}
	sinceMs, untilMs, limit, err := journalBounds(args, s.nowTime().UnixMilli())
	if err != nil {
		return nil, err
	}
	records, err := s.Sys.QueryJournal(ctx, JournalQuery{
		Unit: unit, SinceMs: sinceMs, UntilMs: untilMs, Limit: limit,
	})
	if err != nil {
		return nil, err
	}
	entries := make([]JournalEntry, 0, len(records))
	for _, rec := range records {
		if rec.TimestampMs < sinceMs || rec.TimestampMs > untilMs {
			continue
		}
		entries = append(entries, ToJournalEntry(rec))
	}
	if len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	return map[string]any{
		"unit": unit, "since_ms": sinceMs, "until_ms": untilMs, "limit": limit,
		"count": len(entries), "entries": entries,
	}, nil
}

func (s Service) unitStatus(ctx context.Context, args map[string]any) (map[string]any, error) {
	unit := ArgString(args, "unit")
	if err := s.checkUnit(unit); err != nil {
		return nil, err
	}
	d, err := s.Sys.UnitStatus(ctx, unit)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"unit":                     unit,
		"is_active":                d.IsActive,
		"load_state":               d.LoadState,
		"active_state":             d.ActiveState,
		"sub_state":                d.SubState,
		"unit_file_state":          d.UnitFileState,
		"n_restarts":               d.NRestarts,
		"main_pid":                 d.MainPID,
		"active_enter_timestamp":   d.ActiveEnterTimestamp,
		"inactive_enter_timestamp": d.InactiveEnterTimestamp,
		"status_line":              d.StatusLine,
	}, nil
}

func (s Service) requireUnitWhitelistNonEmpty() error {
	if s.Units.Enforce && len(s.Units.Allowed) == 0 {
		return errors.New("unit_not_allowed: unit whitelist is empty")
	}
	return nil
}

func (s Service) failedUnits(ctx context.Context) (map[string]any, error) {
	if err := s.requireUnitWhitelistNonEmpty(); err != nil {
		return nil, err
	}
	units, err := s.Sys.FailedUnits(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]FailedUnit, 0, len(units))
	for _, u := range units {
		if s.Units.Enforce && !s.Units.Allow(u.Unit) {
			continue
		}
		out = append(out, u)
	}
	return map[string]any{"count": len(out), "units": out}, nil
}

func (s Service) hostStatus(ctx context.Context) (map[string]any, error) {
	disk, err := s.Sys.HostDisk(ctx)
	if err != nil {
		return nil, err
	}
	mem, err := s.Sys.HostMemory(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"disk": disk, "memory": mem.FreeMap()}, nil
}

func (s Service) serviceList(ctx context.Context, args map[string]any) (map[string]any, error) {
	if err := s.requireUnitWhitelistNonEmpty(); err != nil {
		return nil, err
	}
	limit := CapLimit(args, "limit", DefaultServiceListLimit, MaxServiceListUnits)
	units, err := s.Sys.ServiceUnits(ctx)
	if err != nil {
		return nil, err
	}
	filtered := make([]ServiceUnit, 0, len(units))
	for _, u := range units {
		if s.Units.Enforce && !s.Units.Allow(u.Unit) {
			continue
		}
		filtered = append(filtered, u)
	}
	total := len(filtered)
	if total > limit {
		filtered = filtered[:limit]
	}
	return map[string]any{"total": total, "count": len(filtered), "truncated": total > len(filtered), "limit": limit, "units": filtered}, nil
}

func (s Service) diskMemStatus(ctx context.Context, args map[string]any) (map[string]any, error) {
	top := CapLimit(args, "top", DefaultTopProcesses, MaxTopProcessLimit)
	disk, err := s.Sys.HostDisk(ctx)
	if err != nil {
		return nil, err
	}
	mem, err := s.Sys.HostMemory(ctx)
	if err != nil {
		return nil, err
	}
	procs, err := s.Sys.TopProcesses(ctx, top)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"disk": disk, "memory": mem.SummaryMap(), "top_processes": procs, "top_limit": top,
	}, nil
}

func (s Service) pacmanQuery(ctx context.Context, args map[string]any) (map[string]any, error) {
	action := ArgString(args, "action")
	limit := CapLimit(args, "limit", DefaultPacmanLimit, MaxPacmanLimit)
	switch action {
	case "installed":
		return s.pacmanInstalled(ctx, limit)
	case "info":
		return s.pacmanInfo(ctx, ArgString(args, "package"))
	case "search":
		return s.pacmanSearch(ctx, ArgString(args, "query"), limit)
	case "upgradable":
		return s.pacmanUpgradable(ctx, limit)
	default:
		return nil, errors.New("action must be one of installed, info, search, upgradable")
	}
}

func boundedPackages(packages []PacmanPackage, limit int) ([]PacmanPackage, int) {
	total := len(packages)
	if total > limit {
		packages = packages[:limit]
	}
	return packages, total
}

func (s Service) pacmanInstalled(ctx context.Context, limit int) (map[string]any, error) {
	packages, err := s.Sys.PacmanInstalled(ctx)
	if err != nil {
		return nil, err
	}
	packages, total := boundedPackages(packages, limit)
	return map[string]any{"action": "installed", "total": total, "count": len(packages), "truncated": total > len(packages), "limit": limit, "packages": packages}, nil
}

func (s Service) pacmanInfo(ctx context.Context, pkg string) (map[string]any, error) {
	if !ValidPackageName(pkg) {
		return nil, errors.New("package is required and must be a valid package name")
	}
	info, err := s.Sys.PacmanInfo(ctx, pkg)
	if err != nil {
		return nil, err
	}
	return map[string]any{"action": "info", "package": pkg, "found": len(info) > 0, "info": info}, nil
}

func (s Service) pacmanSearch(ctx context.Context, query string, limit int) (map[string]any, error) {
	if !ValidPackageQuery(query) {
		return nil, errors.New("query is required and must be a valid package search term")
	}
	packages, err := s.Sys.PacmanSearch(ctx, query)
	if err != nil {
		return nil, err
	}
	packages, total := boundedPackages(packages, limit)
	return map[string]any{"action": "search", "query": query, "total": total, "count": len(packages), "truncated": total > len(packages), "limit": limit, "packages": packages}, nil
}

func (s Service) pacmanUpgradable(ctx context.Context, limit int) (map[string]any, error) {
	upgrades, err := s.Sys.PacmanUpgrades(ctx)
	if err != nil {
		return nil, err
	}
	total := len(upgrades)
	if total > limit {
		upgrades = upgrades[:limit]
	}
	return map[string]any{"action": "upgradable", "total": total, "count": len(upgrades), "truncated": total > len(upgrades), "limit": limit, "upgrades": upgrades}, nil
}
