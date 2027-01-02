package armops

import (
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	MeminfoPath = "/proc/meminfo"
	LoadAvgPath = "/proc/loadavg"
	UptimePath  = "/proc/uptime"
	CPUInfoPath = "/proc/cpuinfo"
	NetDevPath  = "/proc/net/dev"
	ProcRoot    = "/proc"
	SysRoot     = "/sys"
	PathDF      = "/bin/df"

	DefaultProcListLimit = 50
	MaxProcListLimit     = 200
	DefaultTopProcesses  = 5
	MaxTopProcessLimit   = 10
	DefaultLogLines      = 50
	MaxLogLines          = 200
	MaxLogBytes          = 65536
	MaxLogLineRunes      = 512
	MaxCommRunes         = 64
)

type MemStatus struct {
	TotalKiB        int64   `json:"total_kib"`
	FreeKiB         int64   `json:"free_kib"`
	AvailableKiB    int64   `json:"available_kib"`
	UsedKiB         int64   `json:"used_kib"`
	UsedPct         float64 `json:"used_pct"`
	AvailablePct    float64 `json:"available_pct"`
	BuffersKiB      int64   `json:"buffers_kib"`
	CachedKiB       int64   `json:"cached_kib"`
	SwapTotalKiB    int64   `json:"swap_total_kib"`
	SwapFreeKiB     int64   `json:"swap_free_kib"`
	SwapUsedPct     float64 `json:"swap_used_pct"`
	SReclaimableKiB int64   `json:"sreclaimable_kib"`
}

type ProcEntry struct {
	PID    int    `json:"pid"`
	PPID   int    `json:"ppid"`
	Comm   string `json:"comm"`
	State  string `json:"state"`
	RSSKiB int64  `json:"rss_kib"`
}

type UnitSpec struct {
	Name       string
	InitScript string
	PidFile    string
	Comms      []string
}

type UnitStatus struct {
	Name              string `json:"name"`
	Running           bool   `json:"running"`
	Count             int    `json:"count"`
	PIDs              []int  `json:"pids"`
	State             string `json:"state"`
	InitScript        string `json:"init_script,omitempty"`
	InitScriptPresent bool   `json:"init_script_present"`
	PidFile           string `json:"pid_file,omitempty"`
	PidFilePresent    bool   `json:"pid_file_present"`
	PidFilePID        int    `json:"pid_file_pid,omitempty"`
}

type LogSpec struct {
	Name string
	Path string
}

type LogTailResult struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	SizeBytes   int64    `json:"size_bytes"`
	Lines       []string `json:"lines"`
	Count       int      `json:"count"`
	Truncated   bool     `json:"truncated"`
	Redacted    int      `json:"redacted_lines"`
	TotalInFile int      `json:"total_lines"`
}

type BatteryStatus struct {
	Status      string  `json:"status"`
	CapacityPct int     `json:"capacity_pct"`
	TempC       float64 `json:"temp_c"`
	TempRaw     int     `json:"temp_raw"`
}

type NetState struct {
	Wlan0Operstate string `json:"wlan0_operstate"`
	Tun0Operstate  string `json:"tun0_operstate"`
	Wlan0RxBytes   int64  `json:"wlan0_rx_bytes"`
	Wlan0TxBytes   int64  `json:"wlan0_tx_bytes"`
	Tun0RxBytes    int64  `json:"tun0_rx_bytes"`
	Tun0TxBytes    int64  `json:"tun0_tx_bytes"`
}

type PowerState struct {
	WirelessOnline int `json:"wireless_online"`
	UsbOnline      int `json:"usb_online"`
}

var LogWhitelist = []LogSpec{
	{Name: "syslog", Path: "/var/log/syslog"},
	{Name: "auth", Path: "/var/log/auth.log"},
	{Name: "daemon", Path: "/var/log/daemon.log"},
	{Name: "charge", Path: "/var/log/chargec.log"},
	{Name: "ddns", Path: "/var/log/cf-ddns.log"},
	{Name: "aria2", Path: "/var/log/cf-aria2.log"},
}

var UnitWhitelist = []UnitSpec{
	{Name: "cron", InitScript: "/etc/init.d/cron", PidFile: "/run/crond.pid", Comms: []string{"cron"}},
	{Name: "ssh", InitScript: "/etc/init.d/ssh", PidFile: "/run/sshd.pid", Comms: []string{"sshd"}},
	{Name: "rsyslog", InitScript: "/etc/init.d/rsyslog", PidFile: "/run/rsyslogd.pid", Comms: []string{"rsyslogd"}},
	{Name: "easytier-core", Comms: []string{"easytier-core"}},
	{Name: "xray", Comms: []string{"xray"}},
}

var logAssignRedact = regexp.MustCompile(`(?i)\b(token|password|passwd|pwd|secret|api[_-]?key|authorization|bearer)(\s*[:=]\s*|\s+)[^\s"']+`)
var logTokenRedact = regexp.MustCompile(`(sk-[A-Za-z0-9_-]{12,}|AKIA[0-9A-Z]{16}|ghp_[A-Za-z0-9]{20,}|eyJ[A-Za-z0-9_-]{16,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,})`)

func FindLog(name string) (LogSpec, bool) {
	for _, spec := range LogWhitelist {
		if spec.Name == name {
			return spec, true
		}
	}
	return LogSpec{}, false
}

func FindUnit(name string) (UnitSpec, bool) {
	for _, spec := range UnitWhitelist {
		if spec.Name == name {
			return spec, true
		}
	}
	return UnitSpec{}, false
}

func ReadMemStatus(fs FS) (MemStatus, bool) {
	raw, err := fs.ReadFile(MeminfoPath)
	if err != nil {
		return MemStatus{}, false
	}
	info, ok := ParseMeminfo(string(raw))
	if !ok {
		return MemStatus{}, false
	}
	return MemStatus{
		TotalKiB: info.TotalKiB, FreeKiB: info.FreeKiB, AvailableKiB: info.AvailableKiB,
		UsedKiB: info.UsedKiB(), UsedPct: info.UsedPct(), AvailablePct: info.AvailablePct(),
		BuffersKiB: info.BuffersKiB, CachedKiB: info.CachedKiB,
		SwapTotalKiB: info.SwapTotalKiB, SwapFreeKiB: info.SwapFreeKiB, SwapUsedPct: info.SwapUsedPct(),
		SReclaimableKiB: info.SReclaimableKiB,
	}, true
}

func ReadLoadAvg(fs FS) (LoadAvg, bool) {
	raw, err := fs.ReadFile(LoadAvgPath)
	if err != nil {
		return LoadAvg{}, false
	}
	return ParseLoadAvg(string(raw))
}

func ReadUptimeSec(fs FS) float64 {
	raw, err := fs.ReadFile(UptimePath)
	if err != nil {
		return 0
	}
	v, _ := ParseUptime(string(raw))
	return v
}

func ReadCPUs(fs FS) int {
	raw, err := fs.ReadFile(CPUInfoPath)
	if err != nil {
		return 0
	}
	return CountCPUs(string(raw))
}

func CollectProcs(fs FS, procRoot string) []ProcEntry {
	entries, err := fs.ReadDir(procRoot)
	if err != nil {
		return nil
	}
	pageKiB := int64(os.Getpagesize()) / 1024
	if pageKiB <= 0 {
		pageKiB = 4
	}
	out := make([]ProcEntry, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		entry, ok := readProcEntry(fs, procRoot, e.Name(), pid, pageKiB)
		if ok {
			out = append(out, entry)
		}
	}
	return out
}

func readProcEntry(fs FS, procRoot, name string, pid int, pageKiB int64) (ProcEntry, bool) {
	base := procRoot + "/" + name
	raw, err := fs.ReadFile(base + "/stat")
	if err != nil {
		return ProcEntry{}, false
	}
	st, ok := ParseProcStat(string(raw))
	if !ok {
		return ProcEntry{}, false
	}
	entry := ProcEntry{PID: pid, PPID: st.PPID, Comm: st.Comm, State: st.State}
	if mraw, err := fs.ReadFile(base + "/statm"); err == nil {
		if pages, ok := ParseStatm(string(mraw)); ok {
			entry.RSSKiB = pages * pageKiB
		}
	}
	return entry, true
}

func TopProcs(procs []ProcEntry, limit int) []ProcEntry {
	if limit <= 0 {
		limit = DefaultTopProcesses
	}
	if limit > MaxTopProcessLimit {
		limit = MaxTopProcessLimit
	}
	sorted := SortProcs(procs, "rss")
	if len(sorted) > limit {
		sorted = sorted[:limit]
	}
	return sorted
}

func FindUnitInSpecs(specs []UnitSpec, name string) (UnitSpec, bool) {
	for _, spec := range specs {
		if spec.Name == name {
			return spec, true
		}
	}
	return UnitSpec{}, false
}

func CollectServiceStatus(fs FS, procs []ProcEntry, name string) ([]UnitStatus, error) {
	return CollectServiceStatusWithSpecs(fs, procs, UnitWhitelist, name)
}

func CollectServiceStatusWithSpecs(fs FS, procs []ProcEntry, allowed []UnitSpec, name string) ([]UnitStatus, error) {
	specs := allowed
	if name != "" {
		spec, ok := FindUnitInSpecs(allowed, name)
		if !ok {
			return nil, fmt.Errorf("unit_not_allowed: %s", name)
		}
		specs = []UnitSpec{spec}
	}
	out := make([]UnitStatus, 0, len(specs))
	for _, spec := range specs {
		st := UnitStatus{Name: spec.Name, InitScript: spec.InitScript, PidFile: spec.PidFile, PIDs: []int{}}
		if spec.InitScript != "" {
			if _, err := fs.Lstat(spec.InitScript); err == nil {
				st.InitScriptPresent = true
			}
		}
		st.PidFilePresent, st.PidFilePID = readPidFile(fs, spec.PidFile)
		commSet := map[string]bool{}
		for _, c := range spec.Comms {
			commSet[c] = true
		}
		for _, p := range procs {
			if commSet[p.Comm] {
				st.PIDs = append(st.PIDs, p.PID)
			}
		}
		sort.Ints(st.PIDs)
		st.Count = len(st.PIDs)
		st.Running = st.Count > 0
		st.State = unitState(st)
		out = append(out, st)
	}
	return out, nil
}

func readPidFile(fs FS, path string) (bool, int) {
	if path == "" {
		return false, 0
	}
	raw, err := fs.ReadFile(path)
	if err != nil {
		return false, 0
	}
	pid, perr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if perr != nil || pid <= 0 {
		return true, 0
	}
	return true, pid
}

func unitState(st UnitStatus) string {
	if st.Running {
		return "running"
	}
	if st.PidFilePresent && st.PidFilePID > 0 {
		return "pid_file_present_unverified"
	}
	return "not_observed"
}

func CollectDisk(runner Runner, mount string) (DiskStatus, error) {
	if runner == nil {
		runner = ExecRunner
	}
	out, err := runner(PathDF, "-kP", mount)
	if err != nil {
		return DiskStatus{}, err
	}
	st, ok := ParseDFK(out, mount)
	if !ok {
		return DiskStatus{}, errors.New("df parse failed")
	}
	return st, nil
}

func CollectPowerState(fs FS, sysRoot string) PowerState {
	return PowerState{
		WirelessOnline: readSysInt(fs, path.Join(sysRoot, "class/power_supply/dc/online")),
		UsbOnline:      readSysInt(fs, path.Join(sysRoot, "class/power_supply/usb/online")),
	}
}

func CollectBattery(fs FS, sysRoot string) BatteryStatus {
	base := path.Join(sysRoot, "class/power_supply/battery")
	rawTemp := readSysInt(fs, path.Join(base, "temp"))
	return BatteryStatus{
		Status:      readSysString(fs, path.Join(base, "status")),
		CapacityPct: readSysInt(fs, path.Join(base, "capacity")),
		TempRaw:     rawTemp,
		TempC:       float64(rawTemp) / 10.0,
	}
}

func CollectNetState(fs FS, sysRoot, netDevPath string) NetState {
	st := NetState{
		Wlan0Operstate: readSysString(fs, path.Join(sysRoot, "class/net/wlan0/operstate")),
		Tun0Operstate:  readSysString(fs, path.Join(sysRoot, "class/net/tun0/operstate")),
	}
	if raw, err := fs.ReadFile(netDevPath); err == nil {
		counters := ParseNetDev(string(raw))
		if c, ok := counters["wlan0"]; ok {
			st.Wlan0RxBytes, st.Wlan0TxBytes = c.RxBytes, c.TxBytes
		}
		if c, ok := counters["tun0"]; ok {
			st.Tun0RxBytes, st.Tun0TxBytes = c.RxBytes, c.TxBytes
		}
	}
	return st
}

func readSysString(fs FS, path string) string {
	raw, err := fs.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func readSysInt(fs FS, path string) int {
	n, _ := strconv.Atoi(readSysString(fs, path))
	return n
}

func FindLogInSpecs(specs []LogSpec, name string) (LogSpec, bool) {
	for _, spec := range specs {
		if spec.Name == name {
			return spec, true
		}
	}
	return LogSpec{}, false
}

func ReadLogTail(fs FS, name string, lines int) (LogTailResult, error) {
	return ReadLogTailWithSpecs(fs, LogWhitelist, name, lines)
}

func ReadLogTailWithSpecs(fs FS, specs []LogSpec, name string, lines int) (LogTailResult, error) {
	spec, ok := FindLogInSpecs(specs, name)
	if !ok {
		return LogTailResult{}, fmt.Errorf("log_not_allowed: %s", name)
	}
	info, err := fs.Lstat(spec.Path)
	if err != nil {
		return LogTailResult{}, fmt.Errorf("log_unreadable: %s", name)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return LogTailResult{}, fmt.Errorf("log_unreadable: symlink rejected: %s", name)
	}
	if !info.Mode().IsRegular() {
		return LogTailResult{}, fmt.Errorf("log_unreadable: not a regular file: %s", name)
	}
	if lines <= 0 {
		lines = DefaultLogLines
	}
	if lines > MaxLogLines {
		lines = MaxLogLines
	}
	raw, err := fs.ReadTail(spec.Path, MaxLogBytes)
	if err != nil {
		return LogTailResult{}, fmt.Errorf("log_unreadable: %s", name)
	}
	out := LogTailResult{Name: spec.Name, Path: spec.Path, SizeBytes: info.Size()}
	out.Truncated = info.Size() > MaxLogBytes
	allLines := splitLogLines(string(raw))
	out.TotalInFile = len(allLines)
	start := 0
	if len(allLines) > lines {
		start = len(allLines) - lines
		out.Truncated = true
	}
	tail := allLines[start:]
	out.Lines = make([]string, 0, len(tail))
	for _, line := range tail {
		clean, redacted := RedactLine(TruncateRunes(line, MaxLogLineRunes))
		if redacted {
			out.Redacted++
		}
		out.Lines = append(out.Lines, clean)
	}
	out.Count = len(out.Lines)
	return out, nil
}

func splitLogLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	parts := strings.Split(text, "\n")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func RedactLine(line string) (string, bool) {
	changed := false
	if logAssignRedact.MatchString(line) {
		line = logAssignRedact.ReplaceAllString(line, "${1}${2}<redacted>")
		changed = true
	}
	if logTokenRedact.MatchString(line) {
		line = logTokenRedact.ReplaceAllString(line, "<redacted>")
		changed = true
	}
	return line, changed
}

func TruncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max]) + "…"
}
