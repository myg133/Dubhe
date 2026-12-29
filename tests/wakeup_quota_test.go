package tests

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/governance"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func int32Ptr(v int32) *int32 {
	return &v
}

func TestR16WakeupTotalLimitSplitAndLegacyMapping(t *testing.T) {
	raw := `{"grpc_listen":"127.0.0.1:1","control_listen":"127.0.0.1:2","data_dir":"d","temporal":{"address":"127.0.0.1:7233"},"budgets":{"default":{"max_wakeups":9}},"triggers":[{"trigger_id":"legacy","budget":{"max_wakeups":2}},{"trigger_id":"defaulted"},{"trigger_id":"explicit","budget":{"max_wakeups":5},"wakeup_total_limit":1},{"trigger_id":"unlimited","budget":{"max_wakeups":5},"wakeup_total_limit":0}]}`
	var cfg config.Config
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg.ApplyDefaults()
	if len(cfg.Triggers) != 4 {
		t.Fatalf("triggers=%d", len(cfg.Triggers))
	}
	legacy := cfg.Triggers[0]
	if legacy.WakeupTotalLimit == nil || *legacy.WakeupTotalLimit != 2 || legacy.Budget.MaxWakeups != 2 || legacy.EffectiveWakeupTotalLimit() != 2 {
		t.Fatalf("legacy mapping unexpected: %+v", legacy)
	}
	defaulted := cfg.Triggers[1]
	if defaulted.WakeupTotalLimit == nil || *defaulted.WakeupTotalLimit != 9 || defaulted.Budget.MaxWakeups != 9 || defaulted.EffectiveWakeupTotalLimit() != 9 {
		t.Fatalf("defaulted mapping unexpected: %+v", defaulted)
	}
	explicit := cfg.Triggers[2]
	if explicit.WakeupTotalLimit == nil || *explicit.WakeupTotalLimit != 1 || explicit.Budget.MaxWakeups != 5 || explicit.EffectiveWakeupTotalLimit() != 1 {
		t.Fatalf("explicit split unexpected: %+v", explicit)
	}
	unlimited := cfg.Triggers[3]
	if unlimited.WakeupTotalLimit == nil || *unlimited.WakeupTotalLimit != 0 || unlimited.Budget.MaxWakeups != 5 || unlimited.EffectiveWakeupTotalLimit() != 0 {
		t.Fatalf("explicit unlimited unexpected: %+v", unlimited)
	}
	bad := config.Config{Triggers: []config.TriggerConfig{{TriggerID: "neg", WakeupTotalLimit: int32Ptr(-1)}}}
	if err := funnel.ValidateTriggerConfig(bad.Triggers[0]); err == nil || !strings.Contains(err.Error(), "wakeup_total_limit") {
		t.Fatalf("negative wakeup_total_limit must be rejected: %v", err)
	}
}

func TestR16WakeupTotalLimitEnforcedSeparatelyFromPerTaskBudget(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Quota = config.QuotaConfig{}
	cfg.Triggers = []config.TriggerConfig{{
		TriggerID: "trg-split", Enabled: true, DeptID: "it-ops", Requester: "tester",
		RequesterScope: []string{"alerting.read"}, MaxSensitivity: "S1",
		SourceTouchpoint: "tp-split", Source: "alerting", EventType: "alert.raised",
		TargetSkill: "alert-triage", ModelTier: "mock", IntentTemplate: "handle {{payload.id}}",
		Budget:            config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxWakeups: 99},
		WakeupTotalLimit:  int32Ptr(2),
		WakeupQuotaPerMin: 100, PolicyVersion: "trg-split@v1",
	}}
	cfg.ApplyDefaults()
	path := filepath.Join(t.TempDir(), "r16-split.db")
	fixed := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	newEngine := func() (*funnel.TriggerEngine, *ms03Starter, *store.Store) {
		st, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		kp, _ := sign.GenerateKeyPair()
		au := audit.New(st)
		gov := governance.New(cfg, kp, st, au, registry.New())
		gov.SetClock(func() time.Time { return fixed })
		starter := &ms03Starter{}
		eng := funnel.NewTriggerEngine(cfg.Triggers, gov, au, funnel.New(cfg.Funnel), starter)
		return eng, starter, st
	}
	ev := &pb.Event{
		EventId: "evt-split", TouchpointId: "tp-split", Source: "alerting", SchemaId: "alerting.alert", SchemaVersion: "1",
		Cursor: 1, Priority: pb.Event_HIGH, Sensitivity: "S1", OccurredAtMs: fixed.UnixMilli(),
		Payload: []byte(`{"id":"a1","severity":1}`), TraceId: "trace-split", EntityId: "e1", EventType: "alert.raised",
	}
	payload := map[string]any{"id": "a1", "severity": float64(1)}
	eng, starter, st := newEngine()
	for i := 0; i < 2; i++ {
		ok, taskID, _, err := eng.OnCandidate(context.Background(), ev, payload)
		if err != nil || !ok || taskID == "" {
			t.Fatalf("wakeup %d within wakeup_total_limit should start task: ok=%v task=%s err=%v", i+1, ok, taskID, err)
		}
	}
	ok, _, _, err := eng.OnCandidate(context.Background(), ev, payload)
	if err != nil || ok {
		t.Fatalf("third wakeup beyond wakeup_total_limit must be rejected: ok=%v err=%v", ok, err)
	}
	if starter.Count() != 2 {
		t.Fatalf("starter count=%d want 2", starter.Count())
	}
	_ = st.Close()
	eng2, starter2, st2 := newEngine()
	ok, _, _, err = eng2.OnCandidate(context.Background(), ev, payload)
	if err != nil || ok || starter2.Count() != 0 {
		t.Fatalf("cumulative counter must persist without reset: ok=%v count=%d err=%v", ok, starter2.Count(), err)
	}
	_ = st2.Close()

	cfg.Triggers[0].WakeupTotalLimit = int32Ptr(0)
	cfg.Triggers[0].Budget.MaxWakeups = 99
	eng3, starter3, st3 := newEngine()
	for i := 0; i < 3; i++ {
		ok, _, _, err := eng3.OnCandidate(context.Background(), ev, payload)
		if err != nil || !ok {
			t.Fatalf("explicit zero wakeup_total_limit should be unlimited: i=%d ok=%v err=%v", i, ok, err)
		}
	}
	if starter3.Count() != 3 {
		t.Fatalf("unlimited starter count=%d want 3", starter3.Count())
	}
	_ = st3.Close()
}
