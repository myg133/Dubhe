package touchpoint

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agentos/desktop"
	"agentos/osops"
	"agentos/shared/obs"
	"agentos/shared/sign"
	"agentos/tool"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const ProtocolVersion = "tp.v1"

const CoreActor = "agentos-core"

const (
	defaultToolSensitivity = "S3"
	defaultToolRollback    = "none"
)

type counters struct {
	EventsProduced        atomic.Int64
	EventsSent            atomic.Int64
	EventsReplayed        atomic.Int64
	ReceiptsSent          atomic.Int64
	CommandsReceived      atomic.Int64
	IdempotencyHits       atomic.Int64
	DeniedCommands        atomic.Int64
	HeartbeatSent         atomic.Int64
	RegisterAccepted      atomic.Int64
	RegisterRejected      atomic.Int64
	EventsDroppedQueue    atomic.Int64
	EventsIncomingDropped atomic.Int64
	EventsFiltered        atomic.Int64
	EventsBudgetThrottled atomic.Int64
	CancelsReceived       atomic.Int64
	ApprovalRequestsSent  atomic.Int64
	ApprovalDecisionsRecv atomic.Int64
	PolicyUpdatesReceived atomic.Int64
	BudgetUpdatesReceived atomic.Int64
	CommandSeqRejected    atomic.Int64
	ManifestChangesSent   atomic.Int64
	UnsupportedActions    atomic.Int64
	UnackedPruned         atomic.Int64
	EventLogPruned        atomic.Int64
	IdemPruned            atomic.Int64
	ReceiptsPruned        atomic.Int64
	SkillVersionsPruned   atomic.Int64
	RetentionRuns         atomic.Int64
	ScriptExecutions      atomic.Int64
}

type Touchpoint struct {
	cfg       *Config
	kp        *sign.KeyPair
	store     *Store
	mcp       *MCPClient
	upstreams []upstreamSource
	skills    *SkillManager
	sandbox   *Sandbox
	breaker   *toolCircuitBreaker
	now       func() time.Time
	osSystem  osops.System
	osRunner  osops.Runner

	credMu sync.RWMutex
	creds  CredentialProvider

	healthMu   sync.Mutex
	healthSrv  *http.Server
	healthAddr string

	manifestMu    sync.RWMutex
	manifest      *pb.CapabilityManifest
	tools         map[string]*pb.ToolContract
	scriptTools   map[string]ScriptPackage
	internalTools map[string]bool
	registry      *tool.Registry

	loopMu    sync.Mutex
	loopModel desktop.LoopModel
	loopBusy  map[string]bool

	keyMu   sync.RWMutex
	corePub ed25519.PublicKey

	policyMu     sync.RWMutex
	policies     map[string]*pb.TriggerPolicyUpdate
	budgetUpdate *pb.BudgetUpdate
	budgetWindow []int64

	inflightMu      sync.Mutex
	inflightCmds    map[string]context.CancelFunc
	inflightIdem    map[string]context.CancelFunc
	inflightIdemCmd map[string]string
	pepDecisions    map[string]*pb.ApprovalCredential

	desktopGate *desktopGate

	ch       channelState
	counters counters
}

func New(cfg *Config) (*Touchpoint, error) {
	if err := cfg.verifyTransportIdentity(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, err
	}
	obs.Configure(cfg.Observability, "touchpoint")
	kp, err := sign.LoadOrCreateKeyPair(cfg.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("load touchpoint key: %w", err)
	}
	st, err := OpenStore(filepath.Join(cfg.DataDir, "touchpoint.db"))
	if err != nil {
		return nil, err
	}
	sm := NewSkillManager(kp, cfg.Skills.StoreDir)
	if err := sm.LoadFromSourceChecked(cfg.Skills.SourceDir, cfg.Skills.Current, func(pkg *SkillPackage) error {
		if !cfg.IRTools.Enabled {
			return nil
		}
		return validateSkillIRPackage(cfg, pkg, time.Now().UnixMilli())
	}); err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("load skills: %w", err)
	}
	sb, err := NewSandbox(cfg.Sandbox)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	validateCtx, validateCancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := sm.ValidateScripts(validateCtx, sb); err != nil {
		validateCancel()
		_ = st.Close()
		return nil, fmt.Errorf("validate skill scripts: %w", err)
	}
	validateCancel()
	t := &Touchpoint{
		cfg:             cfg,
		kp:              kp,
		store:           st,
		mcp:             newLegacyMCPClient(cfg),
		skills:          sm,
		sandbox:         sb,
		now:             time.Now,
		osSystem:        osops.DefaultSystem(),
		osRunner:        osops.ExecRunner,
		creds:           NewEnvCredentialProvider(cfg.Credentials.KeyPrefix, cfg.Credentials.EnvFile),
		tools:           map[string]*pb.ToolContract{},
		scriptTools:     map[string]ScriptPackage{},
		policies:        map[string]*pb.TriggerPolicyUpdate{},
		inflightCmds:    map[string]context.CancelFunc{},
		inflightIdem:    map[string]context.CancelFunc{},
		inflightIdemCmd: map[string]string{},
		pepDecisions:    map[string]*pb.ApprovalCredential{},
		internalTools:   map[string]bool{},
		registry:        tool.NewRegistry(),
		loopBusy:        map[string]bool{},
	}
	t.upstreams = t.buildUpstreamSources()
	t.ch.init()
	if err := t.validateIRToolContracts(time.Now().UnixMilli()); err != nil {
		_ = st.Close()
		return nil, err
	}
	if cfg.Desktop.Enabled {
		gate, gerr := newDesktopGate(cfg, func() time.Time { return t.now() })
		if gerr != nil {
			_ = st.Close()
			return nil, fmt.Errorf("desktop gate: %w", gerr)
		}
		t.desktopGate = gate
	}
	if cfg.BuiltinTools[tool.SourceNameDesktop].Enabled && t.desktopGate == nil {
		_ = st.Close()
		return nil, errors.New("desktop gate unavailable for builtin_tools.desktop")
	}
	if err := t.validateBuiltinToolContracts(); err != nil {
		_ = st.Close()
		return nil, err
	}
	t.breaker = newToolCircuitBreaker(cfg.TouchpointID, cfg.Resilience.CircuitBreaker, func() time.Time { return t.now() })
	obs.Default().Log("info", "touchpoint", "touchpoint_started", map[string]any{
		"touchpoint_id": cfg.TouchpointID, "dept_id": cfg.OwnerDept,
	})
	return t, nil
}

func (t *Touchpoint) SetClock(fn func() time.Time) { t.now = fn }

func (t *Touchpoint) SetOSRunner(r osops.Runner) {
	if r != nil {
		t.osRunner = r
	}
}

func (t *Touchpoint) SetLoopModel(m desktop.LoopModel) {
	t.loopMu.Lock()
	t.loopModel = m
	t.loopMu.Unlock()
}

func (t *Touchpoint) loopModelInstance() desktop.LoopModel {
	t.loopMu.Lock()
	defer t.loopMu.Unlock()
	if t.loopModel != nil {
		return t.loopModel
	}
	return desktop.UnavailableLoopModel{}
}

func (t *Touchpoint) SetCredentialProvider(p CredentialProvider) {
	if p == nil {
		return
	}
	t.credMu.Lock()
	t.creds = p
	t.credMu.Unlock()
}

func (t *Touchpoint) CredentialProvider() CredentialProvider {
	t.credMu.RLock()
	defer t.credMu.RUnlock()
	return t.creds
}

func (t *Touchpoint) ResolveCredential(ctx context.Context, req CredentialRequest) (*SystemCredential, error) {
	if t == nil {
		return nil, errors.New("credential provider not configured")
	}
	t.credMu.RLock()
	p := t.creds
	t.credMu.RUnlock()
	if p == nil {
		return nil, errors.New("credential provider not configured")
	}
	return p.Resolve(ctx, req)
}

func (t *Touchpoint) Close() error {
	t.stopHealth()
	if t.store != nil {
		return t.store.Close()
	}
	return nil
}

func (t *Touchpoint) KeyPair() *sign.KeyPair { return t.kp }

func (t *Touchpoint) Config() *Config { return t.cfg }

func (t *Touchpoint) Skills() *SkillManager { return t.skills }

func (t *Touchpoint) Store() *Store { return t.store }

func (t *Touchpoint) Run(ctx context.Context) error {
	if t.cfg.Health.Enabled {
		if err := t.startHealth(ctx); err != nil {
			return err
		}
		defer t.stopHealth()
	}
	for {
		if err := t.BuildManifest(ctx); err == nil {
			break
		} else if ctx.Err() != nil {
			return ctx.Err()
		} else if isManifestFatalError(err) {
			return err
		} else {
			log.Printf("[touchpoint %s] build manifest failed (will retry): %v", t.cfg.TouchpointID, err)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
		}
	}
	for _, src := range t.cfg.Sources {
		switch src.Kind {
		case "alert-poll":
			s := src
			go t.runAlertPoller(ctx, s)
		case SourceKindSystemdFailed, SourceKindJournalUnit, SourceKindHostMemory, SourceKindDesktopPresence, SourceKindArmPowerNet, SourceKindArmCron, SourceKindSimcloudInventory:
			s := src
			go t.runOSSourcePoller(ctx, s)
		}
	}
	if t.cfg.Skills.SourceDir != "" && t.cfg.Skills.WatchIntervalMs > 0 {
		go t.watchSkillSource(ctx)
	}
	if t.cfg.Retention.CleanupIntervalMs > 0 {
		go t.runCleanupLoop(ctx, time.Duration(t.cfg.Retention.CleanupIntervalMs)*time.Millisecond)
	}
	t.runChannel(ctx)
	return nil
}

func isManifestFatalError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "ERR-CFG-32")
}

func (t *Touchpoint) runCleanupLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = t.Cleanup(t.now())
		}
	}
}

type CleanupSummary struct {
	Store               CleanupStats `json:"store"`
	SkillVersionsPruned []string     `json:"skill_versions_pruned"`
}

func (t *Touchpoint) hasInflight() bool {
	t.inflightMu.Lock()
	defer t.inflightMu.Unlock()
	return len(t.inflightCmds) > 0 || len(t.inflightIdem) > 0
}

func (t *Touchpoint) Cleanup(now time.Time) (CleanupSummary, error) {
	var out CleanupSummary
	stats, err := t.store.Cleanup(
		now.UnixMilli(),
		t.cfg.Retention.IdempotencyRetentionDays,
		t.cfg.Retention.ReceiptRetentionDays,
		t.cfg.Retention.EventRetentionDays,
	)
	if err != nil {
		return out, err
	}
	out.Store = stats
	removed, err := t.skills.PruneHistory(now.UnixMilli(), t.cfg.Retention.SkillHistoryRetentionDays, !t.hasInflight())
	if err != nil {
		return out, err
	}
	out.SkillVersionsPruned = removed
	out.Store.SkillVersionsPruned = len(removed)
	t.counters.UnackedPruned.Add(int64(stats.UnackedPruned))
	t.counters.EventLogPruned.Add(int64(stats.EventLogPruned))
	t.counters.IdemPruned.Add(int64(stats.IdemPruned))
	t.counters.ReceiptsPruned.Add(int64(stats.ReceiptsPruned))
	t.counters.SkillVersionsPruned.Add(int64(len(removed)))
	t.counters.RetentionRuns.Add(1)
	return out, nil
}
