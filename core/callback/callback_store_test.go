package callback

import (
	"path/filepath"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/hub"
	"agentos/core/store"
)

func TestCallbackInboxSeqPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "core.db")
	cfg := config.CallbackPushConfig{MaxQueueDepth: 8, MaxQueueAgeMs: 60000, ChallengeTTLMs: 5000, SubscriptionTTLMs: 60000}
	nowMs := int64(1000000)
	clock := func() time.Time { return time.UnixMilli(nowMs) }
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(tx *store.Tx) error {
		return putSubTx(tx, &persistedSub{
			CallbackID: "cb-1", Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S1",
			ClientID: "client-1", Source: hub.CallbackSourceNative, WireProfile: hub.CallbackProfileNative,
			State: hub.CallbackStateActive, NextSeq: 1, ExpiresAtMs: nowMs + 60000, CreatedAtMs: nowMs, UpdatedAtMs: nowMs,
		})
	}); err != nil {
		t.Fatal(err)
	}
	s1 := &Service{cfg: cfg, st: st, now: clock}
	seq1, herr := s1.CallbackEnqueue("cb-1", hub.CallbackEnqueueInput{NotificationType: hub.CallbackTypeTaskTerminal, Topic: "tasks", Sensitivity: "S1", PayloadJSON: []byte(`{"task_id":"t1"}`)})
	if herr != nil || seq1 != 1 {
		t.Fatalf("enqueue 1 seq=%d herr=%v", seq1, herr)
	}
	seq2, herr := s1.CallbackEnqueue("cb-1", hub.CallbackEnqueueInput{NotificationType: hub.CallbackTypeEvent, Topic: "tasks", Sensitivity: "S1", PayloadJSON: []byte(`{"task_id":"t2"}`)})
	if herr != nil || seq2 != 2 {
		t.Fatalf("enqueue 2 seq=%d herr=%v", seq2, herr)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	s2 := &Service{cfg: cfg, st: st2, now: clock}
	seq3, herr := s2.CallbackEnqueue("cb-1", hub.CallbackEnqueueInput{NotificationType: hub.CallbackTypeEvent, Topic: "tasks", Sensitivity: "S1", PayloadJSON: []byte(`{"task_id":"t3"}`)})
	if herr != nil || seq3 != 3 {
		t.Fatalf("enqueue after restart seq=%d herr=%v", seq3, herr)
	}
	items := s2.loadItems("cb-1")
	if len(items) != 3 || items[0].Seq != 1 || items[1].Seq != 2 || items[2].Seq != 3 {
		t.Fatalf("persisted items unexpected: %+v", items)
	}
	if items[1].DeliveryID != deriveDeliveryID("cb-1", 2) || items[0].DeliveryID != deriveDeliveryID("cb-1", 1) {
		t.Fatalf("delivery id not deterministic after restart: %+v", items)
	}
	page, herr := s2.CallbackPull(hub.Identity{Subject: "alice"}, "cb-1", 1, 1)
	if herr != nil || len(page.Events) != 1 || page.Events[0].Seq != 2 || page.NextSeq != 2 || page.LatestSeq != 3 {
		t.Fatalf("pull page unexpected: %+v herr=%v", page, herr)
	}
	if page.Events[0].DeliveryState != itemStateQueued {
		t.Fatalf("pull must not change state: %+v", page.Events[0])
	}
	full, _ := s2.CallbackPull(hub.Identity{Subject: "alice"}, "cb-1", 0, 10)
	if len(full.Events) != 3 || full.Events[2].Seq != 3 || full.Events[2].DeliveryState != itemStateQueued {
		t.Fatalf("pull after restart unexpected: %+v", full)
	}
	if _, herr := s2.CallbackPull(hub.Identity{Subject: "bob"}, "cb-1", 0, 10); herr == nil || herr.Code != hub.CodeForbidden {
		t.Fatalf("cross-subject pull expected forbidden, got %v", herr)
	}
	if _, herr := s2.CallbackPull(hub.Identity{Subject: "alice"}, "cb-missing", 0, 10); herr == nil || herr.Code != hub.CodeNotFound {
		t.Fatalf("missing callback pull expected not found, got %v", herr)
	}
	nowMs += 61000
	s2.expireItems(nowMs)
	expired := s2.loadItems("cb-1")
	for _, it := range expired {
		if it.State != itemStateDeadLetter || it.LastErrorClass != "ttl_expired" {
			t.Fatalf("expired item not dead_letter: %+v", it)
		}
	}
	sub, ok := s2.loadSub("cb-1")
	if !ok || sub.State != hub.CallbackStateDegraded || sub.DeadLetterCount != 3 {
		t.Fatalf("ttl-expired dead letters must degrade at threshold: %+v", sub)
	}
	pageAfter, _ := s2.CallbackPull(hub.Identity{Subject: "alice"}, "cb-1", 0, 10)
	if len(pageAfter.Events) != 0 {
		t.Fatalf("expired items must not be pullable: %+v", pageAfter)
	}
}
