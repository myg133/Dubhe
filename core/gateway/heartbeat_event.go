package gateway

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (g *Gateway) healthThresholds() config.HealthConfig {
	h := g.cfg.Health
	if h.DegradedLagMs <= 0 {
		h.DegradedLagMs = 5000
	}
	if h.DegradedQueueDepth <= 0 {
		h.DegradedQueueDepth = 128
	}
	if h.DegradedErrorRate <= 0 {
		h.DegradedErrorRate = 0.25
	}
	if h.DegradedMinEvents <= 0 {
		h.DegradedMinEvents = 20
	}
	if h.RecoverLagMs <= 0 {
		h.RecoverLagMs = 2000
	}
	if h.RecoverQueueDepth <= 0 {
		h.RecoverQueueDepth = 64
	}
	return h
}

func (g *Gateway) handleHeartbeat(conn *Conn, hb *pb.Heartbeat) {
	nowMs := g.now().UnixMilli()
	conn.mu.Lock()
	conn.lastHeartbeatMs = nowMs
	state := conn.State
	received := conn.eventsReceived
	invalid := conn.eventsInvalid
	conn.mu.Unlock()
	if hb != nil {
		conn.mu.Lock()
		conn.lastLagMs = hb.LagMs
		conn.lastQueueDepth = hb.QueueDepth
		conn.lastCredits = hb.CreditsRemaining
		conn.mu.Unlock()
	}

	if hb == nil {
		return
	}
	if hb.Status == "draining" && (state == StateActive || state == StateDegraded) {
		g.beginDrain(conn, "heartbeat_draining")
		return
	}
	th := g.healthThresholds()
	rate := 0.0
	if received > 0 {
		rate = float64(invalid) / float64(received)
	}
	bad := false
	if th.DegradedLagMs > 0 && hb.LagMs >= th.DegradedLagMs {
		bad = true
	}
	if th.DegradedQueueDepth > 0 && int(hb.QueueDepth) >= th.DegradedQueueDepth {
		bad = true
	}
	if th.DegradedErrorRate > 0 && received >= th.DegradedMinEvents && rate >= th.DegradedErrorRate {
		bad = true
	}
	good := true
	if th.RecoverLagMs > 0 && hb.LagMs > th.RecoverLagMs {
		good = false
	}
	if th.RecoverQueueDepth > 0 && int(hb.QueueDepth) > th.RecoverQueueDepth {
		good = false
	}
	if th.DegradedErrorRate > 0 && received >= th.DegradedMinEvents && rate >= th.DegradedErrorRate {
		good = false
	}
	if state == StateActive && bad {
		conn.mu.Lock()
		if conn.State == StateActive {
			conn.State = StateDegraded
		}
		conn.mu.Unlock()
		g.stats.TouchpointDegraded.Add(1)
		_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, TouchpointID: conn.TouchpointID, Decision: "touchpoint_degraded",
			Detail: fmt.Sprintf("connection_id=%s lag_ms=%d queue_depth=%d error_rate=%.3f", conn.ID, hb.LagMs, hb.QueueDepth, rate)})
		g.grantForConn(conn, "degraded", true)
	} else if state == StateDegraded && good {
		conn.mu.Lock()
		if conn.State == StateDegraded {
			conn.State = StateActive
		}
		conn.mu.Unlock()
		g.stats.TouchpointRecovered.Add(1)
		_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, TouchpointID: conn.TouchpointID, Decision: "touchpoint_recovered",
			Detail: fmt.Sprintf("connection_id=%s lag_ms=%d queue_depth=%d error_rate=%.3f", conn.ID, hb.LagMs, hb.QueueDepth, rate)})
		g.grantForConn(conn, "recovered", true)
	}
}

func (g *Gateway) markEventInvalid(conn *Conn, kind string) {
	g.stats.EventsInvalid.Add(1)
	switch kind {
	case "touchpoint":
		g.stats.EventsInvalidTouchpoint.Add(1)
	case "fields":
		g.stats.EventsInvalidFields.Add(1)
	case "payload":
		g.stats.EventsInvalidPayload.Add(1)
	}
	if conn != nil {
		conn.mu.Lock()
		conn.eventsInvalid++
		conn.mu.Unlock()
	}
}

func (g *Gateway) handleEvent(conn *Conn, ev *pb.Event) {
	if g.isQuarantined(conn.TouchpointID) {
		g.auditEventBlocked(conn.TouchpointID, ev)
		return
	}
	g.stats.EventsReceived.Add(1)
	source := ""
	if ev != nil {
		source = ev.Source
	}
	if source == "" {
		source = "unknown"
	}
	obs.Default().Counter("agentos.events.received", map[string]string{"source": source, "touchpoint": conn.TouchpointID}, 1)
	g.creditMu.Lock()
	conn.mu.Lock()
	conn.eventsReceived++
	conn.creditConsumed++
	conn.mu.Unlock()
	accepted := g.appendIncomingEvent(conn, ev)
	g.creditMu.Unlock()
	if !accepted {
		return
	}
	nowMs := g.now().UnixMilli()
	_ = conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_Ack{Ack: &pb.EventAck{
		AckedCursors:     map[string]int64{ev.Source: ev.Cursor},
		ServerTimeMs:     nowMs,
		LastAckedEventId: ev.EventId,
	}}})

	g.grantForConn(conn, "event_received", false)
}

func (g *Gateway) appendIncomingEvent(conn *Conn, ev *pb.Event) bool {
	if ev == nil {
		g.markEventInvalid(conn, "fields")
		return false
	}
	if ev.TouchpointId == "" {
		ev.TouchpointId = conn.TouchpointID
	}
	if ev.TouchpointId != conn.TouchpointID {
		g.markEventInvalid(conn, "touchpoint")
		_, _ = g.audit.Append(audit.Record{
			EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"},
			TouchpointID: conn.TouchpointID, Decision: "event_touchpoint_mismatch", TraceID: ev.GetTraceId(),
			Detail: fmt.Sprintf("connection=%s event_touchpoint=%s source=%s event_id=%s", conn.TouchpointID, ev.TouchpointId, ev.GetSource(), ev.GetEventId()),
		})
		log.Printf("[gateway] event touchpoint mismatch (conn=%s event=%s)", conn.TouchpointID, ev.TouchpointId)
		return false
	}
	if ev.EventId == "" || ev.Source == "" || ev.Cursor <= 0 {
		g.markEventInvalid(conn, "fields")
		return false
	}
	if len(ev.Payload) > 0 && !json.Valid(ev.Payload) {
		g.markEventInvalid(conn, "payload")
		return false
	}
	nowMs := g.now().UnixMilli()
	if ev.DedupKey == "" {
		ev.DedupKey = sign.DigestBytes([]byte(ev.Source + "|" + ev.EntityId + "|" + ev.EventId))
	}
	if ev.Priority == pb.Event_PRIORITY_UNSPECIFIED {
		ev.Priority = pb.Event_NORMAL
	}
	if !validSensitivity(ev.Sensitivity) {
		ev.Sensitivity = "S3"
	}
	if ev.OccurredAtMs == 0 {
		ev.OccurredAtMs = nowMs
	}
	if len(ev.Payload) == 0 {
		ev.Payload = []byte("{}")
	}

	res, err := g.st.AppendEvent(conn.TouchpointID, ev, nowMs, g.cfg.DedupWindowMs)
	if err != nil {
		log.Printf("[gateway] append event failed: %v", err)
		return false
	}
	if res.Duplicate {
		if res.DupReason == "cursor" {
			g.stats.EventsDuplicateCursor.Add(1)
			obs.Default().Counter("agentos.events.duplicate", map[string]string{"reason": "cursor"}, 1)
		} else {
			g.stats.EventsDuplicateDedup.Add(1)
			obs.Default().Counter("agentos.events.duplicate", map[string]string{"reason": "dedup_key"}, 1)
		}
	} else {
		g.stats.EventsAccepted.Add(1)
		obs.Default().Counter("agentos.events.accepted", map[string]string{"source": ev.Source}, 1)
		if g.disp != nil {
			g.disp.Notify()
		}
	}
	return true
}

func validSensitivity(v string) bool {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "S0", "S1", "S2", "S3":
		return true
	}
	return false
}

func (g *Gateway) reaper() {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-g.ctx.Done():
			return
		case <-ticker.C:
			nowMs := g.now().UnixMilli()
			timeout := g.cfg.Heartbeat.TimeoutMs
			var timedOut []*Conn
			activeTP := map[string]string{}
			g.mu.Lock()
			for _, c := range g.conns {
				st := c.getState()
				if st == StateActive || st == StateDegraded {
					activeTP[c.TouchpointID] = c.ID
				}
				if c.Builtin {
					c.mu.Lock()
					c.lastHeartbeatMs = nowMs
					c.mu.Unlock()
					continue
				}
				if st != StateActive && st != StateRegistering && st != StateDegraded && st != StateDraining {
					continue
				}
				c.mu.Lock()
				last := c.lastHeartbeatMs
				c.mu.Unlock()
				if nowMs-last > timeout {
					timedOut = append(timedOut, c)
				}
			}
			g.mu.Unlock()
			for tpID, connID := range activeTP {
				_ = g.reg.RefreshLease(tpID, 0)
				if g.relay != nil {
					_ = g.relay.refreshOwner(tpID, connID)
				}
			}
			for _, c := range timedOut {
				g.stats.HeartbeatTimeouts.Add(1)
				_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, TouchpointID: c.TouchpointID, Decision: "heartbeat_timeout", Detail: "connection_id=" + c.ID})
				c.close()
			}
			if g.IsColdStart() {
				g.maybeEndColdStart()
			}
		}
	}
}
