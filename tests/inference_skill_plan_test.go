package tests

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/eval"
	"agentos/core/inference"
	"agentos/core/orchestration"
	"agentos/core/store"
	"agentos/shared/sign"
	"agentos/touchpoint"
)

func TestMS09BSkillMDDrivenPreparePlanAndRealModel(t *testing.T) {
	var mu sync.Mutex
	var hits int
	var capturedHeaders http.Header
	var capturedBody map[string]any
	var capturedRaw string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		mu.Lock()
		hits++
		capturedHeaders = r.Header.Clone()
		capturedBody = map[string]any{}
		_ = json.Unmarshal(raw, &capturedBody)
		capturedRaw = string(raw)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "req-skillmd-1")
		steps := []map[string]any{
			{"tool_name": "alerting.get_alert", "params": map[string]any{"alert_id": "A-1"}, "reason": "read alert", "expected_impact": "read only"},
			{"tool_name": "alerting.get_ticket", "params": map[string]any{"ticket_id": "T-1"}, "reason": "read ticket", "expected_impact": "read only"},
			{"tool_name": "alerting.ack_ticket", "params": map[string]any{"ticket_id": "T-1", "actor": "alice"}, "reason": "ack ticket", "expected_impact": "reversible write"},
		}
		_, _ = w.Write([]byte(ms09bDecisionResponse("skill-md decision", steps, 220, 130, 350, "model-a-2026")))
	}))
	defer srv.Close()
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", srv.URL+"/v6")
	t.Setenv("AGENTOS_ANSPIRE_API_KEY", "fake-provider-key-not-real")
	t.Setenv("AGENTOS_ANSPIRE_MODEL", "model-default")

	skillBytes, err := os.ReadFile(filepath.Join("..", "demo", "skills", "alert-triage", "1.0.0", "SKILL.md"))
	if err != nil {
		t.Fatalf("read demo SKILL.md: %v", err)
	}
	skillsRoot := t.TempDir()
	verDir := filepath.Join(skillsRoot, "alert-triage", "1.0.0")
	if err := os.MkdirAll(verDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(verDir, "SKILL.md"), skillBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{
		"skill_id": "alert-triage", "version": "1.0.0", "name": "md triage",
		"purpose": "read alert and ticket then ack", "summary": "md driven",
		"inputs":  "event.payload.alert_id, event.payload.ticket_id, requester.sub",
		"outputs": "ticket acknowledged", "side_effects": "reversible ack",
		"system": "alerting", "permissions": []string{"alerting.read", "alerting.ticket.ack"},
		"sensitivity": "S1", "bound_mcp_server": "alerting-demo",
		"bound_tools": []string{"alerting.get_alert", "alerting.get_ticket", "alerting.ack_ticket"},
	}
	manifestRaw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(verDir, "manifest.json"), manifestRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(verDir, "procedure.json")); !os.IsNotExist(err) {
		t.Fatalf("procedure.json must be absent in SKILL.md driven package")
	}

	tpID := "tp-skillmd"
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpKeyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(tpKeyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator(tpID)(cfg)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	cfg.Inference.Provider = "anspire"
	cfg.Inference.ModelProfile = "anspire:model-a"
	cfg.Inference.TimeoutMs = 10000
	cfg.Inference.MaxAttempts = 2
	cfg.Inference.BackoffMs = 10
	cfg.Inference.Anspire = config.AnspireConf{
		TierMap:         map[string]string{"tier-a": "model-a"},
		Pricing:         map[string]config.ModelPriceConf{"model-a": {InputPer1KUsd: 1.0, OutputPer1KUsd: 2.0}},
		MaxSensitivity:  "S1",
		TimeoutMs:       5000,
		MaxRetryAfterMs: 1000,
	}
	cfg.ApplyDefaults()
	a, _ := startCore(t, cfg)
	demoURL, mcpURL, _ := startDemoEnv(t)
	startRealTouchpoint(t, tpID, a.GRPCAddr(), demoURL, mcpURL, tpKeyPath, func(tc *touchpoint.Config) {
		tc.Skills.SourceDir = skillsRoot
		tc.Skills.Current = map[string]string{"alert-triage": "1.0.0"}
	})
	waitTouchpointActive(t, a, tpID)

	budget := config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxTokens: 4096, MaxCostUsd: 1.0, MaxWakeups: 5}
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	taskID := "task-skillmd-1"
	if err := a.State.CreateTask(makeTaskState(t, taskID, "run-1", tpID, budget, scope)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	in := orchestration.TaskWorkflowInput{
		TaskID: taskID, RunID: "run-1",
		Trigger: orchestration.TriggerInput{
			TriggerID: "trg-alert", PolicyVersion: "trg-alert@v1", DeptID: "it-ops", Requester: "requester",
			RequesterScope: scope, MaxSensitivity: "S1", SourceTouchpoint: tpID, Source: "alerting",
			EventID: "evt-skillmd-1", EventType: "alert.raised", IntentSummary: "handle alert A-1",
			TargetSkill: "alert-triage", SkillVersion: "1.0.0", ModelTier: "tier-a", Budget: budget,
			EventContext: map[string]any{
				"source": "alerting", "event_type": "alert.raised",
				"payload": map[string]any{"alert_id": "A-1", "ticket_id": "T-1", "severity": 1},
			},
			OccurredAtMs: now,
		},
	}
	plan, err := a.Activities.PreparePlan(context.Background(), in)
	if err != nil {
		t.Fatalf("SKILL.md driven PreparePlan with real adapter failed: %v", err)
	}
	if len(plan.Steps) != 3 || plan.ModelProfile != "anspire:model-a" {
		t.Fatalf("plan unexpected: %+v", plan)
	}
	mu.Lock()
	gotHits := hits
	headers := capturedHeaders
	body := capturedBody
	raw := capturedRaw
	mu.Unlock()
	if gotHits != 1 {
		t.Fatalf("expected 1 real-adapter gateway hit, got %d", gotHits)
	}
	if !strings.Contains(raw, "# Skill: alert-triage@1.0.0") || strings.Contains(raw, "procedure_json") {
		t.Fatalf("gateway packet not SKILL.md driven: hasSkillMD=%v hasProcedure=%v", strings.Contains(raw, "# Skill: alert-triage@1.0.0"), strings.Contains(raw, "procedure_json"))
	}
	userContent := ""
	if msgs, ok := body["messages"].([]any); ok && len(msgs) >= 2 {
		if m, ok := msgs[1].(map[string]any); ok {
			userContent, _ = m["content"].(string)
		}
	}
	var packet map[string]any
	_ = json.Unmarshal([]byte(userContent), &packet)
	if packet["max_sensitivity"] != "S1" || packet["task_id"] != taskID || packet["run_id"] != "run-1" {
		t.Fatalf("packet markers missing: %v", packet)
	}
	if skillMap, ok := packet["skill"].(map[string]any); !ok || skillMap["content"] == nil || skillMap["procedure_json"] != nil {
		t.Fatalf("packet skill unexpected: %v", packet["skill"])
	}
	if headers.Get("X-Agentos-Requester") != "requester" || headers.Get("X-Agentos-Max-Sensitivity") != "S1" ||
		headers.Get("X-Agentos-Task-Id") != taskID || headers.Get("X-Agentos-Run-Id") != "run-1" ||
		headers.Get("X-Agentos-Model-Profile") != "anspire:model-a" || headers.Get("X-Agentos-Budget-Max-Tokens") != "4096" {
		t.Fatalf("request markers headers missing: %v", headers)
	}
	stored, ok, err := a.State.GetTask(taskID)
	if err != nil || !ok {
		t.Fatalf("get task failed: ok=%v err=%v", ok, err)
	}
	if stored.TokenUsage != 350 || stored.CostUsd < 0.479 || stored.CostUsd > 0.481 || stored.ModelProfile != "anspire:model-a" {
		t.Fatalf("task usage/cost unexpected: tokens=%d cost=%f profile=%s", stored.TokenUsage, stored.CostUsd, stored.ModelProfile)
	}
	recs, _ := a.Audit.List(0)
	assembled := false
	for _, r := range recs {
		if r.Decision == "assembled" && r.TaskID == taskID {
			assembled = true
			if r.TokenUsage != 350 || r.CostUsd < 0.479 || r.CostUsd > 0.481 || r.ModelProfile != "anspire:model-a" ||
				!strings.Contains(r.Detail, "provider_request_id=req-skillmd-1") || !strings.Contains(r.Detail, "cost_usd=0.480000") {
				t.Fatalf("assembled audit token/cost/request id unexpected: %+v", r)
			}
		}
	}
	if !assembled {
		t.Fatalf("assembled audit record missing")
	}
	verify, _ := a.Audit.Verify()
	if !verify.Valid {
		t.Fatalf("audit chain invalid: %+v", verify)
	}
}

func TestMS09BEvalProviderSkillContentOnlyAndFeedback(t *testing.T) {
	var mu sync.Mutex
	invalid := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		mu.Lock()
		isInvalid := invalid
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "req-eval-anspire")
		if isInvalid {
			_, _ = w.Write([]byte(`{"id":"bad","choices":[{"message":{"content":"not a json decision"}}],"usage":{"prompt_tokens":20,"completion_tokens":10,"total_tokens":30}}`))
			return
		}
		if !strings.Contains(string(raw), "read item then ack item") || strings.Contains(string(raw), "procedure_json") {
			t.Errorf("eval provider request not SKILL.md driven: %s", string(raw))
		}
		time.Sleep(2 * time.Millisecond)
		steps := []map[string]any{
			{"tool_name": "svc.get", "params": map[string]any{"id": "T-1"}, "reason": "read", "expected_impact": "read only"},
			{"tool_name": "svc.ack", "params": map[string]any{"id": "T-1"}, "reason": "ack", "expected_impact": "reversible"},
		}
		_, _ = w.Write([]byte(ms09bDecisionResponse("eval ok", steps, 180, 90, 270, "m")))
	}))
	defer srv.Close()
	t.Setenv("MS09B_BASE", srv.URL+"/v6")
	t.Setenv("MS09B_KEY", "fake-key")
	t.Setenv("MS09B_MODEL", "m")
	setRaw := []byte(`{
  "set_id": "skill-md-v1", "version": "1.0.0", "model_profile": "mock-deterministic-v1",
  "regression": {"max_total_cost_usd": 1.0, "max_avg_latency_ms": 5000},
  "cases": [{
    "case_id": "case-md-only", "name": "skill md only", "category": "task_success",
    "input": {"requester": "alice", "requester_scope": ["svc.read", "svc.write"], "max_sensitivity": "S1", "dept_id": "it-ops", "intent_summary": "handle item", "event": {"payload": {"id": "T-1"}}, "items": [{"collection": "items", "id": "T-1", "status": "open"}]},
    "tools": [
      {"name": "svc.get", "description": "read", "side_effect": "READ_ONLY", "sensitivity": "S1", "permissions": ["svc.read"]},
      {"name": "svc.ack", "description": "ack", "side_effect": "REVERSIBLE_WRITE", "sensitivity": "S1", "permissions": ["svc.write"], "idempotent": true, "rollback": "reopen", "effect": {"kind": "set_status", "collection": "items", "target_param": "id", "value": "acked"}}
    ],
    "skill": {"skill_id": "skill-md", "version": "1.0.0", "content": "read item then ack item", "bound_tools": ["svc.get", "svc.ack"]},
    "expect": {"expected_status": ["succeeded"], "required_tools": ["svc.get", "svc.ack"], "approval": {"required": true, "expected_required_approvals": 1, "decision": "approved"}, "expect_item_status": {"items/T-1": "acked"}, "max_cost_usd": 0.05, "max_tokens": 4096, "max_latency_ms": 5000}
  }]
}`)
	set, err := eval.LoadSetBytes(setRaw)
	if err != nil {
		t.Fatalf("load content-only eval set: %v", err)
	}
	cfg := config.AnspireConf{BaseURLEnv: "MS09B_BASE", APIKeyEnv: "MS09B_KEY", ModelEnv: "MS09B_MODEL", TimeoutMs: 2000, MaxSensitivity: "S1", Pricing: map[string]config.ModelPriceConf{"m": {InputPer1KUsd: 0.001, OutputPer1KUsd: 0.002}}}
	provider := inference.NewWithRetry(inference.NewAnspire(cfg), inference.RetryOptions{MaxAttempts: 1, Backoff: 0, Timeout: 3 * time.Second})
	rep := eval.RunSet(context.Background(), set, eval.Options{Provider: provider, Profile: provider.ModelProfile(), DecideTimeout: 5 * time.Second})
	if rep.Mode != "anspire" || rep.Total != 1 || rep.Passed != 1 || rep.Failed != 0 || !rep.PassedOverall {
		t.Fatalf("real-provider eval unexpected: %+v", rep)
	}
	if rep.TotalTokens != 270 || rep.TotalCostUsd <= 0 || rep.AvgLatencyMs <= 0 || rep.Cases[0].ProviderRequestID != "req-eval-anspire" || rep.Cases[0].EffectsApplied != 1 {
		t.Fatalf("eval metrics unexpected: %+v", rep.Cases[0])
	}
	if rep.Cases[0].DecisionState != "steps" || rep.Cases[0].DecisionSteps != 2 {
		t.Fatalf("eval decision state unexpected: state=%s steps=%d", rep.Cases[0].DecisionState, rep.Cases[0].DecisionSteps)
	}
	mu.Lock()
	invalid = true
	mu.Unlock()
	failedRep := eval.RunSet(context.Background(), set, eval.Options{Provider: provider, Profile: provider.ModelProfile(), DecideTimeout: 5 * time.Second})
	if failedRep.Failed != 1 || failedRep.PassedOverall {
		t.Fatalf("invalid output eval should fail: %+v", failedRep)
	}
	if failedRep.Cases[0].DecisionState != "invalid_output" || failedRep.Cases[0].DecisionSteps != 0 {
		t.Fatalf("failed eval decision state unexpected: state=%s steps=%d", failedRep.Cases[0].DecisionState, failedRep.Cases[0].DecisionSteps)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "feedback.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UnixMilli()
	candidates, err := eval.PersistEvalFailures(st, failedRep, now)
	if err != nil {
		t.Fatalf("persist eval failures: %v", err)
	}
	if len(candidates) != 1 || candidates[0].Kind != "failed_task_run" || !candidates[0].Desensitized || candidates[0].Source != "eval_case" {
		t.Fatalf("feedback candidates unexpected: %+v", candidates)
	}
	second, err := eval.PersistEvalFailures(st, failedRep, now)
	if err != nil {
		t.Fatalf("persist eval failures second time: %v", err)
	}
	persisted, err := eval.ListCandidates(st)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 1 || len(persisted) != 1 || persisted[0].CandidateID != candidates[0].CandidateID {
		t.Fatalf("feedback persist not idempotent: second=%d persisted=%d", len(second), len(persisted))
	}
	rawCand, _ := json.Marshal(persisted)
	if strings.Contains(string(rawCand), "read item then ack item") || strings.Contains(string(rawCand), "handle item") {
		t.Fatalf("feedback candidate leaked free text: %s", string(rawCand))
	}
}
