package gateway

import (
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	CreditActionNormal = "normal"
	CreditActionSlow   = "slow"
	CreditActionPause  = "pause"
)

func (g *Gateway) computeCredit() (credit int32, action string, backlog int64) {
	if g.disp != nil {
		backlog = g.disp.Backlog()
	}
	window := g.cfg.Credit.Window
	low := int64(g.cfg.Credit.LowWatermark)
	high := int64(g.cfg.Credit.HighWatermark)
	if backlog >= high {
		return 0, CreditActionPause, backlog
	}
	credit = window - int32(backlog)
	if credit < 0 {
		credit = 0
	}
	if backlog >= low {
		return credit, CreditActionSlow, backlog
	}
	return credit, CreditActionNormal, backlog
}

func (g *Gateway) grantForConn(conn *Conn, reason string, force bool) {
	g.creditMu.Lock()
	defer g.creditMu.Unlock()
	credit, action, backlog := g.computeCredit()
	nowMs := g.now().UnixMilli()
	conn.mu.Lock()
	state := conn.State
	if state == StateRetired {
		conn.mu.Unlock()
		return
	}
	target := int64(credit)
	if state == StateDegraded {
		degradedCap := int64(g.cfg.Credit.Window / 2)
		if degradedCap < 1 {
			degradedCap = 1
		}
		if target > degradedCap {
			target = degradedCap
		}
	}
	outstanding := conn.creditGranted - conn.creditConsumed
	delta := target - outstanding
	var grant int32
	if delta > 0 && state != StateDraining && state != StateRetired {
		conn.creditGranted += delta
		grant = int32(delta)
	}
	actionChanged := conn.lastActionSent != action
	if grant == 0 && !actionChanged && !force {
		conn.mu.Unlock()
		return
	}
	conn.grantSeq++
	grantSeq := conn.grantSeq
	legacyCredit := credit
	if action == CreditActionPause {
		legacyCredit = 0
	}
	conn.lastCreditSent = legacyCredit
	conn.lastActionSent = action
	conn.mu.Unlock()

	bp := &pb.Backpressure{
		Credit:            legacyCredit,
		Action:            action,
		Backlog:           backlog,
		TimestampMs:       nowMs,
		IncrementalCredit: true,
		CreditGrant:       grant,
		GrantSeq:          grantSeq,
	}
	if action == CreditActionSlow {
		bp.RetryAfterMs = g.cfg.Credit.RetryAfterMs
		bp.Reason = "consumer_backlog"
	} else if action == CreditActionPause {
		bp.Reason = "consumer_backlog_high_watermark"
	} else {
		bp.Reason = reason
	}
	if grant > 0 {
		g.stats.CreditGrantsSent.Add(1)
	}
	g.stats.BackpressureSent.Add(1)
	_ = conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_Backpressure{Backpressure: bp}})
}

func (g *Gateway) updateCreditsAll() {
	g.mu.Lock()
	conns := make([]*Conn, 0, len(g.conns))
	for _, c := range g.conns {
		st := c.getState()
		if st == StateActive || st == StateDegraded {
			conns = append(conns, c)
		}
	}
	g.mu.Unlock()
	for _, c := range conns {
		g.grantForConn(c, "credit_update", false)
	}
}
