package bridge

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/gateway"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/situation"
	"agentos/core/store"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type Options struct {
	Cfg          *config.Config
	Store        *store.Store
	Audit        *audit.Logger
	Gateway      *gateway.Gateway
	Registry     *registry.Registry
	State        *orchestration.StateStore
	Gov          *governance.Governance
	Situation    *situation.Service
	SubmitIntent func(ctx context.Context, ident hub.Identity, req hub.IntentRequest) (hub.IntentResult, *hub.HubError)
	CancelTask   func(ctx context.Context, taskID, actor, reason string) (string, error)
	Now          func() time.Time
}

type Bridge struct {
	cfg          *config.Config
	bc           config.BridgeConfig
	keyMu        sync.RWMutex
	kp           *sign.KeyPair
	st           *store.Store
	au           *audit.Logger
	gw           *gateway.Gateway
	reg          *registry.Registry
	state        *orchestration.StateStore
	gov          *governance.Governance
	sit          *situation.Service
	submitIntent func(ctx context.Context, ident hub.Identity, req hub.IntentRequest) (hub.IntentResult, *hub.HubError)
	cancelTask   func(ctx context.Context, taskID, actor, reason string) (string, error)
	nowFn        func() time.Time
	httpClient   *http.Client

	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	stopOnce sync.Once

	mu            sync.Mutex
	peers         map[string]*peerRuntime
	replay        map[string]int64
	manifest      *pb.CapabilityManifest
	tool          *pb.ToolContract
	skills        map[string]*skillDef
	skillsByID    map[string]map[string]*skillDef
	inflight      map[string]string
	idemMu        sync.Mutex
	evtMu         sync.Mutex
	evtCursor     int64
	connID        string
	started       bool
	stopped       bool
	quarantineMu  sync.Mutex
	adminMu       sync.Mutex
	rateMu        sync.Mutex
	rateHits      map[string][]int64
	grantsLoaded  bool
	grants        map[string]hub.CapabilityGrant
	peerDeclared  map[string][]hub.CapabilityGrant
	capMu         sync.Mutex
	manifestCache map[string]*manifestCacheEntry
	peerCards     map[string]*PeerCardState
}

func New(opts Options) (*Bridge, error) {
	if opts.Cfg == nil || opts.Store == nil || opts.Audit == nil || opts.Gateway == nil || opts.Registry == nil || opts.State == nil || opts.Gov == nil {
		return nil, errors.New("bridge: required dependencies missing")
	}
	if !opts.Cfg.Bridge.Enabled {
		return nil, errors.New("bridge: disabled")
	}
	bc := opts.Cfg.Bridge
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	kp, err := sign.LoadOrCreateKeyPair(bc.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("bridge: load key: %w", err)
	}
	b := &Bridge{
		cfg: opts.Cfg, bc: bc, kp: kp, st: opts.Store, au: opts.Audit, gw: opts.Gateway,
		reg: opts.Registry, state: opts.State, gov: opts.Gov, sit: opts.Situation,
		submitIntent: opts.SubmitIntent, cancelTask: opts.CancelTask, nowFn: nowFn,
		httpClient: &http.Client{Timeout: time.Duration(bc.RequestTimeoutMs) * time.Millisecond},
		peers:      map[string]*peerRuntime{}, replay: map[string]int64{}, inflight: map[string]string{},
		rateHits: map[string][]int64{}, manifestCache: map[string]*manifestCacheEntry{}, peerCards: map[string]*PeerCardState{},
	}
	timeout := time.Duration(bc.RequestTimeoutMs) * time.Millisecond
	records := b.initialPeerRecords()
	for id, rec := range records {
		snap, serr := buildPeerSnapshot(rec.BridgePeerConfig, timeout)
		if serr != nil {
			return nil, fmt.Errorf("bridge: peer %s: %w", id, serr)
		}
		pr := newPeerRuntime(snap.cfg, snap.pub, snap.client)
		if q, ok := b.quarantineState(rec.PeerID); ok {
			pr.state = PeerStateQuarantined
			pr.lastError = "quarantined"
			pr.lastConnectedAtMs = q.AtMs
		}
		b.peers[rec.PeerID] = pr
	}
	if raw, ok := b.kvGet("bridge:catalog"); ok {
		var m map[string]Catalog
		if json.Unmarshal([]byte(raw), &m) == nil {
			for id, c := range m {
				if pr := b.peers[id]; pr != nil {
					cp := c
					pr.catalog = &cp
					pr.catalogVersion = cp.CatalogVersion
				}
			}
		}
	}
	if raw, ok := b.kvGet("bridge:peer_situation"); ok {
		var m map[string]struct {
			PulledAtMs int64            `json:"pulled_at_ms"`
			Summary    SituationSummary `json:"summary"`
		}
		if json.Unmarshal([]byte(raw), &m) == nil {
			for id, e := range m {
				if pr := b.peers[id]; pr != nil {
					cp := e.Summary
					pr.peerSituation = &cp
					pr.situationPulledAtMs = e.PulledAtMs
				}
			}
		}
	}
	if raw, ok := b.kvGet("bridge:evt_cursor"); ok {
		var cur int64
		if _, err := fmt.Sscanf(raw, "%d", &cur); err == nil {
			b.evtCursor = cur
		}
	}
	for id := range b.peers {
		b.peers[id].inboxCount = len(b.kvList("bridge:inbox:" + id + ":"))
	}
	return b, nil
}

func (b *Bridge) Config() config.BridgeConfig { return b.bc }

func (b *Bridge) TouchpointID() string { return b.bc.TouchpointID }

func (b *Bridge) BridgeID() string { return b.bc.BridgeID }

func (b *Bridge) keyPair() *sign.KeyPair {
	b.keyMu.RLock()
	defer b.keyMu.RUnlock()
	return b.kp
}

func (b *Bridge) setKeyPair(kp *sign.KeyPair) {
	b.keyMu.Lock()
	b.kp = kp
	b.keyMu.Unlock()
}

func (b *Bridge) PublicKey() ed25519.PublicKey {
	return append(ed25519.PublicKey(nil), b.keyPair().Public...)
}

func (b *Bridge) Manifest() *pb.CapabilityManifest { return b.manifest }

func (b *Bridge) SetSubmitIntent(fn func(ctx context.Context, ident hub.Identity, req hub.IntentRequest) (hub.IntentResult, *hub.HubError)) {
	b.mu.Lock()
	b.submitIntent = fn
	b.mu.Unlock()
}

func (b *Bridge) SetCancelTask(fn func(ctx context.Context, taskID, actor, reason string) (string, error)) {
	b.mu.Lock()
	b.cancelTask = fn
	b.mu.Unlock()
}

func (b *Bridge) Start(ctx context.Context) error {
	b.ctx, b.cancel = context.WithCancel(ctx)
	b.tool = b.buildTool()
	b.skills = map[string]*skillDef{SkillDelegateID: b.buildSkill(b.tool)}
	b.skillsByID = map[string]map[string]*skillDef{SkillDelegateID: {SkillDelegateVersion: b.skills[SkillDelegateID]}}
	m := b.buildManifest(b.tool)
	kp := b.keyPair()
	if err := sign.PrepareManifest(kp, m); err != nil {
		return fmt.Errorf("bridge: sign manifest: %w", err)
	}
	b.manifest = m
	connID, err := b.gw.AttachBuiltin(gateway.BuiltinSpec{
		TouchpointID: b.bc.TouchpointID, OwnerDept: b.bc.OwnerDept, Scope: b.bc.Scope,
		Kind: "bridge", PublicKey: kp.Public, Manifest: m,
	}, b)
	if err != nil {
		return fmt.Errorf("bridge: attach builtin: %w", err)
	}
	b.connID = connID
	b.mu.Lock()
	b.started = true
	for _, pr := range b.peers {
		if pr.config().IsEnabled() {
			b.startPeerLoopLocked(pr)
		}
	}
	peerCount := len(b.peers)
	b.mu.Unlock()
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		b.runJoinPoller()
	}()
	obs.Default().Log("info", "core.bridge", "bridge_started", map[string]any{
		"bridge_id": b.bc.BridgeID, "touchpoint_id": b.bc.TouchpointID, "peers": peerCount,
	})
	return nil
}

func (b *Bridge) startPeerLoopLocked(pr *peerRuntime) {
	if b.stopped || !b.started || pr.looping || b.ctx == nil {
		return
	}
	ctx, cancel := context.WithCancel(b.ctx)
	pr.loopCancel = cancel
	pr.looping = true
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		b.runPeerLoop(ctx, pr)
	}()
}

func (b *Bridge) stopPeerLoopLocked(pr *peerRuntime) {
	if pr.loopCancel != nil {
		pr.loopCancel()
		pr.loopCancel = nil
	}
	pr.looping = false
}

func (b *Bridge) Stop() {
	b.stopOnce.Do(func() {
		b.mu.Lock()
		b.stopped = true
		b.mu.Unlock()
		if b.cancel != nil {
			b.cancel()
		}
		b.wg.Wait()
	})
}

func (b *Bridge) nowMs() int64 { return b.nowFn().UnixMilli() }

func (b *Bridge) kvGet(key string) (string, bool) {
	var out string
	found := false
	_ = b.st.View(func(tx *store.Tx) error {
		if v := tx.Bucket([]byte(store.BKv)).Get([]byte(key)); v != nil {
			out = string(v)
			found = true
		}
		return nil
	})
	return out, found
}

func (b *Bridge) kvPut(key, val string) error {
	return b.st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).Put([]byte(key), []byte(val))
	})
}

func (b *Bridge) kvPutJSON(key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.kvPut(key, string(raw))
}

func (b *Bridge) kvDelete(key string) error {
	return b.st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).Delete([]byte(key))
	})
}

func (b *Bridge) kvList(prefix string) []string {
	out := []string{}
	_ = b.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).ForEach(func(k, v []byte) error {
			if strings.HasPrefix(string(k), prefix) {
				out = append(out, string(v))
			}
			return nil
		})
	})
	sort.Strings(out)
	return out
}

func (b *Bridge) audit(decision, detail string) {
	_, _ = b.au.Append(audit.Record{
		EventType: audit.TypeAdmin, RequesterID: "system:bridge",
		Principal: &audit.Principal{AgentID: "star-bridge"}, Decision: decision, Detail: detail,
	})
}

func (b *Bridge) auditPeer(decision, peerID, detail string) {
	b.auditPeerCorrelation(decision, peerID, "", detail)
}

func (b *Bridge) auditPeerCorrelation(decision, peerID, correlationID, detail string) {
	_, _ = b.au.Append(audit.Record{
		EventType: audit.TypeAdmin, RequesterID: "system:bridge",
		Principal: &audit.Principal{AgentID: "star-bridge"}, TouchpointID: b.bc.TouchpointID,
		Decision: decision, Detail: "peer=" + peerID + " " + detail, CorrelationID: correlationID,
	})
}

type BridgeError struct {
	Code    string `json:"code"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message"`
}
