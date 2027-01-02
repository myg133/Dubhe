package osops

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

type LocalSystem struct {
	FS          FS
	Systemd     SystemdClient
	StatFS      StatFSFunc
	PacmanLocal string
	PacmanSync  string
	JournalDirs []string
	Now         func() time.Time
}

func NewLocalSystem(fs FS, systemd SystemdClient, statfs StatFSFunc) *LocalSystem {
	if fs == nil {
		fs = OSFS{}
	}
	return &LocalSystem{FS: fs, Systemd: systemd, StatFS: statfs}
}

func (l *LocalSystem) journalDirs() []string {
	if l != nil && len(l.JournalDirs) > 0 {
		return l.JournalDirs
	}
	return []string{JournalRunDir, JournalVarDir}
}

func (l *LocalSystem) nowTime() time.Time {
	if l != nil && l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func (l *LocalSystem) pacmanLocalDir() string {
	if l != nil && l.PacmanLocal != "" {
		return l.PacmanLocal
	}
	return PacmanLocal
}

func (l *LocalSystem) pacmanSyncDir() string {
	if l != nil && l.PacmanSync != "" {
		return l.PacmanSync
	}
	return PacmanSync
}

func (l *LocalSystem) fs() FS {
	if l == nil || l.FS == nil {
		return OSFS{}
	}
	return l.FS
}

func humanSize(bytes uint64) string {
	units := []string{"", "K", "M", "G", "T", "P", "E"}
	v := float64(bytes)
	idx := 0
	for v >= 1024 && idx < len(units)-1 {
		v /= 1024
		idx++
	}
	if idx == 0 {
		return strconv.FormatUint(bytes, 10)
	}
	var num string
	if v < 10 {
		rounded := math.Ceil(v*10) / 10
		num = strconv.FormatFloat(rounded, 'f', -1, 64)
	} else {
		num = strconv.FormatFloat(math.Ceil(v), 'f', 0, 64)
	}
	return num + units[idx]
}

func (l *LocalSystem) HostDisk(ctx context.Context) (map[string]string, error) {
	if l == nil || l.StatFS == nil {
		return nil, errors.New("df failed: statfs unavailable")
	}
	st, err := l.StatFS("/")
	if err != nil {
		return nil, fmt.Errorf("df failed: %w", err)
	}
	bsize := st.Bsize
	if bsize <= 0 {
		return nil, errors.New("df failed: invalid block size")
	}
	sizeBytes := st.Blocks * uint64(bsize)
	availBytes := st.Bavail * uint64(bsize)
	usedBlocks := uint64(0)
	if st.Blocks > st.Bfree {
		usedBlocks = st.Blocks - st.Bfree
	}
	usedBytes := usedBlocks * uint64(bsize)
	denom := usedBytes + availBytes
	pct := uint64(0)
	if denom > 0 {
		pct = (usedBytes*100 + denom - 1) / denom
	}
	fsName := mountDevice(l.fs(), "/")
	if fsName == "" {
		fsName = "/"
	}
	return map[string]string{
		"filesystem":  fsName,
		"size":        humanSize(sizeBytes),
		"used":        humanSize(usedBytes),
		"avail":       humanSize(availBytes),
		"use_percent": strconv.FormatUint(pct, 10) + "%",
		"mounted_on":  "/",
	}, nil
}

func (l *LocalSystem) HostMemory(ctx context.Context) (MemoryInfo, error) {
	raw, err := l.fs().ReadFile(MeminfoPath)
	if err != nil {
		return MemoryInfo{}, fmt.Errorf("memory unavailable: %w", err)
	}
	info, ok := ParseMeminfoOS(string(raw))
	if !ok {
		return MemoryInfo{}, errors.New("memory unavailable: invalid meminfo")
	}
	return info, nil
}

func (l *LocalSystem) TopProcesses(ctx context.Context, limit int) ([]ProcessRSS, error) {
	totalKiB := int64(0)
	if raw, err := l.fs().ReadFile(MeminfoPath); err == nil {
		if info, ok := ParseMeminfoOS(string(raw)); ok {
			totalKiB = info.TotalKiB
		}
	}
	return collectTopProcesses(l.fs(), ProcRoot, limit, totalKiB)
}

func (l *LocalSystem) UnitStatus(ctx context.Context, unit string) (UnitDetail, error) {
	if l == nil || l.Systemd == nil {
		return UnitDetail{}, errors.New("unit status failed: systemd unavailable")
	}
	path, err := l.Systemd.LoadUnit(ctx, unit)
	if err != nil {
		return UnitDetail{}, fmt.Errorf("unit status failed: %w", err)
	}
	props, err := l.Systemd.UnitProperties(ctx, path)
	if err != nil {
		return UnitDetail{}, fmt.Errorf("unit status failed: %w", err)
	}
	active := anyString(props["ActiveState"])
	desc := anyString(props["Description"])
	statusLine := TruncateText(unit, MaxJournalMessageRunes)
	if desc != "" {
		statusLine = TruncateText("● "+unit+" - "+desc, MaxJournalMessageRunes)
	}
	return UnitDetail{
		Unit:                   unit,
		IsActive:               active,
		LoadState:              anyString(props["LoadState"]),
		ActiveState:            active,
		SubState:               anyString(props["SubState"]),
		UnitFileState:          anyString(props["UnitFileState"]),
		NRestarts:              anyString(props["NRestarts"]),
		MainPID:                anyString(props["ExecMainPID"]),
		ActiveEnterTimestamp:   formatSystemdTimestamp(props["ActiveEnterTimestamp"]),
		InactiveEnterTimestamp: formatSystemdTimestamp(props["InactiveEnterTimestamp"]),
		StatusLine:             statusLine,
	}, nil
}

func (l *LocalSystem) FailedUnits(ctx context.Context) ([]FailedUnit, error) {
	if l == nil || l.Systemd == nil {
		return nil, errors.New("systemctl list-units failed: systemd unavailable")
	}
	units, err := l.Systemd.ListUnits(ctx)
	if err != nil {
		return nil, fmt.Errorf("systemctl list-units failed: %w", err)
	}
	out := make([]FailedUnit, 0)
	for _, u := range units {
		if !ValidUnitName(u.Name) || !strings.Contains(u.Name, ".") {
			continue
		}
		if u.LoadState != "failed" && u.ActiveState != "failed" {
			continue
		}
		out = append(out, FailedUnit{
			Unit: u.Name, LoadState: u.LoadState, ActiveState: u.ActiveState,
			SubState: u.SubState, Description: u.Description,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Unit < out[j].Unit })
	return out, nil
}

func (l *LocalSystem) ServiceUnits(ctx context.Context) ([]ServiceUnit, error) {
	if l == nil || l.Systemd == nil {
		return nil, errors.New("systemctl list-units failed: systemd unavailable")
	}
	units, err := l.Systemd.ListUnits(ctx)
	if err != nil {
		return nil, fmt.Errorf("systemctl list-units failed: %w", err)
	}
	out := make([]ServiceUnit, 0)
	for _, u := range units {
		if !ValidUnitName(u.Name) || !strings.HasSuffix(u.Name, ".service") {
			continue
		}
		out = append(out, ServiceUnit{
			Unit: u.Name, LoadState: u.LoadState, ActiveState: u.ActiveState,
			SubState: u.SubState, Description: u.Description,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Unit < out[j].Unit })
	return out, nil
}

func (l *LocalSystem) QueryJournal(ctx context.Context, q JournalQuery) ([]JournalRecord, error) {
	return queryLocalJournal(l.fs(), l.journalDirs(), q, l.nowTime().UnixMilli())
}

func (l *LocalSystem) PacmanInstalled(ctx context.Context) ([]PacmanPackage, error) {
	return pacmanInstalledFromFS(l.fs(), l.pacmanLocalDir())
}

func (l *LocalSystem) PacmanInfo(ctx context.Context, pkg string) (map[string]string, error) {
	return pacmanInfoFromFS(l.fs(), l.pacmanLocalDir(), pkg)
}

func (l *LocalSystem) PacmanSearch(ctx context.Context, query string) ([]PacmanPackage, error) {
	return pacmanSearchFromFS(l.fs(), l.pacmanLocalDir(), query)
}

func (l *LocalSystem) PacmanUpgrades(ctx context.Context) ([]PacmanUpgrade, error) {
	return pacmanUpgradesFromFS(l.fs(), l.pacmanLocalDir(), l.pacmanSyncDir())
}
