package gateway

import (
	"fmt"

	"agentos/core/audit"
)

func (g *Gateway) DrainTouchpoint(tpID string) (string, bool) {
	g.mu.Lock()
	conn := g.byTP[tpID]
	g.mu.Unlock()
	if conn == nil {
		return "", false
	}
	return g.beginDrain(conn, "admin_drain")
}

func (g *Gateway) beginDrain(conn *Conn, reason string) (string, bool) {
	conn.mu.Lock()
	state := conn.State
	if state == StateRetired {
		conn.mu.Unlock()
		return StateRetired, true
	}
	conn.State = StateDraining
	state = StateDraining
	inflight := 0
	for _, list := range conn.receiptWaiters {
		inflight += len(list)
	}
	conn.mu.Unlock()
	g.stats.TouchpointDraining.Add(1)
	_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, TouchpointID: conn.TouchpointID, Decision: "touchpoint_draining", Detail: fmt.Sprintf("connection_id=%s reason=%s", conn.ID, reason)})
	if inflight == 0 {
		g.retireConn(conn, reason)
		return StateRetired, true
	}
	return state, true
}

func (g *Gateway) finishDrain(conn *Conn) {
	conn.mu.Lock()
	if conn.State != StateDraining {
		conn.mu.Unlock()
		return
	}
	inflight := 0
	for _, list := range conn.receiptWaiters {
		inflight += len(list)
	}
	conn.mu.Unlock()
	if inflight == 0 {
		g.retireConn(conn, "inflight_receipts_completed")
	}
}

func (g *Gateway) retireConn(conn *Conn, reason string) {
	conn.mu.Lock()
	if conn.State == StateRetired {
		conn.mu.Unlock()
		return
	}
	conn.State = StateRetired
	conn.mu.Unlock()
	g.reg.Remove(conn.TouchpointID)
	g.stats.TouchpointRetired.Add(1)
	_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, TouchpointID: conn.TouchpointID, Decision: "touchpoint_retired", Detail: fmt.Sprintf("connection_id=%s reason=%s", conn.ID, reason)})
	conn.close()
}

func (g *Gateway) RetireTouchpoint(tpID string) bool {
	g.mu.Lock()
	conn := g.byTP[tpID]
	g.mu.Unlock()
	if conn == nil {
		return false
	}
	g.retireConn(conn, "admin_retire")
	return true
}
