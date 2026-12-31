package orchestration

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"

	"agentos/core/audit"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func stepRefTask() *TaskState {
	return &TaskState{
		TaskID: "task-1", RunID: "run-1",
		Steps: []*StepState{
			{StepID: "step-1", Index: 0, ToolName: "svc.read", Status: StepSucceeded, Outcome: "succeeded", ResultExcerpt: `{"item_id":"ITEM-77","count":3,"ok":true,"obj":{"a":1},"big":"` + strings.Repeat("x", 1100) + `"}`},
			{StepID: "step-2", Index: 1, ToolName: "svc.write", Status: StepPending},
		},
	}
}

func TestResolveStepReferencesTypedAndEmbedded(t *testing.T) {
	task := stepRefTask()
	current := task.Steps[1]
	params := json.RawMessage(`{"id":"{{step.1.result.item_id}}","n":"{{step.1.result.count}}","label":"ref-{{step.1.result.item_id}}","flag":"{{ step.1.result.ok }}","keep":"plain"}`)
	resolved, changed, err := resolveStepReferences(params, task, current)
	if err != nil || !changed {
		t.Fatalf("resolve failed: changed=%v err=%v", changed, err)
	}
	var out map[string]any
	if err := json.Unmarshal(resolved, &out); err != nil {
		t.Fatal(err)
	}
	if out["id"] != "ITEM-77" || out["n"] != float64(3) || out["label"] != "ref-ITEM-77" || out["flag"] != true || out["keep"] != "plain" {
		t.Fatalf("resolved params unexpected: %#v raw=%s", out, resolved)
	}
	unchanged, changed, err := resolveStepReferences(json.RawMessage(`{"id":"x"}`), task, current)
	if err != nil || changed || string(unchanged) != `{"id":"x"}` {
		t.Fatalf("params without refs must stay byte-identical: changed=%v err=%v raw=%s", changed, err, unchanged)
	}
}

func TestResolveStepReferencesFailClosed(t *testing.T) {
	cases := []string{
		`{"id":"{{step.2.result.item_id}}"}`,
		`{"id":"{{step.1.result.missing}}"}`,
		`{"id":"{{step.1.result.obj}}"}`,
		`{"id":"{{step.1.result.big}}"}`,
		`{"id":"{{step.0.result.item_id}}"}`,
		`{"id":"{{step.1.result.a.b.c.d.e}}"}`,
		`{"id":"{{step.1.result.item_id}} {{event.payload.x}}"}`,
		`{"id":"{{step.1.result.item_id}} {{broken"}`,
		`{"id":"{{step.1.result.` + strings.Repeat("x", 90) + `"}`,
	}
	for i, raw := range cases {
		task := stepRefTask()
		if _, _, err := resolveStepReferences(json.RawMessage(raw), task, task.Steps[1]); err == nil {
			t.Fatalf("case %d expected error for %s", i, raw)
		}
	}
	task := stepRefTask()
	task.Steps[0].Status = StepFailed
	if _, _, err := resolveStepReferences(json.RawMessage(`{"id":"{{step.1.result.item_id}}"}`), task, task.Steps[1]); err == nil {
		t.Fatalf("non-succeeded prior step must be rejected")
	}
	task = stepRefTask()
	task.Steps[0].ResultExcerpt = ""
	if _, _, err := resolveStepReferences(json.RawMessage(`{"id":"{{step.1.result.item_id}}"}`), task, task.Steps[1]); err == nil {
		t.Fatalf("missing result excerpt must be rejected")
	}
	task = stepRefTask()
	refs := make([]string, 0, 17)
	for i := 0; i < 17; i++ {
		refs = append(refs, `"k`+strings.Repeat("a", i+1)+`":"{{step.1.result.item_id}}"`)
	}
	if _, _, err := resolveStepReferences(json.RawMessage(`{`+strings.Join(refs, ",")+`}`), task, task.Steps[1]); err == nil {
		t.Fatalf("more than max refs per step must be rejected")
	}
}

func TestWorkflowStepResultReferencePerStepGovernance(t *testing.T) {
	proc := `{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"读取当前值"},{"tool":"svc.write","params":{"id":"{{step.1.result.item_id}}","n":"{{step.1.result.count}}","label":"ref-{{step.1.result.item_id}}","v":"ok"},"reason":"写入新值","expected_impact":"更新 item"}]}`
	f := newWorkflowFixtureWithProcedure(t, proc)
	f.gw.resultByTool = map[string]string{"svc.read": `{"item_id":"ITEM-77","count":3}`}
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
		t.Fatalf("get task: ok=%v err=%v", ok, err)
	}
	if len(task.Steps) != 2 {
		t.Fatalf("expected 2 steps, got %d", len(task.Steps))
	}
	for i, st := range task.Steps {
		if st.Status != StepSucceeded || st.ReceiptID == "" || st.ArgsDigest == "" {
			t.Fatalf("step %d not independently succeeded/verified: %+v", i, st)
		}
	}
	if !strings.Contains(task.Steps[0].ResultExcerpt, "ITEM-77") {
		t.Fatalf("step 1 result excerpt missing: %q", task.Steps[0].ResultExcerpt)
	}
	var step2Params map[string]any
	if err := json.Unmarshal(task.Steps[1].Params, &step2Params); err != nil {
		t.Fatal(err)
	}
	if step2Params["id"] != "ITEM-77" || step2Params["n"] != float64(3) || step2Params["label"] != "ref-ITEM-77" || step2Params["v"] != "ok" {
		t.Fatalf("step 2 params not resolved from step 1 result: %#v", step2Params)
	}
	f.gw.mu.Lock()
	var writeCmd, readCmd *pb.Command
	for _, cmd := range f.gw.commands {
		if cmd.Action == "reconcile" {
			continue
		}
		if cmd.ToolName == "svc.write" {
			writeCmd = cmd
		}
		if cmd.ToolName == "svc.read" {
			readCmd = cmd
		}
	}
	f.gw.mu.Unlock()
	if readCmd == nil || writeCmd == nil {
		t.Fatalf("expected read and write commands, read=%v write=%v", readCmd != nil, writeCmd != nil)
	}
	if readCmd.Approval != nil || writeCmd.Approval == nil {
		t.Fatalf("per-step approval gating breached: readApproval=%v writeApproval=%v", readCmd.Approval != nil, writeCmd.Approval != nil)
	}
	writeDigest, derr := sign.DigestJSON(writeCmd.Params)
	if derr != nil {
		t.Fatal(derr)
	}
	if writeCmd.Approval.ArgsDigest != writeDigest || writeCmd.Approval.ToolName != "svc.write" {
		t.Fatalf("approval credential not bound to resolved args: %+v", writeCmd.Approval)
	}
	var cmdParams map[string]any
	if err := json.Unmarshal(writeCmd.Params, &cmdParams); err != nil {
		t.Fatal(err)
	}
	if cmdParams["id"] != "ITEM-77" || cmdParams["n"] != float64(3) {
		t.Fatalf("dispatched command params not resolved: %#v", cmdParams)
	}
	recs, aerr := f.audit.List(200)
	if aerr != nil {
		t.Fatal(aerr)
	}
	dispatched := map[string]int{}
	receipts := map[string]int{}
	for _, rec := range recs {
		if rec.TaskID != "task-1" || rec.StepID == "" {
			continue
		}
		key := rec.StepID
		switch rec.EventType {
		case audit.TypeCommand:
			if rec.Decision == "dispatched" {
				dispatched[key]++
			}
		case audit.TypeReceipt:
			receipts[key]++
		}
	}
	for _, stepID := range []string{"step-1", "step-2"} {
		if dispatched[stepID] != 1 || receipts[stepID] != 1 {
			t.Fatalf("step %s audit missing: dispatched=%d receipts=%d", stepID, dispatched[stepID], receipts[stepID])
		}
	}
}
