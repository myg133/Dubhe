package tests

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/migrate"
	"agentos/core/retention"
	"agentos/core/store"
	pgstore "agentos/core/store/postgres"
	"agentos/shared/sign"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func eventScopeSeqKey(seq uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, seq)
	return b
}

func eventScopeEvent(tpID, source string, cursor int64, eventID, dedupKey string) *pb.Event {
	return &pb.Event{
		EventId: eventID, TouchpointId: tpID, Source: source, SchemaId: source + ".event",
		SchemaVersion: "1", Cursor: cursor, DedupKey: dedupKey, Priority: pb.Event_NORMAL,
		Sensitivity: "S1", OccurredAtMs: time.Now().UnixMilli(), Payload: []byte(`{}`),
		TraceId: "trace-" + eventID, EntityId: eventID, EventType: source + ".created",
	}
}

func runTouchpointScopedSourceContract(t *testing.T, st *store.Store, isPG bool, pool *pgxpool.Pool) {
	t.Helper()
	nowMs := time.Now().UnixMilli()
	resA1, err := st.AppendEvent("tp-a", eventScopeEvent("tp-a", "os-mem", 1, "a-1", "dk-a-1"), nowMs, 60_000)
	if err != nil || resA1.Duplicate || resA1.Record == nil || resA1.Record.Seq != 1 {
		t.Fatalf("append tp-a cursor1: res=%+v err=%v", resA1, err)
	}
	resB1, err := st.AppendEvent("tp-b", eventScopeEvent("tp-b", "os-mem", 1, "b-1", "dk-b-1"), nowMs+1, 60_000)
	if err != nil || resB1.Duplicate || resB1.Record == nil || resB1.Record.Seq != 2 {
		t.Fatalf("append tp-b cursor1 same source must not dedup: res=%+v err=%v", resB1, err)
	}
	dupA, err := st.AppendEvent("tp-a", eventScopeEvent("tp-a", "os-mem", 1, "a-1", "dk-a-1"), nowMs+2, 60_000)
	if err != nil || !dupA.Duplicate || dupA.DupReason != "cursor" || dupA.ExistingSeq != 1 {
		t.Fatalf("duplicate tp-a cursor1: res=%+v err=%v", dupA, err)
	}
	dupB, err := st.AppendEvent("tp-b", eventScopeEvent("tp-b", "os-mem", 1, "b-1", "dk-b-1"), nowMs+3, 60_000)
	if err != nil || !dupB.Duplicate || dupB.DupReason != "cursor" || dupB.ExistingSeq != 2 {
		t.Fatalf("duplicate tp-b cursor1: res=%+v err=%v", dupB, err)
	}
	resA2, err := st.AppendEvent("tp-a", eventScopeEvent("tp-a", "os-mem", 2, "a-2", "dk-a-2"), nowMs+4, 60_000)
	if err != nil || resA2.Duplicate || resA2.Record.Seq != 3 {
		t.Fatalf("append tp-a cursor2: res=%+v err=%v", resA2, err)
	}
	resB2, err := st.AppendEvent("tp-b", eventScopeEvent("tp-b", "os-mem", 2, "b-2", "dk-b-2"), nowMs+5, 60_000)
	if err != nil || resB2.Duplicate || resB2.Record.Seq != 4 {
		t.Fatalf("append tp-b cursor2: res=%+v err=%v", resB2, err)
	}
	if err := st.AdvanceAcked("tp-a", "os-mem", 5); err != nil {
		t.Fatalf("advance tp-a acked: %v", err)
	}
	ackedA, err := st.AckedCursors("tp-a")
	if err != nil || ackedA["os-mem"] != 5 {
		t.Fatalf("tp-a acked=%v err=%v", ackedA, err)
	}
	ackedB, err := st.AckedCursors("tp-b")
	if err != nil || ackedB["os-mem"] != 2 {
		t.Fatalf("tp-b acked=%v err=%v", ackedB, err)
	}
	evB3 := eventScopeEvent("tp-b", "os-mem", 3, "b-3", "dk-b-3")
	resB3, err := st.AppendEvent("tp-b", evB3, nowMs+6, 60_000)
	if err != nil || resB3.Duplicate || resB3.Record.Seq != 5 {
		t.Fatalf("append tp-b cursor3: res=%+v err=%v", resB3, err)
	}
	ackedA, _ = st.AckedCursors("tp-a")
	ackedB, _ = st.AckedCursors("tp-b")
	if ackedA["os-mem"] != 5 || ackedB["os-mem"] != 3 {
		t.Fatalf("independent acked mismatch: tp-a=%v tp-b=%v", ackedA, ackedB)
	}
	for _, c := range []struct {
		tp     string
		cursor int64
		seq    uint64
	}{
		{"tp-a", 1, 1},
		{"tp-b", 1, 2},
		{"tp-a", 2, 3},
		{"tp-b", 2, 4},
		{"tp-b", 3, 5},
	} {
		rec, err := st.LookupBySourceCursor(c.tp, "os-mem", c.cursor)
		if err != nil || rec == nil || rec.Seq != c.seq {
			t.Fatalf("lookup %s cursor %d: rec=%+v err=%v", c.tp, c.cursor, rec, err)
		}
	}
	if _, err := st.AppendEvent("tp-a", eventScopeEvent("tp-b", "os-mem", 9, "x-1", "dk-x-1"), nowMs+7, 60_000); err == nil {
		t.Fatalf("mismatched event touchpoint must be rejected")
	}
	resDA, err := st.AppendEvent("tp-a", eventScopeEvent("tp-a", "dedup-src", 1, "a-d1", "shared-dedup"), nowMs+8, 60_000)
	if err != nil || resDA.Duplicate || resDA.Record.Seq != 6 {
		t.Fatalf("append tp-a dedup cursor1: res=%+v err=%v", resDA, err)
	}
	resDB, err := st.AppendEvent("tp-b", eventScopeEvent("tp-b", "dedup-src", 1, "b-d1", "shared-dedup"), nowMs+9, 60_000)
	if err != nil || resDB.Duplicate || resDB.Record.Seq != 7 {
		t.Fatalf("append tp-b same dedup key must not dedup: res=%+v err=%v", resDB, err)
	}
	dupDA, err := st.AppendEvent("tp-a", eventScopeEvent("tp-a", "dedup-src", 2, "a-d2", "shared-dedup"), nowMs+10, 60_000)
	if err != nil || !dupDA.Duplicate || dupDA.DupReason != "dedup_key" || dupDA.ExistingSeq != 6 {
		t.Fatalf("duplicate tp-a dedup key: res=%+v err=%v", dupDA, err)
	}
	dupDB, err := st.AppendEvent("tp-b", eventScopeEvent("tp-b", "dedup-src", 2, "b-d2", "shared-dedup"), nowMs+11, 60_000)
	if err != nil || !dupDB.Duplicate || dupDB.DupReason != "dedup_key" || dupDB.ExistingSeq != 7 {
		t.Fatalf("duplicate tp-b dedup key: res=%+v err=%v", dupDB, err)
	}
	resDA3, err := st.AppendEvent("tp-a", eventScopeEvent("tp-a", "dedup-src", 3, "a-d3", "other-dedup"), nowMs+12, 60_000)
	if err != nil || resDA3.Duplicate || resDA3.Record.Seq != 8 {
		t.Fatalf("append tp-a dedup cursor3: res=%+v err=%v", resDA3, err)
	}
	ackedDA, _ := st.AckedCursors("tp-a")
	ackedDB, _ := st.AckedCursors("tp-b")
	if ackedDA["dedup-src"] != 3 || ackedDB["dedup-src"] != 2 {
		t.Fatalf("dedup-src independent acked mismatch: tp-a=%v tp-b=%v", ackedDA, ackedDB)
	}
	evCopy := eventScopeEvent("", "copy-src", 1, "copy-1", "copy-dedup")
	resCopy, err := st.AppendEvent("tp-a", evCopy, nowMs+13, 60_000)
	if err != nil || resCopy.Duplicate || resCopy.Record.Seq != 9 || evCopy.TouchpointId != "" {
		t.Fatalf("append copy event: res=%+v err=%v caller_tp=%q", resCopy, err, evCopy.TouchpointId)
	}
	storedCopy, err := resCopy.Record.EventPB()
	if err != nil || storedCopy.TouchpointId != "tp-a" {
		t.Fatalf("stored copy event touchpoint=%q err=%v", storedCopy.TouchpointId, err)
	}
	if isPG {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM events_log WHERE touchpoint_id='tp-a' AND source='os-mem'`).Scan(&n); err != nil || n != 2 {
			t.Fatalf("pg events_log tp-a count=%d err=%v", n, err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM source_cursors WHERE source='os-mem'`).Scan(&n); err != nil || n != 2 {
			t.Fatalf("pg source_cursors shared source count=%d err=%v", n, err)
		}
		var curA, curB int64
		if err := pool.QueryRow(ctx, `SELECT acked_cursor FROM source_cursors WHERE touchpoint_id='tp-a' AND source='os-mem'`).Scan(&curA); err != nil || curA != 5 {
			t.Fatalf("pg tp-a acked=%d err=%v", curA, err)
		}
		if err := pool.QueryRow(ctx, `SELECT acked_cursor FROM source_cursors WHERE touchpoint_id='tp-b' AND source='os-mem'`).Scan(&curB); err != nil || curB != 3 {
			t.Fatalf("pg tp-b acked=%d err=%v", curB, err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM dedup_keys WHERE dedup_key LIKE '%shared-dedup'`).Scan(&n); err != nil || n != 2 {
			t.Fatalf("pg scoped dedup rows=%d err=%v", n, err)
		}
	}
}

func TestEventScopeTwoTouchpointsSameSource(t *testing.T) {
	t.Run("bbolt", func(t *testing.T) {
		st := openMS10BoltStore(t)
		runTouchpointScopedSourceContract(t, st, false, nil)
	})
	t.Run("postgres", func(t *testing.T) {
		st, pool := openMS10PGStore(t)
		runTouchpointScopedSourceContract(t, st, true, pool)
	})
}

func legacyRecordRaw(t *testing.T, seq uint64, ev *pb.Event, nowMs int64) []byte {
	t.Helper()
	rawEv, err := store.MarshalProto(ev)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(&store.EventRecord{Seq: seq, ReceivedAtMs: nowMs, Event: rawEv})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func seedLegacyScopeRows(t *testing.T, st *store.Store, nowMs int64) {
	t.Helper()
	evA1 := eventScopeEvent("tp-a", "shared", 1, "legacy-a-1", "legacy-dk-a-1")
	evB2 := eventScopeEvent("tp-b", "shared", 2, "legacy-b-2", "legacy-dk-b-2")
	evSolo := eventScopeEvent("tp-a", "solo", 1, "legacy-solo-1", "legacy-dk-solo-1")
	err := st.Update(func(tx *store.Tx) error {
		events := tx.Bucket([]byte(store.BEvents))
		if err := events.Put(eventScopeSeqKey(1), legacyRecordRaw(t, 1, evA1, nowMs)); err != nil {
			return err
		}
		if err := events.Put(eventScopeSeqKey(2), legacyRecordRaw(t, 2, evB2, nowMs)); err != nil {
			return err
		}
		if err := events.Put(eventScopeSeqKey(3), legacyRecordRaw(t, 3, evSolo, nowMs)); err != nil {
			return err
		}
		if err := tx.Bucket([]byte(store.BMeta)).Put([]byte("evt_seq"), eventScopeSeqKey(3)); err != nil {
			return err
		}
		srcIdx := tx.Bucket([]byte(store.BEventSrc))
		if err := srcIdx.Put(store.LegacyEventSrcKey("shared", 1), eventScopeSeqKey(1)); err != nil {
			return err
		}
		if err := srcIdx.Put(store.LegacyEventSrcKey("shared", 2), eventScopeSeqKey(2)); err != nil {
			return err
		}
		if err := srcIdx.Put(store.LegacyEventSrcKey("solo", 1), eventScopeSeqKey(3)); err != nil {
			return err
		}
		acked := tx.Bucket([]byte(store.BAcked))
		if err := acked.Put([]byte("shared"), eventScopeSeqKey(2)); err != nil {
			return err
		}
		if err := acked.Put([]byte("solo"), eventScopeSeqKey(7)); err != nil {
			return err
		}
		dedup := tx.Bucket([]byte(store.BDedup))
		if err := store.PutJSON(dedup, "legacy-dedup-a", store.DedupRecord{
			Seq: 1, Source: "shared", Cursor: 1, ExpiresAtMs: nowMs + 60_000,
		}); err != nil {
			return err
		}
		if err := store.PutJSON(dedup, "3:abc", store.DedupRecord{
			Seq: 1, Source: "shared", Cursor: 1, ExpiresAtMs: nowMs + 60_000,
		}); err != nil {
			return err
		}
		if err := tx.Bucket([]byte(store.BKv)).Put([]byte("funnel_seen:legacy-dedup-a"), []byte("1")); err != nil {
			return err
		}
		return tx.Bucket([]byte(store.BKv)).Put([]byte("funnel_seen:3:abc"), []byte("1"))
	})
	if err != nil {
		t.Fatal(err)
	}
}

func assertLegacyMigrated(t *testing.T, st *store.Store, nowMs int64) {
	t.Helper()
	ackedA, err := st.AckedCursors("tp-a")
	if err != nil || ackedA["shared"] != 1 || ackedA["solo"] != 7 {
		t.Fatalf("legacy tp-a acked=%v err=%v", ackedA, err)
	}
	ackedB, err := st.AckedCursors("tp-b")
	if err != nil || ackedB["shared"] != 2 {
		t.Fatalf("legacy tp-b acked=%v err=%v", ackedB, err)
	}
	all, err := st.AllAckedCursors()
	if err != nil || all["tp-a"]["shared"] != 1 || all["tp-a"]["solo"] != 7 || all["tp-b"]["shared"] != 2 {
		t.Fatalf("legacy all acked=%v err=%v", all, err)
	}
	for _, legacyKey := range []string{"legacy-dedup-a", "3:abc"} {
		scopedDedup := string(store.DedupStorageKey("tp-a", legacyKey))
		scopedFunnel := "funnel_seen:" + scopedDedup
		if err := st.View(func(tx *store.Tx) error {
			v := tx.Bucket([]byte(store.BDedup)).Get([]byte(scopedDedup))
			if v == nil {
				t.Fatalf("legacy dedup not migrated: %s", scopedDedup)
			}
			var d store.DedupRecord
			if err := json.Unmarshal(v, &d); err != nil || d.TouchpointID != "tp-a" || d.Seq != 1 || !d.Scoped {
				t.Fatalf("legacy dedup record=%+v err=%v", d, err)
			}
			if tx.Bucket([]byte(store.BKv)).Get([]byte(scopedFunnel)) == nil {
				t.Fatalf("legacy funnel_seen not migrated: %s", scopedFunnel)
			}
			if tx.Bucket([]byte(store.BDedup)).Get([]byte(legacyKey)) != nil {
				t.Fatalf("legacy dedup key still present: %s", legacyKey)
			}
			if tx.Bucket([]byte(store.BKv)).Get([]byte("funnel_seen:"+legacyKey)) != nil {
				t.Fatalf("legacy funnel_seen key still present: %s", legacyKey)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	recA, err := st.LookupBySourceCursor("tp-a", "shared", 1)
	if err != nil || recA == nil || recA.Seq != 1 {
		t.Fatalf("legacy lookup tp-a shared 1: rec=%+v err=%v", recA, err)
	}
	recSolo, err := st.LookupBySourceCursor("tp-a", "solo", 1)
	if err != nil || recSolo == nil || recSolo.Seq != 3 {
		t.Fatalf("legacy lookup tp-a solo 1: rec=%+v err=%v", recSolo, err)
	}
	dup, err := st.AppendEvent("tp-a", eventScopeEvent("tp-a", "shared", 1, "legacy-a-1", "legacy-dk-a-1"), nowMs+100, 60_000)
	if err != nil || !dup.Duplicate || dup.ExistingSeq != 1 {
		t.Fatalf("already recorded legacy event must dedup: res=%+v err=%v", dup, err)
	}
	res, err := st.AppendEvent("tp-a", eventScopeEvent("tp-a", "shared", 2, "new-a-2", "new-dk-a-2"), nowMs+101, 60_000)
	if err != nil || res.Duplicate || res.Record.Seq != 4 {
		t.Fatalf("tp-a cursor2 after legacy tp-b cursor2 must append: res=%+v err=%v", res, err)
	}
	if err := st.View(func(tx *store.Tx) error {
		if v := tx.Bucket([]byte(store.BAcked)).Get([]byte("shared")); v != nil {
			t.Fatalf("legacy acked key still present")
		}
		if v := tx.Bucket([]byte(store.BEventSrc)).Get(store.LegacyEventSrcKey("shared", 1)); v != nil {
			t.Fatalf("legacy event_src key still present")
		}
		if v := tx.Bucket([]byte(store.BDedup)).Get([]byte("legacy-dedup-a")); v != nil {
			t.Fatalf("legacy dedup key still present")
		}
		if v := tx.Bucket([]byte(store.BKv)).Get([]byte("funnel_seen:legacy-dedup-a")); v != nil {
			t.Fatalf("legacy funnel_seen key still present")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func appendTouchpointEvent(t *testing.T, tp *touchpoint.Touchpoint, tpID, source string, seq int) {
	t.Helper()
	_, _, err := tp.Store().AppendEvent(source, func(cursor int64) (*pb.Event, error) {
		id := fmt.Sprintf("%s-%s-%d", tpID, source, seq)
		entityID := fmt.Sprintf("%s-%d", source, seq)
		return &pb.Event{
			EventId: id, TouchpointId: tpID, Source: source, SchemaId: source, SchemaVersion: "1",
			Priority: pb.Event_NORMAL, Sensitivity: "S1",
			OccurredAtMs: time.Now().UnixMilli(), Payload: []byte(`{}`),
			TraceId: "trace-" + id, EntityId: entityID, EventType: "probe.created",
		}, nil
	}, 100, 0)
	if err != nil {
		t.Fatalf("append touchpoint event %s/%d: %v", tpID, seq, err)
	}
}

func TestEventScopeTwoLiveTouchpointsSameSource(t *testing.T) {
	keysA, _ := sign.GenerateKeyPair()
	keysB, _ := sign.GenerateKeyPair()
	pathA := filepath.Join(t.TempDir(), "tp-a.key")
	pathB := filepath.Join(t.TempDir(), "tp-b.key")
	if err := keysA.Save(pathA); err != nil {
		t.Fatal(err)
	}
	if err := keysB.Save(pathB); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{
		{TouchpointID: "tp-a", OwnerDept: "it-ops", Scope: "dept-private", PublicKey: sign.EncodePublicKey(keysA.Public)},
		{TouchpointID: "tp-b", OwnerDept: "it-ops", Scope: "dept-private", PublicKey: sign.EncodePublicKey(keysB.Public)},
	}
	a, _ := startCore(t, cfg)
	demoURL, mcpURL, _ := startDemoEnv(t)
	mutate := func(tc *touchpoint.Config) {
		tc.Sources = []touchpoint.SourceConfig{{
			Source: "os-mem", Kind: "none", URL: demoURL,
			SchemaID: "os.memory", SchemaVersion: "1", PriorityDefault: "NORMAL", Sensitivity: "S1",
		}}
	}
	tpA := startRealTouchpoint(t, "tp-a", a.GRPCAddr(), demoURL, mcpURL, pathA, mutate)
	tpB := startRealTouchpoint(t, "tp-b", a.GRPCAddr(), demoURL, mcpURL, pathB, mutate)
	waitTouchpointActive(t, a, "tp-a")
	waitTouchpointActive(t, a, "tp-b")
	appendTouchpointEvent(t, tpA, "tp-a", "os-mem", 1)
	appendTouchpointEvent(t, tpB, "tp-b", "os-mem", 1)
	waitUntil(t, 8*time.Second, "both touchpoints accepted same source cursor1", func() bool {
		gs := a.Gateway.Status()
		ackedA, _ := a.Store.AckedCursors("tp-a")
		ackedB, _ := a.Store.AckedCursors("tp-b")
		return gs.Stats.EventsAccepted == 2 && gs.Stats.EventsDuplicateCursor == 0 && ackedA["os-mem"] == 1 && ackedB["os-mem"] == 1
	})
	appendTouchpointEvent(t, tpA, "tp-a", "os-mem", 2)
	waitUntil(t, 8*time.Second, "tp-a watermark advances independently", func() bool {
		ackedA, _ := a.Store.AckedCursors("tp-a")
		ackedB, _ := a.Store.AckedCursors("tp-b")
		return ackedA["os-mem"] == 2 && ackedB["os-mem"] == 1
	})
	if st := tpB.Status(); st.UnackedQueue != 0 {
		t.Fatalf("tp-b unacked queue should be empty, got %d", st.UnackedQueue)
	}
	lastSeq, _ := a.Store.LastEventSeq()
	if lastSeq != 3 {
		t.Fatalf("event log should hold 3 events, got %d", lastSeq)
	}
}

func TestEventScopeLegacyMigration(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/core.db"
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	nowMs := time.Now().UnixMilli()
	seedLegacyScopeRows(t, st, nowMs)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	assertLegacyMigrated(t, reopened, nowMs)
}

func TestEventScopeLegacyUnattributedEvent(t *testing.T) {
	t.Run("empty_touchpoint_event", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "core.db")
		st, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		nowMs := time.Now().UnixMilli()
		ev := eventScopeEvent("", "solo", 1, "old-solo", "dk-old-solo")
		if err := st.Update(func(tx *store.Tx) error {
			if err := tx.Bucket([]byte(store.BEvents)).Put(eventScopeSeqKey(1), legacyRecordRaw(t, 1, ev, nowMs)); err != nil {
				return err
			}
			if err := tx.Bucket([]byte(store.BMeta)).Put([]byte("evt_seq"), eventScopeSeqKey(1)); err != nil {
				return err
			}
			if err := tx.Bucket([]byte(store.BEventSrc)).Put(store.LegacyEventSrcKey("solo", 1), eventScopeSeqKey(1)); err != nil {
				return err
			}
			return tx.Bucket([]byte(store.BAcked)).Put([]byte("solo"), eventScopeSeqKey(7))
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		reopened, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer reopened.Close()
		all, err := reopened.AllAckedCursors()
		if err != nil || all[""]["solo"] != 7 {
			t.Fatalf("legacy empty-tp watermark=%v err=%v", all, err)
		}
		ackedA, _ := reopened.AckedCursors("tp-a")
		if ackedA["solo"] != 0 {
			t.Fatalf("tp-a must not inherit ambiguous empty-tp watermark: %v", ackedA)
		}
		dup, err := reopened.AppendEvent("tp-a", eventScopeEvent("tp-a", "solo", 1, "resend", "dk-resend"), nowMs+1, 60_000)
		if err != nil || !dup.Duplicate || dup.DupReason != "cursor" || dup.ExistingSeq != 1 {
			t.Fatalf("empty-tp legacy event resend must dedup: res=%+v err=%v", dup, err)
		}
		last, _ := reopened.LastEventSeq()
		recs, _ := reopened.ReadEventsAfter(0, 10)
		if last != 1 || len(recs) != 1 {
			t.Fatalf("legacy event duplicated: seq=%d records=%d", last, len(recs))
		}
		found, err := reopened.LookupBySourceCursor("tp-a", "solo", 1)
		if err != nil || found == nil || found.Seq != 1 {
			t.Fatalf("empty-tp legacy lookup=%+v err=%v", found, err)
		}
		ackedA, _ = reopened.AckedCursors("tp-a")
		if ackedA["solo"] != 1 {
			t.Fatalf("tp-a acked after resend=%v want 1", ackedA)
		}
		res5, err := reopened.AppendEvent("tp-a", eventScopeEvent("tp-a", "solo", 5, "resend-5", "dk-resend-5"), nowMs+2, 60_000)
		if err != nil || res5.Duplicate || res5.Record == nil || res5.Record.Seq != 2 {
			t.Fatalf("accepted residual re-ingest for unrecorded cursor5: res=%+v err=%v", res5, err)
		}
		ackedA, _ = reopened.AckedCursors("tp-a")
		all, _ = reopened.AllAckedCursors()
		if ackedA["solo"] != 5 || all[""]["solo"] != 7 {
			t.Fatalf("empty-tp watermark semantics mismatch: tp-a=%v all=%v", ackedA, all)
		}
	})
	t.Run("legacy_index_without_watermark", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "core.db")
		st, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		nowMs := time.Now().UnixMilli()
		ev := eventScopeEvent("tp-a", "solo2", 1, "old-solo2", "dk-old-solo2")
		if err := st.Update(func(tx *store.Tx) error {
			if err := tx.Bucket([]byte(store.BEvents)).Put(eventScopeSeqKey(1), legacyRecordRaw(t, 1, ev, nowMs)); err != nil {
				return err
			}
			if err := tx.Bucket([]byte(store.BMeta)).Put([]byte("evt_seq"), eventScopeSeqKey(1)); err != nil {
				return err
			}
			return tx.Bucket([]byte(store.BEventSrc)).Put(store.LegacyEventSrcKey("solo2", 1), eventScopeSeqKey(1))
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		reopened, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer reopened.Close()
		found, err := reopened.LookupBySourceCursor("tp-a", "solo2", 1)
		if err != nil || found == nil || found.Seq != 1 {
			t.Fatalf("legacy index rebuild lookup=%+v err=%v", found, err)
		}
		if err := reopened.View(func(tx *store.Tx) error {
			if v := tx.Bucket([]byte(store.BEventSrc)).Get(store.LegacyEventSrcKey("solo2", 1)); v != nil {
				t.Fatalf("legacy event_src key without watermark not removed")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		ackedA, _ := reopened.AckedCursors("tp-a")
		if ackedA["solo2"] != 1 {
			t.Fatalf("rebuilt acked cursor=%v", ackedA)
		}
	})
}

func runAliasIndexRetention(t *testing.T, st *store.Store) {
	t.Helper()
	nowMs := time.Now().UnixMilli()
	oldMs := nowMs - 48*3600*1000
	ev := eventScopeEvent("", "solo", 1, "old-alias", "dk-old-alias")
	if err := st.Update(func(tx *store.Tx) error {
		if err := tx.Bucket([]byte(store.BEvents)).Put(eventScopeSeqKey(1), legacyRecordRaw(t, 1, ev, oldMs)); err != nil {
			return err
		}
		if err := tx.Bucket([]byte(store.BMeta)).Put([]byte("evt_seq"), eventScopeSeqKey(1)); err != nil {
			return err
		}
		if err := tx.Bucket([]byte(store.BEventSrc)).Put(store.LegacyEventSrcKey("solo", 1), eventScopeSeqKey(1)); err != nil {
			return err
		}
		return tx.Bucket([]byte(store.BAcked)).Put([]byte("solo"), eventScopeSeqKey(7))
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Update(store.MigrateLegacyEventScopeTx); err != nil {
		t.Fatal(err)
	}
	dup, err := st.AppendEvent("tp-a", eventScopeEvent("tp-a", "solo", 1, "resend-alias", "dk-resend-alias"), nowMs, 60_000)
	if err != nil || !dup.Duplicate || dup.ExistingSeq != 1 {
		t.Fatalf("seed resend expected duplicate seq1: res=%+v err=%v", dup, err)
	}
	if err := st.View(func(tx *store.Tx) error {
		if v := tx.Bucket([]byte(store.BEventSrc)).Get(store.EventSrcKey("tp-a", "solo", 1)); v == nil {
			t.Fatalf("lazy alias index missing before retention")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.Retention = config.RetentionConfig{
		EventRetentionDays: 1, TaskRetentionDays: 1, ApprovalRetentionDays: 1,
		ReceiptRetentionDays: 1, IdempotencyRetentionDays: 1, UnknownRetentionDays: 1,
		AuditHotRetentionDays: 1,
	}
	cfg.ApplyDefaults()
	if _, err := retention.Cleanup(cfg, st, audit.New(st), nowMs); err != nil {
		t.Fatal(err)
	}
	recs, err := st.ReadEventsAfter(0, 10)
	if err != nil || len(recs) != 0 {
		t.Fatalf("old event not cleaned: recs=%d err=%v", len(recs), err)
	}
	res, err := st.AppendEvent("tp-a", eventScopeEvent("tp-a", "solo", 1, "new-after-cleanup", "dk-new-after-cleanup"), nowMs+1, 60_000)
	if err != nil || res.Duplicate || res.Record == nil || res.Record.Seq != 2 {
		t.Fatalf("append after retention cleanup dropped: res=%+v err=%v", res, err)
	}
	found, err := st.LookupBySourceCursor("tp-a", "solo", 1)
	if err != nil || found == nil || found.Seq != 2 {
		t.Fatalf("lookup after cleanup=%+v err=%v", found, err)
	}
}

func TestEventScopeAliasIndexRetention(t *testing.T) {
	t.Run("bbolt", func(t *testing.T) {
		st := openMS10BoltStore(t)
		runAliasIndexRetention(t, st)
	})
	t.Run("postgres", func(t *testing.T) {
		st, _ := openMS10PGStore(t)
		runAliasIndexRetention(t, st)
	})
}

func runAckedMapNoCollision(t *testing.T, st *store.Store) {
	t.Helper()
	for _, item := range []struct {
		tp     string
		source string
		cursor int64
	}{
		{"a", "b/c", 10},
		{"a/b", "c", 20},
		{"", "a/b", 30},
		{"a", "b", 40},
	} {
		if err := st.AdvanceAcked(item.tp, item.source, item.cursor); err != nil {
			t.Fatalf("advance %q/%q: %v", item.tp, item.source, err)
		}
	}
	all, err := st.AllAckedCursors()
	if err != nil {
		t.Fatal(err)
	}
	if all["a"]["b/c"] != 10 || all["a/b"]["c"] != 20 || all[""]["a/b"] != 30 || all["a"]["b"] != 40 {
		t.Fatalf("nested acked map collision: %+v", all)
	}
	aAcked, _ := st.AckedCursors("a")
	abAcked, _ := st.AckedCursors("a/b")
	emptyAcked, _ := st.AckedCursors("")
	if aAcked["b/c"] != 10 || aAcked["b"] != 40 || abAcked["c"] != 20 || emptyAcked["a/b"] != 30 {
		t.Fatalf("per-touchpoint acked mismatch: a=%v a/b=%v empty=%v", aAcked, abAcked, emptyAcked)
	}
	if res, err := st.AppendEvent("tp-a", eventScopeEvent("tp-a", "slash/src", 1, "slash-a", "dk-slash-a"), time.Now().UnixMilli(), 60_000); err != nil || res.Duplicate {
		t.Fatalf("slash source tp-a: res=%+v err=%v", res, err)
	}
	if res, err := st.AppendEvent("tp-b", eventScopeEvent("tp-b", "slash/src", 1, "slash-b", "dk-slash-b"), time.Now().UnixMilli()+1, 60_000); err != nil || res.Duplicate {
		t.Fatalf("slash source tp-b: res=%+v err=%v", res, err)
	}
	if _, err := st.AppendEvent("bad tp", eventScopeEvent("", "ok-src", 1, "bad-tp", "dk-bad-tp"), time.Now().UnixMilli(), 60_000); err == nil {
		t.Fatalf("invalid touchpoint_id charset must be rejected")
	}
	if _, err := st.AppendEvent("tp-a", eventScopeEvent("tp-a", "bad\x01src", 1, "bad-src", "dk-bad-src"), time.Now().UnixMilli(), 60_000); err == nil {
		t.Fatalf("invalid source charset must be rejected")
	}
	if err := st.AdvanceAcked("tp-a", "", 1); err == nil {
		t.Fatalf("empty source must be rejected")
	}
}

func TestEventScopeAckedMapNoCollision(t *testing.T) {
	t.Run("bbolt", func(t *testing.T) {
		st := openMS10BoltStore(t)
		runAckedMapNoCollision(t, st)
	})
	t.Run("postgres", func(t *testing.T) {
		st, pool := openMS10PGStore(t)
		runAckedMapNoCollision(t, st)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM source_cursors WHERE (touchpoint_id='a' AND source='b/c') OR (touchpoint_id='a/b' AND source='c') OR (touchpoint_id='' AND source='a/b') OR (touchpoint_id='a' AND source='b')`).Scan(&n); err != nil || n != 4 {
			t.Fatalf("pg source_cursors collided rows=%d err=%v", n, err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM source_cursors`).Scan(&n); err != nil || n != 6 {
			t.Fatalf("pg source_cursors total rows=%d err=%v", n, err)
		}
	})
}

func TestEventScopeFunnelSameDedupKey(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Funnel.Rules = []config.FunnelRule{{ID: "pass-dedup", Source: "src-dedup", EventType: "src.created"}}
	cfg.Triggers[0].Source = "src-dedup"
	cfg.Triggers[0].EventType = "src.created"
	cfg.Triggers[0].SourceTouchpoint = ""
	st := openMS10BoltStore(t)
	starter := &ms10BlockingStarter{}
	cons := ms10FunnelFixture(t, st, starter, cfg)
	nowMs := time.Now().UnixMilli()
	evA := &pb.Event{
		EventId: "evt-funnel-a", TouchpointId: "tp-a", Source: "src-dedup", SchemaId: "src-dedup",
		SchemaVersion: "1", Cursor: 1, DedupKey: "shared-dedup", Priority: pb.Event_NORMAL,
		Sensitivity: "S1", OccurredAtMs: nowMs, Payload: []byte(`{}`), TraceId: "trace-funnel-a",
		EntityId: "ent-shared", EventType: "src.created",
	}
	evB := &pb.Event{
		EventId: "evt-funnel-b", TouchpointId: "tp-b", Source: "src-dedup", SchemaId: "src-dedup",
		SchemaVersion: "1", Cursor: 1, DedupKey: "shared-dedup", Priority: pb.Event_NORMAL,
		Sensitivity: "S1", OccurredAtMs: nowMs, Payload: []byte(`{}`), TraceId: "trace-funnel-b",
		EntityId: "ent-shared", EventType: "src.created",
	}
	if err := cons.Handle(context.Background(), &store.EventRecord{Seq: 1, ReceivedAtMs: nowMs}, evA); err != nil {
		t.Fatalf("funnel tp-a: %v", err)
	}
	if err := cons.Handle(context.Background(), &store.EventRecord{Seq: 2, ReceivedAtMs: nowMs}, evB); err != nil {
		t.Fatalf("funnel tp-b same dedup key: %v", err)
	}
	if got := starter.count.Load(); got != 2 {
		t.Fatalf("funnel same dedup key across touchpoints started=%d want 2", got)
	}
	if err := cons.Handle(context.Background(), &store.EventRecord{Seq: 1, ReceivedAtMs: nowMs}, evA); err != nil {
		t.Fatalf("funnel tp-a redelivery: %v", err)
	}
	if got := starter.count.Load(); got != 2 {
		t.Fatalf("funnel same-touchpoint redelivery started=%d want 2", got)
	}
}

func TestEventScopeOfflineMigrationLegacySnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	nowMs := time.Now().UnixMilli()
	seedLegacyScopeRows(t, st, nowMs)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	src, err := store.OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, pool := openMS10PGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rep, err := migrate.Migrate(ctx, src, dst)
	if err != nil || !rep.OK {
		t.Fatalf("offline legacy snapshot migration failed: err=%v report=%+v", err, rep)
	}
	if rep.PGTables["events_log"] != 3 || rep.PGTables["source_cursors"] != 3 || rep.PGTables["dedup_keys"] != 2 {
		t.Fatalf("legacy snapshot projection counts=%+v", rep.PGTables)
	}
	var cur int64
	if err := pool.QueryRow(ctx, `SELECT acked_cursor FROM source_cursors WHERE touchpoint_id='tp-a' AND source='solo'`).Scan(&cur); err != nil || cur != 7 {
		t.Fatalf("legacy snapshot tp-a solo acked=%d err=%v", cur, err)
	}
	if err := pool.QueryRow(ctx, `SELECT acked_cursor FROM source_cursors WHERE touchpoint_id='tp-b' AND source='shared'`).Scan(&cur); err != nil || cur != 2 {
		t.Fatalf("legacy snapshot tp-b shared acked=%d err=%v", cur, err)
	}
}

func TestEventScopePGMigration0005Idempotent(t *testing.T) {
	dsn := resetMS10Postgres(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	st, err := pgstore.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres store: %v", err)
	}
	defer st.Close()
	nowMs := time.Now().UnixMilli()
	if _, err := st.AppendEvent("tp-a", eventScopeEvent("tp-a", "os-mem", 1, "pg-a1", "pg-dk-a1"), nowMs, 60_000); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendEvent("tp-b", eventScopeEvent("tp-b", "os-mem", 1, "pg-b1", "pg-dk-b1"), nowMs+1, 60_000); err != nil {
		t.Fatal(err)
	}
	if err := st.AdvanceAcked("tp-a", "os-mem", 5); err != nil {
		t.Fatal(err)
	}
	pool := st.Backend().(*pgstore.Backend).Pool()
	if _, err := pool.Exec(ctx, `DELETE FROM schema_migrations WHERE version = '0005_touchpoint_scope'`); err != nil {
		t.Fatalf("clear migration version: %v", err)
	}
	if err := pgstore.ApplyMigrations(ctx, pool); err != nil {
		t.Fatalf("rerun 0005 migration: %v", err)
	}
	var curA, curB int64
	if err := pool.QueryRow(ctx, `SELECT acked_cursor FROM source_cursors WHERE touchpoint_id='tp-a' AND source='os-mem'`).Scan(&curA); err != nil || curA != 5 {
		t.Fatalf("tp-a acked after rerun=%d err=%v", curA, err)
	}
	if err := pool.QueryRow(ctx, `SELECT acked_cursor FROM source_cursors WHERE touchpoint_id='tp-b' AND source='os-mem'`).Scan(&curB); err != nil || curB != 1 {
		t.Fatalf("tp-b acked after rerun=%d err=%v", curB, err)
	}
	reopened, err := pgstore.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("reopen after rerun: %v", err)
	}
	defer reopened.Close()
	acked, _ := reopened.AckedCursors("tp-a")
	if acked["os-mem"] != 5 {
		t.Fatalf("reopened tp-a acked=%v", acked)
	}
}
