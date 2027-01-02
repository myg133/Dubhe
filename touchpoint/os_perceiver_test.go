package touchpoint

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/osops"
)

type fakeOSSystem struct {
	mu         sync.Mutex
	failed     []osops.FailedUnit
	failedErr  error
	units      map[string]osops.UnitDetail
	journalFn  func(q osops.JournalQuery) ([]osops.JournalRecord, error)
	journalLog []osops.JournalQuery
}

func newFakeOSSystem() *fakeOSSystem {
	return &fakeOSSystem{units: map[string]osops.UnitDetail{}}
}

func (f *fakeOSSystem) setFailed(units []osops.FailedUnit) {
	f.mu.Lock()
	f.failed = units
	f.mu.Unlock()
}

func (f *fakeOSSystem) setUnit(unit, load, active, sub string) {
	f.mu.Lock()
	f.units[unit] = osops.UnitDetail{Unit: unit, LoadState: load, ActiveState: active, SubState: sub, IsActive: active}
	f.mu.Unlock()
}

func (f *fakeOSSystem) setJournal(fn func(q osops.JournalQuery) ([]osops.JournalRecord, error)) {
	f.mu.Lock()
	f.journalFn = fn
	f.mu.Unlock()
}

func (f *fakeOSSystem) Queries() []osops.JournalQuery {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]osops.JournalQuery(nil), f.journalLog...)
}

func (f *fakeOSSystem) QueryJournal(ctx context.Context, q osops.JournalQuery) ([]osops.JournalRecord, error) {
	f.mu.Lock()
	f.journalLog = append(f.journalLog, q)
	fn := f.journalFn
	f.mu.Unlock()
	if fn == nil {
		return nil, nil
	}
	return fn(q)
}

func (f *fakeOSSystem) UnitStatus(ctx context.Context, unit string) (osops.UnitDetail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.units[unit]
	if !ok {
		return osops.UnitDetail{}, errors.New("unit not found")
	}
	return d, nil
}

func (f *fakeOSSystem) FailedUnits(ctx context.Context) ([]osops.FailedUnit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failedErr != nil {
		return nil, f.failedErr
	}
	return append([]osops.FailedUnit(nil), f.failed...), nil
}

func (f *fakeOSSystem) ServiceUnits(ctx context.Context) ([]osops.ServiceUnit, error) {
	return nil, nil
}

func (f *fakeOSSystem) HostDisk(ctx context.Context) (map[string]string, error) {
	return nil, nil
}

func (f *fakeOSSystem) HostMemory(ctx context.Context) (osops.MemoryInfo, error) {
	return osops.MemoryInfo{}, nil
}

func (f *fakeOSSystem) TopProcesses(ctx context.Context, limit int) ([]osops.ProcessRSS, error) {
	return nil, nil
}

func (f *fakeOSSystem) PacmanInstalled(ctx context.Context) ([]osops.PacmanPackage, error) {
	return nil, nil
}

func (f *fakeOSSystem) PacmanInfo(ctx context.Context, pkg string) (map[string]string, error) {
	return nil, nil
}

func (f *fakeOSSystem) PacmanSearch(ctx context.Context, query string) ([]osops.PacmanPackage, error) {
	return nil, nil
}

func (f *fakeOSSystem) PacmanUpgrades(ctx context.Context) ([]osops.PacmanUpgrade, error) {
	return nil, nil
}

func newOSTestTouchpoint(t *testing.T, sources []SourceConfig, now time.Time) (*Touchpoint, *fakeOSSystem) {
	t.Helper()
	srcCopy := append([]SourceConfig(nil), sources...)
	cfg := &Config{
		TouchpointID: "tp-os", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:9/mcp",
		Sources: srcCopy, Transport: TransportConfig{Mode: "dev_plaintext"},
		EventLogMaxEvents: 100, MaxUnackedQueue: 100,
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate test config: %v", err)
	}
	st, err := OpenStore(filepath.Join(cfg.DataDir, "touchpoint.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	tp := &Touchpoint{cfg: cfg, store: st, now: func() time.Time { return now }}
	tp.ch.init()
	sys := newFakeOSSystem()
	tp.osSystem = sys
	return tp, sys
}

func unackedPayload(t *testing.T, evPayload []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(evPayload, &m); err != nil {
		t.Fatalf("payload decode: %v", err)
	}
	return m
}

func TestOSSourceConfigDefaultsAndValidation(t *testing.T) {
	valid := &Config{
		TouchpointID: "tp-os-cfg", OwnerDept: "it-ops", CoreAddr: "127.0.0.1:7443",
		DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:9/mcp",
		Transport: TransportConfig{Mode: "dev_plaintext"},
		Sources: []SourceConfig{
			{Source: "os-systemd", Kind: SourceKindSystemdFailed, Units: []string{"cron.service", "rsyslog.service"}},
			{Source: "os-journal", Kind: SourceKindJournalUnit, Units: []string{"cron.service", "rsyslog.service"}},
		},
	}
	valid.ApplyDefaults()
	if valid.Sources[0].IntervalMs != DefaultOSPollIntervalMs || valid.Sources[1].IntervalMs != DefaultOSPollIntervalMs {
		t.Fatalf("OS source interval default mismatch: %+v", valid.Sources)
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid OS sources rejected: %v", err)
	}
	missingUnits := &Config{
		TouchpointID: "tp-os-cfg2", OwnerDept: "it-ops", CoreAddr: "127.0.0.1:7443",
		DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:9/mcp",
		Transport: TransportConfig{Mode: "dev_plaintext"},
		Sources:   []SourceConfig{{Source: "os-journal", Kind: SourceKindJournalUnit}},
	}
	missingUnits.ApplyDefaults()
	if err := missingUnits.Validate(); err == nil || !strings.Contains(err.Error(), "units is required") {
		t.Fatalf("journal source without units must be rejected: %v", err)
	}
	badUnit := &Config{
		TouchpointID: "tp-os-cfg3", OwnerDept: "it-ops", CoreAddr: "127.0.0.1:7443",
		DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:9/mcp",
		Transport: TransportConfig{Mode: "dev_plaintext"},
		Sources:   []SourceConfig{{Source: "os-systemd", Kind: SourceKindSystemdFailed, Units: []string{"bad unit"}}},
	}
	badUnit.ApplyDefaults()
	if err := badUnit.Validate(); err == nil || !strings.Contains(err.Error(), "invalid unit") {
		t.Fatalf("invalid unit name must be rejected: %v", err)
	}
}

func TestSystemdFailedPollerEventsAndDeduplication(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	src := SourceConfig{
		Source: "os-systemd", Kind: SourceKindSystemdFailed, SchemaID: "os.unit.failed", SchemaVersion: "1",
		PriorityDefault: "HIGH", Sensitivity: "S1", IntervalMs: 15000,
		Units: []string{"cron.service", "rsyslog.service"},
	}
	tp, sys := newOSTestTouchpoint(t, []SourceConfig{src}, now)
	sys.setUnit("cron.service", "loaded", "active", "running")
	sys.setUnit("rsyslog.service", "loaded", "inactive", "dead")
	src = tp.cfg.Sources[0]
	tp.pollSystemdFailedSource(context.Background(), src)
	events, err := tp.store.UnackedEvents()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("expected 1 event after inactive rsyslog, got %d", len(events))
	}
	ev := events[0]
	if ev.EventType != EventTypeUnitFailed || ev.EntityId != "rsyslog.service" || ev.SchemaId != "os.unit.failed" || ev.SchemaVersion != "1" {
		t.Fatalf("unexpected event header: %+v", ev)
	}
	if ev.Sensitivity != "S1" || ev.Priority.String() != "HIGH" || ev.DedupKey == "" || ev.Cursor != 1 {
		t.Fatalf("unexpected event contract fields: %+v", ev)
	}
	payload := unackedPayload(t, ev.Payload)
	if payload["type"] != EventTypeUnitFailed || payload["reason"] != "monitored_unit_inactive" || payload["active_state"] != "inactive" || payload["unit"] != "rsyslog.service" {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	tp.pollSystemdFailedSource(context.Background(), src)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 1 {
		t.Fatalf("same unhealthy episode must not emit duplicate events, got %d", len(events))
	}
	sys.setUnit("rsyslog.service", "loaded", "active", "running")
	tp.pollSystemdFailedSource(context.Background(), src)
	sys.setUnit("rsyslog.service", "loaded", "inactive", "dead")
	tp.pollSystemdFailedSource(context.Background(), src)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 2 {
		t.Fatalf("re-entering unhealthy state must emit a new event, got %d", len(events))
	}
	if events[0].DedupKey == events[1].DedupKey {
		t.Fatal("new failure episode must use a distinct dedup key")
	}
	sys.setFailed([]osops.FailedUnit{{Unit: "ssh.service", LoadState: "loaded", ActiveState: "failed", SubState: "failed", Description: "OpenSSH server daemon"}})
	sys.setUnit("cron.service", "loaded", "active", "running")
	sys.setUnit("rsyslog.service", "loaded", "active", "running")
	tp.pollSystemdFailedSource(context.Background(), src)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 3 {
		t.Fatalf("failed unit list must emit os.unit.failed, got %d events", len(events))
	}
	last := events[2]
	lastPayload := unackedPayload(t, last.Payload)
	if last.EntityId != "ssh.service" || lastPayload["reason"] != "systemd_failed" || lastPayload["active_state"] != "failed" {
		t.Fatalf("unexpected failed unit event: %+v payload=%+v", last, lastPayload)
	}
}

func journalRecord(cursor string, tsMs int64, unit, comm, pid, msg string) osops.JournalRecord {
	return osops.JournalRecord{
		Cursor: cursor, TimestampUs: tsMs * 1000, TimestampMs: tsMs,
		Unit: unit, Comm: comm, PID: pid, Identifier: comm, Priority: "6", Message: msg,
	}
}

func TestJournalUnitPollerAbnormalRestartEvents(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	src := SourceConfig{
		Source: "os-journal", Kind: SourceKindJournalUnit, SchemaID: "os.service.abnormal_restart", SchemaVersion: "1",
		PriorityDefault: "NORMAL", Sensitivity: "S1", IntervalMs: 15000,
		Units: []string{"cron.service", "rsyslog.service"},
	}
	tp, sys := newOSTestTouchpoint(t, []SourceConfig{src}, now)
	src = tp.cfg.Sources[0]
	seed := journalRecord("cur-0", 1_800_000_000_000, "cron.service", "systemd", "1", "Started cron.service - Regular background program processing daemon.")
	batch := []osops.JournalRecord{
		journalRecord("cur-1", 1_800_000_001_000, "cron.service", "systemd", "1", "Stopped cron.service."),
		journalRecord("cur-2", 1_800_000_002_000, "cron.service", "CRON", "999", "cron log noise"),
		journalRecord("cur-3", 1_800_000_003_000, "cron.service", "systemd", "1", "Started cron.service - Regular background program processing daemon."),
		journalRecord("cur-4", 1_800_000_004_000, "cron.service", "systemd", "1", "cron.service: Scheduled restart job, restart counter is at 1."),
	}
	var mu sync.Mutex
	nextBatch := []osops.JournalRecord(nil)
	sys.setJournal(func(q osops.JournalQuery) ([]osops.JournalRecord, error) {
		switch q.AfterCursor {
		case "":
			return []osops.JournalRecord{seed}, nil
		case "cur-0":
			return batch, nil
		case "cur-4":
			mu.Lock()
			out := append([]osops.JournalRecord(nil), nextBatch...)
			mu.Unlock()
			return out, nil
		default:
			return nil, nil
		}
	})
	tp.pollJournalUnitSource(context.Background(), src)
	events, _ := tp.store.UnackedEvents()
	if len(events) != 0 {
		t.Fatalf("seed poll must not emit events, got %d", len(events))
	}
	if cur, ok := tp.store.GetKV("perceiver:os-journal:journal_cursor"); !ok || cur != "cur-0" {
		t.Fatalf("journal cursor seed mismatch: %q ok=%v", cur, ok)
	}
	tp.pollJournalUnitSource(context.Background(), src)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 3 {
		t.Fatalf("expected 3 journal events, got %d", len(events))
	}
	reasons := []string{"unexpected_stop", "started_after_stop", "scheduled_restart"}
	for i, ev := range events {
		if ev.EventType != EventTypeServiceAbnormalRestart || ev.EntityId != "cron.service" || ev.SchemaId != "os.service.abnormal_restart" || ev.SchemaVersion != "1" {
			t.Fatalf("event %d header mismatch: %+v", i, ev)
		}
		payload := unackedPayload(t, ev.Payload)
		if payload["type"] != EventTypeServiceAbnormalRestart || payload["reason"] != reasons[i] || payload["unit"] != "cron.service" {
			t.Fatalf("event %d payload mismatch: %+v", i, payload)
		}
		if ev.Sensitivity != "S1" || ev.DedupKey == "" {
			t.Fatalf("event %d contract fields mismatch: %+v", i, ev)
		}
	}
	if events[0].OccurredAtMs != 1_800_000_001_000 || events[1].OccurredAtMs != 1_800_000_003_000 {
		t.Fatalf("journal occurred_at_ms mismatch: %d %d", events[0].OccurredAtMs, events[1].OccurredAtMs)
	}
	if events[0].DedupKey == events[1].DedupKey || events[1].DedupKey == events[2].DedupKey {
		t.Fatal("journal events must have distinct dedup keys")
	}
	if cur, _ := tp.store.GetKV("perceiver:os-journal:journal_cursor"); cur != "cur-4" {
		t.Fatalf("journal cursor must advance to cur-4, got %q", cur)
	}
	tp.pollJournalUnitSource(context.Background(), src)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 3 {
		t.Fatalf("empty poll must not emit duplicate events, got %d", len(events))
	}
	mu.Lock()
	nextBatch = []osops.JournalRecord{journalRecord("cur-5", 1_800_000_005_000, "cron.service", "systemd", "1", "cron.service: Failed with result 'exit-code'.")}
	mu.Unlock()
	tp.pollJournalUnitSource(context.Background(), src)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 4 {
		t.Fatalf("failed result must emit process_failed event, got %d", len(events))
	}
	lastPayload := unackedPayload(t, events[3].Payload)
	if lastPayload["reason"] != "process_failed" {
		t.Fatalf("unexpected final reason: %+v", lastPayload)
	}
	foundAfterCursor := false
	foundUnits := false
	for _, q := range sys.Queries() {
		if q.AfterCursor == "cur-0" {
			foundAfterCursor = true
		}
		if len(q.Units) == 2 && q.Units[0] == "cron.service" && q.Units[1] == "rsyslog.service" {
			foundUnits = true
		}
	}
	if !foundAfterCursor || !foundUnits {
		t.Fatalf("journal query mismatch: %+v", sys.Queries())
	}
}
