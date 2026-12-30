package orchestration

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/anchorloop"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func newBoundedActivityFixture(t *testing.T, mut func(*config.Config)) (*Activities, *governance.Governance, *pb.ToolContract) {
	t.Helper()
	cfg := &config.Config{
		Command:   config.CommandConfig{TimeoutMs: 5000, TokenTTLMs: 30000},
		Approvers: config.ApproversConfig{Allowed: []string{"approver-a"}, CredentialTTLMs: 60000, ApprovalTTLMs: 120000},
		Budgets:   config.BudgetsConfig{Default: config.BudgetConfig{MaxWallTimeMs: 60000}, WakeupQuotaPerMin: 10},
	}
	cfg.ApplyDefaults()
	cfg.Evidence.SamplingRateS2 = 0.15
	if mut != nil {
		mut(cfg)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "orch.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	kp, _ := sign.GenerateKeyPair()
	au := audit.New(st)
	reg := registry.New()
	modelRef := "ui-navigator@1.0.0#sha256:" + strings.Repeat("a", 64)
	tool := &pb.ToolContract{
		Name: "ui.input_text", Description: "input text", InputSchema: `{"type":"object"}`,
		SideEffect: pb.ToolContract_REVERSIBLE_WRITE, Permissions: []string{"svc.write"}, Sensitivity: "S2",
		Rollback: "manual",
		ExecutionPolicy: &pb.ExecutionPolicy{
			ExecutionMode:  anchorloop.ExecutionModeBoundedLoop,
			EvidenceTypes:  []string{"masked_screenshot_sequence", "action_log", "selfcheck"},
			Postconditions: []string{"field_value_equals_text_digest"},
			AllowedActions: []string{"click", "type_text", "done"},
			ModelRef:       modelRef, Bounds: anchorloop.BoundsToProto(anchorloop.DefaultBounds()),
			SamplingRate: anchorloop.DefaultSamplingRateS2, S3Excluded: true,
		},
	}
	if err := reg.Register(&registry.TouchpointInfo{
		TouchpointID: "tp-1", OwnerDept: "it-ops", Scope: "shared", Connected: true,
		Tools: map[string]*pb.ToolContract{tool.Name: tool},
	}); err != nil {
		t.Fatal(err)
	}
	gov := governance.New(cfg, kp, st, au, reg)
	acts := &Activities{Cfg: cfg, State: NewStateStore(st), Reg: reg, Gov: gov, Audit: au}
	return acts, gov, tool
}

func TestBuildBoundedGrantBindsScopeAndSigns(t *testing.T) {
	acts, gov, tool := newBoundedActivityFixture(t, nil)
	params, _ := json.Marshal(map[string]any{"target_process": "notepad", "window_id": "win-0000000000001234", "text": "hello"})
	argsDigest, _ := sign.DigestJSON(params)
	task := &TaskState{
		TaskID: "task-1", RunID: "run-1", SkillRef: "tp-1/ui_input_text@1.0.0#sha256:" + strings.Repeat("c", 64),
		Budget: config.BudgetConfig{MaxWallTimeMs: 60000},
	}
	step := &StepState{StepID: "step-1", ToolName: "ui.input_text", Params: params}
	plan := &governance.StepPlan{Tool: tool, ArgsDigest: argsDigest, IdempotencyKey: "idem-1"}
	nowMs := int64(1700000100000)
	grant, err := acts.buildBoundedGrant(task, step, plan, "apr-1", nowMs)
	if err != nil {
		t.Fatal(err)
	}
	if grant == nil || grant.FunctionTool != "ui.input_text" || grant.ApprovalId != "apr-1" || grant.TaskId != "task-1" {
		t.Fatalf("grant bindings unexpected: %+v", grant)
	}
	if len(grant.AllowedProcesses) != 1 || grant.AllowedProcesses[0].Id != "notepad" || len(grant.WindowScope) != 1 {
		t.Fatalf("grant scope unexpected: %+v", grant)
	}
	if grant.MaxSteps != 12 || grant.MaxActions != 10 || grant.TimeBudgetMs != 20000 || grant.TtlMs != 120000 || grant.SamplingRate != 0.15 {
		t.Fatalf("grant bounds unexpected: %+v", grant)
	}
	if err := anchorloop.VerifyGrant(gov.KeyPair().Public, grant); err != nil {
		t.Fatalf("grant signature invalid: %v", err)
	}
	if grant.ExpiresAtMs != nowMs+grant.TtlMs {
		t.Fatalf("grant expiry unexpected: %+v", grant)
	}
}

func TestBuildBoundedGrantTimeoutAlignmentRejected(t *testing.T) {
	acts, _, tool := newBoundedActivityFixture(t, func(c *config.Config) {
		c.Inference.TimeoutMs = 25000
	})
	params := []byte(`{"target_process":"notepad"}`)
	digest, _ := sign.DigestJSON(params)
	task := &TaskState{TaskID: "task-1", RunID: "run-1", Budget: config.BudgetConfig{MaxWallTimeMs: 60000}}
	step := &StepState{StepID: "step-1", ToolName: "ui.input_text", Params: params}
	plan := &governance.StepPlan{Tool: tool, ArgsDigest: digest, IdempotencyKey: "idem-1"}
	if _, err := acts.buildBoundedGrant(task, step, plan, "apr-1", 1700000100000); err == nil || !strings.Contains(err.Error(), "timeout_alignment_invalid") {
		t.Fatalf("expected timeout alignment rejection, got %v", err)
	}
}
