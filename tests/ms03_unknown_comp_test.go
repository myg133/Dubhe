package tests

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"

	"agentos/core/app"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/orchestration"
	"agentos/shared/sign"
	"agentos/touchpoint"
)

func TestMS03ResolveUnknownAuditIdempotent(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Security.Control.TokenSubject = "operator-1"
	a, err := app.New(cfg, app.Options{TemporalDisabled: true})
	if err != nil {
		t.Fatalf("start core with control: %v", err)
	}
	t.Cleanup(a.Stop)
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	taskID := "task-unknown-1"
	task := makeTaskState(t, taskID, "run-1", "tp-unknown", cfg.Budgets.Default, scope)
	task.Status = orchestration.TaskFailed
	task.Reason = "manual_reconciliation_required"
	task.UnknownReconcile = true
	task.Steps = []*orchestration.StepState{{
		StepID: "step-1", Index: 0, ToolName: "alerting.ack_ticket", Params: []byte(`{"ticket_id":"TKT-1"}`),
		TouchpointID: "tp-unknown", SideEffect: "REVERSIBLE_WRITE", ArgsDigest: "sha256:args", IdempotencyKey: "idem-u1",
		Status: orchestration.StepUnknown, Outcome: "unknown", Reason: "manual_reconciliation_required",
	}}
	if err := a.State.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	if err := a.State.PutUnknown(&orchestration.UnknownRecord{
		TaskID: taskID, RunID: "run-1", StepID: "step-1", ToolName: "alerting.ack_ticket",
		TouchpointID: "tp-unknown", IdempotencyKey: "idem-u1", ArgsDigest: "sha256:args",
		Reason: "manual_reconciliation_required", TraceID: task.TraceID,
		CreatedAtMs: time.Now().UnixMilli(), Status: "pending_manual_reconciliation",
	}); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{
		"task_id": taskID, "run_id": "run-1", "step_id": "step-1",
		"resolution": "executed", "actor": "operator-1", "reason": "verified in source system",
	}
	resp, code := postControlJSON(t, a.ControlAddr(), "/api/admin/unknown/resolve", body)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("resolve unknown failed: code=%d resp=%v", code, resp)
	}
	rec, ok, err := a.State.GetUnknown(taskID, "run-1", "step-1")
	if err != nil || !ok {
		t.Fatalf("unknown record missing: ok=%v err=%v", ok, err)
	}
	if rec.Status != "resolved_executed" || rec.Resolution != "executed" || rec.ResolvedBy != "operator-1" || rec.ResolvedAtMs == 0 {
		t.Fatalf("unknown record not resolved correctly: %+v", rec)
	}
	audits, _ := a.Audit.List(0)
	resolveAudits := 0
	for _, r := range audits {
		if r.Decision == "resolved_executed" && r.TaskID == taskID && r.RequesterID == "operator-1" {
			resolveAudits++
		}
	}
	if resolveAudits != 1 {
		t.Fatalf("expected exactly 1 resolve audit record, got %d", resolveAudits)
	}
	verify, _ := a.Audit.Verify()
	if !verify.Valid {
		t.Fatalf("audit chain invalid after resolve: %+v", verify)
	}
	taskAfter, _, _ := a.State.GetTask(taskID)
	if st := taskAfter.FindStep("step-1"); st == nil || st.Status != orchestration.StepSucceeded || st.Outcome != "succeeded" {
		t.Fatalf("unknown step not updated: %+v", st)
	}
	if taskAfter.UnknownReconcile || !taskAfter.Reconciled || !strings.Contains(taskAfter.Reason, "manual_reconciliation_resolved: executed") {
		t.Fatalf("task manual reconciliation flags wrong: %+v", taskAfter)
	}
	auditCountBefore := len(audits)
	rec2, err := a.ResolveUnknown(context.Background(), orchestration.ResolveUnknownInput{
		TaskID: taskID, RunID: "run-1", StepID: "step-1", Resolution: "executed", Actor: "operator-1", Reason: "retry",
	})
	if err != nil || rec2.Status != "resolved_executed" || rec2.ResolvedAtMs != rec.ResolvedAtMs {
		t.Fatalf("idempotent resolve mismatch: rec=%+v err=%v", rec2, err)
	}
	resp2, code2 := postControlJSON(t, a.ControlAddr(), "/api/admin/unknown/resolve", body)
	if code2 != 200 || resp2["ok"] != true {
		t.Fatalf("idempotent resolve via HTTP failed: code=%d resp=%v", code2, resp2)
	}
	audits2, _ := a.Audit.List(0)
	if len(audits2) != auditCountBefore {
		t.Fatalf("idempotent resolve must not append audit: before=%d after=%d", auditCountBefore, len(audits2))
	}
	conflict, code3 := postControlJSON(t, a.ControlAddr(), "/api/admin/unknown/resolve", map[string]any{
		"task_id": taskID, "run_id": "run-1", "step_id": "step-1",
		"resolution": "not_executed", "actor": "operator-1", "reason": "changed mind",
	})
	if code3 != 409 || conflict["error"] != "unknown_error" {
		t.Fatalf("conflicting resolution should be 409: code=%d resp=%v", code3, conflict)
	}
	missing, code4 := postControlJSON(t, a.ControlAddr(), "/api/admin/unknown/resolve", map[string]any{
		"task_id": "task-missing", "run_id": "run-1", "step_id": "step-1",
		"resolution": "executed", "actor": "operator-1",
	})
	if code4 != 404 || missing["error"] != "unknown_error" {
		t.Fatalf("missing unknown should be 404: code=%d resp=%v", code4, missing)
	}
	cleanResp, cleanCode := postControlJSON(t, a.ControlAddr(), "/api/admin/retention/cleanup", map[string]any{})
	if cleanCode != 200 || cleanResp["ok"] != true {
		t.Fatalf("retention cleanup endpoint failed: code=%d resp=%v", cleanCode, cleanResp)
	}
	budgetResp, budgetCode := postControlJSON(t, a.ControlAddr(), "/api/admin/tasks/"+taskID+"/budget", map[string]any{
		"decision": "approved", "approver": "approver-a", "extend": map[string]any{"max_tool_calls": 2},
	})
	if budgetCode != 409 || budgetResp["error"] != "budget_error" {
		t.Fatalf("budget endpoint must reject non waiting_budget task with 409: code=%d resp=%v", budgetCode, budgetResp)
	}
}

func compensationMutator(rollback string) func(*touchpoint.Config) {
	return func(tc *touchpoint.Config) {
		tc.ToolContracts["alerting.ack_ticket"] = touchpoint.ToolContractConfig{
			Permissions: []string{"alerting.ticket.ack"}, Sensitivity: "S1",
			Rollback: rollback, CompensationTool: "alerting.reopen_ticket",
		}
		tc.ToolContracts["alerting.reopen_ticket"] = touchpoint.ToolContractConfig{
			Permissions: []string{"alerting.ticket.ack"}, Sensitivity: "S1", Rollback: "none",
		}
	}
}

func TestMS03CompensationReversibleWrite(t *testing.T) {
	a, s, tp, cfg := setupStandard(t, "tp-comp", nil, compensationMutator("manual reopen"))
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	alert, ticket := s.CreateAlert("comp-flow", 1, "svc")
	budget := cfg.Triggers[0].Budget
	taskID := "task-comp-flow"
	if err := a.State.CreateTask(makeTaskState(t, taskID, "run-1", "tp-comp", budget, scope)); err != nil {
		t.Fatal(err)
	}
	steps := []inference.PlannedStep{
		{ToolName: "alerting.ack_ticket", Params: map[string]any{"ticket_id": ticket.ID, "actor": "requester", "note": "triage"}, Reason: "ack ticket"},
		{ToolName: "alerting.get_alert", Params: map[string]any{"alert_id": "MISSING-ALERT"}, Reason: "read missing alert"},
	}
	prov := &scriptedProvider{first: newScriptedDecision(steps), second: newScriptedDecision(steps)}
	acts := &orchestration.Activities{Cfg: cfg, State: a.State, Reg: a.Registry, GW: a.Gateway, Gov: a.Gov, Inf: prov, Audit: a.Audit}
	input := taskWorkflowInput(taskID, "run-1", "tp-comp", alert.ID, ticket.ID, budget, scope)
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(acts)
	approved := false
	env.RegisterDelayedCallback(func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if approvePendingForTask(t, a.Gov, env, taskID, 1) {
				approved = true
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
	}, 2*time.Second)
	env.ExecuteWorkflow(orchestration.TaskWorkflow, input)
	var res orchestration.TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if !approved {
		t.Fatal("ack approval never granted")
	}
	if res.Status != orchestration.TaskFailed || !strings.Contains(res.Reason, "step_failed") {
		t.Fatalf("expected failed task after step-2, got status=%s reason=%s", res.Status, res.Reason)
	}
	final, _, _ := a.State.GetTask(taskID)
	if final.Status != orchestration.TaskFailed {
		t.Fatalf("task final status=%s", final.Status)
	}
	if len(final.Compensations) != 1 {
		t.Fatalf("expected 1 compensation, got %d", len(final.Compensations))
	}
	comp := final.Compensations[0]
	if comp.StepID != "step-1" || comp.ToolName != "alerting.ack_ticket" || comp.CompensationTool != "alerting.reopen_ticket" {
		t.Fatalf("compensation fields wrong: %+v", comp)
	}
	if comp.Status != "succeeded" || comp.Outcome != "succeeded" || comp.ReceiptID == "" || comp.IdempotencyKey == "" || comp.ApprovalID == "" {
		t.Fatalf("compensation did not complete with signed receipt: %+v", comp)
	}
	step1 := final.FindStep("step-1")
	if step1 == nil || step1.IdempotencyKey == "" || step1.IdempotencyKey == comp.IdempotencyKey {
		t.Fatalf("compensation must use an independent idempotency key: step=%+v comp=%+v", step1, comp)
	}
	if comp.IdempotencyKey != governance.IdempotencyKey(taskID, "run-1", "comp-step-1") {
		t.Fatalf("compensation idempotency key derivation mismatch: %s", comp.IdempotencyKey)
	}
	stored, ok := a.Gateway.LookupStoredReceipt(comp.IdempotencyKey)
	if !ok || stored == nil {
		t.Fatal("compensation receipt not stored in gateway receipt cache")
	}
	if err := sign.VerifyReceipt(tp.KeyPair().Public, stored); err != nil {
		t.Fatalf("compensation receipt signature invalid: %v", err)
	}
	if stored.Decision != "allowed" || stored.Outcome != "succeeded" || stored.StepId != "comp-step-1" || stored.ToolName != "alerting.reopen_ticket" {
		t.Fatalf("compensation receipt fields wrong: %+v", stored)
	}
	if idem, found, _ := tp.Store().GetIdem(comp.IdempotencyKey); !found || idem.Outcome != "succeeded" {
		t.Fatalf("touchpoint idempotency entry missing for compensation: found=%v rec=%+v", found, idem)
	}
	tk, _ := s.GetTicket(ticket.ID)
	if tk.Status != "open" || len(tk.Actions) != 2 || tk.Actions[0].Type != "ack" || tk.Actions[1].Type != "reopen" {
		t.Fatalf("ticket not compensated correctly: status=%s actions=%+v", tk.Status, tk.Actions)
	}
	decisions := auditDecisions(t, a.Audit)
	for _, d := range []string{"compensation_dispatched", "compensation_matched"} {
		if indexOf(decisions, d) < 0 {
			t.Fatalf("missing audit decision %s: %v", d, decisions)
		}
	}
	verify, _ := a.Audit.Verify()
	if !verify.Valid {
		t.Fatalf("audit chain invalid after compensation: %+v", verify)
	}
	again, err := a.CompensateTask(context.Background(), orchestration.CompensateTaskInput{
		TaskID: taskID, Actor: "operator-1", Reason: "manual retry",
	})
	if err != nil {
		t.Fatalf("manual re-compensate: %v", err)
	}
	if again.Triggered != 0 || again.Skipped != 1 {
		t.Fatalf("compensation re-trigger must be idempotent: %+v", again)
	}
	tk2, _ := s.GetTicket(ticket.ID)
	if tk2.Status != "open" || len(tk2.Actions) != 2 {
		t.Fatalf("idempotent re-trigger produced extra side effect: status=%s actions=%d", tk2.Status, len(tk2.Actions))
	}
}

func TestMS03CompensationSkippedForRollbackNone(t *testing.T) {
	a, s, _, cfg := setupStandard(t, "tp-comp-none", nil, compensationMutator("none"))
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	alert, ticket := s.CreateAlert("comp-none", 1, "svc")
	budget := cfg.Triggers[0].Budget
	taskID := "task-comp-none"
	if err := a.State.CreateTask(makeTaskState(t, taskID, "run-1", "tp-comp-none", budget, scope)); err != nil {
		t.Fatal(err)
	}
	steps := []inference.PlannedStep{
		{ToolName: "alerting.ack_ticket", Params: map[string]any{"ticket_id": ticket.ID, "actor": "requester", "note": "triage"}, Reason: "ack ticket"},
		{ToolName: "alerting.get_alert", Params: map[string]any{"alert_id": "MISSING-ALERT"}, Reason: "read missing alert"},
	}
	prov := &scriptedProvider{first: newScriptedDecision(steps), second: newScriptedDecision(steps)}
	acts := &orchestration.Activities{Cfg: cfg, State: a.State, Reg: a.Registry, GW: a.Gateway, Gov: a.Gov, Inf: prov, Audit: a.Audit}
	input := taskWorkflowInput(taskID, "run-1", "tp-comp-none", alert.ID, ticket.ID, budget, scope)
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(acts)
	approved := false
	env.RegisterDelayedCallback(func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if approvePendingForTask(t, a.Gov, env, taskID, 1) {
				approved = true
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
	}, 2*time.Second)
	env.ExecuteWorkflow(orchestration.TaskWorkflow, input)
	var res orchestration.TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if !approved || res.Status != orchestration.TaskFailed {
		t.Fatalf("expected failed task with approved ack: approved=%v status=%s", approved, res.Status)
	}
	final, _, _ := a.State.GetTask(taskID)
	if len(final.Compensations) != 0 {
		t.Fatalf("rollback none must not generate compensation: %+v", final.Compensations)
	}
	if indexOf(auditDecisions(t, a.Audit), "compensation_dispatched") >= 0 {
		t.Fatal("rollback none produced compensation_dispatched audit")
	}
	tk, _ := s.GetTicket(ticket.ID)
	if tk.Status != "acknowledged" || len(tk.Actions) != 1 {
		t.Fatalf("ticket should remain acknowledged with 1 action, got status=%s actions=%d", tk.Status, len(tk.Actions))
	}
}
