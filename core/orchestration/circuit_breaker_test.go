package orchestration

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"

	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type r07Gateway struct {
	*fakeGateway
	mu        sync.Mutex
	calls     map[string]int
	failRead  bool
	failWrite bool
	errWrite  bool
}

func (g *r07Gateway) SendCommandAndWaitReceipt(ctx context.Context, cmd *pb.Command) (*pb.Receipt, error) {
	if cmd.Action == "reconcile" {
		return g.fakeGateway.SendCommandAndWaitReceipt(ctx, cmd)
	}
	g.mu.Lock()
	g.calls[cmd.ToolName]++
	failRead := g.failRead
	failWrite := g.failWrite
	errWrite := g.errWrite
	g.mu.Unlock()
	if cmd.ToolName == "svc.write" && errWrite {
		return nil, context.DeadlineExceeded
	}
	failure := (cmd.ToolName == "svc.read" && failRead) || (cmd.ToolName == "svc.write" && failWrite)
	outcome := "succeeded"
	reason := ""
	if failure {
		outcome = "failed"
		reason = "tool_error: injected"
	}
	sideEffect := cmd.ToolName == "svc.write" && outcome == "succeeded"
	return g.fakeGateway.makeReceipt(cmd, "allowed", outcome, reason, sideEffect, 0), nil
}

func (g *r07Gateway) setFailRead(v bool) {
	g.mu.Lock()
	g.failRead = v
	g.mu.Unlock()
}

func (g *r07Gateway) callCount(tool string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[tool]
}

func (f *workflowFixture) r07CreateTask(taskID, stepID, tool, params string) {
	f.t.Helper()
	now := time.Now().UnixMilli()
	step := &StepState{
		StepID: stepID, Index: 0, ToolName: tool, Params: json.RawMessage(params),
		TouchpointID: "tp-1", Status: StepPending,
	}
	task := &TaskState{
		TaskID: taskID, RunID: "run-1", WorkflowID: "wf-" + taskID, Status: TaskRunning,
		TriggerID: "trg-1", PolicyVersion: "trg-1@v1", DeptID: "it-ops", Requester: "requester",
		RequesterScope: []string{"svc.read", "svc.write"}, MaxSensitivity: "S1",
		IntentSummary: "r07", Source: "src", SourceTouchpoint: "tp-1", TraceID: "trace-" + taskID,
		Budget: config.BudgetConfig{MaxToolCalls: 10, MaxWallTimeMs: 60000},
		Steps:  []*StepState{step}, ApprovalIDs: []string{}, ReceiptIDs: []string{},
		CreatedAtMs: now, UpdatedAtMs: now,
	}
	if err := f.state.CreateTask(task); err != nil {
		f.t.Fatalf("create task %s: %v", taskID, err)
	}
}

func (f *workflowFixture) r07ApproveWrite(taskID, stepID, params string) ([]byte, string) {
	f.t.Helper()
	digest, err := sign.DigestJSON([]byte(params))
	if err != nil {
		f.t.Fatal(err)
	}
	idem := governance.IdempotencyKey(taskID, "run-1", stepID)
	rec, err := f.gov.CreateApproval(taskID, "run-1", stepID, "tp-1", "requester", "it-ops", "trg-1@v1", "trace-"+taskID, &governance.ApprovalRequirement{
		ToolName: "svc.write", ArgsDigest: digest, IdempotencyKey: idem,
		SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write",
		Summary: "r07", Rollback: "revert",
	})
	if err != nil {
		f.t.Fatalf("create approval: %v", err)
	}
	_, cred, final, err := f.gov.DecideApproval(rec.ApprovalID, "approved", "approver-a", "ok")
	if err != nil || !final || cred == nil {
		f.t.Fatalf("approve: final=%v cred=%v err=%v", final, cred, err)
	}
	raw, err := store.MarshalProto(cred)
	if err != nil {
		f.t.Fatal(err)
	}
	return raw, rec.ApprovalID
}

func TestR07CircuitBreakerStateMachineAndKeying(t *testing.T) {
	disabled := NewCircuitBreaker(config.CircuitBreakerConfig{})
	if disabled.Enabled() || disabled.State("tp-a", "tool.read") != CircuitStateDisabled {
		t.Fatal("circuit breaker must be disabled by default")
	}
	permit, err := disabled.Allow("tp-a", "tool.read", false)
	if err != nil || permit == nil {
		t.Fatalf("disabled breaker must allow: %v", err)
	}
	permit.Failure()
	if disabled.State("tp-a", "tool.read") != CircuitStateDisabled {
		t.Fatal("disabled breaker must not track failures")
	}

	nowMs := int64(1000)
	cfg := config.CircuitBreakerConfig{Enabled: true, FailureThreshold: 2, OpenMs: 1000}
	b := NewCircuitBreaker(cfg)
	b.SetClock(func() time.Time { return time.UnixMilli(nowMs) })
	p1, err := b.Allow("tp-a", "tool.read", true)
	if err != nil {
		t.Fatalf("first call must be allowed: %v", err)
	}
	p1.Failure()
	if b.State("tp-a", "tool.read") != CircuitStateClosed || b.FailureCount("tp-a", "tool.read") != 1 {
		t.Fatalf("first failure state=%s failures=%d", b.State("tp-a", "tool.read"), b.FailureCount("tp-a", "tool.read"))
	}
	p2, err := b.Allow("tp-a", "tool.read", true)
	if err != nil {
		t.Fatalf("second call must be allowed: %v", err)
	}
	p2.Failure()
	if b.State("tp-a", "tool.read") != CircuitStateOpen {
		t.Fatalf("threshold must open circuit, state=%s", b.State("tp-a", "tool.read"))
	}
	if _, err := b.Allow("tp-a", "tool.read", true); err != ErrCircuitOpen {
		t.Fatalf("open circuit must reject: %v", err)
	}
	if _, err := b.Allow("tp-a", "tool.write", true); err != nil {
		t.Fatalf("other tool key must remain closed: %v", err)
	}
	if _, err := b.Allow("tp-b", "tool.read", true); err != nil {
		t.Fatalf("other touchpoint key must remain closed: %v", err)
	}
	nowMs += 500
	if _, err := b.Allow("tp-a", "tool.read", true); err != ErrCircuitOpen {
		t.Fatalf("circuit must remain open before open_ms: %v", err)
	}
	nowMs += 500
	if _, err := b.Allow("tp-a", "tool.read", false); err != ErrCircuitOpen {
		t.Fatalf("non-probe-eligible call must not probe half-open: %v", err)
	}
	probe, err := b.Allow("tp-a", "tool.read", true)
	if err != nil {
		t.Fatalf("read probe must be allowed after open_ms: %v", err)
	}
	if b.State("tp-a", "tool.read") != CircuitStateHalfOpen {
		t.Fatalf("probe must enter half-open, state=%s", b.State("tp-a", "tool.read"))
	}
	if _, err := b.Allow("tp-a", "tool.read", true); err != ErrCircuitOpen {
		t.Fatalf("parallel probe must be rejected: %v", err)
	}
	probe.Failure()
	if b.State("tp-a", "tool.read") != CircuitStateOpen {
		t.Fatalf("failed probe must reopen circuit, state=%s", b.State("tp-a", "tool.read"))
	}
	nowMs += 1000
	probe, err = b.Allow("tp-a", "tool.read", true)
	if err != nil {
		t.Fatalf("second probe must be allowed: %v", err)
	}
	probe.Success()
	if b.State("tp-a", "tool.read") != CircuitStateClosed || b.FailureCount("tp-a", "tool.read") != 0 {
		t.Fatalf("successful probe must reset circuit: state=%s failures=%d", b.State("tp-a", "tool.read"), b.FailureCount("tp-a", "tool.read"))
	}
	volatile := NewCircuitBreaker(cfg)
	if volatile.State("tp-a", "tool.read") != CircuitStateClosed {
		t.Fatal("circuit breaker state must be volatile")
	}
}

func TestR07ExecuteStepReadProbeOpenAndNoFallback(t *testing.T) {
	f := newWorkflowFixture(t, "")
	f.cfg.Resilience.CircuitBreaker = config.CircuitBreakerConfig{Enabled: true, FailureThreshold: 2, OpenMs: 1000}
	gw := &r07Gateway{fakeGateway: f.gw, calls: map[string]int{}, failRead: true}
	f.acts.GW = gw
	f.r07CreateTask("task-r07-1", "step-1", "svc.read", `{"id":"x"}`)
	res, err := f.acts.ExecuteStep(context.Background(), StepExecuteInput{TaskID: "task-r07-1", RunID: "run-1", StepID: "step-1"})
	if err != nil {
		t.Fatalf("first read step error: %v", err)
	}
	if res.Outcome != "failed" || !strings.Contains(res.Reason, "tool_error") {
		t.Fatalf("first read failure unexpected: %+v", res)
	}
	breaker := f.acts.circuitBreaker()
	if breaker.State("tp-1", "svc.read") != CircuitStateClosed || breaker.FailureCount("tp-1", "svc.read") != 1 {
		t.Fatalf("breaker after first failure: state=%s failures=%d", breaker.State("tp-1", "svc.read"), breaker.FailureCount("tp-1", "svc.read"))
	}
	f.r07CreateTask("task-r07-2", "step-1", "svc.read", `{"id":"x"}`)
	res, err = f.acts.ExecuteStep(context.Background(), StepExecuteInput{TaskID: "task-r07-2", RunID: "run-1", StepID: "step-1"})
	if err != nil || res.Outcome != "failed" {
		t.Fatalf("second read failure unexpected: res=%+v err=%v", res, err)
	}
	if breaker.State("tp-1", "svc.read") != CircuitStateOpen || gw.callCount("svc.read") != 2 {
		t.Fatalf("threshold must open circuit after 2 attempts: state=%s calls=%d", breaker.State("tp-1", "svc.read"), gw.callCount("svc.read"))
	}
	f.r07CreateTask("task-r07-3", "step-1", "svc.read", `{"id":"x"}`)
	res, err = f.acts.ExecuteStep(context.Background(), StepExecuteInput{TaskID: "task-r07-3", RunID: "run-1", StepID: "step-1"})
	if err != nil {
		t.Fatalf("circuit-open step returned error: %v", err)
	}
	if res.Outcome != "failed" || !strings.Contains(res.Reason, "circuit_open: tp-1/svc.read") {
		t.Fatalf("open circuit reason unexpected: %+v", res)
	}
	if gw.callCount("svc.read") != 2 {
		t.Fatalf("open circuit must not dispatch command, calls=%d", gw.callCount("svc.read"))
	}
	if gw.callCount("svc.write") != 0 {
		t.Fatalf("open circuit must not switch to fallback tool, write calls=%d", gw.callCount("svc.write"))
	}
	task, ok, err := f.state.GetTask("task-r07-3")
	if err != nil || !ok {
		t.Fatalf("get task: %v", err)
	}
	st := task.FindStep("step-1")
	if st == nil || st.Status != StepFailed || !strings.Contains(st.Reason, "circuit_open") {
		t.Fatalf("open circuit step state unexpected: %+v", st)
	}
	recs, _ := f.audit.List(0)
	foundAudit := false
	for _, r := range recs {
		if r.Decision == "circuit_open" && r.TaskID == "task-r07-3" && strings.Contains(r.Detail, "tool=svc.read") {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatal("audit missing circuit_open record")
	}
	base := time.Now()
	breaker.SetClock(func() time.Time { return base.Add(2 * time.Second) })
	gw.setFailRead(false)
	f.r07CreateTask("task-r07-4", "step-1", "svc.read", `{"id":"x"}`)
	res, err = f.acts.ExecuteStep(context.Background(), StepExecuteInput{TaskID: "task-r07-4", RunID: "run-1", StepID: "step-1"})
	if err != nil || res.Outcome != "succeeded" {
		t.Fatalf("half-open read probe must recover: res=%+v err=%v", res, err)
	}
	if gw.callCount("svc.read") != 3 {
		t.Fatalf("probe must dispatch exactly one command, calls=%d", gw.callCount("svc.read"))
	}
	if breaker.State("tp-1", "svc.read") != CircuitStateClosed || breaker.FailureCount("tp-1", "svc.read") != 0 {
		t.Fatalf("successful probe must close circuit: state=%s failures=%d", breaker.State("tp-1", "svc.read"), breaker.FailureCount("tp-1", "svc.read"))
	}
	f.r07CreateTask("task-r07-5", "step-1", "svc.read", `{"id":"x"}`)
	res, err = f.acts.ExecuteStep(context.Background(), StepExecuteInput{TaskID: "task-r07-5", RunID: "run-1", StepID: "step-1"})
	if err != nil || res.Outcome != "succeeded" || gw.callCount("svc.read") != 4 {
		t.Fatalf("closed circuit must dispatch normally: res=%+v err=%v calls=%d", res, err, gw.callCount("svc.read"))
	}
}

func TestR07ExecuteStepWriteFailureNoAutoRetry(t *testing.T) {
	f := newWorkflowFixture(t, "")
	f.cfg.Resilience.CircuitBreaker = config.CircuitBreakerConfig{Enabled: true, FailureThreshold: 1, OpenMs: 1000}
	gw := &r07Gateway{fakeGateway: f.gw, calls: map[string]int{}, failWrite: true}
	f.acts.GW = gw
	params := `{"id":"item-1","v":"ok"}`
	raw, approvalID := f.r07ApproveWrite("task-r07-w1", "step-1", params)
	f.r07CreateTask("task-r07-w1", "step-1", "svc.write", params)
	res, err := f.acts.ExecuteStep(context.Background(), StepExecuteInput{
		TaskID: "task-r07-w1", RunID: "run-1", StepID: "step-1", ApprovalJSON: raw, ApprovalID: approvalID,
	})
	if err != nil {
		t.Fatalf("write failed step returned error: %v", err)
	}
	if res.Outcome != "failed" || gw.callCount("svc.write") != 1 {
		t.Fatalf("write failure must dispatch once: res=%+v calls=%d", res, gw.callCount("svc.write"))
	}
	breaker := f.acts.circuitBreaker()
	if breaker.State("tp-1", "svc.write") != CircuitStateOpen {
		t.Fatalf("write failure threshold must open circuit, state=%s", breaker.State("tp-1", "svc.write"))
	}
	raw2, approvalID2 := f.r07ApproveWrite("task-r07-w2", "step-1", params)
	f.r07CreateTask("task-r07-w2", "step-1", "svc.write", params)
	res, err = f.acts.ExecuteStep(context.Background(), StepExecuteInput{
		TaskID: "task-r07-w2", RunID: "run-1", StepID: "step-1", ApprovalJSON: raw2, ApprovalID: approvalID2,
	})
	if err != nil {
		t.Fatalf("open write circuit step returned error: %v", err)
	}
	if res.Outcome != "failed" || !strings.Contains(res.Reason, "circuit_open: tp-1/svc.write") {
		t.Fatalf("open write circuit reason unexpected: %+v", res)
	}
	if gw.callCount("svc.write") != 1 || gw.callCount("svc.read") != 0 {
		t.Fatalf("write retry/fallback forbidden: write=%d read=%d", gw.callCount("svc.write"), gw.callCount("svc.read"))
	}
}

func TestR07WorkflowWriteTransportFailureNotRetriedByTemporal(t *testing.T) {
	f := newWorkflowFixture(t, "")
	f.cfg.Resilience.CircuitBreaker = config.CircuitBreakerConfig{Enabled: true, FailureThreshold: 5, OpenMs: 1000}
	f.createTask()
	writeIdem := governance.IdempotencyKey("task-1", "run-1", "step-2")
	f.gw.loseReceiptAlways[writeIdem] = true

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(TaskWorkflow)
	env.RegisterActivity(f.acts)
	env.RegisterDelayedCallback(func() { f.approvePending(env) }, time.Second)
	env.ExecuteWorkflow(TaskWorkflow, f.input())

	var res TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if res.Status != TaskSucceeded {
		t.Fatalf("task should recover via reconcile, status=%s reason=%s", res.Status, res.Reason)
	}
	writeCalls := 0
	reconciles := 0
	for _, c := range f.gw.commands {
		if c.Action == "write" && c.ToolName == "svc.write" {
			writeCalls++
		}
		if c.Action == "reconcile" {
			reconciles++
		}
	}
	if writeCalls != 1 {
		t.Fatalf("write must not be retried automatically when breaker enabled, writeCalls=%d", writeCalls)
	}
	if reconciles != 1 {
		t.Fatalf("write transport failure must enter reconcile path, reconciles=%d", reconciles)
	}
	if f.gw.execCalls[writeIdem] != 1 || f.gw.sideEffects != 1 {
		t.Fatalf("write side effect must happen once: execCalls=%d sideEffects=%d", f.gw.execCalls[writeIdem], f.gw.sideEffects)
	}
}

func TestR07DefaultOffKeepsBehavior(t *testing.T) {
	f := newWorkflowFixture(t, "")
	gw := &r07Gateway{fakeGateway: f.gw, calls: map[string]int{}, failRead: true}
	f.acts.GW = gw
	for i := 1; i <= 3; i++ {
		taskID := "task-r07-off-" + string(rune('0'+i))
		f.r07CreateTask(taskID, "step-1", "svc.read", `{"id":"x"}`)
		res, err := f.acts.ExecuteStep(context.Background(), StepExecuteInput{TaskID: taskID, RunID: "run-1", StepID: "step-1"})
		if err != nil || res.Outcome != "failed" || strings.Contains(res.Reason, "circuit_open") {
			t.Fatalf("default-off step %d unexpected: res=%+v err=%v", i, res, err)
		}
	}
	if gw.callCount("svc.read") != 3 {
		t.Fatalf("default-off must keep dispatching, calls=%d", gw.callCount("svc.read"))
	}
	if f.acts.circuitBreaker().State("tp-1", "svc.read") != CircuitStateDisabled {
		t.Fatal("default circuit breaker must remain disabled")
	}
}
