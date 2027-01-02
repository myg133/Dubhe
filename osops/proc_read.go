package osops

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

const (
	ProcRoot      = "/proc"
	MeminfoPath   = "/proc/meminfo"
	MountsPath    = "/proc/mounts"
	PasswdPath    = "/etc/passwd"
	PacmanLocal   = "/var/lib/pacman/local"
	PacmanSync    = "/var/lib/pacman/sync"
	JournalRunDir = "/run/log/journal"
	JournalVarDir = "/var/log/journal"
)

func ParseMeminfoOS(text string) (MemoryInfo, bool) {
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
		return MemoryInfo{}, false
	}
	avail := vals["MemAvailable"]
	if avail <= 0 {
		avail = vals["MemFree"]
	}
	buffCache := vals["Buffers"] + vals["Cached"] + vals["SReclaimable"]
	used := total - vals["MemFree"] - buffCache
	if used < 0 {
		used = 0
	}
	swapTotal := vals["SwapTotal"]
	swapFree := vals["SwapFree"]
	swapUsed := swapTotal - swapFree
	if swapUsed < 0 {
		swapUsed = 0
	}
	return MemoryInfo{
		TotalKiB: total, UsedKiB: used, FreeKiB: vals["MemFree"], SharedKiB: vals["Shmem"],
		BuffCacheKiB: buffCache, AvailableKiB: avail,
		SwapTotalKiB: swapTotal, SwapUsedKiB: swapUsed, SwapFreeKiB: swapFree,
	}, true
}

func unescapeMountField(s string) string {
	replacer := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	return replacer.Replace(s)
}

func mountDevice(fs FS, mount string) string {
	raw, err := fs.ReadFile(MountsPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if unescapeMountField(fields[1]) == mount {
			return unescapeMountField(fields[0])
		}
	}
	return ""
}

func readPasswd(fs FS) map[int]string {
	out := map[int]string{}
	raw, err := fs.ReadFile(PasswdPath)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Split(strings.TrimSpace(line), ":")
		if len(fields) < 4 || fields[0] == "" {
			continue
		}
		uid, err := strconv.Atoi(fields[2])
		if err != nil {
			continue
		}
		out[uid] = fields[0]
	}
	return out
}

func parseProcComm(text string) string {
	open := strings.Index(text, "(")
	closeIdx := strings.LastIndex(text, ")")
	if open < 0 || closeIdx <= open {
		return ""
	}
	comm := strings.TrimSpace(text[open+1 : closeIdx])
	if comm == "" {
		return "?"
	}
	return TruncateText(comm, MaxProcessCommRunes)
}

func parseProcResidentPages(text string) int64 {
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) < 2 {
		return 0
	}
	pages, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || pages < 0 {
		return 0
	}
	return pages
}

func parseProcUID(text string) int {
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "Uid:") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "Uid:"))
		if len(fields) == 0 {
			return -1
		}
		uid, err := strconv.Atoi(fields[0])
		if err != nil {
			return -1
		}
		return uid
	}
	return -1
}

func readOneProc(fs FS, procRoot, name string, pid int, pageKiB int64, users map[int]string, totalMemKiB int64) (ProcessRSS, bool) {
	base := procRoot + "/" + name
	statRaw, err := fs.ReadFile(base + "/stat")
	if err != nil {
		return ProcessRSS{}, false
	}
	comm := parseProcComm(string(statRaw))
	if comm == "" {
		return ProcessRSS{}, false
	}
	rssKiB := int64(0)
	if statmRaw, err := fs.ReadFile(base + "/statm"); err == nil {
		rssKiB = parseProcResidentPages(string(statmRaw)) * pageKiB
	}
	user := ""
	if statusRaw, err := fs.ReadFile(base + "/status"); err == nil {
		if uid := parseProcUID(string(statusRaw)); uid >= 0 {
			if name, ok := users[uid]; ok {
				user = name
			} else {
				user = strconv.Itoa(uid)
			}
		}
	}
	return ProcessRSS{
		PID: pid, User: user, Comm: comm, RSSKiB: rssKiB,
		MemPct: PercentOf(rssKiB, totalMemKiB),
	}, true
}

func collectTopProcesses(fs FS, procRoot string, limit int, totalMemKiB int64) ([]ProcessRSS, error) {
	entries, err := fs.ReadDir(procRoot)
	if err != nil {
		return nil, fmt.Errorf("ps failed: proc unavailable: %w", err)
	}
	pageKiB := int64(os.Getpagesize()) / 1024
	if pageKiB <= 0 {
		pageKiB = 4
	}
	users := readPasswd(fs)
	out := make([]ProcessRSS, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		entry, ok := readOneProc(fs, procRoot, e.Name(), pid, pageKiB, users, totalMemKiB)
		if ok {
			out = append(out, entry)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RSSKiB != out[j].RSSKiB {
			return out[i].RSSKiB > out[j].RSSKiB
		}
		return out[i].PID < out[j].PID
	})
	if limit <= 0 {
		limit = DefaultTopProcesses
	}
	if limit > MaxTopProcessLimit {
		limit = MaxTopProcessLimit
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
