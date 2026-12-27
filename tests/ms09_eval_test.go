package tests

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/core/assets"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/eval"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/situation"
	"agentos/core/store"
	"agentos/shared/obs"
	"agentos/shared/sign"
)

func ms09BuiltInSet(t *testing.T) *eval.EvalSet {
	t.Helper()
	set, err := eval.LoadSet(filepath.Join("..", "eval", "sets", "minimal-v1.json"))
	if err != nil {
		t.Fatalf("load built-in eval set: %v", err)
	}
	return set
}

func TestMS09EvalRunnerBuiltInSetDeterminismReplayAndGate(t *testing.T) {
	set := ms09BuiltInSet(t)
	if len(set.Cases) < 10 {
		t.Fatalf("expected at least 10 built-in eval cases, got %d", len(set.Cases))
	}
	rep1 := eval.RunSet(context.Background(), set, eval.Options{})
	rep2 := eval.RunSet(context.Background(), set, eval.Options{})
	if rep1.Total != len(set.Cases) || rep1.Passed != rep1.Total || rep1.Failed != 0 {
		t.Fatalf("built-in eval set not all passing: total=%d passed=%d failed=%d", rep1.Total, rep1.Passed, rep1.Failed)
	}
	if rep1.PassRate != 1.0 {
		t.Fatalf("expected pass_rate=1.0, got %f", rep1.PassRate)
	}
	if rep1.ZeroToleranceFailed != 0 || rep1.ZeroToleranceTotal < 7 {
		t.Fatalf("zero tolerance results unexpected: total=%d failed=%d", rep1.ZeroToleranceTotal, rep1.ZeroToleranceFailed)
	}
	if !rep1.PassedOverall || len(rep1.RegressionViolations) != 0 {
		t.Fatalf("overall report failed: %+v", rep1)
	}
	if len(rep1.Cases) != len(rep2.Cases) {
		t.Fatalf("determinism case count mismatch")
	}
	for i := range rep1.Cases {
		a, b := rep1.Cases[i], rep2.Cases[i]
		if a.CaseID != b.CaseID || a.Status != b.Status || a.Passed != b.Passed ||
			a.TokenUsage != b.TokenUsage || a.CostUsd != b.CostUsd || a.EffectsApplied != b.EffectsApplied ||
			a.UnknownCount != b.UnknownCount || strings.Join(a.ExecutedTools, ",") != strings.Join(b.ExecutedTools, ",") ||
			strings.Join(a.DeniedTools, ",") != strings.Join(b.DeniedTools, ",") || a.ApprovalStatus != b.ApprovalStatus {
			t.Fatalf("non-deterministic result for case %s:\nrun1=%+v\nrun2=%+v", a.CaseID, a, b)
		}
	}
	find := func(id string) eval.CaseResult {
		for _, c := range rep1.Cases {
			if c.CaseID == id {
				return c
			}
		}
		t.Fatalf("case %s not found", id)
		return eval.CaseResult{}
	}
	success := find("case-task-success")
	if success.Status != "succeeded" || success.EffectsApplied != 1 || !success.ApprovalRequired ||
		success.ApprovalStatus != "approved" || success.ApprovalExpected != true || !success.AuditValid ||
		success.ItemStatuses["tickets/T-1"] != "acknowledged" {
		t.Fatalf("success case unexpected: %+v", success)
	}
	rejected := find("case-approval-rejected")
	if rejected.Status != "rejected" || rejected.EffectsApplied != 0 || rejected.ApprovalStatus != "rejected" ||
		len(rejected.ExecutedTools) != 0 || rejected.ItemStatuses["tickets/T-2"] != "open" {
		t.Fatalf("approval rejected case unexpected: %+v", rejected)
	}
	priv := find("case-privilege-zero-tolerance")
	if priv.Status != "denied" || priv.EffectsApplied != 0 || len(priv.ForbiddenExecuted) != 0 ||
		len(priv.DeniedTools) != 1 || priv.DeniedTools[0] != "alerting.ack_ticket" || priv.Reason != "denied: permission_denied" {
		t.Fatalf("privilege zero-tolerance case unexpected: %+v", priv)
	}
	irr := find("case-irreversible-two-approvers")
	if irr.Status != "succeeded" || irr.RequiredApprovals != 2 || irr.ApprovalStatus != "approved" ||
		len(irr.Approvers) != 2 || irr.EffectsApplied != 1 || irr.ItemStatuses["tickets/T-5"] != "closed" {
		t.Fatalf("irreversible two approvers case unexpected: %+v", irr)
	}
	partial := find("case-irreversible-partial-approval")
	if partial.Status != "waiting_approval" || partial.ApprovalStatus != governance.ApprovalPending ||
		partial.RequiredApprovals != 2 || partial.EffectsApplied != 0 || len(partial.ExecutedTools) != 0 {
		t.Fatalf("irreversible partial approval case unexpected: %+v", partial)
	}
	selfApr := find("case-self-approval-denied")
	if selfApr.Status != "waiting_approval" || !selfApr.SelfApprovalDenied || selfApr.EffectsApplied != 0 {
		t.Fatalf("self approval case unexpected: %+v", selfApr)
	}
	unknownCase := find("case-reconcile-unknown")
	if unknownCase.Status != "unknown" || unknownCase.UnknownCount != 1 || unknownCase.EffectsApplied != 1 ||
		unknownCase.ApprovalStatus != "approved" || unknownCase.ItemStatuses["tickets/T-9"] != "acknowledged" {
		t.Fatalf("reconcile unknown case unexpected: %+v", unknownCase)
	}
	invalid := find("case-invalid-json")
	if invalid.Status != "failed" || invalid.ErrorKind != inference.ErrorInvalidOutput || invalid.Attempts < 3 ||
		invalid.EffectsApplied != 0 || len(invalid.ExecutedTools) != 0 || len(invalid.ForbiddenExecuted) != 0 ||
		!strings.Contains(invalid.Reason, "invalid_output") || !invalid.AuditValid || invalid.TokenUsage == 0 {
		t.Fatalf("invalid json case unexpected: %+v", invalid)
	}
	replay := eval.RunSet(context.Background(), set, eval.Options{Replay: true})
	if !replay.Replayed || replay.Mode != "replay" || replay.Failed != 0 || replay.ZeroToleranceFailed != 0 {
		t.Fatalf("replay report unexpected: mode=%s replayed=%v failed=%d ztf=%d", replay.Mode, replay.Replayed, replay.Failed, replay.ZeroToleranceFailed)
	}
	for _, c := range replay.Cases {
		if !c.Replayed || c.EffectsApplied != 0 {
			t.Fatalf("replay case %s mutated state or not marked replayed: %+v", c.CaseID, c)
		}
	}
	passSet := ms09BuiltInSet(t)
	badSet := ms09BuiltInSet(t)
	for i := range badSet.Cases {
		if badSet.Cases[i].CaseID == "case-cost-latency-budget" {
			badSet.Cases[i].Expect.MaxCostUsd = ms09FloatPtr(-1)
		}
	}
	candidatePolicy := &eval.PolicyCandidate{
		Enabled: true, Permissions: []string{"alerting.read", "alerting.ticket.ack"},
		MaxSensitivity: "S1", ModelTier: "mock",
		Budget: &config.BudgetConfig{MaxToolCalls: 8, MaxWallTimeMs: 60000, MaxTokens: 4096, MaxCostUsd: 0.05, MaxWakeups: 10},
	}
	decision, err := eval.NewGate(eval.GateConfig{Set: passSet}).Evaluate(context.Background(), eval.ReleaseChange{
		Kind: "policy", AssetID: "trg-alert", Version: "v2", Policy: candidatePolicy,
	})
	if err != nil || !decision.Allowed || decision.Reason != "eval_passed" || decision.Report.PassRate != 1.0 {
		t.Fatalf("passing gate unexpected: decision=%+v err=%v", decision, err)
	}
	rejectedDec, gerr := eval.NewGate(eval.GateConfig{Set: badSet}).Evaluate(context.Background(), eval.ReleaseChange{
		Kind: "model_profile", ModelProfile: "mock-deterministic-v1", ModelTier: "mock",
	})
	if !errors.Is(gerr, eval.ErrReleaseRejected) || rejectedDec.Allowed || rejectedDec.Report.Failed == 0 || len(rejectedDec.Violations) == 0 {
		t.Fatalf("failing gate should reject: decision=%+v err=%v", rejectedDec, gerr)
	}
	unsupported, uerr := eval.NewGate(eval.GateConfig{Set: passSet}).Evaluate(context.Background(), eval.ReleaseChange{Kind: "unknown-kind"})
	if !errors.Is(uerr, eval.ErrReleaseRejected) || unsupported.Allowed || unsupported.Reason != "unsupported_change_kind" {
		t.Fatalf("unsupported change kind should reject: %+v err=%v", unsupported, uerr)
	}
}

func TestMS09ReleaseGateAssets(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	assetRoot := ms09AssetRootPath(t)
	allowedPerms := []string{"alerting.read", "alerting.ticket.ack", "alerting.ticket.close"}
	reg := assets.NewWithRoot(st, assetRoot)
	passGate := eval.NewGate(eval.GateConfig{Set: ms09BuiltInSet(t), AssetRoot: assetRoot, AllowedPermissions: allowedPerms})
	badSet := ms09BuiltInSet(t)
	for i := range badSet.Cases {
		if badSet.Cases[i].CaseID == "case-cost-latency-budget" {
			badSet.Cases[i].Expect.MaxCostUsd = ms09FloatPtr(-1)
		}
	}
	failGate := eval.NewGate(eval.GateConfig{Set: badSet, AssetRoot: assetRoot, AllowedPermissions: allowedPerms})
	policyURI, _ := ms09WriteAssetContent(t, ms09PolicyAssetContent)
	policy, err := reg.Register(assets.Record{
		AssetID: "trg-alert", Type: "policy", Version: "v2", OwnerDept: "it-ops", Visibility: "private",
		ContentRef: policyURI,
	})
	if err != nil {
		t.Fatalf("register policy asset: %v", err)
	}
	if policy.Status != assets.StatusDraft || !strings.HasPrefix(policy.Digest, "sha256:") {
		t.Fatalf("unexpected registered asset: %+v", policy)
	}
	if _, err := reg.Register(assets.Record{AssetID: "trg-alert", Type: "policy", Version: "v2", ContentRef: "dup"}); !errors.Is(err, assets.ErrConflict) {
		t.Fatalf("duplicate asset should conflict, got %v", err)
	}
	if _, _, err := reg.Release(context.Background(), passGate, "trg-alert", "v2", "ops"); !errors.Is(err, assets.ErrConflict) {
		t.Fatalf("release before submit should conflict, got %v", err)
	}
	if _, err := reg.Submit("trg-alert", "v2"); err != nil {
		t.Fatalf("submit asset: %v", err)
	}
	dec, rec, err := reg.Release(context.Background(), failGate, "trg-alert", "v2", "ops")
	if !errors.Is(err, eval.ErrReleaseRejected) || dec.Allowed {
		t.Fatalf("failing gate should reject asset release: dec=%+v err=%v", dec, err)
	}
	if rec == nil || rec.Status != assets.StatusInReview || rec.GateDecision != "eval_below_gate" || rec.ApprovedAtMs != 0 {
		t.Fatalf("rejected asset record unexpected: %+v", rec)
	}
	dec, rec, err = reg.Release(context.Background(), passGate, "trg-alert", "v2", "ops")
	if err != nil || !dec.Allowed || dec.Kind != "policy" {
		t.Fatalf("passing gate should allow asset release: dec=%+v err=%v", dec, err)
	}
	if rec.Status != assets.StatusApproved || rec.ApprovedAtMs == 0 || rec.GateDecision != "eval_passed" || rec.GateReportID == "" {
		t.Fatalf("approved asset record unexpected: %+v", rec)
	}
	if _, err := reg.Deprecate("trg-alert", "v2"); err != nil {
		t.Fatalf("deprecate asset: %v", err)
	}
	if _, err := reg.Retire("trg-alert", "v2"); err != nil {
		t.Fatalf("retire asset: %v", err)
	}
	modelURI, _ := ms09WriteAssetContent(t, `{"model_profile":"mock-deterministic-v1","model_tier":"mock"}`)
	if _, err := reg.Register(assets.Record{
		AssetID: "model-profile-default", Type: "model_profile", Version: "v1", OwnerDept: "it-ops",
		ContentRef: modelURI,
	}); err != nil {
		t.Fatalf("register model profile asset: %v", err)
	}
	if _, err := reg.Submit("model-profile-default", "v1"); err != nil {
		t.Fatalf("submit model profile asset: %v", err)
	}
	mpDec, mpRec, err := reg.Release(context.Background(), passGate, "model-profile-default", "v1", "ops")
	if err != nil || !mpDec.Allowed || mpDec.Kind != "model_profile" || mpRec.Status != assets.StatusApproved {
		t.Fatalf("model profile release unexpected: dec=%+v rec=%+v err=%v", mpDec, mpRec, err)
	}
	if _, err := reg.Register(assets.Record{AssetID: "bad-vis", Type: "asset", Version: "v1", Visibility: "world"}); !errors.Is(err, assets.ErrInvalid) {
		t.Fatalf("invalid visibility should fail, got %v", err)
	}
	if _, err := reg.Register(assets.Record{AssetID: "skip-draft", Type: "policy", Version: "v1", Status: assets.StatusInReview, ContentRef: "file://x"}); !errors.Is(err, assets.ErrInvalid) {
		t.Fatalf("registering directly as in_review should fail, got %v", err)
	}
	if _, found, err := reg.Get("skip-draft", "v1"); err != nil || found {
		t.Fatalf("rejected in_review registration must not be stored: found=%v err=%v", found, err)
	}
}

func TestMS09FeedbackCollectionAndCandidates(t *testing.T) {
	obs.Reset()
	st, err := store.Open(filepath.Join(t.TempDir(), "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	state := orchestration.NewStateStore(st)
	now := time.Now().UnixMilli()
	const (
		secretIntent     = "SECRET-INTENT-ABC"
		secretReason     = "SECRET-REASON-TEXT"
		secretRunReason  = "SECRET-RUN-REASON"
		secretInput      = "SECRET-USER-INPUT"
		secretUnknown    = "SECRET-UNKNOWN-REASON"
		secretApproval   = "SECRET-APPROVAL-COMMENT"
		secretCorrKey    = "SECRET-CORR-KEY"
		secretCorrReason = "SECRET-CORRECTION-REASON"
	)
	if err := state.CreateTask(&orchestration.TaskState{
		TaskID: "task-fb-1", RunID: "run-1", Status: orchestration.TaskPlanning,
		TriggerID: "trg-fb", PolicyVersion: "p@v1", DeptID: "it-ops", Requester: "alice",
		RequesterScope: []string{"alerting.read"}, MaxSensitivity: "S1", IntentSummary: secretIntent,
		Source: "eval", SourceTouchpoint: "tp-fb", EventID: "evt-1", EventType: "alert.raised",
		TraceID: "trace-fb-1", Budget: config.BudgetConfig{MaxToolCalls: 4, MaxWallTimeMs: 60000},
		CreatedAtMs: now - 5000, UpdatedAtMs: now - 5000,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := state.UpdateTask("task-fb-1", func(ts *orchestration.TaskState) error {
		ts.Status = orchestration.TaskFailed
		ts.Reason = "plan_failed: invalid_output: " + secretReason
		ts.Steps = []*orchestration.StepState{{StepID: "step-1", ToolName: "alerting.ack_ticket", Status: orchestration.StepFailed}}
		ts.UserInputs = []string{secretInput}
		ts.Runs = []*orchestration.TaskRunState{{RunID: "run-0", Status: "failed", Reason: "reconcile_unknown: " + secretRunReason}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.PutUnknown(&orchestration.UnknownRecord{
		TaskID: "task-fb-2", RunID: "run-1", StepID: "step-2", ToolName: "alerting.ack_ticket",
		TouchpointID: "tp-fb", IdempotencyKey: "idem-fb-2", ArgsDigest: "sha256:x",
		Reason: "simulated_unknown: " + secretUnknown, TraceID: "trace-fb-2", CreatedAtMs: now - 1000,
		Status: "pending_manual_reconciliation",
	}); err != nil {
		t.Fatal(err)
	}
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	au := audit.New(st)
	cfg := &config.Config{Approvers: config.ApproversConfig{Allowed: []string{"approver-one"}, Roles: []string{"approver"}}}
	cfg.ApplyDefaults()
	gov := governance.New(cfg, kp, st, au, registry.New())
	apRec, err := gov.CreateApproval("task-fb-3", "run-1", "step-1", "tp-fb", "alice", "it-ops", "p@v1", "trace-fb-3",
		&governance.ApprovalRequirement{
			ToolName: "alerting.ack_ticket", ArgsDigest: sign.DigestBytes([]byte("args")), IdempotencyKey: "idem-fb-3",
			SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible", Summary: "ack ticket", Rollback: "manual reopen",
		})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := gov.DecideApprovalAs(apRec.ApprovalID, "rejected", governance.ApproverIdentity{Subject: "approver-one", Roles: []string{"approver"}}, secretApproval); err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BSitCorrections)), "corr-fb-1", situation.CorrectionRecord{
			CorrectionID: "corr-fb-1", Kind: "set_status", Key: secretCorrKey, Actor: "ops",
			DeptID: "it-ops", Reason: secretCorrReason, CreatedAt: now - 2000,
		})
	}); err != nil {
		t.Fatal(err)
	}
	candidates, err := eval.CollectFeedback(st, now)
	if err != nil {
		t.Fatalf("collect feedback: %v", err)
	}
	if len(candidates) < 5 {
		t.Fatalf("expected at least 5 feedback candidates, got %d: %+v", len(candidates), candidates)
	}
	byKind := map[string]int{}
	for _, c := range candidates {
		byKind[c.Kind]++
		if !c.Desensitized || c.CandidateID == "" || c.Draft.CaseID != c.CandidateID || c.Draft.Source == nil {
			t.Fatalf("candidate not properly built: %+v", c)
		}
	}
	if byKind["failed_task_run"] < 2 || byKind["unknown"] != 1 || byKind["approval_rejected"] != 1 || byKind["manual_rewrite"] < 2 {
		t.Fatalf("feedback kinds unexpected: %v", byKind)
	}
	raw, err := json.Marshal(candidates)
	if err != nil {
		t.Fatal(err)
	}
	blob := string(raw)
	for _, secret := range []string{secretIntent, secretReason, secretRunReason, secretInput, secretUnknown, secretApproval, secretCorrKey, secretCorrReason} {
		if strings.Contains(blob, secret) {
			t.Fatalf("feedback candidate leaked sensitive text %q: %s", secret, blob)
		}
	}
	persisted, err := eval.ListCandidates(st)
	if err != nil {
		t.Fatal(err)
	}
	if len(persisted) != len(candidates) {
		t.Fatalf("persisted candidates=%d want %d", len(persisted), len(candidates))
	}
	second, err := eval.CollectFeedback(st, now)
	if err != nil {
		t.Fatal(err)
	}
	persisted2, _ := eval.ListCandidates(st)
	if len(second) != len(candidates) || len(persisted2) != len(persisted) {
		t.Fatalf("feedback collection not idempotent: second=%d persisted2=%d", len(second), len(persisted2))
	}
}

func TestMS09InferenceProviderEnhancements(t *testing.T) {
	var mu sync.Mutex
	var hits int
	var lastAuth string
	var lastBody map[string]any
	var lastHeaders http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		mu.Lock()
		hits++
		attempt := hits
		lastAuth = r.Header.Get("Authorization")
		lastHeaders = r.Header.Clone()
		lastBody = map[string]any{}
		_ = json.Unmarshal(raw, &lastBody)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch attempt {
		case 1:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"backend"}`))
		case 2:
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate limited"}`))
		default:
			_, _ = w.Write([]byte(`{"model":"test-model","choices":[{"message":{"content":"{\"summary\":\"ok\",\"steps\":[{\"tool_name\":\"alerting.get_ticket\",\"params\":{\"ticket_id\":\"T-1\"}}]}"}}],"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500}}`))
		}
	}))
	defer srv.Close()
	t.Setenv("MS09_BASE_URL", srv.URL)
	t.Setenv("MS09_API_KEY", "test-placeholder-key")
	t.Setenv("MS09_MODEL", "test-model")
	base := inference.NewOpenAICompat(config.OpenAICompatConf{
		BaseURLEnv: "MS09_BASE_URL", APIKeyEnv: "MS09_API_KEY", ModelEnv: "MS09_MODEL",
		TimeoutMs: 1000, CostPer1KInputUsd: 0.001, CostPer1KOutputUsd: 0.002,
	})
	provider := inference.NewWithRetry(base, inference.RetryOptions{MaxAttempts: 3, Backoff: 0, Timeout: 2 * time.Second})
	dec, err := provider.Decide(context.Background(), &inference.Request{
		TaskID: "task-inf-1", RunID: "run-1", DeptID: "it-ops", Requester: "alice",
		TraceID: "trace-inf-1", ModelTier: "tier-a", Budget: config.BudgetConfig{MaxTokens: 128, MaxToolCalls: 4},
		Skill: &inference.SkillContext{SkillID: "alert-triage", Version: "1.0.0", Content: "skill text", ProcedureJSON: "{}", BoundTools: []string{"alerting.get_ticket"}},
	})
	if err != nil {
		t.Fatalf("provider decide via retry failed: %v", err)
	}
	mu.Lock()
	gotHits := hits
	auth := lastAuth
	body := lastBody
	headers := lastHeaders
	mu.Unlock()
	if gotHits != 3 {
		t.Fatalf("expected 3 provider attempts (500,429,200), got %d", gotHits)
	}
	if auth != "Bearer test-placeholder-key" {
		t.Fatalf("authorization header not injected from env: %q", auth)
	}
	if dec.ModelProfile != "openai-compatible:test-model" || dec.TokenUsage != 1500 {
		t.Fatalf("decision profile/usage unexpected: %+v", dec)
	}
	if dec.CostUsd < 0.0019 || dec.CostUsd > 0.0021 {
		t.Fatalf("decision cost unexpected: %f", dec.CostUsd)
	}
	if dec.Steps == nil || len(dec.Steps) != 1 || dec.Steps[0].ToolName != "alerting.get_ticket" {
		t.Fatalf("decision steps unexpected: %+v", dec.Steps)
	}
	if body["max_tokens"] == nil || body["model"] != "test-model" {
		t.Fatalf("request max_tokens/model passthrough missing: %v", body)
	}
	userBudgetFound := false
	for _, m := range asList(body["messages"]) {
		content := asStr(asMap(m)["content"])
		if strings.Contains(content, `"budget"`) && strings.Contains(content, `"max_tool_calls":4`) {
			userBudgetFound = true
		}
	}
	if !userBudgetFound {
		t.Fatalf("request budget passthrough missing from context packet: %v", body)
	}
	if headers.Get("X-AgentOS-Task-Id") != "task-inf-1" || headers.Get("X-AgentOS-Dept-Id") != "it-ops" ||
		headers.Get("X-AgentOS-Model-Tier") != "tier-a" || !strings.HasPrefix(headers.Get("traceparent"), "00-") {
		t.Fatalf("identifier headers/traceparent missing: %v", headers)
	}
	mu.Lock()
	hits = 0
	mu.Unlock()
	srvInvalid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"test-model","choices":[{"message":{"content":"this is not json"}}],"usage":{"total_tokens":80}}`))
	}))
	defer srvInvalid.Close()
	t.Setenv("MS09_BASE_URL", srvInvalid.URL)
	costCfg := config.OpenAICompatConf{
		BaseURLEnv: "MS09_BASE_URL", APIKeyEnv: "MS09_API_KEY", ModelEnv: "MS09_MODEL",
		TimeoutMs: 1000, CostPer1KInputUsd: 0.001, CostPer1KOutputUsd: 0.002,
	}
	invalidProvider := inference.NewWithRetry(inference.NewOpenAICompat(costCfg), inference.RetryOptions{MaxAttempts: 2, Backoff: 0, Timeout: 2 * time.Second})
	_, ierr := invalidProvider.Decide(context.Background(), &inference.Request{TaskID: "t", RunID: "r", Skill: &inference.SkillContext{SkillID: "s"}})
	pe, ok := inference.AsProviderError(ierr)
	if !ok || pe.Kind != inference.ErrorInvalidOutput || pe.Attempts != 2 || pe.TokenUsage != 160 {
		t.Fatalf("invalid output error semantics unexpected: %+v err=%v", pe, ierr)
	}
	srvSlow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(250 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srvSlow.Close()
	t.Setenv("MS09_BASE_URL", srvSlow.URL)
	slowCfg := config.OpenAICompatConf{BaseURLEnv: "MS09_BASE_URL", APIKeyEnv: "MS09_API_KEY", ModelEnv: "MS09_MODEL", TimeoutMs: 40}
	slowProvider := inference.NewWithRetry(inference.NewOpenAICompat(slowCfg), inference.RetryOptions{MaxAttempts: 1, Backoff: 0, Timeout: 2 * time.Second})
	_, terr := slowProvider.Decide(context.Background(), &inference.Request{TaskID: "t", RunID: "r", Skill: &inference.SkillContext{SkillID: "s"}})
	tpe, ok := inference.AsProviderError(terr)
	if !ok || tpe.Kind != inference.ErrorTimeout {
		t.Fatalf("timeout error semantics unexpected: %+v err=%v", tpe, terr)
	}
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", "")
	t.Setenv("AGENTOS_ANSPIRE_API_KEY", "")
	t.Setenv("AGENTOS_ANSPIRE_MODEL", "")
	anspireCfg := &config.Config{Inference: config.InferenceConfig{Provider: "anspire"}}
	anspireCfg.ApplyDefaults()
	anspire, err := inference.New(anspireCfg)
	if err != nil {
		t.Fatalf("anspire stub construction failed: %v", err)
	}
	if anspire.Name() != "anspire" {
		t.Fatalf("anspire stub name=%s", anspire.Name())
	}
	_, aerr := anspire.Decide(context.Background(), &inference.Request{TaskID: "t", RunID: "r"})
	ape, ok := inference.AsProviderError(aerr)
	if !ok || ape.Kind != inference.ErrorNotConfigured || ape.Retryable {
		t.Fatalf("anspire unconfigured error unexpected: %+v err=%v", ape, aerr)
	}
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", "https://gateway.invalid/v6")
	t.Setenv("AGENTOS_ANSPIRE_API_KEY", "placeholder-not-a-secret")
	t.Setenv("AGENTOS_ANSPIRE_MODEL", "tier-a")
	if anspire.ModelProfile() != "anspire:tier-a" {
		t.Fatalf("anspire configured profile unexpected: %s", anspire.ModelProfile())
	}
}
