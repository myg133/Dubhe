package app

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/bridge"
	"agentos/core/certmonitor"
	"agentos/core/config"
	"agentos/core/contextasm"
	"agentos/core/control"
	"agentos/core/evidence"
	"agentos/core/funnel"
	"agentos/core/gateway"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/inference"
	"agentos/core/memory"
	"agentos/core/objectstore"
	"agentos/core/orchestration"
	"agentos/core/pipeline"
	"agentos/core/registry"
	"agentos/core/selfanchor"
	"agentos/core/situation"
	"agentos/core/store"
	pgstore "agentos/core/store/postgres"
	"agentos/northbound"
	"agentos/northbound/adapters/im"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type Options struct {
	TemporalDisabled bool
	ControlDisabled  bool
	TaskStarter      funnel.TaskStarter
	Inference        inference.Provider
	IMOutbound       im.Outbound
	ConfigPath       string
	SelfRestart      selfanchor.RestartPrimitive
}

type RecordingStarter struct {
	mu   sync.Mutex
	Reqs []funnel.TaskStartRequest
}

func (r *RecordingStarter) StartTask(ctx context.Context, req funnel.TaskStartRequest) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Reqs = append(r.Reqs, req)
	return fmt.Sprintf("task-rec-%03d", len(r.Reqs)), nil
}

func (r *RecordingStarter) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.Reqs)
}

func (r *RecordingStarter) Requests() []funnel.TaskStartRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]funnel.TaskStartRequest(nil), r.Reqs...)
}

type App struct {
	Cfg          *config.Config
	Keys         *sign.KeyPair
	Store        *store.Store
	Registry     *registry.Registry
	Audit        *audit.Logger
	Funnel       *funnel.Evaluator
	Dispatcher   *pipeline.Dispatcher
	Gov          *governance.Governance
	Inference    inference.Provider
	Gateway      *gateway.Gateway
	State        *orchestration.StateStore
	Activities   *orchestration.Activities
	Orchestrator *orchestration.Orchestrator
	Triggers     *funnel.TriggerEngine
	Control      *control.Server
	Starter      funnel.TaskStarter
	Recording    *RecordingStarter
	Situation    *situation.Service
	Memory       *memory.Service
	Assembler    *contextasm.Assembler
	Objects      objectstore.Store
	Evidence     *evidence.Service

	controlSrv  *http.Server
	controlAddr string
	Hub         *hub.Service
	Northbound  *northbound.Server
	northSrv    *http.Server
	northAddr   string
	northStop   []func()
	imOutbound  im.Outbound
	ctx         context.Context
	cancel      context.CancelFunc
	stopOnce    sync.Once

	CertMonitor     *certmonitor.Monitor
	govEventMu      sync.Mutex
	wakeupAlertMu   sync.Mutex
	wakeupAlertSeen map[string]string

	sitProviderMu sync.Mutex
	sitProvider   func(nowMs int64) map[string]situation.SourceSnapshot
	sitDone       chan struct{}

	SelfAnchor     *selfanchor.Anchor
	Bridge         *bridge.Bridge
	selfRestartCh  chan struct{}
	selfRestartOne sync.Once
}

func New(cfg *config.Config, opts Options) (*App, error) {
	ctx, cancel := context.WithCancel(context.Background())
	if err := cfg.ValidateInference(); err != nil {
		cancel()
		return nil, err
	}
	if err := cfg.ValidateSecurity(); err != nil {
		cancel()
		return nil, err
	}
	if err := cfg.ValidateApprovals(); err != nil {
		cancel()
		return nil, err
	}
	for i := range cfg.Triggers {
		if err := funnel.ValidateTriggerConfig(cfg.Triggers[i]); err != nil {
			cancel()
			return nil, fmt.Errorf("config: triggers[%d]: %w", i, err)
		}
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		cancel()
		return nil, err
	}
	if cfg.Observability.LogFile == "" {
		cfg.Observability.LogFile = filepath.Join(cfg.DataDir, "observability.log.jsonl")
	}
	obs.Configure(obs.Config{
		ServiceName:      cfg.Observability.ServiceName,
		OTLPEndpoint:     cfg.Observability.OTLPEndpoint,
		ExportIntervalMs: cfg.Observability.ExportIntervalMs,
		ExportTimeoutMs:  cfg.Observability.ExportTimeoutMs,
		LogFile:          cfg.Observability.LogFile,
		TraceSampleRate:  cfg.Observability.TraceSampleRate,
		MaxSpans:         cfg.Observability.MaxSpans,
		MaxLogs:          cfg.Observability.MaxLogs,
		Disabled:         cfg.Observability.Disabled,
	}, "core")
	kp, err := sign.LoadOrCreateKeyPair(cfg.KeyFile)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("load core key: %w", err)
	}
	var st *store.Store
	if strings.EqualFold(strings.TrimSpace(cfg.Storage.Driver), "postgres") {
		dsn := strings.TrimSpace(os.Getenv(cfg.Storage.Postgres.DSNEnv))
		if dsn == "" {
			cancel()
			return nil, fmt.Errorf("storage: postgres driver requires env %s", cfg.Storage.Postgres.DSNEnv)
		}
		st, err = pgstore.Open(ctx, dsn)
	} else {
		st, err = store.Open(filepath.Join(cfg.DataDir, "core.db"))
	}
	if err != nil {
		cancel()
		return nil, err
	}
	au := audit.New(st)
	au.SetFailureMode(cfg.Audit.FailureMode)
	reg, err := buildRegistry(cfg)
	if err != nil {
		_ = st.Close()
		cancel()
		return nil, err
	}
	relaySecret := ""
	if strings.EqualFold(strings.TrimSpace(cfg.Registry.Driver), "redis") {
		secretEnv := strings.TrimSpace(cfg.Registry.Redis.RelaySecretEnv)
		if secretEnv == "" {
			secretEnv = "AGENTOS_RELAY_SECRET"
		}
		relaySecret = strings.TrimSpace(os.Getenv(secretEnv))
		if relaySecret == "" {
			_ = st.Close()
			cancel()
			return nil, fmt.Errorf("registry: redis relay requires credential env %s (no unauthenticated relay fallback)", secretEnv)
		}
	}
	objects, err := objectstore.Open(cfg.ObjectStore)
	if err != nil {
		_ = st.Close()
		cancel()
		return nil, err
	}
	ev := funnel.New(cfg.Funnel)
	state := orchestration.NewStateStore(st)
	sit := situation.New(cfg, st, au)
	mem := memory.New(cfg, st, au)
	sitDone := make(chan struct{})
	sit.SetCorrectionHook(func(corr situation.CorrectionRecord) {
		_, _ = mem.RecordCorrectionEvent(memory.CorrectionMemoryInput{
			CorrectionID: corr.CorrectionID, Kind: corr.Kind, Key: corr.Key,
			Actor: corr.Actor, DeptID: corr.DeptID, Reason: corr.Reason, Sensitivity: "S2",
		})
	})
	asm := contextasm.New(sit, mem)
	gov := governance.New(cfg, kp, st, au, reg)
	idrt, err := governance.BuildIdentityRuntime(cfg)
	if err != nil {
		_ = st.Close()
		cancel()
		return nil, err
	}
	gov.SetIdentity(idrt)
	inf, err := inference.New(cfg)
	if err != nil {
		_ = st.Close()
		cancel()
		return nil, err
	}
	if opts.Inference != nil {
		inf = opts.Inference
	}

	imOutbound := opts.IMOutbound
	if imOutbound == nil {
		imOutbound = im.DiscardOutbound()
	}
	evSvc := evidence.New(cfg, st, au)
	a := &App{
		Cfg: cfg, Keys: kp, Store: st, Registry: reg, Audit: au,
		Funnel: ev, Gov: gov, Inference: inf, State: state,
		Situation: sit, Memory: mem, Assembler: asm, Objects: objects, Evidence: evSvc,
		imOutbound: imOutbound, ctx: ctx, cancel: cancel,
		wakeupAlertSeen: map[string]string{}, selfRestartCh: make(chan struct{}),
	}
	a.Dispatcher = pipeline.NewDispatcher(st, func() {
		if a.Gateway != nil {
			a.Gateway.OnProgress()
		}
	})
	baseInstanceID := strings.TrimSpace(cfg.Storage.InstanceID)
	if baseInstanceID == "" {
		baseInstanceID = cfg.CoreID
	}
	instanceID := baseInstanceID + "-" + uuid.NewString()[:8]
	a.Dispatcher.SetLease(instanceID, time.Duration(cfg.Storage.ConsumerLeaseTTLMs)*time.Millisecond)
	a.Gateway = gateway.New(cfg, kp, st, reg, au, a.Dispatcher, gov)
	if strings.EqualFold(strings.TrimSpace(cfg.Registry.Driver), "redis") {
		password := ""
		if cfg.Registry.Redis.PasswordEnv != "" {
			password = os.Getenv(cfg.Registry.Redis.PasswordEnv)
		}
		a.Gateway.SetRelay(gateway.RelayConfig{
			Addr:       strings.TrimSpace(os.Getenv(cfg.Registry.Redis.AddrEnv)),
			Password:   password,
			DB:         cfg.Registry.Redis.DB,
			Prefix:     cfg.Registry.Redis.Prefix,
			InstanceID: instanceID,
			LeaseTTL:   time.Duration(cfg.Registry.Redis.LeaseTTLMs) * time.Millisecond,
			Secret:     []byte(relaySecret),
		})
	}
	a.Activities = &orchestration.Activities{
		Cfg: cfg, State: state, Reg: reg, GW: a.Gateway, Gov: gov, Inf: inf, Audit: au,
		Situation: sit, Memory: mem, Assembler: asm, Objects: objects, Evidence: evSvc,
	}
	a.Activities.RuntimeModelProfile = a.runtimeModelProfile
	a.Activities.RuntimeModelTier = a.runtimeModelTier
	unclosed, _ := orchestration.FindUnclosedSteps(state)

	if opts.TemporalDisabled {
		if opts.TaskStarter != nil {
			a.Starter = opts.TaskStarter
		} else {
			a.Recording = &RecordingStarter{}
			a.Starter = a.Recording
		}
	} else {
		a.Orchestrator = orchestration.NewOrchestrator(cfg, state, a.Activities)
		a.Starter = a.Orchestrator
		if err := a.Orchestrator.Start(ctx); err != nil {
			_ = st.Close()
			cancel()
			return nil, err
		}
	}
	a.Gateway.SetApprovalRequestHandler(func(tpID string, req *pb.ApprovalRequest) {
		orchestration.HandlePepApprovalRequest(a.State, a.Gov, tpID, req)
	})

	trig := funnel.NewTriggerEngine(cfg.Triggers, gov, au, ev, a.Starter)
	if err := a.loadPersistedTriggerPolicies(trig); err != nil {
		if a.Orchestrator != nil {
			a.Orchestrator.Stop()
		}
		_ = st.Close()
		cancel()
		return nil, err
	}
	trig.SetWakeupWarnPercent(cfg.EffectiveWakeupWarnPercent())
	trig.SetWakeupAlertHandler(a.handleWakeupAlert)
	a.Triggers = trig
	a.Gateway.SetTriggerPolicySource(trig.All)
	a.Gateway.SetBudgetPolicySource(a.runtimeBudgetPolicy)
	a.Gateway.SetQuarantineHandler(a.handleQuarantine)
	a.Gateway.SetTouchpointStateHandler(a.refreshTouchpointSituation)
	a.Dispatcher.Register(NewFunnelConsumer(st, ev, trig))
	a.Dispatcher.Register(NewAuditConsumer(au))
	a.Dispatcher.Register(NewSituationConsumer(st, sit))
	a.Dispatcher.Register(NewReplayConsumer())

	a.Dispatcher.SetGate(pipeline.ConsumerFunnel, func() bool { return !a.Gateway.IsColdStart() })

	if err := a.Gateway.Start(ctx); err != nil {
		if a.Orchestrator != nil {
			a.Orchestrator.Stop()
		}
		_ = st.Close()
		cancel()
		return nil, err
	}
	if err := a.Dispatcher.Start(ctx); err != nil {
		a.Gateway.Stop()
		if a.Orchestrator != nil {
			a.Orchestrator.Stop()
		}
		_ = st.Close()
		cancel()
		return nil, err
	}
	if cfg.Security.CertMonitor.Enabled {
		if targets := cfg.CertMonitorTargets(); len(targets) > 0 {
			a.CertMonitor = certmonitor.New(cfg.Security.CertMonitor, targets, a.handleCertAlert, time.Now)
		}
	}
	if cfg.SelfAnchor.Enabled {
		sa, err := selfanchor.New(selfanchor.Options{
			Cfg: cfg, Store: st, Audit: au, Gateway: a.Gateway, Gov: gov,
			Restart: opts.SelfRestart, ConfigPath: opts.ConfigPath, Shutdown: a.signalSelfRestart,
			CertReport: func() certmonitor.Report {
				if a.CertMonitor == nil {
					return certmonitor.Report{}
				}
				return a.CertMonitor.Report()
			},
		})
		if err != nil {
			a.Stop()
			return nil, err
		}
		a.SelfAnchor = sa
		if err := sa.Start(ctx); err != nil {
			a.Stop()
			return nil, err
		}
	}
	if a.CertMonitor != nil {
		rep := a.CertMonitor.RunOnce()
		if a.SelfAnchor != nil {
			a.SelfAnchor.OnCertReport(rep)
		}
		go a.runCertMonitorLoop(ctx)
	}
	if cfg.Bridge.Enabled {
		br, berr := bridge.New(bridge.Options{
			Cfg: cfg, Store: st, Audit: au, Gateway: a.Gateway, Registry: reg,
			State: state, Gov: gov, Situation: sit, CancelTask: a.RequestCancel,
		})
		if berr != nil {
			a.Stop()
			return nil, berr
		}
		a.Bridge = br
		if serr := br.Start(ctx); serr != nil {
			a.Stop()
			return nil, serr
		}
	}
	if len(unclosed) > 0 {
		go a.Activities.RunStartupReconcile(ctx, unclosed)
	}
	a.checkWakeupAlertsOnStartup()
	a.sitDone = sitDone
	go a.runSituationLoop(ctx, a.sitDone)
	if a.Cfg.Retention.CleanupIntervalMs > 0 {
		go a.runCleanupLoop(ctx, time.Duration(a.Cfg.Retention.CleanupIntervalMs)*time.Millisecond)
	}

	if !opts.ControlDisabled {
		var bridgeCtrl control.BridgeController
		var bridgeAdminCtrl control.BridgeAdminController
		if a.Bridge != nil {
			bridgeCtrl = a.Bridge
			bridgeAdminCtrl = a.Bridge
		}
		ctrl, err := control.New(control.Deps{
			Cfg: cfg, GW: a.Gateway, Gov: gov, Disp: a.Dispatcher, State: state,
			Orch: a.Orchestrator, Audit: au, Funnel: ev, Reg: reg, Store: st,
			Triggers: trig, CancelTask: a.RequestCancel, SignalBudget: a.SignalBudget,
			ResolveUnknown: a.ResolveUnknown, CompensateTask: a.CompensateTask, Cleanup: a.RunCleanupMode,
			Bridge: bridgeCtrl, BridgeAdmin: bridgeAdminCtrl, Evidence: a.Evidence,
		})
		if err != nil {
			a.Stop()
			return nil, err
		}
		a.Control = ctrl
		lis, err := net.Listen("tcp", cfg.ControlListen)
		if err != nil {
			a.Stop()
			return nil, fmt.Errorf("control listen %s: %w", cfg.ControlListen, err)
		}
		if tlsCfg := ctrl.TLSConfig(); tlsCfg != nil {
			lis = tls.NewListener(lis, tlsCfg)
		}
		a.controlAddr = lis.Addr().String()
		a.controlSrv = &http.Server{Handler: ctrl.Handler()}
		go func() {
			if err := a.controlSrv.Serve(lis); err != nil && err != http.ErrServerClosed {

			}
		}()
	}
	if cfg.NorthboundListen != "" {
		if err := a.startNorthbound(); err != nil {
			a.Stop()
			return nil, err
		}
	}
	return a, nil
}

func (a *App) NorthboundAddr() string { return a.northAddr }

func (a *App) GRPCAddr() string { return a.Gateway.Addr() }

func (a *App) ControlAddr() string { return a.controlAddr }

func (a *App) Stop() {
	a.stopOnce.Do(func() { a.stop() })
}

func (a *App) stop() {
	if a.controlSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = a.controlSrv.Shutdown(ctx)
		cancel()
	}
	if a.northSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = a.northSrv.Shutdown(ctx)
		cancel()
	}
	if a.Northbound != nil {
		a.Northbound.Stop()
	}
	for _, fn := range a.northStop {
		if fn != nil {
			fn()
		}
	}
	if a.Orchestrator != nil {
		a.Orchestrator.Stop()
	}
	if a.SelfAnchor != nil {
		a.SelfAnchor.Stop()
	}
	if a.Bridge != nil {
		a.Bridge.Stop()
	}
	if a.Gateway != nil {
		a.Gateway.Stop()
	}
	if a.cancel != nil {
		a.cancel()
	}
	if a.sitDone != nil {
		select {
		case <-a.sitDone:
		case <-time.After(2 * time.Second):
		}
	}
	if a.Dispatcher != nil {
		a.Dispatcher.Stop()
	}
	if a.Store != nil {
		_ = a.Store.Close()
	}
	obs.Shutdown()
}
