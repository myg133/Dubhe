package governance

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func newTestGovernance(t *testing.T) (*Governance, *config.Config, *sign.KeyPair) {
	t.Helper()
	cfg := &config.Config{
		Command:   config.CommandConfig{TimeoutMs: 5000, TokenTTLMs: 30000},
		Approvers: config.ApproversConfig{Allowed: []string{"approver-a", "approver-b", "requester"}, CredentialTTLMs: 60000, ApprovalTTLMs: 120000},
		Budgets:   config.BudgetsConfig{Default: config.BudgetConfig{MaxToolCalls: 3, MaxWallTimeMs: 1000}, WakeupQuotaPerMin: 2},
	}
	cfg.ApplyDefaults()
	st, err := store.Open(filepath.Join(t.TempDir(), "gov.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	kp, _ := sign.GenerateKeyPair()
	au := audit.New(st)
	reg := registry.New()
	reg.Register(&registry.TouchpointInfo{
		TouchpointID: "tp-1", OwnerDept: "it-ops", Scope: "shared", Connected: true,
		Tools: map[string]*pb.ToolContract{
			"svc.read": {
				Name: "svc.read", Description: "read", InputSchema: `{}`,
				SideEffect: pb.ToolContract_READ_ONLY, Permissions: []string{"svc.read"}, Sensitivity: "S1", Idempotent: true,
			},
			"svc.write": {
				Name: "svc.write", Description: "write", InputSchema: `{}`,
				SideEffect: pb.ToolContract_REVERSIBLE_WRITE, Permissions: []string{"svc.write"}, Sensitivity: "S1", Idempotent: true, Rollback: "revert",
			},
			"svc.delete": {
				Name: "svc.delete", Description: "delete", InputSchema: `{}`,
				SideEffect: pb.ToolContract_IRREVERSIBLE_WRITE, Permissions: []string{"svc.delete"}, Sensitivity: "S1", Idempotent: true, Rollback: "none",
			},
		},
	})
	return New(cfg, kp, st, au, reg), cfg, kp
}

func baseStepInput(tool string, params map[string]any) StepInput {
	b, _ := json.Marshal(params)
	return StepInput{
		TaskID: "task-1", RunID: "run-1", StepID: "step-1", TouchpointID: "tp-1", ToolName: tool,
		Params: b, Requester: "requester", DeptID: "it-ops",
		RequesterScope: []string{"svc.read", "svc.write", "svc.delete"}, MaxSensitivity: "S1",
		Budget:        config.BudgetConfig{MaxToolCalls: 3, MaxWallTimeMs: 60000},
		UsedToolCalls: 0, TaskStartedAtMs: time.Now().UnixMilli(), PolicyVersion: "p@v1", TraceID: "trace-1",
	}
}

func TestPermissionSensitivityAndBudgetGate(t *testing.T) {
	if !PermissionSatisfied([]string{"a", "b"}, []string{"a"}) || PermissionSatisfied([]string{"a"}, []string{"a", "b"}) {
		t.Fatal("PermissionSatisfied basic case failed")
	}
	if PermissionSatisfied([]string{}, nil) || !PermissionSatisfied([]string{"*"}, nil) {
		t.Fatal("empty permission requirement should demand wildcard (strictest)")
	}
	if !SensitivityAllowed("S2", "S1") || SensitivityAllowed("S1", "S2") || SensitivityAllowed("bad", "S1") {
		t.Fatal("SensitivityAllowed failed")
	}

	g, _, _ := newTestGovernance(t)
	in := baseStepInput("svc.read", map[string]any{"id": 1})

	in.RequesterScope = []string{"other"}
	if _, err := g.PrepareStep(in); err == nil || !strings.HasPrefix(err.Error(), "permission_denied") {
		t.Fatalf("expected permission_denied, got %v", err)
	}

	in = baseStepInput("svc.read", map[string]any{"id": 1})
	in.MaxSensitivity = "S0"
	if _, err := g.PrepareStep(in); err == nil || !strings.HasPrefix(err.Error(), "sensitivity_exceeded") {
		t.Fatalf("expected sensitivity_exceeded, got %v", err)
	}

	in = baseStepInput("svc.unknown", map[string]any{})
	if _, err := g.PrepareStep(in); err == nil || !strings.HasPrefix(err.Error(), "unknown_tool") {
		t.Fatalf("expected unknown_tool, got %v", err)
	}

	in = baseStepInput("svc.read", map[string]any{})
	in.TouchpointID = "tp-other"
	if _, err := g.PrepareStep(in); err == nil || !strings.HasPrefix(err.Error(), "tool_touchpoint_mismatch") {
		t.Fatalf("expected tool_touchpoint_mismatch, got %v", err)
	}

	in = baseStepInput("svc.read", map[string]any{})
	in.UsedToolCalls = 3
	if _, err := g.PrepareStep(in); err == nil || !strings.HasPrefix(err.Error(), "budget_exceeded") {
		t.Fatalf("expected budget_exceeded, got %v", err)
	}

	in = baseStepInput("svc.read", map[string]any{})
	in.TaskStartedAtMs = time.Now().Add(-2 * time.Hour).UnixMilli()
	if err := g.CheckBudget(in.Budget, 0, in.TaskStartedAtMs); err == nil || !IsBudgetExceeded(err) {
		t.Fatalf("expected wall time budget exceeded, got %v", err)
	}

	tok, cred, plan, err := g.AuthorizeCommand(baseStepInput("svc.read", map[string]any{"id": 1}))
	if err != nil || tok == nil || cred != nil || plan.NeedsApproval {
		t.Fatalf("read step authorize failed: err=%v plan=%+v", err, plan)
	}
	if err := sign.VerifyTokenSignature(g.KeyPair().Public, tok); err != nil {
		t.Fatalf("token signature: %v", err)
	}
	if tok.Audience != "tp-1" || tok.Sub != "requester" || tok.Act != CoreActor || tok.ExpiresAtMs <= time.Now().UnixMilli() {
		t.Fatalf("unexpected token claims: %+v", tok)
	}
}

func TestApprovalFlowArgsDigestAndDualApproval(t *testing.T) {
	g, _, _ := newTestGovernance(t)

	plan, err := g.PrepareStep(baseStepInput("svc.write", map[string]any{"id": 1, "v": "a"}))
	if err != nil {
		t.Fatal(err)
	}
	if !plan.NeedsApproval || plan.ApprovalRequirement == nil || plan.ApprovalRequirement.RequiredApprovals != 1 {
		t.Fatalf("write step should need 1 approval: %+v", plan)
	}
	if _, _, _, err := g.AuthorizeCommand(baseStepInput("svc.write", map[string]any{"id": 1, "v": "a"})); err == nil || !strings.HasPrefix(err.Error(), "approval_required") {
		t.Fatalf("write without approval must be blocked at gate, got %v", err)
	}
	req := plan.ApprovalRequirement
	if req.ArgsDigest != plan.ArgsDigest || req.IdempotencyKey != IdempotencyKey("task-1", "run-1", "step-1") {
		t.Fatalf("approval requirement binding mismatch: %+v", req)
	}

	rec, err := g.CreateApproval("task-1", "run-1", "step-1", "tp-1", "requester", "it-ops", "p@v1", "trace-1", req)
	if err != nil {
		t.Fatal(err)
	}

	if _, _, _, err := g.DecideApproval(rec.ApprovalID, "approved", "random-person", ""); err == nil || !strings.Contains(err.Error(), "not in the allowed") {
		t.Fatalf("disallowed approver should fail, got %v", err)
	}
	if _, _, _, err := g.DecideApproval(rec.ApprovalID, "approved", "requester", ""); err == nil || !strings.Contains(err.Error(), "cannot approve") {
		t.Fatalf("requester cannot approve own action, got %v", err)
	}
	if _, _, _, err := g.DecideApproval(rec.ApprovalID, "maybe", "approver-a", ""); err == nil {
		t.Fatal("invalid decision should fail")
	}

	rec, cred, final, err := g.DecideApproval(rec.ApprovalID, "approved", "approver-a", "looks good")
	if err != nil || !final || cred == nil || rec.Status != ApprovalApproved {
		t.Fatalf("approval failed: err=%v final=%v cred=%v status=%s", err, final, cred != nil, rec.Status)
	}
	if err := sign.VerifyApprovalCredential(g.KeyPair().Public, cred); err != nil {
		t.Fatalf("credential signature: %v", err)
	}

	if _, _, _, err := g.DecideApproval(rec.ApprovalID, "approved", "approver-b", ""); err == nil || !strings.Contains(err.Error(), "not pending") {
		t.Fatalf("decided approval should not be pending, got %v", err)
	}

	in := baseStepInput("svc.write", map[string]any{"id": 1, "v": "a"})
	in.Approval = cred
	tok, gotCred, plan2, err := g.AuthorizeCommand(in)
	if err != nil || tok == nil || gotCred == nil || !plan2.ApprovalValid {
		t.Fatalf("approved write should be authorized, got err=%v", err)
	}

	changed := baseStepInput("svc.write", map[string]any{"id": 1, "v": "b"})
	changed.Approval = cred
	if _, _, _, err := g.AuthorizeCommand(changed); err == nil || !strings.HasPrefix(err.Error(), "approval_invalid") {
		t.Fatalf("changed params must invalidate approval, got %v", err)
	}

	expired := proto.Clone(cred).(*pb.ApprovalCredential)
	expired.ExpiresAtMs = time.Now().Add(-time.Minute).UnixMilli()
	_ = sign.SignApprovalCredential(g.KeyPair(), expired)
	inExp := baseStepInput("svc.write", map[string]any{"id": 1, "v": "a"})
	inExp.Approval = expired
	if _, _, _, err := g.AuthorizeCommand(inExp); err == nil || !strings.HasPrefix(err.Error(), "approval_invalid") {
		t.Fatalf("expired credential must be rejected, got %v", err)
	}

	planI, err := g.PrepareStep(baseStepInput("svc.delete", map[string]any{"id": 1}))
	if err != nil {
		t.Fatal(err)
	}
	if !planI.NeedsApproval || planI.ApprovalRequirement.RequiredApprovals != 2 {
		t.Fatalf("irreversible write must require 2 approvals: %+v", planI.ApprovalRequirement)
	}
	recI, err := g.CreateApproval("task-1", "run-1", "step-2", "tp-1", "requester", "it-ops", "p@v1", "trace-1", planI.ApprovalRequirement)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, final, err := g.DecideApproval(recI.ApprovalID, "approved", "approver-a", ""); err != nil || final {
		t.Fatalf("first approval should not be final: err=%v final=%v", err, final)
	}
	if _, _, _, err := g.DecideApproval(recI.ApprovalID, "approved", "approver-a", ""); err == nil || !strings.Contains(err.Error(), "already approved") {
		t.Fatalf("duplicate approver must be rejected, got %v", err)
	}
	_, credI, final, err := g.DecideApproval(recI.ApprovalID, "approved", "approver-b", "")
	if err != nil || !final || credI == nil {
		t.Fatalf("second distinct approval should finalize: err=%v final=%v", err, final)
	}
	if len(credI.Approvers) != 2 {
		t.Fatalf("expected 2 distinct approvers, got %v", credI.Approvers)
	}

	planR, _ := g.PrepareStep(baseStepInput("svc.write", map[string]any{"id": 2}))
	recR, _ := g.CreateApproval("task-2", "run-1", "step-1", "tp-1", "requester", "it-ops", "p@v1", "t", planR.ApprovalRequirement)
	recR, credR, finalR, err := g.DecideApproval(recR.ApprovalID, "rejected", "approver-b", "too risky")
	if err != nil || !finalR || credR != nil || recR.Status != ApprovalRejected {
		t.Fatalf("rejection flow failed: err=%v status=%s", err, recR.Status)
	}
}

func TestEstopScopesAndWakeupQuota(t *testing.T) {
	g, _, _ := newTestGovernance(t)
	now := time.Unix(2000, 0)
	g.SetClock(func() time.Time { return now })

	readIn := baseStepInput("svc.read", map[string]any{"id": 1})

	if err := g.EngageEstop("global", "", "operator", "drill"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := g.AuthorizeCommand(readIn); err == nil || !strings.HasPrefix(err.Error(), "estop_active") {
		t.Fatalf("global estop must block commands, got %v", err)
	}
	if blocked, _ := g.EstopBlocking("tp-1", "task-1"); !blocked {
		t.Fatal("EstopBlocking should report global estop")
	}

	g2 := New(g.cfg, g.kp, g.st, g.audit, g.reg)
	if blocked, _ := g2.EstopBlocking("tp-1", "task-1"); !blocked {
		t.Fatal("estop state should be persisted across instances")
	}
	if err := g.ReleaseEstop("global", "", "operator"); err != nil {
		t.Fatal(err)
	}

	if err := g.EngageEstop("touchpoint", "tp-other", "operator", "drill"); err != nil {
		t.Fatal(err)
	}
	if blocked, _ := g.EstopBlocking("tp-1", "task-1"); blocked {
		t.Fatal("touchpoint estop on tp-other must not block tp-1")
	}
	if blocked, _ := g.EstopBlocking("tp-other", ""); !blocked {
		t.Fatal("touchpoint estop should block tp-other")
	}
	if err := g.ReleaseEstop("touchpoint", "tp-other", "operator"); err != nil {
		t.Fatal(err)
	}
	if err := g.EngageEstop("task", "task-1", "operator", "drill"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := g.AuthorizeCommand(readIn); err == nil || !strings.HasPrefix(err.Error(), "estop_active") {
		t.Fatalf("task estop must block that task, got %v", err)
	}
	otherTask := readIn
	otherTask.TaskID = "task-2"
	if _, _, _, err := g.AuthorizeCommand(otherTask); err != nil {
		t.Fatalf("task estop on task-1 must not block task-2: %v", err)
	}
	if err := g.ReleaseEstop("task", "task-1", "operator"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := g.AuthorizeCommand(readIn); err != nil {
		t.Fatalf("command should be allowed after estop release: %v", err)
	}

	if !g.AllowWakeup("trg-1", 2) || !g.AllowWakeup("trg-1", 2) {
		t.Fatal("first two wakeups should be allowed")
	}
	if g.AllowWakeup("trg-1", 2) {
		t.Fatal("third wakeup within a minute should be throttled")
	}
	now = now.Add(61 * time.Second)
	if !g.AllowWakeup("trg-1", 2) {
		t.Fatal("wakeup should be allowed after window slides")
	}
}
