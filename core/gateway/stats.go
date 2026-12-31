package gateway

import (
	"sort"
	"sync/atomic"
)

type Stats struct {
	EventsReceived              atomic.Int64
	EventsAccepted              atomic.Int64
	EventsDuplicateCursor       atomic.Int64
	EventsDuplicateDedup        atomic.Int64
	EventsInvalid               atomic.Int64
	EventsInvalidFields         atomic.Int64
	EventsInvalidPayload        atomic.Int64
	EventsInvalidTouchpoint     atomic.Int64
	ReceiptsReceived            atomic.Int64
	ReceiptsInvalid             atomic.Int64
	ReceiptsInvalidSignature    atomic.Int64
	BackpressureSent            atomic.Int64
	CreditGrantsSent            atomic.Int64
	RegisterAccepted            atomic.Int64
	RegisterRejected            atomic.Int64
	HelloRejected               atomic.Int64
	HeartbeatTimeouts           atomic.Int64
	AcksReceived                atomic.Int64
	CommandsDispatched          atomic.Int64
	CommandsRejectedDegraded    atomic.Int64
	CommandsRejectedDraining    atomic.Int64
	CommandsRejectedUnsupported atomic.Int64
	TouchpointDegraded          atomic.Int64
	TouchpointRecovered         atomic.Int64
	TouchpointDraining          atomic.Int64
	TouchpointRetired           atomic.Int64
	ManifestChanged             atomic.Int64
	ApprovalRequestsReceived    atomic.Int64
	MTLSRejected                atomic.Int64
	CertRevokedRejected         atomic.Int64
	IdentityMismatchRejected    atomic.Int64
}

type StatsSnapshot struct {
	EventsReceived              int64 `json:"events_received"`
	EventsAccepted              int64 `json:"events_accepted"`
	EventsDuplicateCursor       int64 `json:"events_duplicate_cursor"`
	EventsDuplicateDedup        int64 `json:"events_duplicate_dedup_key"`
	EventsInvalid               int64 `json:"events_invalid"`
	EventsInvalidFields         int64 `json:"events_invalid_fields"`
	EventsInvalidPayload        int64 `json:"events_invalid_payload"`
	EventsInvalidTouchpoint     int64 `json:"events_invalid_touchpoint"`
	ReceiptsReceived            int64 `json:"receipts_received"`
	ReceiptsInvalid             int64 `json:"receipts_invalid"`
	ReceiptsInvalidSignature    int64 `json:"receipts_invalid_signature"`
	BackpressureSent            int64 `json:"backpressure_sent"`
	CreditGrantsSent            int64 `json:"credit_grants_sent"`
	RegisterAccepted            int64 `json:"register_accepted"`
	RegisterRejected            int64 `json:"register_rejected"`
	HelloRejected               int64 `json:"hello_rejected"`
	HeartbeatTimeouts           int64 `json:"heartbeat_timeouts"`
	AcksReceived                int64 `json:"acks_received"`
	CommandsDispatched          int64 `json:"commands_dispatched"`
	CommandsRejectedDegraded    int64 `json:"commands_rejected_degraded"`
	CommandsRejectedDraining    int64 `json:"commands_rejected_draining"`
	CommandsRejectedUnsupported int64 `json:"commands_rejected_unsupported"`
	TouchpointDegraded          int64 `json:"touchpoint_degraded"`
	TouchpointRecovered         int64 `json:"touchpoint_recovered"`
	TouchpointDraining          int64 `json:"touchpoint_draining"`
	TouchpointRetired           int64 `json:"touchpoint_retired"`
	ManifestChanged             int64 `json:"manifest_changed"`
	ApprovalRequestsReceived    int64 `json:"approval_requests_received"`
	MTLSRejected                int64 `json:"mtls_rejected"`
	CertRevokedRejected         int64 `json:"cert_revoked_rejected"`
	IdentityMismatchRejected    int64 `json:"identity_mismatch_rejected"`
}

func (s *Stats) snapshot() StatsSnapshot {
	return StatsSnapshot{
		EventsReceived:              s.EventsReceived.Load(),
		EventsAccepted:              s.EventsAccepted.Load(),
		EventsDuplicateCursor:       s.EventsDuplicateCursor.Load(),
		EventsDuplicateDedup:        s.EventsDuplicateDedup.Load(),
		EventsInvalid:               s.EventsInvalid.Load(),
		EventsInvalidFields:         s.EventsInvalidFields.Load(),
		EventsInvalidPayload:        s.EventsInvalidPayload.Load(),
		EventsInvalidTouchpoint:     s.EventsInvalidTouchpoint.Load(),
		ReceiptsReceived:            s.ReceiptsReceived.Load(),
		ReceiptsInvalid:             s.ReceiptsInvalid.Load(),
		ReceiptsInvalidSignature:    s.ReceiptsInvalidSignature.Load(),
		BackpressureSent:            s.BackpressureSent.Load(),
		CreditGrantsSent:            s.CreditGrantsSent.Load(),
		RegisterAccepted:            s.RegisterAccepted.Load(),
		RegisterRejected:            s.RegisterRejected.Load(),
		HelloRejected:               s.HelloRejected.Load(),
		HeartbeatTimeouts:           s.HeartbeatTimeouts.Load(),
		AcksReceived:                s.AcksReceived.Load(),
		CommandsDispatched:          s.CommandsDispatched.Load(),
		CommandsRejectedDegraded:    s.CommandsRejectedDegraded.Load(),
		CommandsRejectedDraining:    s.CommandsRejectedDraining.Load(),
		CommandsRejectedUnsupported: s.CommandsRejectedUnsupported.Load(),
		TouchpointDegraded:          s.TouchpointDegraded.Load(),
		TouchpointRecovered:         s.TouchpointRecovered.Load(),
		TouchpointDraining:          s.TouchpointDraining.Load(),
		TouchpointRetired:           s.TouchpointRetired.Load(),
		ManifestChanged:             s.ManifestChanged.Load(),
		ApprovalRequestsReceived:    s.ApprovalRequestsReceived.Load(),
		MTLSRejected:                s.MTLSRejected.Load(),
		CertRevokedRejected:         s.CertRevokedRejected.Load(),
		IdentityMismatchRejected:    s.IdentityMismatchRejected.Load(),
	}
}

type ConnStatus struct {
	ConnectionID    string           `json:"connection_id"`
	TouchpointID    string           `json:"touchpoint_id"`
	State           string           `json:"state"`
	LastHeartbeatMs int64            `json:"last_heartbeat_ms"`
	LastCreditSent  int32            `json:"last_credit_sent"`
	LastActionSent  string           `json:"last_action_sent"`
	HasManifest     bool             `json:"has_manifest"`
	CertIdentity    string           `json:"cert_identity,omitempty"`
	CertSerial      string           `json:"cert_serial,omitempty"`
	LagMs           int64            `json:"lag_ms"`
	QueueDepth      int32            `json:"queue_depth"`
	CreditsRemain   int32            `json:"credits_remaining"`
	AckedCommandSeq int64            `json:"acked_command_seq"`
	CreditGranted   int64            `json:"credit_granted_total"`
	CreditConsumed  int64            `json:"credit_consumed_total"`
	AckedCursors    map[string]int64 `json:"acked_cursors,omitempty"`
}

type Status struct {
	ColdStart           bool          `json:"cold_start"`
	ExpectedTouchpoints []string      `json:"expected_touchpoints"`
	ColdStartForced     bool          `json:"cold_start_forced"`
	TransportMode       string        `json:"transport_mode"`
	IdentityProvider    string        `json:"identity_provider"`
	RevokedCerts        int           `json:"revoked_certs"`
	Backlog             int64         `json:"backlog"`
	Credit              int32         `json:"credit"`
	CreditAction        string        `json:"credit_action"`
	Connections         []ConnStatus  `json:"connections"`
	Stats               StatsSnapshot `json:"stats"`
}

func (g *Gateway) Status() Status {
	credit, action, backlog := g.computeCredit()
	g.mu.Lock()
	st := Status{
		ColdStart:           g.coldStart,
		ExpectedTouchpoints: append([]string(nil), g.cfg.ColdStart.ExpectedTouchpoints...),
		ColdStartForced:     g.coldStartForced,
		TransportMode:       g.transportMode(),
		IdentityProvider:    g.cfg.Security.Identity.Provider,
		RevokedCerts:        g.RevokedCertCount(),
		Backlog:             backlog,
		Credit:              credit,
		CreditAction:        action,
		Stats:               g.stats.snapshot(),
	}
	for _, c := range g.conns {
		acked, _ := g.st.AckedCursors(c.TouchpointID)
		c.mu.Lock()
		cs := ConnStatus{
			ConnectionID:    c.ID,
			TouchpointID:    c.TouchpointID,
			State:           c.State,
			LastHeartbeatMs: c.lastHeartbeatMs,
			LastCreditSent:  c.lastCreditSent,
			LastActionSent:  c.lastActionSent,
			CertIdentity:    c.CertIdentity,
			CertSerial:      c.CertSerial,
			AckedCursors:    acked,
			LagMs:           c.lastLagMs,
			QueueDepth:      c.lastQueueDepth,
			CreditsRemain:   c.lastCredits,
			AckedCommandSeq: c.ackedCommandSeq,
			CreditGranted:   c.creditGranted,
			CreditConsumed:  c.creditConsumed,
		}
		c.mu.Unlock()
		if info, ok := g.reg.Get(c.TouchpointID); ok {
			cs.HasManifest = info.Manifest != nil
		}
		st.Connections = append(st.Connections, cs)
	}
	g.mu.Unlock()
	sort.Slice(st.Connections, func(i, j int) bool { return st.Connections[i].TouchpointID < st.Connections[j].TouchpointID })
	return st
}
