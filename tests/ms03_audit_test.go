package tests

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"agentos/core/audit"
	"agentos/core/governance"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/sign"
)

func TestMS03AuditFieldsAndChain(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	au := audit.New(st)
	rec := audit.Record{
		EventType:   audit.TypeCommand,
		DeptID:      "it-ops",
		RequesterID: "u-1",
		Principal:   &audit.Principal{UserID: "u-1", ClientID: "cli-1", AgentID: "agent-1"},
		ActChain:    []string{"u-1", "agent-1"},
		TaskID:      "task-audit-1",
		RunID:       "run-1",
		StepID:      "step-1",
		Decision:    "allowed",
		TokenUsage:  321,
		CostUsd:     1.25,
		Detail:      "fields check",
	}
	first, err := au.Append(rec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := au.Append(audit.Record{EventType: audit.TypeEvent, Decision: "ingested"}); err != nil {
		t.Fatal(err)
	}
	verify, err := au.Verify()
	if err != nil || !verify.Valid || verify.Count != 2 {
		t.Fatalf("audit chain verify failed: %+v err=%v", verify, err)
	}
	list, err := au.List(0)
	if err != nil || len(list) != 2 {
		t.Fatalf("audit list: %v err=%v", list, err)
	}
	got := list[0]
	if got.Principal == nil || got.Principal.UserID != "u-1" || got.Principal.ClientID != "cli-1" || got.Principal.AgentID != "agent-1" {
		t.Fatalf("structured principal not persisted: %+v", got.Principal)
	}
	if len(got.ActChain) != 2 || got.ActChain[0] != "u-1" || got.ActChain[1] != "agent-1" {
		t.Fatalf("act_chain not persisted: %v", got.ActChain)
	}
	if got.TokenUsage != 321 || got.CostUsd != 1.25 {
		t.Fatalf("usage/cost not persisted: tokens=%d cost=%f", got.TokenUsage, got.CostUsd)
	}
	if list[1].Principal != nil {
		t.Fatalf("absent principal must stay omitted: %+v", list[1].Principal)
	}
	var raw []byte
	seqKey := make([]byte, 8)
	binary.BigEndian.PutUint64(seqKey, first.Seq)
	_ = st.View(func(tx *store.Tx) error {
		v := tx.Bucket([]byte(store.BAudit)).Get(seqKey)
		raw = append([]byte(nil), v...)
		return nil
	})
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("stored audit record not JSON: %v", err)
	}
	pm, ok := m["principal"].(map[string]any)
	if !ok || pm["user_id"] != "u-1" || pm["client_id"] != "cli-1" || pm["agent_id"] != "agent-1" {
		t.Fatalf("stored principal not structured object: %s", string(raw))
	}
	if m["token_usage"] != float64(321) || m["cost_usd"] != 1.25 {
		t.Fatalf("stored token_usage/cost_usd missing: %s", string(raw))
	}
	if strings.Contains(string(raw), `"principal":"`) {
		t.Fatalf("principal stored as legacy string: %s", string(raw))
	}
}

func TestMS03AuditWriteFailureBlock(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "audit-block.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	au := audit.New(st)
	au.SetFailureMode(audit.FailureBlock)
	au.SetFailHook(func(rec audit.Record) error { return errors.New("injected audit failure") })
	cfg := baseCoreConfig(t)
	kp, _ := sign.GenerateKeyPair()
	gov := governance.New(cfg, kp, st, au, registry.New())
	if err := gov.EngageEstop("global", "", "operator", "drill"); err == nil || !strings.Contains(err.Error(), "injected audit failure") {
		t.Fatalf("estop must be blocked when audit write fails: %v", err)
	}
	if recs, _ := gov.EstopState(); len(recs) != 0 {
		t.Fatalf("estop state must not change when audit failed: %+v", recs)
	}
	req := &governance.ApprovalRequirement{
		ToolName: "alerting.ack_ticket", ArgsDigest: "sha256:a", IdempotencyKey: "idem-b1",
		SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "block test", Rollback: "revert",
	}
	if _, err := gov.CreateApproval("task-b", "run-1", "step-1", "tp-b", "requester", "it-ops", "p@v1", "trace-b", req); err == nil {
		t.Fatal("approval creation must be blocked when audit write fails")
	}
	if list, _ := gov.ListApprovals(""); len(list) != 0 {
		t.Fatalf("approval must not be persisted when audit blocked: %+v", list)
	}
	verify, _ := au.Verify()
	if verify.Count != 0 {
		t.Fatalf("no audit records should exist after blocked writes: %+v", verify)
	}
	au.SetFailHook(nil)
	if err := gov.EngageEstop("global", "", "operator", "drill"); err != nil {
		t.Fatalf("estop should succeed after audit recovers: %v", err)
	}
	if recs, _ := gov.EstopState(); len(recs) != 1 {
		t.Fatalf("estop not engaged after recover: %+v", recs)
	}
	verify, _ = au.Verify()
	if !verify.Valid || verify.Count != 1 {
		t.Fatalf("audit chain after recover: %+v", verify)
	}
}

func TestMS03AuditWriteFailureOutboxRetry(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "audit-outbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	au := audit.New(st)
	au.SetFailureMode(audit.FailureOutbox)
	au.SetFailHook(func(rec audit.Record) error {
		return errors.New("injected transient failure")
	})
	first, err := au.Append(audit.Record{EventType: audit.TypeCommand, Decision: "queued-1", Detail: "first"})
	if err != nil {
		t.Fatalf("outbox mode should queue instead of failing: %v", err)
	}
	if first != nil {
		t.Fatalf("queued record should not report chain seq: %+v", first)
	}
	if pending := au.PendingOutbox(); pending != 1 {
		t.Fatalf("outbox pending=%d want 1", pending)
	}
	if list, _ := au.List(0); len(list) != 0 {
		t.Fatalf("queued record should not be in chain yet: %+v", list)
	}
	au.SetFailHook(nil)
	flushed, err := au.FlushOutbox()
	if err != nil || flushed != 1 {
		t.Fatalf("flush outbox: flushed=%d err=%v", flushed, err)
	}
	if pending := au.PendingOutbox(); pending != 0 {
		t.Fatalf("outbox pending after flush=%d", pending)
	}
	second, err := au.Append(audit.Record{EventType: audit.TypeReceipt, Decision: "after-flush", Detail: "second"})
	if err != nil || second == nil || second.Seq != 2 {
		t.Fatalf("append after flush: rec=%+v err=%v", second, err)
	}
	list, _ := au.List(0)
	if len(list) != 2 || list[0].Decision != "queued-1" || list[1].Decision != "after-flush" {
		t.Fatalf("chain order after outbox flush wrong: %+v", list)
	}
	verify, _ := au.Verify()
	if !verify.Valid || verify.Count != 2 {
		t.Fatalf("audit chain invalid after outbox flush: %+v", verify)
	}
	if list[0].PrevHash != "genesis" {
		t.Fatalf("flushed record must be first in chain: %+v", list[0])
	}
}
