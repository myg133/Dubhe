package funnel

import (
	"strings"
	"testing"
	"time"

	"agentos/core/config"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func ev(source, eventType string, payload map[string]any, prio pb.Event_Priority, sens string) (*pb.Event, map[string]any) {
	return &pb.Event{Source: source, EventType: eventType, Priority: prio, Sensitivity: sens}, payload
}

func TestFunnelRulesThresholdAndCounters(t *testing.T) {
	cfg := config.FunnelConfig{
		Rules: []config.FunnelRule{
			{ID: "src-x", Source: "src", EventType: "x.raised", Field: "payload.severity", Op: "lte", Value: 2},
		},
	}
	e := New(cfg)

	pass, reason := e.Evaluate(ev("src", "x.raised", map[string]any{"severity": float64(1)}, pb.Event_HIGH, "S1"))
	if !pass || reason != "" {
		t.Fatalf("severity 1 should pass, got pass=%v reason=%s", pass, reason)
	}

	pass, reason = e.Evaluate(ev("src", "x.raised", map[string]any{"severity": float64(3)}, pb.Event_NORMAL, "S1"))
	if pass || reason != ReasonThresholdNotMet {
		t.Fatalf("severity 3 should be dropped by threshold, got pass=%v reason=%s", pass, reason)
	}

	pass, reason = e.Evaluate(ev("src", "other.event", map[string]any{"severity": float64(1)}, pb.Event_HIGH, "S1"))
	if pass || reason != ReasonNoRuleMatch {
		t.Fatalf("unmatched event should be dropped by rule filter, got pass=%v reason=%s", pass, reason)
	}

	pass, reason = e.Evaluate(ev("other-src", "x.raised", map[string]any{"severity": float64(1)}, pb.Event_HIGH, "S1"))
	if pass || reason != ReasonNoRuleMatch {
		t.Fatalf("unmatched source should be dropped, got pass=%v reason=%s", pass, reason)
	}
	snap := e.Snapshot()
	if snap[KeyL1Entered] != 4 || snap[KeyL1Passed] != 1 ||
		snap["dropped_"+ReasonThresholdNotMet] != 1 || snap["dropped_"+ReasonNoRuleMatch] != 2 {
		t.Fatalf("unexpected counters: %v", snap)
	}

	e2 := New(config.FunnelConfig{Rules: []config.FunnelRule{
		{ID: "src-x", Source: "src", EventType: "x.raised", Field: "payload.severity", Op: "lte", Value: 3},
	}})
	if pass, reason := e2.Evaluate(ev("src", "x.raised", map[string]any{"severity": float64(3)}, pb.Event_NORMAL, "S1")); !pass {
		t.Fatalf("configured threshold 3 should pass severity 3, got %s", reason)
	}
}

func TestFunnelStormSuppression(t *testing.T) {
	e := New(config.FunnelConfig{
		Rules: []config.FunnelRule{{ID: "all", Source: "src", EventType: "noise.tick"}},
		Storm: config.StormConfig{WindowMs: 1000, MaxPerWindow: 2},
	})
	now := time.Unix(1000, 0)
	e.SetClock(func() time.Time { return now })

	passCount, stormDrops := 0, 0
	for i := 0; i < 5; i++ {
		pass, reason := e.Evaluate(ev("src", "noise.tick", map[string]any{}, pb.Event_LOW, "S1"))
		if pass {
			passCount++
		} else if reason == ReasonStormSuppressed {
			stormDrops++
		} else {
			t.Fatalf("unexpected drop reason %s", reason)
		}
		now = now.Add(10 * time.Millisecond)
	}
	if passCount != 2 || stormDrops != 3 {
		t.Fatalf("expected 2 pass + 3 storm drops within window, got pass=%d storm=%d", passCount, stormDrops)
	}

	now = now.Add(1200 * time.Millisecond)
	if pass, reason := e.Evaluate(ev("src", "noise.tick", map[string]any{}, pb.Event_LOW, "S1")); !pass {
		t.Fatalf("after window should pass again, got %s", reason)
	}
	snap := e.Snapshot()
	if snap[KeyL1Passed] != 3 || snap["dropped_"+ReasonStormSuppressed] != 3 {
		t.Fatalf("unexpected storm counters: %v", snap)
	}
}

func TestFunnelPriorityAndSensitivityConditions(t *testing.T) {
	e := New(config.FunnelConfig{Rules: []config.FunnelRule{
		{ID: "high-priority", Field: "priority", Op: "gte", Value: "HIGH"},
	}})
	if pass, _ := e.Evaluate(ev("s", "e", nil, pb.Event_CRITICAL, "S1")); !pass {
		t.Fatal("CRITICAL should satisfy priority >= HIGH")
	}
	if pass, reason := e.Evaluate(ev("s", "e", nil, pb.Event_NORMAL, "S1")); pass || reason != ReasonThresholdNotMet {
		t.Fatalf("NORMAL should fail priority >= HIGH, got %v/%s", pass, reason)
	}

	e2 := New(config.FunnelConfig{Rules: []config.FunnelRule{
		{ID: "low-sens", Field: "sensitivity", Op: "lte", Value: "S1"},
	}})
	if pass, _ := e2.Evaluate(ev("s", "e", nil, pb.Event_NORMAL, "S0")); !pass {
		t.Fatal("S0 should satisfy sensitivity <= S1")
	}
	if pass, _ := e2.Evaluate(ev("s", "e", nil, pb.Event_NORMAL, "S2")); pass {
		t.Fatal("S2 should fail sensitivity <= S1")
	}

	event, payload := ev("src", "evt", map[string]any{"nested": map[string]any{"level": float64(2)}}, pb.Event_HIGH, "S2")
	if ok, err := EvalCondition(event, payload, "payload.nested.level", "eq", 2); err != nil || !ok {
		t.Fatalf("nested payload condition failed: ok=%v err=%v", ok, err)
	}
	if ok, err := EvalCondition(event, payload, "priority", "gte", "HIGH"); err != nil || !ok {
		t.Fatalf("priority condition failed: ok=%v err=%v", ok, err)
	}
	if ok, _ := EvalCondition(event, payload, "payload.missing", "eq", 1); ok {
		t.Fatal("missing field should not match")
	}
	if _, err := CompareValues("abc", "lt", 3); err == nil || !strings.Contains(err.Error(), "numeric") {
		t.Fatalf("numeric op on non-numeric should error, got %v", err)
	}
}
