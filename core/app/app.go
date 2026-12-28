package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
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
	"agentos/core/funnel"
	"agentos/core/gateway"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/inference"
	"agentos/core/memory"
	"agentos/core/notify"
	"agentos/core/objectstore"
	"agentos/core/orchestration"
	"agentos/core/pipeline"
	"agentos/core/registry"
	"agentos/core/retention"
	"agentos/core/selfanchor"
	"agentos/core/situation"
	"agentos/core/store"
	pgstore "agentos/core/store/postgres"
	"agentos/northbound"
	"agentos/northbound/adapters/a2a"
	"agentos/northbound/adapters/console"
	"agentos/northbound/adapters/im"
	"agentos/northbound/adapters/onboarding"
	"agentos/northbound/adapters/web"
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
	a := &App{
		Cfg: cfg, Keys: kp, Store: st, Registry: reg, Audit: au,
		Funnel: ev, Gov: gov, Inference: inf, State: state,
		Situation: sit, Memory: mem, Assembler: asm, Objects: objects,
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
		Situation: sit, Memory: mem, Assembler: asm, Objects: objects,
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
			Bridge: bridgeCtrl, BridgeAdmin: bridgeAdminCtrl,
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

func buildRegistry(cfg *config.Config) (*registry.Registry, error) {
	if strings.EqualFold(strings.TrimSpace(cfg.Registry.Driver), "redis") {
		addr := strings.TrimSpace(os.Getenv(cfg.Registry.Redis.AddrEnv))
		if addr == "" {
			return nil, fmt.Errorf("registry: redis driver requires env %s", cfg.Registry.Redis.AddrEnv)
		}
		password := ""
		if cfg.Registry.Redis.PasswordEnv != "" {
			password = os.Getenv(cfg.Registry.Redis.PasswordEnv)
		}
		return registry.NewRedis(addr, password, cfg.Registry.Redis.DB, cfg.Registry.Redis.Prefix, time.Duration(cfg.Registry.Redis.LeaseTTLMs)*time.Millisecond)
	}
	return registry.New(), nil
}

func buildNotifier(cfg *config.Config, sender im.Outbound) (*notify.Service, error) {
	n := cfg.Approvals.Notify
	if !n.Enabled {
		return nil, nil
	}
	webhookURL := strings.TrimSpace(n.WebhookURL)
	secret := ""
	if webhookURL != "" {
		envName := strings.TrimSpace(n.WebhookSecretEnv)
		if envName == "" {
			envName = "AGENTOS_NOTIFY_WEBHOOK_SECRET"
		}
		secret = strings.TrimSpace(os.Getenv(envName))
		if secret == "" {
			return nil, fmt.Errorf("notify: webhook requires secret env %s", envName)
		}
	}
	opts := notify.Options{
		WebhookURL: webhookURL, WebhookSecret: secret, IMTargets: append([]string(nil), n.IMTargets...),
		MaxAttempts: n.MaxAttempts, BackoffMs: n.BackoffMs, TimeoutMs: n.TimeoutMs,
	}
	if sender != nil {
		opts.IMSender = sender
	}
	return notify.New(opts), nil
}

func (a *App) startNorthbound() error {
	cfg := a.Cfg
	lis, err := net.Listen("tcp", cfg.NorthboundListen)
	if err != nil {
		return fmt.Errorf("northbound listen %s: %w", cfg.NorthboundListen, err)
	}
	scheme := "http"
	withTLS := cfg.NorthboundTLSCertFile != "" && cfg.NorthboundTLSKeyFile != ""
	if withTLS {
		cert, cerr := tls.LoadX509KeyPair(cfg.NorthboundTLSCertFile, cfg.NorthboundTLSKeyFile)
		if cerr != nil {
			_ = lis.Close()
			return fmt.Errorf("northbound load tls certificate: %w", cerr)
		}
		lis = tls.NewListener(lis, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}})
		scheme = "https"
	}
	a.northAddr = lis.Addr().String()
	baseURL := cfg.NorthboundBaseURL
	if baseURL == "" {
		baseURL = scheme + "://" + a.northAddr
	}
	var notifier *notify.Service
	if cfg.Approvals.Notify.Enabled {
		notifier, err = buildNotifier(cfg, a.imOutbound)
		if err != nil {
			_ = lis.Close()
			return err
		}
		a.northStop = append(a.northStop, notifier.Close)
	}
	deps := hub.Deps{
		Cfg: cfg, Gov: a.Gov, State: a.State, Audit: a.Audit, Store: a.Store,
		Reg: a.Registry, Funnel: a.Funnel, Starter: a.Starter,
		HasOrchestrator: a.Orchestrator != nil,
		CancelTask:      a.RequestCancel,
		SignalApproval: func(ctx context.Context, taskID string, sig orchestration.ApprovalSignal) error {
			if a.Orchestrator == nil {
				return fmt.Errorf("orchestrator unavailable")
			}
			return a.Orchestrator.SignalApproval(ctx, taskID, sig)
		},
		SignalInput: a.SignalInput,
		SignalTakeover: func(ctx context.Context, taskID string, sig orchestration.TakeoverSignal) error {
			if a.Orchestrator == nil {
				return nil
			}
			return a.Orchestrator.SignalTakeover(ctx, taskID, sig)
		},
		NotifyEstop: func(ctx context.Context, scope, target, reason string) int {
			if a.Orchestrator == nil {
				return 0
			}
			return a.Orchestrator.NotifyEstop(ctx, scope, target, reason)
		},
		SendCommand: func(ctx context.Context, cmd *pb.Command) (*pb.Receipt, error) {
			if a.Gateway == nil {
				return nil, fmt.Errorf("gateway unavailable")
			}
			return a.Gateway.SendCommandAndWaitReceipt(ctx, cmd)
		},
		RuntimeStatus: func() map[string]any {
			if a.Gateway == nil {
				return map[string]any{}
			}
			raw, err := json.Marshal(a.Gateway.Status())
			if err != nil {
				return map[string]any{}
			}
			out := map[string]any{}
			_ = json.Unmarshal(raw, &out)
			return out
		},
		GovernanceStatus: a.GovernanceStatus,
		ResolveUnknown:   a.ResolveUnknown,
		Situation:        a.Situation,
		Memory:           a.Memory,
		TerminalHook:     a.RecordTerminalTask,
		BaseURL:          baseURL,
		BridgeStatus: func() map[string]any {
			if a.Bridge == nil {
				return nil
			}
			return a.Bridge.Status()
		},
	}
	if notifier != nil {
		deps.Notifier = notifier
	}
	hs := hub.NewService(deps)
	a.Hub = hs
	if a.Bridge != nil {
		a.Bridge.SetSubmitIntent(hs.SubmitIntent)
		a.Bridge.SetCancelTask(a.RequestCancel)
	}
	if notifier != nil && cfg.Approval.RemindBeforeMs > 0 {
		interval := time.Duration(cfg.Approvals.Notify.ReminderIntervalMs) * time.Millisecond
		go hs.ReminderLoop(a.ctx, interval)
	}
	srv := northbound.NewServer(northbound.Options{
		Backend: hs, BaseURL: baseURL, UploadDir: filepath.Join(cfg.DataDir, "hub_uploads"),
	})
	srv.SetA2A(a2a.New(srv))
	if a.Bridge != nil {
		srv.SetBridge(a.Bridge.Handler())
		srv.SetBridgeAdmin(a.Bridge)
	}
	srv.SetTestPage(web.Handler())
	consoleDir := strings.TrimSpace(cfg.ConsoleDir)
	if consoleDir == "" {
		consoleDir = filepath.Join("web", "console")
	}
	srv.SetConsole(console.Handler(consoleDir))
	onboardingDir := strings.TrimSpace(cfg.OnboardingDir)
	if onboardingDir == "" {
		onboardingDir = filepath.Join("docs", "onboarding")
	}
	srv.SetOnboarding(onboarding.Handler(onboardingDir))
	bridge := im.NewBridge(baseURL, a.imOutbound)
	srv.SetIMWebhook(bridge)
	a.northStop = append(a.northStop, bridge.Close)
	a.Northbound = srv
	a.northSrv = &http.Server{Handler: srv}
	go func() {
		if err := a.northSrv.Serve(lis); err != nil && err != http.ErrServerClosed {
		}
	}()
	return nil
}

func (a *App) NorthboundAddr() string { return a.northAddr }

func (a *App) SignalInput(ctx context.Context, taskID, text, actor string) error {
	if a.Orchestrator == nil {
		return fmt.Errorf("orchestrator unavailable")
	}
	return a.Orchestrator.SignalInput(ctx, taskID, text, actor)
}

func (a *App) GRPCAddr() string { return a.Gateway.Addr() }

func (a *App) RequestCancel(ctx context.Context, taskID, actor, reason string) (string, error) {
	if a.Orchestrator != nil {
		return a.Orchestrator.RequestCancel(ctx, taskID, actor, reason)
	}
	orch := orchestration.NewOrchestrator(a.Cfg, a.State, a.Activities)
	return orch.RequestCancel(ctx, taskID, actor, reason)
}

func (a *App) ControlAddr() string { return a.controlAddr }

func (a *App) signalSelfRestart() {
	a.selfRestartOne.Do(func() {
		if a.selfRestartCh != nil {
			close(a.selfRestartCh)
		}
	})
}

func (a *App) RestartSignaled() <-chan struct{} { return a.selfRestartCh }

func (a *App) ResolveUnknown(ctx context.Context, in orchestration.ResolveUnknownInput) (*orchestration.UnknownRecord, error) {
	return a.Activities.ResolveUnknown(ctx, in)
}

func (a *App) CompensateTask(ctx context.Context, in orchestration.CompensateTaskInput) (orchestration.CompensateTaskResult, error) {
	return a.Activities.CompensateTask(ctx, in)
}

func (a *App) RunCleanup(ctx context.Context) (retention.Stats, error) {
	return a.RunCleanupMode(ctx, false)
}

func (a *App) RunCleanupMode(ctx context.Context, dryRun bool) (retention.Stats, error) {
	return retention.CleanupWithOptions(a.Cfg, a.Store, a.Audit, time.Now().UnixMilli(), dryRun)
}

func (a *App) SignalBudget(ctx context.Context, taskID string, sig orchestration.BudgetSignal) error {
	if a.Orchestrator == nil {
		return fmt.Errorf("orchestrator unavailable")
	}
	return a.Orchestrator.SignalBudget(ctx, taskID, sig)
}

func (a *App) RecordTerminalTask(task *orchestration.TaskState) {
	if a.Activities != nil {
		orchestration.RecordTaskTerminal(a.Activities, task)
	}
}

func (a *App) runtimeModelProfile() string {
	if a.State != nil {
		if v, ok, err := a.State.GetKVValue(orchestration.KVModelProfile); err == nil && ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	if a.Inference != nil {
		if p := strings.TrimSpace(a.Inference.ModelProfile()); p != "" {
			return p
		}
	}
	if a.Cfg != nil {
		return a.Cfg.Inference.ModelProfile
	}
	return ""
}

func (a *App) runtimeModelTier() string {
	if a.State != nil {
		if v, ok, err := a.State.GetKVValue(orchestration.KVModelTier); err == nil && ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (a *App) SetSituationProvider(fn func(nowMs int64) map[string]situation.SourceSnapshot) {
	a.sitProviderMu.Lock()
	a.sitProvider = fn
	a.sitProviderMu.Unlock()
}

func (a *App) getSituationProvider() func(nowMs int64) map[string]situation.SourceSnapshot {
	a.sitProviderMu.Lock()
	defer a.sitProviderMu.Unlock()
	if a.sitProvider != nil {
		return a.sitProvider
	}
	return a.registrySnapshots
}

func (a *App) registrySnapshots(nowMs int64) map[string]situation.SourceSnapshot {
	out := map[string]situation.SourceSnapshot{}
	if a.Registry == nil {
		return out
	}
	for _, info := range a.Registry.All() {
		if info == nil || info.TouchpointID == "" {
			continue
		}
		health := "healthy"
		if !info.Connected {
			health = "degraded"
		}
		maxRank := 0
		read := []string{}
		write := []situation.CapabilityWrite{}
		events := []string{}
		if info.Manifest != nil {
			for _, t := range info.Manifest.Tools {
				if situation.SensitivityRank(t.Sensitivity) > maxRank {
					maxRank = situation.SensitivityRank(t.Sensitivity)
				}
				switch t.SideEffect.String() {
				case "READ_ONLY":
					read = append(read, t.Name)
				default:
					write = append(write, situation.CapabilityWrite{Tool: t.Name, SideEffect: t.SideEffect.String(), Approval: "required"})
				}
			}
			for _, es := range info.Manifest.Events {
				events = append(events, es.Source)
				if situation.SensitivityRank(es.SensitivityDefault) > maxRank {
					maxRank = situation.SensitivityRank(es.SensitivityDefault)
				}
			}
		}
		sens := "S1"
		switch maxRank {
		case 0:
			sens = "S0"
		case 1:
			sens = "S1"
		case 2:
			sens = "S2"
		case 3:
			sens = "S3"
		}
		capSummary := ""
		if info.Manifest != nil {
			capSummary = fmt.Sprintf("tools=%d skills=%d sources=%d", len(info.Manifest.Tools), len(info.Manifest.Skills), len(info.Manifest.Events))
		}
		access := []string{}
		if info.Scope != "" {
			access = append(access, info.Scope)
		}
		out[info.TouchpointID] = situation.SourceSnapshot{
			Source: info.TouchpointID, ObservedAt: nowMs, Confidence: 0.95,
			AuthoritativeSystems: true,
			Systems: []situation.System{{
				SystemID: info.TouchpointID, Name: info.TouchpointID, DeptID: info.OwnerDept,
				Owner: info.OwnerDept, AccessLevels: access, TouchpointID: info.TouchpointID,
				CapabilitySummary: capSummary, Health: health, Exists: true,
				Meta: situation.Meta{Sensitivity: sens, Confidence: 0.95},
			}},
			Capabilities: []situation.CapabilityMatrix{{
				SystemID: info.TouchpointID, DeptID: info.OwnerDept, Owner: info.OwnerDept,
				AccessLevels: access, Read: read, Write: write, EventSources: events,
				Meta: situation.Meta{Sensitivity: sens, Confidence: 0.95},
			}},
		}
	}
	return out
}

func (a *App) runSituationLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	interval := a.Cfg.Situation.ReconcileIntervalMs
	if interval <= 0 {
		interval = 900_000
	}
	for i := range a.Cfg.Situation.Sources {
		src := &a.Cfg.Situation.Sources[i]
		if src.ReconcileIntervalMs > 0 && src.ReconcileIntervalMs < interval {
			interval = src.ReconcileIntervalMs
		}
	}
	ticker := time.NewTicker(time.Duration(interval) * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now().UnixMilli()
			provider := a.getSituationProvider()
			var snaps map[string]situation.SourceSnapshot
			if provider != nil {
				snaps = provider(now)
			}
			a.Situation.Maintain(now, snaps)
		}
	}
}

func (a *App) runCleanupLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = a.RunCleanup(ctx)
		}
	}
}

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
