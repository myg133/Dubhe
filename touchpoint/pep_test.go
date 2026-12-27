package touchpoint

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"agentos/demo/mcpserver"
	sys "agentos/demo/system"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func newTestTouchpoint(t *testing.T) (*Touchpoint, *sys.System, *sign.KeyPair) {
	t.Helper()
	s := sys.New()
	demoSrv := httptest.NewServer(s.Handler())
	t.Cleanup(demoSrv.Close)
	mcpSrv := httptest.NewServer(mcpserver.New(demoSrv.URL).Handler())
	t.Cleanup(mcpSrv.Close)

	dir := t.TempDir()
	tpKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "tp.key")
	if err := tpKP.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	idem := true
	cfg := &Config{
		TouchpointID: "tp-pep", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:1", DataDir: dir, KeyFile: keyPath,
		MCPServerURL: mcpSrv.URL + "/mcp", MCPServerName: "alerting-demo", MCPTimeoutMs: 3000,
		HeartbeatIntervalMs: 1000, PollIntervalMs: 500,
		Sources: []SourceConfig{{Source: "alerting", Kind: "alert-poll", URL: demoSrv.URL, SchemaID: "alerting.alert", SchemaVersion: "1", Sensitivity: "S1"}},
		Skills: SkillConfig{
			SourceDir: filepath.Join("..", "demo", "skills"),
			StoreDir:  filepath.Join(dir, "skills"),
			Current:   map[string]string{"alert-triage": "1.0.0"},
		},
		ToolContracts: map[string]ToolContractConfig{
			"alerting.list_alerts":  {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.get_alert":    {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.get_ticket":   {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.ack_ticket":   {Permissions: []string{"alerting.ticket.ack"}, Sensitivity: "S1", Rollback: "manual reopen", Idempotent: &idem},
			"alerting.close_ticket": {Permissions: []string{"alerting.ticket.close"}, Sensitivity: "S1", Rollback: "none"},
		},
		Transport: TransportConfig{Mode: "dev_plaintext"},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config: %v", err)
	}
	tp, err := New(cfg)
	if err != nil {
		t.Fatalf("new touchpoint: %v", err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	coreKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tp.setCorePublicKey(coreKP.Public)
	if err := tp.BuildManifest(context.Background()); err != nil {
		t.Fatalf("build manifest: %v", err)
	}
	return tp, s, coreKP
}

func makeToken(t *testing.T, coreKP *sign.KeyPair, tpID string, scope []string, maxSens string, ttl time.Duration) *pb.RequesterToken {
	t.Helper()
	now := time.Now().UnixMilli()
	tok := &pb.RequesterToken{
		TokenId: "jti-" + uuid.NewString(), Sub: "requester", Act: CoreActor, DeptId: "it-ops",
		Scope: scope, Audience: tpID, IssuedAtMs: now, ExpiresAtMs: now + ttl.Milliseconds(),
		TaskId: "task-x", RunId: "run-1", MaxSensitivity: maxSens,
	}
	if err := sign.SignToken(coreKP, tok); err != nil {
		t.Fatal(err)
	}
	return tok
}

func ackParams(ticketID, note string) []byte {
	b, _ := json.Marshal(map[string]any{"ticket_id": ticketID, "actor": "requester", "note": note})
	return b
}

func makeApproval(t *testing.T, coreKP *sign.KeyPair, toolName, idemKey string, params []byte, approvers []string, ttl time.Duration) *pb.ApprovalCredential {
	t.Helper()
	digest, err := sign.DigestJSON(params)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	cred := &pb.ApprovalCredential{
		ApprovalId: "apr-test-" + uuid.NewString()[:6], TaskId: "task-x", RunId: "run-1", StepId: "step-3",
		ToolName: toolName, ArgsDigest: digest, IdempotencyKey: idemKey, Approvers: approvers,
		ApprovedAtMs: now, ExpiresAtMs: now + ttl.Milliseconds(), PolicyVersion: "test",
	}
	if err := sign.SignApprovalCredential(coreKP, cred); err != nil {
		t.Fatal(err)
	}
	return cred
}

func writeCommand(tok *pb.RequesterToken, ticketID, note, idemKey string, approval *pb.ApprovalCredential) *pb.Command {
	return &pb.Command{
		CommandId: "cmd-" + uuid.NewString()[:8], CommandSeq: 1, IntentId: "task:task-x",
		TaskId: "task-x", RunId: "run-1", StepId: "step-3", Action: "write",
		Params: ackParams(ticketID, note), IdempotencyKey: idemKey, Requester: tok, Approval: approval,
		DeadlineMs: time.Now().Add(time.Minute).UnixMilli(), TraceId: "trace-pep",
		ToolName: "alerting.ack_ticket",
	}
}

func verifyReceipt(t *testing.T, tp *Touchpoint, r *pb.Receipt) {
	t.Helper()
	if r == nil {
		t.Fatal("nil receipt")
	}
	if err := sign.VerifyReceipt(tp.KeyPair().Public, r); err != nil {
		t.Fatalf("receipt signature invalid: %v", err)
	}
	if r.TouchpointId != tp.Config().TouchpointID {
		t.Fatalf("receipt touchpoint mismatch: %s", r.TouchpointId)
	}
}

func TestPEPUnapprovedWriteNotExecuted(t *testing.T) {
	tp, s, coreKP := newTestTouchpoint(t)
	_, ticket := s.CreateAlert("db down", 1, "db")
	ctx := context.Background()
	tok := makeToken(t, coreKP, "tp-pep", []string{"alerting.read", "alerting.ticket.ack"}, "S1", time.Minute)

	r := tp.handleCommand(ctx, writeCommand(tok, ticket.ID, "note-1", "idem-1", nil))
	verifyReceipt(t, tp, r)
	if r.Decision != "needs_approval" || r.Outcome != "failed" || r.SideEffect || r.Reason != "approval_required" {
		t.Fatalf("expected needs_approval receipt, got decision=%s outcome=%s side_effect=%v reason=%s", r.Decision, r.Outcome, r.SideEffect, r.Reason)
	}
	if tk, _ := s.GetTicket(ticket.ID); tk.Status != "open" || len(tk.Actions) != 0 {
		t.Fatalf("unapproved command must not execute: status=%s actions=%d", tk.Status, len(tk.Actions))
	}

	wrongParams := ackParams(ticket.ID, "another-note")
	wrongApproval := makeApproval(t, coreKP, "alerting.ack_ticket", "idem-1", wrongParams, []string{"approver-a"}, time.Minute)
	r = tp.handleCommand(ctx, writeCommand(tok, ticket.ID, "note-1", "idem-1", wrongApproval))
	verifyReceipt(t, tp, r)
	if r.Decision != "denied" || r.Outcome != "failed" || r.Reason != "approval_args_mismatch" || r.SideEffect {
		t.Fatalf("expected approval_args_mismatch denial, got decision=%s outcome=%s reason=%s", r.Decision, r.Outcome, r.Reason)
	}
	if tk, _ := s.GetTicket(ticket.ID); tk.Status != "open" || len(tk.Actions) != 0 {
		t.Fatalf("args-mismatch approval must not execute: status=%s actions=%d", tk.Status, len(tk.Actions))
	}

	expired := makeApproval(t, coreKP, "alerting.ack_ticket", "idem-1", ackParams(ticket.ID, "note-1"), []string{"approver-a"}, -time.Minute)
	r = tp.handleCommand(ctx, writeCommand(tok, ticket.ID, "note-1", "idem-1", expired))
	if r.Decision != "denied" || r.Reason != "approval_expired" {
		t.Fatalf("expected approval_expired, got %s/%s", r.Decision, r.Reason)
	}

	validForNote1 := makeApproval(t, coreKP, "alerting.ack_ticket", "idem-1", ackParams(ticket.ID, "note-1"), []string{"approver-a"}, time.Minute)
	tampered := writeCommand(tok, ticket.ID, "note-TAMPERED", "idem-1", validForNote1)
	r = tp.handleCommand(ctx, tampered)
	if r.Decision != "denied" || r.Reason != "approval_args_mismatch" {
		t.Fatalf("tampered params must be denied, got %s/%s", r.Decision, r.Reason)
	}
	if tk, _ := s.GetTicket(ticket.ID); tk.Status != "open" || len(tk.Actions) != 0 {
		t.Fatalf("tampered command must not execute: status=%s actions=%d", tk.Status, len(tk.Actions))
	}

	approval := makeApproval(t, coreKP, "alerting.ack_ticket", "idem-1", ackParams(ticket.ID, "note-1"), []string{"approver-a"}, time.Minute)
	r = tp.handleCommand(ctx, writeCommand(tok, ticket.ID, "note-1", "idem-1", approval))
	verifyReceipt(t, tp, r)
	if r.Decision != "allowed" || r.Outcome != "succeeded" || !r.SideEffect {
		t.Fatalf("approved command should succeed, got decision=%s outcome=%s reason=%s", r.Decision, r.Outcome, r.Reason)
	}
	wantDigest, _ := sign.DigestJSON(ackParams(ticket.ID, "note-1"))
	if r.ArgsDigest != wantDigest || r.ResultDigest == "" {
		t.Fatalf("receipt digests missing: args=%s result=%s", r.ArgsDigest, r.ResultDigest)
	}
	tk, _ := s.GetTicket(ticket.ID)
	if tk.Status != "acknowledged" || len(tk.Actions) != 1 {
		t.Fatalf("ticket after approved command: status=%s actions=%d", tk.Status, len(tk.Actions))
	}
}

func TestPEPTokenAndScopeChecks(t *testing.T) {
	tp, s, coreKP := newTestTouchpoint(t)
	_, ticket := s.CreateAlert("api latency", 1, "api")
	ctx := context.Background()

	approval := func() *pb.ApprovalCredential {
		return makeApproval(t, coreKP, "alerting.ack_ticket", "idem-t", ackParams(ticket.ID, "n"), []string{"approver-a"}, time.Minute)
	}

	cases := []struct {
		name       string
		tok        *pb.RequesterToken
		cmd        func(tok *pb.RequesterToken) *pb.Command
		wantReason string
	}{
		{
			name: "wrong audience",
			tok:  makeToken(t, coreKP, "other-tp", []string{"alerting.ticket.ack"}, "S1", time.Minute),
			cmd: func(tok *pb.RequesterToken) *pb.Command {
				return writeCommand(tok, ticket.ID, "n", "idem-t", approval())
			},
			wantReason: "token audience mismatch",
		},
		{
			name: "expired token",
			tok:  makeToken(t, coreKP, "tp-pep", []string{"alerting.ticket.ack"}, "S1", -time.Minute),
			cmd: func(tok *pb.RequesterToken) *pb.Command {
				return writeCommand(tok, ticket.ID, "n", "idem-t", approval())
			},
			wantReason: "token expired",
		},
		{
			name: "token signed by wrong key",
			tok: func() *pb.RequesterToken {
				other, _ := sign.GenerateKeyPair()
				return makeToken(t, other, "tp-pep", []string{"alerting.ticket.ack"}, "S1", time.Minute)
			}(),
			cmd: func(tok *pb.RequesterToken) *pb.Command {
				return writeCommand(tok, ticket.ID, "n", "idem-t", approval())
			},
			wantReason: "token signature invalid",
		},
		{
			name: "missing permission",
			tok:  makeToken(t, coreKP, "tp-pep", []string{"alerting.read"}, "S1", time.Minute),
			cmd: func(tok *pb.RequesterToken) *pb.Command {
				return writeCommand(tok, ticket.ID, "n", "idem-t", approval())
			},
			wantReason: "permission_denied",
		},
		{
			name: "sensitivity exceeded",
			tok:  makeToken(t, coreKP, "tp-pep", []string{"alerting.ticket.ack"}, "S0", time.Minute),
			cmd: func(tok *pb.RequesterToken) *pb.Command {
				return writeCommand(tok, ticket.ID, "n", "idem-t", approval())
			},
			wantReason: "sensitivity_exceeded",
		},
		{
			name: "unknown tool",
			tok:  makeToken(t, coreKP, "tp-pep", []string{"alerting.ticket.ack"}, "S1", time.Minute),
			cmd: func(tok *pb.RequesterToken) *pb.Command {
				c := writeCommand(tok, ticket.ID, "n", "idem-t", approval())
				c.ToolName = "alerting.no_such_tool"
				return c
			},
			wantReason: "unknown_tool",
		},
		{
			name: "read action for write tool",
			tok:  makeToken(t, coreKP, "tp-pep", []string{"alerting.ticket.ack"}, "S1", time.Minute),
			cmd: func(tok *pb.RequesterToken) *pb.Command {
				c := writeCommand(tok, ticket.ID, "n", "idem-t", approval())
				c.Action = "read"
				return c
			},
			wantReason: "action_mismatch",
		},
		{
			name:       "write without idempotency key",
			tok:        makeToken(t, coreKP, "tp-pep", []string{"alerting.ticket.ack"}, "S1", time.Minute),
			cmd:        func(tok *pb.RequesterToken) *pb.Command { return writeCommand(tok, ticket.ID, "n", "", approval()) },
			wantReason: "missing_idempotency_key",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tp.handleCommand(ctx, tc.cmd(tc.tok))
			verifyReceipt(t, tp, r)
			if r.Decision != "denied" || r.Outcome != "failed" || r.SideEffect {
				t.Fatalf("expected denied failed receipt, got decision=%s outcome=%s side_effect=%v", r.Decision, r.Outcome, r.SideEffect)
			}
			if !strings.Contains(r.Reason, tc.wantReason) {
				t.Fatalf("reason=%q, want contains %q", r.Reason, tc.wantReason)
			}
			if tk, _ := s.GetTicket(ticket.ID); tk.Status != "open" || len(tk.Actions) != 0 {
				t.Fatalf("denied command must not execute: status=%s actions=%d", tk.Status, len(tk.Actions))
			}
		})
	}

	readTok := makeToken(t, coreKP, "tp-pep", []string{"alerting.read"}, "S1", time.Minute)
	readCmd := &pb.Command{
		CommandId: "cmd-read", IntentId: "task:x", TaskId: "task-x", RunId: "run-1", StepId: "step-1",
		Action: "read", Params: []byte(`{"ticket_id":"` + ticket.ID + `"}`), IdempotencyKey: "idem-read",
		Requester: readTok, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(), ToolName: "alerting.get_ticket",
	}
	r := tp.handleCommand(ctx, readCmd)
	verifyReceipt(t, tp, r)
	if r.Decision != "allowed" || r.Outcome != "succeeded" || r.SideEffect {
		t.Fatalf("read command should succeed without approval, got %s/%s/%v", r.Decision, r.Outcome, r.SideEffect)
	}
}

func TestPEPIrreversibleRequiresTwoApprovers(t *testing.T) {
	tp, s, coreKP := newTestTouchpoint(t)
	_, ticket := s.CreateAlert("disk full", 1, "storage")
	ctx := context.Background()
	tok := makeToken(t, coreKP, "tp-pep", []string{"alerting.ticket.close"}, "S1", time.Minute)

	mkCmd := func(approval *pb.ApprovalCredential) *pb.Command {
		params, _ := json.Marshal(map[string]any{"ticket_id": ticket.ID, "actor": "requester", "resolution": "fixed"})
		return &pb.Command{
			CommandId: "cmd-close", TaskId: "task-x", RunId: "run-1", StepId: "step-3", Action: "write",
			Params: params, IdempotencyKey: "idem-close", Requester: tok, Approval: approval,
			DeadlineMs: time.Now().Add(time.Minute).UnixMilli(), ToolName: "alerting.close_ticket",
		}
	}
	params, _ := json.Marshal(map[string]any{"ticket_id": ticket.ID, "actor": "requester", "resolution": "fixed"})

	oneApprover := makeApproval(t, coreKP, "alerting.close_ticket", "idem-close", params, []string{"approver-a"}, time.Minute)
	r := tp.handleCommand(ctx, mkCmd(oneApprover))
	if r.Decision != "denied" || r.Reason != "approval_insufficient_approvers" {
		t.Fatalf("irreversible with 1 approver should be denied, got %s/%s", r.Decision, r.Reason)
	}

	dupApprover := makeApproval(t, coreKP, "alerting.close_ticket", "idem-close", params, []string{"approver-a", "approver-a"}, time.Minute)
	r = tp.handleCommand(ctx, mkCmd(dupApprover))
	if r.Decision != "denied" || r.Reason != "approval_insufficient_approvers" {
		t.Fatalf("duplicate approvers should not count twice, got %s/%s", r.Decision, r.Reason)
	}
	if tk, _ := s.GetTicket(ticket.ID); tk.Status != "open" || len(tk.Actions) != 0 {
		t.Fatalf("denied close must not execute: %s actions=%d", tk.Status, len(tk.Actions))
	}

	two := makeApproval(t, coreKP, "alerting.close_ticket", "idem-close", params, []string{"approver-a", "approver-b"}, time.Minute)
	r = tp.handleCommand(ctx, mkCmd(two))
	verifyReceipt(t, tp, r)
	if r.Decision != "allowed" || r.Outcome != "succeeded" || !r.SideEffect {
		t.Fatalf("two-person approved close should succeed, got %s/%s reason=%s", r.Decision, r.Outcome, r.Reason)
	}
	if tk, _ := s.GetTicket(ticket.ID); tk.Status != "closed" || len(tk.Actions) != 1 {
		t.Fatalf("ticket should be closed once: %s actions=%d", tk.Status, len(tk.Actions))
	}
}

func TestPEPRetryNoDuplicateSideEffects(t *testing.T) {
	tp, s, coreKP := newTestTouchpoint(t)
	_, ticket := s.CreateAlert("queue stuck", 1, "queue")
	ctx := context.Background()
	tok := makeToken(t, coreKP, "tp-pep", []string{"alerting.read", "alerting.ticket.ack"}, "S1", time.Minute)
	approval := makeApproval(t, coreKP, "alerting.ack_ticket", "idem-retry", ackParams(ticket.ID, "note-r"), []string{"approver-a"}, time.Minute)

	cmd1 := writeCommand(tok, ticket.ID, "note-r", "idem-retry", approval)
	r1 := tp.handleCommand(ctx, cmd1)
	verifyReceipt(t, tp, r1)
	if r1.Outcome != "succeeded" || !r1.SideEffect {
		t.Fatalf("first execution should succeed, got %s/%s", r1.Decision, r1.Outcome)
	}
	if tk, _ := s.GetTicket(ticket.ID); tk.Status != "acknowledged" || len(tk.Actions) != 1 {
		t.Fatalf("expected exactly 1 side effect, status=%s actions=%d", tk.Status, len(tk.Actions))
	}

	cmd2 := writeCommand(tok, ticket.ID, "note-r", "idem-retry", approval)
	cmd2.CommandId = "cmd-retry-2"
	cmd2.CommandSeq = 2
	r2 := tp.handleCommand(ctx, cmd2)
	verifyReceipt(t, tp, r2)
	if r2.ReceiptId != r1.ReceiptId || r2.CommandId != cmd1.CommandId {
		t.Fatalf("idempotent retry should return the same receipt: got %s want %s", r2.ReceiptId, r1.ReceiptId)
	}
	if tk, _ := s.GetTicket(ticket.ID); len(tk.Actions) != 1 {
		t.Fatalf("retry must not duplicate side effect: actions=%d", len(tk.Actions))
	}
	if tp.Status().IdempotencyHits != 1 {
		t.Fatalf("expected 1 idempotency hit, got %d", tp.Status().IdempotencyHits)
	}

	r3 := tp.handleCommand(ctx, writeCommand(tok, ticket.ID, "note-different", "idem-retry", nil))
	verifyReceipt(t, tp, r3)
	if r3.Decision != "denied" || !strings.Contains(r3.Reason, "idempotency_key_conflict") {
		t.Fatalf("idempotency key reuse with different args must be denied, got %s/%s", r3.Decision, r3.Reason)
	}
	if tk, _ := s.GetTicket(ticket.ID); len(tk.Actions) != 1 {
		t.Fatalf("conflicting retry must not execute: actions=%d", len(tk.Actions))
	}

	tokReconcile := makeToken(t, coreKP, "tp-pep", []string{"alerting.read"}, "S1", time.Minute)
	recParams, _ := json.Marshal(map[string]any{"idempotency_key": "idem-retry"})
	recCmd := &pb.Command{
		CommandId: "cmd-rec-1", TaskId: "task-x", RunId: "run-1", StepId: "step-3", Action: "reconcile",
		Params: recParams, Requester: tokReconcile, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(), ToolName: "alerting.ack_ticket",
	}
	rr := tp.handleCommand(ctx, recCmd)
	verifyReceipt(t, tp, rr)
	if rr.Kind != "reconcile" || rr.ReconcileStatus != "executed" || rr.Outcome != "succeeded" {
		t.Fatalf("reconcile executed expected, got kind=%s status=%s outcome=%s", rr.Kind, rr.ReconcileStatus, rr.Outcome)
	}
	if !strings.Contains(rr.ResultJson, r1.ReceiptId) {
		t.Fatalf("reconcile result should include original receipt %s, got %s", r1.ReceiptId, rr.ResultJson)
	}

	unknownParams, _ := json.Marshal(map[string]any{"idempotency_key": "idem-never-executed"})
	recCmd2 := &pb.Command{
		CommandId: "cmd-rec-2", TaskId: "task-x", RunId: "run-1", StepId: "step-3", Action: "reconcile",
		Params: unknownParams, Requester: tokReconcile, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(), ToolName: "alerting.ack_ticket",
	}
	rr2 := tp.handleCommand(ctx, recCmd2)
	verifyReceipt(t, tp, rr2)
	if rr2.Kind != "reconcile" || rr2.ReconcileStatus != "not_executed" {
		t.Fatalf("reconcile not_executed expected, got kind=%s status=%s", rr2.Kind, rr2.ReconcileStatus)
	}
}
