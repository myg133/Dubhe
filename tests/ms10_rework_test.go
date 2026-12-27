package tests

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/gateway"
	"agentos/core/governance"
	"agentos/core/pipeline"
	"agentos/core/registry"
	"agentos/core/store"
	pgstore "agentos/core/store/postgres"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type ms10GovPair struct {
	a   *governance.Governance
	b   *governance.Governance
	auA *audit.Logger
	auB *audit.Logger
	kp  *sign.KeyPair
}

func ms10OpenGovPair(t *testing.T, mutate func(*config.Config)) ms10GovPair {
	t.Helper()
	dsn := resetMS10Postgres(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stA, err := pgstore.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres store A: %v", err)
	}
	t.Cleanup(func() { _ = stA.Close() })
	stB, err := pgstore.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres store B: %v", err)
	}
	t.Cleanup(func() { _ = stB.Close() })
	cfg := baseCoreConfig(t)
	cfg.Approvers.Allowed = []string{"approver-a", "approver-b", "approver-c"}
	if mutate != nil {
		mutate(cfg)
	}
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	reg := registry.New()
	auA := audit.New(stA)
	auB := audit.New(stB)
	return ms10GovPair{
		a:   governance.New(cfg, kp, stA, auA, reg),
		b:   governance.New(cfg, kp, stB, auB, reg),
		auA: auA,
		auB: auB,
		kp:  kp,
	}
}

func ms10ApprovalReq(tool string, required int) *governance.ApprovalRequirement {
	return &governance.ApprovalRequirement{
		ToolName: tool, ArgsDigest: "sha256:" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		IdempotencyKey: "idem-" + tool, SideEffect: "IRREVERSIBLE_WRITE", RequiredApprovals: required,
		Risk: "high", Summary: "rework approval test", Rollback: "none",
	}
}

func ms10AuditDecisionCount(t *testing.T, au *audit.Logger, ticketID, decision string) int {
	t.Helper()
	recs, err := au.List(0)
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	n := 0
	for _, r := range recs {
		if r.ApprovalTicketID == ticketID && r.Decision == decision {
			n++
		}
	}
	return n
}

func TestMS10ReworkApprovalAtomicCrossInstance(t *testing.T) {
	pair := ms10OpenGovPair(t, nil)
	for i := 0; i < 4; i++ {
		id, err := pair.a.CreateApproval("task-same", "run-1", "step-1", "tp-x", "requester", "it-ops", "p@v1", "trace-same", ms10ApprovalReq("tool-same", 1))
		if err != nil {
			t.Fatalf("create approval: %v", err)
		}
		start := make(chan struct{})
		errs := make(chan error, 2)
		finals := make(chan bool, 2)
		var wg sync.WaitGroup
		for _, g := range []*governance.Governance{pair.a, pair.b} {
			wg.Add(1)
			go func(g *governance.Governance) {
				defer wg.Done()
				<-start
				_, _, final, derr := g.DecideApprovalAs(id.ApprovalID, "approved", governance.ApproverIdentity{Subject: "approver-a", Roles: []string{"approver"}}, "ok")
				errs <- derr
				finals <- final
			}(g)
		}
		close(start)
		wg.Wait()
		close(errs)
		close(finals)
		success := 0
		var firstErr error
		for derr := range errs {
			if derr == nil {
				success++
			} else {
				firstErr = derr
			}
		}
		if success != 1 {
			t.Fatalf("iteration %d: same approver concurrent decisions success=%d want=1 firstErr=%v", i, success, firstErr)
		}
		finalCount := 0
		for f := range finals {
			if f {
				finalCount++
			}
		}
		if finalCount != 1 {
			t.Fatalf("iteration %d: final results=%d want=1", i, finalCount)
		}
		got, found, err := pair.a.GetApproval(id.ApprovalID)
		if err != nil || !found {
			t.Fatalf("get approval: found=%v err=%v", found, err)
		}
		if got.Status != governance.ApprovalApproved || len(got.Approvers) != 1 || len(got.Actions) != 1 || len(got.Credential) == 0 {
			t.Fatalf("approval state wrong after race: status=%s approvers=%v actions=%d credential=%d", got.Status, got.Approvers, len(got.Actions), len(got.Credential))
		}
		if n := ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "approved"); n != 1 {
			t.Fatalf("iteration %d: approved audit records=%d want=1", i, n)
		}
		if n := ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "partial_approved"); n != 0 {
			t.Fatalf("iteration %d: unexpected partial_approved audit records=%d", i, n)
		}
		cred, err := got.CredentialPB()
		if err != nil {
			t.Fatalf("decode credential: %v", err)
		}
		if err := sign.VerifyApprovalCredential(pair.kp.Public, cred); err != nil {
			t.Fatalf("credential signature invalid: %v", err)
		}
	}

	for i := 0; i < 4; i++ {
		id, err := pair.a.CreateApproval("task-two", "run-1", "step-1", "tp-x", "requester", "it-ops", "p@v1", "trace-two", ms10ApprovalReq("tool-two", 2))
		if err != nil {
			t.Fatalf("create two-approver request: %v", err)
		}
		start := make(chan struct{})
		type result struct {
			final bool
			err   error
		}
		out := make(chan result, 2)
		go func() {
			<-start
			_, _, final, derr := pair.a.DecideApprovalAs(id.ApprovalID, "approved", governance.ApproverIdentity{Subject: "approver-a", Roles: []string{"approver"}}, "ok")
			out <- result{final: final, err: derr}
		}()
		go func() {
			<-start
			_, _, final, derr := pair.b.DecideApprovalAs(id.ApprovalID, "approved", governance.ApproverIdentity{Subject: "approver-b", Roles: []string{"approver"}}, "ok")
			out <- result{final: final, err: derr}
		}()
		close(start)
		success := 0
		finalCount := 0
		var lastErr error
		for j := 0; j < 2; j++ {
			r := <-out
			if r.err == nil {
				success++
				if r.final {
					finalCount++
				}
			} else {
				lastErr = r.err
			}
		}
		if success != 2 || finalCount != 1 {
			t.Fatalf("iteration %d: two approvers success=%d final=%d want 2/1 err=%v", i, success, finalCount, lastErr)
		}
		got, found, err := pair.b.GetApproval(id.ApprovalID)
		if err != nil || !found {
			t.Fatalf("get two-approver approval: found=%v err=%v", found, err)
		}
		if got.Status != governance.ApprovalApproved || len(got.Approvers) != 2 || len(got.Actions) != 2 || len(got.Credential) == 0 {
			t.Fatalf("two-approver state wrong: status=%s approvers=%v actions=%d credential=%d", got.Status, got.Approvers, len(got.Actions), len(got.Credential))
		}
		seen := map[string]bool{}
		for _, a := range got.Approvers {
			seen[a] = true
		}
		if !seen["approver-a"] || !seen["approver-b"] {
			t.Fatalf("two-approver record lost an approver: %v", got.Approvers)
		}
		if n := ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "approved"); n != 1 {
			t.Fatalf("iteration %d: approved audit=%d want=1", i, n)
		}
		if n := ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "partial_approved"); n != 1 {
			t.Fatalf("iteration %d: partial_approved audit=%d want=1", i, n)
		}
	}

	for i := 0; i < 4; i++ {
		taskID := "task-cancel-race-" + time.Now().Format("150405.000000")
		id, err := pair.a.CreateApproval(taskID, "run-1", "step-1", "tp-x", "requester", "it-ops", "p@v1", "trace-cancel", ms10ApprovalReq("tool-cancel", 1))
		if err != nil {
			t.Fatalf("create cancel-race approval: %v", err)
		}
		start := make(chan struct{})
		decErr := make(chan error, 1)
		canceled := make(chan int, 1)
		cancelErr := make(chan error, 1)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, _, _, derr := pair.a.DecideApprovalAs(id.ApprovalID, "approved", governance.ApproverIdentity{Subject: "approver-a", Roles: []string{"approver"}}, "ok")
			decErr <- derr
		}()
		go func() {
			defer wg.Done()
			<-start
			n, cerr := pair.b.CancelOpenApprovalsForTask(taskID, "user canceled")
			canceled <- n
			cancelErr <- cerr
		}()
		close(start)
		wg.Wait()
		de := <-decErr
		ce := <-cancelErr
		n := <-canceled
		if ce != nil {
			t.Fatalf("cancel error: %v", ce)
		}
		approveWon := de == nil && n == 0
		cancelWon := de != nil && n == 1
		if approveWon == cancelWon {
			t.Fatalf("iteration %d: approve/cancel both won or both lost: decideErr=%v canceled=%d", i, de, n)
		}
		got, found, err := pair.a.GetApproval(id.ApprovalID)
		if err != nil || !found {
			t.Fatalf("get cancel-race approval: found=%v err=%v", found, err)
		}
		if approveWon {
			if got.Status != governance.ApprovalApproved || ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "approved") != 1 || ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "canceled") != 0 {
				t.Fatalf("approve winner state mismatch: status=%s", got.Status)
			}
		} else {
			if got.Status != governance.ApprovalCanceled || len(got.Credential) != 0 || ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "approved") != 0 || ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "canceled") != 1 {
				t.Fatalf("cancel winner state mismatch: status=%s credential=%d", got.Status, len(got.Credential))
			}
		}
	}

	expPair := ms10OpenGovPair(t, func(cfg *config.Config) {
		cfg.Approvers.ApprovalTTLMs = 1
	})
	expRec, err := expPair.a.CreateApproval("task-exp", "run-1", "step-1", "tp-x", "requester", "it-ops", "p@v1", "trace-exp", ms10ApprovalReq("tool-exp", 1))
	if err != nil {
		t.Fatalf("create expiring approval: %v", err)
	}
	time.Sleep(15 * time.Millisecond)
	_, _, _, e1 := expPair.a.DecideApprovalAs(expRec.ApprovalID, "approved", governance.ApproverIdentity{Subject: "approver-a", Roles: []string{"approver"}}, "ok")
	_, _, _, e2 := expPair.b.DecideApprovalAs(expRec.ApprovalID, "approved", governance.ApproverIdentity{Subject: "approver-b", Roles: []string{"approver"}}, "ok")
	if e1 == nil || e2 == nil {
		t.Fatalf("expired approval decisions must fail: e1=%v e2=%v", e1, e2)
	}
	gotExp, found, err := expPair.b.GetApproval(expRec.ApprovalID)
	if err != nil || !found {
		t.Fatalf("get expired approval: found=%v err=%v", found, err)
	}
	if gotExp.Status != governance.ApprovalExpired || len(gotExp.Credential) != 0 || len(gotExp.Approvers) != 0 {
		t.Fatalf("expired approval state mismatch: status=%s cred=%d approvers=%v", gotExp.Status, len(gotExp.Credential), gotExp.Approvers)
	}
	if n := ms10AuditDecisionCount(t, expPair.auA, expRec.ApprovalID, "approved"); n != 0 {
		t.Fatalf("expired approval produced approved audit=%d", n)
	}
}

type ms10TestConsumer struct {
	name      string
	mu        sync.Mutex
	calls     int
	firstSeq  chan uint64
	release   chan struct{}
	failAfter bool
}

func (c *ms10TestConsumer) Name() string { return c.name }

func (c *ms10TestConsumer) Handle(ctx context.Context, rec *store.EventRecord, ev *pb.Event) error {
	c.mu.Lock()
	c.calls++
	n := c.calls
	c.mu.Unlock()
	if n == 1 && c.firstSeq != nil {
		select {
		case c.firstSeq <- rec.Seq:
		default:
		}
	}
	if n == 1 && c.release != nil {
		<-c.release
	}
	if c.failAfter && n > 1 {
		return errors.New("stale batch continuation")
	}
	return nil
}

func (c *ms10TestConsumer) Calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func ms10OpenTwoPGStores(t *testing.T) (*store.Store, *store.Store) {
	t.Helper()
	dsn := resetMS10Postgres(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stA, err := pgstore.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres store A: %v", err)
	}
	t.Cleanup(func() { _ = stA.Close() })
	stB, err := pgstore.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres store B: %v", err)
	}
	t.Cleanup(func() { _ = stB.Close() })
	return stA, stB
}

func TestMS10ReworkDispatcherLeaseFence(t *testing.T) {
	stA, stB := ms10OpenTwoPGStores(t)
	for i := int64(1); i <= 3; i++ {
		res, err := stA.AppendEvent(&pb.Event{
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

type ms10BlockingStarter struct {
	count    atomic.Int64
	startSeq atomic.Int64
	release  chan struct{}
	failOnce atomic.Bool
}

func (s *ms10BlockingStarter) StartTask(ctx context.Context, req funnel.TaskStartRequest) (string, error) {
	n := s.count.Add(1)
	if s.failOnce.CompareAndSwap(true, false) {
		return "", errors.New("transient starter failure")
	}
	if s.release != nil {
		s.startSeq.CompareAndSwap(0, n)
		<-s.release
	}
	return "task-starter-" + time.Now().Format("150405.000000"), nil
}

func ms10FunnelFixture(t *testing.T, st *store.Store, starter funnel.TaskStarter, cfg *config.Config) *app.FunnelConsumer {
	t.Helper()
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	au := audit.New(st)
	reg := registry.New()
	gov := governance.New(cfg, kp, st, au, reg)
	ev := funnel.New(cfg.Funnel)
	trig := funnel.NewTriggerEngine(cfg.Triggers, gov, au, ev, starter)
	return app.NewFunnelConsumer(st, ev, trig)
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
	time.Sleep(400 * time.Millisecond)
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

func ms10RelayGateway(t *testing.T, instanceID, prefix string) *gateway.Gateway {
	t.Helper()
	cfg := baseCoreConfig(t)
	cfg.GRPCListen = freeAddr(t)
	cfg.Security.Transport.Mode = "dev_plaintext"
	st := openMS10BoltStore(t)
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	au := audit.New(st)
	reg := registry.New()
	gov := governance.New(cfg, kp, st, au, reg)
	disp := pipeline.NewDispatcher(st, nil)
	gw := gateway.New(cfg, kp, st, reg, au, disp, gov)
	gw.SetRelay(gateway.RelayConfig{
		Addr: "127.0.0.1:6379", Prefix: prefix, InstanceID: instanceID,
		LeaseTTL: time.Second,
	})
	if err := gw.Start(context.Background()); err != nil {
		t.Fatalf("start relay gateway: %v", err)
	}
	t.Cleanup(gw.Stop)
	return gw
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

func TestMS10ReworkRegistryLeaseRebuildAndConnGuard(t *testing.T) {
	redisAddr := "127.0.0.1:6379"
	ms10CheckRedis(t, redisAddr)
	prefix := "ms10-registry-rework-" + time.Now().Format("150405.000000") + ":"
	reg, err := registry.NewRedis(redisAddr, "", 0, prefix, 400*time.Millisecond)
	if err != nil {
		t.Fatalf("create redis registry: %v", err)
	}
	info := &registry.TouchpointInfo{
		TouchpointID: "tp-reg-rework", OwnerDept: "it-ops", Scope: "dept-private",
		Connected: true, ConnectionID: "conn-1", RegisteredAtMs: time.Now().UnixMilli(),
		Tools: map[string]*pb.ToolContract{},
	}
	if err := reg.Register(info); err != nil {
		t.Fatalf("register touchpoint: %v", err)
	}
	client := redis.NewClient(&redis.Options{Addr: redisAddr})
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Del(context.Background(), prefix+"tp:"+info.TouchpointID).Err(); err != nil {
		t.Fatalf("delete registry key: %v", err)
	}
	if err := reg.RefreshLease(info.TouchpointID, 300*time.Millisecond); err != nil {
		t.Fatalf("refresh lease: %v", err)
	}
	got, ok := reg.Get(info.TouchpointID)
	if !ok || got == nil {
		t.Fatalf("refreshLease did not rebuild missing registry key")
	}
	if !got.Connected || got.ConnectionID != "conn-1" {
		t.Fatalf("rebuilt registry entry wrong: connected=%v conn=%s", got.Connected, got.ConnectionID)
	}
	reg2, err := registry.NewRedis(redisAddr, "", 0, prefix, 400*time.Millisecond)
	if err != nil {
		t.Fatalf("create second redis registry: %v", err)
	}
	info2 := *info
	info2.ConnectionID = "conn-2"
	info2.RegisteredAtMs = info.RegisteredAtMs + 1000
	if err := reg2.Register(&info2); err != nil {
		t.Fatalf("register second connection: %v", err)
	}
	if err := reg.SetConnected(info.TouchpointID, false, "conn-1"); err != nil {
		t.Fatalf("stale disconnect: %v", err)
	}
	got2, ok := reg.Get(info.TouchpointID)
	if !ok || !got2.Connected || got2.ConnectionID != "conn-2" {
		t.Fatalf("stale conn-1 disconnect overwrote conn-2: ok=%v info=%+v", ok, got2)
	}
	if err := reg2.SetConnected(info.TouchpointID, false, "conn-2"); err != nil {
		t.Fatalf("owner disconnect: %v", err)
	}
	got3, ok := reg.Get(info.TouchpointID)
	if !ok || got3.Connected || got3.ConnectionID != "" {
		t.Fatalf("owner disconnect did not clear connection: ok=%v info=%+v", ok, got3)
	}
}

func TestMS10ReworkRegistryRegisterGuard(t *testing.T) {
	redisAddr := "127.0.0.1:6379"
	ms10CheckRedis(t, redisAddr)
	prefix := "ms10-register-guard-" + time.Now().Format("150405.000000") + ":"
	regA, err := registry.NewRedis(redisAddr, "", 0, prefix, 2*time.Second)
	if err != nil {
		t.Fatalf("create registry A: %v", err)
	}
	regB, err := registry.NewRedis(redisAddr, "", 0, prefix, 2*time.Second)
	if err != nil {
		t.Fatalf("create registry B: %v", err)
	}
	base := time.Now().UnixMilli()
	infoA := &registry.TouchpointInfo{
		TouchpointID: "tp-register-guard", OwnerDept: "it-ops", Scope: "dept-private",
		Connected: true, ConnectionID: "conn-1", RegisteredAtMs: base,
		Tools: map[string]*pb.ToolContract{},
	}
	if err := regA.Register(infoA); err != nil {
		t.Fatalf("register conn-1: %v", err)
	}
	infoB := *infoA
	infoB.ConnectionID = "conn-2"
	infoB.RegisteredAtMs = base + 1000
	if err := regB.Register(&infoB); err != nil {
		t.Fatalf("register conn-2: %v", err)
	}
	got, ok := regB.Get(infoA.TouchpointID)
	if !ok || !got.Connected || got.ConnectionID != "conn-2" {
		t.Fatalf("conn-2 register not visible: ok=%v info=%+v", ok, got)
	}
	stale := *infoA
	staleErr := regA.Register(&stale)
	got2, ok := regA.Get(infoA.TouchpointID)
	if !ok || !got2.Connected || got2.ConnectionID != "conn-2" {
		t.Fatalf("stale conn-1 register overwrote conn-2: staleErr=%v info=%+v", staleErr, got2)
	}
	if staleErr == nil {
		t.Fatalf("stale conn-1 register was not rejected")
	}
	if !errors.Is(staleErr, registry.ErrStaleConnection) {
		t.Fatalf("stale conn-1 register error does not wrap ErrStaleConnection: %v", staleErr)
	}
	if err := regB.SetConnected(infoA.TouchpointID, false, "conn-2"); err != nil {
		t.Fatalf("disconnect conn-2: %v", err)
	}
	got3, ok := regA.Get(infoA.TouchpointID)
	if !ok || got3.Connected || got3.ConnectionID != "" {
		t.Fatalf("conn-2 disconnect did not clear entry: ok=%v info=%+v", ok, got3)
	}
}

func TestMS10ReworkRegistryRefreshLeaseMissing(t *testing.T) {
	redisAddr := "127.0.0.1:6379"
	ms10CheckRedis(t, redisAddr)
	prefix := "ms10-refresh-missing-" + time.Now().Format("150405.000000") + ":"
	reg, err := registry.NewRedis(redisAddr, "", 0, prefix, time.Second)
	if err != nil {
		t.Fatalf("create registry: %v", err)
	}
	if err := reg.RefreshLease("tp-never-registered", 500*time.Millisecond); err == nil {
		t.Fatalf("refreshLease with missing key and no local record returned nil error")
	}
}

type ms10EffectTracker struct {
	mu      sync.Mutex
	effects map[uint64]int
	calls   map[string]int
}

func newMS10EffectTracker() *ms10EffectTracker {
	return &ms10EffectTracker{effects: map[uint64]int{}, calls: map[string]int{}}
}

func (t *ms10EffectTracker) addEffect(seq uint64) {
	t.mu.Lock()
	t.effects[seq]++
	t.mu.Unlock()
}

func (t *ms10EffectTracker) recordCall(name string) {
	t.mu.Lock()
	t.calls[name]++
	t.mu.Unlock()
}

func (t *ms10EffectTracker) effectCount(seq uint64) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.effects[seq]
}

func (t *ms10EffectTracker) callCount(name string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls[name]
}

type ms10LeaseCancelConsumer struct {
	name     string
	tracker  *ms10EffectTracker
	started  chan uint64
	canceled chan error
	block    chan struct{}
	mu       sync.Mutex
	calls    int
}

func (c *ms10LeaseCancelConsumer) Name() string { return c.name }

func (c *ms10LeaseCancelConsumer) Handle(ctx context.Context, rec *store.EventRecord, ev *pb.Event) error {
	c.mu.Lock()
	c.calls++
	call := c.calls
	c.mu.Unlock()
	c.tracker.recordCall(c.name)
	if call == 1 && c.started != nil {
		select {
		case c.started <- rec.Seq:
		default:
		}
	}
	if call == 1 && c.block != nil {
		select {
		case <-ctx.Done():
			if c.canceled != nil {
				select {
				case c.canceled <- ctx.Err():
				default:
				}
			}
			return ctx.Err()
		case <-c.block:
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.tracker.addEffect(rec.Seq)
	return nil
}

func TestMS10ReworkDispatcherLeaseLossCancelsInflight(t *testing.T) {
	stA, stB := ms10OpenTwoPGStores(t)
	ev := &pb.Event{
		EventId: "evt-cancel-" + time.Now().Format("150405.000000"),
		Source:  "src-cancel", Cursor: 1, EventType: "src.created",
		TouchpointId: "tp-cancel", DedupKey: "dedup-cancel", Sensitivity: "S1", TraceId: "trace-cancel",
	}
	res, err := stA.AppendEvent(ev, time.Now().UnixMilli(), 60000)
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

func TestMS10ReworkMemoryRegistryRegisterGuard(t *testing.T) {
	reg := registry.New()
	base := time.Now().UnixMilli()
	info := &registry.TouchpointInfo{
		TouchpointID: "tp-memory-guard", OwnerDept: "it-ops", Scope: "dept-private",
		Connected: true, ConnectionID: "conn-1", RegisteredAtMs: base,
		Tools: map[string]*pb.ToolContract{},
	}
	if err := reg.Register(info); err != nil {
		t.Fatalf("register conn-1: %v", err)
	}
	newer := *info
	newer.ConnectionID = "conn-2"
	newer.RegisteredAtMs = base + 1000
	if err := reg.Register(&newer); err != nil {
		t.Fatalf("register conn-2: %v", err)
	}
	stale := *info
	staleErr := reg.Register(&stale)
	got, ok := reg.Get(info.TouchpointID)
	if !ok || got == nil || !got.Connected || got.ConnectionID != "conn-2" {
		t.Fatalf("stale conn-1 register overwrote conn-2: staleErr=%v info=%+v", staleErr, got)
	}
	if staleErr == nil {
		t.Fatal("stale conn-1 register was not rejected")
	}
	if !errors.Is(staleErr, registry.ErrStaleConnection) {
		t.Fatalf("stale register error does not wrap ErrStaleConnection: %v", staleErr)
	}
	if !strings.Contains(staleErr.Error(), "stale connection") {
		t.Fatalf("stale register error missing stale connection marker: %v", staleErr)
	}
	same := newer
	same.RegisteredAtMs = base - 500
	if err := reg.Register(&same); err != nil {
		t.Fatalf("same connection refresh rejected: %v", err)
	}
	if err := reg.SetConnected(info.TouchpointID, false, "conn-2"); err != nil {
		t.Fatalf("disconnect conn-2: %v", err)
	}
	if err := reg.Register(&stale); err != nil {
		t.Fatalf("register conn-1 after conn-2 disconnected: %v", err)
	}
	got2, ok := reg.Get(info.TouchpointID)
	if !ok || got2 == nil || !got2.Connected || got2.ConnectionID != "conn-1" {
		t.Fatalf("register after disconnect not applied: info=%+v", got2)
	}
}

func TestMS10ReworkGatewayStaleRegisterDecision(t *testing.T) {
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-stale-register", OwnerDept: "it-ops", Scope: "shared",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, _ := startCore(t, cfg)
	if err := a.Registry.Register(&registry.TouchpointInfo{
		TouchpointID: "tp-stale-register", OwnerDept: "it-ops", Scope: "shared",
		PublicKey: tpKeys.Public, Connected: true, ConnectionID: "conn-newer",
		RegisteredAtMs: time.Now().UnixMilli() + 60000,
		Tools:          map[string]*pb.ToolContract{},
	}); err != nil {
		t.Fatalf("seed newer registry record: %v", err)
	}
	f := dialFakeTP(t, a.GRPCAddr(), "tp-stale-register", tpKeys)
	if w := f.sendHello("tp.v1"); !w.Accepted {
		t.Fatalf("hello rejected: %s", w.RejectReason)
	}
	ack := f.sendRegister(testManifest(t, tpKeys, "tp-stale-register"))
	if ack.Accepted {
		t.Fatal("stale connection registration was accepted")
	}
	if !strings.Contains(ack.Reason, "stale connection") {
		t.Fatalf("stale rejection reason=%q does not identify stale connection", ack.Reason)
	}
	if strings.Contains(ack.Reason, "registry unavailable") {
		t.Fatalf("stale rejection reason=%q mislabeled registry unavailable", ack.Reason)
	}
	var staleRecords []audit.Record
	var otherDecisions []string
	waitUntil(t, 3*time.Second, "register_stale audit record", func() bool {
		recs, lerr := a.Audit.List(0)
		if lerr != nil {
			return false
		}
		staleRecords = staleRecords[:0]
		otherDecisions = otherDecisions[:0]
		for _, rec := range recs {
			if rec.TouchpointID != "tp-stale-register" {
				continue
			}
			if rec.Decision == "register_stale" {
				staleRecords = append(staleRecords, rec)
			}
			if rec.Decision == "register_rejected" || rec.Decision == "register_unavailable" || rec.Decision == "touchpoint_registered" {
				otherDecisions = append(otherDecisions, rec.Decision+":"+rec.Detail)
			}
		}
		return len(staleRecords) == 1
	})
	if len(otherDecisions) != 0 {
		t.Fatalf("unexpected register audit decisions: %v", otherDecisions)
	}
	if !strings.Contains(staleRecords[0].Detail, "stale connection") || strings.Contains(staleRecords[0].Detail, "registry unavailable") {
		t.Fatalf("register_stale audit detail=%q wrong classification", staleRecords[0].Detail)
	}
	if info, ok := a.Registry.Get("tp-stale-register"); !ok || info == nil || !info.Connected || info.ConnectionID != "conn-newer" {
		t.Fatalf("stale registration altered newer record: info=%+v", info)
	}
}
