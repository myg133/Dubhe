package touchpoint

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/osops"
)

type osTestRunner struct {
	mu    sync.Mutex
	calls [][]string
	fn    func(name string, args []string) osops.CommandResult
}

func (r *osTestRunner) run(ctx context.Context, name string, args ...string) osops.CommandResult {
	r.mu.Lock()
	r.calls = append(r.calls, append([]string{name}, args...))
	fn := r.fn
	r.mu.Unlock()
	return fn(name, args)
}

func (r *osTestRunner) set(fn func(name string, args []string) osops.CommandResult) {
	r.mu.Lock()
	r.fn = fn
	r.mu.Unlock()
}

func (r *osTestRunner) Calls() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([][]string, 0, len(r.calls))
	for _, c := range r.calls {
		out = append(out, append([]string(nil), c...))
	}
	return out
}

func newOSTestTouchpoint(t *testing.T, sources []SourceConfig, now time.Time) (*Touchpoint, *osTestRunner) {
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
	runner := &osTestRunner{fn: func(string, []string) osops.CommandResult { return osops.CommandResult{} }}
	tp.osRunner = runner.run
	return tp, runner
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
	tp, runner := newOSTestTouchpoint(t, []SourceConfig{src}, now)
	var mu sync.Mutex
	failedList := ""
	cronState := "active"
	rsyslogState := "inactive"
	runner.set(func(name string, args []string) osops.CommandResult {
		mu.Lock()
		fl, cs, rs := failedList, cronState, rsyslogState
		mu.Unlock()
		if name != osops.PathSystemctl {
			return osops.CommandResult{ExitCode: 1}
		}
		if len(args) > 0 && args[0] == "list-units" {
			return osops.CommandResult{Stdout: fl}
		}
		if len(args) > 0 && args[0] == "show" {
			unit := args[1]
			active := cs
			sub := "running"
			if unit == "rsyslog.service" {
				active = rs
				if rs == "inactive" {
					sub = "dead"
				}
			}
			if active == "inactive" {
				sub = "dead"
			}
			return osops.CommandResult{Stdout: "LoadState=loaded\nActiveState=" + active + "\nSubState=" + sub + "\n"}
		}
		return osops.CommandResult{ExitCode: 1}
	})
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
	mu.Lock()
	rsyslogState = "active"
	mu.Unlock()
	tp.pollSystemdFailedSource(context.Background(), src)
	mu.Lock()
	rsyslogState = "inactive"
	mu.Unlock()
	tp.pollSystemdFailedSource(context.Background(), src)
	events, _ = tp.store.UnackedEvents()
	if len(events) != 2 {
		t.Fatalf("re-entering unhealthy state must emit a new event, got %d", len(events))
	}
	if events[0].DedupKey == events[1].DedupKey {
		t.Fatal("new failure episode must use a distinct dedup key")
	}
	mu.Lock()
	failedList = "ssh.service loaded failed failed OpenSSH server daemon\n"
	cronState = "active"
	rsyslogState = "active"
	mu.Unlock()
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

func TestJournalUnitPollerAbnormalRestartEvents(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	src := SourceConfig{
		Source: "os-journal", Kind: SourceKindJournalUnit, SchemaID: "os.service.abnormal_restart", SchemaVersion: "1",
		PriorityDefault: "NORMAL", Sensitivity: "S1", IntervalMs: 15000,
		Units: []string{"cron.service", "rsyslog.service"},
	}
	tp, runner := newOSTestTouchpoint(t, []SourceConfig{src}, now)
	src = tp.cfg.Sources[0]
	seed := `{"__CURSOR":"cur-0","__REALTIME_TIMESTAMP":"1800000000000000","UNIT":"cron.service","_COMM":"systemd","_PID":"1","MESSAGE":"Started cron.service - Regular background program processing daemon."}` + "\n"
	batch := `{"__CURSOR":"cur-1","__REALTIME_TIMESTAMP":"1800000001000000","UNIT":"cron.service","_COMM":"systemd","_PID":"1","MESSAGE":"Stopped cron.service."}` + "\n" +
		`{"__CURSOR":"cur-2","__REALTIME_TIMESTAMP":"1800000002000000","_SYSTEMD_UNIT":"cron.service","_COMM":"CRON","_PID":"999","MESSAGE":"cron log noise"}` + "\n" +
		`{"__CURSOR":"cur-3","__REALTIME_TIMESTAMP":"1800000003000000","UNIT":"cron.service","_COMM":"systemd","_PID":"1","MESSAGE":"Started cron.service - Regular background program processing daemon."}` + "\n" +
		`{"__CURSOR":"cur-4","__REALTIME_TIMESTAMP":"1800000004000000","UNIT":"cron.service","_COMM":"systemd","_PID":"1","MESSAGE":"cron.service: Scheduled restart job, restart counter is at 1."}` + "\n"
	var mu sync.Mutex
	nextBatch := ""
	runner.set(func(name string, args []string) osops.CommandResult {
		if name != osops.PathJournalctl {
			return osops.CommandResult{ExitCode: 1}
		}
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "--after-cursor=cur-0") {
			return osops.CommandResult{Stdout: batch}
		}
		if strings.Contains(joined, "--after-cursor=cur-4") {
			mu.Lock()
			out := nextBatch
			mu.Unlock()
			return osops.CommandResult{Stdout: out}
		}
		return osops.CommandResult{Stdout: seed}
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
	nextBatch = `{"__CURSOR":"cur-5","__REALTIME_TIMESTAMP":"1800000005000000","UNIT":"cron.service","_COMM":"systemd","_PID":"1","MESSAGE":"cron.service: Failed with result 'exit-code'."}` + "\n"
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
	foundCronUnitArg := false
	for _, call := range runner.Calls() {
		joined := strings.Join(call, " ")
		if strings.Contains(joined, "--after-cursor=cur-0") {
			foundAfterCursor = true
		}
		if strings.Contains(joined, "--unit cron.service") && strings.Contains(joined, "--unit rsyslog.service") {
			foundCronUnitArg = true
		}
	}
	if !foundAfterCursor || !foundCronUnitArg {
		t.Fatalf("journalctl invocation mismatch: %+v", runner.Calls())
	}
}
