package tests

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"agentos/core/app"
	"agentos/core/config"
	"agentos/core/pipeline"
	"agentos/core/store"
	pgstore "agentos/core/store/postgres"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestMS10ReworkDispatcherLeaseFence(t *testing.T) {
	stA, stB := ms10OpenTwoPGStores(t)
	for i := int64(1); i <= 3; i++ {
		res, err := stA.AppendEvent("tp-fake", &pb.Event{
			EventId: "evt-fence-" + time.Now().Format("150405.000000") + "-" + string(rune('0'+i)),
			Source:  "src-fence", Cursor: i, EventType: "src.created", TouchpointId: "tp-fake", DedupKey: "dedup-fence-" + string(rune('0'+i)),
		}, time.Now().UnixMilli(), 60000)
		if err != nil || res.Duplicate {
			t.Fatalf("append event %d: res=%+v err=%v", i, res, err)
		}
	}
	consumerName := "consumer_fence_test"
	dispA := pipeline.NewDispatcher(stA, nil)
	dispA.SetLease("owner-a", 300*time.Millisecond)
	firstA := make(chan uint64, 1)
	releaseA := make(chan struct{})
	consA := &ms10TestConsumer{name: consumerName, firstSeq: firstA, release: releaseA, failAfter: true}
	dispA.Register(consA)
	if err := dispA.Start(context.Background()); err != nil {
		t.Fatalf("start dispatcher A: %v", err)
	}
	t.Cleanup(dispA.Stop)
	select {
	case <-firstA:
	case <-time.After(5 * time.Second):
		t.Fatal("dispatcher A did not start handling first event")
	}
	poolA := stA.Backend().(*pgstore.Backend).Pool()
	if _, err := poolA.Exec(context.Background(), `UPDATE consumer_leases SET owner = $2, expires_at = floor(extract(epoch from clock_timestamp())*1000)::bigint + 60000 WHERE name = $1`, consumerName, "owner-b"); err != nil {
		t.Fatalf("steal lease row: %v", err)
	}
	dispB := pipeline.NewDispatcher(stB, nil)
	dispB.SetLease("owner-b", 600*time.Millisecond)
	consB := &ms10TestConsumer{name: consumerName}
	dispB.Register(consB)
	if err := dispB.Start(context.Background()); err != nil {
		t.Fatalf("start dispatcher B: %v", err)
	}
	t.Cleanup(dispB.Stop)
	waitUntil(t, 6*time.Second, "dispatcher B takes over and consumes all events", func() bool {
		cur, err := stB.GetConsumerCursor(consumerName)
		return err == nil && cur == 3 && consB.Calls() == 3
	})
	close(releaseA)
	time.Sleep(700 * time.Millisecond)
	curA, err := stA.GetConsumerCursor(consumerName)
	if err != nil {
		t.Fatalf("read cursor: %v", err)
	}
	if curA != 3 {
		t.Fatalf("stale owner A overwrote consumer cursor: got %d want 3", curA)
	}
	if calls := consA.Calls(); calls != 1 {
		t.Fatalf("stale owner A continued handling after lease loss: calls=%d want 1", calls)
	}
}

func TestMS10ReworkFunnelAtomicPreemption(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Triggers[0].Source = "src-funnel-race"
	cfg.Triggers[0].EventType = "src.created"
	cfg.Triggers[0].SourceTouchpoint = "tp-funnel-race"
	cfg.Funnel.Rules = []config.FunnelRule{{ID: "pass-funnel", Source: "src-funnel-race", EventType: "src.created"}}
	stA, stB := ms10OpenTwoPGStores(t)
	release := make(chan struct{})
	starter := &ms10BlockingStarter{release: release}
	consA := ms10FunnelFixture(t, stA, starter, cfg)
	consB := ms10FunnelFixture(t, stB, starter, cfg)
	ev := &pb.Event{
		EventId: "evt-funnel-race", Source: "src-funnel-race", Cursor: 1, EventType: "src.created",
		TouchpointId: "tp-funnel-race", DedupKey: "dedup-funnel-race", Sensitivity: "S1", TraceId: "trace-funnel-race",
	}
	rec := &store.EventRecord{Seq: 1, ReceivedAtMs: time.Now().UnixMilli()}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, c := range []*app.FunnelConsumer{consA, consB} {
		wg.Add(1)
		go func(c *app.FunnelConsumer) {
			defer wg.Done()
			errs <- c.Handle(context.Background(), rec, ev)
		}(c)
	}
	select {
	case err := <-errs:
		if err != nil {
			close(release)
			wg.Wait()
			t.Fatalf("funnel handle returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		close(release)
		wg.Wait()
		t.Fatal("funnel preemption loser did not return while claim holder was blocked")
	}
	got := starter.count.Load()
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("funnel handle returned error: %v", err)
		}
	}
	if got != 1 {
		t.Fatalf("concurrent funnel consumers both preempted same dedup key: starters=%d want 1", got)
	}
	starter2 := &ms10BlockingStarter{}
	starter2.failOnce.Store(true)
	consC := ms10FunnelFixture(t, stA, starter2, cfg)
	evFail := &pb.Event{
		EventId: "evt-funnel-fail", Source: "src-funnel-race", Cursor: 2, EventType: "src.created",
		TouchpointId: "tp-funnel-race", DedupKey: "dedup-funnel-fail", Sensitivity: "S1", TraceId: "trace-funnel-fail",
	}
	recFail := &store.EventRecord{Seq: 2, ReceivedAtMs: time.Now().UnixMilli()}
	if err := consC.Handle(context.Background(), recFail, evFail); err == nil {
		t.Fatal("expected transient starter failure")
	}
	if err := consC.Handle(context.Background(), recFail, evFail); err != nil {
		t.Fatalf("retry after claim release failed: %v", err)
	}
	if err := consC.Handle(context.Background(), recFail, evFail); err != nil {
		t.Fatalf("duplicate replay handle failed: %v", err)
	}
	if got := starter2.count.Load(); got != 2 {
		t.Fatalf("claim release/replay starter calls=%d want 2", got)
	}
}

func TestMS10ReworkRelayAuth(t *testing.T) {
	redisAddr := "127.0.0.1:6379"
	ms10CheckRedis(t, redisAddr)
	ctx := context.Background()
	client := redis.NewClient(&redis.Options{Addr: redisAddr})
	t.Cleanup(func() { _ = client.Close() })
	prefix := "ms10-relay-auth-" + time.Now().Format("150405.000000") + ":"
	t.Setenv("AGENTOS_RELAY_SECRET", "test-relay-secret-value")
	_ = ms10RelayGateway(t, "owner-inst", prefix)

	fakeResp := prefix + "relay:resp:forged-peer"
	ps := client.Subscribe(ctx, fakeResp)
	t.Cleanup(func() { _ = ps.Close() })
	if _, err := ps.Receive(ctx); err != nil {
		t.Fatalf("subscribe fake response channel: %v", err)
	}
	forgedRaw, err := json.Marshal(map[string]any{
		"id": "forged-1", "from": "forged-peer", "to": "owner-inst",
		"kind": "skill", "tpid": "tp-missing", "payload": []byte("{}"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Publish(ctx, prefix+"relay:req:owner-inst", forgedRaw).Err(); err != nil {
		t.Fatalf("publish forged relay request: %v", err)
	}
	select {
	case m := <-ps.Channel():
		t.Fatalf("unsigned relay request was accepted and answered: %s", m.Payload)
	case <-time.After(600 * time.Millisecond):
	}

	caller := ms10RelayGateway(t, "caller-inst", prefix)
	if err := client.Set(ctx, prefix+"relay:owner:tp-relay-test", "peer-inst|conn-1", 10*time.Second).Err(); err != nil {
		t.Fatalf("set relay owner: %v", err)
	}
	peerReqCh := prefix + "relay:req:peer-inst"
	peerSub := client.Subscribe(ctx, peerReqCh)
	t.Cleanup(func() { _ = peerSub.Close() })
	if _, err := peerSub.Receive(ctx); err != nil {
		t.Fatalf("subscribe peer request channel: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		callCtx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
		defer cancel()
		_, derr := caller.DescribeSkill(callCtx, "tp-relay-test", "alert-triage", "", "trace-relay-auth")
		done <- derr
	}()
	select {
	case msg := <-peerSub.Channel():
		var req map[string]any
		if err := json.Unmarshal([]byte(msg.Payload), &req); err != nil {
			t.Fatalf("decode relay request: %v", err)
		}
		if mac, _ := req["mac"].(string); mac == "" {
			t.Errorf("relay request has no sender MAC")
		}
		id, _ := req["id"].(string)
		forgedResp, _ := json.Marshal(map[string]any{"id": id, "payload": []byte("{bad")})
		if id != "" {
			if err := client.Publish(ctx, prefix+"relay:resp:caller-inst", forgedResp).Err(); err != nil {
				t.Fatalf("publish forged response: %v", err)
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("relay request not published to peer channel")
	}
	derr := <-done
	if derr == nil || (!strings.Contains(derr.Error(), "deadline") && !strings.Contains(derr.Error(), "relay timeout") && !strings.Contains(derr.Error(), "touchpoint_unavailable")) {
		t.Fatalf("forged unsigned relay response was accepted: err=%v", derr)
	}

	cfg := baseCoreConfig(t)
	cfg.Storage.Driver = "bbolt"
	cfg.Registry.Driver = "redis"
	cfg.Registry.Redis.AddrEnv = "AGENTOS_REDIS_ADDR"
	cfg.Registry.Redis.Prefix = prefix
	t.Setenv("AGENTOS_REDIS_ADDR", redisAddr)
	t.Setenv("AGENTOS_RELAY_SECRET", "")
	cfg.ApplyDefaults()
	a, aerr := app.New(cfg, app.Options{TemporalDisabled: true, ControlDisabled: true})
	if aerr == nil {
		a.Stop()
		t.Fatal("redis relay without credential must refuse startup")
	}
}

func TestMS10ReworkDispatcherLeaseLossCancelsInflight(t *testing.T) {
	stA, stB := ms10OpenTwoPGStores(t)
	ev := &pb.Event{
		EventId: "evt-cancel-" + time.Now().Format("150405.000000"),
		Source:  "src-cancel", Cursor: 1, EventType: "src.created",
		TouchpointId: "tp-cancel", DedupKey: "dedup-cancel", Sensitivity: "S1", TraceId: "trace-cancel",
	}
	res, err := stA.AppendEvent(ev.TouchpointId, ev, time.Now().UnixMilli(), 60000)
	if err != nil || res.Duplicate || res.Record == nil || res.Record.Seq != 1 {
		t.Fatalf("append event: res=%+v err=%v", res, err)
	}
	consumerName := "consumer_lease_cancel_test"
	tracker := newMS10EffectTracker()
	firstA := make(chan uint64, 1)
	canceledA := make(chan error, 1)
	consA := &ms10LeaseCancelConsumer{
		name: consumerName, tracker: tracker, started: firstA, canceled: canceledA,
		block: make(chan struct{}),
	}
	dispA := pipeline.NewDispatcher(stA, nil)
	dispA.SetLease("owner-a", 300*time.Millisecond)
	dispA.Register(consA)
	if err := dispA.Start(context.Background()); err != nil {
		t.Fatalf("start dispatcher A: %v", err)
	}
	t.Cleanup(dispA.Stop)
	select {
	case seq := <-firstA:
		if seq != 1 {
			t.Fatalf("first event seq=%d want 1", seq)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("dispatcher A did not start handling event")
	}
	poolA := stA.Backend().(*pgstore.Backend).Pool()
	if _, err := poolA.Exec(context.Background(), `UPDATE consumer_leases SET owner = $2, expires_at = floor(extract(epoch from clock_timestamp())*1000)::bigint + 60000 WHERE name = $1`, consumerName, "owner-b"); err != nil {
		t.Fatalf("steal lease row: %v", err)
	}
	start := time.Now()
	select {
	case cerr := <-canceledA:
		if !errors.Is(cerr, context.Canceled) {
			t.Fatalf("in-flight handle returned %v want context.Canceled", cerr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight handle context was not canceled after lease loss")
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("in-flight context cancellation took %v", elapsed)
	}
	if got := tracker.effectCount(1); got != 0 {
		t.Fatalf("canceled owner applied side effect: count=%d", got)
	}
	if cur, err := stA.GetConsumerCursor(consumerName); err != nil || cur != 0 {
		t.Fatalf("canceled owner advanced cursor=%d err=%v", cur, err)
	}
	dispB := pipeline.NewDispatcher(stB, nil)
	dispB.SetLease("owner-b", 600*time.Millisecond)
	consB := &ms10LeaseCancelConsumer{name: consumerName, tracker: tracker}
	dispB.Register(consB)
	if err := dispB.Start(context.Background()); err != nil {
		t.Fatalf("start dispatcher B: %v", err)
	}
	t.Cleanup(dispB.Stop)
	waitUntil(t, 6*time.Second, "new owner completes event once", func() bool {
		cur, cerr := stB.GetConsumerCursor(consumerName)
		return cerr == nil && cur == 1 && tracker.effectCount(1) == 1
	})
	time.Sleep(400 * time.Millisecond)
	if got := tracker.effectCount(1); got != 1 {
		t.Fatalf("event side effect count=%d want 1", got)
	}
	if got := tracker.callCount(consumerName); got != 2 {
		t.Fatalf("handle calls=%d want 2", got)
	}
}
