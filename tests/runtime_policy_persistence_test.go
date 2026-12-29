package tests

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/config"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestR17RuntimePolicyAndBudgetPersistenceAcrossRestart(t *testing.T) {
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpKeyPath := filepath.Join(t.TempDir(), "tp-policy.key")
	if err := tpKeys.Save(tpKeyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator("tp-policy")(cfg)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-policy", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	cfg.ApplyDefaults()
	a, err := app.New(cfg, app.Options{TemporalDisabled: true})
	if err != nil {
		t.Fatalf("start core with control: %v", err)
	}
	policyBody := map[string]any{
		"trigger_id": "trg-alert", "policy_version": "trg-alert@v2", "enabled": true,
		"dept_id": "it-ops", "requester": "requester",
		"requester_scope": []string{"alerting.read", "alerting.ticket.ack"}, "max_sensitivity": "S1",
		"source_touchpoint": "tp-policy", "source": "alerting", "event_type": "alert.raised",
		"conditions":   []map[string]any{{"field": "payload.severity", "op": "lte", "value": 1}},
		"target_skill": "alert-triage", "model_tier": "mock", "intent_template": "handle {{payload.id}}",
		"budget":             map[string]any{"max_tool_calls": 8, "max_wall_time_ms": 60000, "max_tokens": 4096, "max_cost_usd": 0.05, "max_wakeups": 10},
		"wakeup_total_limit": 5, "wakeup_quota_per_min": 1000, "wakeup_exhausted_mode": "stop",
		"policy_rules": map[string]any{"require_approval": true, "required_approvals": map[string]any{"REVERSIBLE_WRITE": 1, "IRREVERSIBLE_WRITE": 2}, "require_bound_tools": true},
	}
	resp, code := postControlJSON(t, a.ControlAddr(), "/api/admin/policies/trigger", policyBody)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("trigger policy update failed: code=%d resp=%v", code, resp)
	}
	budgetBody := map[string]any{
		"touchpoint_id": "tp-policy", "policy_version": "budget@v2",
		"budget": map[string]any{"max_tool_calls": 8, "max_wall_time_ms": 60000, "max_tokens": 4096, "max_cost_usd": 0.05, "max_wakeups": 1},
	}
	bresp, bcode := postControlJSON(t, a.ControlAddr(), "/api/admin/policies/budget", budgetBody)
	if bcode != 200 || bresp["ok"] != true {
		t.Fatalf("budget update failed: code=%d resp=%v", bcode, bresp)
	}
	ev := &pb.Event{
		EventId: "evt-r17-persist", TouchpointId: "tp-policy", Source: "alerting", SchemaId: "alerting.alert", SchemaVersion: "1",
		Cursor: 1, Priority: pb.Event_HIGH, Sensitivity: "S1", OccurredAtMs: time.Now().UnixMilli(),
		Payload: []byte(`{"id":"a1","severity":1}`), TraceId: "trace-r17-persist", EntityId: "e1", EventType: "alert.raised",
	}
	for i := 0; i < 2; i++ {
		ok, taskID, _, oerr := a.Triggers.OnCandidate(context.Background(), ev, map[string]any{"id": "a1", "severity": float64(1)})
		if oerr != nil || !ok || taskID == "" {
			t.Fatalf("wakeup before restart failed: ok=%v task=%q err=%v", ok, taskID, oerr)
		}
	}
	a.Stop()
	cfg2 := *cfg
	cfg2.GRPCListen = freeAddr(t)
	cfg2.ControlListen = "127.0.0.1:0"
	a2, err := app.New(&cfg2, app.Options{TemporalDisabled: true})
	if err != nil {
		t.Fatalf("restart core: %v", err)
	}
	t.Cleanup(a2.Stop)
	tr, found := a2.Triggers.Get("trg-alert")
	if !found || tr.PolicyVersion != "trg-alert@v2" || tr.EffectiveWakeupTotalLimit() != 5 || tr.MaxSensitivity != "S1" {
		t.Fatalf("persisted trigger policy not loaded: found=%v tr=%+v", found, tr)
	}
	if len(tr.Conditions) != 1 || tr.Conditions[0].Field != "payload.severity" {
		t.Fatalf("persisted trigger conditions lost: %+v", tr.Conditions)
	}
	count, err := a2.Gov.WakeupTotalCount("trg-alert")
	if err != nil || count != 2 {
		t.Fatalf("wakeup count after restart=%d err=%v want 2", count, err)
	}
	demoURL, mcpURL, _ := startDemoEnv(t)
	tp := startRealTouchpoint(t, "tp-policy", a2.GRPCAddr(), demoURL, mcpURL, tpKeyPath, nil)
	waitTouchpointActive(t, a2, "tp-policy")
	waitUntil(t, 6*time.Second, "persisted trigger+budget policies pushed to reconnected touchpoint", func() bool {
		st := tp.Status()
		return st.PolicyVersions["trg-alert"] == "trg-alert@v2" && st.BudgetPolicyVersion == "budget@v2"
	})
}
