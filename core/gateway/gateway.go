package gateway

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/pipeline"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/identity"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	StateRegistering  = "registering"
	StateActive       = "active"
	StateDegraded     = "degraded"
	StateDraining     = "draining"
	StateRetired      = "retired"
	StateDisconnected = "disconnected"
)

const (
	CreditActionNormal = "normal"
	CreditActionSlow   = "slow"
	CreditActionPause  = "pause"
)

const budgetPolicyVersionDefault = "budget-config-v1"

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

type Conn struct {
	ID           string
	TouchpointID string
	OwnerDept    string
	Scope        string
	Kind         string
	Builtin      bool
	PublicKey    ed25519.PublicKey
	State        string
	CreatedAtMs  int64
	CertIdentity string
	CertSerial   string

	stream pb.TouchpointCore_ChannelServer
	sendCh chan *pb.CoreMessage
	done   chan struct{}
	once   sync.Once
	cancel context.CancelFunc

	mu              sync.Mutex
	lastHeartbeatMs int64
	lastCreditSent  int32
	lastActionSent  string
	cmdSeq          int64
	pendingSkills   map[string]chan *pb.TouchpointMessage
	receiptWaiters  map[string][]chan *pb.Receipt
	ackWaiters      map[string]chan *pb.Ack
	receiptsRouted  int
	ackedCommandSeq int64
	creditGranted   int64
	creditConsumed  int64
	grantSeq        int64
	eventsReceived  int64
	eventsInvalid   int64
	lastLagMs       int64
	lastQueueDepth  int32
	lastCredits     int32
}

func (c *Conn) close() {
	c.once.Do(func() {
		close(c.done)
		if c.cancel != nil {
			c.cancel()
		}
	})
}

func (c *Conn) send(msg *pb.CoreMessage) error {
	select {
	case c.sendCh <- msg:
		return nil
	case <-c.done:
		return errors.New("connection closed")
	}
}

func (c *Conn) getState() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.State
}

func (c *Conn) nextCmdSeq() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cmdSeq++
	return c.cmdSeq
}

func (c *Conn) addWaiter(key string, ch chan *pb.Receipt) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.receiptWaiters[key] = append(c.receiptWaiters[key], ch)
}

func (c *Conn) removeWaiter(key string, ch chan *pb.Receipt) {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := c.receiptWaiters[key]
	for i, w := range list {
		if w == ch {
			c.receiptWaiters[key] = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(c.receiptWaiters[key]) == 0 {
		delete(c.receiptWaiters, key)
	}
}

func (c *Conn) addAckWaiter(cmdID string, ch chan *pb.Ack) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ackWaiters == nil {
		c.ackWaiters = map[string]chan *pb.Ack{}
	}
	c.ackWaiters[cmdID] = ch
}

func (c *Conn) removeAckWaiter(cmdID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.ackWaiters, cmdID)
}

func (c *Conn) inflightCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, list := range c.receiptWaiters {
		n += len(list)
	}
	return n
}

type Gateway struct {
	pb.UnimplementedTouchpointCoreServer

	cfg   *config.Config
	kp    *sign.KeyPair
	st    *store.Store
	reg   *registry.Registry
	audit *audit.Logger
	disp  *pipeline.Dispatcher
	gov   *governance.Governance

	mu               sync.Mutex
	creditMu         sync.Mutex
	conns            map[string]*Conn
	byTP             map[string]*Conn
	coldStart        bool
	coldStartStartMs int64
	coldStartForced  bool
	coldTimer        *time.Timer
	started          bool
	ctx              context.Context
	cancel           context.CancelFunc
	lis              net.Listener
	grpc             *grpc.Server
	now              func() time.Time

	approvalHandlerMu   sync.RWMutex
	approvalHandler     func(tpID string, req *pb.ApprovalRequest)
	quarantineHandlerMu sync.RWMutex
	quarantineHandler   func(tpID, serial, reason, actor string)
	govEventMu          sync.Mutex
	anomalySeen         map[string]int64

	policyMu      sync.RWMutex
	triggerSource func() []config.TriggerConfig
	budgetSource  func(touchpointID string) (config.BudgetConfig, string, int64, bool)

	stats Stats

	relay *gatewayRelay

	revMu   sync.RWMutex
	revoked map[string]bool
	crl     *x509.RevocationList
	wi      identity.WorkloadIdentity
}

func New(cfg *config.Config, kp *sign.KeyPair, st *store.Store, reg *registry.Registry, au *audit.Logger, disp *pipeline.Dispatcher, gov *governance.Governance) *Gateway {
	g := &Gateway{
		cfg:     cfg,
		kp:      kp,
		st:      st,
		reg:     reg,
		audit:   au,
		disp:    disp,
		gov:     gov,
		conns:   map[string]*Conn{},
		byTP:    map[string]*Conn{},
		now:     time.Now,
		revoked: map[string]bool{},
	}
	wi, err := identity.NewWorkloadIdentity(cfg.Security.Identity.Provider, cfg.Security.Identity.TrustDomain)
	if err == nil {
		g.wi = wi
	}
	g.coldStart = len(cfg.ColdStart.ExpectedTouchpoints) > 0
	g.coldStartStartMs = g.now().UnixMilli()
	return g
}

func (g *Gateway) SetClock(fn func() time.Time) { g.now = fn }

func (g *Gateway) SetTriggerPolicySource(fn func() []config.TriggerConfig) {
	g.policyMu.Lock()
	g.triggerSource = fn
	g.policyMu.Unlock()
}

func (g *Gateway) SetBudgetPolicySource(fn func(touchpointID string) (config.BudgetConfig, string, int64, bool)) {
	g.policyMu.Lock()
	g.budgetSource = fn
	g.policyMu.Unlock()
}

func (g *Gateway) SetRelay(cfg RelayConfig) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.relay = newGatewayRelay(g, cfg)
}

func (g *Gateway) transportMode() string {
	m := g.cfg.Security.Transport.Mode
	if m == "" {
		m = "mtls"
	}
	return m
}

func (g *Gateway) loadRevocation() error {
	rev := map[string]bool{}
	if err := g.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BRevoked)).ForEach(func(k, v []byte) error {
			if n := identity.NormalizeSerial(string(k)); n != "" {
				rev[n] = true
			}
			return nil
		})
	}); err != nil {
		return err
	}
	fileSerials, err := identity.LoadRevocationFile(g.cfg.Security.Transport.RevocationFile)
	if err != nil {
		return err
	}
	for _, s := range fileSerials {
		rev[identity.NormalizeSerial(s)] = true
	}
	crl, err := identity.LoadCRLFile(g.cfg.Security.Transport.CRLFile)
	if err != nil {
		return err
	}
	g.revMu.Lock()
	g.revoked = rev
	g.crl = crl
	g.revMu.Unlock()
	return nil
}

func (g *Gateway) workloadIdentity() identity.WorkloadIdentity {
	if g.wi != nil {
		return g.wi
	}
	wi, err := identity.NewWorkloadIdentity(g.cfg.Security.Identity.Provider, g.cfg.Security.Identity.TrustDomain)
	if err == nil {
		return wi
	}
	wi, _ = identity.NewWorkloadIdentity("local", "agentos.local")
	return wi
}

func (g *Gateway) isRevoked(serial string) bool {
	n := identity.NormalizeSerial(serial)
	g.revMu.RLock()
	defer g.revMu.RUnlock()
	return g.revoked[n]
}

func (g *Gateway) crlRejects(serial string) bool {
	g.revMu.RLock()
	crl := g.crl
	g.revMu.RUnlock()
	if crl == nil {
		return false
	}
	rejected, err := identity.CRLRejects(crl, serial, g.now())
	if err != nil {
		return true
	}
	return rejected
}

func (g *Gateway) verifyPeerConnection(cs tls.ConnectionState) error {
	if len(cs.PeerCertificates) == 0 {
		g.stats.MTLSRejected.Add(1)
		return identity.NewAuthError(identity.CodeMTLSHandshake, "client certificate required")
	}
	leaf := cs.PeerCertificates[0]
	serial := identity.CertSerialHex(leaf)
	pe, err := g.workloadIdentity().MapCertificate(leaf)
	if err != nil {
		g.stats.MTLSRejected.Add(1)
		_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, Decision: "mtls_rejected", Detail: "code=" + identity.CodeWorkloadIdentityMismatch + " " + err.Error() + " serial=" + serial})
		return err
	}
	if g.isRevoked(serial) || g.crlRejects(serial) {
		g.stats.CertRevokedRejected.Add(1)
		g.stats.MTLSRejected.Add(1)
		_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, TouchpointID: pe.ID, Decision: "mtls_rejected", Detail: "code=" + identity.CodeCertRevoked + " serial=" + serial + " subject=" + pe.Subject})
		return identity.NewAuthError(identity.CodeCertRevoked, "client certificate revoked")
	}
	return nil
}

func (g *Gateway) serverCredentials() (credentials.TransportCredentials, error) {
	tr := g.cfg.Security.Transport
	cert, err := identity.LoadTLSCertificate(tr.ServerCertFile, tr.ServerKeyFile)
	if err != nil {
		return nil, fmt.Errorf("gateway: load server certificate: %w", err)
	}
	caPath := tr.ClientCAFile
	if caPath == "" {
		caPath = tr.CAFile
	}
	pool, err := identity.LoadCertPool(caPath)
	if err != nil {
		return nil, fmt.Errorf("gateway: load client ca: %w", err)
	}
	tlsCfg := &tls.Config{
		MinVersion:       tls.VersionTLS12,
		Certificates:     []tls.Certificate{cert},
		ClientAuth:       tls.RequireAndVerifyClientCert,
		ClientCAs:        pool,
		VerifyConnection: g.verifyPeerConnection,
	}
	return credentials.NewTLS(tlsCfg), nil
}

func (g *Gateway) Start(ctx context.Context) error {
	if err := g.loadRevocation(); err != nil {
		return err
	}
	if err := g.loadQuarantine(); err != nil {
		return err
	}
	var opts []grpc.ServerOption
	if g.transportMode() != "dev_plaintext" {
		creds, err := g.serverCredentials()
		if err != nil {
			return err
		}
		opts = append(opts, grpc.Creds(creds))
	}
	g.mu.Lock()
	if g.started {
		g.mu.Unlock()
		return errors.New("gateway already started")
	}
	lis, err := net.Listen("tcp", g.cfg.GRPCListen)
	if err != nil {
		g.mu.Unlock()
		return err
	}
	g.lis = lis
	g.ctx, g.cancel = context.WithCancel(ctx)
	g.grpc = grpc.NewServer(opts...)
	pb.RegisterTouchpointCoreServer(g.grpc, g)
	g.started = true
	g.mu.Unlock()

	if g.relay != nil {
		if err := g.relay.start(g.ctx); err != nil {
			g.mu.Lock()
			g.started = false
			g.lis = nil
			g.mu.Unlock()
			_ = lis.Close()
			g.cancel()
			return err
		}
	}
	if g.IsColdStart() && g.cfg.ColdStart.MaxWaitMs > 0 {
		g.mu.Lock()
		g.coldTimer = time.AfterFunc(time.Duration(g.cfg.ColdStart.MaxWaitMs)*time.Millisecond, func() {
			g.forceEndColdStart("cold_start_max_wait_elapsed")
		})
		g.mu.Unlock()
	}
	go func() {
		if err := g.grpc.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			log.Printf("[gateway] grpc serve: %v", err)
		}
	}()
	go g.reaper()
	return nil
}

func (g *Gateway) Stop() {
	g.mu.Lock()
	if !g.started {
		g.mu.Unlock()
		return
	}
	g.cancel()
	conns := make([]*Conn, 0, len(g.conns))
	for _, c := range g.conns {
		conns = append(conns, c)
	}
	if g.coldTimer != nil {
		g.coldTimer.Stop()
	}
	g.started = false
	g.mu.Unlock()
	for _, c := range conns {
		c.close()
	}
	if g.relay != nil {
		g.relay.stop()
	}
	if g.grpc != nil {
		g.grpc.Stop()
	}
}

func (g *Gateway) Addr() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.lis == nil {
		return ""
	}
	return g.lis.Addr().String()
}

func (g *Gateway) IsColdStart() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.coldStart
}

func (g *Gateway) forceEndColdStart(reason string) {
	g.mu.Lock()
	was := g.coldStart
	if was {
		g.coldStart = false
		g.coldStartForced = true
	}
	g.mu.Unlock()
	if was {
		_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, Decision: "cold_start_end", Detail: reason})
		log.Printf("[gateway] cold start ended: %s", reason)
		if g.disp != nil {
			g.disp.NotifyAll()
		}
	}
}

func (g *Gateway) maybeEndColdStart() {
	g.mu.Lock()
	was := g.coldStart
	if was && g.reg.AllExpectedActive(g.cfg.ColdStart.ExpectedTouchpoints) {
		g.coldStart = false
		if g.coldTimer != nil {
			g.coldTimer.Stop()
		}
	}
	g.mu.Unlock()
	if was && !g.IsColdStart() {
		_, _ = g.audit.Append(audit.Record{EventType: audit.TypeAdmin, Principal: &audit.Principal{AgentID: "star-core"}, Decision: "cold_start_end", Detail: "expected touchpoints registered and active"})
		log.Printf("[gateway] cold start ended: all expected touchpoints active")
		if g.disp != nil {
			g.disp.NotifyAll()
		}
		g.updateCreditsAll()
	}
}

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
			return
		}
		g.mu.Unlock()
	}()

	acked, err := g.st.AckedCursors()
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
	if err := sign.VerifyManifest(conn.PublicKey, manifest); err != nil {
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
		PublicKey:       conn.PublicKey,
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
	if err := sign.VerifyManifest(conn.PublicKey, m); err != nil {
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
		PublicKey:       conn.PublicKey,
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

	res, err := g.st.AppendEvent(ev, nowMs, g.cfg.DedupWindowMs)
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

func (g *Gateway) handleReceipt(conn *Conn, r *pb.Receipt) {
	g.stats.ReceiptsReceived.Add(1)
	if r == nil {
		return
	}
	if r.TouchpointId == "" {
		r.TouchpointId = conn.TouchpointID
	}
	if r.TouchpointId != conn.TouchpointID {
		g.stats.ReceiptsInvalid.Add(1)
		obs.Default().Counter("agentos.receipts.invalid", map[string]string{"touchpoint": conn.TouchpointID, "reason": "touchpoint_mismatch"}, 1)
		return
	}
	if err := sign.VerifyReceipt(conn.PublicKey, r); err != nil {
		g.stats.ReceiptsInvalid.Add(1)
		g.stats.ReceiptsInvalidSignature.Add(1)
		obs.Default().Counter("agentos.receipts.invalid", map[string]string{"touchpoint": conn.TouchpointID, "reason": "signature"}, 1)
		_, _ = g.audit.Append(audit.Record{
			EventType: audit.TypeReceipt, TouchpointID: conn.TouchpointID, TaskID: r.TaskId, RunID: r.RunId, StepID: r.StepId,
			Principal: &audit.Principal{AgentID: "star-core"},
			ReceiptID: r.ReceiptId, Decision: "signature_invalid", TraceID: r.TraceId, Detail: err.Error(),
		})
		log.Printf("[gateway] invalid receipt signature from %s receipt=%s: %v", conn.TouchpointID, r.ReceiptId, err)
		return
	}
	g.checkReceiptAnomaly(conn.TouchpointID, r)

	if (r.Kind == "" || r.Kind == "command") && r.IdempotencyKey != "" && r.Decision == "allowed" {
		if err := g.storeReceipt(r); err != nil {
			log.Printf("[gateway] store receipt failed: %v", err)
		}
	}
	conn.mu.Lock()
	var waiters []chan *pb.Receipt
	if r.IdempotencyKey != "" {
		if list := conn.receiptWaiters[r.IdempotencyKey]; len(list) > 0 {
			waiters = append(waiters, list...)
			delete(conn.receiptWaiters, r.IdempotencyKey)
		}
	}
	if r.CommandId != "" && r.CommandId != r.IdempotencyKey {
		if list := conn.receiptWaiters[r.CommandId]; len(list) > 0 {
			waiters = append(waiters, list...)
			delete(conn.receiptWaiters, r.CommandId)
		}
	}
	conn.receiptsRouted++
	state := conn.State
	inflight := 0
	for _, list := range conn.receiptWaiters {
		inflight += len(list)
	}
	conn.mu.Unlock()
	for _, ch := range waiters {
		select {
		case ch <- r:
		default:
		}
	}
	obs.Default().Counter("agentos.receipts.received", map[string]string{
		"touchpoint": conn.TouchpointID, "decision": r.Decision, "outcome": r.Outcome, "kind": r.Kind,
	}, 1)
	if state == StateDraining && inflight == 0 {
		g.finishDrain(conn)
	}
}

func (g *Gateway) handleAck(conn *Conn, ack *pb.Ack) {
	if ack == nil {
		return
	}
	g.stats.AcksReceived.Add(1)
	conn.mu.Lock()
	if ack.AckedCommandSeq > conn.ackedCommandSeq {
		conn.ackedCommandSeq = ack.AckedCommandSeq
	}
	var chans []chan *pb.Ack
	for _, id := range ack.AckedCommandIds {
		if ch, ok := conn.ackWaiters[id]; ok {
			chans = append(chans, ch)
			delete(conn.ackWaiters, id)
		}
	}
	conn.mu.Unlock()
	for _, ch := range chans {
		select {
		case ch <- ack:
		default:
		}
	}
}

func (g *Gateway) storeReceipt(r *pb.Receipt) error {
	raw, err := store.MarshalProto(r)
	if err != nil {
		return err
	}
	return g.st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BReceipts)).Put([]byte(r.IdempotencyKey), raw)
	})
}

func (g *Gateway) LookupStoredReceipt(idemKey string) (*pb.Receipt, bool) {
	if idemKey == "" {
		return nil, false
	}
	var raw []byte
	err := g.st.View(func(tx *store.Tx) error {
		v := tx.Bucket([]byte(store.BReceipts)).Get([]byte(idemKey))
		if v != nil {
			raw = append([]byte(nil), v...)
		}
		return nil
	})
	if err != nil || len(raw) == 0 {
		return nil, false
	}
	r := &pb.Receipt{}
	if err := store.UnmarshalProto(raw, r); err != nil {
		return nil, false
	}
	return r, true
}

type skillEnvelope struct {
	summary *pb.SkillSummary
	doc     *pb.SkillDocument
}

func (g *Gateway) routeSkillMsg(conn *Conn, requestID string, env skillEnvelope) {
	if requestID == "" {
		return
	}
	conn.mu.Lock()
	ch := conn.pendingSkills[requestID]
	delete(conn.pendingSkills, requestID)
	conn.mu.Unlock()
	if ch == nil {
		return
	}
	msg := &pb.TouchpointMessage{ProtocolVersion: g.cfg.ProtocolVersion}
	if env.summary != nil {
		msg.Body = &pb.TouchpointMessage_SkillSummary{SkillSummary: env.summary}
	} else if env.doc != nil {
		msg.Body = &pb.TouchpointMessage_SkillDocument{SkillDocument: env.doc}
	}
	select {
	case ch <- msg:
	default:
	}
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

func budgetConfigToPB(b config.BudgetConfig) *pb.Budget {
	return &pb.Budget{
		MaxTokens:     b.MaxTokens,
		MaxCostUsd:    b.MaxCostUsd,
		MaxWallTimeMs: b.MaxWallTimeMs,
		MaxToolCalls:  b.MaxToolCalls,
		MaxWakeups:    b.MaxWakeups,
	}
}

func filterSpecForTrigger(tr config.TriggerConfig) string {
	spec := map[string]any{"conditions": tr.Conditions, "prefilter": tr.LocalPrefilter}
	raw, _ := json.Marshal(spec)
	return string(raw)
}

func (g *Gateway) pushPoliciesToConn(conn *Conn) {
	g.policyMu.RLock()
	triggerSource := g.triggerSource
	budgetSource := g.budgetSource
	g.policyMu.RUnlock()
	triggers := g.cfg.Triggers
	if triggerSource != nil {
		triggers = triggerSource()
	}
	for _, tr := range triggers {
		_ = conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_TriggerPolicyUpdate{TriggerPolicyUpdate: &pb.TriggerPolicyUpdate{
			PolicyVersion:     tr.PolicyVersion,
			TriggerId:         tr.TriggerID,
			DeptId:            tr.DeptID,
			Source:            tr.Source,
			EventType:         tr.EventType,
			FilterJson:        filterSpecForTrigger(tr),
			TargetSkill:       tr.TargetSkill,
			ModelTier:         tr.ModelTier,
			Budget:            budgetConfigToPB(tr.Budget),
			WakeupQuotaPerMin: int32(tr.WakeupQuotaPerMin),
			Enabled:           tr.Enabled,
		}}})
	}
	budget := g.cfg.Budgets.Default
	policyVersion := budgetPolicyVersionDefault
	effectiveAt := g.now().UnixMilli()
	if budgetSource != nil {
		if b, pv, eff, ok := budgetSource(conn.TouchpointID); ok {
			budget = b
			if pv != "" {
				policyVersion = pv
			}
			if eff > 0 {
				effectiveAt = eff
			}
		}
	}
	_ = conn.send(&pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_BudgetUpdate{BudgetUpdate: &pb.BudgetUpdate{
		PolicyVersion: policyVersion,
		Budget:        budgetConfigToPB(budget),
		EffectiveAtMs: effectiveAt,
	}}})
}

func (g *Gateway) PushTriggerPolicyUpdate(tpID string, tr config.TriggerConfig) int {
	msg := &pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_TriggerPolicyUpdate{TriggerPolicyUpdate: &pb.TriggerPolicyUpdate{
		PolicyVersion:     tr.PolicyVersion,
		TriggerId:         tr.TriggerID,
		DeptId:            tr.DeptID,
		Source:            tr.Source,
		EventType:         tr.EventType,
		FilterJson:        filterSpecForTrigger(tr),
		TargetSkill:       tr.TargetSkill,
		ModelTier:         tr.ModelTier,
		Budget:            budgetConfigToPB(tr.Budget),
		WakeupQuotaPerMin: int32(tr.WakeupQuotaPerMin),
		Enabled:           tr.Enabled,
	}}}
	return g.broadcast(tpID, msg)
}

func (g *Gateway) PushBudgetUpdate(tpID, policyVersion string, b config.BudgetConfig, effectiveAtMs int64) int {
	if effectiveAtMs == 0 {
		effectiveAtMs = g.now().UnixMilli()
	}
	if policyVersion == "" {
		policyVersion = budgetPolicyVersionDefault
	}
	msg := &pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_BudgetUpdate{BudgetUpdate: &pb.BudgetUpdate{
		PolicyVersion: policyVersion,
		Budget:        budgetConfigToPB(b),
		EffectiveAtMs: effectiveAtMs,
	}}}
	return g.broadcast(tpID, msg)
}

func (g *Gateway) broadcast(tpID string, msg *pb.CoreMessage) int {
	g.mu.Lock()
	var conns []*Conn
	for _, c := range g.conns {
		if tpID != "" && c.TouchpointID != tpID {
			continue
		}
		st := c.getState()
		if st == StateActive || st == StateDegraded {
			conns = append(conns, c)
		}
	}
	g.mu.Unlock()
	n := 0
	for _, c := range conns {
		if err := c.send(msg); err == nil {
			n++
		}
	}
	if n == 0 && tpID != "" && g.relay != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := g.relay.sendCore(ctx, tpID, msg); err == nil {
			n = 1
		}
		cancel()
	}
	return n
}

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

func (g *Gateway) callSkill(ctx context.Context, tpID string, requestID string, msg *pb.CoreMessage) (*pb.TouchpointMessage, error) {
	if conn := g.commandConn(tpID); conn != nil {
		return g.callSkillOnConn(ctx, conn, requestID, msg)
	}
	if g.relay != nil {
		return g.relay.callSkill(ctx, tpID, requestID, msg)
	}
	return nil, fmt.Errorf("touchpoint_unavailable: %s", tpID)
}

func (g *Gateway) callSkillOnConn(ctx context.Context, conn *Conn, requestID string, msg *pb.CoreMessage) (*pb.TouchpointMessage, error) {
	ch := make(chan *pb.TouchpointMessage, 1)
	conn.mu.Lock()
	conn.pendingSkills[requestID] = ch
	conn.mu.Unlock()
	defer func() {
		conn.mu.Lock()
		delete(conn.pendingSkills, requestID)
		conn.mu.Unlock()
	}()
	if err := conn.send(msg); err != nil {
		return nil, err
	}
	select {
	case resp := <-ch:
		return resp, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (g *Gateway) DescribeSkill(ctx context.Context, tpID, skillID, version, traceID string) (*pb.SkillSummary, error) {
	reqID := "dsl-" + uuid.NewString()
	msg := &pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_DescribeSkill{DescribeSkill: &pb.DescribeSkill{
		RequestId: reqID, SkillId: skillID, Version: version, TraceId: traceID,
	}}}
	resp, err := g.callSkill(ctx, tpID, reqID, msg)
	if err != nil {
		return nil, err
	}
	if s := resp.GetSkillSummary(); s != nil {
		return s, nil
	}
	return nil, errors.New("unexpected response to DescribeSkill")
}

func (g *Gateway) FetchSkill(ctx context.Context, tpID, skillID, version, expectedDigest, traceID string) (*pb.SkillDocument, error) {
	reqID := "fsk-" + uuid.NewString()
	msg := &pb.CoreMessage{ProtocolVersion: g.cfg.ProtocolVersion, Body: &pb.CoreMessage_FetchSkill{FetchSkill: &pb.FetchSkill{
		RequestId: reqID, SkillId: skillID, Version: version, ExpectedDigest: expectedDigest, TraceId: traceID,
	}}}
	resp, err := g.callSkill(ctx, tpID, reqID, msg)
	if err != nil {
		return nil, err
	}
	if d := resp.GetSkillDocument(); d != nil {
		return d, nil
	}
	return nil, errors.New("unexpected response to FetchSkill")
}

func (g *Gateway) Replay(ctx context.Context, tpID, source string, fromCursor, toCursor int64, actor string) (*pb.Receipt, error) {
	if actor == "" {
		actor = "platform-operator"
	}
	tok, err := g.gov.IssueRequesterToken(governance.TokenClaims{
		Subject:        actor,
		DeptID:         "platform",
		Scope:          []string{"protocol.replay"},
		MaxSensitivity: "S3",
		TouchpointID:   tpID,
	})
	if err != nil {
		return nil, err
	}
	params, _ := json.Marshal(map[string]any{"source": source, "from_cursor": fromCursor, "to_cursor": toCursor})
	cmd := &pb.Command{
		CommandId:        "cmd-replay-" + uuid.NewString()[:12],
		IntentId:         "replay",
		Action:           "replay",
		Params:           params,
		Requester:        tok,
		DeadlineMs:       g.now().UnixMilli() + g.cfg.Command.TimeoutMs,
		TraceId:          "replay-" + uuid.NewString()[:8],
		SkillRef:         "",
		ReplaySource:     source,
		ReplayFromCursor: fromCursor,
		ReplayToCursor:   toCursor,
	}
	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(g.cfg.Command.TimeoutMs)*time.Millisecond)
	defer cancel()
	return g.SendCommandAndWaitReceipt(waitCtx, cmd)
}

func (g *Gateway) DisconnectTouchpoint(tpID string) bool {
	g.mu.Lock()
	conn := g.byTP[tpID]
	g.mu.Unlock()
	if conn == nil {
		return false
	}
	conn.close()
	return true
}

func (g *Gateway) RevokeCertificate(serial, actor, reason string) error {
	n := identity.NormalizeSerial(serial)
	if n == "" {
		return errors.New("certificate serial is required")
	}
	if err := g.st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BRevoked)).Put([]byte(n), []byte("revoked"))
	}); err != nil {
		return err
	}
	g.revMu.Lock()
	if g.revoked == nil {
		g.revoked = map[string]bool{}
	}
	g.revoked[n] = true
	g.revMu.Unlock()
	_, _ = g.audit.Append(audit.Record{
		EventType:   audit.TypeAdmin,
		Decision:    "cert_revoked",
		RequesterID: actor,
		Principal:   &audit.Principal{UserID: actor, AgentID: "star-core"},
		Detail:      "serial=" + n + " reason=" + reason,
	})
	g.mu.Lock()
	conns := make([]*Conn, 0, len(g.conns))
	for _, c := range g.conns {
		if identity.NormalizeSerial(c.CertSerial) == n {
			conns = append(conns, c)
		}
	}
	g.mu.Unlock()
	for _, c := range conns {
		c.close()
	}
	return nil
}

func (g *Gateway) RevokeTouchpointCertificate(tpID, actor, reason string) (string, error) {
	g.mu.Lock()
	conn := g.byTP[tpID]
	g.mu.Unlock()
	if conn == nil {
		return "", fmt.Errorf("touchpoint %s not connected", tpID)
	}
	serial := conn.CertSerial
	if serial == "" {
		return "", fmt.Errorf("touchpoint %s has no client certificate identity", tpID)
	}
	if err := g.RevokeCertificate(serial, actor, reason); err != nil {
		return "", err
	}
	return serial, nil
}

func (g *Gateway) RevokedCertCount() int {
	g.revMu.RLock()
	defer g.revMu.RUnlock()
	return len(g.revoked)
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
	acked, _ := g.st.AckedCursors()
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

func (g *Gateway) OnProgress() { g.updateCreditsAll() }
