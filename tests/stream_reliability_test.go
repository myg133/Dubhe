package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/pipeline"
	"agentos/core/store"
	"agentos/shared/sign"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestColdStartWindowBuffersEvents(t *testing.T) {
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.ColdStart = config.ColdStartConfig{ExpectedTouchpoints: []string{"tp-fake"}, MaxWaitMs: 8000}
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-fake", OwnerDept: "it-ops", Scope: "shared",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	cfg.Credit = config.CreditConfig{Window: 4, LowWatermark: 1, HighWatermark: 2, RetryAfterMs: 20}
	a, rec := startCore(t, cfg)

	if !a.Gateway.IsColdStart() {
		t.Fatal("core should start in cold-start window")
	}
	f := dialFakeTP(t, a.GRPCAddr(), "tp-fake", tpKeys)
	welcome := f.sendHello("tp.v1")
	if !welcome.Accepted || !welcome.ColdStart {
		t.Fatalf("expected accepted welcome with cold_start=true, got %+v", welcome)
	}
	if welcome.InitialCredit != 4 {
		t.Fatalf("expected initial credit 4, got %d", welcome.InitialCredit)
	}

	for i := 1; i <= 3; i++ {
		if err := f.sendEvent(testEvent(fmt.Sprintf("pre-%d", i), fmt.Sprintf("dk-pre-%d", i), int64(i))); err != nil {
			t.Fatalf("send pre-register event: %v", err)
		}
	}
	waitUntil(t, 3*time.Second, "3 events buffered while registering", func() bool {
		return a.Gateway.Status().Stats.EventsAccepted == 3
	})
	time.Sleep(400 * time.Millisecond)
	if rec.Count() != 0 {
		t.Fatalf("cold start window must not create tasks, got %d", rec.Count())
	}
	snap := a.Funnel.Snapshot()
	if snap["l1_entered"] != 0 || snap["l1_passed"] != 0 {
		t.Fatalf("funnel must not run during cold start, counters=%v", snap)
	}
	if !a.Gateway.IsColdStart() {
		t.Fatal("cold start should still be active before registration")
	}
	if f.countMessages(func(m *pb.CoreMessage) bool { return m.GetCommand() != nil }) != 0 {
		t.Fatal("core must not dispatch commands during cold start")
	}

	if bp := f.countMessages(func(m *pb.CoreMessage) bool {
		return m.GetBackpressure() != nil && m.GetBackpressure().GetAction() == "pause" && m.GetBackpressure().GetCredit() == 0
	}); bp == 0 {
		t.Fatal("expected a pause backpressure while events buffered during cold start")
	}

	ack := f.sendRegister(testManifest(t, tpKeys, "tp-fake"))
	if !ack.Accepted {
		t.Fatalf("register rejected: %s", ack.Reason)
	}
	waitUntil(t, 6*time.Second, "cold start ended and buffered events processed", func() bool {
		return !a.Gateway.IsColdStart() && rec.Count() == 3
	})
	snap = a.Funnel.Snapshot()
	if snap["l1_passed"] != 3 || snap["triggered"] != 3 {
		t.Fatalf("expected 3 passed/triggered after cold start, got %v", snap)
	}
	if f.countMessages(func(m *pb.CoreMessage) bool { return m.GetCommand() != nil }) != 0 {
		t.Fatal("no command should be dispatched by trigger-only test")
	}
}

func TestDuplicateEventsDeduped(t *testing.T) {
	tpKeys, _ := sign.GenerateKeyPair()
	cfg := baseCoreConfig(t)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-fake", OwnerDept: "it-ops", Scope: "shared",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, rec := startCore(t, cfg)

	f := dialFakeTP(t, a.GRPCAddr(), "tp-fake", tpKeys)
	if w := f.sendHello("tp.v1"); !w.Accepted {
		t.Fatalf("hello rejected: %s", w.RejectReason)
	}
	if ack := f.sendRegister(testManifest(t, tpKeys, "tp-fake")); !ack.Accepted {
		t.Fatalf("register rejected: %s", ack.Reason)
	}

	if err := f.sendEvent(testEvent("e1", "dk-1", 1)); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, "first event accepted and triggered", func() bool {
		return a.Gateway.Status().Stats.EventsAccepted == 1 && rec.Count() == 1
	})

	if err := f.sendEvent(testEvent("e1-dup-dedup", "dk-1", 2)); err != nil {
		t.Fatal(err)
	}

	if err := f.sendEvent(testEvent("e1-dup-cursor", "dk-other", 1)); err != nil {
		t.Fatal(err)
	}

	if err := f.sendEvent(testEvent("e2", "dk-2", 3)); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 3*time.Second, "second event accepted and duplicates counted", func() bool {
		st := a.Gateway.Status().Stats
		return st.EventsAccepted == 2 && rec.Count() == 2 && st.EventsDuplicateDedup >= 1 && st.EventsDuplicateCursor >= 1
	})
	time.Sleep(250 * time.Millisecond)
	st := a.Gateway.Status().Stats
	if rec.Count() != 2 {
		t.Fatalf("duplicate events must not create tasks, got %d", rec.Count())
	}
	if st.EventsAccepted != 2 || st.EventsDuplicateDedup != 1 || st.EventsDuplicateCursor != 1 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	lastSeq, _ := a.Store.LastEventSeq()
	if lastSeq != 2 {
		t.Fatalf("event log should contain exactly 2 events, got %d", lastSeq)
	}
	snap := a.Funnel.Snapshot()
	if snap["l1_passed"] != 2 || snap["triggered"] != 2 {
		t.Fatalf("duplicates must not reach funnel/trigger, counters=%v", snap)
	}

	wantConsumers := []string{pipeline.ConsumerFunnel, pipeline.ConsumerSituation, pipeline.ConsumerAudit, pipeline.ConsumerReplay}
	for _, name := range wantConsumers {
		waitUntil(t, 3*time.Second, "consumer cursor "+name, func() bool {
			return a.Dispatcher.ConsumerCursor(name) == 2
		})
		cur, err := a.Store.GetConsumerCursor(name)
		if err != nil || cur != 2 {
			t.Fatalf("persisted consumer cursor %s = %d err=%v, want 2", name, cur, err)
		}
	}

	situation := map[string]any{}
	_ = a.Store.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BSituation)).ForEach(func(k, v []byte) error {
			var m map[string]any
			_ = json.Unmarshal(v, &m)
			situation[string(k)] = m
			return nil
		})
	})
	if len(situation) != 2 {
		t.Fatalf("expected 2 situation summaries, got %d", len(situation))
	}
	for k, v := range situation {
		m, _ := v.(map[string]any)
		if _, hasPayload := m["payload"]; hasPayload {
			t.Fatalf("situation summary %s must not store payload details", k)
		}
	}
}

func TestDisconnectResumeNoLossNoDup(t *testing.T) {
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator("tp-fake")(cfg)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-fake", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, rec := startCore(t, cfg)
	demoURL, mcpURL, s := startDemoEnv(t)
	tp := startRealTouchpoint(t, "tp-fake", a.GRPCAddr(), demoURL, mcpURL, keyPath, func(tc *touchpoint.Config) {
		tc.ReconnectMinMs = 1200
		tc.ReconnectMaxMs = 1500
	})
	waitTouchpointActive(t, a, "tp-fake")

	s.CreateAlert("a1", 1, "svc")
	waitUntil(t, 6*time.Second, "first alert event accepted and triggered", func() bool {
		return a.Gateway.Status().Stats.EventsAccepted == 1 && rec.Count() == 1
	})

	if !a.Gateway.DisconnectTouchpoint("tp-fake") {
		t.Fatal("disconnect should find active connection")
	}
	s.CreateAlert("a2", 3, "svc")
	s.CreateAlert("a3", 3, "svc")
	waitUntil(t, 3*time.Second, "2 events queued locally while disconnected", func() bool {
		st := tp.Status()
		return st.LastCursors["alerting"] >= 3 && st.UnackedQueue == 2
	})
	if st := tp.Status(); st.ConnectionState == "active" {
		t.Fatalf("touchpoint should be disconnected while events are queued, state=%s", st.ConnectionState)
	}

	if got := a.Gateway.Status().Stats.EventsAccepted; got != 1 {
		t.Fatalf("expected only 1 event accepted while disconnected, got %d", got)
	}

	waitUntil(t, 10*time.Second, "reconnected and resumed all events", func() bool {
		st := tp.Status()
		gw := a.Gateway.Status()
		return st.ConnectionState == "active" && st.UnackedQueue == 0 &&
			gw.Stats.EventsAccepted == 3 && gw.Stats.EventsDuplicateCursor == 0 && gw.Stats.EventsDuplicateDedup == 0 &&
			gw.Backlog == 0 && rec.Count() == 1
	})
	lastSeq, _ := a.Store.LastEventSeq()
	if lastSeq != 3 {
		t.Fatalf("event log should have exactly 3 events after resume, got %d", lastSeq)
	}
	acked, _ := a.Store.AckedCursors("tp-fake")
	if acked["alerting"] != 3 {
		t.Fatalf("acked_cursor should be 3 after resume, got %d", acked["alerting"])
	}
	if snap := a.Funnel.Snapshot(); snap["triggered"] != 1 || snap["trigger_no_match"] != 2 {
		t.Fatalf("unexpected funnel counters after resume: %v", snap)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	receipt, err := a.Gateway.Replay(ctx, "tp-fake", "alerting", 1, 3, "tester")
	if err != nil {
		t.Fatalf("replay command failed: %v", err)
	}
	if receipt.Outcome != "succeeded" || !strings.Contains(receipt.ResultJson, `"replayed":3`) {
		t.Fatalf("unexpected replay receipt: outcome=%s result=%s reason=%s", receipt.Outcome, receipt.ResultJson, receipt.Reason)
	}
	waitUntil(t, 6*time.Second, "replayed events deduplicated", func() bool {
		st := a.Gateway.Status().Stats
		return st.EventsDuplicateCursor >= 3
	})
	time.Sleep(200 * time.Millisecond)
	st := a.Gateway.Status().Stats
	if st.EventsAccepted != 3 || rec.Count() != 1 {
		t.Fatalf("replay must be deduplicated: accepted=%d tasks=%d", st.EventsAccepted, rec.Count())
	}
	if seq, _ := a.Store.LastEventSeq(); seq != 3 {
		t.Fatalf("replay must not append to event log, seq=%d", seq)
	}
}

func TestCreditTighteningSlowsTouchpoint(t *testing.T) {
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator("tp-fake")(cfg)
	cfg.Credit = config.CreditConfig{Window: 2, LowWatermark: 1, HighWatermark: 2, RetryAfterMs: 10}
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-fake", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, rec := startCore(t, cfg)
	demoURL, mcpURL, s := startDemoEnv(t)
	tp := startRealTouchpoint(t, "tp-fake", a.GRPCAddr(), demoURL, mcpURL, keyPath, nil)
	waitTouchpointActive(t, a, "tp-fake")

	a.Dispatcher.Pause(pipeline.ConsumerFunnel)
	for i := 1; i <= 6; i++ {
		s.CreateAlert(fmt.Sprintf("burst-%d", i), 3, "svc")
	}
	waitUntil(t, 8*time.Second, "credit tightened to pause", func() bool {
		gs := a.Gateway.Status()
		return gs.CreditAction == "pause" && gs.Credit == 0 && gs.Backlog >= 2
	})
	time.Sleep(500 * time.Millisecond)

	gs := a.Gateway.Status()
	accepted := gs.Stats.EventsAccepted

	if accepted < 2 || accepted > 3 {
		t.Fatalf("expected touchpoint to be slowed at 2..3 accepted events, got %d", accepted)
	}
	if accepted >= 6 {
		t.Fatalf("touchpoint was not slowed by credit: accepted %d of 6", accepted)
	}
	st := tp.Status()
	if st.UnackedQueue != 6-int(accepted) {
		t.Fatalf("expected %d events queued at touchpoint, got %d (state=%s credit=%d)", 6-int(accepted), st.UnackedQueue, st.ConnectionState, st.Credit)
	}
	if st.Credit != 0 {
		t.Fatalf("touchpoint credit should be 0 when paused, got %d", st.Credit)
	}
	acked, _ := a.Store.AckedCursors("tp-fake")
	if acked["alerting"] != accepted {
		t.Fatalf("acked cursor %d should equal accepted %d", acked["alerting"], accepted)
	}
	if rec.Count() != 0 {
		t.Fatalf("no task expected while funnel paused, got %d", rec.Count())
	}

	a.Dispatcher.Resume(pipeline.ConsumerFunnel)
	waitUntil(t, 10*time.Second, "all events delivered after credit restored", func() bool {
		gs := a.Gateway.Status()
		st := tp.Status()
		return gs.Stats.EventsAccepted == 6 && gs.Backlog == 0 && gs.CreditAction == "normal" &&
			st.UnackedQueue == 0 && st.Credit > 0
	})
	acked, _ = a.Store.AckedCursors("tp-fake")
	if acked["alerting"] != 6 {
		t.Fatalf("acked cursor should be 6 after drain, got %d", acked["alerting"])
	}
	if rec.Count() != 0 {
		t.Fatalf("P3 alerts should not trigger tasks, got %d", rec.Count())
	}
}

func TestEstopBlocksNewTasks(t *testing.T) {
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator("tp-fake")(cfg)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-fake", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, rec := startCore(t, cfg)
	demoURL, mcpURL, s := startDemoEnv(t)
	startRealTouchpoint(t, "tp-fake", a.GRPCAddr(), demoURL, mcpURL, keyPath, nil)
	waitTouchpointActive(t, a, "tp-fake")

	if err := a.Gov.EngageEstop("global", "", "tester", "test estop"); err != nil {
		t.Fatal(err)
	}
	s.CreateAlert("e1", 1, "svc")
	waitUntil(t, 5*time.Second, "trigger blocked by estop", func() bool {
		return a.Funnel.Snapshot()["estop_blocked"] >= 1
	})
	time.Sleep(300 * time.Millisecond)
	if rec.Count() != 0 {
		t.Fatalf("estop must block new tasks, got %d", rec.Count())
	}
	if got := a.Gateway.Status().Stats.EventsAccepted; got != 1 {
		t.Fatalf("event should still be ingested during estop, accepted=%d", got)
	}

	if err := a.Gov.ReleaseEstop("global", "", "tester"); err != nil {
		t.Fatal(err)
	}
	s.CreateAlert("e2", 1, "svc")
	waitUntil(t, 6*time.Second, "trigger resumed after estop release", func() bool {
		return rec.Count() == 1
	})
}
