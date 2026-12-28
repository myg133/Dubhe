package tests

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestR18QuarantineIsolationAndRecoveryStateMachine(t *testing.T) {
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-quarantine", OwnerDept: "it-ops", Scope: "shared",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	cfg.Triggers[0].SourceTouchpoint = "tp-quarantine"
	cfg.Approvers.Allowed = []string{"approver-a", "approver-b"}
	cfg.ApplyDefaults()
	a, starter := startCore(t, cfg)
	fake := dialFakeTP(t, a.GRPCAddr(), "tp-quarantine", tpKeys)
	if w := fake.sendHello("tp.v1"); w == nil || !w.Accepted {
		t.Fatalf("initial hello rejected: %+v", w)
	}
	if ack := fake.sendRegister(testManifest(t, tpKeys, "tp-quarantine")); ack == nil || !ack.Accepted {
		t.Fatalf("initial register rejected: %+v", ack)
	}
	waitTouchpointActive(t, a, "tp-quarantine")

	now := time.Now().UnixMilli()
	taskID := "task-r18-quarantine-inflight"
	task := &orchestration.TaskState{
		TaskID: taskID, RunID: "run-1", WorkflowID: "", Status: orchestration.TaskWaitingApproval,
		TriggerID: "trg-src", PolicyVersion: "trg-src@v1", DeptID: "it-ops", Requester: "tester",
		RequesterScope: []string{"svc.read", "svc.write"}, MaxSensitivity: "S1",
		IntentSummary: "waiting approval task for quarantine", Source: "src", SourceTouchpoint: "tp-quarantine",
		TraceID: "trace-r18-q", Budget: cfg.Budgets.Default,
		Steps: []*orchestration.StepState{{
			StepID: "step-1", Index: 0, ToolName: "svc.write_item", Params: json.RawMessage(`{"id":"x"}`),
			TouchpointID: "tp-quarantine", SideEffect: "REVERSIBLE_WRITE", Status: orchestration.StepWaitingApproval,
			IdempotencyKey: "idem-r18-q-inflight",
		}},
		ApprovalIDs: []string{}, ReceiptIDs: []string{}, CreatedAtMs: now, UpdatedAtMs: now,
	}
	if err := a.State.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	ap, err := a.Gov.CreateApproval(taskID, "run-1", "step-1", "tp-quarantine", "tester", "it-ops", "trg-src@v1", "trace-r18-q", &governance.ApprovalRequirement{
		ToolName: "svc.write_item", ArgsDigest: mustDigest(t, `{"id":"x"}`), IdempotencyKey: "idem-r18-q-inflight",
		SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "write item", Rollback: "revert",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = a.State.UpdateTask(taskID, func(cur *orchestration.TaskState) error {
		cur.ApprovalIDs = append(cur.ApprovalIDs, ap.ApprovalID)
		if st := cur.FindStep("step-1"); st != nil {
			st.ApprovalID = ap.ApprovalID
		}
		return nil
	})
	if err := a.Gateway.RevokeCertificate("ABC123", "test-admin", "R18 compromise drill"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if a.Registry.IsQuarantined("tp-quarantine") {
		t.Fatal("plain certificate revocation must not quarantine a rotated touchpoint")
	}
	if err := a.Gateway.QuarantineTouchpoint("tp-quarantine", "ABC123", "R18 compromise drill", "test-admin"); err != nil {
		t.Fatalf("quarantine: %v", err)
	}
	if !a.Registry.IsQuarantined("tp-quarantine") {
		t.Fatal("registry not quarantined after quarantine")
	}
	info, ok := a.Registry.Get("tp-quarantine")
	if !ok || info == nil || !info.Quarantined || info.Connected {
		t.Fatalf("quarantine registry entry unexpected: ok=%v info=%+v", ok, info)
	}
	if a.Gateway.TouchpointActive("tp-quarantine") {
		t.Fatal("quarantined touchpoint still active")
	}
	for _, dec := range []string{"cert_revoked", "touchpoint_quarantined", "task_quarantined_canceled"} {
		if !r18HasAudit(a, dec, "tp-quarantine") && !r18HasAudit(a, dec, "") {
			t.Fatalf("missing audit decision %s", dec)
		}
	}
	finalTask, _, _ := a.State.GetTask(taskID)
	if finalTask.Status != orchestration.TaskCanceled || !strings.Contains(finalTask.Reason, "touchpoint_quarantined") {
		t.Fatalf("in-flight task not auto-converged: status=%s reason=%s", finalTask.Status, finalTask.Reason)
	}
	if st := finalTask.FindStep("step-1"); st == nil || st.Status != orchestration.StepFailed || !strings.Contains(st.Reason, "touchpoint_quarantined") {
		t.Fatalf("in-flight step not converged: %+v", st)
	}
	apAfter, _, _ := a.Gov.GetApproval(ap.ApprovalID)
	if apAfter.Status != governance.ApprovalCanceled {
		t.Fatalf("in-flight approval not canceled: %s", apAfter.Status)
	}

	fake2 := dialFakeTP(t, a.GRPCAddr(), "tp-quarantine", tpKeys)
	beforeSeq, _ := a.Store.LastEventSeq()
	if w := fake2.sendHello("tp.v1"); w == nil || w.Accepted || !strings.Contains(w.RejectReason, "quarantined") {
		t.Fatalf("quarantined reconnect must be rejected: %+v", w)
	}
	if !r18HasAudit(a, "hello_rejected", "touchpoint_quarantined") {
		t.Fatal("quarantined hello rejection audit missing")
	}
	if afterSeq, _ := a.Store.LastEventSeq(); afterSeq != beforeSeq {
		t.Fatalf("event log changed while quarantined: before=%d after=%d", beforeSeq, afterSeq)
	}

	hubSvc := hub.NewService(hub.Deps{
		Cfg: cfg, Gov: a.Gov, State: a.State, Audit: a.Audit, Store: a.Store,
		Reg: a.Registry, Funnel: a.Funnel, Starter: a.Starter,
	})
	ident := hub.Identity{Subject: "tester", DeptID: "it-ops", Roles: []string{"requester"}, Scope: []string{"svc.read", "svc.write"}, MaxSensitivity: "S1"}
	countBefore := starter.Count()
	_, herr := hubSvc.SubmitIntent(context.Background(), ident, hub.IntentRequest{
		Text: "do something on quarantined touchpoint", IdempotencyKey: "r18-q-intent-1",
		TaskHint: &hub.TaskHint{SkillID: "skill-1", TouchpointID: "tp-quarantine"},
	})
	if herr == nil || herr.Code != hub.CodeForbidden || !strings.Contains(herr.Message, "quarantined") {
		t.Fatalf("new task intake not rejected in quarantine: %+v", herr)
	}
	if starter.Count() != countBefore {
		t.Fatal("quarantined intake still started a task")
	}
	ev := &pb.Event{
		EventId: "evt-r18-q-trigger", TouchpointId: "tp-quarantine", Source: "src", SchemaId: "src.created",
		SchemaVersion: "1", Cursor: 1, DedupKey: "dk-r18-q", Priority: pb.Event_HIGH, Sensitivity: "S1",
		OccurredAtMs: time.Now().UnixMilli(), Payload: []byte(`{"id":"x"}`), TraceId: "trace-r18-q-trigger",
		EntityId: "x", EventType: "src.created",
	}
	okTrig, _, _, terr := a.Triggers.OnCandidate(context.Background(), ev, map[string]any{"id": "x"})
	if terr != nil || okTrig {
		t.Fatalf("trigger for quarantined touchpoint must be blocked: ok=%v err=%v", okTrig, terr)
	}
	if a.Funnel.Snapshot()["quarantine_blocked"] < 1 {
		t.Fatalf("quarantine_blocked funnel counter missing: %v", a.Funnel.Snapshot())
	}
	if !r18HasAudit(a, "trigger_quarantine_blocked", "tp-quarantine") {
		t.Fatal("trigger quarantine audit missing")
	}

	tok, err := a.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: "tester", DeptID: "it-ops", Scope: []string{"svc.read"}, MaxSensitivity: "S1",
		TaskID: "task-r18-q-cmd", RunID: "run-1", TouchpointID: "tp-quarantine",
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := &pb.Command{
		CommandId: "cmd-r18-q", IntentId: "task:task-r18-q-cmd", TaskId: "task-r18-q-cmd", RunId: "run-1", StepId: "step-1",
		Action: "read", Params: []byte(`{"id":"x"}`), Requester: tok, ToolName: "svc.read_item",
		DeadlineMs: time.Now().Add(5 * time.Second).UnixMilli(), TraceId: "trace-r18-q-cmd",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_, cerr := a.Gateway.SendCommandAndWaitReceipt(ctx, cmd)
	cancel()
	if cerr == nil || !strings.Contains(cerr.Error(), "touchpoint_quarantined") {
		t.Fatalf("command to quarantined touchpoint not blocked: %v", cerr)
	}

	ap2, err := a.Gov.CreateApproval("task-r18-q-approve", "run-1", "step-1", "tp-quarantine", "tester", "it-ops", "trg-src@v1", "trace-r18-q-approve", &governance.ApprovalRequirement{
		ToolName: "svc.write_item", ArgsDigest: mustDigest(t, `{"id":"y"}`), IdempotencyKey: "idem-r18-q-approve",
		SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "write", Rollback: "revert",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, derr := a.Gov.DecideApprovalAs(ap2.ApprovalID, "approved", governance.ApproverIdentity{
		Subject: "approver-a", Roles: []string{"approver"}, DeptID: "it-ops",
	}, "must be blocked"); derr == nil || !strings.Contains(derr.Error(), "quarantined") {
		t.Fatalf("quarantined approval not blocked in governance: %v", derr)
	}
	if !r18HasAudit(a, "denied_quarantined", "tp-quarantine") {
		t.Fatal("approval quarantine denial audit missing")
	}
	ap2After, _, _ := a.Gov.GetApproval(ap2.ApprovalID)
	if ap2After.Status != governance.ApprovalPending {
		t.Fatalf("blocked approval changed status: %s", ap2After.Status)
	}
	approverIdent := hub.Identity{Subject: "approver-a", DeptID: "it-ops", Roles: []string{"approver"}, Scope: []string{"*"}, MaxSensitivity: "S2"}
	_, hubErr := hubSvc.DecideApproval(context.Background(), approverIdent, hub.ApprovalDecisionRequest{
		ApprovalID: ap2.ApprovalID, ArgsDigest: ap2.ArgsDigest, Decision: "approved", Comment: "northbound attempt",
	})
	if hubErr == nil || hubErr.Code != hub.CodeApprovalForbidden || !strings.Contains(hubErr.Message, "quarantined") {
		t.Fatalf("hub approval not intercepted: %+v", hubErr)
	}
	regView, qherr := hubSvc.QueryRegistry(context.Background(), hub.Identity{Subject: "admin", DeptID: "it-ops", Roles: []string{"platform_ops"}, Scope: []string{"*"}, MaxSensitivity: "S3"})
	if qherr != nil {
		t.Fatal(qherr)
	}
	tps, _ := regView["touchpoints"].([]map[string]any)
	foundQ := false
	for _, tp := range tps {
		if tp["touchpoint_id"] == "tp-quarantine" {
			foundQ = tp["quarantined"] == true && tp["connected"] == false
		}
	}
	if !foundQ {
		t.Fatalf("hub registry view missing quarantined entry: %v", tps)
	}
	if len(a.Gateway.QuarantinedTouchpoints()) != 1 {
		t.Fatalf("quarantined list unexpected: %+v", a.Gateway.QuarantinedTouchpoints())
	}

	released, err := a.Gateway.UnquarantineTouchpoint("tp-quarantine", "test-admin", "re-signed certificate deployed")
	if err != nil || !released {
		t.Fatalf("unquarantine: released=%v err=%v", released, err)
	}
	if a.Registry.IsQuarantined("tp-quarantine") {
		t.Fatal("registry still quarantined after release")
	}
	if !r18HasAudit(a, "touchpoint_unquarantined", "tp-quarantine") {
		t.Fatal("unquarantine audit missing")
	}
	fake3 := dialFakeTP(t, a.GRPCAddr(), "tp-quarantine", tpKeys)
	if w := fake3.sendHello("tp.v1"); w == nil || !w.Accepted {
		t.Fatalf("hello after unquarantine rejected: %+v", w)
	}
	if ack := fake3.sendRegister(testManifest(t, tpKeys, "tp-quarantine")); ack == nil || !ack.Accepted {
		t.Fatalf("register after unquarantine rejected: %+v", ack)
	}
	waitTouchpointActive(t, a, "tp-quarantine")
	if _, herr := hubSvc.SubmitIntent(context.Background(), ident, hub.IntentRequest{
		Text: "do something after release", IdempotencyKey: "r18-q-intent-2",
		TaskHint: &hub.TaskHint{SkillID: "skill-1", TouchpointID: "tp-quarantine"},
	}); herr != nil {
		t.Fatalf("intake after release should be accepted: %+v", herr)
	}
	if verify, verr := a.Audit.Verify(); verr != nil || !verify.Valid {
		t.Fatalf("audit chain invalid: %+v err=%v", verify, verr)
	}
}

func TestR18ReceiptAnomalyGovernanceEvent(t *testing.T) {
	cfg := r18SelfAnchorBaseConfig(t)
	a, _ := startCore(t, cfg)
	r18WaitSelfAnchor(t, a)
	kp, err := sign.LoadKeyPair(filepath.Join(cfg.DataDir, "self_anchor.key"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	r := &pb.Receipt{
		ReceiptId: "rcpt-r18-anomaly-1", CommandId: "cmd-r18-anomaly", TaskId: "task-r18-anomaly", RunId: "run-1", StepId: "step-1",
		IdempotencyKey: "idem-r18-anomaly", Decision: "allowed", Outcome: "succeeded", PolicyVersion: "pep.self.v1",
		StartedAtMs: now, FinishedAtMs: now - 500, TraceId: "trace-r18-anomaly", TouchpointId: "self-anchor", Kind: "command",
		ToolName: "selfops.status", SideEffectDesc: "read_only", ResultJson: `{"ok":true}`,
	}
	if err := sign.SignReceipt(kp, r); err != nil {
		t.Fatal(err)
	}
	if err := a.Gateway.DeliverBuiltinReceipt("self-anchor", r); err != nil {
		t.Fatal(err)
	}
	r2 := &pb.Receipt{
		ReceiptId: "rcpt-r18-anomaly-2", CommandId: "cmd-r18-anomaly-2", TaskId: "task-r18-anomaly", RunId: "run-1", StepId: "step-2",
		IdempotencyKey: "idem-r18-anomaly-2", Decision: "allowed", Outcome: "succeeded", PolicyVersion: "pep.self.v1",
		StartedAtMs: now - 10, FinishedAtMs: now - 5, TraceId: "trace-r18-anomaly", TouchpointId: "self-anchor", Kind: "command",
		ToolName: "selfops.status", SideEffectDesc: "read_only", ResultJson: `{not-json`,
	}
	if err := sign.SignReceipt(kp, r2); err != nil {
		t.Fatal(err)
	}
	if err := a.Gateway.DeliverBuiltinReceipt("self-anchor", r2); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, "receipt anomaly governance events", func() bool {
		n := 0
		for _, ev := range r18ReadEvents(t, a) {
			if ev.Source == "core-governance" && ev.EventType == "governance.receipt_anomaly" {
				n++
			}
		}
		return n >= 2
	})
	if !r18HasAudit(a, "receipt_anomaly", "negative_latency") || !r18HasAudit(a, "receipt_anomaly", "invalid_result_json") {
		t.Fatal("receipt anomaly audits missing")
	}
}
