package tests

import (
	"context"
	"testing"
	"time"

	"agentos/core/funnel"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func r17HasAlert(gs map[string]any, kind, status, subject string) bool {
	alerts, _ := gs["governance_alerts"].([]map[string]any)
	for _, al := range alerts {
		if al["kind"] == kind && al["status"] == status && al["subject"] == subject {
			return true
		}
	}
	return false
}

func TestR17WakeupAlertsStopAndRestart(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Triggers[0].WakeupQuotaPerMin = 1000
	cfg.Triggers[0].WakeupTotalLimit = r17Ptr(5)
	cfg.Triggers[0].Budget.MaxWakeups = 1000
	cfg.Triggers[0].WakeupExhaustedMode = "stop"
	cfg.Budgets.WakeupWarnPercent = 80
	cfg.ApplyDefaults()
	a, starter := startCore(t, cfg)
	ev := &pb.Event{
		EventId: "evt-r17-wake", TouchpointId: "tp-fake", Source: "src", SchemaId: "src.e", SchemaVersion: "1",
		Cursor: 1, Priority: pb.Event_HIGH, Sensitivity: "S1", OccurredAtMs: time.Now().UnixMilli(),
		Payload: []byte(`{"id":"a1"}`), TraceId: "trace-r17-wake", EntityId: "e1", EventType: "src.created",
	}
	payload := map[string]any{"id": "a1"}
	for i := 0; i < 4; i++ {
		ok, taskID, _, err := a.Triggers.OnCandidate(context.Background(), ev, payload)
		if err != nil || !ok || taskID == "" {
			t.Fatalf("wakeup %d failed: ok=%v task=%q err=%v", i+1, ok, taskID, err)
		}
		if i < 3 && a.Funnel.Snapshot()[funnel.KeyWakeupLimitWarning] != 0 {
			t.Fatalf("warning emitted too early at %d", i+1)
		}
	}
	if a.Funnel.Snapshot()[funnel.KeyWakeupLimitWarning] < 1 {
		t.Fatalf("80%% warning missing: %v", a.Funnel.Snapshot())
	}
	gs := a.GovernanceStatus()
	if !r17HasAlert(gs, "wakeup_limit", "warning", "trg-src") {
		t.Fatalf("governance status warning missing: %v", gs)
	}
	ok, _, _, err := a.Triggers.OnCandidate(context.Background(), ev, payload)
	if err != nil || !ok {
		t.Fatalf("5th wakeup should reach limit: ok=%v err=%v", ok, err)
	}
	if a.Funnel.Snapshot()[funnel.KeyWakeupLimitExhausted] < 1 {
		t.Fatalf("exhausted counter missing at limit: %v", a.Funnel.Snapshot())
	}
	if !r17HasAlert(a.GovernanceStatus(), "wakeup_limit", "exhausted", "trg-src") {
		t.Fatalf("governance status exhausted missing")
	}
	ok, _, _, err = a.Triggers.OnCandidate(context.Background(), ev, payload)
	if err != nil || ok {
		t.Fatalf("6th wakeup must be blocked in stop mode: ok=%v err=%v", ok, err)
	}
	if starter.Count() != 5 {
		t.Fatalf("starter count=%d want 5", starter.Count())
	}
	if a.Funnel.Snapshot()[funnel.KeyWakeupLimitExhausted] != 1 {
		t.Fatalf("same-day exhausted alert must be deduped, got %v", a.Funnel.Snapshot())
	}
	audits, _ := a.Audit.List(0)
	warnAudits, exhaustAudits := 0, 0
	for _, rec := range audits {
		if rec.Decision == "wakeup_limit_warning" {
			warnAudits++
		}
		if rec.Decision == "wakeup_limit_exhausted" {
			exhaustAudits++
		}
	}
	if warnAudits != 1 || exhaustAudits != 1 {
		t.Fatalf("wakeup alert audits warn=%d exhausted=%d want 1/1", warnAudits, exhaustAudits)
	}
	events, _ := a.Store.ReadEventsAfter(0, 500)
	govEvents := 0
	for _, rec := range events {
		evp, eerr := rec.EventPB()
		if eerr == nil && evp.Source == "core-governance" && evp.EventType == "governance.wakeup_limit" {
			govEvents++
		}
	}
	if govEvents < 2 {
		t.Fatalf("governance wakeup events=%d want >=2", govEvents)
	}
	a.Stop()
	cfg2 := *cfg
	cfg2.GRPCListen = freeAddr(t)
	a2, starter2 := startCore(t, &cfg2)
	tr, found := a2.Triggers.Get("trg-src")
	if !found || tr.EffectiveWakeupTotalLimit() != 5 || tr.WakeupExhaustedMode != "stop" {
		t.Fatalf("policy mismatch after restart: found=%v tr=%+v", found, tr)
	}
	count, err := a2.Gov.WakeupTotalCount("trg-src")
	if err != nil || count != 5 {
		t.Fatalf("wakeup count after restart=%d err=%v want 5", count, err)
	}
	if !r17HasAlert(a2.GovernanceStatus(), "wakeup_limit", "exhausted", "trg-src") {
		t.Fatalf("restart must surface exhausted alert from persisted counter")
	}
	ok, _, _, err = a2.Triggers.OnCandidate(context.Background(), ev, payload)
	if err != nil || ok || starter2.Count() != 0 {
		t.Fatalf("restart must keep limit enforced: ok=%v count=%d err=%v", ok, starter2.Count(), err)
	}
}

func TestR17WakeupExhaustedModeContinue(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Triggers[0].WakeupQuotaPerMin = 1000
	cfg.Triggers[0].WakeupTotalLimit = r17Ptr(1)
	cfg.Triggers[0].Budget.MaxWakeups = 1000
	cfg.Triggers[0].WakeupExhaustedMode = "continue"
	cfg.ApplyDefaults()
	a, starter := startCore(t, cfg)
	ev := &pb.Event{
		EventId: "evt-r17-cont", TouchpointId: "tp-fake", Source: "src", SchemaId: "src.e", SchemaVersion: "1",
		Cursor: 2, Priority: pb.Event_NORMAL, Sensitivity: "S1", OccurredAtMs: time.Now().UnixMilli(),
		Payload: []byte(`{"id":"a2"}`), TraceId: "trace-r17-cont", EntityId: "e2", EventType: "src.created",
	}
	for i := 0; i < 2; i++ {
		ok, taskID, _, err := a.Triggers.OnCandidate(context.Background(), ev, map[string]any{"id": "a2"})
		if err != nil || !ok || taskID == "" {
			t.Fatalf("continue mode wakeup %d failed: ok=%v task=%q err=%v", i+1, ok, taskID, err)
		}
	}
	if starter.Count() != 2 {
		t.Fatalf("continue mode must keep creating tasks, count=%d", starter.Count())
	}
	if a.Funnel.Snapshot()[funnel.ReasonWakeupLimitOverrun] < 1 {
		t.Fatalf("overrun counter missing: %v", a.Funnel.Snapshot())
	}
	if !r17HasAlert(a.GovernanceStatus(), "wakeup_limit", "exhausted", "trg-src") {
		t.Fatalf("continue mode must still raise exhausted alert")
	}
}
