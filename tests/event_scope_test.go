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

	"agentos/core/config"
	"agentos/core/store"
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
		return acked.Put([]byte("solo"), eventScopeSeqKey(7))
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
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func appendTouchpointEvent(t *testing.T, tp *touchpoint.Touchpoint, tpID, source string, seq int) {
	t.Helper()
	_, _, err := tp.Store().AppendEvent(source, func(cursor int64) (*pb.Event, error) {
		id := fmt.Sprintf("%s-%s-%d", tpID, source, seq)
		return &pb.Event{
			EventId: id, TouchpointId: tpID, Source: source, SchemaId: source, SchemaVersion: "1",
			DedupKey: "dk-" + id, Priority: pb.Event_NORMAL, Sensitivity: "S1",
			OccurredAtMs: time.Now().UnixMilli(), Payload: []byte(`{}`),
			TraceId: "trace-" + id, EntityId: id, EventType: "probe.created",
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
