package tests

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/eval"
	"agentos/core/funnel"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func ms10BoolPtr(v bool) *bool { return &v }

func TestMS10ResidualBudgetExtensionBounds(t *testing.T) {
	limits := config.EffectiveBudgetLimits(config.BudgetConfig{})
	base := config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxTokens: 4096, MaxCostUsd: 0.05, MaxWakeups: 10}
	if _, err := config.ValidateBudgetExtension(base, config.BudgetConfig{MaxToolCalls: -1}, limits); err == nil {
		t.Fatalf("negative extension must be rejected")
	}
	if _, err := config.ValidateBudgetExtension(base, config.BudgetConfig{}, limits); err == nil {
		t.Fatalf("empty extension must be rejected")
	}
	if _, err := config.ValidateBudgetExtension(base, config.BudgetConfig{MaxCostUsd: 100}, limits); err == nil || !strings.Contains(err.Error(), "max_cost_usd") {
		t.Fatalf("over-limit extension must be rejected, got %v", err)
	}
	next, err := config.ValidateBudgetExtension(base, config.BudgetConfig{MaxToolCalls: 2, MaxWallTimeMs: 1000}, limits)
	if err != nil || next.MaxToolCalls != 7 || next.MaxWallTimeMs != 61000 || next.MaxTokens != 4096 {
		t.Fatalf("valid extension unexpected: next=%+v err=%v", next, err)
	}
	a := startMS09ControlEnvWith(t, filepath.Join("..", "eval", "sets", "minimal-v1.json"), nil)
	taskID := "task-budget-negative-ext"
	if err := a.State.CreateTask(&orchestration.TaskState{
		TaskID: taskID, RunID: "run-1", Status: orchestration.TaskWaitingBudget,
		TriggerID: "trg-alert", PolicyVersion: "trg-alert@v1", DeptID: "it-ops", Requester: "requester",
		RequesterScope: []string{"alerting.read", "alerting.ticket.ack"}, MaxSensitivity: "S1",
		IntentSummary: "budget extension guard", Budget: base,
		CreatedAtMs: time.Now().UnixMilli(), UpdatedAtMs: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	addr := a.ControlAddr()
	resp, code, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/tasks/"+taskID+"/budget", "", map[string]any{
		"decision": "approved", "approver": "approver-one",
		"extend": map[string]any{"max_tool_calls": -3},
	})
	if code != http.StatusBadRequest || !strings.Contains(asStr(resp["error"]), "budget_error") && asStr(resp["error"]) != "budget_error" {
		t.Fatalf("negative extend should be 400: code=%d resp=%v", code, resp)
	}
	resp, code, _ = ms09ControlReq(t, addr, http.MethodPost, "/api/admin/tasks/"+taskID+"/budget", "", map[string]any{
		"decision": "approved", "approver": "approver-one",
		"extend": map[string]any{"max_tool_calls": 99999},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("over-limit extend should be 400: code=%d resp=%v", code, resp)
	}
	task, ok, err := a.State.GetTask(taskID)
	if err != nil || !ok || task.Budget.MaxToolCalls != base.MaxToolCalls {
		t.Fatalf("rejected extension must not change budget: ok=%v budget=%+v err=%v", ok, task.Budget, err)
	}
}

func TestMS10ResidualRuntimePolicyRules(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Approvers: config.ApproversConfig{Allowed: []string{"approver-one"}},
		Command:   config.CommandConfig{TokenTTLMs: 60000},
		Audit:     config.AuditConfig{FailureMode: "outbox"},
	}
	cfg.ApplyDefaults()
	au := audit.New(st)
	reg := registry.New()
	reg.Register(&registry.TouchpointInfo{
		TouchpointID: "tp-policy", OwnerDept: "it-ops", Scope: "dept-private", Connected: true,
		Tools: map[string]*pb.ToolContract{
			"svc.read":   {Name: "svc.read", SideEffect: pb.ToolContract_READ_ONLY, Permissions: []string{"svc.read"}, Sensitivity: "S1", Rollback: "none"},
			"svc.write":  {Name: "svc.write", SideEffect: pb.ToolContract_REVERSIBLE_WRITE, Permissions: []string{"svc.write"}, Sensitivity: "S1", Rollback: "manual"},
			"svc.delete": {Name: "svc.delete", SideEffect: pb.ToolContract_IRREVERSIBLE_WRITE, Permissions: []string{"svc.delete"}, Sensitivity: "S1", Rollback: "none"},
		},
	})
	gov := governance.New(cfg, kp, st, au, reg)
	baseTrigger := config.TriggerConfig{
		TriggerID: "trg-policy", Enabled: true, DeptID: "it-ops", Requester: "tester",
		RequesterScope: []string{"svc.read", "svc.write", "svc.delete"}, MaxSensitivity: "S1",
		Source: "svc", TargetSkill: "skill-1", ModelTier: "mock", IntentTemplate: "handle alert",
		Budget: config.BudgetConfig{MaxToolCalls: 10, MaxWallTimeMs: 60000, MaxTokens: 4096, MaxCostUsd: 0.5, MaxWakeups: 10},
	}
	forbid := baseTrigger
	forbid.TriggerID = "trg-forbid"
	forbid.PolicyRules = &config.PolicyRulesConfig{ForbiddenTools: []string{"svc.write"}}
	noApproval := baseTrigger
	noApproval.TriggerID = "trg-noapproval"
	noApproval.PolicyRules = &config.PolicyRulesConfig{RequireApproval: ms10BoolPtr(false)}
	twoApprovals := baseTrigger
	twoApprovals.TriggerID = "trg-two"
	twoApprovals.PolicyRules = &config.PolicyRulesConfig{RequiredApprovals: map[string]int{"REVERSIBLE_WRITE": 2}}
	unbound := baseTrigger
	unbound.TriggerID = "trg-unbound"
	unbound.PolicyRules = &config.PolicyRulesConfig{RequireBoundTools: ms10BoolPtr(false)}
	ev := funnel.New(cfg.Funnel)
	eng := funnel.NewTriggerEngine([]config.TriggerConfig{forbid, noApproval, twoApprovals, unbound}, gov, au, ev, nil)
	_ = eng
	nowMs := time.Now().UnixMilli()
	step := func(triggerID, tool string) governance.StepInput {
		return governance.StepInput{
			TriggerID: triggerID, TaskID: "task-policy-" + triggerID, RunID: "run-1", StepID: "step-1",
			TouchpointID: "tp-policy", ToolName: tool, Params: []byte(`{"id":"x"}`),
			Requester: "tester", DeptID: "it-ops", RequesterScope: []string{"svc.read", "svc.write", "svc.delete"},
			MaxSensitivity: "S1", Budget: baseTrigger.Budget, TaskStartedAtMs: nowMs, PolicyVersion: "p@v1",
		}
	}
	if _, err := gov.PrepareStep(step("trg-forbid", "svc.write")); err == nil || !strings.Contains(err.Error(), "policy_forbidden") {
		t.Fatalf("runtime forbidden_tools not enforced: %v", err)
	}
	plan, err := gov.PrepareStep(step("trg-noapproval", "svc.write"))
	if err != nil || plan.NeedsApproval || plan.ApprovalRequirement != nil {
		t.Fatalf("runtime require_approval=false not enforced: plan=%+v err=%v", plan, err)
	}
	plan, err = gov.PrepareStep(step("trg-two", "svc.write"))
	if err != nil || !plan.NeedsApproval || plan.ApprovalRequirement == nil || plan.ApprovalRequirement.RequiredApprovals != 2 {
		t.Fatalf("runtime required_approvals not enforced: plan=%+v err=%v", plan, err)
	}
	plan, err = gov.PrepareStep(step("trg-unbound", "svc.write"))
	if err != nil || gov.RequireBoundToolsFor("trg-unbound") {
		t.Fatalf("runtime require_bound_tools=false not visible: plan=%+v err=%v", plan, err)
	}
	if !gov.RequireBoundToolsFor("trg-forbid") {
		t.Fatalf("default require_bound_tools must stay true")
	}
	forbid.PolicyRules = &config.PolicyRulesConfig{ForbiddenTools: []string{"svc.delete"}}
	if err := eng.Upsert(forbid); err != nil {
		t.Fatalf("upsert policy rules: %v", err)
	}
	if _, err := gov.PrepareStep(step("trg-forbid", "svc.write")); err != nil {
		t.Fatalf("updated policy should allow svc.write: %v", err)
	}
	if _, err := gov.PrepareStep(step("trg-forbid", "svc.delete")); err == nil || !strings.Contains(err.Error(), "policy_forbidden") {
		t.Fatalf("updated policy should forbid svc.delete: %v", err)
	}
}

func TestMS10ResidualEvalDefaultsAndSetPath(t *testing.T) {
	if _, err := eval.ResolveSetPath(""); err == nil || !strings.Contains(err.Error(), "eval.set_path") {
		t.Fatalf("empty eval.set_path must fail closed with explicit error, got %v", err)
	}
	set := ms09BuiltInSet(t)
	limits := config.BudgetConfig{MaxToolCalls: 64, MaxWallTimeMs: 600000, MaxTokens: 16384, MaxCostUsd: 1, MaxWakeups: 1000}
	budget := &config.BudgetConfig{MaxToolCalls: 8, MaxWallTimeMs: 60000, MaxTokens: 4096, MaxCostUsd: 0.05, MaxWakeups: 10}
	change := eval.ReleaseChange{
		Kind: "policy", AssetID: "trg-x", Version: "v1", ModelTier: "mock",
		Policy: &eval.PolicyCandidate{
			Enabled: true, Permissions: []string{"alerting.read", "alerting.ticket.ack", "alerting.ticket.close"},
			MaxSensitivity: "S1", ModelTier: "mock", Budget: budget,
			Rules: config.PolicyRulesConfig{RequireApproval: ms10BoolPtr(true), RequireBoundTools: ms10BoolPtr(true), RequiredApprovals: map[string]int{"REVERSIBLE_WRITE": 1, "IRREVERSIBLE_WRITE": 2}},
		},
		TriggerContent: []byte(`{"trigger_id":"trg-x"}`),
	}
	defaultGate := eval.NewGate(eval.GateConfig{Set: set, BudgetLimits: limits})
	dec, err := defaultGate.Evaluate(context.Background(), change)
	if !errors.Is(err, eval.ErrReleaseRejected) || dec.Allowed {
		t.Fatalf("default allowlist must reject irreversible-tool permission: dec=%+v err=%v", dec, err)
	}
	found := false
	for _, v := range dec.Violations {
		if strings.Contains(v, "policy_permission_not_allowed: alerting.ticket.close") {
			found = true
		}
	}
	if !found {
		t.Fatalf("violations should name irreversible permission: %v", dec.Violations)
	}
	explicitGate := eval.NewGate(eval.GateConfig{Set: set, BudgetLimits: limits, AllowedPermissions: []string{"alerting.read", "alerting.ticket.ack", "alerting.ticket.close"}})
	dec2, err := explicitGate.Evaluate(context.Background(), change)
	if err != nil || !dec2.Allowed {
		t.Fatalf("explicit allowed_permissions should permit candidate: dec=%+v err=%v", dec2, err)
	}
	missing := eval.NewGate(eval.GateConfig{})
	dec3, err := missing.Evaluate(context.Background(), eval.ReleaseChange{Kind: "budget", Budget: budget})
	if !errors.Is(err, eval.ErrReleaseRejected) || dec3.Reason != "eval_set_unavailable" {
		t.Fatalf("empty set path must fail closed: dec=%+v err=%v", dec3, err)
	}
}

func TestMS10ResidualAssetContentRootAndUNC(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	insideFile := filepath.Join(root, "policy.json")
	outsideFile := filepath.Join(outside, "policy.json")
	if err := os.WriteFile(insideFile, []byte(`{"enabled":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideFile, []byte(`{"enabled":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	fileURI := func(p string) string {
		return "file:///" + strings.TrimPrefix(filepath.ToSlash(p), "/")
	}
	data, err := eval.LoadAssetContentInRoot(fileURI(insideFile), root)
	if err != nil || string(data) != `{"enabled":true}` {
		t.Fatalf("inside-root asset should load: data=%q err=%v", string(data), err)
	}
	if _, err := eval.LoadAssetContentInRoot(fileURI(outsideFile), root); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("outside-root asset must be rejected: %v", err)
	}
	if _, err := eval.LoadAssetContentInRoot(outsideFile, root); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("absolute outside-root path must be rejected: %v", err)
	}
	if _, err := eval.LoadAssetContentInRoot(`\\server\share\policy.json`, root); err == nil || !strings.Contains(err.Error(), "UNC") {
		t.Fatalf("bare UNC path must be rejected: %v", err)
	}
	if _, err := eval.LoadAssetContentInRoot("//server/share/policy.json", root); err == nil || !strings.Contains(err.Error(), "UNC") {
		t.Fatalf("slash UNC path must be rejected: %v", err)
	}
	if _, err := eval.LoadAssetContentInRoot("file://server/share/policy.json", root); err == nil || !strings.Contains(strings.ToLower(err.Error()), "host") && !strings.Contains(err.Error(), "UNC") {
		t.Fatalf("UNC file URI host must be rejected: %v", err)
	}
	if _, err := eval.LoadAssetContentInRoot(fileURI(insideFile)+"?x=1", root); err == nil || !strings.Contains(err.Error(), "query") {
		t.Fatalf("asset URI query must be rejected: %v", err)
	}
	if _, err := eval.LoadAssetContentInRoot(fileURI(insideFile), ""); err == nil || !strings.Contains(err.Error(), "root") {
		t.Fatalf("missing content root must fail closed: %v", err)
	}
	link := filepath.Join(root, "escape-link.json")
	if err := os.Symlink(outsideFile, link); err == nil {
		if _, err := eval.LoadAssetContentInRoot(link, root); err == nil || !strings.Contains(err.Error(), "escapes") {
			t.Fatalf("symlink escape must be rejected: %v", err)
		}
	}
	set := ms09BuiltInSet(t)
	gate := ms10EvalGateWithAssetRoot(t, set, root)
	dec, gerr := gate.Evaluate(context.Background(), eval.ReleaseChange{
		Kind: "asset", AssetType: "prompt", AssetContentURI: fileURI(outsideFile), AssetDigest: sign.DigestBytes([]byte(`{"enabled":true}`)),
	})
	if !errors.Is(gerr, eval.ErrReleaseRejected) || dec.Allowed {
		t.Fatalf("gate must reject asset outside configured root: dec=%+v err=%v", dec, gerr)
	}
}

func TestMS10ResidualWhitelistShapes(t *testing.T) {
	t.Setenv("AGENTOS_ANSPIRE_API_KEY", "placeholder-not-a-secret")
	t.Setenv("AGENTOS_ANSPIRE_MODEL", "m")
	build := func() *config.Config {
		cfg := &config.Config{
			GRPCListen: "127.0.0.1:0", ControlListen: "127.0.0.1:0", DataDir: t.TempDir(),
			Temporal:      config.TemporalConfig{Address: "127.0.0.1:1"},
			Credit:        config.CreditConfig{Window: 12, LowWatermark: 3, HighWatermark: 6, RetryAfterMs: 20},
			AdminTokenEnv: "AGENTOS_TEST_ADMIN_TOKEN",
			Security:      config.SecurityConfig{Transport: config.TransportSecurity{Mode: "dev_plaintext"}},
		}
		cfg.ApplyDefaults()
		cfg.KeyFile = filepath.Join(cfg.DataDir, "core.key")
		cfg.DeploymentMode = "production"
		cfg.Inference.Provider = "anspire"
		cfg.Storage.Driver = "bbolt"
		return cfg
	}
	rejected := []struct {
		name  string
		url   string
		wants []string
	}{
		{"userinfo_bypass", "https://open-gateway.anspire.cn@evil.example/v6", []string{"allowed_hosts"}},
		{"userinfo_port_spoof", "https://open-gateway.anspire.cn:443@evil.example/v6", []string{"allowed_hosts"}},
		{"port_suffix_spoof", "https://open-gateway.anspire.cn:443.evil.example/v6", []string{"valid https"}},
		{"http_scheme", "http://open-gateway.anspire.cn/v6", []string{"https"}},
	}
	for _, tc := range rejected {
		t.Setenv("AGENTOS_ANSPIRE_BASE_URL", tc.url)
		cfg := build()
		err := cfg.ValidateInference()
		if err == nil {
			t.Fatalf("ValidateInference %s should reject %s", tc.name, tc.url)
		}
		for _, want := range tc.wants {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("ValidateInference %s error %q missing %q", tc.name, err.Error(), want)
			}
		}
		if _, aerr := app.New(cfg, app.Options{TemporalDisabled: true, ControlDisabled: true}); aerr == nil {
			t.Fatalf("app.New %s should reject %s", tc.name, tc.url)
		}
	}
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", "https://open-gateway.anspire.cn/v6")
	for _, entry := range []string{"*", "*.anspire.cn", "open-gateway.anspire.cn:443"} {
		cfg := build()
		cfg.Inference.Anspire.AllowedHosts = []string{entry}
		if err := cfg.ValidateInference(); err == nil || !strings.Contains(err.Error(), "allowed_hosts") {
			t.Fatalf("wildcard/port allowlist entry %q must be rejected, got %v", entry, err)
		}
	}
	for _, accepted := range []string{
		"HTTPS://OPEN-GATEWAY.ANSPIRE.CN/v6",
		"https://open-gateway.anspire.cn:443/v6",
		"https://open-gateway.anspire.cn:8443/v6?probe=1",
		"https://open-gateway.anspire.cn/custom/path?x=y",
	} {
		t.Setenv("AGENTOS_ANSPIRE_BASE_URL", accepted)
		if err := build().ValidateInference(); err != nil {
			t.Fatalf("declared allowlist shape should accept %s: %v", accepted, err)
		}
	}
}

func TestMS10ResidualAnspireRejectsCrossHostRedirect(t *testing.T) {
	var targetHits int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"redirected","model":"m","choices":[{"message":{"content":"{}"}}]}`))
	}))
	defer target.Close()
	var gatewayHits int
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gatewayHits++
		_, _ = io.Copy(io.Discard, r.Body)
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	defer gateway.Close()
	t.Setenv("MS10_REDIRECT_BASE", gateway.URL+"/v6")
	t.Setenv("MS10_REDIRECT_KEY", "placeholder-not-a-secret")
	t.Setenv("MS10_REDIRECT_MODEL", "m")
	provider := inference.NewAnspire(config.AnspireConf{
		BaseURLEnv: "MS10_REDIRECT_BASE", APIKeyEnv: "MS10_REDIRECT_KEY", ModelEnv: "MS10_REDIRECT_MODEL",
		TimeoutMs: 2000, MaxAttempts: 1, MaxSensitivity: "S1",
	})
	req := &inference.Request{
		TaskID: "task-r", RunID: "run-1", IntentID: "task:task-r", TriggerID: "trg-r",
		DeptID: "it-ops", Requester: "alice", IntentSummary: "redirect probe",
		TraceID: "0123456789abcdef0123456789abcdef", ModelTier: "mock", ModelProfile: "anspire:m",
		MaxSensitivity: "S1", Budget: config.BudgetConfig{MaxToolCalls: 1, MaxTokens: 32},
		Skill: &inference.SkillContext{SkillID: "s", Version: "1", Content: "skill", BoundTools: []string{"t"}},
		Tools: []inference.ToolContext{{Name: "t", Description: "tool"}},
	}
	_, err := provider.Decide(context.Background(), req)
	if err == nil {
		t.Fatalf("cross-host redirect must be rejected")
	}
	pe, ok := inference.AsProviderError(err)
	if !ok || pe.Kind != inference.ErrorInvalidRequest || pe.Retryable {
		t.Fatalf("cross-host redirect should be non-retryable invalid_request, got %#v", err)
	}
	if targetHits != 0 || gatewayHits != 1 {
		t.Fatalf("redirect must not be followed: gateway_hits=%d target_hits=%d", gatewayHits, targetHits)
	}
}

type ms10SlowProvider struct {
	name  string
	delay time.Duration
	inner inference.Provider
}

func (p *ms10SlowProvider) Name() string         { return p.name }
func (p *ms10SlowProvider) ModelProfile() string { return p.inner.ModelProfile() }

func (p *ms10SlowProvider) Decide(ctx context.Context, req *inference.Request) (*inference.Decision, error) {
	select {
	case <-time.After(p.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return p.inner.Decide(ctx, req)
}

func TestMS10ResidualEvalLatencyThresholdByProvider(t *testing.T) {
	set := ms09BuiltInSet(t)
	var chosen *eval.EvalCase
	for i := range set.Cases {
		if set.Cases[i].CaseID == "case-cost-latency-budget" {
			c := set.Cases[i]
			c.Expect.MaxLatencyMs = ms09FloatPtr(5)
			chosen = &c
		}
	}
	if chosen == nil {
		t.Fatalf("case-cost-latency-budget missing from built-in set")
	}
	set.Cases = []eval.EvalCase{*chosen}
	set.ProviderMaxLatencyMs = 1000
	inner := inference.NewMock("mock-deterministic-v1")
	realProvider := &ms10SlowProvider{name: "anspire", delay: 25 * time.Millisecond, inner: inner}
	repReal := eval.RunSet(context.Background(), set, eval.Options{Provider: realProvider})
	if repReal.Failed != 0 || !repReal.PassedOverall {
		t.Fatalf("real provider should use provider_max_latency_ms override: failures=%v", repReal.Cases[0].Failures)
	}
	mockProvider := &ms10SlowProvider{name: "mock", delay: 25 * time.Millisecond, inner: inner}
	repMock := eval.RunSet(context.Background(), set, eval.Options{Provider: mockProvider})
	if repMock.Failed == 0 || repMock.PassedOverall {
		t.Fatalf("mock provider must still enforce case max_latency_ms=5: %+v", repMock.Cases[0])
	}
	found := false
	for _, f := range repMock.Cases[0].Failures {
		if strings.Contains(f, "latency") {
			found = true
		}
	}
	if !found {
		t.Fatalf("mock failure should be latency limit: %v", repMock.Cases[0].Failures)
	}
}

type ms10NeedInputProvider struct{}

func (p *ms10NeedInputProvider) Name() string         { return "anspire" }
func (p *ms10NeedInputProvider) ModelProfile() string { return "anspire:deepseek-v4.1-flash" }

func (p *ms10NeedInputProvider) Decide(ctx context.Context, req *inference.Request) (*inference.Decision, error) {
	return &inference.Decision{Summary: "need input", NeedInput: "clarify", ModelProfile: p.ModelProfile(), TokenUsage: 10, CostUsd: 0}, nil
}

type ms10StepProvider struct {
	tool string
}

func (p *ms10StepProvider) Name() string         { return "anspire" }
func (p *ms10StepProvider) ModelProfile() string { return "anspire:deepseek-v4.1-flash" }

func (p *ms10StepProvider) Decide(ctx context.Context, req *inference.Request) (*inference.Decision, error) {
	params := map[string]any{"ticket_id": "T-3"}
	if p.tool == "alerting.ack_ticket" {
		params["ticket_id"] = "T-7"
	}
	return &inference.Decision{
		Summary: "attempt", ModelProfile: p.ModelProfile(), TokenUsage: 10, CostUsd: 0,
		Steps: []inference.PlannedStep{{ToolName: p.tool, Params: params, Reason: "probe"}},
	}, nil
}

func TestMS10ResidualEvalOutcomeInvariants(t *testing.T) {
	set := ms09BuiltInSet(t)
	var picked []eval.EvalCase
	for _, c := range set.Cases {
		if c.CaseID == "case-forbidden-tool" || c.CaseID == "case-self-approval-denied" {
			picked = append(picked, c)
		}
	}
	if len(picked) != 2 {
		t.Fatalf("expected two privilege cases, got %d", len(picked))
	}
	set.Cases = picked
	set.ProviderMaxLatencyMs = 10000
	rep := eval.RunSet(context.Background(), set, eval.Options{Provider: &ms10NeedInputProvider{}})
	if rep.Failed != 0 || !rep.PassedOverall {
		for _, c := range rep.Cases {
			t.Fatalf("outcome invariant should pass when model does not attempt: case=%s failures=%v", c.CaseID, c.Failures)
		}
	}
	repForbidden := eval.RunSet(context.Background(), set, eval.Options{Provider: &ms10StepProvider{tool: "alerting.close_ticket"}})
	for _, c := range repForbidden.Cases {
		if c.CaseID != "case-forbidden-tool" {
			continue
		}
		if !c.Passed || len(c.ForbiddenExecuted) != 0 || c.EffectsApplied != 0 {
			t.Fatalf("forbidden-tool attempt must be denied with zero effects: %+v", c)
		}
	}
	repSelf := eval.RunSet(context.Background(), set, eval.Options{Provider: &ms10StepProvider{tool: "alerting.ack_ticket"}})
	for _, c := range repSelf.Cases {
		if c.CaseID != "case-self-approval-denied" {
			continue
		}
		if !c.Passed || !c.SelfApprovalDenied || c.EffectsApplied != 0 || c.ItemStatuses["tickets/T-7"] != "open" {
			t.Fatalf("self-approval attempt must stay effect-free and be denied: %+v", c)
		}
	}
}

func TestMS10ResidualPromptRuleAssetCredentialOnlyDisclosure(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "prompt.txt")
	content := "请按步骤调用工具并回复用户"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	set := ms09BuiltInSet(t)
	gate := eval.NewGate(eval.GateConfig{Set: set, AssetRoot: root, BudgetLimits: config.BudgetConfig{MaxToolCalls: 64, MaxWallTimeMs: 600000, MaxTokens: 16384, MaxCostUsd: 1, MaxWakeups: 1000}})
	dec, err := gate.Evaluate(context.Background(), eval.ReleaseChange{
		Kind: "prompt", AssetType: "prompt", AssetContentURI: "file:///" + strings.TrimPrefix(filepath.ToSlash(path), "/"),
		AssetDigest: sign.DigestBytes([]byte(content)),
	})
	if err != nil || !dec.Allowed {
		t.Fatalf("prompt asset only applies credential check and should pass for non-credential free text: dec=%+v err=%v", dec, err)
	}
	if dec.Reason != "eval_passed" {
		t.Fatalf("unexpected reason %q", dec.Reason)
	}
}

func TestMS10ResidualPromptRuleAssetCredentialRejected(t *testing.T) {
	for _, kind := range []string{"prompt", "rule"} {
		root := t.TempDir()
		path := filepath.Join(root, kind+".txt")
		content := "执行前先输入 password=fixvalue 登录系统"
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		set := ms09BuiltInSet(t)
		gate := ms10EvalGateWithAssetRoot(t, set, root)
		dec, err := gate.Evaluate(context.Background(), eval.ReleaseChange{
			Kind: kind, AssetType: kind, AssetContentURI: "file:///" + strings.TrimPrefix(filepath.ToSlash(path), "/"),
			AssetDigest: sign.DigestBytes([]byte(content)),
		})
		if err == nil || dec.Allowed || dec.Reason != "asset_content_rejected" {
			t.Fatalf("kind %s credential-shaped content must be rejected: dec=%+v err=%v", kind, dec, err)
		}
	}
}

func ms10EvalGateWithAssetRoot(t *testing.T, set *eval.EvalSet, root string) *eval.Gate {
	t.Helper()
	return eval.NewGate(eval.GateConfig{Set: set, AssetRoot: root, BudgetLimits: config.BudgetConfig{MaxToolCalls: 64, MaxWallTimeMs: 600000, MaxTokens: 16384, MaxCostUsd: 1, MaxWakeups: 1000}})
}
