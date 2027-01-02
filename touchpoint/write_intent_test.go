package touchpoint

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"agentos/tool"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func addTestTool(t *testing.T, tp *Touchpoint, name string, sideEffect string, timeoutMs int, handler tool.Handler) {
	t.Helper()
	tp.manifestMu.Lock()
	tp.tools[name] = &pb.ToolContract{
		Name: name, SideEffect: pb.ToolContract_REVERSIBLE_WRITE, Sensitivity: "S1",
		Permissions: []string{name + ".call"}, Idempotent: false, Rollback: "none",
		McpServer: "test", McpToolName: name,
	}
	tp.manifestMu.Unlock()
	entry := tool.Entry{
		Name: name, Source: tool.Source{Kind: tool.SourceUpstream, Name: "test"},
		Description: "test " + name, InputSchema: `{"type":"object"}`, SideEffect: sideEffect,
		Sensitivity: "S1", Idempotent: false, Rollback: "none", TimeoutMs: timeoutMs, Handler: handler,
	}
	if err := tp.registry.Register(entry); err != nil {
		t.Fatal(err)
	}
}

func TestPEPPanicIsolationAndTwoPhaseIntent(t *testing.T) {
	tp, _, coreKP := newTestTouchpoint(t)
	toolName := "test.panic_tool"
	addTestTool(t, tp, toolName, tool.SideEffectReversibleWrite, 0, func(ctx context.Context, req tool.Request) (*tool.Result, error) {
		panic("boom")
	})
	params := []byte(`{"x":1}`)
	idem := "idem-panic-1"
	approval := makeApproval(t, coreKP, toolName, idem, params, []string{"approver-a"}, time.Minute)
	tok := makeToken(t, coreKP, "tp-pep", []string{toolName + ".call"}, "S1", time.Minute)
	cmd := &pb.Command{
		CommandId: "cmd-panic-1", CommandSeq: 1, IntentId: "task:task-x",
		TaskId: "task-x", RunId: "run-1", StepId: "step-3", Action: "write",
		ToolName: toolName, Params: params, IdempotencyKey: idem,
		Requester: tok, Approval: approval, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
	r := tp.pepExecute(context.Background(), cmd)
	verifyReceipt(t, tp, r)
	if r.Decision != "allowed" || r.Outcome != "failed" || r.Reason != "tool_panic" {
		t.Fatalf("handler panic must become failed receipt with tool_panic: %+v", r)
	}
	rec, found, err := tp.store.GetIdem(idem)
	if err != nil || !found || rec.Outcome != "in_progress" {
		t.Fatalf("write panic must leave in_progress placeholder: found=%v rec=%+v err=%v", found, rec, err)
	}
	replay := tp.pepExecute(context.Background(), cmd)
	if replay.Decision != "allowed" || replay.Outcome != "unknown" || replay.Reason != "in_progress" {
		t.Fatalf("replay after panic must return in_progress without re-executing: %+v", replay)
	}
	recCmd := &pb.Command{
		CommandId: "cmd-rec-panic", TaskId: "task-x", RunId: "run-1", StepId: "step-3", Action: "reconcile",
		Params: []byte(`{"idempotency_key":"` + idem + `"}`), Requester: tok, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
	rr := tp.handleCommand(context.Background(), recCmd)
	if rr.Kind != "reconcile" || rr.ReconcileStatus != "in_progress" || rr.Outcome != "unknown" {
		t.Fatalf("reconcile after panic must report in_progress placeholder: %+v", rr)
	}
	verifyReceipt(t, tp, rr)
}

func TestPEPTimeoutClassificationAndTwoPhaseIntent(t *testing.T) {
	tp, _, coreKP := newTestTouchpoint(t)
	toolName := "test.slow_tool"
	addTestTool(t, tp, toolName, tool.SideEffectReversibleWrite, 50, func(ctx context.Context, req tool.Request) (*tool.Result, error) {
		<-ctx.Done()
		return &tool.Result{
			Content: []map[string]any{{"type": "text", "text": "context deadline exceeded"}},
			IsError: true,
		}, nil
	})
	params := []byte(`{"slow":true}`)
	idem := "idem-slow-1"
	approval := makeApproval(t, coreKP, toolName, idem, params, []string{"approver-a"}, time.Minute)
	tok := makeToken(t, coreKP, "tp-pep", []string{toolName + ".call"}, "S1", time.Minute)
	cmd := &pb.Command{
		CommandId: "cmd-slow-1", CommandSeq: 1, IntentId: "task:task-x",
		TaskId: "task-x", RunId: "run-1", StepId: "step-3", Action: "write",
		ToolName: toolName, Params: params, IdempotencyKey: idem,
		Requester: tok, Approval: approval, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
	r := tp.pepExecute(context.Background(), cmd)
	verifyReceipt(t, tp, r)
	if r.Decision != "allowed" || r.Outcome != "failed" || r.Reason != "tool_timeout" {
		t.Fatalf("tool timeout must be classified as tool_timeout: %+v", r)
	}
	rec, found, err := tp.store.GetIdem(idem)
	if err != nil || !found || rec.Outcome != "in_progress" {
		t.Fatalf("write timeout must leave in_progress placeholder: found=%v rec=%+v err=%v", found, rec, err)
	}
	rawReceipt, _ := json.Marshal(map[string]any{"outcome": rec.Outcome})
	if string(rawReceipt) != `{"outcome":"in_progress"}` {
		t.Fatalf("in_progress placeholder corrupted: %s", rawReceipt)
	}
}

func TestPEPWriteSuccessReconcileAndIdempotency(t *testing.T) {
	tp, _, coreKP := newTestTouchpoint(t)
	toolName := "test.ok_tool"
	calls := 0
	addTestTool(t, tp, toolName, tool.SideEffectReversibleWrite, 1000, func(ctx context.Context, req tool.Request) (*tool.Result, error) {
		calls++
		return &tool.Result{Content: []map[string]any{{"type": "text", "text": `{"ok":true}`}}, StructuredContent: map[string]any{"ok": true}}, nil
	})
	params := []byte(`{"v":1}`)
	idem := "idem-ok-1"
	approval := makeApproval(t, coreKP, toolName, idem, params, []string{"approver-a"}, time.Minute)
	tok := makeToken(t, coreKP, "tp-pep", []string{toolName + ".call"}, "S1", time.Minute)
	cmd := &pb.Command{
		CommandId: "cmd-ok-1", CommandSeq: 1, IntentId: "task:task-x",
		TaskId: "task-x", RunId: "run-1", StepId: "step-3", Action: "write",
		ToolName: toolName, Params: params, IdempotencyKey: idem,
		Requester: tok, Approval: approval, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
	r := tp.pepExecute(context.Background(), cmd)
	verifyReceipt(t, tp, r)
	if r.Decision != "allowed" || r.Outcome != "succeeded" || !r.SideEffect || calls != 1 {
		t.Fatalf("write success mismatch: %+v calls=%d", r, calls)
	}
	rec, found, err := tp.store.GetIdem(idem)
	if err != nil || !found || rec.Outcome != "succeeded" || rec.ReceiptID != r.ReceiptId {
		t.Fatalf("final idempotency record mismatch: found=%v rec=%+v err=%v", found, rec, err)
	}
	replay := tp.pepExecute(context.Background(), cmd)
	if replay.ReceiptId != r.ReceiptId || calls != 1 {
		t.Fatalf("successful write replay must not re-execute: %+v calls=%d", replay, calls)
	}
	recCmd := &pb.Command{
		CommandId: "cmd-rec-ok", TaskId: "task-x", RunId: "run-1", StepId: "step-3", Action: "reconcile",
		Params: []byte(`{"idempotency_key":"` + idem + `"}`), Requester: tok, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
	rr := tp.handleCommand(context.Background(), recCmd)
	if rr.Kind != "reconcile" || rr.ReconcileStatus != "executed" || rr.Outcome != "succeeded" {
		t.Fatalf("reconcile completed write mismatch: %+v", rr)
	}
}
