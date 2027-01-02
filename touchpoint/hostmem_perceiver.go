package touchpoint

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"agentos/osops"
	"agentos/shared/sign"
)

const (
	SourceKindHostMemory              = "host-memory-poll"
	DefaultMemoryPollIntervalMs int64 = 15000
	DefaultMemoryWarnPct              = 75
	DefaultMemoryCriticalPct          = 90
	MeminfoPath                       = "/proc/meminfo"
	EventTypeMemoryWatermark          = "os.memory.watermark"
	EventTypeMemoryRecovered          = "os.memory.recovered"
	MemoryEntityID                    = "memory"
)

func applyHostMemoryDefaults(s *SourceConfig) {
	if s.Kind != SourceKindHostMemory {
		return
	}
	if s.IntervalMs == 0 {
		s.IntervalMs = DefaultMemoryPollIntervalMs
	}
	if s.WarnPct == 0 {
		s.WarnPct = DefaultMemoryWarnPct
	}
	if s.CriticalPct == 0 {
		s.CriticalPct = DefaultMemoryCriticalPct
	}
}

func validateSourceConfigs(sources []SourceConfig) error {
	for _, s := range sources {
		if err := validateSourceConfig(s); err != nil {
			return err
		}
	}
	return nil
}

func validateSourceConfig(s SourceConfig) error {
	switch s.Kind {
	case SourceKindSystemdFailed, SourceKindJournalUnit:
		return validateOSSource(s)
	case SourceKindHostMemory:
		return validateMemorySource(s)
	case SourceKindDesktopPresence:
		return validateDesktopSource(s)
	case SourceKindArmPowerNet, SourceKindArmCron:
		return validateArmSource(s)
	case SourceKindSimcloudInventory:
		return validateSimcloudSource(s)
	default:
		return nil
	}
}

func validateOSSource(s SourceConfig) error {
	if s.IntervalMs <= 0 {
		return fmt.Errorf("touchpoint: sources.%s interval_ms must be > 0", s.Source)
	}
	if s.Kind == SourceKindJournalUnit && len(s.Units) == 0 {
		return fmt.Errorf("touchpoint: sources.%s units is required for %s", s.Source, s.Kind)
	}
	for _, u := range s.Units {
		if !osops.ValidUnitName(u) {
			return fmt.Errorf("touchpoint: sources.%s invalid unit %q", s.Source, u)
		}
	}
	return nil
}

func validateMemorySource(s SourceConfig) error {
	if s.IntervalMs <= 0 {
		return fmt.Errorf("touchpoint: sources.%s interval_ms must be > 0", s.Source)
	}
	if s.WarnPct < 1 || s.WarnPct >= s.CriticalPct || s.CriticalPct > 100 {
		return fmt.Errorf("touchpoint: sources.%s invalid memory thresholds warn_pct=%d critical_pct=%d", s.Source, s.WarnPct, s.CriticalPct)
	}
	return nil
}

type memorySample struct {
	TotalKiB     int64
	AvailableKiB int64
	SwapTotalKiB int64
	SwapFreeKiB  int64
	UsedPct      float64
	SwapUsedPct  float64
}

func parseMeminfo(text string) (memorySample, bool) {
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
		return memorySample{}, false
	}
	avail := vals["MemAvailable"]
	if avail <= 0 {
		avail = vals["MemFree"]
	}
	return memorySample{
		TotalKiB: total, AvailableKiB: avail,
		SwapTotalKiB: vals["SwapTotal"], SwapFreeKiB: vals["SwapFree"],
		UsedPct: osops.UsedPct(total, avail), SwapUsedPct: osops.PercentOf(vals["SwapTotal"]-vals["SwapFree"], vals["SwapTotal"]),
	}, true
}

func memoryLevel(usedPct float64, warnPct, criticalPct int) string {
	if usedPct >= float64(criticalPct) {
		return "critical"
	}
	if usedPct >= float64(warnPct) {
		return "warn"
	}
	return "ok"
}

func memoryEventPayload(evType, level string, sample memorySample, src SourceConfig) map[string]any {
	return map[string]any{
		"type": evType, "level": level, "health": level, "status": level,
		"entity_type": MemoryEntityID,
		"used_pct":    sample.UsedPct, "total_kib": sample.TotalKiB, "available_kib": sample.AvailableKiB,
		"swap_total_kib": sample.SwapTotalKiB, "swap_free_kib": sample.SwapFreeKiB, "swap_used_pct": sample.SwapUsedPct,
		"warn_pct": src.WarnPct, "critical_pct": src.CriticalPct,
	}
}

func (t *Touchpoint) observeMemory(src SourceConfig, raw string, nowMs int64) {
	sample, ok := parseMeminfo(raw)
	if !ok {
		return
	}
	level := memoryLevel(sample.UsedPct, src.WarnPct, src.CriticalPct)
	kvKey := "perceiver:" + src.Source + ":mem_level"
	prev, _ := t.store.GetKV(kvKey)
	if level == "ok" {
		if prev == "warn" || prev == "critical" {
			payload := memoryEventPayload(EventTypeMemoryRecovered, "ok", sample, src)
			dedup := sign.DigestBytes([]byte(fmt.Sprintf("%s|%s|%s|%d", src.Source, EventTypeMemoryRecovered, prev, nowMs)))
			t.appendOSSourceEvent(src, t.buildOSSourceEvent(src, EventTypeMemoryRecovered, MemoryEntityID, nowMs, payload, dedup))
		}
		_ = t.store.PutKV(kvKey, "ok")
		return
	}
	if prev == level {
		return
	}
	payload := memoryEventPayload(EventTypeMemoryWatermark, level, sample, src)
	dedup := sign.DigestBytes([]byte(fmt.Sprintf("%s|%s|%s|%.1f|%d", src.Source, EventTypeMemoryWatermark, level, sample.UsedPct, nowMs)))
	t.appendOSSourceEvent(src, t.buildOSSourceEvent(src, EventTypeMemoryWatermark, MemoryEntityID, nowMs, payload, dedup))
	_ = t.store.PutKV(kvKey, level)
}

func (t *Touchpoint) pollHostMemorySource(_ context.Context, src SourceConfig) {
	raw, err := os.ReadFile(MeminfoPath)
	if err != nil {
		return
	}
	t.observeMemory(src, string(raw), t.now().UnixMilli())
}
