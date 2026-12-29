package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"

	"agentos/core/app"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/orchestration"
	"agentos/core/store"
	"agentos/demo/mcpserver"
	sys "agentos/demo/system"
	"agentos/shared/sign"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func setupStandard(t *testing.T, tpID string, mutateCore func(*config.Config), mutateTP func(*touchpoint.Config)) (*app.App, *sys.System, *touchpoint.Touchpoint, *config.Config) {
	t.Helper()
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator(tpID)(cfg)
	if mutateCore != nil {
		mutateCore(cfg)
	}
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, _ := startCore(t, cfg)
	demoURL, mcpURL, s := startDemoEnv(t)
	tp := startRealTouchpoint(t, tpID, a.GRPCAddr(), demoURL, mcpURL, keyPath, mutateTP)
	waitTouchpointActive(t, a, tpID)
	return a, s, tp, cfg
}

func TestMS02CancelFlow(t *testing.T) {
	a, s, tp, cfg := setupStandard(t, "tp-cancel", nil, nil)
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	budget := cfg.Triggers[0].Budget
	alert, ticket := s.CreateAlert("cancel-flow", 1, "svc")
	taskID := "task-cancel-1"
	if err := a.State.CreateTask(makeTaskState(t, taskID, "run-1", "tp-cancel", budget, scope)); err != nil {
		t.Fatal(err)
	}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(a.Activities)
	preStatus := ""
	env.RegisterDelayedCallback(func() {
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			tsk, ok, _ := a.State.GetTask(taskID)
			if ok && tsk.Status == orchestration.TaskWaitingApproval {
				preStatus = tsk.Status
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		env.SignalWorkflow(orchestration.SignalCancel, orchestration.CancelSignal{Reason: "operator_cancel", Actor: "tester"})
	}, 2*time.Second)

	env.ExecuteWorkflow(orchestration.TaskWorkflow, taskWorkflowInput(taskID, "run-1", "tp-cancel", alert.ID, ticket.ID, budget, scope))
	var res orchestration.TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if preStatus != orchestration.TaskWaitingApproval {
		t.Fatalf("expected task to reach waiting_approval before cancel, got %q", preStatus)
	}
	if res.Status != orchestration.TaskCanceled {
		t.Fatalf("workflow result=%s reason=%s, want canceled", res.Status, res.Reason)
	}
	final, _, _ := a.State.GetTask(taskID)
	if final.Status != orchestration.TaskCanceled {
		t.Fatalf("task final status=%s reason=%s, want canceled", final.Status, final.Reason)
	}
	approvals, _ := a.Gov.ListApprovals("")
	canceledFound := false
	for _, ap := range approvals {
		if ap.TaskID == taskID {
			if ap.Status != governance.ApprovalCanceled {
				t.Fatalf("approval of canceled task should be canceled, got %s", ap.Status)
			}
			canceledFound = true
		}
	}
	if !canceledFound {
		t.Fatal("expected canceled approval record for task")
	}
	decisions := auditDecisions(t, a.Audit)
	idxCancel := indexOf(decisions, "task_canceling")
	idxTerminal := indexOf(decisions, "task_terminal")
	if idxCancel < 0 || idxTerminal < 0 || idxCancel >= idxTerminal {
		t.Fatalf("expected canceling before terminal canceled: canceling=%d terminal=%d decisions=%v", idxCancel, idxTerminal, decisions)
	}
	if indexOf(decisions, "cancel_receipt_delivered") < 0 {
		t.Fatalf("expected validated touchpoint cancel receipt, decisions=%v", decisions)
	}
	if tp.Status().CancelsReceived < 1 {
		t.Fatal("touchpoint did not receive cancel command")
	}

	taskID2 := "task-cancel-2"
	if err := a.State.CreateTask(makeTaskState(t, taskID2, "run-1", "tp-cancel", budget, scope)); err != nil {
		t.Fatal(err)
	}
	ap2, err := a.Gov.CreateApproval(taskID2, "run-1", "step-1", "tp-cancel", "requester", "it-ops", "trg-alert@v1", "trace-2",
		&governance.ApprovalRequirement{
			ToolName: "alerting.ack_ticket", ArgsDigest: "sha256:test", IdempotencyKey: "idem-cancel-2",
			SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "cancel test", Rollback: "none",
		})
	if err != nil {
		t.Fatal(err)
	}
	status, err := a.RequestCancel(context.Background(), taskID2, "tester", "manual_cancel")
	if err != nil {
		t.Fatalf("request cancel: %v", err)
	}
	if status != orchestration.TaskCanceling {
		t.Fatalf("request cancel status=%s, want canceling", status)
	}
	t2, _, _ := a.State.GetTask(taskID2)
	if t2.Status != orchestration.TaskCanceling {
		t.Fatalf("persisted task status=%s, want canceling", t2.Status)
	}
	apAfter, _, _ := a.Gov.GetApproval(ap2.ApprovalID)
	if apAfter.Status != governance.ApprovalCanceled {
		t.Fatalf("approval should be canceled when task canceling, got %s", apAfter.Status)
	}
}

func TestMS02StateMachineRunsAndStepTimeout(t *testing.T) {
	a, s, _, cfg := setupStandard(t, "tp-state", nil, nil)
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	budget := cfg.Triggers[0].Budget
	alert, ticket := s.CreateAlert("state-machine", 1, "svc")
	taskID := "task-state-1"
	if err := a.State.CreateTask(makeTaskState(t, taskID, "run-1", "tp-state", budget, scope)); err != nil {
		t.Fatal(err)
	}
	steps := []inference.PlannedStep{
		{ToolName: "alerting.get_alert", Params: map[string]any{"alert_id": alert.ID}, Reason: "read alert"},
		{ToolName: "alerting.get_ticket", Params: map[string]any{"ticket_id": ticket.ID}, Reason: "read ticket"},
	}
	prov := &scriptedProvider{
		first:  &inference.Decision{Summary: "need more input", NeedInput: "confirm the ticket id", ModelProfile: "scripted-v1"},
		second: newScriptedDecision(steps),
	}
	acts := &orchestration.Activities{Cfg: a.Cfg, State: a.State, Reg: a.Registry, GW: a.Gateway, Gov: a.Gov, Inf: prov, Audit: a.Audit}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(acts)
	seenWaitingInput := false
	env.RegisterDelayedCallback(func() {
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			tsk, ok, _ := a.State.GetTask(taskID)
			if ok && tsk.Status == orchestration.TaskWaitingInput && tsk.WaitingPrompt == "confirm the ticket id" {
				seenWaitingInput = true
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		env.SignalWorkflow(orchestration.SignalInput, orchestration.InputSignal{Text: "confirmed", Actor: "tester"})
	}, 2*time.Second)
	env.ExecuteWorkflow(orchestration.TaskWorkflow, taskWorkflowInput(taskID, "run-1", "tp-state", alert.ID, ticket.ID, budget, scope))
	var res orchestration.TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if !seenWaitingInput {
		t.Fatal("task did not enter waiting_input")
	}
	if res.Status != orchestration.TaskSucceeded || res.RunID != "run-2" {
		t.Fatalf("workflow result status=%s run=%s reason=%s, want succeeded run-2", res.Status, res.RunID, res.Reason)
	}
	final, _, _ := a.State.GetTask(taskID)
	if final.Status != orchestration.TaskSucceeded {
		t.Fatalf("task status=%s reason=%s", final.Status, final.Reason)
	}
	if final.RunID != "run-2" || len(final.Runs) != 1 {
		t.Fatalf("expected active run-2 with 1 archived run, got run=%s runs=%d", final.RunID, len(final.Runs))
	}
	oldRun := final.Runs[0]
	if oldRun.RunID != "run-1" || oldRun.Status != "replanned" {
		t.Fatalf("old run not preserved: %+v", oldRun)
	}
	if len(final.UserInputs) != 1 || final.UserInputs[0] != "confirmed" {
		t.Fatalf("user inputs not recorded: %v", final.UserInputs)
	}
	if prov.Calls() != 2 {
		t.Fatalf("expected 2 planning calls across runs, got %d", prov.Calls())
	}
	decisions := auditDecisions(t, a.Audit)
	for _, d := range []string{"waiting_input", "user_input", "run_started"} {
		if indexOf(decisions, d) < 0 {
			t.Fatalf("audit missing %s: %v", d, decisions)
		}
	}

	ackTaskID := "task-ack-timeout"
	now := time.Now().UnixMilli()
	ackTask := &orchestration.TaskState{
		TaskID: ackTaskID, RunID: "run-1", WorkflowID: "wf-ack", Status: orchestration.TaskRunning,
		TriggerID: "trg-alert", PolicyVersion: "trg-alert@v1", DeptID: "it-ops", Requester: "requester",
		RequesterScope: []string{"alerting.read"}, MaxSensitivity: "S1", IntentSummary: "ack test",
		TraceID: "trace-ack", Budget: budget, ApprovalIDs: []string{}, ReceiptIDs: []string{},
		CreatedAtMs: now, UpdatedAtMs: now,
		Steps: []*orchestration.StepState{{
			StepID: "step-1", Index: 0, ToolName: "alerting.get_alert", Params: json.RawMessage(`{"alert_id":"x"}`),
			TouchpointID: "tp-state", SideEffect: "READ_ONLY", Status: orchestration.StepDispatched, Attempts: 1,
		}},
	}
	if err := a.State.CreateTask(ackTask); err != nil {
		t.Fatal(err)
	}
	fg := &timeoutGateway{state: a.State, taskID: ackTaskID, stepID: "step-1"}
	cfgCopy := *a.Cfg
	cfgCopy.Command.TimeoutMs = 80
	acts2 := &orchestration.Activities{Cfg: &cfgCopy, State: a.State, Reg: a.Registry, GW: fg, Gov: a.Gov, Inf: a.Inference, Audit: a.Audit}
	_, err := acts2.ExecuteStep(context.Background(), orchestration.StepExecuteInput{TaskID: ackTaskID, RunID: "run-1", StepID: "step-1"})
	if err == nil {
		t.Fatal("expected timeout error from ExecuteStep")
	}
	fg.mu.Lock()
	acked := fg.ackedObserved
	fg.mu.Unlock()
	if !acked {
		t.Fatal("step acked status was not persisted on Ack")
	}
	after, _, _ := a.State.GetTask(ackTaskID)
	st := after.FindStep("step-1")
	if st == nil || st.Status != orchestration.StepTimedOut || !strings.Contains(st.Reason, "receipt_timeout") {
		t.Fatalf("expected persisted timed_out step, got %+v", st)
	}
}

func TestMS02ReconcileInProgressWait(t *testing.T) {
	s := sys.New()
	demoSrv := httptest.NewServer(s.Handler())
	t.Cleanup(demoSrv.Close)
	baseMCP := mcpserver.New(demoSrv.URL).Handler()
	slowMCP := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp" {
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			if bytes.Contains(raw, []byte(`"alerting.ack_ticket"`)) && bytes.Contains(raw, []byte(`tools/call`)) {
				time.Sleep(300 * time.Millisecond)
			}
		}
		baseMCP.ServeHTTP(w, r)
	})
	mcpSrv := httptest.NewServer(slowMCP)
	t.Cleanup(mcpSrv.Close)

	tpID := "tp-rec"
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator(tpID)(cfg)
	cfg.Command.TimeoutMs = 70
	cfg.Command.MaxAttempts = 1
	cfg.Command.ReconcileAttempts = 2
	cfg.Reconcile = config.ReconcileConfig{Enabled: true, InProgressMaxWaitMs: 3000, PollIntervalMs: 20}
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, _ := startCore(t, cfg)
	tp := startRealTouchpoint(t, tpID, a.GRPCAddr(), demoSrv.URL, mcpSrv.URL+"/mcp", keyPath, nil)
	waitTouchpointActive(t, a, tpID)

	scope := []string{"alerting.read", "alerting.ticket.ack"}
	budget := cfg.Triggers[0].Budget
	alert, ticket := s.CreateAlert("reconcile-in-progress", 1, "svc")
	taskID := "task-rec-1"
	if err := a.State.CreateTask(makeTaskState(t, taskID, "run-1", tpID, budget, scope)); err != nil {
		t.Fatal(err)
	}
	input := taskWorkflowInput(taskID, "run-1", tpID, alert.ID, ticket.ID, budget, scope)
	input.Opts = orchestration.WorkflowOpts{
		CommandTimeoutMs: 70, CommandMaxAttempts: 1,
		ReconcileTimeoutMs: 600, ReconcileMaxAttempts: 2, ApprovalTimeoutMs: 120000,
	}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(a.Activities)
	approved := false
	env.RegisterDelayedCallback(func() {
		deadline := time.Now().Add(4 * time.Second)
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
		t.Fatal("approval was not issued")
	}
	if res.Status != orchestration.TaskSucceeded {
		t.Fatalf("workflow result=%s reason=%s, want succeeded via reconcile", res.Status, res.Reason)
	}
	final, _, _ := a.State.GetTask(taskID)
	if final.Status != orchestration.TaskSucceeded || !final.Reconciled {
		t.Fatalf("task not succeeded/reconciled: %s reconciled=%v", final.Status, final.Reconciled)
	}
	step := final.FindStep("step-3")
	if step == nil || step.Status != orchestration.StepSucceeded || step.Reason != "reconciled_executed" {
		t.Fatalf("write step should be succeeded via reconcile, got %+v", step)
	}
	if indexOf(auditDecisions(t, a.Audit), "in_progress_wait") < 0 {
		t.Fatalf("expected in_progress reconcile wait audit record, decisions=%v", auditDecisions(t, a.Audit))
	}
	tk, _ := s.GetTicket(ticket.ID)
	if tk.Status != "acknowledged" || len(tk.Actions) != 1 {
		t.Fatalf("ticket after reconcile: status=%s actions=%d", tk.Status, len(tk.Actions))
	}
	if tp.Status().ConnectionState != "active" {
		t.Fatalf("touchpoint state unexpected: %s", tp.Status().ConnectionState)
	}
}

func TestMS02StartupScanReconcile(t *testing.T) {
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-scan", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	st, err := store.Open(filepath.Join(cfg.DataDir, "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	state := orchestration.NewStateStore(st)
	now := time.Now().UnixMilli()
	taskID := "task-startup-1"
	task := &orchestration.TaskState{
		TaskID: taskID, RunID: "run-1", WorkflowID: "wf-startup", Status: orchestration.TaskRunning,
		TriggerID: "trg-1", PolicyVersion: "trg-1@v1", DeptID: "it-ops", Requester: "requester",
		RequesterScope: []string{"alerting.read"}, MaxSensitivity: "S1", IntentSummary: "startup scan",
		TraceID: "trace-startup", Budget: config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000},
		ApprovalIDs: []string{}, ReceiptIDs: []string{}, CreatedAtMs: now, UpdatedAtMs: now,
		Steps: []*orchestration.StepState{{
			StepID: "step-1", Index: 0, ToolName: "alerting.get_alert", Params: json.RawMessage(`{"alert_id":"x"}`),
			TouchpointID: "tp-scan", SideEffect: "READ_ONLY", IdempotencyKey: "sha256:startup-missing-key",
			Status: orchestration.StepDispatched, Attempts: 1,
		}},
	}
	if err := state.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	a, _ := startCore(t, cfg)
	demoURL, mcpURL, _ := startDemoEnv(t)
	tp := startRealTouchpoint(t, "tp-scan", a.GRPCAddr(), demoURL, mcpURL, keyPath, func(tc *touchpoint.Config) {
		tc.Skills.WatchIntervalMs = 60000
	})
	waitTouchpointActive(t, a, "tp-scan")
	waitUntil(t, 12*time.Second, "startup scan reconciled unclosed step", func() bool {
		tsk, ok, _ := a.State.GetTask(taskID)
		if !ok {
			return false
		}
		step := tsk.FindStep("step-1")
		if tsk.Status != orchestration.TaskFailed || !strings.Contains(tsk.Reason, "reconcile: not_executed") ||
			step == nil || step.Status != orchestration.StepFailed || step.Reason != "reconcile_not_executed" {
			return false
		}
		return indexOf(auditDecisions(t, a.Audit), "startup_reconcile") >= 0
	})
	if indexOf(auditDecisions(t, a.Audit), "startup_reconcile") < 0 {
		t.Fatalf("expected startup_reconcile audit record, decisions=%v", auditDecisions(t, a.Audit))
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if tp.Status().CommandsReceived >= 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if tp.Status().CommandsReceived < 1 {
		t.Fatal("startup scan did not send reconcile command to touchpoint")
	}
}

func TestMS02PepInitiatedApproval(t *testing.T) {
	a, s, tp, cfg := setupStandard(t, "tp-pep-flow", func(c *config.Config) {
		c.Approval.Mode = "pep"
	}, nil)
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	budget := cfg.Triggers[0].Budget
	alert, ticket := s.CreateAlert("pep-approval", 1, "svc")
	taskID := "task-pep-1"
	if err := a.State.CreateTask(makeTaskState(t, taskID, "run-1", "tp-pep-flow", budget, scope)); err != nil {
		t.Fatal(err)
	}
	input := taskWorkflowInput(taskID, "run-1", "tp-pep-flow", alert.ID, ticket.ID, budget, scope)
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(a.Activities)
	sawWaiting := false
	approved := false
	env.RegisterDelayedCallback(func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			tsk, ok, _ := a.State.GetTask(taskID)
			if ok && tsk.Status == orchestration.TaskWaitingApproval {
				sawWaiting = true
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if approvePendingForTask(t, a.Gov, env, taskID, 1) {
			approved = true
		}
	}, 2*time.Second)
	env.ExecuteWorkflow(orchestration.TaskWorkflow, input)
	var res orchestration.TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if !sawWaiting || !approved {
		t.Fatalf("expected PEP approval flow waiting=%v approved=%v", sawWaiting, approved)
	}
	if res.Status != orchestration.TaskSucceeded {
		t.Fatalf("workflow result=%s reason=%s, want succeeded", res.Status, res.Reason)
	}
	final, _, _ := a.State.GetTask(taskID)
	if final.Status != orchestration.TaskSucceeded {
		t.Fatalf("task status=%s reason=%s", final.Status, final.Reason)
	}
	tk, _ := s.GetTicket(ticket.ID)
	if tk.Status != "acknowledged" || len(tk.Actions) != 1 {
		t.Fatalf("ticket after PEP approval: status=%s actions=%d", tk.Status, len(tk.Actions))
	}
	recs, _ := a.Audit.List(0)
	pepRequested := false
	for _, r := range recs {
		if r.EventType == "approval" && r.Decision == "requested" && r.TaskID == taskID && strings.Contains(r.Detail, "pep_initiated=true") {
			pepRequested = true
		}
	}
	if !pepRequested {
		t.Fatal("expected approval requested audit with pep_initiated=true")
	}
	if a.Gateway.Status().Stats.ApprovalRequestsReceived < 1 {
		t.Fatal("gateway did not receive ApprovalRequest")
	}
	st := tp.Status()
	if st.ApprovalRequestsSent < 1 || st.ApprovalDecisionsRecv < 1 {
		t.Fatalf("touchpoint approval counters unexpected: requests_sent=%d decisions_recv=%d", st.ApprovalRequestsSent, st.ApprovalDecisionsRecv)
	}
}

func TestMS02PolicyDispatchAndBudget(t *testing.T) {
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator("tp-policy")(cfg)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-policy", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, err := app.New(cfg, app.Options{TemporalDisabled: true})
	if err != nil {
		t.Fatalf("start core with control: %v", err)
	}
	t.Cleanup(a.Stop)
	demoURL, mcpURL, s := startDemoEnv(t)
	tp := startRealTouchpoint(t, "tp-policy", a.GRPCAddr(), demoURL, mcpURL, keyPath, nil)
	waitTouchpointActive(t, a, "tp-policy")
	waitUntil(t, 5*time.Second, "initial policies pushed", func() bool {
		st := tp.Status()
		return st.PolicyVersions["trg-alert"] == "trg-alert@v1" && st.BudgetPolicyVersion == "budget-config-v1"
	})
	resp, code := postControlJSON(t, a.ControlAddr(), "/api/admin/policies/trigger", map[string]any{
		"trigger_id": "trg-alert", "policy_version": "trg-alert@v2", "enabled": true,
		"dept_id": "it-ops", "source": "alerting", "event_type": "alert.raised",
		"conditions":   []map[string]any{{"field": "payload.severity", "op": "lte", "value": 1}},
		"target_skill": "alert-triage", "model_tier": "mock", "intent_template": "handle alert",
		"wakeup_quota_per_min": 1000, "local_prefilter": true,
	})
	if code != 200 || resp["ok"] != true {
		t.Fatalf("trigger policy update failed: code=%d resp=%v", code, resp)
	}
	waitUntil(t, 4*time.Second, "touchpoint applied trigger policy v2", func() bool {
		return tp.Status().PolicyVersions["trg-alert"] == "trg-alert@v2"
	})

	s.CreateAlert("policy-filtered-severity-2", 2, "svc")
	waitUntil(t, 6*time.Second, "severity 2 alert filtered locally", func() bool {
		return tp.Status().EventsFiltered >= 1
	})
	time.Sleep(250 * time.Millisecond)
	if got := a.Gateway.Status().Stats.EventsAccepted; got != 0 {
		t.Fatalf("locally filtered alert must not reach core, accepted=%d", got)
	}
	s.CreateAlert("policy-pass-severity-1", 1, "svc")
	waitUntil(t, 6*time.Second, "severity 1 alert passes local prefilter", func() bool {
		return tp.Status().EventsFiltered >= 1 && a.Gateway.Status().Stats.EventsAccepted == 1
	})
	budgetResp, bcode := postControlJSON(t, a.ControlAddr(), "/api/admin/policies/budget", map[string]any{
		"touchpoint_id": "tp-policy", "policy_version": "budget@v2",
		"budget": map[string]any{
			"max_tool_calls": 8, "max_wall_time_ms": 60000, "max_tokens": 4096,
			"max_cost_usd": 0.05, "max_wakeups": 1,
		},
		"effective_at_ms": time.Now().UnixMilli() - 500,
	})
	if bcode != 200 || budgetResp["ok"] != true {
		t.Fatalf("budget update failed: code=%d resp=%v", bcode, budgetResp)
	}
	waitUntil(t, 4*time.Second, "touchpoint applied budget update", func() bool {
		return tp.Status().BudgetPolicyVersion == "budget@v2"
	})
	s.CreateAlert("budget-pass-1", 1, "svc")
	acceptedBefore := a.Gateway.Status().Stats.EventsAccepted
	waitUntil(t, 5*time.Second, "first alert admitted after budget update", func() bool {
		return a.Gateway.Status().Stats.EventsAccepted == acceptedBefore+1
	})
	s.CreateAlert("budget-throttled-2", 1, "svc")
	waitUntil(t, 5*time.Second, "second alert throttled by local budget", func() bool {
		return tp.Status().EventsBudgetThrottled >= 1
	})
	time.Sleep(250 * time.Millisecond)
	if got := a.Gateway.Status().Stats.EventsAccepted; got != acceptedBefore+1 {
		t.Fatalf("budget throttled alert must not reach core: accepted %d -> %d", acceptedBefore, got)
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMS02ManifestHotUpdate(t *testing.T) {
	srcRoot := filepath.Join(t.TempDir(), "skills-src")
	copyTree(t, filepath.Join("..", "demo", "skills"), srcRoot)
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	tpID := "tp-hot"
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator(tpID)(cfg)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, _ := startCore(t, cfg)
	demoURL, mcpURL, s := startDemoEnv(t)
	tp := startRealTouchpoint(t, tpID, a.GRPCAddr(), demoURL, mcpURL, keyPath, func(tc *touchpoint.Config) {
		tc.Skills.SourceDir = srcRoot
		tc.Skills.WatchIntervalMs = 60000
	})
	waitTouchpointActive(t, a, tpID)
	info0, ok := a.Registry.Get(tpID)
	if !ok || len(info0.Skills) == 0 || info0.Skills[0].Version != "1.0.0" {
		t.Fatalf("initial registry skill unexpected: %+v", info0)
	}
	oldManifestVersion := info0.ManifestVersion

	scope := []string{"alerting.read", "alerting.ticket.ack"}
	budget := cfg.Triggers[0].Budget
	alert, ticket := s.CreateAlert("manifest-hot-update", 1, "svc")
	taskID := "task-hot-1"
	if err := a.State.CreateTask(makeTaskState(t, taskID, "run-1", tpID, budget, scope)); err != nil {
		t.Fatal(err)
	}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(a.Activities)
	hotUpdated := false
	approved := false
	env.RegisterDelayedCallback(func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			tsk, ok, _ := a.State.GetTask(taskID)
			if ok && tsk.Status == orchestration.TaskWaitingApproval {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		v110 := filepath.Join(srcRoot, "alert-triage", "1.1.0")
		copyTree(t, filepath.Join(srcRoot, "alert-triage", "1.0.0"), v110)
		manifestPath := filepath.Join(v110, "manifest.json")
		raw, err := os.ReadFile(manifestPath)
		if err == nil {
			updated := strings.Replace(string(raw), `"version": "1.0.0"`, `"version": "1.1.0"`, 1)
			_ = os.WriteFile(manifestPath, []byte(updated), 0o644)
		}
		skillMd := filepath.Join(v110, "SKILL.md")
		md, _ := os.ReadFile(skillMd)
		_ = os.WriteFile(skillMd, append(md, []byte("\n## hot update\npublished 1.1.0 at runtime\n")...), 0o644)
		oldV, newV, err := tp.PublishSkills(context.Background(), map[string]string{"alert-triage": "1.1.0"})
		if err != nil {
			t.Errorf("publish skills: %v", err)
			return
		}
		if oldV == newV {
			t.Errorf("manifest version did not change after hot update: %s", newV)
		}
		deadline2 := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline2) {
			info, ok := a.Registry.Get(tpID)
			if ok && info.ManifestVersion != oldManifestVersion && len(info.Skills) > 0 && info.Skills[0].Version == "1.1.0" {
				hotUpdated = true
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if approvePendingForTask(t, a.Gov, env, taskID, 1) {
			approved = true
		}
	}, 2*time.Second)
	env.ExecuteWorkflow(orchestration.TaskWorkflow, taskWorkflowInput(taskID, "run-1", tpID, alert.ID, ticket.ID, budget, scope))
	var res orchestration.TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if !hotUpdated || !approved {
		t.Fatalf("hot update/approval flags: hotUpdated=%v approved=%v", hotUpdated, approved)
	}
	if res.Status != orchestration.TaskSucceeded {
		t.Fatalf("workflow result=%s reason=%s, want succeeded with old skill version after approval", res.Status, res.Reason)
	}
	info1, _ := a.Registry.Get(tpID)
	if info1 == nil || len(info1.Skills) == 0 {
		t.Fatal("registry missing after hot update")
	}
	sk := info1.Skills[0]
	if sk.Version != "1.1.0" || !containsString(sk.HistoryVersions, "1.0.0") || !containsString(sk.HistoryVersions, "0.9.0") {
		t.Fatalf("L1 skill index not updated: version=%s history=%v", sk.Version, sk.HistoryVersions)
	}
	if info1.ManifestVersion == oldManifestVersion {
		t.Fatal("manifest version unchanged after hot update")
	}
	if a.Gateway.Status().Stats.ManifestChanged < 1 || tp.Status().ManifestChangesSent < 1 {
		t.Fatalf("manifest change counters: gateway=%d touchpoint=%d", a.Gateway.Status().Stats.ManifestChanged, tp.Status().ManifestChangesSent)
	}
	if indexOf(auditDecisions(t, a.Audit), "skill_reloaded") < 0 {
		t.Fatalf("expected skill_reloaded audit on approval recovery, decisions=%v", auditDecisions(t, a.Audit))
	}
	tk, _ := s.GetTicket(ticket.ID)
	if tk.Status != "acknowledged" || len(tk.Actions) != 1 {
		t.Fatalf("ticket after hot update flow: status=%s actions=%d", tk.Status, len(tk.Actions))
	}
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

var _ = fmt.Sprintf
var _ = pb.FileDigest{}
var _ = store.MarshalProto
