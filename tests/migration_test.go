package tests

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/migrate"
	"agentos/core/orchestration"
	"agentos/core/store"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func ms10FileHash(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func seedMigrationState(t *testing.T, st *store.Store) {
	t.Helper()
	now := time.Now().UnixMilli()
	events := []*pb.Event{
		{EventId: "evt-a1", Source: "alerting", Cursor: 1, EventType: "alert.raised", TouchpointId: "tp-1", DedupKey: "dedup-a1", Sensitivity: "S1", TraceId: "trace-a1", Priority: pb.Event_HIGH, OccurredAtMs: now},
		{EventId: "evt-a2", Source: "alerting", Cursor: 2, EventType: "alert.raised", TouchpointId: "tp-1", DedupKey: "dedup-a2", Sensitivity: "S1", TraceId: "trace-a2", Priority: pb.Event_NORMAL, OccurredAtMs: now + 1},
		{EventId: "evt-b1", Source: "billing", Cursor: 1, EventType: "bill.created", TouchpointId: "tp-2", DedupKey: "dedup-b1", Sensitivity: "S1", TraceId: "trace-b1", Priority: pb.Event_LOW, OccurredAtMs: now + 2},
	}
	for i, ev := range events {
		if res, err := st.AppendEvent(ev.TouchpointId, ev, now+int64(i), 60000); err != nil || res.Duplicate {
			t.Fatalf("seed event %d: res=%+v err=%v", i, res, err)
		}
	}
	if err := st.SetConsumerCursor("consumer_funnel", 3); err != nil {
		t.Fatal(err)
	}
	if err := st.SetConsumerCursor("consumer_audit", 2); err != nil {
		t.Fatal(err)
	}
	task := &orchestration.TaskState{
		TaskID: "task-mig-1", RunID: "run-1", WorkflowID: "wf-task-mig-1", Status: orchestration.TaskSucceeded,
		TriggerID: "trg-alert", PolicyVersion: "trg-alert@v1", DeptID: "it-ops", Requester: "alice",
		RequesterScope: []string{"alerting.read", "alerting.ticket.ack"}, MaxSensitivity: "S1",
		IntentSummary: "migration seeded task", Source: "alerting", SourceTouchpoint: "tp-1",
		EventID: "evt-a2", EventType: "alert.raised", EventCursor: 2, DedupKey: "dedup-a2", TraceID: "trace-a2",
		ModelTier: "mock", ModelProfile: "mock-deterministic-v1", TokenUsage: 120, CostUsd: 0.001,
		Budget: config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxTokens: 4096, MaxCostUsd: 0.05, MaxWakeups: 10},
		Steps: []*orchestration.StepState{{
			StepID: "step-1", Index: 0, ToolName: "alerting.ack_ticket", Params: []byte(`{"ticket_id":"T-1"}`),
			TouchpointID: "tp-1", SideEffect: "REVERSIBLE_WRITE", Status: orchestration.StepSucceeded,
			ApprovalID: "apr-mig-1", ReceiptID: "rcpt-mig-1", Decision: "allowed", Outcome: "succeeded", Attempts: 1,
		}},
		ApprovalIDs: []string{"apr-mig-1"}, ReceiptIDs: []string{"rcpt-mig-1"},
		Manifest: &orchestration.Manifest{
			ManifestID: "man-mig-1", TaskID: "task-mig-1", RunID: "run-1", DeptID: "it-ops", Requester: "alice",
			CreatedAtMs: now, TriggerSource: "trigger:trg-alert@v1", IntentSummary: "migration seeded task",
			ActiveSkillRef:    "tp-1/alert-triage@1.0.0#sha256:" + "1111111111111111111111111111111111111111111111111111111111111111",
			Refs:              []orchestration.ManifestRef{{Type: "skill_package", Source: "touchpoint_skill", Reason: "seed"}},
			ToolSchemaDigests: map[string]string{"alerting.ack_ticket": "sha256:abc"},
			ModelProfile:      "mock-deterministic-v1", ModelTier: "mock", PolicyDecision: "allowed", PolicyVersion: "trg-alert@v1",
			ApprovalTickets: []string{"apr-mig-1"}, Budget: config.BudgetConfig{MaxToolCalls: 5},
			StepIDs: []string{"step-1"}, ManifestHash: "sha256:seedmanifest",
		},
		CreatedAtMs: now, UpdatedAtMs: now + 10, FinishedAtMs: now + 10,
	}
	if err := st.Update(func(tx *store.Tx) error {
		if err := store.PutJSON(tx.Bucket([]byte(store.BTasks)), task.TaskID, task); err != nil {
			return err
		}
		if err := store.PutJSON(tx.Bucket([]byte(store.BApprovals)), "apr-mig-1", map[string]any{
			"approval_id": "apr-mig-1", "task_id": "task-mig-1", "run_id": "run-1", "step_id": "step-1",
			"tool_name": "alerting.ack_ticket", "touchpoint_id": "tp-1", "args_digest": "sha256:digest",
			"idempotency_key": "idem-mig-1", "request_summary": "ack ticket", "risk": "REVERSIBLE_WRITE",
			"side_effect": "REVERSIBLE_WRITE", "rollback": "manual reopen", "requester": "alice", "dept_id": "it-ops",
			"status": "approved", "required_approvals": 1, "approvers": []string{"approver-one"},
			"actions":       []any{map[string]any{"approver": "approver-one", "decision": "approved", "at_ms": now}},
			"created_at_ms": now, "expires_at_ms": now + 60000, "decided_at_ms": now + 5,
			"policy_version": "trg-alert@v1", "trace_id": "trace-a2",
		}); err != nil {
			return err
		}
		if err := store.PutJSON(tx.Bucket([]byte(store.BUnknown)), "task-mig-1/run-1/step-2", map[string]any{
			"task_id": "task-mig-1", "run_id": "run-1", "step_id": "step-2", "tool_name": "alerting.close_ticket",
			"touchpoint_id": "tp-1", "idempotency_key": "idem-mig-2", "reason": "receipt_lost", "trace_id": "trace-a2",
			"created_at_ms": now, "status": "pending_manual_reconciliation",
		}); err != nil {
			return err
		}
		if err := store.PutJSON(tx.Bucket([]byte(store.BEstop)), "global", map[string]any{
			"scope": "global", "actor": "oncall", "reason": "migration seed", "engaged_at_ms": now,
		}); err != nil {
			return err
		}
		if err := store.PutJSON(tx.Bucket([]byte(store.BEstop)), "dept:it-ops", map[string]any{
			"scope": "dept", "target": "it-ops", "actor": "domain-owner", "reason": "dept drill", "engaged_at_ms": now + 1,
		}); err != nil {
			return err
		}
		if err := tx.Bucket([]byte(store.BKv)).Put([]byte("runtime:model_profile"), []byte("mock-deterministic-v1")); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatalf("seed task/approval/unknown/estop: %v", err)
	}
	receipt := &pb.Receipt{
		ReceiptId: "rcpt-mig-1", CommandId: "cmd-mig-1", TaskId: "task-mig-1", RunId: "run-1", StepId: "step-1",
		IdempotencyKey: "idem-mig-1", Decision: "allowed", Outcome: "succeeded", ArgsDigest: "sha256:digest",
		ResultDigest: "sha256:result", SideEffect: true, StartedAtMs: now, FinishedAtMs: now + 3,
		PolicyVersion: "pep.v1", TraceId: "trace-a2", TouchpointId: "tp-1", Kind: "command", ToolName: "alerting.ack_ticket",
	}
	rawReceipt, err := store.MarshalProto(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BReceipts)).Put([]byte("idem-mig-1"), rawReceipt)
	}); err != nil {
		t.Fatal(err)
	}
	au := audit.New(st)
	for i := 0; i < 4; i++ {
		if _, err := au.Append(audit.Record{
			EventType: audit.TypeCommand, DeptID: "it-ops", RequesterID: "alice",
			Principal: &audit.Principal{UserID: "alice", AgentID: "star-core"},
			TaskID:    "task-mig-1", RunID: "run-1", StepID: "step-1", TouchpointID: "tp-1",
			PolicyIDVersion: "trg-alert@v1", Decision: "dispatched", IdempotencyKey: "idem-mig-1",
			ArgsDigest: "sha256:digest", TraceID: "trace-a2", Detail: "migration audit record",
		}); err != nil {
			t.Fatalf("seed audit %d: %v", i, err)
		}
	}
}

func TestMS10MigrationPostgresIdempotentShadowRollback(t *testing.T) {
	dir := t.TempDir()
	boltPath := filepath.Join(dir, "core.db")
	st, err := store.Open(boltPath)
	if err != nil {
		t.Fatal(err)
	}
	seedMigrationState(t, st)
	if verify, err := audit.New(st).Verify(); err != nil || !verify.Valid || verify.Count != 4 {
		t.Fatalf("source audit invalid: %+v err=%v", verify, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	boltHash := ms10FileHash(t, boltPath)
	snapPath := filepath.Join(dir, "snapshot.db")
	if err := migrate.SnapshotFile(boltPath, snapPath); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	snapHash := ms10FileHash(t, snapPath)
	src, err := store.OpenReadOnly(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, pool := openMS10PGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rep, err := migrate.Migrate(ctx, src, dst)
	if err != nil || !rep.OK {
		t.Fatalf("first migration failed: err=%v report=%+v", err, rep)
	}
	if rep.SourceRows != rep.TargetRows || !rep.AuditSource || !rep.AuditTarget || !rep.AckedEqual || !rep.ConsumerEq || rep.AuditCount != 4 {
		t.Fatalf("migration report mismatch: %+v", rep)
	}
	if rep.Counts["events"] != 3 || rep.PGTables["events_log"] != 3 || rep.PGTables["source_cursors"] != 2 || rep.PGTables["consumer_cursors"] != 2 ||
		rep.PGTables["tasks"] != 1 || rep.PGTables["task_steps"] != 1 || rep.PGTables["approvals"] != 1 || rep.PGTables["receipts"] != 1 ||
		rep.PGTables["unknown_queue"] != 1 || rep.PGTables["estop_state"] != 2 || rep.PGTables["audit_log"] != 4 || rep.PGTables["manifests"] != 1 {
		t.Fatalf("typed table counts unexpected: %+v", rep.PGTables)
	}
	if dv, derr := audit.New(dst).Verify(); derr != nil || !dv.Valid {
		t.Fatalf("destination audit verify after migration: %+v err=%v", dv, derr)
	}
	var ackedBilling, ackedAlerting int64
	if err := pool.QueryRow(ctx, `SELECT acked_cursor FROM source_cursors WHERE source='alerting'`).Scan(&ackedAlerting); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT acked_cursor FROM source_cursors WHERE source='billing'`).Scan(&ackedBilling); err != nil {
		t.Fatal(err)
	}
	if ackedAlerting != 2 || ackedBilling != 1 {
		t.Fatalf("acked cursor projection wrong: alerting=%d billing=%d", ackedAlerting, ackedBilling)
	}
	rep2, err := migrate.Migrate(ctx, src, dst)
	if err != nil || !rep2.OK || rep2.TargetHash != rep.SourceHash || rep2.SourceHash != rep.SourceHash {
		t.Fatalf("second migration must be idempotent: err=%v rep=%+v", err, rep2)
	}
	if rep2.PGTables["events_log"] != 3 || rep2.PGTables["audit_log"] != 4 || rep2.PGTables["task_steps"] != 1 {
		t.Fatalf("idempotent migration duplicated rows: %+v", rep2.PGTables)
	}
	_, _, diffs, err := migrate.ShadowCompare(src, dst)
	if err != nil || len(diffs) != 0 {
		t.Fatalf("shadow compare should match after migration: diffs=%v err=%v", diffs, err)
	}
	if err := dst.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).Put([]byte("shadow:drift"), []byte("1"))
	}); err != nil {
		t.Fatal(err)
	}
	_, _, driftDiffs, err := migrate.ShadowCompare(src, dst)
	if err != nil || len(driftDiffs) == 0 {
		t.Fatalf("shadow compare must report drift: diffs=%v err=%v", driftDiffs, err)
	}
	rollbackTarget := filepath.Join(dir, "rollback", "core.db")
	sum, err := migrate.RollbackSnapshot(snapPath, rollbackTarget)
	if err != nil {
		t.Fatalf("rollback snapshot: %v", err)
	}
	if sum.Rows != rep.SourceRows || sum.BoltHash != rep.SourceHash {
		t.Fatalf("rollback snapshot differs from source: sum=%+v source=%s", sum, rep.SourceHash)
	}
	rb, err := store.OpenReadOnly(rollbackTarget)
	if err != nil {
		t.Fatalf("open rollback target: %v", err)
	}
	defer rb.Close()
	rv, err := audit.New(rb).Verify()
	if err != nil || !rv.Valid || rv.Count != 4 {
		t.Fatalf("rollback audit invalid: %+v err=%v", rv, err)
	}
	rbSnap, err := migrate.Dump(rb)
	if err != nil {
		t.Fatal(err)
	}
	if migrate.Summarize(rbSnap).BoltHash != rep.SourceHash {
		t.Fatalf("rollback data mismatch")
	}
	if ms10FileHash(t, boltPath) != boltHash {
		t.Fatalf("original bbolt file was modified by snapshot/migration")
	}
	if ms10FileHash(t, snapPath) != snapHash {
		t.Fatalf("bbolt snapshot was modified by migration")
	}
}
