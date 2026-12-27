package touchpoint

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	"agentos/osops"
	"agentos/shared/obs"
	"agentos/shared/sign"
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
	cfg      *Config
	kp       *sign.KeyPair
	store    *Store
	mcp      *MCPClient
	skills   *SkillManager
	sandbox  *Sandbox
	breaker  *toolCircuitBreaker
	now      func() time.Time
	osRunner osops.Runner

	credMu sync.RWMutex
	creds  CredentialProvider

	healthMu   sync.Mutex
	healthSrv  *http.Server
	healthAddr string

	manifestMu  sync.RWMutex
	manifest    *pb.CapabilityManifest
	tools       map[string]*pb.ToolContract
	scriptTools map[string]ScriptPackage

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
	if err := sm.LoadFromSource(cfg.Skills.SourceDir, cfg.Skills.Current); err != nil {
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
		mcp:             NewMCPClient(cfg.MCPServerURL, cfg.MCPTimeoutMs),
		skills:          sm,
		sandbox:         sb,
		now:             time.Now,
		osRunner:        osops.ExecRunner,
		creds:           NewEnvCredentialProvider(cfg.Credentials.KeyPrefix, cfg.Credentials.EnvFile),
		tools:           map[string]*pb.ToolContract{},
		scriptTools:     map[string]ScriptPackage{},
		policies:        map[string]*pb.TriggerPolicyUpdate{},
		inflightCmds:    map[string]context.CancelFunc{},
		inflightIdem:    map[string]context.CancelFunc{},
		inflightIdemCmd: map[string]string{},
		pepDecisions:    map[string]*pb.ApprovalCredential{},
	}
	t.ch.init()
	t.breaker = newToolCircuitBreaker(cfg.TouchpointID, cfg.Resilience.CircuitBreaker, func() time.Time { return t.now() })
	obs.Default().Log("info", "touchpoint", "touchpoint_started", map[string]any{
		"touchpoint_id": cfg.TouchpointID, "dept_id": cfg.OwnerDept,
	})
	return t, nil
}

func (t *Touchpoint) SetClock(fn func() time.Time) { t.now = fn }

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

func (t *Touchpoint) HealthAddr() string {
	t.healthMu.Lock()
	defer t.healthMu.Unlock()
	return t.healthAddr
}

func (t *Touchpoint) stopHealth() {
	t.healthMu.Lock()
	srv := t.healthSrv
	t.healthSrv = nil
	t.healthAddr = ""
	t.healthMu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

func (t *Touchpoint) startHealth(ctx context.Context) error {
	lis, err := net.Listen("tcp", t.cfg.Health.Listen)
	if err != nil {
		return fmt.Errorf("health listen %s: %w", t.cfg.Health.Listen, err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", t.handleHealthz)
	mux.HandleFunc("/readyz", t.handleReadyz)
	srv := &http.Server{Handler: mux}
	t.healthMu.Lock()
	t.healthSrv = srv
	t.healthAddr = lis.Addr().String()
	t.healthMu.Unlock()
	go func() {
		_ = srv.Serve(lis)
	}()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = srv.Shutdown(shutdownCtx)
		cancel()
		t.healthMu.Lock()
		if t.healthSrv == srv {
			t.healthSrv = nil
			t.healthAddr = ""
		}
		t.healthMu.Unlock()
	}()
	obs.Default().Log("info", "touchpoint", "health_listening", map[string]any{
		"touchpoint_id": t.cfg.TouchpointID, "listen": lis.Addr().String(),
	})
	return nil
}

func writeHealthJSON(w http.ResponseWriter, status int, body map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (t *Touchpoint) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	writeHealthJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (t *Touchpoint) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	checks := map[string]string{"storage": "ok", "mcp": "ok", "channel": "ok"}
	ready := true
	if t.store == nil || t.store.Writable() != nil {
		checks["storage"] = "error"
		ready = false
	}
	probeMs := t.cfg.MCPTimeoutMs
	if probeMs <= 0 || probeMs > 2000 {
		probeMs = 2000
	}
	probeCtx, cancel := context.WithTimeout(r.Context(), time.Duration(probeMs)*time.Millisecond)
	err := t.mcp.Probe(probeCtx)
	cancel()
	if err != nil {
		checks["mcp"] = "error"
		ready = false
	}
	t.ch.mu.Lock()
	state := t.ch.state
	t.ch.mu.Unlock()
	if state != "active" {
		checks["channel"] = "not_connected"
		ready = false
	}
	status := "not_ready"
	code := http.StatusServiceUnavailable
	if ready {
		status = "ready"
		code = http.StatusOK
	}
	writeHealthJSON(w, code, map[string]any{"status": status, "checks": checks})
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
		case SourceKindSystemdFailed, SourceKindJournalUnit:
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

func (t *Touchpoint) watchSkillSource(ctx context.Context) {
	interval := time.Duration(t.cfg.Skills.WatchIntervalMs) * time.Millisecond
	if interval <= 0 {
		return
	}
	last := t.skillSourceFingerprint()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			fp := t.skillSourceFingerprint()
			if fp == last {
				continue
			}
			last = fp
			if _, _, err := t.PublishSkills(ctx, nil); err != nil {
				log.Printf("[touchpoint %s] skill source reload failed: %v", t.cfg.TouchpointID, err)
			}
		}
	}
}

func (t *Touchpoint) skillSourceFingerprint() string {
	var b strings.Builder
	root := t.cfg.Skills.SourceDir
	if root == "" {
		return ""
	}
	skills, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, s := range skills {
		if !s.IsDir() {
			continue
		}
		vers, err := os.ReadDir(filepath.Join(root, s.Name()))
		if err != nil {
			continue
		}
		for _, v := range vers {
			if !v.IsDir() {
				continue
			}
			files, err := os.ReadDir(filepath.Join(root, s.Name(), v.Name()))
			if err != nil {
				continue
			}
			for _, f := range files {
				info, err := f.Info()
				if err != nil {
					continue
				}
				b.WriteString(s.Name() + "/" + v.Name() + "/" + f.Name() + "|" + strconv.FormatInt(info.ModTime().UnixNano(), 10) + "|" + strconv.FormatInt(info.Size(), 10) + "\n")
			}
		}
	}
	return b.String()
}

func (t *Touchpoint) PublishSkills(ctx context.Context, currentUpdates map[string]string) (string, string, error) {
	oldManifest := t.manifestSnapshot()
	oldVersion := ""
	if oldManifest != nil {
		oldVersion = oldManifest.ManifestVersion
	}
	current := map[string]string{}
	for k, v := range t.cfg.Skills.Current {
		current[k] = v
	}
	for k, v := range currentUpdates {
		current[k] = v
	}
	if err := t.skills.LoadFromSource(t.cfg.Skills.SourceDir, current); err != nil {
		return oldVersion, oldVersion, err
	}
	t.cfg.Skills.Current = current
	if err := t.BuildManifest(ctx); err != nil {
		return oldVersion, oldVersion, err
	}
	newManifest := t.manifestSnapshot()
	newVersion := ""
	if newManifest != nil {
		newVersion = newManifest.ManifestVersion
	}
	if newVersion == oldVersion || newManifest == nil {
		return oldVersion, newVersion, nil
	}
	changed := diffManifests(oldManifest, newManifest)
	msg := &pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_ManifestChanged{
		ManifestChanged: &pb.CapabilityManifestChanged{
			ManifestVersion: newManifest.ManifestVersion,
			Added:           changed.Added,
			Removed:         changed.Removed,
			Changed:         changed.Changed,
			Manifest:        newManifest,
		},
	}}
	if err := t.sendMsg(msg); err == nil {
		t.counters.ManifestChangesSent.Add(1)
	} else {
		log.Printf("[touchpoint %s] manifest changed send skipped: %v", t.cfg.TouchpointID, err)
	}
	return oldVersion, newVersion, nil
}

type manifestDiff struct {
	Added   []string
	Removed []string
	Changed []string
}

func diffManifests(oldM, newM *pb.CapabilityManifest) manifestDiff {
	var d manifestDiff
	oldTools := map[string]string{}
	oldSkills := map[string]string{}
	oldEvents := map[string]string{}
	if oldM != nil {
		for _, x := range oldM.Tools {
			oldTools[x.Name] = toolDiffKey(x)
		}
		for _, x := range oldM.Skills {
			oldSkills[x.SkillId] = skillDiffKey(x)
		}
		for _, x := range oldM.Events {
			oldEvents[x.Source] = x.SchemaId + "|" + x.SchemaVersion
		}
	}
	newTools := map[string]string{}
	for _, x := range newM.Tools {
		newTools[x.Name] = toolDiffKey(x)
		if prev, ok := oldTools[x.Name]; !ok {
			d.Added = append(d.Added, "tool:"+x.Name)
		} else if prev != newTools[x.Name] {
			d.Changed = append(d.Changed, "tool:"+x.Name)
		}
	}
	for name := range oldTools {
		if _, ok := newTools[name]; !ok {
			d.Removed = append(d.Removed, "tool:"+name)
		}
	}
	for _, x := range newM.Skills {
		cur := skillDiffKey(x)
		if prev, ok := oldSkills[x.SkillId]; !ok {
			d.Added = append(d.Added, "skill:"+x.SkillId)
		} else if prev != cur {
			d.Changed = append(d.Changed, "skill:"+x.SkillId)
		}
	}
	for id := range oldSkills {
		if !hasSkill(newM, id) {
			d.Removed = append(d.Removed, "skill:"+id)
		}
	}
	for _, x := range newM.Events {
		cur := x.SchemaId + "|" + x.SchemaVersion
		if prev, ok := oldEvents[x.Source]; !ok {
			d.Added = append(d.Added, "source:"+x.Source)
		} else if prev != cur {
			d.Changed = append(d.Changed, "source:"+x.Source)
		}
	}
	for name := range oldEvents {
		if !hasSource(newM, name) {
			d.Removed = append(d.Removed, "source:"+name)
		}
	}
	sort.Strings(d.Added)
	sort.Strings(d.Removed)
	sort.Strings(d.Changed)
	return d
}

func toolDiffKey(x *pb.ToolContract) string {
	return x.SideEffect.String() + "|" + x.Sensitivity + "|" + x.InputSchema + "|" + x.ToolVersion + "|" + strings.Join(x.Tags, "\x1f")
}

func skillDiffKey(x *pb.SkillIndex) string {
	return x.Version + "|" + x.Digest + "|" + x.Category + "|" + strings.Join(x.Tags, "\x1f") + "|" + strings.Join(x.Triggers, "\x1f")
}

func hasSkill(m *pb.CapabilityManifest, id string) bool {
	for _, x := range m.Skills {
		if x.SkillId == id {
			return true
		}
	}
	return false
}

func hasSource(m *pb.CapabilityManifest, name string) bool {
	for _, x := range m.Events {
		if x.Source == name {
			return true
		}
	}
	return false
}

func (t *Touchpoint) BuildManifest(ctx context.Context) error {
	mcpTools, err := t.mcp.ListTools(ctx)
	if err != nil {
		return fmt.Errorf("mcp tools/list: %w", err)
	}
	if len(mcpTools) == 0 {
		return errors.New("mcp server returned no tools")
	}
	contracts := map[string]*pb.ToolContract{}
	sorted := append([]MCPTool(nil), mcpTools...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	toolList := make([]*pb.ToolContract, 0, len(sorted))
	for _, mt := range sorted {
		cc := t.cfg.ToolContracts[mt.Name]
		se := sideEffectFromContract(cc.SideEffect, mt.Annotations)
		idem := true
		if cc.Idempotent != nil {
			idem = *cc.Idempotent
		} else if v, ok := mt.Annotations["idempotentHint"].(bool); ok {
			idem = v
		}
		sens := cc.Sensitivity
		if sens == "" {
			sens = defaultToolSensitivity
		}
		rollback := cc.Rollback
		if rollback == "" {
			rollback = defaultToolRollback
		}
		compTool := cc.CompensationTool
		if err := validateToolMetadata(cc.ToolVersion, cc.Tags); err != nil {
			return fmt.Errorf("tool %s: %w", mt.Name, err)
		}
		schema := "{}"
		if len(mt.InputSchema) > 0 {
			var compact json.RawMessage = mt.InputSchema
			var tmp any
			if json.Unmarshal(mt.InputSchema, &tmp) == nil {
				if b, err := json.Marshal(tmp); err == nil {
					compact = b
				}
			}
			schema = string(compact)
		}
		c := &pb.ToolContract{
			Name:             mt.Name,
			Description:      mt.Description,
			InputSchema:      schema,
			SideEffect:       se,
			Permissions:      append([]string(nil), cc.Permissions...),
			Sensitivity:      sens,
			Idempotent:       idem,
			Rollback:         rollback,
			McpServer:        t.cfg.MCPServerName,
			McpToolName:      mt.Name,
			CompensationTool: compTool,
			ToolVersion:      cc.ToolVersion,
			Tags:             append([]string(nil), cc.Tags...),
		}
		contracts[c.Name] = c
		toolList = append(toolList, c)
	}
	scriptTools := map[string]ScriptPackage{}
	scripts := t.skills.Scripts()
	for _, sp := range scripts {
		if _, exists := contracts[sp.ToolName]; exists {
			return fmt.Errorf("script tool %s conflicts with mcp tool", sp.ToolName)
		}
		se := sideEffectFromContract(sp.SideEffect, map[string]any{})
		sens := sp.Sensitivity
		if sens == "" {
			sens = defaultToolSensitivity
		}
		c := &pb.ToolContract{
			Name: sp.ToolName, Description: "sandboxed skill script " + sp.SkillID + "@" + sp.Version,
			InputSchema: `{"type":"object"}`, OutputSchema: `{"type":"object"}`,
			SideEffect: se, Permissions: append([]string(nil), sp.Permissions...), Sensitivity: sens,
			Idempotent: true, Rollback: defaultToolRollback, McpServer: "wasm-sandbox", McpToolName: sp.ToolName,
		}
		contracts[c.Name] = c
		toolList = append(toolList, c)
		scriptTools[sp.ToolName] = sp
	}
	events := make([]*pb.EventSource, 0, len(t.cfg.Sources))
	for _, s := range t.cfg.Sources {
		events = append(events, &pb.EventSource{
			Source: s.Source, SchemaId: s.SchemaID, SchemaVersion: s.SchemaVersion,
			Description: eventSourceDescription(s), PriorityDefault: s.PriorityDefault,
			SensitivityDefault: s.Sensitivity, EstimatedEventsPerMin: int64(s.QuotaPerMin),
			LocalProcessing: eventSourceLocalProcessing(s),
		})
	}
	manifest := &pb.CapabilityManifest{
		TouchpointId:    t.cfg.TouchpointID,
		OwnerDept:       t.cfg.OwnerDept,
		Scope:           t.cfg.Scope,
		ProtocolVersion: ProtocolVersion,
		Description:     "agentos v0.1 touchpoint",
		Tools:           toolList,
		Skills:          t.skills.Index(),
		Events:          events,
		Connection: &pb.ConnectionInfo{
			Transport:             "grpc-bidi-stream",
			Endpoint:              t.cfg.CoreAddr,
			Sla:                   "demo",
			EstimatedEventsPerMin: int64(totalQuota(t.cfg.Sources)),
		},
		GeneratedAtMs: t.now().UnixMilli(),
	}
	if err := sign.PrepareManifest(t.kp, manifest); err != nil {
		return err
	}
	t.manifestMu.Lock()
	t.manifest = manifest
	t.tools = contracts
	t.scriptTools = scriptTools
	t.manifestMu.Unlock()
	return nil
}

func (t *Touchpoint) scriptBinding(tool string) (ScriptPackage, bool) {
	t.manifestMu.RLock()
	defer t.manifestMu.RUnlock()
	sp, ok := t.scriptTools[tool]
	return sp, ok
}

func totalQuota(srcs []SourceConfig) int {
	n := 0
	for _, s := range srcs {
		n += s.QuotaPerMin
	}
	return n
}

func sideEffectFromContract(override string, ann map[string]any) pb.ToolContract_SideEffect {
	switch override {
	case "read_only":
		return pb.ToolContract_READ_ONLY
	case "reversible_write":
		return pb.ToolContract_REVERSIBLE_WRITE
	case "irreversible_write":
		return pb.ToolContract_IRREVERSIBLE_WRITE
	}
	ro, _ := ann["readOnlyHint"].(bool)
	de, _ := ann["destructiveHint"].(bool)
	if ro {
		return pb.ToolContract_READ_ONLY
	}
	if de {
		return pb.ToolContract_IRREVERSIBLE_WRITE
	}
	return pb.ToolContract_REVERSIBLE_WRITE
}

func (t *Touchpoint) manifestSnapshot() *pb.CapabilityManifest {
	t.manifestMu.RLock()
	defer t.manifestMu.RUnlock()
	if t.manifest == nil {
		return nil
	}
	return proto.Clone(t.manifest).(*pb.CapabilityManifest)
}

func (t *Touchpoint) toolContracts() map[string]*pb.ToolContract {
	t.manifestMu.RLock()
	defer t.manifestMu.RUnlock()
	out := make(map[string]*pb.ToolContract, len(t.tools))
	for k, v := range t.tools {
		out[k] = v
	}
	return out
}

func (t *Touchpoint) toolSchemaMap() map[string]*pb.ToolSchema {
	t.manifestMu.RLock()
	defer t.manifestMu.RUnlock()
	out := make(map[string]*pb.ToolSchema, len(t.tools))
	for name, c := range t.tools {
		out[name] = &pb.ToolSchema{
			Name: c.Name, Description: c.Description, InputSchema: c.InputSchema, OutputSchema: c.OutputSchema,
			SideEffect: c.SideEffect.String(), Permissions: append([]string(nil), c.Permissions...),
			Sensitivity: c.Sensitivity, Idempotent: c.Idempotent, Rollback: c.Rollback,
			CompensationTool: c.CompensationTool,
		}
	}
	return out
}

func (t *Touchpoint) setCorePublicKey(pub ed25519.PublicKey) {
	t.keyMu.Lock()
	t.corePub = append(ed25519.PublicKey(nil), pub...)
	t.keyMu.Unlock()
}

func (t *Touchpoint) corePublicKey() ed25519.PublicKey {
	t.keyMu.RLock()
	defer t.keyMu.RUnlock()
	return t.corePub
}

func (t *Touchpoint) handleDescribeSkill(req *pb.DescribeSkill) {
	summary := t.skills.Describe(req.GetRequestId(), req.GetSkillId(), req.GetVersion())
	_ = t.sendMsg(&pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_SkillSummary{SkillSummary: summary}})
}

func (t *Touchpoint) handleFetchSkill(req *pb.FetchSkill) {
	doc := t.skills.Fetch(req.GetRequestId(), req.GetSkillId(), req.GetVersion(), req.GetExpectedDigest(), t.toolSchemaMap())
	_ = t.sendMsg(&pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_SkillDocument{SkillDocument: doc}})
}

type TPStatus struct {
	TouchpointID          string              `json:"touchpoint_id"`
	ConnectionState       string              `json:"connection_state"`
	ConnectionID          string              `json:"connection_id,omitempty"`
	Credit                int32               `json:"credit"`
	UnackedQueue          int                 `json:"unacked_queue"`
	Subscribed            []string            `json:"subscribed_sources"`
	LastCursors           map[string]int64    `json:"last_cursors"`
	EventsProduced        int64               `json:"events_produced"`
	EventsSent            int64               `json:"events_sent"`
	EventsReplayed        int64               `json:"events_replayed"`
	ReceiptsSent          int64               `json:"receipts_sent"`
	CommandsReceived      int64               `json:"commands_received"`
	IdempotencyHits       int64               `json:"idempotency_hits"`
	DeniedCommands        int64               `json:"denied_commands"`
	HeartbeatSent         int64               `json:"heartbeat_sent"`
	EventsDroppedQueue    int64               `json:"events_dropped_queue"`
	EventsIncomingDropped int64               `json:"events_incoming_dropped"`
	EventsFiltered        int64               `json:"events_policy_filtered"`
	EventsBudgetThrottled int64               `json:"events_budget_throttled"`
	CancelsReceived       int64               `json:"cancels_received"`
	UnsupportedActions    int64               `json:"unsupported_actions"`
	CommandSeqRejected    int64               `json:"command_seq_rejected"`
	ApprovalRequestsSent  int64               `json:"approval_requests_sent"`
	ApprovalDecisionsRecv int64               `json:"approval_decisions_received"`
	PolicyVersions        map[string]string   `json:"policy_versions"`
	BudgetPolicyVersion   string              `json:"budget_policy_version"`
	ManifestChangesSent   int64               `json:"manifest_changes_sent"`
	UnackedPruned         int64               `json:"unacked_pruned"`
	EventLogPruned        int64               `json:"event_log_pruned"`
	IdemPruned            int64               `json:"idem_pruned"`
	ReceiptsPruned        int64               `json:"receipts_pruned"`
	SkillVersionsPruned   int64               `json:"skill_versions_pruned"`
	RetentionRuns         int64               `json:"retention_runs"`
	ScriptExecutions      int64               `json:"script_executions"`
	SkillIndex            []*pb.SkillIndex    `json:"-"`
	SkillVersions         map[string][]string `json:"skill_versions"`
}

func (t *Touchpoint) Status() TPStatus {
	t.ch.mu.Lock()
	state := t.ch.state
	connID := t.ch.connID
	credit := t.ch.credit
	subs := make([]string, 0, len(t.ch.subscribed))
	for s := range t.ch.subscribed {
		subs = append(subs, s)
	}
	t.ch.mu.Unlock()
	sort.Strings(subs)
	versions := map[string][]string{}
	for _, sk := range t.skills.Index() {
		versions[sk.SkillId] = t.skills.Versions(sk.SkillId)
	}
	return TPStatus{
		TouchpointID: t.cfg.TouchpointID, ConnectionState: state, ConnectionID: connID, Credit: credit,
		UnackedQueue: t.store.UnackedCount(), Subscribed: subs, LastCursors: t.store.LastCursors(),
		EventsProduced: t.counters.EventsProduced.Load(), EventsSent: t.counters.EventsSent.Load(),
		EventsReplayed: t.counters.EventsReplayed.Load(), ReceiptsSent: t.counters.ReceiptsSent.Load(),
		CommandsReceived: t.counters.CommandsReceived.Load(), IdempotencyHits: t.counters.IdempotencyHits.Load(),
		DeniedCommands: t.counters.DeniedCommands.Load(), HeartbeatSent: t.counters.HeartbeatSent.Load(),
		EventsDroppedQueue:    t.counters.EventsDroppedQueue.Load(),
		EventsIncomingDropped: t.counters.EventsIncomingDropped.Load(),
		EventsFiltered:        t.counters.EventsFiltered.Load(),
		EventsBudgetThrottled: t.counters.EventsBudgetThrottled.Load(),
		CancelsReceived:       t.counters.CancelsReceived.Load(),
		UnsupportedActions:    t.counters.UnsupportedActions.Load(),
		CommandSeqRejected:    t.counters.CommandSeqRejected.Load(),
		ApprovalRequestsSent:  t.counters.ApprovalRequestsSent.Load(),
		ApprovalDecisionsRecv: t.counters.ApprovalDecisionsRecv.Load(),
		PolicyVersions:        t.policyVersions(),
		BudgetPolicyVersion:   t.budgetPolicyVersion(),
		ManifestChangesSent:   t.counters.ManifestChangesSent.Load(),
		UnackedPruned:         t.counters.UnackedPruned.Load(),
		EventLogPruned:        t.counters.EventLogPruned.Load(),
		IdemPruned:            t.counters.IdemPruned.Load(),
		ReceiptsPruned:        t.counters.ReceiptsPruned.Load(),
		SkillVersionsPruned:   t.counters.SkillVersionsPruned.Load(),
		RetentionRuns:         t.counters.RetentionRuns.Load(),
		ScriptExecutions:      t.counters.ScriptExecutions.Load(),
		SkillVersions:         versions,
	}
}
