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
	"agentos/core/governance"
	"agentos/core/pipeline"
	"agentos/shared/sign"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestMS02StrictCreditWindow(t *testing.T) {
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator("tp-strict")(cfg)
	cfg.Credit = config.CreditConfig{Window: 2, LowWatermark: 1, HighWatermark: 2, RetryAfterMs: 10}
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-strict", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, _ := startCore(t, cfg)
	demoURL, mcpURL, s := startDemoEnv(t)
	tp := startRealTouchpoint(t, "tp-strict", a.GRPCAddr(), demoURL, mcpURL, keyPath, nil)
	waitTouchpointActive(t, a, "tp-strict")

	a.Dispatcher.Pause(pipeline.ConsumerFunnel)
	for i := 1; i <= 6; i++ {
		s.CreateAlert(fmt.Sprintf("strict-%d", i), 3, "svc")
	}
	waitUntil(t, 8*time.Second, "credit tightened to pause after strict window", func() bool {
		gs := a.Gateway.Status()
		return gs.CreditAction == "pause" && gs.Credit == 0 && gs.Stats.EventsAccepted >= 2
	})
	time.Sleep(400 * time.Millisecond)
	gs := a.Gateway.Status()
	if gs.Stats.EventsAccepted != 2 {
		t.Fatalf("strict credit window: expected exactly 2 accepted events while paused, got %d", gs.Stats.EventsAccepted)
	}
	var consumed, granted int64
	for _, c := range gs.Connections {
		if c.TouchpointID == "tp-strict" {
			consumed = c.CreditConsumed
			granted = c.CreditGranted
		}
	}
	if consumed != 2 || granted != 2 {
		t.Fatalf("incremental credit accounting mismatch: granted=%d consumed=%d", granted, consumed)
	}
	st := tp.Status()
	if st.Credit != 0 {
		t.Fatalf("touchpoint credit should be 0 when paused, got %d", st.Credit)
	}
	if st.UnackedQueue != 4 {
		t.Fatalf("expected 4 events queued at touchpoint, got %d", st.UnackedQueue)
	}

	a.Dispatcher.Resume(pipeline.ConsumerFunnel)
	waitUntil(t, 10*time.Second, "all six events delivered after credit grants", func() bool {
		gs := a.Gateway.Status()
		st := tp.Status()
		return gs.Stats.EventsAccepted == 6 && gs.Backlog == 0 && gs.CreditAction == "normal" && st.UnackedQueue == 0
	})
	acked, _ := a.Store.AckedCursors("tp-strict")
	if acked["alerting"] != 6 {
		t.Fatalf("acked cursor should be 6 after drain, got %d", acked["alerting"])
	}
}

func TestMS02MultiSourceFairness(t *testing.T) {
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.Credit = config.CreditConfig{Window: 2, LowWatermark: 1, HighWatermark: 2, RetryAfterMs: 10}
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-fair", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, _ := startCore(t, cfg)
	demoURL, mcpURL, _ := startDemoEnv(t)
	dir := t.TempDir()
	tcfg := &touchpoint.Config{
		TouchpointID: "tp-fair", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: a.GRPCAddr(), DataDir: dir, KeyFile: keyPath,
		MCPServerURL: mcpURL, MCPServerName: "alerting-test",
		MCPTimeoutMs: 3000, HeartbeatIntervalMs: 120, PollIntervalMs: 30,
		ReconnectMinMs: 200, ReconnectMaxMs: 400, MaxUnackedQueue: 64,
		PEPPolicyVersion: "pep.v1", EventLogMaxEvents: 200,
		Sources: []touchpoint.SourceConfig{
			{Source: "a-source", Kind: "none", URL: demoURL, SchemaID: "a-source", SchemaVersion: "1", PriorityDefault: "NORMAL", Sensitivity: "S1"},
			{Source: "z-source", Kind: "none", URL: demoURL, SchemaID: "z-source", SchemaVersion: "1", PriorityDefault: "NORMAL", Sensitivity: "S1"},
		},
		Skills: touchpoint.SkillConfig{
			SourceDir: filepath.Join("..", "demo", "skills"),
			StoreDir:  filepath.Join(dir, "skills"),
			Current:   map[string]string{"alert-triage": "1.0.0"},
		},
		ToolContracts: map[string]touchpoint.ToolContractConfig{
			"alerting.list_alerts":  {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.get_alert":    {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.get_ticket":   {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.ack_ticket":   {Permissions: []string{"alerting.ticket.ack"}, Sensitivity: "S1", Rollback: "manual reopen"},
			"alerting.close_ticket": {Permissions: []string{"alerting.ticket.close"}, Sensitivity: "S1", Rollback: "none"},
		},
		Transport: touchpoint.TransportConfig{Mode: "dev_plaintext"},
	}
	tcfg.ApplyDefaults()
	if err := tcfg.Validate(); err != nil {
		t.Fatalf("touchpoint config: %v", err)
	}
	tp, err := touchpoint.New(tcfg)
	if err != nil {
		t.Fatalf("new touchpoint: %v", err)
	}
	for _, src := range []string{"a-source", "z-source"} {
		for i := 1; i <= 4; i++ {
			source := src
			idx := i
			_, _, err := tp.Store().AppendEvent(source, func(cursor int64) (*pb.Event, error) {
				payload, _ := json.Marshal(map[string]any{"i": idx})
				return &pb.Event{
					EventId: fmt.Sprintf("evt-%s-%d", source, idx), TouchpointId: "tp-fair", Source: source,
					SchemaId: source, SchemaVersion: "1", DedupKey: fmt.Sprintf("dk-%s-%d", source, idx),
					Priority: pb.Event_HIGH, Sensitivity: "S1", OccurredAtMs: time.Now().UnixMilli(),
					Payload: payload, TraceId: "trace-" + source, EntityId: fmt.Sprintf("%s-%d", source, idx),
					EventType: "probe.created",
				}, nil
			}, 100, 0)
			if err != nil {
				t.Fatalf("append event %s: %v", source, err)
			}
		}
	}
	a.Dispatcher.Pause(pipeline.ConsumerFunnel)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = tp.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
		_ = tp.Close()
	})
	waitTouchpointActive(t, a, "tp-fair")
	deadline := time.Now().Add(6 * time.Second)
	ok := false
	for time.Now().Before(deadline) {
		gs := a.Gateway.Status()
		acked, _ := a.Store.AckedCursors("tp-fair")
		if gs.Stats.EventsAccepted >= 2 && acked["a-source"] >= 1 && acked["z-source"] >= 1 {
			ok = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !ok {
		st := tp.Status()
		gs := a.Gateway.Status()
		acked, _ := a.Store.AckedCursors("tp-fair")
		t.Fatalf("both sources not sent: tp=%+v gateway=%+v acked=%v", st, gs, acked)
	}
	time.Sleep(300 * time.Millisecond)
	gs := a.Gateway.Status()
	if gs.Stats.EventsAccepted != 2 {
		t.Fatalf("expected exactly 2 events sent within window 2, got %d", gs.Stats.EventsAccepted)
	}
	acked, _ := a.Store.AckedCursors("tp-fair")
	if acked["a-source"] != 1 || acked["z-source"] != 1 {
		t.Fatalf("round robin fairness broken: acked=%v", acked)
	}
}

func TestMS02QueueOverflowBounded(t *testing.T) {
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.Credit = config.CreditConfig{Window: 1, LowWatermark: 1, HighWatermark: 2, RetryAfterMs: 10}
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-queue", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, _ := startCore(t, cfg)
	demoURL, mcpURL, s := startDemoEnv(t)
	tp := startRealTouchpoint(t, "tp-queue", a.GRPCAddr(), demoURL, mcpURL, keyPath, func(tc *touchpoint.Config) {
		tc.MaxUnackedQueue = 4
		tc.PollIntervalMs = 30
		tc.HeartbeatIntervalMs = 100
	})
	waitTouchpointActive(t, a, "tp-queue")
	a.Dispatcher.Pause(pipeline.ConsumerFunnel)
	for i := 1; i <= 3; i++ {
		s.CreateAlert(fmt.Sprintf("q-high-%d", i), 1, "svc")
	}
	for i := 1; i <= 8; i++ {
		s.CreateAlert(fmt.Sprintf("q-low-%d", i), 3, "svc")
	}
	waitUntil(t, 10*time.Second, "queue overflow dropped low priority events", func() bool {
		st := tp.Status()
		return (st.EventsDroppedQueue+st.EventsIncomingDropped) > 0 && st.UnackedQueue <= 4
	})
	waitUntil(t, 4*time.Second, "heartbeat reports bounded queue depth", func() bool {
		st := tp.Status()
		gs := a.Gateway.Status()
		for _, c := range gs.Connections {
			if c.TouchpointID == "tp-queue" && c.State == "active" {
				return c.QueueDepth > 0 && int(c.QueueDepth) == st.UnackedQueue && c.QueueDepth <= 4 && c.LagMs >= 0
			}
		}
		return false
	})
	st := tp.Status()
	if st.UnackedQueue > 4 {
		t.Fatalf("unacked queue not bounded: %d", st.UnackedQueue)
	}
	events, err := tp.Store().UnackedEvents()
	if err != nil {
		t.Fatal(err)
	}
	high := 0
	for _, ev := range events {
		if ev.Priority == pb.Event_HIGH || ev.Priority == pb.Event_CRITICAL {
			high++
		}
	}
	if high != 2 {
		t.Fatalf("expected 2 high priority events retained in unacked queue, got %d (queue=%d)", high, len(events))
	}
	if st.EventsDroppedQueue < 1 {
		t.Fatalf("expected dropped low priority counter, got dropped=%d incoming=%d", st.EventsDroppedQueue, st.EventsIncomingDropped)
	}
}

func TestMS02ConnectionLifecycle(t *testing.T) {
	t.Run("degraded-draining-retired", func(t *testing.T) {
		tpKeys, _ := sign.GenerateKeyPair()
		cfg := baseCoreConfig(t)
		cfg.Health = config.HealthConfig{
			DegradedLagMs: 500, DegradedQueueDepth: 3, DegradedErrorRate: 0.5, DegradedMinEvents: 4,
			RecoverLagMs: 100, RecoverQueueDepth: 1,
		}
		cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
			TouchpointID: "tp-life", OwnerDept: "it-ops", Scope: "shared",
			PublicKey: sign.EncodePublicKey(tpKeys.Public),
		}}
		a, _ := startCore(t, cfg)
		f := dialFakeTP(t, a.GRPCAddr(), "tp-life", tpKeys)
		welcome := f.sendHello("tp.v1")
		if !welcome.Accepted {
			t.Fatalf("hello rejected: %s", welcome.RejectReason)
		}
		if ack := f.sendRegister(testManifest(t, tpKeys, "tp-life")); !ack.Accepted {
			t.Fatalf("register rejected: %s", ack.Reason)
		}
		sendHB := func(lag int64, depth int32) {
			_ = f.send(&pb.TouchpointMessage{ProtocolVersion: "tp.v1", Body: &pb.TouchpointMessage_Heartbeat{Heartbeat: &pb.Heartbeat{
				ConnectionId: welcome.ConnectionId, TimestampMs: time.Now().UnixMilli(),
				LagMs: lag, QueueDepth: depth, Status: "active",
			}}})
		}
		connState := func() string {
			for _, c := range a.Gateway.Status().Connections {
				if c.TouchpointID == "tp-life" {
					return c.State
				}
			}
			return ""
		}
		sendHB(1000, 0)
		waitUntil(t, 3*time.Second, "connection degraded by lag threshold", func() bool {
			return connState() == "degraded" && a.Gateway.Status().Stats.TouchpointDegraded >= 1
		})
		tok, err := a.Gov.IssueRequesterToken(governance.TokenClaims{
			Subject: "tester", DeptID: "it-ops", Scope: []string{"svc.write", "svc.read"},
			MaxSensitivity: "S1", TouchpointID: "tp-life",
		})
		if err != nil {
			t.Fatal(err)
		}
		writeCmd := &pb.Command{
			CommandId: "cmd-deg-write", Action: "write", ToolName: "svc.write_item",
			Params: []byte(`{"id":"x"}`), IdempotencyKey: "idem-deg-write", Requester: tok,
			DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
		}
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		_, err = a.Gateway.SendCommandAndWaitReceipt(ctx, writeCmd)
		cancel()
		if err == nil || !strings.Contains(err.Error(), "touchpoint_degraded_read_only") {
			t.Fatalf("degraded write must be rejected, err=%v", err)
		}
		if a.Gateway.Status().Stats.CommandsRejectedDegraded < 1 {
			t.Fatal("expected commands_rejected_degraded counter")
		}
		sendHB(10, 0)
		waitUntil(t, 3*time.Second, "connection recovered", func() bool {
			return connState() == "active" && a.Gateway.Status().Stats.TouchpointRecovered >= 1
		})

		readCmd := &pb.Command{
			CommandId: "cmd-drain-inflight", Action: "read", ToolName: "svc.read_item",
			Params: []byte(`{"id":"x"}`), IdempotencyKey: "idem-drain-inflight", Requester: tok,
			DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
		}
		done := make(chan error, 1)
		go func() {
			cctx, ccancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer ccancel()
			_, err := a.Gateway.SendCommandAndWaitReceipt(cctx, readCmd)
			done <- err
		}()
		waitMsg := f.waitMsg(3*time.Second, func(m *pb.CoreMessage) bool {
			return m.GetCommand() != nil && m.GetCommand().GetCommandId() == "cmd-drain-inflight"
		})
		if waitMsg == nil {
			t.Fatal("inflight command not delivered")
		}
		state, ok := a.Gateway.DrainTouchpoint("tp-life")
		if !ok || state != "draining" {
			t.Fatalf("drain should enter draining with inflight command, got ok=%v state=%s", ok, state)
		}
		nextCmd := &pb.Command{
			CommandId: "cmd-after-drain", Action: "read", ToolName: "svc.read_item",
			Params: []byte(`{"id":"y"}`), IdempotencyKey: "idem-after-drain", Requester: tok,
			DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
		}
		ctx2, cancel2 := context.WithTimeout(context.Background(), 300*time.Millisecond)
		_, err = a.Gateway.SendCommandAndWaitReceipt(ctx2, nextCmd)
		cancel2()
		if err == nil || !strings.Contains(err.Error(), "touchpoint_draining") {
			t.Fatalf("new command must be rejected while draining, err=%v", err)
		}
		if a.Gateway.Status().Stats.CommandsRejectedDraining < 1 {
			t.Fatal("expected commands_rejected_draining counter")
		}
		receipt := &pb.Receipt{
			ReceiptId: "rcpt-drain-1", CommandId: readCmd.CommandId, IdempotencyKey: readCmd.IdempotencyKey,
			Decision: "allowed", Outcome: "succeeded", PolicyVersion: "pep.v1",
			TouchpointId: "tp-life", Kind: "command", StartedAtMs: time.Now().UnixMilli(), FinishedAtMs: time.Now().UnixMilli(),
		}
		if err := sign.SignReceipt(tpKeys, receipt); err != nil {
			t.Fatal(err)
		}
		if err := f.send(&pb.TouchpointMessage{ProtocolVersion: "tp.v1", Body: &pb.TouchpointMessage_Receipt{Receipt: receipt}}); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("inflight command wait failed: %v", err)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("inflight command did not complete during drain")
		}
		waitUntil(t, 3*time.Second, "connection retired after inflight receipts completed", func() bool {
			gs := a.Gateway.Status()
			if gs.Stats.TouchpointRetired < 1 {
				return false
			}
			for _, c := range gs.Connections {
				if c.TouchpointID == "tp-life" && c.State != "retired" {
					return false
				}
			}
			info, ok := a.Registry.Get("tp-life")
			return !ok || !info.Connected
		})
		waitUntil(t, 3*time.Second, "touchpoint_retired audited", func() bool {
			return indexOf(auditDecisions(t, a.Audit), "touchpoint_retired") >= 0
		})
		if info, ok := a.Registry.Get("tp-life"); ok && info.Connected {
			t.Fatalf("retired touchpoint must be removed from runtime registry, got %+v", info)
		}
		decisions := auditDecisions(t, a.Audit)
		for _, d := range []string{"touchpoint_degraded", "touchpoint_recovered", "touchpoint_draining", "touchpoint_retired"} {
			if indexOf(decisions, d) < 0 {
				t.Fatalf("audit missing decision %s: %v", d, decisions)
			}
		}
	})

	t.Run("heartbeat-timeout-reclaim", func(t *testing.T) {
		tpKeys, _ := sign.GenerateKeyPair()
		cfg := baseCoreConfig(t)
		cfg.Heartbeat = config.HeartbeatConfig{IntervalMs: 1000, TimeoutMs: 250}
		cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
			TouchpointID: "tp-hb", OwnerDept: "it-ops", Scope: "shared",
			PublicKey: sign.EncodePublicKey(tpKeys.Public),
		}}
		a, _ := startCore(t, cfg)
		f := dialFakeTP(t, a.GRPCAddr(), "tp-hb", tpKeys)
		if w := f.sendHello("tp.v1"); !w.Accepted {
			t.Fatalf("hello rejected: %s", w.RejectReason)
		}
		if ack := f.sendRegister(testManifest(t, tpKeys, "tp-hb")); !ack.Accepted {
			t.Fatalf("register rejected: %s", ack.Reason)
		}
		waitUntil(t, 4*time.Second, "heartbeat timeout closes connection", func() bool {
			if a.Gateway.Status().Stats.HeartbeatTimeouts < 1 {
				return false
			}
			info, ok := a.Registry.Get("tp-hb")
			return ok && !info.Connected
		})
		if indexOf(auditDecisions(t, a.Audit), "heartbeat_timeout") < 0 {
			t.Fatal("audit missing heartbeat_timeout")
		}
	})
}

func TestMS02UnknownActionFailClosed(t *testing.T) {
	tpKeys, _ := sign.GenerateKeyPair()
	cfg := baseCoreConfig(t)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-unk", OwnerDept: "it-ops", Scope: "shared",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, _ := startCore(t, cfg)
	f := dialFakeTP(t, a.GRPCAddr(), "tp-unk", tpKeys)
	if w := f.sendHello("tp.v1"); !w.Accepted {
		t.Fatalf("hello rejected: %s", w.RejectReason)
	}
	if ack := f.sendRegister(testManifest(t, tpKeys, "tp-unk")); !ack.Accepted {
		t.Fatalf("register rejected: %s", ack.Reason)
	}
	tok, err := a.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: "tester", DeptID: "it-ops", Scope: []string{"svc.write", "*"},
		MaxSensitivity: "S1", TouchpointID: "tp-unk",
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := &pb.Command{
		CommandId: "cmd-unknown-action", Action: "mystery", ToolName: "svc.write_item",
		Params: []byte(`{"id":"x"}`), IdempotencyKey: "idem-mystery", Requester: tok,
		DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	_, err = a.Gateway.SendCommandAndWaitReceipt(ctx, cmd)
	cancel()
	if err == nil || !strings.Contains(err.Error(), "unsupported_action") {
		t.Fatalf("unknown action must return unsupported_action error, got %v", err)
	}
	if a.Gateway.Status().Stats.CommandsRejectedUnsupported < 1 {
		t.Fatal("expected commands_rejected_unsupported counter")
	}
	time.Sleep(150 * time.Millisecond)
	if n := f.countMessages(func(m *pb.CoreMessage) bool { return m.GetCommand() != nil }); n != 0 {
		t.Fatalf("unknown action must not be dispatched to touchpoint, got %d commands", n)
	}
}

func TestMS02CommandSeqWindow(t *testing.T) {
	coreKP, _ := sign.GenerateKeyPair()
	f, fakeAddr := startFakeCore(t, coreKP, "alerting", 10, 10)
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	demoURL, mcpURL, _ := startDemoEnv(t)
	tp := startRealTouchpoint(t, "tp-seq", fakeAddr, demoURL, mcpURL, keyPath, func(tc *touchpoint.Config) {
		tc.CommandSeqWindow = 4
		tc.Skills.WatchIntervalMs = 60000
		tc.ReconnectMinMs = 60000
		tc.ReconnectMaxMs = 60000
	})
	f.waitReady(t)
	waitUntil(t, 5*time.Second, "touchpoint active on fake core", func() bool {
		return tp.Status().ConnectionState == "active"
	})
	sendCmd := func(seq int64, id, action string) {
		f.send(&pb.CoreMessage{ProtocolVersion: "tp.v1", Body: &pb.CoreMessage_Command{Command: &pb.Command{
			CommandId: id, CommandSeq: seq, Action: action, ToolName: "alerting.get_alert",
			Params: []byte(`{"alert_id":"a1"}`), DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
		}}})
	}
	receiptFor := func(id string) func(*pb.TouchpointMessage) bool {
		return func(m *pb.TouchpointMessage) bool {
			r := m.GetReceipt()
			return r != nil && r.GetCommandId() == id
		}
	}
	sendCmd(2, "cmd-seq-2", "bogus")
	time.Sleep(150 * time.Millisecond)
	for _, m := range f.snapshot() {
		if r := m.GetReceipt(); r != nil && r.GetCommandId() == "cmd-seq-2" {
			t.Fatalf("out-of-order command seq=2 must be buffered until seq=1, got receipt %+v", r)
		}
	}
	sendCmd(1, "cmd-seq-1", "bogus")
	r2 := f.waitMsg(t, 3*time.Second, "buffered seq2 receipt", receiptFor("cmd-seq-2")).GetReceipt()
	if r2.Decision != "denied" || r2.Outcome != "failed" || r2.Reason != "unsupported_action" {
		t.Fatalf("unexpected seq2 receipt: decision=%s outcome=%s reason=%s", r2.Decision, r2.Outcome, r2.Reason)
	}
	r1 := f.waitMsg(t, 3*time.Second, "seq1 receipt", receiptFor("cmd-seq-1")).GetReceipt()
	if r1.Decision != "denied" || r1.Outcome != "failed" || r1.Reason != "unsupported_action" {
		t.Fatalf("unexpected seq1 receipt: decision=%s outcome=%s reason=%s", r1.Decision, r1.Outcome, r1.Reason)
	}
	sendCmd(1, "cmd-seq-dup", "bogus")
	dup := f.waitMsg(t, 3*time.Second, "duplicate seq receipt", receiptFor("cmd-seq-dup")).GetReceipt()
	if dup.Decision != "denied" || dup.Outcome != "failed" || dup.Reason != "command_seq_out_of_order" {
		t.Fatalf("duplicate seq must be rejected out of order, got %s/%s/%s", dup.Decision, dup.Outcome, dup.Reason)
	}
	sendCmd(100, "cmd-seq-far", "bogus")
	far := f.waitMsg(t, 3*time.Second, "out-of-window seq receipt", receiptFor("cmd-seq-far")).GetReceipt()
	if far.Decision != "denied" || far.Outcome != "failed" || far.Reason != "command_seq_out_of_window" {
		t.Fatalf("seq beyond window must be rejected, got %s/%s/%s", far.Decision, far.Outcome, far.Reason)
	}
	st := tp.Status()
	if st.CommandSeqRejected != 2 || st.UnsupportedActions != 2 {
		t.Fatalf("unexpected touchpoint counters: seq_rejected=%d unsupported=%d", st.CommandSeqRejected, st.UnsupportedActions)
	}
}
