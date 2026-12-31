package orchestration

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/testsuite"
	"google.golang.org/protobuf/proto"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type fakeGateway struct {
	t  *testing.T
	mu sync.Mutex

	summary *pb.SkillSummary
	doc     *pb.SkillDocument
	tpKP    *sign.KeyPair
	corePub ed25519.PublicKey

	idem        map[string]*pb.Receipt
	sideEffects int
	commands    []*pb.Command

	loseReceiptOnce map[string]bool

	loseReceiptAlways   map[string]bool
	execCalls           map[string]int
	reconcileInProgress bool
	resultByTool        map[string]string
	forcedReason        string
	forcedSideEffect    bool
}

func (f *fakeGateway) setReconcileInProgress(v bool) {
	f.mu.Lock()
	f.reconcileInProgress = v
	f.mu.Unlock()
}

func newFakeGateway(t *testing.T, tpKP *sign.KeyPair, corePub ed25519.PublicKey, summary *pb.SkillSummary, doc *pb.SkillDocument) *fakeGateway {
	return &fakeGateway{
		t: t, tpKP: tpKP, corePub: corePub, summary: summary, doc: doc,
		idem: map[string]*pb.Receipt{}, loseReceiptOnce: map[string]bool{}, loseReceiptAlways: map[string]bool{}, execCalls: map[string]int{},
	}
}

func (f *fakeGateway) DescribeSkill(ctx context.Context, tpID, skillID, version, traceID string) (*pb.SkillSummary, error) {
	if tpID != "tp-1" || skillID != "skill-1" {
		return nil, fmt.Errorf("unexpected describe request %s/%s", tpID, skillID)
	}
	return proto.Clone(f.summary).(*pb.SkillSummary), nil
}

func (f *fakeGateway) FetchSkill(ctx context.Context, tpID, skillID, version, expectedDigest, traceID string) (*pb.SkillDocument, error) {
	if expectedDigest != "" && expectedDigest != f.doc.Digest {
		nf := &pb.SkillDocument{Found: false, Error: "digest mismatch", SkillId: skillID, Version: version}
		_ = sign.SignSkillDocument(f.tpKP, nf)
		return nf, nil
	}
	cp := proto.Clone(f.doc).(*pb.SkillDocument)
	cp.RequestId = requestIDFromContext(ctx)
	return cp, nil
}

func requestIDFromContext(ctx context.Context) string { return "" }

func (f *fakeGateway) SendCommandAndWaitReceipt(ctx context.Context, cmd *pb.Command) (*pb.Receipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, cmd)
	if cmd.Action == "reconcile" {
		return f.reconcile(cmd)
	}
	key := cmd.IdempotencyKey
	if key == "" {
		return f.makeReceipt(cmd, "allowed", "failed", "missing_idempotency_key", false, 0), nil
	}

	if r, ok := f.idem[key]; ok {
		if f.loseReceiptAlways[key] {
			return nil, context.DeadlineExceeded
		}
		return r, nil
	}
	if cmd.Requester == nil || sign.VerifyTokenSignature(f.corePub, cmd.Requester) != nil {
		return f.makeReceipt(cmd, "denied", "failed", "token_invalid", false, 0), nil
	}
	if cmd.Requester.Audience != "tp-1" {
		return f.makeReceipt(cmd, "denied", "failed", "token_audience", false, 0), nil
	}
	argsDigest, _ := sign.DigestJSON(cmd.Params)
	isWrite := cmd.ToolName == "svc.write"
	if isWrite {
		if cmd.Approval == nil {
			return f.makeReceipt(cmd, "needs_approval", "failed", "approval_required", false, 0), nil
		}
		if err := sign.VerifyApprovalCredential(f.corePub, cmd.Approval); err != nil {
			return f.makeReceipt(cmd, "denied", "failed", "approval_invalid", false, 0), nil
		}
		if cmd.Approval.ArgsDigest != argsDigest || cmd.Approval.IdempotencyKey != key || cmd.Approval.ToolName != cmd.ToolName {
			return f.makeReceipt(cmd, "denied", "failed", "approval_binding_mismatch", false, 0), nil
		}
	}
	f.execCalls[key]++
	if f.forcedReason != "" {
		return f.makeReceipt(cmd, "allowed", "failed", f.forcedReason, f.forcedSideEffect, 0), nil
	}
	sideEffect := false
	if isWrite {
		f.sideEffects++
		sideEffect = true
	}
	r := f.makeReceipt(cmd, "allowed", "succeeded", "", sideEffect, 0)
	f.idem[key] = r
	if f.loseReceiptOnce[key] {
		delete(f.loseReceiptOnce, key)

		return nil, context.DeadlineExceeded
	}
	if f.loseReceiptAlways[key] {
		return nil, context.DeadlineExceeded
	}
	return r, nil
}

func (f *fakeGateway) reconcile(cmd *pb.Command) (*pb.Receipt, error) {
	var p struct {
		IdempotencyKey string `json:"idempotency_key"`
	}
	_ = json.Unmarshal(cmd.Params, &p)
	now := time.Now().UnixMilli()
	r := &pb.Receipt{
		ReceiptId: "rcpt-rec-" + uuid.NewString()[:6], CommandId: cmd.CommandId, TaskId: cmd.TaskId, RunId: cmd.RunId, StepId: cmd.StepId,
		IdempotencyKey: p.IdempotencyKey, Decision: "allowed", Outcome: "succeeded", PolicyVersion: "pep.test",
		StartedAtMs: now, FinishedAtMs: now, TouchpointId: "tp-1", Kind: "reconcile", ToolName: cmd.ToolName,
	}
	if f.reconcileInProgress {
		r.Outcome = "unknown"
		r.ReconcileStatus = "in_progress"
		r.Reason = "in_progress"
		_ = sign.SignReceipt(f.tpKP, r)
		return r, nil
	}
	if orig, ok := f.idem[p.IdempotencyKey]; ok {
		raw, _ := json.Marshal(orig)
		r.ReconcileStatus = "executed"
		r.Outcome = orig.Outcome
		r.ResultDigest = orig.ResultDigest
		r.ResultJson = string(raw)
	} else {
		r.ReconcileStatus = "not_executed"
		r.Outcome = "failed"
		r.Reason = "not_executed"
	}
	_ = sign.SignReceipt(f.tpKP, r)
	return r, nil
}

func (f *fakeGateway) makeReceipt(cmd *pb.Command, decision, outcome, reason string, sideEffect bool, _ int) *pb.Receipt {
	now := time.Now().UnixMilli()
	argsDigest, _ := sign.DigestJSON(cmd.Params)
	resJSON := `{"ok":true}`
	if f.resultByTool != nil {
		if custom, ok := f.resultByTool[cmd.ToolName]; ok {
			resJSON = custom
		}
	}
	resDigest, _ := sign.DigestJSON([]byte(resJSON))
	r := &pb.Receipt{
		ReceiptId: "rcpt-" + uuid.NewString()[:8], CommandId: cmd.CommandId, TaskId: cmd.TaskId, RunId: cmd.RunId, StepId: cmd.StepId,
		IdempotencyKey: cmd.IdempotencyKey, Decision: decision, PolicyVersion: "pep.test",
		ArgsDigest: argsDigest, ResultDigest: resDigest, SideEffect: sideEffect, Outcome: outcome,
		StartedAtMs: now, FinishedAtMs: now, TraceId: cmd.TraceId, Reason: reason,
		TouchpointId: "tp-1", Kind: "command", ToolName: cmd.ToolName, ResultJson: resJSON,
	}
	_ = sign.SignReceipt(f.tpKP, r)
	return r
}

type workflowFixture struct {
	t      *testing.T
	cfg    *config.Config
	state  *StateStore
	gov    *governance.Governance
	audit  *audit.Logger
	acts   *Activities
	gw     *fakeGateway
	coreKP *sign.KeyPair
}

func newWorkflowFixture(t *testing.T, triggerSkillVersion string) *workflowFixture {
	proc := `{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"读取当前值"},{"tool":"svc.write","params":{"id":"{{event.payload.id}}","v":"ok"},"reason":"写入新值","expected_impact":"更新 item"}]}`
	return newWorkflowFixtureWithProcedure(t, proc)
}

func newWorkflowFixtureWithProcedure(t *testing.T, proc string) *workflowFixture {
	t.Helper()
	cfg := &config.Config{
		Command:   config.CommandConfig{TimeoutMs: 1000, MaxAttempts: 3, ReconcileAttempts: 2, TokenTTLMs: 30000},
		Approvers: config.ApproversConfig{Allowed: []string{"approver-a", "approver-b"}, CredentialTTLMs: 60000, ApprovalTTLMs: 600000},
		Budgets:   config.BudgetsConfig{Default: config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000}},
	}
	cfg.ApplyDefaults()
	st, err := store.Open(filepath.Join(t.TempDir(), "orch.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	coreKP, _ := sign.GenerateKeyPair()
	tpKP, _ := sign.GenerateKeyPair()
	au := audit.New(st)
	reg := registry.New()
	reg.Register(&registry.TouchpointInfo{
		TouchpointID: "tp-1", OwnerDept: "it-ops", Scope: "shared", Connected: true, PublicKey: tpKP.Public,
		Tools: map[string]*pb.ToolContract{
			"svc.read": {
				Name: "svc.read", Description: "read item", InputSchema: `{"type":"object"}`,
				SideEffect: pb.ToolContract_READ_ONLY, Permissions: []string{"svc.read"}, Sensitivity: "S1", Idempotent: true, Rollback: "none",
			},
			"svc.write": {
				Name: "svc.write", Description: "write item", InputSchema: `{"type":"object"}`,
				SideEffect: pb.ToolContract_REVERSIBLE_WRITE, Permissions: []string{"svc.write"}, Sensitivity: "S1", Idempotent: true, Rollback: "revert",
			},
		},
		Skills: []*pb.SkillIndex{{
			SkillId: "skill-1", Version: "1.0.0", Digest: "", BoundTools: []string{"svc.read", "svc.write"},
		}},
	})

	content := "# skill one\nread item, then write item\n"
	files := []*pb.FileDigest{
		{Path: "SKILL.md", Sha256: sign.FileSHA256Hex([]byte(content)), Size: int64(len(content))},
		{Path: "procedure.json", Sha256: sign.FileSHA256Hex([]byte(proc)), Size: int64(len(proc))},
	}
	digest := sign.PackageDigest(files)
	doc := &pb.SkillDocument{
		Found: true, SkillId: "skill-1", Version: "1.0.0", Content: content, ProcedureJson: proc,
		Tools: []*pb.ToolSchema{
			{Name: "svc.read", SideEffect: "READ_ONLY", Sensitivity: "S1", Permissions: []string{"svc.read"}, Idempotent: true},
			{Name: "svc.write", SideEffect: "REVERSIBLE_WRITE", Sensitivity: "S1", Permissions: []string{"svc.write"}, Idempotent: true, Rollback: "revert"},
		},
		FileDigests: files, Digest: digest,
	}
	if err := sign.SignSkillDocument(tpKP, doc); err != nil {
		t.Fatal(err)
	}
	summary := &pb.SkillSummary{
		Found: true, SkillId: "skill-1", Version: "1.0.0", Digest: digest,
		BoundTools: []string{"svc.read", "svc.write"}, Summary: "read then write", System: "svc", Sensitivity: "S1",
	}
	if err := sign.SignSkillSummary(tpKP, summary); err != nil {
		t.Fatal(err)
	}

	reg.Register(&registry.TouchpointInfo{
		TouchpointID: "tp-1", OwnerDept: "it-ops", Scope: "shared", Connected: true, PublicKey: tpKP.Public,
		Tools: map[string]*pb.ToolContract{
			"svc.read": {
				Name: "svc.read", Description: "read item", InputSchema: `{"type":"object"}`,
				SideEffect: pb.ToolContract_READ_ONLY, Permissions: []string{"svc.read"}, Sensitivity: "S1", Idempotent: true, Rollback: "none",
			},
			"svc.write": {
				Name: "svc.write", Description: "write item", InputSchema: `{"type":"object"}`,
				SideEffect: pb.ToolContract_REVERSIBLE_WRITE, Permissions: []string{"svc.write"}, Sensitivity: "S1", Idempotent: true, Rollback: "revert",
			},
		},
		Skills: []*pb.SkillIndex{{SkillId: "skill-1", Version: "1.0.0", Digest: digest, BoundTools: []string{"svc.read", "svc.write"}}},
	})
	gov := governance.New(cfg, coreKP, st, au, reg)
	state := NewStateStore(st)
	gw := newFakeGateway(t, tpKP, coreKP.Public, summary, doc)
	acts := &Activities{Cfg: cfg, State: state, Reg: reg, GW: gw, Gov: gov, Inf: inference.NewMock("mock-deterministic-v1"), Audit: au}
	return &workflowFixture{t: t, cfg: cfg, state: state, gov: gov, audit: au, acts: acts, gw: gw, coreKP: coreKP}
}

func (f *workflowFixture) input() TaskWorkflowInput {
	return TaskWorkflowInput{
		TaskID: "task-1",
		RunID:  "run-1",
		Trigger: TriggerInput{
			TriggerID: "trg-1", PolicyVersion: "trg-1@v1", DeptID: "it-ops", Requester: "requester",
			RequesterScope: []string{"svc.read", "svc.write"}, MaxSensitivity: "S1",
			SourceTouchpoint: "tp-1", Source: "src", EventID: "e1", EventType: "src.created",
			IntentSummary: "test intent", TargetSkill: "skill-1", ModelTier: "mock",
			Budget: config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000},
			EventContext: map[string]any{
				"source": "src", "event_type": "src.created",
				"payload": map[string]any{"id": "item-1"},
			},
		},
		Opts: WorkflowOpts{
			CommandTimeoutMs: 1000, CommandMaxAttempts: 3,
			ReconcileTimeoutMs: 1000, ReconcileMaxAttempts: 2, ApprovalTimeoutMs: 600000,
		},
	}
}

func (f *workflowFixture) createTask() {
	f.t.Helper()
	now := time.Now().UnixMilli()
	if err := f.state.CreateTask(&TaskState{
		TaskID: "task-1", RunID: "run-1", Status: TaskReceived, TriggerID: "trg-1", PolicyVersion: "trg-1@v1",
		DeptID: "it-ops", Requester: "requester", RequesterScope: []string{"svc.read", "svc.write"},
		MaxSensitivity: "S1", IntentSummary: "test intent", TraceID: "trace-1",
		Budget:      config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000},
		CreatedAtMs: now, UpdatedAtMs: now,
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *workflowFixture) approvePending(env *testsuite.TestWorkflowEnvironment) {
	f.t.Helper()
	pending, err := f.gov.ListApprovals(governance.ApprovalPending)
	if err != nil || len(pending) == 0 {
		f.t.Errorf("no pending approval found when delayed callback fired: err=%v len=%d", err, len(pending))
		return
	}
	rec := pending[0]
	approved, cred, final, err := f.gov.DecideApproval(rec.ApprovalID, "approved", "approver-a", "ok in test")
	if err != nil || !final || cred == nil {
		f.t.Errorf("approve failed: err=%v final=%v", err, final)
		return
	}
	raw, _ := store.MarshalProto(cred)
	env.SignalWorkflow(SignalApproval, ApprovalSignal{
		ApprovalID: rec.ApprovalID, Decision: "approved", Approvers: approved.Approvers,
		CredentialJSON: raw, ArgsDigest: rec.ArgsDigest,
	})
}

func TestWorkflowApprovalLoop(t *testing.T) {
	f := newWorkflowFixture(t, "")
	f.createTask()

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(TaskWorkflow)
	env.RegisterActivity(f.acts)
	env.RegisterDelayedCallback(func() { f.approvePending(env) }, 1*time.Second)

	env.ExecuteWorkflow(TaskWorkflow, f.input())

	var res TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if res.Status != TaskSucceeded {
		t.Fatalf("task status=%s reason=%s, want succeeded", res.Status, res.Reason)
	}
	task, ok, err := f.state.GetTask("task-1")
	if err != nil || !ok {
		t.Fatalf("get task: %v", err)
	}
	if task.Status != TaskSucceeded || !task.Reconciled {
		t.Fatalf("task should be succeeded & reconciled: status=%s reconciled=%v", task.Status, task.Reconciled)
	}
	if len(task.Steps) != 2 {
		t.Fatalf("expected 2 steps, got %d", len(task.Steps))
	}
	for _, st := range task.Steps {
		if st.Status != StepSucceeded || st.ReceiptID == "" || st.ArgsDigest == "" || st.IdempotencyKey == "" {
			t.Fatalf("step not fully bound/succeeded: %+v", st)
		}
	}

	writeStep := task.Steps[1]
	if writeStep.ApprovalID == "" || writeStep.ToolName != "svc.write" {
		t.Fatalf("write step missing approval binding: %+v", writeStep)
	}
	if len(task.ApprovalIDs) != 1 || task.ApprovalIDs[0] != writeStep.ApprovalID {
		t.Fatalf("task approval ids mismatch: %v vs %s", task.ApprovalIDs, writeStep.ApprovalID)
	}
	ap, ok, _ := f.gov.GetApproval(writeStep.ApprovalID)
	if !ok || ap.Status != governance.ApprovalApproved || ap.RequiredApprovals != 1 || len(ap.Approvers) != 1 {
		t.Fatalf("approval record unexpected: %+v", ap)
	}

	if len(f.gw.commands) != 2 {
		t.Fatalf("expected 2 commands (read + write), got %d", len(f.gw.commands))
	}
	writeCmd := f.gw.commands[1]
	if writeCmd.Action != "write" || writeCmd.Approval == nil || writeCmd.Approval.ApprovalId != writeStep.ApprovalID {
		t.Fatalf("write command missing approval credential: %+v", writeCmd)
	}
	wantIdem := governance.IdempotencyKey("task-1", "run-1", "step-2")
	if writeCmd.IdempotencyKey != wantIdem || writeCmd.Approval.IdempotencyKey != wantIdem {
		t.Fatalf("idempotency key mismatch: cmd=%s approval=%s want=%s", writeCmd.IdempotencyKey, writeCmd.Approval.IdempotencyKey, wantIdem)
	}
	wantArgs, _ := sign.DigestJSON(writeCmd.Params)
	if writeCmd.Approval.ArgsDigest != wantArgs {
		t.Fatalf("approval args digest mismatch")
	}
	if writeCmd.Requester == nil || writeCmd.Requester.Audience != "tp-1" || writeCmd.Requester.Sub != "requester" || writeCmd.Requester.Act != governance.CoreActor {
		t.Fatalf("requester token claims unexpected: %+v", writeCmd.Requester)
	}
	if f.gw.sideEffects != 1 {
		t.Fatalf("expected exactly 1 side effect, got %d", f.gw.sideEffects)
	}

	if task.Manifest == nil || task.Manifest.ActiveSkillRef != "tp-1/skill-1@1.0.0#"+f.gw.doc.Digest {
		t.Fatalf("manifest missing/wrong skill ref: %+v", task.Manifest)
	}
	if task.Manifest.ModelProfile != "mock-deterministic-v1" || task.Manifest.ManifestHash == "" {
		t.Fatalf("manifest metadata missing: %+v", task.Manifest)
	}
	if len(task.Manifest.ApprovalTickets) != 1 || task.Manifest.ApprovalTickets[0] != writeStep.ApprovalID {
		t.Fatalf("manifest approval tickets mismatch: %v", task.Manifest.ApprovalTickets)
	}

	verify, err := f.audit.Verify()
	if err != nil || !verify.Valid || verify.Count == 0 {
		t.Fatalf("audit chain invalid: %+v err=%v", verify, err)
	}
	recs, _ := f.audit.List(0)
	seen := map[string]int{}
	for _, r := range recs {
		seen[r.EventType]++
	}

	for _, typ := range []string{audit.TypeAssembly, audit.TypeApproval, audit.TypeCommand, audit.TypeReceipt, audit.TypeReconcile} {
		if seen[typ] == 0 {
			t.Fatalf("audit missing %s record; got %v", typ, seen)
		}
	}
}

func TestWorkflowReceiptAuditDetailReflectsAuditFailureSideEffect(t *testing.T) {
	proc := `{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"读取"}]}`
	f := newWorkflowFixtureWithProcedure(t, proc)
	f.createTask()
	f.gw.forcedReason = "local_audit_failed_after_exec"
	f.gw.forcedSideEffect = false
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(TaskWorkflow)
	env.RegisterActivity(f.acts)
	env.ExecuteWorkflow(TaskWorkflow, f.input())
	recs, _ := f.audit.List(0)
	found := false
	for _, r := range recs {
		if r.EventType == audit.TypeReceipt && strings.Contains(r.Detail, "reason=local_audit_failed_after_exec") {
			if !strings.Contains(r.Detail, "side_effect=true") {
				t.Fatalf("audit detail must record side_effect=true for after_exec: %s", r.Detail)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("receipt audit detail missing: %+v", recs)
	}
}

func TestReceiptAuditSideEffect(t *testing.T) {
	cases := []struct {
		name string
		rec  *pb.Receipt
		want bool
	}{
		{name: "pre_exec_audit_failed", rec: &pb.Receipt{Reason: "local_audit_failed", SideEffect: true}, want: false},
		{name: "after_exec_audit_failed", rec: &pb.Receipt{Reason: "local_audit_failed_after_exec", SideEffect: false}, want: true},
		{name: "after_exec_with_suffix", rec: &pb.Receipt{Reason: "local_audit_failed_after_exec: detail", SideEffect: false}, want: true},
		{name: "default_uses_receipt", rec: &pb.Receipt{Reason: "tool_error: boom", SideEffect: true}, want: true},
		{name: "default_false", rec: &pb.Receipt{Reason: "tool_error: boom", SideEffect: false}, want: false},
	}
	for _, tc := range cases {
		if got := receiptAuditSideEffect(tc.rec); got != tc.want {
			t.Fatalf("%s: side effect=%v want %v", tc.name, got, tc.want)
		}
	}
}

func TestWorkflowRetryNoDuplicateSideEffect(t *testing.T) {
	f := newWorkflowFixture(t, "")
	f.createTask()
	writeIdem := governance.IdempotencyKey("task-1", "run-1", "step-2")
	f.gw.loseReceiptOnce[writeIdem] = true

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(TaskWorkflow)
	env.RegisterActivity(f.acts)
	env.RegisterDelayedCallback(func() { f.approvePending(env) }, 1*time.Second)
	env.ExecuteWorkflow(TaskWorkflow, f.input())

	var res TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if res.Status != TaskSucceeded {
		t.Fatalf("task status=%s reason=%s, want succeeded after retry", res.Status, res.Reason)
	}
	if f.gw.execCalls[writeIdem] != 1 {
		t.Fatalf("write should be executed exactly once, execCalls=%d", f.gw.execCalls[writeIdem])
	}
	if f.gw.sideEffects != 1 {
		t.Fatalf("expected exactly 1 side effect after retry, got %d", f.gw.sideEffects)
	}
	writeCalls := 0
	for _, c := range f.gw.commands {
		if c.ToolName == "svc.write" {
			writeCalls++
			if c.IdempotencyKey != writeIdem {
				t.Fatalf("retry changed idempotency key: %s", c.IdempotencyKey)
			}
		}
	}
	if writeCalls != 2 {
		t.Fatalf("expected 2 write command attempts (first lost receipt, second idempotent hit), got %d", writeCalls)
	}
	task, _, _ := f.state.GetTask("task-1")
	if task.Status != TaskSucceeded || !task.Reconciled {
		t.Fatalf("task should be succeeded/reconciled: %s", task.Status)
	}
}

func TestWorkflowReconcileAfterLostReceipts(t *testing.T) {
	f := newWorkflowFixture(t, "")
	f.createTask()
	writeIdem := governance.IdempotencyKey("task-1", "run-1", "step-2")
	f.gw.loseReceiptAlways[writeIdem] = true

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(TaskWorkflow)
	env.RegisterActivity(f.acts)
	env.RegisterDelayedCallback(func() { f.approvePending(env) }, 1*time.Second)
	env.ExecuteWorkflow(TaskWorkflow, f.input())

	var res TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if res.Status != TaskSucceeded {
		t.Fatalf("task status=%s reason=%s, want succeeded via reconcile", res.Status, res.Reason)
	}
	if f.gw.execCalls[writeIdem] != 1 || f.gw.sideEffects != 1 {
		t.Fatalf("side effect must happen exactly once: execCalls=%d sideEffects=%d", f.gw.execCalls[writeIdem], f.gw.sideEffects)
	}
	reconciles := 0
	for _, c := range f.gw.commands {
		if c.Action == "reconcile" {
			reconciles++
		}
	}
	if reconciles != 1 {
		t.Fatalf("expected exactly 1 reconcile command, got %d", reconciles)
	}
	task, _, _ := f.state.GetTask("task-1")
	if task.Status != TaskSucceeded || !task.Reconciled {
		t.Fatalf("task should be succeeded & reconciled: %s", task.Status)
	}
	writeStep := task.FindStep("step-2")
	if writeStep == nil || writeStep.Status != StepSucceeded || writeStep.Reason != "reconciled_executed" {
		t.Fatalf("write step should be succeeded via reconcile: %+v", writeStep)
	}
	recs, _ := f.audit.List(0)
	found := false
	for _, r := range recs {
		if r.EventType == audit.TypeReconcile && r.Decision == "matched_via_reconcile" {
			found = true
		}
	}
	if !found {
		t.Fatal("audit missing matched_via_reconcile record")
	}
}

func TestWorkflowEstopBlocksWriteCommand(t *testing.T) {
	f := newWorkflowFixture(t, "")
	f.createTask()

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(TaskWorkflow)
	env.RegisterActivity(f.acts)
	env.RegisterDelayedCallback(func() {
		if err := f.gov.EngageEstop("global", "", "operator", "drill"); err != nil {
			t.Errorf("engage estop: %v", err)
		}

		f.approvePending(env)
	}, 1*time.Second)
	env.ExecuteWorkflow(TaskWorkflow, f.input())

	var res TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if res.Status != TaskCanceled {
		t.Fatalf("task status=%s reason=%s, want canceled by estop", res.Status, res.Reason)
	}
	for _, c := range f.gw.commands {
		if c.ToolName == "svc.write" || c.Action == "write" {
			t.Fatalf("write command must not be dispatched after estop: %+v", c)
		}
	}
	if f.gw.sideEffects != 0 {
		t.Fatalf("estop must prevent side effects, got %d", f.gw.sideEffects)
	}
	task, _, _ := f.state.GetTask("task-1")
	if task.Status != TaskCanceled {
		t.Fatalf("task state should be canceled, got %s", task.Status)
	}
}

func TestWorkflowTakeoverFreezesReconcile(t *testing.T) {
	f := newWorkflowFixture(t, "")
	f.createTask()
	writeIdem := governance.IdempotencyKey("task-1", "run-1", "step-2")
	f.gw.loseReceiptAlways[writeIdem] = true
	f.gw.setReconcileInProgress(true)
	f.cfg.Reconcile = config.ReconcileConfig{Enabled: true, InProgressMaxWaitMs: 4000, PollIntervalMs: 20}
	input := f.input()
	input.Opts.ReconcileTimeoutMs = 5000
	input.Opts.ReconcileMaxAttempts = 2

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(TaskWorkflow)
	env.RegisterActivity(f.acts)
	env.RegisterDelayedCallback(func() { f.approvePending(env) }, 1*time.Second)
	env.RegisterDelayedCallback(func() {
		_, _ = f.state.UpdateTask("task-1", func(ts *TaskState) error {
			ts.TakenOver = true
			ts.TakenOverBy = "operator"
			ts.TakenOverAtMs = time.Now().UnixMilli()
			return nil
		})
		env.SignalWorkflow(SignalTakeover, TakeoverSignal{Active: true, Scope: "task", Target: "task-1", Actor: "operator", Reason: "freeze drill"})
	}, 1800*time.Millisecond)
	frozenChecked := false
	env.RegisterDelayedCallback(func() {
		task, ok, _ := f.state.GetTask("task-1")
		if !ok || task == nil {
			t.Errorf("task missing during takeover freeze check")
			return
		}
		if task.IsTerminal() {
			t.Errorf("task must not become terminal while takeover freezes reconcile: %+v", task)
			return
		}
		if !task.TakeoverPaused {
			t.Errorf("takeover pause should be marked during freeze: %+v", task)
			return
		}
		unknowns, _ := f.state.ListUnknown()
		if len(unknowns) != 0 {
			t.Errorf("unknown record must not be created while takeover freezes reconcile: %+v", unknowns)
			return
		}
		frozenChecked = true
		f.gw.setReconcileInProgress(false)
		_, _ = f.state.UpdateTask("task-1", func(ts *TaskState) error {
			ts.TakenOver = false
			ts.TakenOverBy = ""
			ts.TakeoverPaused = false
			return nil
		})
		env.SignalWorkflow(SignalTakeover, TakeoverSignal{Active: false, Scope: "task", Target: "task-1", Actor: "operator"})
	}, 3000*time.Millisecond)
	env.ExecuteWorkflow(TaskWorkflow, input)

	var res TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if !frozenChecked {
		t.Fatalf("freeze checkpoint did not run")
	}
	if res.Status != TaskSucceeded {
		t.Fatalf("task status=%s reason=%s, want succeeded after takeover release resumes reconcile", res.Status, res.Reason)
	}
	task, _, _ := f.state.GetTask("task-1")
	if task.Status != TaskSucceeded || !task.Reconciled {
		t.Fatalf("task should be succeeded/reconciled after release: %+v", task)
	}
	unknowns, _ := f.state.ListUnknown()
	if len(unknowns) != 0 {
		t.Fatalf("unknown queue must stay empty after takeover freeze: %+v", unknowns)
	}
	recs, _ := f.audit.List(0)
	seen := map[string]bool{}
	reconciles := 0
	for _, r := range recs {
		if r.EventType == audit.TypeReconcile {
			seen[r.Decision] = true
		}
		if r.EventType == audit.TypeTakeover {
			seen[r.Decision] = true
		}
	}
	for _, c := range f.gw.commands {
		if c.Action == "reconcile" {
			reconciles++
		}
	}
	if reconciles < 2 {
		t.Fatalf("expected reconcile to resume after release, commands=%d", reconciles)
	}
	for _, want := range []string{"takeover_frozen", "workflow_paused", "workflow_resumed"} {
		if !seen[want] {
			t.Fatalf("audit missing %s record: %v", want, seen)
		}
	}
}

func TestWorkflowEstopSignalCancelsWaiting(t *testing.T) {
	f := newWorkflowFixture(t, "")
	f.createTask()

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(TaskWorkflow)
	env.RegisterActivity(f.acts)
	env.RegisterDelayedCallback(func() {
		if err := f.gov.EngageEstop("global", "", "operator", "drill"); err != nil {
			t.Errorf("engage estop: %v", err)
		}
		env.SignalWorkflow(SignalEstop, EstopSignal{Scope: "global", Reason: "drill"})
	}, 1*time.Second)
	env.ExecuteWorkflow(TaskWorkflow, f.input())

	var res TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if res.Status != TaskCanceled {
		t.Fatalf("task status=%s reason=%s, want canceled", res.Status, res.Reason)
	}
	pending, _ := f.gov.ListApprovals(governance.ApprovalPending)
	if len(pending) != 0 {
		t.Fatalf("pending approval should be canceled by estop, got %d still pending", len(pending))
	}
	for _, c := range f.gw.commands {
		if c.ToolName == "svc.write" || c.Action == "write" {
			t.Fatalf("write command must not be dispatched after estop signal: %+v", c)
		}
	}
}
