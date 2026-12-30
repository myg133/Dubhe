package armops

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

func PercentOf(part, whole int64) float64 {
	if whole <= 0 {
		return 0
	}
	if part < 0 {
		part = 0
	}
	if part > whole {
		part = whole
	}
	return math.Round(float64(part)*1000/float64(whole)) / 10
}

func UsedPct(total, available int64) float64 {
	if total <= 0 {
		return 0
	}
	if available < 0 {
		available = 0
	}
	if available > total {
		available = total
	}
	return PercentOf(total-available, total)
}

type MemInfo struct {
	TotalKiB        int64 `json:"total_kib"`
	FreeKiB         int64 `json:"free_kib"`
	AvailableKiB    int64 `json:"available_kib"`
	BuffersKiB      int64 `json:"buffers_kib"`
	CachedKiB       int64 `json:"cached_kib"`
	SwapTotalKiB    int64 `json:"swap_total_kib"`
	SwapFreeKiB     int64 `json:"swap_free_kib"`
	SReclaimableKiB int64 `json:"sreclaimable_kib"`
}

func (m MemInfo) UsedKiB() int64 {
	used := m.TotalKiB - m.AvailableKiB
	if used < 0 {
		return 0
	}
	return used
}

func (m MemInfo) UsedPct() float64 {
	return UsedPct(m.TotalKiB, m.AvailableKiB)
}

func (m MemInfo) AvailablePct() float64 {
	return PercentOf(m.AvailableKiB, m.TotalKiB)
}

func (m MemInfo) SwapUsedKiB() int64 {
	used := m.SwapTotalKiB - m.SwapFreeKiB
	if used < 0 {
		return 0
	}
	return used
}

func (m MemInfo) SwapUsedPct() float64 {
	return PercentOf(m.SwapUsedKiB(), m.SwapTotalKiB)
}

func ParseMeminfo(text string) (MemInfo, bool) {
	vals := map[string]int64{}
	for _, line := range strings.Split(text, "\n") {
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		n, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			continue
		}
		vals[strings.TrimSpace(key)] = n
	}
	total := vals["MemTotal"]
	if total <= 0 {
		return MemInfo{}, false
	}
	avail := vals["MemAvailable"]
	if avail <= 0 {
		avail = vals["MemFree"]
	}
	return MemInfo{
		TotalKiB: total, FreeKiB: vals["MemFree"], AvailableKiB: avail,
		BuffersKiB: vals["Buffers"], CachedKiB: vals["Cached"],
		SwapTotalKiB: vals["SwapTotal"], SwapFreeKiB: vals["SwapFree"],
		SReclaimableKiB: vals["SReclaimable"],
	}, true
}

type LoadAvg struct {
	Load1   float64 `json:"load1"`
	Load5   float64 `json:"load5"`
	Load15  float64 `json:"load15"`
	Running int     `json:"running"`
	Total   int     `json:"total_tasks"`
}

func ParseLoadAvg(line string) (LoadAvg, bool) {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) < 4 {
		return LoadAvg{}, false
	}
	l1, err1 := strconv.ParseFloat(fields[0], 64)
	l5, err2 := strconv.ParseFloat(fields[1], 64)
	l15, err3 := strconv.ParseFloat(fields[2], 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return LoadAvg{}, false
	}
	out := LoadAvg{Load1: l1, Load5: l5, Load15: l15}
	if runStr, totStr, ok := strings.Cut(fields[3], "/"); ok {
		out.Running, _ = strconv.Atoi(runStr)
		out.Total, _ = strconv.Atoi(totStr)
	}
	return out, true
}

func ParseUptime(line string) (float64, bool) {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func CountCPUs(cpuinfo string) int {
	n := 0
	for _, line := range strings.Split(cpuinfo, "\n") {
		key, _, ok := strings.Cut(line, ":")
		if ok && strings.TrimSpace(key) == "processor" {
			n++
		}
	}
	return n
}

type ProcStat struct {
	Comm  string
	State string
	PPID  int
}

func ParseProcStat(text string) (ProcStat, bool) {
	open := strings.Index(text, "(")
	closeIdx := strings.LastIndex(text, ")")
	if open < 0 || closeIdx <= open {
		return ProcStat{}, false
	}
	comm := strings.TrimSpace(text[open+1 : closeIdx])
	rest := strings.Fields(strings.TrimSpace(text[closeIdx+1:]))
	if len(rest) < 2 {
		return ProcStat{}, false
	}
	ppid, err := strconv.Atoi(rest[1])
	if err != nil {
		return ProcStat{}, false
	}
	if comm == "" {
		comm = "?"
	}
	if len([]rune(comm)) > MaxCommRunes {
		comm = string([]rune(comm)[:MaxCommRunes])
	}
	return ProcStat{Comm: comm, State: rest[0], PPID: ppid}, true
}

func ParseStatm(text string) (int64, bool) {
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) < 2 {
		return 0, false
	}
	pages, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || pages < 0 {
		return 0, false
	}
	return pages, true
}

type NetCounters struct {
	Name    string
	RxBytes int64
	TxBytes int64
}

func ParseNetDev(text string) map[string]NetCounters {
	out := map[string]NetCounters{}
	for _, line := range strings.Split(text, "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		fields := strings.Fields(rest)
		if len(fields) < 9 {
			continue
		}
		rx, err1 := strconv.ParseInt(fields[0], 10, 64)
		tx, err2 := strconv.ParseInt(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		out[name] = NetCounters{Name: name, RxBytes: rx, TxBytes: tx}
	}
	return out
}

type DiskStatus struct {
	Filesystem string `json:"filesystem"`
	SizeKiB    int64  `json:"size_kib"`
	UsedKiB    int64  `json:"used_kib"`
	AvailKiB   int64  `json:"avail_kib"`
	UsePct     int    `json:"use_pct"`
	MountedOn  string `json:"mounted_on"`
}

func ParseDFK(output, mount string) (DiskStatus, bool) {
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 6 {
			continue
		}
		if fields[0] == "Filesystem" && fields[1] == "1024-blocks" {
			continue
		}
		mounted := strings.Join(fields[5:], " ")
		if mount != "" && mounted != mount {
			continue
		}
		size, err1 := strconv.ParseInt(fields[1], 10, 64)
		used, err2 := strconv.ParseInt(fields[2], 10, 64)
		avail, err3 := strconv.ParseInt(fields[3], 10, 64)
		pct, err4 := strconv.Atoi(strings.TrimSuffix(fields[4], "%"))
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			continue
		}
		return DiskStatus{Filesystem: fields[0], SizeKiB: size, UsedKiB: used, AvailKiB: avail, UsePct: pct, MountedOn: mounted}, true
	}
	return DiskStatus{}, false
}

func SortProcs(in []ProcEntry, by string) []ProcEntry {
	out := append([]ProcEntry(nil), in...)
	sort.SliceStable(out, func(i, j int) bool {
		if by == "pid" {
			return out[i].PID < out[j].PID
		}
		if out[i].RSSKiB != out[j].RSSKiB {
			return out[i].RSSKiB > out[j].RSSKiB
		}
		return out[i].PID < out[j].PID
	})
	return out
}
