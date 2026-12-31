package gateway

import (
	"errors"
	"fmt"
	"log"

	"agentos/core/audit"
	"agentos/core/registry"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (g *Gateway) handleRegister(conn *Conn, reg *pb.CapabilityManifestRegister) {
	if g.isQuarantined(conn.TouchpointID) {
		g.rejectRegister(conn, "register_rejected", "touchpoint_quarantined")
		return
	}
	manifest := reg.GetManifest()
	if manifest == nil {
		g.rejectRegister(conn, "register_rejected", "missing manifest")
		return
	}
	if err := sign.VerifyManifest(conn.publicKey(), manifest); err != nil {
		g.rejectRegister(conn, "register_rejected", "manifest signature/version invalid: "+err.Error())
		return
	}
	normalized, warnings, err := registry.ValidateManifest(manifest, conn.TouchpointID)
	if err != nil {
		g.rejectRegister(conn, "register_rejected", "manifest contract invalid: "+err.Error())
		return
	}
	kind := conn.Kind
	if kind == "" {
		kind = "external"
		if conn.Builtin {
			kind = "self"
		}
	}
	info := &registry.TouchpointInfo{
		TouchpointID:    conn.TouchpointID,
		Kind:            kind,
		Builtin:         conn.Builtin,
		OwnerDept:       conn.OwnerDept,
		Scope:           conn.Scope,
		PublicKey:       conn.publicKey(),
		Manifest:        normalized,
		ManifestVersion: normalized.ManifestVersion,
		Tools:           map[string]*pb.ToolContract{},
		Skills:          normalized.Skills,
		EventSources:    normalized.Events,
		Connected:       true,
		ConnectionID:    conn.ID,
		RegisteredAtMs:  conn.CreatedAtMs,
		Warnings:        warnings,
	}
	for _, t := range normalized.Tools {
		info.Tools[t.Name] = t
	}
	if err := g.reg.Register(info); err != nil {
		if errors.Is(err, registry.ErrStaleConnection) {
			g.rejectRegister(conn, "register_stale", err.Error())
		} else {
			g.rejectRegister(conn, "register_unavailable", "registry unavailable: "+err.Error())
		}
		return
	}
	conn.mu.Lock()
	conn.State = StateActive
	conn.lastHeartbeatMs = g.now().UnixMilli()
	conn.mu.Unlock()
	if g.relay != nil {
		if err := g.relay.setOwner(conn.TouchpointID, conn.ID); err != nil {
			log.Printf("[gateway] relay owner key set failed for %s: %v", conn.TouchpointID, err)
		}
	}

	grants := make([]*pb.SubscriptionGrant, 0, len(normalized.Events))
	for _, es := range normalized.Events {
		quota := int32(0)
		if es.EstimatedEventsPerMin > 0 {
			quota = int32(es.EstimatedEventsPerMin)
		}
		grants = append(grants, &pb.SubscriptionGrant{
			SubscriptionId: "sub-" + conn.TouchpointID + "-" + es.Source,
			Source:         es.Source,
			CursorStart:    0,
			QuotaPerMin:    quota,
		})
	}
	credit, creditAction, _ := g.computeCredit()
	conn.mu.Lock()
	conn.creditGranted = int64(credit)
	conn.creditConsumed = 0
	conn.grantSeq = 0
	conn.lastCreditSent = credit
	conn.lastActionSent = creditAction
	conn.eventsReceived = 0
	conn.eventsInvalid = 0
	conn.mu.Unlock()
	g.stats.RegisterAccepted.Add(1)
	_ = conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_RegisterAck{RegisterAck: &pb.RegisterAck{
		Accepted:                true,
		ManifestVersion:         normalized.ManifestVersion,
		Subscriptions:           grants,
		Credit:                  credit,
		AcceptedProtocolVersion: g.cfg.ProtocolVersion,
	}}})

	for _, gr := range grants {
		_ = conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_Subscribe{Subscribe: &pb.Subscribe{
			SubscriptionId: gr.SubscriptionId, Source: gr.Source, CursorStart: gr.CursorStart, QuotaPerMin: gr.QuotaPerMin,
		}}})
	}
	g.pushPoliciesToConn(conn)
	_, _ = g.audit.Append(audit.Record{
		EventType:       audit.TypeAdmin,
		Principal:       &audit.Principal{AgentID: "star-core"},
		TouchpointID:    conn.TouchpointID,
		Decision:        "touchpoint_registered",
		PolicyIDVersion: normalized.ManifestVersion,
		Detail: fmt.Sprintf("connection_id=%s tools=%d skills=%d events=%d warnings=%d",
			conn.ID, len(normalized.Tools), len(normalized.Skills), len(normalized.Events), len(warnings)),
	})
	for _, w := range warnings {
		log.Printf("[gateway] manifest contract warning (%s): %s", conn.TouchpointID, w)
	}
	g.maybeEndColdStart()
	g.notifyTouchpointState(conn.TouchpointID)
}

func (g *Gateway) rejectRegister(conn *Conn, decision, reason string) {
	g.stats.RegisterRejected.Add(1)
	_ = conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_RegisterAck{RegisterAck: &pb.RegisterAck{Accepted: false, Reason: reason}}})
	_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, TouchpointID: conn.TouchpointID, Decision: decision, Detail: reason})
	log.Printf("[gateway] register rejected for %s: %s", conn.TouchpointID, reason)
	conn.close()
}

func (g *Gateway) handleManifestChanged(conn *Conn, ch *pb.CapabilityManifestChanged) {
	if g.isQuarantined(conn.TouchpointID) {
		return
	}
	m := ch.GetManifest()
	if m == nil {
		return
	}
	if err := sign.VerifyManifest(conn.publicKey(), m); err != nil {
		log.Printf("[gateway] manifest changed signature invalid from %s: %v", conn.TouchpointID, err)
		return
	}
	normalized, warnings, err := registry.ValidateManifest(m, conn.TouchpointID)
	if err != nil {
		log.Printf("[gateway] manifest changed contract invalid from %s: %v", conn.TouchpointID, err)
		return
	}
	if ch.ManifestVersion != "" && ch.ManifestVersion != normalized.ManifestVersion {
		log.Printf("[gateway] manifest changed version mismatch from %s: frame=%s computed=%s", conn.TouchpointID, ch.ManifestVersion, normalized.ManifestVersion)
		return
	}
	oldInfo, _ := g.reg.Get(conn.TouchpointID)
	oldSources := map[string]bool{}
	if oldInfo != nil {
		for _, es := range oldInfo.EventSources {
			oldSources[es.Source] = true
		}
	}
	newSources := map[string]bool{}
	for _, es := range normalized.Events {
		newSources[es.Source] = true
	}
	kind := conn.Kind
	if kind == "" {
		kind = "external"
		if conn.Builtin {
			kind = "self"
		}
	}
	info := &registry.TouchpointInfo{
		TouchpointID:    conn.TouchpointID,
		Kind:            kind,
		Builtin:         conn.Builtin,
		OwnerDept:       conn.OwnerDept,
		Scope:           conn.Scope,
		PublicKey:       conn.publicKey(),
		Manifest:        normalized,
		ManifestVersion: normalized.ManifestVersion,
		Tools:           map[string]*pb.ToolContract{},
		Skills:          normalized.Skills,
		EventSources:    normalized.Events,
		Connected:       conn.getState() == StateActive || conn.getState() == StateDegraded,
		ConnectionID:    conn.ID,
		RegisteredAtMs:  conn.CreatedAtMs,
		Warnings:        warnings,
	}
	for _, t := range normalized.Tools {
		info.Tools[t.Name] = t
	}
	if err := g.reg.Register(info); err != nil {
		log.Printf("[gateway] manifest changed registry update failed from %s: %v", conn.TouchpointID, err)
		return
	}
	for _, es := range normalized.Events {
		if !oldSources[es.Source] {
			quota := int32(0)
			if es.EstimatedEventsPerMin > 0 {
				quota = int32(es.EstimatedEventsPerMin)
			}
			_ = conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_Subscribe{Subscribe: &pb.Subscribe{
				SubscriptionId: "sub-" + conn.TouchpointID + "-" + es.Source, Source: es.Source, QuotaPerMin: quota,
			}}})
		}
	}
	if oldInfo != nil {
		for _, es := range oldInfo.EventSources {
			if !newSources[es.Source] {
				_ = conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_Unsubscribe{Unsubscribe: &pb.Unsubscribe{
					SubscriptionId: "sub-" + conn.TouchpointID + "-" + es.Source, Source: es.Source,
				}}})
			}
		}
	}
	g.stats.ManifestChanged.Add(1)
	_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, TouchpointID: conn.TouchpointID, Decision: "manifest_changed", PolicyIDVersion: normalized.ManifestVersion,
		Detail: fmt.Sprintf("added=%v removed=%v changed=%v skills=%d warnings=%d", ch.GetAdded(), ch.GetRemoved(), ch.GetChanged(), len(normalized.Skills), len(warnings))})
}
