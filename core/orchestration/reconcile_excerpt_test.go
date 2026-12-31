package orchestration

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"

	"agentos/core/audit"
	"agentos/core/governance"
	"agentos/core/store"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestReconcileResultExcerptShapes(t *testing.T) {
	envelope := `{"receipt_id":"rcpt-1","kind":"command","outcome":"succeeded","result_json":"{\"item_id\":\"ITEM-77\",\"count\":3}"}`
	if got := reconcileResultExcerpt(envelope); got != `{"item_id":"ITEM-77","count":3}` {
		t.Fatalf("command envelope excerpt unexpected: %q", got)
	}
	if got := reconcileResultExcerpt(`{"item_id":"ITEM-9","ok":true}`); got != `{"item_id":"ITEM-9","ok":true}` {
		t.Fatalf("direct result excerpt unexpected: %q", got)
	}
	cases := []string{
		"",
		"   ",
		"{not-json",
		`{"receipt_id":"rcpt-1","kind":"command","result_json":`,
		`{"receipt_id":"rcpt-1","kind":"command"}`,
		`{"receipt_id":"rcpt-1","kind":"command","result_json":{"item_id":"x"}}`,
		`{"receipt_id":"rcpt-1","kind":"command","result_json":"{\"big\":\"` + strings.Repeat("x", 2100) + `\"}"}`,
		`{"receipt_id":"rcpt-1","kind":"command","result_json":"not-json"}`,
	}
	for i, raw := range cases {
		if got := reconcileResultExcerpt(raw); got != "" {
			t.Fatalf("case %d expected empty excerpt, got %q", i, got)
		}
	}
	big := `{"big":"` + strings.Repeat("x", 2100) + `"}`
	if got := reconcileResultExcerpt(big); got != "" {
		t.Fatalf("oversized direct result must fail closed, got %d bytes", len(got))
	}
}

func TestWorkflowReconcileStepResultReference(t *testing.T) {
	proc := `{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"读取当前值"},{"tool":"svc.write","params":{"id":"{{step.1.result.item_id}}","n":"{{step.1.result.count}}","label":"ref-{{step.1.result.item_id}}","v":"ok"},"reason":"写入新值","expected_impact":"更新 item"}]}`
	f := newWorkflowFixtureWithProcedure(t, proc)
	f.gw.resultByTool = map[string]string{"svc.read": `{"item_id":"ITEM-88","count":4}`}
	f.createTask()
	readIdem := governance.IdempotencyKey("task-1", "run-1", "step-1")
	f.gw.loseReceiptAlways[readIdem] = true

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
	task, ok, err := f.state.GetTask("task-1")
	if err != nil || !ok {
		t.Fatalf("get task: ok=%v err=%v", ok, err)
	}
	readStep := task.FindStep("step-1")
	if readStep == nil || readStep.Status != StepSucceeded || readStep.Reason != "reconciled_executed" {
		t.Fatalf("step-1 should be succeeded via reconcile: %+v", readStep)
	}
	if readStep.ResultExcerpt != `{"item_id":"ITEM-88","count":4}` {
		t.Fatalf("reconcile excerpt unexpected: %q", readStep.ResultExcerpt)
	}
	writeStep := task.FindStep("step-2")
	if writeStep == nil || writeStep.Status != StepSucceeded {
		t.Fatalf("step-2 should succeed: %+v", writeStep)
	}
	var step2Params map[string]any
	if err := json.Unmarshal(writeStep.Params, &step2Params); err != nil {
		t.Fatal(err)
	}
	if step2Params["id"] != "ITEM-88" || step2Params["n"] != float64(4) || step2Params["label"] != "ref-ITEM-88" || step2Params["v"] != "ok" {
		t.Fatalf("step-2 params not resolved from reconciled step-1 excerpt: %#v", step2Params)
	}
	t.Logf("reconciled step-1 excerpt: %s", readStep.ResultExcerpt)
	t.Logf("step-2 resolved params: %s", string(writeStep.Params))
	f.gw.mu.Lock()
	var writeCmd *pb.Command
	for _, cmd := range f.gw.commands {
		if cmd.ToolName == "svc.write" && cmd.Action != "reconcile" {
			writeCmd = cmd
		}
	}
	f.gw.mu.Unlock()
	if writeCmd == nil || writeCmd.Approval == nil {
		t.Fatalf("write step must dispatch with approval credential: %+v", writeCmd)
	}
	var cmdParams map[string]any
	if err := json.Unmarshal(writeCmd.Params, &cmdParams); err != nil {
		t.Fatal(err)
	}
	if cmdParams["id"] != "ITEM-88" || cmdParams["n"] != float64(4) {
		t.Fatalf("dispatched write params not resolved: %#v", cmdParams)
	}
	t.Logf("step-2 dispatched command params: %s", string(writeCmd.Params))
}

func TestWorkflowReconcileStepResultReferenceFailClosedOnOversize(t *testing.T) {
	proc := `{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"读取当前值"},{"tool":"svc.write","params":{"id":"{{step.1.result.big}}","v":"ok"},"reason":"写入新值","expected_impact":"更新 item"}]}`
	f := newWorkflowFixtureWithProcedure(t, proc)
	f.gw.resultByTool = map[string]string{"svc.read": `{"big":"` + strings.Repeat("x", 2100) + `"}`}
	f.createTask()
	readIdem := governance.IdempotencyKey("task-1", "run-1", "step-1")
	f.gw.loseReceiptAlways[readIdem] = true

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(TaskWorkflow)
	env.RegisterActivity(f.acts)
	env.ExecuteWorkflow(TaskWorkflow, f.input())

	var res TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if res.Status != TaskFailed || !strings.Contains(res.Reason, "no stored result excerpt") {
		t.Fatalf("expected fail-closed missing excerpt rejection, got status=%s reason=%s", res.Status, res.Reason)
	}
	task, _, _ := f.state.GetTask("task-1")
	readStep := task.FindStep("step-1")
	if readStep == nil || readStep.Status != StepSucceeded || readStep.Reason != "reconciled_executed" {
		t.Fatalf("step-1 should still be succeeded via reconcile: %+v", readStep)
	}
	if readStep.ResultExcerpt != "" {
		t.Fatalf("oversized reconcile result must not be stored, got %q", readStep.ResultExcerpt)
	}
	f.gw.mu.Lock()
	writeDispatched := false
	for _, cmd := range f.gw.commands {
		if cmd.ToolName == "svc.write" && cmd.Action != "reconcile" {
			writeDispatched = true
		}
	}
	f.gw.mu.Unlock()
	if writeDispatched {
		t.Fatal("step-2 write must not be dispatched when its step reference fails closed")
	}
	t.Logf("fail-closed result: status=%s reason=%s excerpt=%q", res.Status, res.Reason, readStep.ResultExcerpt)
}

func TestResolveUnknownExecutedLeavesNoResultExcerpt(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "unknown.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	state := NewStateStore(st)
	au := audit.New(st)
	now := time.Now().UnixMilli()
	task := &TaskState{
		TaskID: "task-u", RunID: "run-u", Status: TaskFailed, TriggerID: "trg-u",
		PolicyVersion: "trg-u@v1", DeptID: "it-ops", Requester: "requester", RequesterScope: []string{"svc.write"},
		MaxSensitivity: "S1", IntentSummary: "manual reconcile", TraceID: "trace-u",
		Steps:       []*StepState{{StepID: "step-1", Index: 0, ToolName: "svc.write", Status: StepUnknown, Outcome: "unknown", ResultExcerpt: ""}},
		CreatedAtMs: now, UpdatedAtMs: now,
	}
	if err := state.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	rec := &UnknownRecord{
		TaskID: "task-u", RunID: "run-u", StepID: "step-1", ToolName: "svc.write",
		TouchpointID: "tp-1", IdempotencyKey: "idem-u", Reason: "manual", TraceID: "trace-u",
		CreatedAtMs: now, Status: "pending_manual_reconciliation",
	}
	if err := state.PutUnknown(rec); err != nil {
		t.Fatal(err)
	}
	acts := &Activities{State: state, Audit: au}
	if _, err := acts.ResolveUnknown(context.Background(), ResolveUnknownInput{
		TaskID: "task-u", RunID: "run-u", StepID: "step-1", Resolution: "executed", Actor: "operator", Reason: "confirmed externally",
	}); err != nil {
		t.Fatal(err)
	}
	updated, ok, err := state.GetTask("task-u")
	if err != nil || !ok {
		t.Fatalf("get task: ok=%v err=%v", ok, err)
	}
	step := updated.FindStep("step-1")
	if step == nil || step.Status != StepSucceeded {
		t.Fatalf("manual executed resolution should mark step succeeded: %+v", step)
	}
	if step.ResultExcerpt != "" {
		t.Fatalf("manual resolution without trusted receipt must not synthesize excerpt, got %q", step.ResultExcerpt)
	}
}
