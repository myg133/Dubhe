package gateway

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"log"

	"github.com/google/uuid"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/shared/identity"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (g *Gateway) Channel(stream pb.TouchpointCore_ChannelServer) error {
	first, err := stream.Recv()
	if err != nil {
		return nil
	}
	hello := first.GetHello()
	if hello == nil {
		_ = stream.Send(rejectWelcome("first frame must be Hello", g.cfg.ProtocolVersion))
		return nil
	}
	var peerID *identity.PeerIdentity
	if g.transportMode() != "dev_plaintext" {
		pid, err := g.peerIdentity(stream.Context())
		if err != nil {
			g.stats.MTLSRejected.Add(1)
			_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, Decision: "mtls_rejected", Detail: "code=" + identity.CodeMTLSHandshake + " " + err.Error()})
			_ = stream.Send(rejectWelcome("client workload identity unavailable", g.cfg.ProtocolVersion))
			return nil
		}
		peerID = pid
		if mismatch := checkPeerBinding(peerID, hello); mismatch != "" {
			g.stats.IdentityMismatchRejected.Add(1)
			g.stats.HelloRejected.Add(1)
			_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, TouchpointID: hello.TouchpointId, Decision: "hello_rejected",
				Detail: "code=" + identity.CodeWorkloadIdentityMismatch + " " + mismatch + " cert_identity=" + peerID.ID + " serial=" + peerID.SerialHex})
			_ = stream.Send(rejectWelcome(mismatch, g.cfg.ProtocolVersion))
			return nil
		}
	}
	if g.isQuarantined(hello.TouchpointId) {
		g.stats.HelloRejected.Add(1)
		if st, ok := g.reg.Quarantine(hello.TouchpointId); ok {
			_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, TouchpointID: hello.TouchpointId, Decision: "hello_rejected", Detail: "code=touchpoint_quarantined reason=" + st.Reason})
		}
		_ = stream.Send(rejectWelcome("touchpoint_quarantined", g.cfg.ProtocolVersion))
		return nil
	}
	pub, rejectReason := g.verifyHello(hello)
	if rejectReason != "" {
		g.stats.HelloRejected.Add(1)
		_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, Decision: "hello_rejected", TouchpointID: hello.TouchpointId, Detail: rejectReason})
		_ = stream.Send(rejectWelcome(rejectReason, g.cfg.ProtocolVersion))
		return nil
	}

	nowMs := g.now().UnixMilli()
	certID, certSerial := "", ""
	if peerID != nil {
		certID = peerID.ID
		certSerial = peerID.SerialHex
	}
	connCtx, cancel := context.WithCancel(g.ctx)
	conn := &Conn{
		ID:              "conn-" + uuid.NewString()[:12],
		TouchpointID:    hello.TouchpointId,
		OwnerDept:       hello.OwnerDept,
		Scope:           hello.Scope,
		PublicKey:       pub,
		State:           StateRegistering,
		CreatedAtMs:     nowMs,
		CertIdentity:    certID,
		CertSerial:      certSerial,
		stream:          stream,
		sendCh:          make(chan *pb.CoreMessage, 512),
		done:            make(chan struct{}),
		cancel:          cancel,
		lastHeartbeatMs: nowMs,
		pendingSkills:   map[string]chan *pb.TouchpointMessage{},
		receiptWaiters:  map[string][]chan *pb.Receipt{},
		ackWaiters:      map[string]chan *pb.Ack{},
	}

	g.mu.Lock()

	if old, ok := g.byTP[hello.TouchpointId]; ok && old != conn {
		old.close()
	}
	g.conns[conn.ID] = conn
	g.byTP[hello.TouchpointId] = conn
	g.mu.Unlock()

	defer func() {
		conn.close()
		g.mu.Lock()
		delete(g.conns, conn.ID)
		if cur, ok := g.byTP[hello.TouchpointId]; ok && cur == conn {
			delete(g.byTP, hello.TouchpointId)
			g.mu.Unlock()
			if g.relay != nil {
				g.relay.clearOwner(hello.TouchpointId, conn.ID)
			}
			if conn.getState() == StateRetired {
				return
			}
			_ = g.reg.SetConnected(hello.TouchpointId, false, conn.ID)
			_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, Decision: "touchpoint_disconnected", TouchpointID: hello.TouchpointId, Detail: "connection_id=" + conn.ID})
			g.notifyTouchpointState(hello.TouchpointId)
			return
		}
		g.mu.Unlock()
	}()

	acked, err := g.st.AckedCursors(conn.TouchpointID)
	if err != nil {
		return nil
	}
	credit, creditAction, _ := g.computeCredit()
	conn.mu.Lock()
	conn.lastCreditSent = credit
	conn.lastActionSent = creditAction
	conn.creditGranted = int64(credit)
	conn.creditConsumed = 0
	conn.mu.Unlock()
	welcome := &pb.Welcome{
		Accepted:                true,
		ConnectionId:            conn.ID,
		AcceptedProtocolVersion: g.cfg.ProtocolVersion,
		CorePublicKey:           append([]byte(nil), g.kp.Public...),
		AckedCursors:            acked,
		InitialCredit:           credit,
		CreditWindow:            g.cfg.Credit.Window,
		HeartbeatIntervalMs:     g.cfg.Heartbeat.IntervalMs,
		ColdStart:               g.IsColdStart(),
		ConnectionState:         StateRegistering,
		ServerTimeMs:            nowMs,
	}
	if err := stream.Send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_Welcome{Welcome: welcome}}); err != nil {
		return nil
	}

	go func() {
		for {
			select {
			case <-conn.done:
				return
			case <-connCtx.Done():
				return
			case msg := <-conn.sendCh:
				if err := stream.Send(msg); err != nil {
					log.Printf("[gateway] send to %s failed: %v", conn.TouchpointID, err)
					conn.close()
					return
				}
			}
		}
	}()

	type recvItem struct {
		msg *pb.TouchpointMessage
		err error
	}
	recvCh := make(chan recvItem, 16)
	go func() {
		for {
			msg, err := stream.Recv()
			select {
			case recvCh <- recvItem{msg: msg, err: err}:
			case <-connCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-connCtx.Done():
			return nil
		case item := <-recvCh:
			if item.err != nil {
				return nil
			}
			g.handleMessage(conn, item.msg)
		}
	}
}

func rejectWelcome(reason, protoVer string) *pb.CoreMessage {
	return &pb.CoreMessage{
		ProtocolVersion: protoVer,
		Body: &pb.CoreMessage_Welcome{Welcome: &pb.Welcome{
			Accepted:                false,
			RejectReason:            reason,
			AcceptedProtocolVersion: protoVer,
		}},
	}
}

func (g *Gateway) peerIdentity(ctx context.Context) (*identity.PeerIdentity, error) {
	p, ok := peer.FromContext(ctx)
	if !ok || p.AuthInfo == nil {
		return nil, identity.NewAuthError(identity.CodeMTLSHandshake, "no TLS peer info")
	}
	tlsInfo, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok {
		return nil, identity.NewAuthError(identity.CodeMTLSHandshake, "peer auth info is not TLS")
	}
	if len(tlsInfo.State.PeerCertificates) == 0 {
		return nil, identity.NewAuthError(identity.CodeMTLSHandshake, "missing client certificate")
	}
	return g.workloadIdentity().MapCertificate(tlsInfo.State.PeerCertificates[0])
}

func checkPeerBinding(pe *identity.PeerIdentity, h *pb.Hello) string {
	if pe == nil || h == nil {
		return ""
	}
	if pe.ID != h.TouchpointId {
		return fmt.Sprintf("workload identity mismatch: certificate identity %q does not match touchpoint_id %q", pe.ID, h.TouchpointId)
	}
	if pe.OwnerDept != "" && pe.OwnerDept != h.OwnerDept {
		return fmt.Sprintf("workload identity mismatch: certificate owner_dept %q does not match hello owner_dept %q", pe.OwnerDept, h.OwnerDept)
	}
	if pe.Scope != "" && pe.Scope != h.Scope {
		return fmt.Sprintf("workload identity mismatch: certificate scope %q does not match hello scope %q", pe.Scope, h.Scope)
	}
	return ""
}

func (g *Gateway) verifyHello(h *pb.Hello) (ed25519.PublicKey, string) {
	if h.TouchpointId == "" {
		return nil, "hello missing touchpoint_id"
	}
	if h.ProtocolVersion != g.cfg.ProtocolVersion {
		return nil, fmt.Sprintf("unsupported protocol_version %q (server supports %s)", h.ProtocolVersion, g.cfg.ProtocolVersion)
	}
	if len(h.PublicKey) != ed25519.PublicKeySize {
		return nil, "invalid public key"
	}
	pub := ed25519.PublicKey(append([]byte(nil), h.PublicKey...))
	if !sign.Verify(pub, sign.HelloSignMessage(h.TouchpointId, h.ProtocolVersion, h.TimestampMs), h.AuthSignature) {
		return nil, "hello auth signature invalid"
	}
	nowMs := g.now().UnixMilli()
	diff := nowMs - h.TimestampMs
	if diff < 0 {
		diff = -diff
	}
	if diff > 5*60*1000 {
		return nil, "hello timestamp outside allowed skew"
	}
	var pin *config.ExpectedTouchpoint
	for i := range g.cfg.ExpectedTouchpoints {
		if g.cfg.ExpectedTouchpoints[i].TouchpointID == h.TouchpointId {
			pin = &g.cfg.ExpectedTouchpoints[i]
			break
		}
	}
	if pin == nil {
		return nil, "touchpoint not in expected/allow list"
	}
	pinnedPub, err := sign.DecodePublicKey(pin.PublicKey)
	if err != nil {
		return nil, "server pin misconfigured for touchpoint"
	}
	if !bytes.Equal(pinnedPub, pub) {
		return nil, "public key does not match pinned key"
	}
	if pin.OwnerDept != "" && pin.OwnerDept != h.OwnerDept {
		return nil, "owner_dept does not match pinned owner"
	}
	if pin.Scope != "" && pin.Scope != h.Scope {
		return nil, "scope does not match pinned scope"
	}
	return pub, ""
}

func (g *Gateway) handleMessage(conn *Conn, msg *pb.TouchpointMessage) {
	if msg == nil {
		return
	}
	switch b := msg.Body.(type) {
	case *pb.TouchpointMessage_Register:
		g.handleRegister(conn, b.Register)
	case *pb.TouchpointMessage_ManifestChanged:
		g.handleManifestChanged(conn, b.ManifestChanged)
	case *pb.TouchpointMessage_Event:
		g.handleEvent(conn, b.Event)
	case *pb.TouchpointMessage_Heartbeat:
		g.handleHeartbeat(conn, b.Heartbeat)
	case *pb.TouchpointMessage_Receipt:
		g.handleReceipt(conn, b.Receipt)
	case *pb.TouchpointMessage_Ack:
		g.handleAck(conn, b.Ack)

	case *pb.TouchpointMessage_SkillSummary:
		g.routeSkillMsg(conn, b.SkillSummary.GetRequestId(), skillEnvelope{summary: b.SkillSummary})
	case *pb.TouchpointMessage_SkillDocument:
		g.routeSkillMsg(conn, b.SkillDocument.GetRequestId(), skillEnvelope{doc: b.SkillDocument})
	case *pb.TouchpointMessage_ApprovalRequest:
		g.stats.ApprovalRequestsReceived.Add(1)
		g.dispatchApprovalRequest(conn, b.ApprovalRequest)
	case *pb.TouchpointMessage_Error:
		log.Printf("[gateway] touchpoint %s error frame: code=%s message=%s", conn.TouchpointID, b.Error.GetCode(), b.Error.GetMessage())
	}
}
