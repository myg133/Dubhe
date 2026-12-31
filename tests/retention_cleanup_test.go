package tests

import (
	"encoding/binary"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/retention"
	"agentos/core/store"
	"agentos/shared/sign"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func copyTestTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copy tree %s -> %s: %v", src, dst, err)
	}
}

func be64Test(v uint64) string {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, v)
	return string(b)
}

func TestMS03RetentionCleanupCore(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Retention = config.RetentionConfig{
		EventRetentionDays: 1, TaskRetentionDays: 1, ApprovalRetentionDays: 1,
		ReceiptRetentionDays: 1, IdempotencyRetentionDays: 1, UnknownRetentionDays: 1,
		AuditHotRetentionDays: 1,
	}
	cfg.ApplyDefaults()
	st, err := store.Open(filepath.Join(cfg.DataDir, "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Now()
	old := now.Add(-48 * time.Hour)

	au := audit.New(st)
	au.SetClock(func() time.Time { return old })
	if _, err := au.Append(audit.Record{EventType: audit.TypeAdmin, Decision: "old_audit", Detail: "old"}); err != nil {
		t.Fatal(err)
	}
	au.SetClock(time.Now)
	if _, err := au.Append(audit.Record{EventType: audit.TypeAdmin, Decision: "fresh_audit", Detail: "fresh"}); err != nil {
		t.Fatal(err)
	}

	evOld := &pb.Event{
		EventId: "evt-old", TouchpointId: "tp-ret", Source: "src", SchemaId: "src.e", SchemaVersion: "1",
		Cursor: 1, DedupKey: "dk-old", Priority: pb.Event_NORMAL, Sensitivity: "S1",
		OccurredAtMs: old.UnixMilli(), Payload: []byte(`{"id":"old"}`), TraceId: "t-old", EntityId: "e1", EventType: "src.created",
	}
	evNew := &pb.Event{
		EventId: "evt-new", TouchpointId: "tp-ret", Source: "src", SchemaId: "src.e", SchemaVersion: "1",
		Cursor: 2, DedupKey: "dk-new", Priority: pb.Event_NORMAL, Sensitivity: "S1",
		OccurredAtMs: now.UnixMilli(), Payload: []byte(`{"id":"new"}`), TraceId: "t-new", EntityId: "e2", EventType: "src.created",
	}
	r1, err := st.AppendEvent(evOld.TouchpointId, evOld, old.UnixMilli(), 60000)
	if err != nil || r1.Duplicate {
		t.Fatalf("append old event: res=%+v err=%v", r1, err)
	}
	r2, err := st.AppendEvent(evNew.TouchpointId, evNew, now.UnixMilli(), 60000)
	if err != nil || r2.Duplicate {
		t.Fatalf("append new event: res=%+v err=%v", r2, err)
	}
	for _, name := range []string{"consumer_funnel", "consumer_situation", "consumer_audit", "consumer_replay"} {
		if err := st.SetConsumerCursor(name, r2.Record.Seq); err != nil {
			t.Fatal(err)
		}
	}

	oldReceipt := &pb.Receipt{ReceiptId: "rcpt-old", IdempotencyKey: "idem-old", TaskId: "task-old", Decision: "allowed", Outcome: "succeeded", FinishedAtMs: old.UnixMilli()}
	freshReceipt := &pb.Receipt{ReceiptId: "rcpt-fresh", IdempotencyKey: "idem-fresh", TaskId: "task-fresh", Decision: "allowed", Outcome: "succeeded", FinishedAtMs: now.UnixMilli()}
	oldRaw, _ := store.MarshalProto(oldReceipt)
	freshRaw, _ := store.MarshalProto(freshReceipt)
	if err := st.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BReceipts))
		if err := b.Put([]byte("idem-old"), oldRaw); err != nil {
			return err
		}
		return b.Put([]byte("idem-fresh"), freshRaw)
	}); err != nil {
		t.Fatal(err)
	}

	kp, _ := sign.GenerateKeyPair()
	gov := governance.New(cfg, kp, st, au, registry.New())
	req := &governance.ApprovalRequirement{ToolName: "alerting.ack_ticket", ArgsDigest: "sha256:a", IdempotencyKey: "idem-a", SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "old", Rollback: "revert"}
	gov.SetClock(func() time.Time { return old })
	apOld, err := gov.CreateApproval("task-clean", "run-1", "step-1", "tp-ret", "requester", "it-ops", "p@v1", "trace-clean", req)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := gov.DecideApproval(apOld.ApprovalID, "rejected", "approver-a", "old reject"); err != nil {
		t.Fatal(err)
	}
	apExp, err := gov.CreateApproval("task-clean", "run-1", "step-2", "tp-ret", "requester", "it-ops", "p@v1", "trace-clean", req)
	if err != nil {
		t.Fatal(err)
	}
	gov.SetClock(time.Now)
	apFresh, err := gov.CreateApproval("task-clean", "run-2", "step-1", "tp-ret", "requester", "it-ops", "p@v1", "trace-fresh", req)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := gov.DecideApproval(apFresh.ApprovalID, "rejected", "approver-a", "fresh reject"); err != nil {
		t.Fatal(err)
	}

	state := orchestration.NewStateStore(st)
	mkTask := func(id, status string, created, updated, finished int64) *orchestration.TaskState {
		return &orchestration.TaskState{
			TaskID: id, RunID: "run-1", WorkflowID: "wf-" + id, Status: status,
			TriggerID: "trg", PolicyVersion: "p@v1", DeptID: "it-ops", Requester: "requester",
			RequesterScope: []string{"alerting.read"}, MaxSensitivity: "S1", IntentSummary: "retention " + id,
			TraceID: "trace-" + id, Budget: cfg.Budgets.Default,
			ApprovalIDs: []string{}, ReceiptIDs: []string{}, Steps: []*orchestration.StepState{},
			CreatedAtMs: created, UpdatedAtMs: updated, FinishedAtMs: finished,
		}
	}
	if err := state.CreateTask(mkTask("task-old", orchestration.TaskSucceeded, old.UnixMilli(), old.UnixMilli(), old.UnixMilli())); err != nil {
		t.Fatal(err)
	}
	if err := state.CreateTask(mkTask("task-fresh", orchestration.TaskSucceeded, now.UnixMilli(), now.UnixMilli(), now.UnixMilli())); err != nil {
		t.Fatal(err)
	}
	if err := state.CreateTask(mkTask("task-running", orchestration.TaskRunning, old.UnixMilli(), old.UnixMilli(), 0)); err != nil {
		t.Fatal(err)
	}
	if err := state.PutUnknown(&orchestration.UnknownRecord{
		TaskID: "task-old", RunID: "run-1", StepID: "step-1", Status: "pending_manual_reconciliation",
		Reason: "old unknown", CreatedAtMs: old.UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}

	stats, err := retention.Cleanup(cfg, st, au, now.UnixMilli())
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if stats.EventsDeleted != 1 || stats.EventSrcDeleted != 1 {
		t.Fatalf("expected 1 old event and index deleted, got %+v", stats)
	}
	if stats.DedupDeleted != 1 {
		t.Fatalf("expected 1 expired dedup deleted, got %+v", stats)
	}
	if stats.ReceiptsDeleted != 1 {
		t.Fatalf("expected 1 old receipt deleted, got %+v", stats)
	}
	if stats.ApprovalsExpired < 1 || stats.ApprovalsDeleted < 2 {
		t.Fatalf("expected expired+deleted approvals, got %+v", stats)
	}
	if stats.TasksArchived != 1 || stats.UnknownArchived != 1 {
		t.Fatalf("expected 1 task and 1 unknown archived, got %+v", stats)
	}
	if stats.AuditArchived != 1 || stats.AuditColdSeq == 0 {
		t.Fatalf("expected 1 audit archived, got %+v", stats)
	}

	if _, ok, _ := state.GetTask("task-old"); ok {
		t.Fatal("archived task-old still present")
	}
	if _, ok, _ := state.GetTask("task-fresh"); !ok {
		t.Fatal("fresh task removed")
	}
	if _, ok, _ := state.GetTask("task-running"); !ok {
		t.Fatal("running old task removed")
	}
	if _, ok, _ := gov.GetApproval(apOld.ApprovalID); ok {
		t.Fatal("expired-rejected approval still present")
	}
	if _, ok, _ := gov.GetApproval(apExp.ApprovalID); ok {
		t.Fatal("expired pending approval still present")
	}
	if _, ok, _ := gov.GetApproval(apFresh.ApprovalID); !ok {
		t.Fatal("fresh approval removed")
	}
	unk, ok, err := state.GetUnknown("task-old", "run-1", "step-1")
	if err != nil || ok || unk != nil {
		t.Fatalf("unknown record should be archived: ok=%v rec=%+v err=%v", ok, unk, err)
	}
	var archivedTask, archivedUnknown bool
	_ = st.View(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BArchive))
		archivedTask = b.Get([]byte("task:task-old")) != nil
		archivedUnknown = b.Get([]byte("unknown:task-old/run-1/step-1")) != nil
		return nil
	})
	if !archivedTask || !archivedUnknown {
		t.Fatalf("archive summaries missing task=%v unknown=%v", archivedTask, archivedUnknown)
	}

	eventsLeft, err := st.ReadEventsAfter(0, 10)
	if err != nil || len(eventsLeft) != 1 || eventsLeft[0].Seq != r2.Record.Seq {
		t.Fatalf("expected only fresh event seq=%d, got %+v err=%v", r2.Record.Seq, eventsLeft, err)
	}
	if rec, err := st.LookupBySourceCursor("tp-ret", "src", 1); err == nil && rec != nil {
		t.Fatal("old event_src index still present")
	}
	if rec, err := st.LookupBySourceCursor("tp-ret", "src", 2); err != nil || rec == nil || rec.Seq != r2.Record.Seq {
		t.Fatalf("fresh event_src index missing: err=%v rec=%+v", err, rec)
	}
	acked, _ := st.AckedCursors("tp-ret")
	if acked["src"] != 2 {
		t.Fatalf("acked cursor changed by cleanup: %v", acked)
	}
	if cur, _ := st.GetConsumerCursor("consumer_funnel"); cur != r2.Record.Seq {
		t.Fatalf("consumer cursor changed: %d", cur)
	}
	if seq, _ := st.LastEventSeq(); seq != r2.Record.Seq {
		t.Fatalf("last event seq changed: %d", seq)
	}
	dup, err := st.AppendEvent(evNew.TouchpointId, evNew, now.UnixMilli(), 60000)
	if err != nil || !dup.Duplicate || dup.DupReason != "cursor" {
		t.Fatalf("cursor dedup window broken after cleanup: %+v err=%v", dup, err)
	}
	ev3 := &pb.Event{
		EventId: "evt-3", TouchpointId: evNew.TouchpointId, Source: evNew.Source,
		SchemaId: evNew.SchemaId, SchemaVersion: evNew.SchemaVersion,
		Cursor: 3, DedupKey: "dk-3", Priority: evNew.Priority, Sensitivity: evNew.Sensitivity,
		OccurredAtMs: now.UnixMilli(), Payload: evNew.Payload, TraceId: "t-3", EntityId: "e3", EventType: "src.created",
	}
	r3, err := st.AppendEvent(ev3.TouchpointId, ev3, now.UnixMilli(), 60000)
	if err != nil || r3.Duplicate {
		t.Fatalf("resume after cleanup failed: %+v err=%v", r3, err)
	}
	if acked, _ := st.AckedCursors("tp-ret"); acked["src"] != 3 {
		t.Fatalf("acked cursor did not advance after resume: %v", acked)
	}

	verify, err := au.Verify()
	if err != nil || !verify.Valid {
		t.Fatalf("audit chain invalid after cleanup: %+v err=%v", verify, err)
	}
	recs, _ := au.List(0)
	oldMarkedCold := false
	freshCold := false
	for _, r := range recs {
		if r.Decision == "old_audit" && r.Archived {
			oldMarkedCold = true
		}
		if r.Decision == "fresh_audit" && r.Archived {
			freshCold = true
		}
	}
	if !oldMarkedCold || freshCold {
		t.Fatalf("audit archive markers wrong oldCold=%v freshCold=%v", oldMarkedCold, freshCold)
	}

	stats2, err := retention.Cleanup(cfg, st, au, now.UnixMilli())
	if err != nil {
		t.Fatalf("second cleanup: %v", err)
	}
	if stats2.EventsDeleted != 0 || stats2.EventSrcDeleted != 0 || stats2.DedupDeleted != 0 ||
		stats2.ReceiptsDeleted != 0 || stats2.ApprovalsDeleted != 0 || stats2.TasksArchived != 0 ||
		stats2.UnknownArchived != 0 || stats2.AuditArchived != 0 {
		t.Fatalf("cleanup not idempotent: %+v", stats2)
	}
	verify2, _ := au.Verify()
	if !verify2.Valid {
		t.Fatalf("audit chain invalid after second cleanup: %+v", verify2)
	}
}

func TestMS03TouchpointRetention(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "skills-src")
	copyTestTree(t, filepath.Join("..", "demo", "skills", "alert-triage", "0.9.0"), filepath.Join(src, "alert-triage", "0.9.0"))
	copyTestTree(t, filepath.Join("..", "demo", "skills", "alert-triage", "1.0.0"), filepath.Join(src, "alert-triage", "1.0.0"))
	cfg := &touchpoint.Config{
		TouchpointID: "tp-ret", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:1", DataDir: filepath.Join(dir, "data"),
		MCPServerURL: "http://127.0.0.1:1/mcp",
		Sources:      []touchpoint.SourceConfig{{Source: "src", Kind: "alert-poll", URL: "http://127.0.0.1:1"}},
		Skills: touchpoint.SkillConfig{
			SourceDir: src, StoreDir: filepath.Join(dir, "data", "skills"),
			Current: map[string]string{"alert-triage": "1.0.0"},
		},
		Retention: touchpoint.RetentionConfig{
			IdempotencyRetentionDays: 1, ReceiptRetentionDays: 1, EventRetentionDays: 1,
			SkillHistoryRetentionDays: 1,
		},
		Transport: touchpoint.TransportConfig{Mode: "dev_plaintext"},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	tp, err := touchpoint.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	st := tp.Store()
	now := time.Now()
	old := now.Add(-48 * time.Hour)
	mkEv := func(id string, cursor int64, ts time.Time, prio pb.Event_Priority) *pb.Event {
		return &pb.Event{
			EventId: id, TouchpointId: "tp-ret", Source: "src", SchemaId: "src.e", SchemaVersion: "1",
			Cursor: cursor, DedupKey: id, Priority: prio, Sensitivity: "S1",
			OccurredAtMs: ts.UnixMilli(), Payload: []byte(`{"id":"` + id + `"}`), TraceId: "t-" + id,
			EntityId: id, EventType: "src.created",
		}
	}
	if _, _, err := st.AppendEvent("src", func(cursor int64) (*pb.Event, error) {
		return mkEv("old", cursor, old, pb.Event_NORMAL), nil
	}, 1000, 100); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AppendEvent("src", func(cursor int64) (*pb.Event, error) {
		return mkEv("fresh", cursor, now, pb.Event_NORMAL), nil
	}, 1000, 100); err != nil {
		t.Fatal(err)
	}
	if err := st.PutKV("acked:src", be64Test(1)); err != nil {
		t.Fatal(err)
	}
	mkReceiptRaw := func(id string, ts time.Time) []byte {
		raw, err := store.MarshalProto(&pb.Receipt{ReceiptId: id, IdempotencyKey: "idem-" + id, TaskId: "task-1", Decision: "allowed", Outcome: "succeeded", FinishedAtMs: ts.UnixMilli()})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if err := st.SaveIdem("idem-old", &touchpoint.IdemRecord{
		ArgsDigest: "sha256:old", Outcome: "succeeded", ReceiptID: "rcpt-old",
		ReceiptJSON: mkReceiptRaw("rcpt-old", old), CreatedAtMs: old.UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveIdem("idem-fresh", &touchpoint.IdemRecord{
		ArgsDigest: "sha256:fresh", Outcome: "succeeded", ReceiptID: "rcpt-fresh",
		ReceiptJSON: mkReceiptRaw("rcpt-fresh", now), CreatedAtMs: now.UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	oldSkillDir := filepath.Join(cfg.Skills.StoreDir, "alert-triage", "0.9.0")
	if err := os.Chtimes(oldSkillDir, old, old); err != nil {
		t.Fatal(err)
	}
	summary, err := tp.Cleanup(now)
	if err != nil {
		t.Fatalf("touchpoint cleanup: %v", err)
	}
	if summary.Store.UnackedPruned != 1 {
		t.Fatalf("expected 1 unacked pruned, got %+v", summary)
	}
	if summary.Store.EventLogPruned != 1 {
		t.Fatalf("expected 1 event log entry pruned, got %+v", summary)
	}
	if summary.Store.IdemPruned != 1 || summary.Store.ReceiptsPruned != 1 {
		t.Fatalf("expected 1 idem and 1 receipt pruned, got %+v", summary)
	}
	if len(summary.SkillVersionsPruned) != 1 || summary.SkillVersionsPruned[0] != "alert-triage@0.9.0" {
		t.Fatalf("expected alert-triage@0.9.0 pruned, got %v", summary.SkillVersionsPruned)
	}
	if _, ok, _ := st.GetIdem("idem-old"); ok {
		t.Fatal("old idem still present")
	}
	if _, ok, _ := st.GetIdem("idem-fresh"); !ok {
		t.Fatal("fresh idem removed")
	}
	left, err := st.EventLogRange("src", 1, 2)
	if err != nil || len(left) != 1 || left[0].EventId != "fresh" {
		t.Fatalf("expected only fresh event log entry, got %+v err=%v", left, err)
	}
	if _, err := os.Stat(oldSkillDir); !os.IsNotExist(err) {
		t.Fatalf("expired skill version dir still exists: %v", err)
	}
	vers := tp.Skills().Versions("alert-triage")
	if len(vers) != 1 || vers[0] != "1.0.0" {
		t.Fatalf("skill versions after prune: %v", vers)
	}
	summary2, err := tp.Cleanup(now)
	if err != nil {
		t.Fatal(err)
	}
	if summary2.Store.UnackedPruned != 0 || summary2.Store.EventLogPruned != 0 ||
		summary2.Store.IdemPruned != 0 || summary2.Store.ReceiptsPruned != 0 || len(summary2.SkillVersionsPruned) != 0 {
		t.Fatalf("touchpoint cleanup not idempotent: %+v", summary2)
	}
}

func TestMS03OverflowEvictedEventReplayable(t *testing.T) {
	st, err := touchpoint.OpenStore(filepath.Join(t.TempDir(), "tp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	mk := func(id string, cursor int64, prio pb.Event_Priority) *pb.Event {
		return &pb.Event{
			EventId: id, TouchpointId: "tp", Source: "src", SchemaId: "src.e", SchemaVersion: "1",
			Cursor: cursor, DedupKey: id, Priority: prio, Sensitivity: "S1",
			OccurredAtMs: time.Now().UnixMilli(), Payload: []byte(`{"id":"` + id + `"}`),
			TraceId: "t-" + id, EntityId: id, EventType: "src.created",
		}
	}
	if _, _, err := st.AppendEvent("src", func(cursor int64) (*pb.Event, error) {
		return mk("low", cursor, pb.Event_NORMAL), nil
	}, 100, 1); err != nil {
		t.Fatal(err)
	}
	_, info, err := st.AppendEvent("src", func(cursor int64) (*pb.Event, error) {
		return mk("high", cursor, pb.Event_CRITICAL), nil
	}, 100, 1)
	if err != nil {
		t.Fatal(err)
	}
	if info.Dropped != 1 {
		t.Fatalf("expected low priority event evicted from unacked queue, got %+v", info)
	}
	unacked, err := st.UnackedEvents()
	if err != nil || len(unacked) != 1 || unacked[0].EventId != "high" {
		t.Fatalf("unacked queue after overflow: %+v err=%v", unacked, err)
	}
	logged, err := st.EventLogRange("src", 1, 2)
	if err != nil || len(logged) != 2 {
		t.Fatalf("evicted low priority event should remain in event_log for replay, got %d err=%v", len(logged), err)
	}
	if logged[0].EventId != "low" || logged[1].EventId != "high" {
		t.Fatalf("event_log entries: %s, %s", logged[0].EventId, logged[1].EventId)
	}
}

func TestR17RetentionDryRunAndCleanup(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Retention = config.RetentionConfig{
		EventRetentionDays: 1, TaskRetentionDays: 1, ApprovalRetentionDays: 1,
		ReceiptRetentionDays: 1, IdempotencyRetentionDays: 1, UnknownRetentionDays: 1,
		AuditHotRetentionDays: 1,
	}
	cfg.ApplyDefaults()
	st, err := store.Open(filepath.Join(cfg.DataDir, "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Now()
	old := now.Add(-48 * time.Hour)
	au := audit.New(st)
	au.SetClock(func() time.Time { return old })
	if _, err := au.Append(audit.Record{EventType: audit.TypeAdmin, Decision: "old_audit", Detail: "old"}); err != nil {
		t.Fatal(err)
	}
	au.SetClock(time.Now)
	if _, err := au.Append(audit.Record{EventType: audit.TypeAdmin, Decision: "fresh_audit", Detail: "fresh"}); err != nil {
		t.Fatal(err)
	}
	evOld := &pb.Event{
		EventId: "evt-r17-old", TouchpointId: "tp-r17", Source: "src-r17", SchemaId: "src.e", SchemaVersion: "1",
		Cursor: 1, DedupKey: "dk-r17-old", Priority: pb.Event_NORMAL, Sensitivity: "S1",
		OccurredAtMs: old.UnixMilli(), Payload: []byte(`{"id":"old"}`), TraceId: "t1", EntityId: "e1", EventType: "src.created",
	}
	r1, err := st.AppendEvent(evOld.TouchpointId, evOld, old.UnixMilli(), 60000)
	if err != nil || r1.Duplicate {
		t.Fatalf("append old event: %+v %v", r1, err)
	}
	if err := st.SetConsumerCursor("consumer_funnel", r1.Record.Seq); err != nil {
		t.Fatal(err)
	}
	oldReceipt := &pb.Receipt{ReceiptId: "rcpt-r17-old", IdempotencyKey: "idem-r17-old", TaskId: "task-r17-old", Decision: "allowed", Outcome: "succeeded", FinishedAtMs: old.UnixMilli()}
	rawReceipt, _ := store.MarshalProto(oldReceipt)
	kp, _ := sign.GenerateKeyPair()
	gov := governance.New(cfg, kp, st, au, registry.New())
	req := &governance.ApprovalRequirement{ToolName: "svc.write_item", ArgsDigest: "sha256:a", IdempotencyKey: "idem-r17-apr", SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "old", Rollback: "revert"}
	gov.SetClock(func() time.Time { return old })
	apOld, err := gov.CreateApproval("task-r17-clean", "run-1", "step-1", "tp-r17", "requester", "it-ops", "p@v1", "trace-clean", req)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := gov.DecideApproval(apOld.ApprovalID, "rejected", "approver-a", "old reject"); err != nil {
		t.Fatal(err)
	}
	state := orchestration.NewStateStore(st)
	oldTask := &orchestration.TaskState{
		TaskID: "task-r17-old", RunID: "run-1", WorkflowID: "wf-r17-old", Status: orchestration.TaskSucceeded,
		TriggerID: "trg", PolicyVersion: "p@v1", DeptID: "it-ops", Requester: "requester",
		RequesterScope: []string{"svc.read"}, MaxSensitivity: "S1", IntentSummary: "retention old",
		TraceID: "trace-r17-old", Budget: cfg.Budgets.Default,
		ApprovalIDs: []string{}, ReceiptIDs: []string{}, Steps: []*orchestration.StepState{},
		CreatedAtMs: old.UnixMilli(), UpdatedAtMs: old.UnixMilli(), FinishedAtMs: old.UnixMilli(),
	}
	if err := state.CreateTask(oldTask); err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BReceipts)).Put([]byte("idem-r17-old"), rawReceipt)
	}); err != nil {
		t.Fatal(err)
	}
	auditBefore, _ := au.List(0)
	dry, err := retention.CleanupWithOptions(cfg, st, au, now.UnixMilli(), true)
	if err != nil {
		t.Fatal(err)
	}
	if !dry.DryRun || dry.EventsDeleted != 1 || dry.EventSrcDeleted != 1 || dry.ReceiptsDeleted != 1 ||
		dry.ApprovalsDeleted != 1 || dry.TasksArchived != 1 || dry.AuditArchived != 1 {
		t.Fatalf("dry-run stats unexpected: %+v", dry)
	}
	if _, ok, _ := state.GetTask("task-r17-old"); !ok {
		t.Fatalf("dry-run must not delete task")
	}
	if _, ok, _ := gov.GetApproval(apOld.ApprovalID); !ok {
		t.Fatalf("dry-run must not delete approval")
	}
	if rec, _ := st.LookupBySourceCursor("tp-r17", "src-r17", 1); rec == nil {
		t.Fatalf("dry-run must not delete event")
	}
	if _, ok, _ := state.GetUnknown("task-r17-old", "run-1", "step-1"); ok {
		t.Fatalf("no unknown expected")
	}
	auditAfterDry, _ := au.List(0)
	if len(auditAfterDry) != len(auditBefore) {
		t.Fatalf("dry-run must not append audit: before=%d after=%d", len(auditBefore), len(auditAfterDry))
	}
	var coldBefore uint64
	_ = st.View(func(tx *store.Tx) error {
		coldBefore = store.DecodeBE64(tx.Bucket([]byte(store.BAuditMeta)).Get([]byte("cold_before_seq")))
		return nil
	})
	if coldBefore != 0 {
		t.Fatalf("dry-run must not move audit cold cursor: %d", coldBefore)
	}
	real, err := retention.CleanupWithOptions(cfg, st, au, now.UnixMilli(), false)
	if err != nil {
		t.Fatal(err)
	}
	if real.DryRun || real.EventsDeleted != 1 || real.EventSrcDeleted != 1 || real.ReceiptsDeleted != 1 ||
		real.ApprovalsDeleted != 1 || real.TasksArchived != 1 || real.AuditArchived != 1 || real.AuditColdSeq == 0 {
		t.Fatalf("real cleanup stats unexpected: %+v", real)
	}
	if _, ok, _ := state.GetTask("task-r17-old"); ok {
		t.Fatalf("real cleanup must archive old task")
	}
	if _, ok, _ := gov.GetApproval(apOld.ApprovalID); ok {
		t.Fatalf("real cleanup must delete old approval")
	}
	auditAfterReal, _ := au.List(0)
	retentionAudits := 0
	for _, rec := range auditAfterReal {
		if rec.Decision == "retention_cleanup" {
			retentionAudits++
		}
	}
	if retentionAudits != 1 {
		t.Fatalf("real cleanup audit records=%d want 1", retentionAudits)
	}
	if verify, verr := au.Verify(); verr != nil || !verify.Valid {
		t.Fatalf("audit chain invalid after retention cleanup: %+v err=%v", verify, verr)
	}
}

func TestR17RetentionCleanupEndpointDryRun(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Retention.CleanupIntervalMs = 3600000
	cfg.ApplyDefaults()
	a, err := app.New(cfg, app.Options{TemporalDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Stop)
	dryResp, dryCode := postControlJSON(t, a.ControlAddr(), "/api/admin/retention/cleanup", map[string]any{"dry_run": true})
	if dryCode != http.StatusOK || dryResp["ok"] != true || dryResp["dry_run"] != true {
		t.Fatalf("cleanup dry-run endpoint failed: code=%d resp=%v", dryCode, dryResp)
	}
	stats, _ := dryResp["stats"].(map[string]any)
	if stats["dry_run"] != true {
		t.Fatalf("cleanup dry-run stats missing dry_run: %v", stats)
	}
	realResp, realCode := postControlJSON(t, a.ControlAddr(), "/api/admin/retention/cleanup", map[string]any{})
	if realCode != http.StatusOK || realResp["ok"] != true || realResp["dry_run"] != false {
		t.Fatalf("cleanup real endpoint failed: code=%d resp=%v", realCode, realResp)
	}
	statsReq := map[string]any{}
	req, _ := http.NewRequest(http.MethodGet, "http://"+a.ControlAddr()+"/api/admin/storage/stats", nil)
	req.Header.Set("X-Admin-Token", os.Getenv("AGENTOS_TEST_ADMIN_TOKEN"))
	httpResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		t.Fatalf("storage stats status=%d", httpResp.StatusCode)
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&statsReq); err != nil {
		t.Fatal(err)
	}
	if statsReq["audit_chain"] == nil || statsReq["buckets"] == nil || statsReq["db_bytes"] == nil {
		t.Fatalf("storage stats incomplete: %v", statsReq)
	}
	audits, _ := a.Audit.List(0)
	cleanupAudits := 0
	for _, rec := range audits {
		if rec.Decision == "retention_cleanup" {
			cleanupAudits++
		}
	}
	if cleanupAudits != 1 {
		t.Fatalf("dry-run must not audit and real run must audit once: count=%d", cleanupAudits)
	}
}
