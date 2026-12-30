package touchpoint

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func meminfoText(total, available, swapTotal, swapFree int64) string {
	return "MemTotal: " + strconv.FormatInt(total, 10) + " kB\nMemFree: 1000 kB\nMemAvailable: " + strconv.FormatInt(available, 10) + " kB\nSwapTotal: " + strconv.FormatInt(swapTotal, 10) + " kB\nSwapFree: " + strconv.FormatInt(swapFree, 10) + " kB\n"
}

func TestMemorySourceConfigDefaultsAndValidation(t *testing.T) {
	cfg := &Config{
		TouchpointID: "tp-mem-cfg", OwnerDept: "it-ops", CoreAddr: "127.0.0.1:7443",
		DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:9/mcp",
		Transport: TransportConfig{Mode: "dev_plaintext"},
		Sources:   []SourceConfig{{Source: "os-mem", Kind: SourceKindHostMemory}},
	}
	cfg.ApplyDefaults()
	src := cfg.Sources[0]
	if src.IntervalMs != DefaultMemoryPollIntervalMs || src.WarnPct != DefaultMemoryWarnPct || src.CriticalPct != DefaultMemoryCriticalPct {
		t.Fatalf("memory source defaults mismatch: %+v", src)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid memory source rejected: %v", err)
	}
	bad := &Config{
		TouchpointID: "tp-mem-cfg2", OwnerDept: "it-ops", CoreAddr: "127.0.0.1:7443",
		DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:9/mcp",
		Transport: TransportConfig{Mode: "dev_plaintext"},
		Sources:   []SourceConfig{{Source: "os-mem", Kind: SourceKindHostMemory, WarnPct: 95, CriticalPct: 90}},
	}
	bad.ApplyDefaults()
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "invalid memory thresholds") {
		t.Fatalf("warn>=critical must be rejected: %v", err)
	}
	badInterval := &Config{
		TouchpointID: "tp-mem-cfg3", OwnerDept: "it-ops", CoreAddr: "127.0.0.1:7443",
		DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:9/mcp",
		Transport: TransportConfig{Mode: "dev_plaintext"},
		Sources:   []SourceConfig{{Source: "os-mem", Kind: SourceKindHostMemory, IntervalMs: -1}},
	}
	badInterval.ApplyDefaults()
	if err := badInterval.Validate(); err == nil || !strings.Contains(err.Error(), "interval_ms") {
		t.Fatalf("negative interval must be rejected: %v", err)
	}
}

func TestParseMeminfo(t *testing.T) {
	sample, ok := parseMeminfo(meminfoText(8028896, 1834244, 8388600, 6660156))
	if !ok || sample.TotalKiB != 8028896 || sample.AvailableKiB != 1834244 || sample.UsedPct != 77.2 || sample.SwapUsedPct != 20.6 {
		t.Fatalf("meminfo parse mismatch: %+v ok=%v", sample, ok)
	}
	fallback, ok := parseMeminfo("MemTotal: 1000 kB\nMemFree: 400 kB\n")
	if !ok || fallback.AvailableKiB != 400 || fallback.UsedPct != 60 || fallback.SwapUsedPct != 0 {
		t.Fatalf("meminfo fallback mismatch: %+v ok=%v", fallback, ok)
	}
	if _, ok := parseMeminfo("garbage"); ok {
		t.Fatal("garbage meminfo must fail closed")
	}
	if memoryLevel(77.2, 75, 90) != "warn" || memoryLevel(95, 75, 90) != "critical" || memoryLevel(10, 75, 90) != "ok" {
		t.Fatal("memory level thresholds mismatch")
	}
}

func TestMemoryPollerWatermarkAndRecovery(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	src := SourceConfig{
		Source: "os-mem", Kind: SourceKindHostMemory, SchemaID: "os.memory", SchemaVersion: "1",
		PriorityDefault: "NORMAL", Sensitivity: "S1",
	}
	tp, _ := newOSTestTouchpoint(t, []SourceConfig{src}, now)
	src = tp.cfg.Sources[0]
	nowMs := now.UnixMilli()
	tp.observeMemory(src, meminfoText(8028896, 1834244, 8388600, 6660156), nowMs)
	events, err := tp.store.UnackedEvents()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("first warn observation must emit 1 event, got %d", len(events))
	}
	ev := events[0]
	if ev.EventType != EventTypeMemoryWatermark || ev.EntityId != MemoryEntityID || ev.SchemaId != "os.memory" || ev.Sensitivity != "S1" {
		t.Fatalf("unexpected memory event header: %+v", ev)
	}
	payload := unackedPayload(t, ev.Payload)
	if payload["type"] != EventTypeMemoryWatermark || payload["level"] != "warn" || payload["health"] != "warn" || payload["status"] != "warn" {
		t.Fatalf("unexpected warn payload: %+v", payload)
	}
	if payload["used_pct"] != 77.2 || payload["warn_pct"] != float64(75) || payload["critical_pct"] != float64(90) {
		t.Fatalf("unexpected memory metrics: %+v", payload)
	}
	tp.observeMemory(src, meminfoText(8028896, 1834244, 8388600, 6660156), nowMs+1000)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 1 {
		t.Fatalf("same warn level must not re-emit, got %d", len(events))
	}
	tp.observeMemory(src, meminfoText(8028896, 400000, 8388600, 6660156), nowMs+2000)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 2 {
		t.Fatalf("critical escalation must emit a new event, got %d", len(events))
	}
	if p := unackedPayload(t, events[1].Payload); p["level"] != "critical" || p["used_pct"] != 95.0 {
		t.Fatalf("unexpected critical payload: %+v", p)
	}
	tp.observeMemory(src, meminfoText(8028896, 400000, 8388600, 6660156), nowMs+3000)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 2 {
		t.Fatalf("same critical level must not re-emit, got %d", len(events))
	}
	tp.observeMemory(src, meminfoText(8028896, 5000000, 8388600, 6660156), nowMs+4000)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 3 {
		t.Fatalf("recovery must emit os.memory.recovered, got %d", len(events))
	}
	rec := events[2]
	if rec.EventType != EventTypeMemoryRecovered || rec.EntityId != MemoryEntityID {
		t.Fatalf("unexpected recovery event: %+v", rec)
	}
	if p := unackedPayload(t, rec.Payload); p["level"] != "ok" || p["health"] != "ok" || p["type"] != EventTypeMemoryRecovered {
		t.Fatalf("unexpected recovery payload: %+v", p)
	}
	tp.observeMemory(src, meminfoText(8028896, 5000000, 8388600, 6660156), nowMs+5000)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 3 {
		t.Fatalf("stable ok must not re-emit, got %d", len(events))
	}
	tp.observeMemory(src, meminfoText(8028896, 1834244, 8388600, 6660156), nowMs+6000)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 4 {
		t.Fatalf("re-entering warn must emit a new watermark event, got %d", len(events))
	}
	seen := map[string]bool{}
	for _, e := range events {
		if e.DedupKey == "" || seen[e.DedupKey] {
			t.Fatalf("memory events must have distinct non-empty dedup keys: %+v", events)
		}
		seen[e.DedupKey] = true
	}
	if lvl, ok := tp.store.GetKV("perceiver:os-mem:mem_level"); !ok || lvl != "warn" {
		t.Fatalf("memory level KV state mismatch: %q ok=%v", lvl, ok)
	}
}
