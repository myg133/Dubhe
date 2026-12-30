package gateway

import (
	"context"
	"crypto/x509"
	"errors"
	"log"
	"net"
	"sync"
	"time"

	"google.golang.org/grpc"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/pipeline"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/identity"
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

	touchpointStateMu      sync.RWMutex
	touchpointStateHandler func(tpID string)
	govEventMu             sync.Mutex
	anomalySeen            map[string]int64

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

func (g *Gateway) SetTouchpointStateHandler(fn func(tpID string)) {
	g.touchpointStateMu.Lock()
	g.touchpointStateHandler = fn
	g.touchpointStateMu.Unlock()
}

func (g *Gateway) notifyTouchpointState(tpID string) {
	if tpID == "" {
		return
	}
	g.touchpointStateMu.RLock()
	fn := g.touchpointStateHandler
	g.touchpointStateMu.RUnlock()
	if fn != nil {
		fn(tpID)
	}
}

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

func (g *Gateway) OnProgress() { g.updateCreditsAll() }
