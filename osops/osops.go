package osops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	PathSystemctl  = "/usr/bin/systemctl"
	PathJournalctl = "/usr/bin/journalctl"
	PathDF         = "/usr/bin/df"
	PathFree       = "/usr/bin/free"
	PathSudo       = "/usr/bin/sudo"

	DefaultJournalLimit                = 50
	MaxJournalLimit                    = 200
	DefaultJournalWindowMs       int64 = 15 * 60 * 1000
	MaxJournalWindowMs           int64 = 24 * 3600 * 1000
	MaxJournalMessageRunes             = 512
	RestartIdempotencyTTLMs      int64 = 10 * 60 * 1000
	MaxRestartIdempotencyEntries       = 256
)

var unitNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@:-]{0,127}$`)
var idempotencyKeyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:@-]{0,127}$`)

type CommandResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Err      error
}

type Runner func(ctx context.Context, name string, args ...string) CommandResult

func ExecRunner(ctx context.Context, name string, args ...string) CommandResult {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := CommandResult{Stdout: stdout.String(), Stderr: strings.TrimSpace(stderr.String())}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
			res.Err = err
		}
	}
	return res
}

func (r CommandResult) Failed() bool {
	return r.Err != nil || r.ExitCode != 0
}

func (r CommandResult) ErrorText() string {
	if r.Err != nil {
		return r.Err.Error()
	}
	if r.Stderr != "" {
		return r.Stderr
	}
	return fmt.Sprintf("exit code %d", r.ExitCode)
}

func ValidUnitName(unit string) bool {
	return unitNamePattern.MatchString(unit)
}

func ValidIdempotencyKey(key string) bool {
	return idempotencyKeyPattern.MatchString(key)
}

func IsRestartAllowed(unit string) bool {
	switch unit {
	case "cron.service", "rsyslog.service":
		return true
	}
	return false
}

func RestartWhitelist() []string {
	return []string{"cron.service", "rsyslog.service"}
}

func TruncateText(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes]) + "…"
}

type FailedUnit struct {
	Unit        string `json:"unit"`
	LoadState   string `json:"load_state"`
	ActiveState string `json:"active_state"`
	SubState    string `json:"sub_state"`
	Description string `json:"description"`
}

func ParseFailedUnits(stdout string) []FailedUnit {
	out := []FailedUnit{}
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 || !ValidUnitName(fields[0]) || !strings.Contains(fields[0], ".") {
			continue
		}
		out = append(out, FailedUnit{
			Unit:        fields[0],
			LoadState:   fields[1],
			ActiveState: fields[2],
			SubState:    fields[3],
			Description: strings.Join(fields[4:], " "),
		})
	}
	return out
}

func ParseShowOutput(stdout string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	return out
}

type JournalRecord struct {
	Cursor      string
	TimestampUs int64
	TimestampMs int64
	Unit        string
	Comm        string
	PID         string
	Identifier  string
	Priority    string
	Message     string
}

type JournalEntry struct {
	TimestampMs int64  `json:"timestamp_ms"`
	Unit        string `json:"unit"`
	Identifier  string `json:"identifier"`
	Priority    string `json:"priority"`
	Message     string `json:"message"`
}

type journalRaw struct {
	Cursor      string          `json:"__CURSOR"`
	Realtime    string          `json:"__REALTIME_TIMESTAMP"`
	Unit        string          `json:"UNIT"`
	SystemdUnit string          `json:"_SYSTEMD_UNIT"`
	Comm        string          `json:"_COMM"`
	PID         string          `json:"_PID"`
	Identifier  string          `json:"SYSLOG_IDENTIFIER"`
	Priority    string          `json:"PRIORITY"`
	Message     json.RawMessage `json:"MESSAGE"`
}

func decodeJournalMessage(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var nums []int
	if err := json.Unmarshal(raw, &nums); err == nil {
		b := make([]byte, 0, len(nums))
		for _, n := range nums {
			if n >= 0 && n < 256 {
				b = append(b, byte(n))
			}
		}
		return string(b)
	}
	var arr []byte
	if err := json.Unmarshal(raw, &arr); err == nil {
		return string(arr)
	}
	return ""
}

func ParseJournalRecords(stdout string) []JournalRecord {
	out := []JournalRecord{}
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] != '{' {
			continue
		}
		var raw journalRaw
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			continue
		}
		tsUs, _ := strconv.ParseInt(raw.Realtime, 10, 64)
		unit := raw.Unit
		if unit == "" {
			unit = raw.SystemdUnit
		}
		identifier := raw.Identifier
		if identifier == "" {
			identifier = raw.Comm
		}
		out = append(out, JournalRecord{
			Cursor:      raw.Cursor,
			TimestampUs: tsUs,
			TimestampMs: tsUs / 1000,
			Unit:        unit,
			Comm:        raw.Comm,
			PID:         raw.PID,
			Identifier:  identifier,
			Priority:    raw.Priority,
			Message:     TruncateText(decodeJournalMessage(raw.Message), MaxJournalMessageRunes),
		})
	}
	return out
}

func ToJournalEntry(rec JournalRecord) JournalEntry {
	return JournalEntry{
		TimestampMs: rec.TimestampMs,
		Unit:        rec.Unit,
		Identifier:  rec.Identifier,
		Priority:    rec.Priority,
		Message:     rec.Message,
	}
}

func ParseDFRoot(stdout string) map[string]string {
	out := map[string]string{}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		fields := strings.Fields(strings.TrimSpace(lines[i]))
		if len(fields) < 6 || !strings.HasPrefix(fields[0], "/") {
			continue
		}
		out["filesystem"] = fields[0]
		out["size"] = fields[1]
		out["used"] = fields[2]
		out["avail"] = fields[3]
		out["use_percent"] = fields[4]
		out["mounted_on"] = strings.Join(fields[5:], " ")
		return out
	}
	return out
}

func ParseFreeOutput(stdout string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(stdout, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "Mem:":
			if len(fields) >= 7 {
				out["total_kib"] = fields[1]
				out["used_kib"] = fields[2]
				out["free_kib"] = fields[3]
				out["shared_kib"] = fields[4]
				out["buff_cache_kib"] = fields[5]
				out["available_kib"] = fields[6]
			}
		case "Swap:":
			if len(fields) >= 4 {
				out["swap_total_kib"] = fields[1]
				out["swap_used_kib"] = fields[2]
				out["swap_free_kib"] = fields[3]
			}
		}
	}
	return out
}
