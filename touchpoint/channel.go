package touchpoint

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"log"
	"sort"
	"sync"
	"time"

	"google.golang.org/grpc"

	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type channelState struct {
	mu                sync.Mutex
	sendMu            sync.Mutex
	stream            pb.TouchpointCore_ChannelClient
	connID            string
	state             string
	credit            int32
	notBeforeMs       int64
	paused            bool
	subscribed        map[string]bool
	sentUpTo          map[string]int64
	roundRobinLast    string
	replayQueue       []*pb.Event
	lastAckedCmdSeq   int64
	lastDispatchedSeq int64
	pendingCmds       map[int64]*pb.Command
	lastGrantSeq      int64
	activeSinceMs     int64

	welcomeCh chan *pb.Welcome
	regAckCh  chan *pb.RegisterAck
	wake      chan struct{}
}

func (c *channelState) init() {
	c.state = "disconnected"
	c.subscribed = map[string]bool{}
	c.sentUpTo = map[string]int64{}
	c.pendingCmds = map[int64]*pb.Command{}
	c.wake = make(chan struct{}, 1)
}

func (t *Touchpoint) notifyWake() {
	select {
	case t.ch.wake <- struct{}{}:
	default:
	}
}

func (t *Touchpoint) setConnState(state string) {
	t.ch.mu.Lock()
	t.ch.state = state
	t.ch.mu.Unlock()
}

func (t *Touchpoint) sendMsg(msg *pb.TouchpointMessage) error {
	t.ch.sendMu.Lock()
	defer t.ch.sendMu.Unlock()
	t.ch.mu.Lock()
	stream := t.ch.stream
	t.ch.mu.Unlock()
	if stream == nil {
		return errors.New("no active channel stream")
	}
	return stream.Send(msg)
}

func (t *Touchpoint) runChannel(ctx context.Context) {
	backoff := t.cfg.ReconnectMinMs
	if backoff <= 0 {
		backoff = 200
	}
	maxBackoff := t.cfg.ReconnectMaxMs
	if maxBackoff < backoff {
		maxBackoff = backoff
	}
	for {
		if ctx.Err() != nil {
			return
		}
		wasActive, err := t.session(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("[touchpoint %s] channel session ended: %v", t.cfg.TouchpointID, err)
		}
		t.setConnState("disconnected")
		if wasActive {
			backoff = t.cfg.ReconnectMinMs
			if backoff <= 0 {
				backoff = 200
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(backoff) * time.Millisecond):
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func (t *Touchpoint) session(ctx context.Context) (bool, error) {
	target := t.cfg.CoreAddr
	creds, err := t.transportCredentials()
	if err != nil {
		return false, err
	}
	conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(creds))
	if err != nil {
		return false, err
	}
	defer conn.Close()
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()

	stream, err := pb.NewTouchpointCoreClient(conn).Channel(sctx)
	if err != nil {
		return false, err
	}
	welcomeCh := make(chan *pb.Welcome, 1)
	regAckCh := make(chan *pb.RegisterAck, 1)
	cmdCh := make(chan *pb.Command, 64)

	t.ch.mu.Lock()
	t.ch.stream = stream
	t.ch.welcomeCh = welcomeCh
	t.ch.regAckCh = regAckCh
	t.ch.state = "connecting"
	t.ch.mu.Unlock()
	defer func() {
		t.ch.sendMu.Lock()
		t.ch.mu.Lock()
		t.ch.stream = nil
		t.ch.welcomeCh = nil
		t.ch.regAckCh = nil
		t.ch.mu.Unlock()
		t.ch.sendMu.Unlock()
	}()

	recvDone := make(chan error, 1)
	go func() { recvDone <- t.recvLoop(sctx, stream, cmdCh) }()
	go func() {
		for {
			select {
			case <-sctx.Done():
				return
			case cmd := <-cmdCh:
				t.acceptCommand(ctx, cmd)
			}
		}
	}()

	hello := &pb.Hello{
		TouchpointId:      t.cfg.TouchpointID,
		OwnerDept:         t.cfg.OwnerDept,
		Scope:             t.cfg.Scope,
		ProtocolVersion:   ProtocolVersion,
		SupportedVersions: []string{ProtocolVersion},
		PublicKey:         append([]byte(nil), t.kp.Public...),
		TimestampMs:       t.now().UnixMilli(),
	}
	hello.AuthSignature = t.kp.Sign(sign.HelloSignMessage(hello.TouchpointId, hello.ProtocolVersion, hello.TimestampMs))
	if err := t.sendMsg(&pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_Hello{Hello: hello}}); err != nil {
		return false, err
	}

	var welcome *pb.Welcome
	select {
	case welcome = <-welcomeCh:
	case err := <-recvDone:
		return false, fmt.Errorf("recv ended before welcome: %w", err)
	case <-time.After(6 * time.Second):
		return false, errors.New("welcome timeout")
	case <-ctx.Done():
		return false, ctx.Err()
	}
	if welcome == nil || !welcome.Accepted {
		reason := "rejected"
		if welcome != nil && welcome.RejectReason != "" {
			reason = welcome.RejectReason
		}
		return false, fmt.Errorf("handshake rejected: %s", reason)
	}
	if len(welcome.CorePublicKey) != ed25519.PublicKeySize {
		return false, errors.New("welcome missing core public key")
	}
	t.setCorePublicKey(ed25519.PublicKey(welcome.CorePublicKey))

	t.ch.mu.Lock()
	t.ch.connID = welcome.ConnectionId
	t.ch.credit = welcome.InitialCredit
	t.ch.state = "registering"
	t.ch.sentUpTo = map[string]int64{}
	t.ch.roundRobinLast = ""
	t.ch.paused = false
	t.ch.lastAckedCmdSeq = 0
	t.ch.lastDispatchedSeq = 0
	t.ch.pendingCmds = map[int64]*pb.Command{}
	t.ch.lastGrantSeq = 0
	t.ch.mu.Unlock()

	if removed, err := t.store.PruneUnacked(welcome.AckedCursors); err == nil && removed > 0 {
		log.Printf("[touchpoint %s] pruned %d acked events on (re)connect", t.cfg.TouchpointID, removed)
	}

	manifest := t.manifestSnapshot()
	if manifest == nil {
		return false, errors.New("no capability manifest built")
	}
	if err := t.sendMsg(&pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_Register{
		Register: &pb.CapabilityManifestRegister{Manifest: manifest},
	}}); err != nil {
		return false, err
	}
	var ack *pb.RegisterAck
	select {
	case ack = <-regAckCh:
	case err := <-recvDone:
		return false, fmt.Errorf("recv ended before register ack: %w", err)
	case <-time.After(6 * time.Second):
		return false, errors.New("register ack timeout")
	case <-ctx.Done():
		return false, ctx.Err()
	}
	if ack == nil || !ack.Accepted {
		reason := "rejected"
		if ack != nil && ack.Reason != "" {
			reason = ack.Reason
		}
		t.counters.RegisterRejected.Add(1)
		return false, fmt.Errorf("register rejected: %s", reason)
	}
	t.counters.RegisterAccepted.Add(1)

	t.ch.mu.Lock()
	t.ch.state = "active"
	t.ch.credit = ack.Credit
	t.ch.activeSinceMs = t.now().UnixMilli()
	for _, g := range ack.Subscriptions {
		if g.GetSource() != "" {
			t.ch.subscribed[g.GetSource()] = true
		}
	}

	for _, s := range t.cfg.Sources {
		if _, listed := t.ch.subscribed[s.Source]; !listed && len(ack.Subscriptions) == 0 {
			t.ch.subscribed[s.Source] = true
		}
	}
	t.ch.mu.Unlock()

	hbTicker := time.NewTicker(time.Duration(t.cfg.HeartbeatIntervalMs) * time.Millisecond)
	defer hbTicker.Stop()
	sendTicker := time.NewTicker(25 * time.Millisecond)
	defer sendTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case err := <-recvDone:
			if err == nil {
				err = io.EOF
			}
			return true, fmt.Errorf("stream closed: %w", err)
		case <-t.ch.wake:
			t.trySendEvents(sctx)
		case <-sendTicker.C:
			t.trySendEvents(sctx)
		case <-hbTicker.C:
			t.sendHeartbeat()
		}
	}
}

func (t *Touchpoint) recvLoop(ctx context.Context, stream pb.TouchpointCore_ChannelClient, cmdCh chan<- *pb.Command) error {
	for {
		msg, err := stream.Recv()
		if err != nil {
			return err
		}
		switch b := msg.Body.(type) {
		case *pb.CoreMessage_Welcome:
			t.ch.mu.Lock()
			ch := t.ch.welcomeCh
			t.ch.mu.Unlock()
			if ch != nil {
				select {
				case ch <- b.Welcome:
				default:
				}
			}
		case *pb.CoreMessage_RegisterAck:
			t.ch.mu.Lock()
			ch := t.ch.regAckCh
			t.ch.mu.Unlock()
			if ch != nil {
				select {
				case ch <- b.RegisterAck:
				default:
				}
			}
		case *pb.CoreMessage_Command:
			select {
			case cmdCh <- b.Command:
			case <-ctx.Done():
				return ctx.Err()
			}
		case *pb.CoreMessage_DescribeSkill:
			t.handleDescribeSkill(b.DescribeSkill)
		case *pb.CoreMessage_FetchSkill:
			t.handleFetchSkill(b.FetchSkill)
		case *pb.CoreMessage_Ack:
			if b.Ack != nil {
				_, _ = t.store.PruneUnacked(b.Ack.AckedCursors)
				t.notifyWake()
			}
		case *pb.CoreMessage_Backpressure:
			t.applyBackpressure(b.Backpressure)
		case *pb.CoreMessage_Subscribe:
			if b.Subscribe != nil && b.Subscribe.Source != "" {
				t.ch.mu.Lock()
				t.ch.subscribed[b.Subscribe.Source] = true
				t.ch.mu.Unlock()
				t.notifyWake()
			}
		case *pb.CoreMessage_Unsubscribe:
			if b.Unsubscribe != nil && b.Unsubscribe.Source != "" {
				t.ch.mu.Lock()
				delete(t.ch.subscribed, b.Unsubscribe.Source)
				t.ch.mu.Unlock()
			}
		case *pb.CoreMessage_Ping:
			t.sendHeartbeat()
		case *pb.CoreMessage_ApprovalDecision:
			t.handleApprovalDecision(b.ApprovalDecision)
		case *pb.CoreMessage_TriggerPolicyUpdate:
			t.applyTriggerPolicyUpdate(b.TriggerPolicyUpdate)
		case *pb.CoreMessage_BudgetUpdate:
			t.applyBudgetUpdate(b.BudgetUpdate)
		}
	}
}

func (t *Touchpoint) applyBackpressure(bp *pb.Backpressure) {
	if bp == nil {
		return
	}
	t.ch.mu.Lock()
	if bp.IncrementalCredit {
		if bp.GrantSeq > 0 && bp.GrantSeq <= t.ch.lastGrantSeq {
			t.ch.mu.Unlock()
			return
		}
		if bp.GrantSeq > t.ch.lastGrantSeq {
			t.ch.lastGrantSeq = bp.GrantSeq
		}
		if bp.CreditGrant > 0 {
			t.ch.credit += bp.CreditGrant
		}
		if bp.Action == "pause" {
			t.ch.paused = true
		} else {
			t.ch.paused = false
		}
	} else {
		t.ch.credit = bp.Credit
		t.ch.paused = false
	}
	if bp.RetryAfterMs > 0 && (bp.Action == "slow" || bp.Action == "pause") {
		t.ch.notBeforeMs = t.now().UnixMilli() + int64(bp.RetryAfterMs)
	} else {
		t.ch.notBeforeMs = 0
	}
	t.ch.mu.Unlock()
	t.notifyWake()
}

func (t *Touchpoint) nextSendable() (*pb.Event, bool) {
	t.ch.mu.Lock()
	defer t.ch.mu.Unlock()
	if t.ch.state != "active" || t.ch.paused {
		return nil, false
	}
	nowMs := t.now().UnixMilli()
	if nowMs < t.ch.notBeforeMs {
		return nil, false
	}
	if t.ch.credit <= 0 {
		return nil, false
	}
	for len(t.ch.replayQueue) > 0 {
		ev := t.ch.replayQueue[0]
		t.ch.replayQueue = t.ch.replayQueue[1:]
		if !t.ch.subscribed[ev.Source] {
			continue
		}
		t.ch.credit--
		return ev, true
	}
	events, err := t.store.UnackedEvents()
	if err != nil {
		return nil, false
	}
	bySource := map[string][]*pb.Event{}
	var sources []string
	for _, ev := range events {
		if !t.ch.subscribed[ev.Source] {
			continue
		}
		if ev.Cursor <= t.ch.sentUpTo[ev.Source] {
			continue
		}
		if _, exists := bySource[ev.Source]; !exists {
			sources = append(sources, ev.Source)
		}
		bySource[ev.Source] = append(bySource[ev.Source], ev)
	}
	if len(sources) == 0 {
		return nil, false
	}
	sort.Strings(sources)
	start := 0
	if t.ch.roundRobinLast != "" {
		idx := sort.SearchStrings(sources, t.ch.roundRobinLast)
		if idx < len(sources) && sources[idx] == t.ch.roundRobinLast {
			start = (idx + 1) % len(sources)
		} else if idx >= len(sources) {
			start = 0
		} else {
			start = idx
		}
	}
	for i := 0; i < len(sources); i++ {
		src := sources[(start+i)%len(sources)]
		list := bySource[src]
		if len(list) == 0 {
			continue
		}
		ev := list[0]
		t.ch.sentUpTo[src] = ev.Cursor
		t.ch.roundRobinLast = src
		t.ch.credit--
		return ev, true
	}
	return nil, false
}

func (t *Touchpoint) trySendEvents(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		ev, ok := t.nextSendable()
		if !ok {
			return
		}
		if ev.Replay {
			t.counters.EventsReplayed.Add(1)
		}
		if err := t.sendMsg(&pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_Event{Event: ev}}); err != nil {
			return
		}
		t.counters.EventsSent.Add(1)
	}
}

func (t *Touchpoint) sendHeartbeat() {
	t.ch.mu.Lock()
	if t.ch.stream == nil {
		t.ch.mu.Unlock()
		return
	}
	state := t.ch.state
	connID := t.ch.connID
	credit := t.ch.credit
	activeSince := t.ch.activeSinceMs
	t.ch.mu.Unlock()
	if state != "active" && state != "registering" {
		return
	}
	nowMs := t.now().UnixMilli()
	events, _ := t.store.UnackedEvents()
	lagMs := int64(0)
	oldest := int64(0)
	for _, ev := range events {
		if ev.OccurredAtMs > 0 && (oldest == 0 || ev.OccurredAtMs < oldest) {
			oldest = ev.OccurredAtMs
		}
	}
	if oldest > 0 {
		lagMs = nowMs - oldest
		if lagMs < 0 {
			lagMs = 0
		}
	}
	uptime := int64(0)
	if activeSince > 0 {
		uptime = nowMs - activeSince
	}
	hb := &pb.Heartbeat{
		ConnectionId: connID, TimestampMs: nowMs, LagMs: lagMs,
		QueueDepth: int32(len(events)), LastCursorBySource: t.store.LastCursors(),
		Status: state, UptimeMs: uptime, CreditsRemaining: credit,
	}
	if err := t.sendMsg(&pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_Heartbeat{Heartbeat: hb}}); err == nil {
		t.counters.HeartbeatSent.Add(1)
	}
}

func (t *Touchpoint) acceptCommand(ctx context.Context, cmd *pb.Command) {
	if cmd == nil {
		return
	}
	window := int64(t.cfg.CommandSeqWindow)
	if window <= 0 {
		window = 16
	}
	t.ch.mu.Lock()
	last := t.ch.lastDispatchedSeq
	if cmd.CommandSeq == 0 {
		t.ch.mu.Unlock()
		go t.executeCommand(ctx, cmd)
		return
	}
	if cmd.CommandSeq <= last {
		t.ch.mu.Unlock()
		t.counters.CommandSeqRejected.Add(1)
		t.sendReceipt(t.rejectReceipt(cmd, "command", "denied", "failed", "command_seq_out_of_order"))
		return
	}
	if cmd.CommandSeq > last+window {
		t.ch.mu.Unlock()
		t.counters.CommandSeqRejected.Add(1)
		t.sendReceipt(t.rejectReceipt(cmd, "command", "denied", "failed", "command_seq_out_of_window"))
		return
	}
	if cmd.CommandSeq > last+1 {
		if _, exists := t.ch.pendingCmds[cmd.CommandSeq]; !exists {
			t.ch.pendingCmds[cmd.CommandSeq] = cmd
		}
		t.ch.mu.Unlock()
		return
	}
	t.ch.lastDispatchedSeq = cmd.CommandSeq
	contiguous := t.takeContiguousLocked()
	t.ch.mu.Unlock()
	go t.executeCommand(ctx, cmd)
	for _, c := range contiguous {
		go t.executeCommand(ctx, c)
	}
}

func (t *Touchpoint) takeContiguousLocked() []*pb.Command {
	var out []*pb.Command
	for {
		next := t.ch.pendingCmds[t.ch.lastDispatchedSeq+1]
		if next == nil {
			return out
		}
		delete(t.ch.pendingCmds, t.ch.lastDispatchedSeq+1)
		t.ch.lastDispatchedSeq++
		out = append(out, next)
	}
}

func (t *Touchpoint) executeCommand(ctx context.Context, cmd *pb.Command) {
	if cmd == nil {
		return
	}
	start := time.Now()
	traceCtx := obs.ContextWithTraceID(ctx, cmd.TraceId)
	spanCtx, span := obs.StartSpan(traceCtx, "touchpoint.command", "touchpoint", map[string]string{
		"touchpoint_id": t.cfg.TouchpointID, "tool_name": cmd.ToolName, "action": cmd.Action,
	})
	ctx = spanCtx
	var receipt *pb.Receipt
	defer func() {
		outcome := "none"
		decision := ""
		if receipt != nil {
			outcome = receipt.Outcome
			decision = receipt.Decision
		}
		toolName := cmd.ToolName
		if toolName == "" {
			toolName = "unknown"
		}
		rec := obs.Default()
		rec.Counter("agentos.touchpoint.commands", map[string]string{
			"touchpoint_id": t.cfg.TouchpointID, "tool": toolName, "outcome": outcome, "decision": decision,
		}, 1)
		rec.Observe("agentos.touchpoint.command.latency_ms", map[string]string{
			"touchpoint_id": t.cfg.TouchpointID, "tool": toolName,
		}, float64(time.Since(start).Microseconds())/1000.0)
		if receipt != nil && receipt.Decision == "denied" {
			rec.Counter("agentos.touchpoint.pep_rejected", map[string]string{
				"touchpoint_id": t.cfg.TouchpointID, "reason": pepRejectCategory(receipt.Reason),
			}, 1)
		}
		if receipt != nil && receipt.Decision == "needs_approval" {
			rec.Counter("agentos.touchpoint.approval_required", map[string]string{
				"touchpoint_id": t.cfg.TouchpointID,
			}, 1)
		}
		span.SetAttr("outcome", outcome)
		span.SetAttr("decision", decision)
		status := "ok"
		if outcome != "succeeded" {
			status = "error"
		}
		span.End(status)
	}()
	t.counters.CommandsReceived.Add(1)
	t.ch.mu.Lock()
	if cmd.CommandSeq > t.ch.lastAckedCmdSeq {
		t.ch.lastAckedCmdSeq = cmd.CommandSeq
	}
	seq := t.ch.lastAckedCmdSeq
	t.ch.mu.Unlock()

	_ = t.sendMsg(&pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_Ack{Ack: &pb.Ack{
		AckedCommandSeq: seq,
		AckedCommandIds: []string{cmd.CommandId},
		TimestampMs:     t.now().UnixMilli(),
	}}})

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	t.inflightMu.Lock()
	t.inflightCmds[cmd.CommandId] = cancel
	if cmd.IdempotencyKey != "" {
		if _, exists := t.inflightIdem[cmd.IdempotencyKey]; !exists {
			t.inflightIdem[cmd.IdempotencyKey] = cancel
			t.inflightIdemCmd[cmd.IdempotencyKey] = cmd.CommandId
		}
	}
	t.inflightMu.Unlock()

	receipt = t.handleCommand(cctx, cmd)

	t.inflightMu.Lock()
	delete(t.inflightCmds, cmd.CommandId)
	if cmd.IdempotencyKey != "" {
		if cur, ok := t.inflightIdemCmd[cmd.IdempotencyKey]; ok && cur == cmd.CommandId {
			delete(t.inflightIdem, cmd.IdempotencyKey)
			delete(t.inflightIdemCmd, cmd.IdempotencyKey)
		}
	}
	t.inflightMu.Unlock()

	if receipt != nil {
		t.sendReceipt(receipt)
	}
}

func (t *Touchpoint) sendReceipt(r *pb.Receipt) {
	t.counters.ReceiptsSent.Add(1)
	_ = t.sendMsg(&pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_Receipt{Receipt: r}})
}
