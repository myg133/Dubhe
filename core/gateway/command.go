package gateway

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (g *Gateway) commandConn(tpID string) *Conn {
	g.mu.Lock()
	conn := g.byTP[tpID]
	g.mu.Unlock()
	if conn == nil {
		return nil
	}
	st := conn.getState()
	if st != StateActive && st != StateDegraded {
		return nil
	}
	return conn
}

func (g *Gateway) connectionForCommand(tpID string) (*Conn, error) {
	if g.isQuarantined(tpID) {
		return nil, fmt.Errorf("touchpoint_quarantined: %s", tpID)
	}
	g.mu.Lock()
	conn := g.byTP[tpID]
	g.mu.Unlock()
	if conn == nil {
		return nil, fmt.Errorf("touchpoint_unavailable: %s", tpID)
	}
	switch conn.getState() {
	case StateActive, StateDegraded:
		return conn, nil
	case StateDraining:
		g.stats.CommandsRejectedDraining.Add(1)
		return nil, fmt.Errorf("touchpoint_draining: %s", tpID)
	case StateRetired:
		return nil, fmt.Errorf("touchpoint_retired: %s", tpID)
	default:
		return nil, fmt.Errorf("touchpoint_unavailable: %s", tpID)
	}
}

func (g *Gateway) TouchpointActive(tpID string) bool { return g.commandConn(tpID) != nil }

func validCommandAction(action string) bool {
	switch action {
	case "tool_call", "read", "write", "reconcile", "replay", "cancel":
		return true
	}
	return false
}

func cmdToolName(cmd *pb.Command) string {
	if cmd == nil || cmd.ToolName == "" {
		return "unknown"
	}
	return cmd.ToolName
}

func cmdAction(cmd *pb.Command) string {
	if cmd == nil || cmd.Action == "" {
		return "unknown"
	}
	return cmd.Action
}

func cmdTouchpoint(cmd *pb.Command) string {
	if cmd != nil && cmd.Requester != nil && cmd.Requester.Audience != "" {
		return cmd.Requester.Audience
	}
	return "unknown"
}

func (g *Gateway) SendCommandAndWaitReceipt(ctx context.Context, cmd *pb.Command) (*pb.Receipt, error) {
	return g.SendCommandAndWaitReceiptWithAck(ctx, cmd, nil)
}

func (g *Gateway) SendCommandAndWaitReceiptWithAck(ctx context.Context, cmd *pb.Command, onAck func()) (receipt *pb.Receipt, retErr error) {
	start := time.Now()
	spanCtx := ctx
	if cmd != nil && cmd.TraceId != "" && obs.TraceIDFromContext(spanCtx) != cmd.TraceId {
		spanCtx = obs.ContextWithTraceID(ctx, cmd.TraceId)
	}
	_, span := obs.StartSpan(spanCtx, "core.command.send", "core.gateway", map[string]string{
		"tool_name": cmdToolName(cmd), "action": cmdAction(cmd), "touchpoint": cmdTouchpoint(cmd),
	})
	defer func() {
		outcome := "error"
		decision := ""
		status := "error"
		if retErr != nil {
			if strings.Contains(retErr.Error(), "unsupported_action") {
				outcome = "unsupported_action"
			} else if strings.Contains(retErr.Error(), "touchpoint_degraded") {
				outcome = "degraded"
			} else if strings.Contains(retErr.Error(), "wait receipt") || strings.Contains(retErr.Error(), "deadline") {
				outcome = "timeout"
			}
		} else if receipt != nil {
			outcome = receipt.Outcome
			decision = receipt.Decision
			if outcome == "" {
				outcome = "unknown"
			}
			if outcome == "succeeded" {
				status = "ok"
			}
		}
		labels := map[string]string{
			"touchpoint": cmdTouchpoint(cmd), "tool": cmdToolName(cmd), "action": cmdAction(cmd),
			"outcome": outcome, "decision": decision,
		}
		rec := obs.Default()
		rec.Counter("agentos.commands.outcome", labels, 1)
		rec.Observe("agentos.command.latency_ms", map[string]string{
			"touchpoint": cmdTouchpoint(cmd), "tool": cmdToolName(cmd), "outcome": outcome,
		}, float64(time.Since(start).Microseconds())/1000.0)
		span.SetAttr("outcome", outcome)
		span.SetAttr("decision", decision)
		span.End(status)
	}()
	if cmd == nil || cmd.Requester == nil {
		return nil, errors.New("command requires requester token")
	}
	if !validCommandAction(cmd.Action) {
		g.stats.CommandsRejectedUnsupported.Add(1)
		return nil, fmt.Errorf("unsupported_action: %s", cmd.Action)
	}
	tpID := cmd.Requester.Audience
	if g.isQuarantined(tpID) {
		return nil, fmt.Errorf("touchpoint_quarantined: %s", tpID)
	}
	obs.Default().Counter("agentos.commands.dispatched", map[string]string{"touchpoint": tpID, "tool": cmd.ToolName}, 1)
	waitKey := cmd.IdempotencyKey
	if waitKey == "" {
		waitKey = cmd.CommandId
	}

	if cmd.IdempotencyKey != "" {
		if r, ok := g.LookupStoredReceipt(cmd.IdempotencyKey); ok && (r.Kind == "" || r.Kind == "command") && cmd.Action != "cancel" && cmd.Action != "reconcile" && r.Decision == "allowed" {
			params := cmd.Params
			if strings.TrimSpace(string(params)) == "" {
				params = []byte("{}")
			}
			if r.ArgsDigest == "" {
				return r, nil
			}
			if d, derr := sign.DigestJSON(params); derr == nil && d == r.ArgsDigest {
				return r, nil
			}
		}
	}
	conn, err := g.connectionForCommand(tpID)
	if err != nil {
		if g.relay != nil && strings.Contains(err.Error(), "touchpoint_unavailable") {
			receipt, acked, rerr := g.relay.sendCommand(ctx, tpID, cmd, onAck != nil)
			if rerr != nil {
				return nil, rerr
			}
			if acked && onAck != nil {
				onAck()
			}
			return receipt, nil
		}
		return nil, err
	}
	if conn.getState() == StateDegraded && cmd.Action != "read" && cmd.Action != "reconcile" && cmd.Action != "cancel" && cmd.Action != "replay" {
		g.stats.CommandsRejectedDegraded.Add(1)
		return nil, fmt.Errorf("touchpoint_degraded_read_only: %s", tpID)
	}
	cmd.CommandSeq = conn.nextCmdSeq()
	g.stats.CommandsDispatched.Add(1)
	ch := make(chan *pb.Receipt, 1)
	conn.addWaiter(waitKey, ch)
	if cmd.CommandId != "" && cmd.CommandId != waitKey {
		conn.addWaiter(cmd.CommandId, ch)
	}
	var ackCh chan *pb.Ack
	if onAck != nil && cmd.CommandId != "" {
		ackCh = make(chan *pb.Ack, 1)
		conn.addAckWaiter(cmd.CommandId, ackCh)
	}
	defer func() {
		conn.removeWaiter(waitKey, ch)
		if cmd.CommandId != "" && cmd.CommandId != waitKey {
			conn.removeWaiter(cmd.CommandId, ch)
		}
		if ackCh != nil {
			conn.removeAckWaiter(cmd.CommandId)
		}
		if conn.getState() == StateDraining && conn.inflightCount() == 0 {
			g.finishDrain(conn)
		}
	}()
	if err := conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_Command{Command: cmd}}); err != nil {
		return nil, fmt.Errorf("send command: %w", err)
	}
	if ackCh != nil {
		select {
		case <-ackCh:
			if onAck != nil {
				onAck()
			}
		case r := <-ch:
			return r, nil
		case <-ctx.Done():
			return nil, fmt.Errorf("wait receipt for command %s: %w", cmd.CommandId, ctx.Err())
		}
	}
	select {
	case r := <-ch:
		return r, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("wait receipt for command %s: %w", cmd.CommandId, ctx.Err())
	}
}

func (g *Gateway) SetApprovalRequestHandler(fn func(tpID string, req *pb.ApprovalRequest)) {
	g.approvalHandlerMu.Lock()
	g.approvalHandler = fn
	g.approvalHandlerMu.Unlock()
}

func (g *Gateway) dispatchApprovalRequest(conn *Conn, req *pb.ApprovalRequest) {
	if req == nil {
		return
	}
	g.approvalHandlerMu.RLock()
	h := g.approvalHandler
	g.approvalHandlerMu.RUnlock()
	if h == nil {
		log.Printf("[gateway] uplink ApprovalRequest from %s without handler (approval=%s)", conn.TouchpointID, req.GetApprovalId())
		return
	}
	h(conn.TouchpointID, req)
}

func (g *Gateway) DeliverApprovalDecision(ctx context.Context, tpID string, dec *pb.ApprovalDecision) error {
	if dec == nil {
		return errors.New("approval decision is required")
	}
	if g.isQuarantined(tpID) {
		return fmt.Errorf("touchpoint_quarantined: %s", tpID)
	}
	conn, err := g.connectionForCommand(tpID)
	if err != nil {
		if g.relay != nil && strings.Contains(err.Error(), "touchpoint_unavailable") {
			return g.relay.sendDecision(ctx, tpID, dec)
		}
		return err
	}
	return conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_ApprovalDecision{ApprovalDecision: dec}})
}
