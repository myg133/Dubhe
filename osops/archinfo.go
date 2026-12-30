package osops

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

const (
	PathPacman = "/usr/bin/pacman"
	PathPS     = "/usr/bin/ps"

	DefaultServiceListLimit = 100
	MaxServiceListUnits     = 200
	DefaultPacmanLimit      = 50
	MaxPacmanLimit          = 200
	DefaultTopProcesses     = 5
	MaxTopProcessLimit      = 10
	MaxPacmanInfoFields     = 32
	MaxProcessCommRunes     = 64
	MaxPacmanDescRunes      = 200
)

var packageNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@_+.:-]{0,127}$`)
var packageQueryPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@_+.:-]{0,63}$`)

var pacmanInfoKeys = map[string]bool{
	"Name": true, "Version": true, "Description": true, "Architecture": true,
	"URL": true, "Licenses": true, "Groups": true, "Provides": true,
	"Depends On": true, "Required By": true, "Optional For": true,
	"Conflicts With": true, "Replaces": true, "Installed Size": true,
	"Packager": true, "Build Date": true, "Install Date": true,
	"Install Reason": true, "Validated By": true,
}

type ServiceUnit struct {
	Unit        string `json:"unit"`
	LoadState   string `json:"load_state"`
	ActiveState string `json:"active_state"`
	SubState    string `json:"sub_state"`
	Description string `json:"description"`
}

type PacmanPackage struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
}

type PacmanUpgrade struct {
	Name      string `json:"name"`
	Current   string `json:"current"`
	Available string `json:"available"`
}

type ProcessRSS struct {
	PID    int     `json:"pid"`
	User   string  `json:"user"`
	Comm   string  `json:"comm"`
	RSSKiB int64   `json:"rss_kib"`
	MemPct float64 `json:"mem_pct"`
}

func ValidPackageName(s string) bool {
	return packageNamePattern.MatchString(s)
}

func ValidPackageQuery(s string) bool {
	return packageQueryPattern.MatchString(s)
}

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

func ParseServiceUnits(stdout string) []ServiceUnit {
	out := []ServiceUnit{}
	for _, line := range strings.Split(stdout, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 4 || !ValidUnitName(fields[0]) || !strings.Contains(fields[0], ".") {
			continue
		}
		out = append(out, ServiceUnit{
			Unit:        fields[0],
			LoadState:   fields[1],
			ActiveState: fields[2],
			SubState:    fields[3],
			Description: strings.Join(fields[4:], " "),
		})
	}
	return out
}

func ParsePacmanInstalled(stdout string) []PacmanPackage {
	out := []PacmanPackage{}
	for _, line := range strings.Split(stdout, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 || !ValidPackageName(fields[0]) {
			continue
		}
		out = append(out, PacmanPackage{Name: fields[0], Version: fields[1]})
	}
	return out
}

func ParsePacmanSearch(stdout string) []PacmanPackage {
	out := []PacmanPackage{}
	lines := strings.Split(stdout, "\n")
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "local/") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(lines[i], "local/"))
		if len(fields) < 2 || !ValidPackageName(fields[0]) {
			continue
		}
		desc := ""
		if i+1 < len(lines) && strings.HasPrefix(lines[i+1], "    ") {
			desc = TruncateText(strings.TrimSpace(lines[i+1]), MaxPacmanDescRunes)
		}
		out = append(out, PacmanPackage{Name: fields[0], Version: fields[1], Description: desc})
	}
	return out
}

func ParsePacmanInfo(stdout string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(stdout, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if !pacmanInfoKeys[key] {
			continue
		}
		if len(out) >= MaxPacmanInfoFields {
			break
		}
		out[key] = TruncateText(strings.TrimSpace(value), MaxJournalMessageRunes)
	}
	return out
}

func ParsePacmanUpgrades(stdout string) []PacmanUpgrade {
	out := []PacmanUpgrade{}
	for _, line := range strings.Split(stdout, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) != 4 || fields[2] != "->" || !ValidPackageName(fields[0]) {
			continue
		}
		out = append(out, PacmanUpgrade{Name: fields[0], Current: fields[1], Available: fields[3]})
	}
	return out
}

func ParseTopProcesses(stdout string, limit int) []ProcessRSS {
	if limit <= 0 {
		limit = DefaultTopProcesses
	}
	if limit > MaxTopProcessLimit {
		limit = MaxTopProcessLimit
	}
	out := []ProcessRSS{}
	for _, line := range strings.Split(stdout, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		pid, errPID := strconv.Atoi(fields[0])
		rss, errRSS := strconv.ParseInt(fields[2], 10, 64)
		pct, errPct := strconv.ParseFloat(fields[3], 64)
		if errPID != nil || errRSS != nil || errPct != nil {
			continue
		}
		out = append(out, ProcessRSS{
			PID: pid, User: fields[1], RSSKiB: rss, MemPct: pct,
			Comm: TruncateText(strings.Join(fields[4:], " "), MaxProcessCommRunes),
		})
		if len(out) >= limit {
			break
		}
	}
	return out
}
