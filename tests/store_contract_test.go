package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"agentos/core/audit"
	"agentos/core/store"
	pgstore "agentos/core/store/postgres"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func ms10PGDSN() string {
	if dsn := os.Getenv("AGENTOS_TEST_POSTGRES_DSN"); dsn != "" {
		return dsn
	}
	return "postgres://postgres@127.0.0.1:5432/agentos_test?sslmode=disable"
}

func ms10DSNLabel(dsn string) string {
	cfg, err := pgconn.ParseConfig(dsn)
	if err != nil {
		return "postgres"
	}
	return fmt.Sprintf("%s:%d/%s", cfg.Host, cfg.Port, cfg.Database)
}

func openMS10PGStore(t *testing.T) (*store.Store, *pgxpool.Pool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dsn := ms10PGDSN()
	admin, err := pgxpool.New(ctx, dsn)
	if err == nil {
		err = admin.Ping(ctx)
	}
	if err != nil {
		if admin != nil {
			admin.Close()
		}
		t.Skipf("postgres unavailable at %s: %v", ms10DSNLabel(dsn), err)
	}
	if _, err := admin.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		admin.Close()
		t.Fatalf("reset postgres schema: %v", err)
	}
	admin.Close()
	st, err := pgstore.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	pool := st.Backend().(*pgstore.Backend).Pool()
	return st, pool
}

func openMS10BoltStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func runStoreContract(t *testing.T, st *store.Store, isPG bool, pool *pgxpool.Pool, nowMs int64) {
	t.Helper()
	base := &pb.Event{
		EventId: "evt-1", Source: "alerting", Cursor: 1, EventType: "alert.raised",
		TouchpointId: "tp-1", DedupKey: "dedup-a", Sensitivity: "S1", TraceId: "0123456789abcdef0123456789abcdef",
	}
	res, err := st.AppendEvent("tp-1", base, nowMs, 60_000)
	if err != nil || res.Duplicate || res.Record == nil || res.Record.Seq != 1 {
		t.Fatalf("append first event: res=%+v err=%v", res, err)
	}
	dup, err := st.AppendEvent("tp-1", base, nowMs+1, 60_000)
	if err != nil || !dup.Duplicate || dup.DupReason != "cursor" || dup.ExistingSeq != 1 {
		t.Fatalf("duplicate cursor should be rejected: res=%+v err=%v", dup, err)
	}
	second := &pb.Event{EventId: "evt-2", Source: "alerting", Cursor: 2, EventType: "alert.raised", TouchpointId: "tp-1", DedupKey: "dedup-a", Sensitivity: "S1"}
	dedup, err := st.AppendEvent("tp-1", second, nowMs+2, 60_000)
	if err != nil || !dedup.Duplicate || dedup.DupReason != "dedup_key" {
		t.Fatalf("duplicate dedup key should be rejected: res=%+v err=%v", dedup, err)
	}
	third := &pb.Event{EventId: "evt-3", Source: "alerting", Cursor: 3, EventType: "alert.raised", TouchpointId: "tp-1", DedupKey: "dedup-b", Sensitivity: "S1"}
	appended, err := st.AppendEvent("tp-1", third, nowMs+3, 60_000)
	if err != nil || appended.Duplicate || appended.Record.Seq != 2 {
		t.Fatalf("append third event: res=%+v err=%v", appended, err)
	}
	last, err := st.LastEventSeq()
	if err != nil || last != 2 {
		t.Fatalf("last event seq=%d err=%v", last, err)
	}
	acked, err := st.AckedCursors("tp-1")
	if err != nil || acked["alerting"] != 3 {
		t.Fatalf("acked cursors=%v err=%v", acked, err)
	}
	recs, err := st.ReadEventsAfter(0, 10)
	if err != nil || len(recs) != 2 || recs[0].Seq != 1 || recs[1].Seq != 2 {
		t.Fatalf("read events after: len=%d err=%v", len(recs), err)
	}
	found, err := st.LookupBySourceCursor("tp-1", "alerting", 3)
	if err != nil || found == nil || found.Seq != 2 {
		t.Fatalf("lookup by source cursor: %+v err=%v", found, err)
	}
	if err := st.SetConsumerCursor("consumer_funnel", 2); err != nil {
		t.Fatal(err)
	}
	cur, err := st.GetConsumerCursor("consumer_funnel")
	if err != nil || cur != 2 {
		t.Fatalf("consumer cursor=%d err=%v", cur, err)
	}
	allCur, err := st.AllConsumerCursors()
	if err != nil || allCur["consumer_funnel"] != 2 {
		t.Fatalf("all consumer cursors=%v err=%v", allCur, err)
	}
	task := map[string]any{
		"task_id": "task-c1", "run_id": "run-1", "status": "running", "trigger_id": "trg-1",
		"policy_version": "p@v1", "dept_id": "it-ops", "requester": "alice", "intent_summary": "handle c1",
		"created_at_ms": nowMs, "updated_at_ms": nowMs,
		"budget":       map[string]any{"max_tool_calls": 5},
		"steps":        []any{map[string]any{"step_id": "step-1", "tool_name": "alerting.get_ticket", "status": "pending", "params": map[string]any{"ticket_id": "T-1"}}},
		"approval_ids": []string{"apr-1"}, "receipt_ids": []string{},
	}
	if err := st.Update(func(tx *store.Tx) error {
		if err := store.PutJSON(tx.Bucket([]byte(store.BTasks)), "task-c1", task); err != nil {
			return err
		}
		if err := store.PutJSON(tx.Bucket([]byte(store.BApprovals)), "apr-1", map[string]any{
			"approval_id": "apr-1", "task_id": "task-c1", "run_id": "run-1", "step_id": "step-1",
			"tool_name": "alerting.ack_ticket", "status": "pending", "required_approvals": 1,
			"approvers": []string{}, "actions": []any{}, "created_at_ms": nowMs, "expires_at_ms": nowMs + 60000,
		}); err != nil {
			return err
		}
		if err := store.PutJSON(tx.Bucket([]byte(store.BUnknown)), "task-c1/run-1/step-1", map[string]any{
			"task_id": "task-c1", "run_id": "run-1", "step_id": "step-1", "tool_name": "alerting.ack_ticket",
			"status": "pending_manual_reconciliation", "created_at_ms": nowMs,
		}); err != nil {
			return err
		}
		if err := store.PutJSON(tx.Bucket([]byte(store.BEstop)), "global", map[string]any{
			"scope": "global", "actor": "oncall", "reason": "drill", "engaged_at_ms": nowMs,
		}); err != nil {
			return err
		}
		if err := store.PutJSON(tx.Bucket([]byte(store.BReceipts)), "idem-c1", map[string]any{
			"receipt_id": "rcpt-c1", "command_id": "cmd-1", "task_id": "task-c1", "run_id": "run-1",
			"step_id": "step-1", "idempotency_key": "idem-c1", "decision": "allowed", "outcome": "succeeded",
			"side_effect": true,
		}); err != nil {
			return err
		}
		return tx.Bucket([]byte(store.BKv)).Put([]byte("runtime:model_profile"), []byte("mock-deterministic-v1"))
	}); err != nil {
		t.Fatalf("write core entities: %v", err)
	}
	var gotTask map[string]any
	if err := st.View(func(tx *store.Tx) error {
		found, err := store.GetJSON(tx.Bucket([]byte(store.BTasks)), "task-c1", &gotTask)
		if err != nil {
			return err
		}
		if !found {
			t.Fatalf("task not found after write")
		}
		return nil
	}); err != nil {
		t.Fatalf("read task: %v", err)
	}
	if gotTask["status"] != "running" {
		t.Fatalf("task status mismatch: %v", gotTask["status"])
	}
	au := audit.New(st)
	for i := 0; i < 3; i++ {
		if _, err := au.Append(audit.Record{
			EventType: audit.TypeCommand, TaskID: "task-c1", Principal: &audit.Principal{UserID: "alice", AgentID: "star-core"},
			Decision: "dispatched", Detail: "contract", TraceID: "0123456789abcdef0123456789abcdef",
		}); err != nil {
			t.Fatalf("append audit %d: %v", i, err)
		}
	}
	verify, err := au.Verify()
	if err != nil || !verify.Valid || verify.Count != 3 {
		t.Fatalf("audit verify: %+v err=%v", verify, err)
	}
	if isPG {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		checks := []struct {
			name string
			sql  string
			want int
		}{
			{"events_log", `SELECT count(*) FROM events_log`, 2},
			{"source_cursors", `SELECT count(*) FROM source_cursors WHERE source='alerting' AND acked_cursor=3`, 1},
			{"dedup_keys", `SELECT count(*) FROM dedup_keys`, 2},
			{"consumer_cursors", `SELECT count(*) FROM consumer_cursors WHERE consumer_name='consumer_funnel' AND cursor_seq=2`, 1},
			{"tasks", `SELECT count(*) FROM tasks WHERE task_id='task-c1' AND status='running'`, 1},
			{"task_steps", `SELECT count(*) FROM task_steps WHERE task_id='task-c1' AND tool_name='alerting.get_ticket'`, 1},
			{"approvals", `SELECT count(*) FROM approvals WHERE approval_id='apr-1' AND status='pending'`, 1},
			{"receipts", `SELECT count(*) FROM receipts WHERE receipt_id='rcpt-c1' AND idempotency_key='idem-c1'`, 1},
			{"unknown_queue", `SELECT count(*) FROM unknown_queue WHERE task_id='task-c1'`, 1},
			{"audit_log", `SELECT count(*) FROM audit_log`, 3},
			{"estop_state", `SELECT count(*) FROM estop_state WHERE scope_key='global'`, 1},
		}
		for _, c := range checks {
			var n int
			if err := pool.QueryRow(ctx, c.sql).Scan(&n); err != nil {
				t.Fatalf("query %s: %v", c.name, err)
			}
			if n != c.want {
				t.Fatalf("table %s count=%d want %d", c.name, n, c.want)
			}
		}
		var rawJSON []byte
		if err := pool.QueryRow(ctx, `SELECT budget FROM tasks WHERE task_id='task-c1'`).Scan(&rawJSON); err != nil {
			t.Fatalf("query task jsonb: %v", err)
		}
		var budget map[string]any
		if err := json.Unmarshal(rawJSON, &budget); err != nil || budget["max_tool_calls"] != float64(5) {
			t.Fatalf("task budget projection mismatch: raw=%s err=%v", string(rawJSON), err)
		}
	}
}

func runTxBoundaryAndLeaseContract(t *testing.T, st *store.Store, isPG bool, pool *pgxpool.Pool) {
	t.Helper()
	err := st.Update(func(tx *store.Tx) error {
		if err := tx.Bucket([]byte(store.BKv)).Put([]byte("rollback-key"), []byte("changed")); err != nil {
			return err
		}
		return os.ErrInvalid
	})
	if err == nil {
		t.Fatalf("expected transaction error")
	}
	_ = st.View(func(tx *store.Tx) error {
		if v := tx.Bucket([]byte(store.BKv)).Get([]byte("rollback-key")); v != nil {
			t.Fatalf("rolled back key persisted: %q", string(v))
		}
		return nil
	})
	const workers = 12
	start := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	hosts := map[string]int{}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			claimed := false
			err := st.Update(func(tx *store.Tx) error {
				b := tx.Bucket([]byte(store.BKv))
				if b.Get([]byte("claim:job-1")) != nil {
					return nil
				}
				if err := b.Put([]byte("claim:job-1"), []byte("owner")); err != nil {
					return err
				}
				claimed = true
				return nil
			})
			if err != nil {
				t.Errorf("claim update: %v", err)
				return
			}
			if claimed {
				mu.Lock()
				winners++
				hosts[time.Now().String()]++
				mu.Unlock()
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if winners != 1 {
		t.Fatalf("same-key concurrent reservation winners=%d want 1", winners)
	}
	if !isPG {
		return
	}
	const liveTTL = 5 * time.Minute
	ok1, err := st.AcquireConsumerLease("consumer_funnel", "inst-a", liveTTL)
	if err != nil || !ok1 {
		t.Fatalf("first lease acquire: ok=%v err=%v", ok1, err)
	}
	ok2, err := st.AcquireConsumerLease("consumer_funnel", "inst-b", liveTTL)
	if err != nil || ok2 {
		t.Fatalf("second owner must not acquire live lease: ok=%v err=%v", ok2, err)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE consumer_leases SET expires_at = floor(extract(epoch from clock_timestamp())*1000)::bigint - 1 WHERE name = $1`, "consumer_funnel"); err != nil {
		t.Fatalf("force lease expiry: %v", err)
	}
	ok3, err := st.AcquireConsumerLease("consumer_funnel", "inst-b", liveTTL)
	if err != nil || !ok3 {
		t.Fatalf("lease takeover after expiry: ok=%v err=%v", ok3, err)
	}
	if err := st.ReleaseConsumerLease("consumer_funnel", "inst-a"); err != nil {
		t.Fatalf("stale release: %v", err)
	}
	ok4, err := st.AcquireConsumerLease("consumer_funnel", "inst-a", liveTTL)
	if err != nil || ok4 {
		t.Fatalf("stale owner release must not drop new lease: ok=%v err=%v", ok4, err)
	}
}

func TestMS10RepositoryContractBboltAndPostgres(t *testing.T) {
	t.Run("bbolt", func(t *testing.T) {
		st := openMS10BoltStore(t)
		runStoreContract(t, st, false, nil, time.Now().UnixMilli())
		runTxBoundaryAndLeaseContract(t, st, false, nil)
	})
	t.Run("postgres", func(t *testing.T) {
		st, pool := openMS10PGStore(t)
		runStoreContract(t, st, true, pool, time.Now().UnixMilli())
		runTxBoundaryAndLeaseContract(t, st, true, pool)
	})
}
