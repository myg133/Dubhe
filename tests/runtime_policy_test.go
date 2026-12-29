package tests

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/governance"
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
