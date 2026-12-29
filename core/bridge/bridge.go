package bridge

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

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

type peerSnapshot struct {
	cfg         config.BridgePeerConfig
	pub         ed25519.PublicKey
	client      *http.Client
	origin      string
	addedAtMs   int64
	updatedAtMs int64
}

type peerRuntime struct {
	snap atomic.Pointer[peerSnapshot]

	mu                  sync.Mutex
	state               string
	lastHeartbeatMs     int64
	lastConnectedAtMs   int64
	lastAttemptAtMs     int64
	lastError           string
	catalog             *Catalog
	catalogVersion      string
	peerSituation       *SituationSummary
	situationPulledAtMs int64
	stats               crossStats
	inboxCount          int

	loopCancel context.CancelFunc
	looping    bool
}

func newPeerRuntime(cfg config.BridgePeerConfig, pub ed25519.PublicKey, client *http.Client) *peerRuntime {
	cp := cfg
	cp.PublicKey = sign.EncodePublicKey(pub)
	cp.AllowedDepts = append([]string(nil), cfg.AllowedDepts...)
	pr := &peerRuntime{}
	pr.snap.Store(&peerSnapshot{cfg: cp, pub: append(ed25519.PublicKey(nil), pub...), client: client, origin: "config"})
	pr.state = PeerStateDisconnected
	return pr
}

func (pr *peerRuntime) config() config.BridgePeerConfig {
	return pr.snap.Load().cfg
}

func (pr *peerRuntime) publicKey() ed25519.PublicKey {
	return pr.snap.Load().pub
}

func (pr *peerRuntime) httpClient() *http.Client {
	return pr.snap.Load().client
}

func buildPeerSnapshot(cfg config.BridgePeerConfig, timeout time.Duration) (*peerSnapshot, error) {
	cp := cfg
	cp.PublicKey = strings.TrimSpace(cfg.PublicKey)
	cp.Endpoint = strings.TrimSpace(cfg.Endpoint)
	cp.CoreID = strings.TrimSpace(cfg.CoreID)
	cp.PeerID = strings.TrimSpace(cfg.PeerID)
	cp.Note = strings.TrimSpace(cfg.Note)
	cp.AllowedDepts = normalizeDepts(cfg.AllowedDepts)
	cp.MaxSensitivity = strings.ToUpper(strings.TrimSpace(cfg.MaxSensitivity))
	if cp.MaxSensitivity == "" {
		cp.MaxSensitivity = "S1"
	}
	pub, err := sign.DecodePublicKey(cp.PublicKey)
	if err != nil {
		return nil, err
	}
	cp.PublicKey = sign.EncodePublicKey(pub)
	client, err := newPeerHTTPClient(timeout, cp.CAFile)
	if err != nil {
		return nil, err
	}
	return &peerSnapshot{cfg: cp, pub: pub, client: client}, nil
}

type Bridge struct {
	cfg          *config.Config
	bc           config.BridgeConfig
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

	mu           sync.Mutex
	peers        map[string]*peerRuntime
	replay       map[string]int64
	manifest     *pb.CapabilityManifest
	tool         *pb.ToolContract
	skills       map[string]*skillDef
	skillsByID   map[string]map[string]*skillDef
	inflight     map[string]string
	idemMu       sync.Mutex
	evtMu        sync.Mutex
	evtCursor    int64
	connID       string
	started      bool
	stopped      bool
	quarantineMu sync.Mutex
	adminMu      sync.Mutex
	rateMu       sync.Mutex
	rateHits     map[string][]int64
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
		rateHits: map[string][]int64{},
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
func (b *Bridge) TouchpointID() string        { return b.bc.TouchpointID }
func (b *Bridge) BridgeID() string            { return b.bc.BridgeID }
func (b *Bridge) PublicKey() ed25519.PublicKey {
	return append(ed25519.PublicKey(nil), b.kp.Public...)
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
	if err := sign.PrepareManifest(b.kp, m); err != nil {
		return fmt.Errorf("bridge: sign manifest: %w", err)
	}
	b.manifest = m
	connID, err := b.gw.AttachBuiltin(gateway.BuiltinSpec{
		TouchpointID: b.bc.TouchpointID, OwnerDept: b.bc.OwnerDept, Scope: b.bc.Scope,
		Kind: "bridge", PublicKey: b.kp.Public, Manifest: m,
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
	_, _ = b.au.Append(audit.Record{
		EventType: audit.TypeAdmin, RequesterID: "system:bridge",
		Principal: &audit.Principal{AgentID: "star-bridge"}, TouchpointID: b.bc.TouchpointID,
		Decision: decision, Detail: "peer=" + peerID + " " + detail,
	})
}

func (b *Bridge) Catalog() Catalog {
	allowed := map[string]bool{}
	list := make([]string, 0, len(b.bc.DelegateAllowedSkills))
	for _, s := range b.bc.DelegateAllowedSkills {
		s = strings.TrimSpace(s)
		if s != "" && !allowed[s] {
			allowed[s] = true
			list = append(list, s)
		}
	}
	sort.Strings(list)
	skills := []CatalogSkill{}
	seen := map[string]bool{}
	if b.reg != nil {
		infos := b.reg.All()
		sort.SliceStable(infos, func(i, j int) bool {
			if infos[i] == nil || infos[j] == nil {
				return infos[j] == nil
			}
			return infos[i].TouchpointID < infos[j].TouchpointID
		})
		for _, info := range infos {
			if info == nil || info.Quarantined || !info.Connected {
				continue
			}
			for _, sk := range info.Skills {
				if sk == nil || !allowed[sk.SkillId] {
					continue
				}
				key := sk.SkillId + "@" + sk.Version
				if seen[key] {
					continue
				}
				seen[key] = true
				skills = append(skills, CatalogSkill{
					SkillID: sk.SkillId, Version: sk.Version, Purpose: sk.Purpose,
					System: sk.System, Sensitivity: sk.Sensitivity,
				})
			}
		}
	}
	sort.SliceStable(skills, func(i, j int) bool {
		if skills[i].SkillID != skills[j].SkillID {
			return skills[i].SkillID < skills[j].SkillID
		}
		return skills[i].Version < skills[j].Version
	})
	c := Catalog{
		CoreID: b.cfg.CoreID, BridgeID: b.bc.BridgeID, GeneratedAtMs: b.nowMs(),
		DelegateAllowedSkills: list, Skills: skills,
	}
	cp := c
	cp.GeneratedAtMs = 0
	raw, _ := json.Marshal(cp)
	if d, err := sign.DigestJSON(raw); err == nil {
		c.CatalogVersion = d
	} else {
		c.CatalogVersion = sign.DigestBytes(raw)
	}
	return c
}

func (b *Bridge) persistCatalog(peerID string, c *Catalog) {
	raw, ok := b.kvGet("bridge:catalog")
	m := map[string]Catalog{}
	if ok {
		_ = json.Unmarshal([]byte(raw), &m)
	}
	if m == nil {
		m = map[string]Catalog{}
	}
	m[peerID] = *c
	_ = b.kvPutJSON("bridge:catalog", m)
}

func (b *Bridge) persistSituation(peerID string, s *SituationSummary, pulledAtMs int64) {
	raw, ok := b.kvGet("bridge:peer_situation")
	m := map[string]map[string]any{}
	if ok {
		_ = json.Unmarshal([]byte(raw), &m)
	}
	if m == nil {
		m = map[string]map[string]any{}
	}
	m[peerID] = map[string]any{"pulled_at_ms": pulledAtMs, "summary": s}
	_ = b.kvPutJSON("bridge:peer_situation", m)
}

func (b *Bridge) nextEventCursor() int64 {
	b.evtMu.Lock()
	defer b.evtMu.Unlock()
	b.evtCursor++
	_ = b.kvPut("bridge:evt_cursor", fmt.Sprintf("%d", b.evtCursor))
	return b.evtCursor
}

func (b *Bridge) emitPeerEvent(peerID, state, reason string) {
	nowMs := b.nowMs()
	eventType := "bridge.peer." + state
	payload, _ := json.Marshal(map[string]any{
		"type": eventType, "peer_id": peerID, "state": state, "reason": reason, "core_id": b.cfg.CoreID,
	})
	ev := &pb.Event{
		EventId: "evt-" + uuid.NewString()[:12], TouchpointId: b.bc.TouchpointID, Source: EventSourcePeer,
		SchemaId: "bridge.peer.status", SchemaVersion: "1", Cursor: b.nextEventCursor(),
		DedupKey: sign.DigestBytes([]byte(fmt.Sprintf("%s|%s|%s|%d", EventSourcePeer, peerID, state, nowMs/1000))),
		Priority: pb.Event_NORMAL, Sensitivity: "S1", OccurredAtMs: nowMs, Payload: payload,
		TraceId: obs.NewTraceID(), EntityId: peerID, EventType: eventType,
	}
	if err := b.gw.PublishBuiltinEvent(b.bc.TouchpointID, ev); err != nil {
		b.audit("bridge_event_publish_failed", "peer="+peerID+" event="+eventType+" error="+err.Error())
	}
}

func (b *Bridge) setPeerState(pr *peerRuntime, state, reason string) {
	pr.mu.Lock()
	prev := pr.state
	if prev == PeerStateQuarantined && state != PeerStateQuarantined {
		pr.mu.Unlock()
		return
	}
	if state == PeerStateConnected {
		pr.lastConnectedAtMs = b.nowMs()
		pr.lastError = ""
	} else {
		pr.lastError = reason
	}
	pr.state = state
	pr.mu.Unlock()
	if prev == state {
		return
	}
	switch state {
	case PeerStateConnected:
		b.auditPeer("bridge_peer_connected", pr.config().PeerID, "core_id="+pr.config().CoreID)
	case PeerStateDisconnected:
		b.auditPeer("bridge_peer_disconnected", pr.config().PeerID, "reason="+truncate(reason, 160))
		b.emitPeerEvent(pr.config().PeerID, "disconnected", truncate(reason, 160))
	case PeerStateQuarantined:
		b.emitPeerEvent(pr.config().PeerID, "quarantined", truncate(reason, 160))
	}
	if prev == PeerStateConnected && state == PeerStateConnected {
		return
	}
	if state == PeerStateConnected {
		b.emitPeerEvent(pr.config().PeerID, "connected", "hello_ok")
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

type remoteError struct {
	Status  int
	Code    string
	Message string
}

func (e *remoteError) Error() string {
	return fmt.Sprintf("bridge remote error status=%d code=%s message=%s", e.Status, e.Code, e.Message)
}

func newPeerHTTPClient(timeout time.Duration, caFile string) (*http.Client, error) {
	client := &http.Client{Timeout: timeout}
	caFile = strings.TrimSpace(caFile)
	if caFile == "" {
		return client, nil
	}
	raw, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("read peer ca_file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(raw) {
		return nil, fmt.Errorf("peer ca_file %s contains no certificate", caFile)
	}
	client.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	return client, nil
}

func (b *Bridge) issuePeerToken(pr *peerRuntime) (string, error) {
	claims := NewTokenClaims(b.bc.BridgeID, b.cfg.CoreID, pr.config().PeerID, b.nowMs())
	return IssueToken(b.kp, claims)
}

func (b *Bridge) doPeerJSON(ctx context.Context, pr *peerRuntime, method, path string, body any, out any) error {
	token, err := b.issuePeerToken(pr)
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		raw, merr := json.Marshal(body)
		if merr != nil {
			return merr
		}
		reader = bytes.NewReader(raw)
	}
	base := strings.TrimRight(strings.TrimSpace(pr.config().Endpoint), "/")
	req, err := http.NewRequestWithContext(ctx, method, base+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := pr.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var be BridgeError
		_ = json.Unmarshal(raw, &be)
		if be.Code == "" {
			be.Code = ErrInternal
		}
		if be.Message == "" {
			be.Message = strings.TrimSpace(string(raw))
		}
		return &remoteError{Status: resp.StatusCode, Code: be.Code, Message: truncate(be.Message, 240)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("bridge: decode %s response: %w", path, err)
	}
	return nil
}

func classifyRemoteErr(err error) string {
	if err == nil {
		return ""
	}
	var re *remoteError
	if errors.As(err, &re) {
		switch {
		case re.Code == ErrQuarantined:
			return "quarantined"
		case re.Status == http.StatusUnauthorized || re.Status == http.StatusForbidden || re.Code == ErrAuth || re.Code == ErrPeerUnknown:
			return "auth_rejected"
		default:
			return "rejected:" + re.Code
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timeout") || strings.Contains(strings.ToLower(err.Error()), "deadline exceeded") {
		return "timeout"
	}
	return "unreachable"
}

func (b *Bridge) attemptHello(parent context.Context, pr *peerRuntime) error {
	ctx, cancel := context.WithTimeout(parent, time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond)
	defer cancel()
	req := HelloRequest{ProtocolVersion: ProtocolVersion, CoreID: b.cfg.CoreID, BridgeID: b.bc.BridgeID, Catalog: b.Catalog()}
	var resp HelloResponse
	if err := b.doPeerJSON(ctx, pr, http.MethodPost, "/hub/v1/bridge/hello", req, &resp); err != nil {
		return err
	}
	if !resp.Accepted || resp.ProtocolVersion != ProtocolVersion {
		return fmt.Errorf("hello rejected: %s", resp.RejectReason)
	}
	cp := resp.Catalog
	pr.mu.Lock()
	pr.catalog = &cp
	pr.catalogVersion = cp.CatalogVersion
	pr.lastHeartbeatMs = b.nowMs()
	pr.lastAttemptAtMs = pr.lastHeartbeatMs
	pr.mu.Unlock()
	b.persistCatalog(pr.config().PeerID, &cp)
	return nil
}

func (b *Bridge) attemptHeartbeat(parent context.Context, pr *peerRuntime) error {
	ctx, cancel := context.WithTimeout(parent, time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond)
	defer cancel()
	var resp HeartbeatResponse
	if err := b.doPeerJSON(ctx, pr, http.MethodPost, "/hub/v1/bridge/heartbeat", map[string]any{}, &resp); err != nil {
		return err
	}
	if !resp.OK {
		return errors.New("heartbeat rejected")
	}
	pr.mu.Lock()
	pr.lastHeartbeatMs = b.nowMs()
	cv := pr.catalogVersion
	pr.mu.Unlock()
	if resp.CatalogVersion != "" && resp.CatalogVersion != cv {
		return b.attemptHello(parent, pr)
	}
	return nil
}

func (b *Bridge) runPeerLoop(ctx context.Context, pr *peerRuntime) {
	tickMs := b.bc.CrossIntervalMs
	if tickMs > 100 {
		tickMs = 100
	}
	if tickMs < 10 {
		tickMs = 10
	}
	tick := time.NewTicker(time.Duration(tickMs) * time.Millisecond)
	defer tick.Stop()
	backoff := time.Duration(b.bc.ReconnectMinMs) * time.Millisecond
	maxBackoff := time.Duration(b.bc.ReconnectMaxMs) * time.Millisecond
	nextAttempt := int64(0)
	lastCross := int64(0)
	lastSit := int64(0)
	sitEvery := b.bc.CrossIntervalMs * 5
	if sitEvery < 1000 {
		sitEvery = 1000
	}
	heartbeatEvery := b.bc.HeartbeatIntervalMs
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if !pr.config().IsEnabled() {
			continue
		}
		pr.mu.Lock()
		state := pr.state
		pr.mu.Unlock()
		if state == PeerStateQuarantined {
			lastCross = 0
			lastSit = 0
			nextAttempt = 0
			backoff = time.Duration(b.bc.ReconnectMinMs) * time.Millisecond
			continue
		}
		nowMs := b.nowMs()
		if state != PeerStateConnected {
			if nowMs < nextAttempt {
				continue
			}
			if err := b.attemptHello(ctx, pr); err != nil {
				nextAttempt = b.nowMs() + backoff.Milliseconds()
				b.setPeerState(pr, PeerStateDisconnected, classifyRemoteErr(err))
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
				continue
			}
			backoff = time.Duration(b.bc.ReconnectMinMs) * time.Millisecond
			b.setPeerState(pr, PeerStateConnected, "")
			lastCross = 0
			lastSit = 0
			continue
		}
		pr.mu.Lock()
		lastHb := pr.lastHeartbeatMs
		pr.mu.Unlock()
		if nowMs-lastHb >= heartbeatEvery {
			if err := b.attemptHeartbeat(ctx, pr); err != nil {
				nextAttempt = b.nowMs() + backoff.Milliseconds()
				b.setPeerState(pr, PeerStateDisconnected, classifyRemoteErr(err))
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
				continue
			}
		}
		if nowMs-lastCross >= b.bc.CrossIntervalMs {
			lastCross = nowMs
			b.crossEventsToPeer(pr)
		}
		if nowMs-lastSit >= sitEvery {
			lastSit = nowMs
			b.pullSituation(pr)
		}
	}
}

func (b *Bridge) peerStatusItem(pr *peerRuntime) map[string]any {
	snap := pr.snap.Load()
	cfg := snap.cfg
	pr.mu.Lock()
	st := pr.stats
	item := map[string]any{
		"peer_id": cfg.PeerID, "core_id": cfg.CoreID, "endpoint": cfg.Endpoint,
		"state": pr.state, "connected": pr.state == PeerStateConnected,
		"quarantined": pr.state == PeerStateQuarantined, "enabled": cfg.IsEnabled(),
		"last_heartbeat_ms":    pr.lastHeartbeatMs,
		"last_connected_at_ms": pr.lastConnectedAtMs, "last_error": pr.lastError,
		"catalog_version": pr.catalogVersion, "allowed_depts": append([]string(nil), cfg.AllowedDepts...),
		"max_sensitivity": cfg.MaxSensitivity,
		"note":            cfg.Note, "origin": snap.origin,
		"added_at_ms": snap.addedAtMs, "updated_at_ms": snap.updatedAtMs,
		"public_key_fingerprint": KeyFingerprint(snap.pub),
		"events_sent":            st.EventsSent, "events_acked": st.EventsAcked, "events_duplicates": st.EventsDuplicates,
		"events_blocked_sensitivity": st.EventsBlockedSens, "events_blocked_dept": st.EventsBlockedDept,
		"inbox_count": pr.inboxCount, "inbox_accepted": st.InboxAccepted, "inbox_duplicates": st.InboxDuplicates,
		"inbox_blocked_sensitivity": st.InboxBlockedSens, "inbox_blocked_dept": st.InboxBlockedDept,
		"delegations_in": st.DelegationsIn, "delegations_out": st.DelegationsOut, "delegations_rejected": st.DelegationsRejected,
		"last_cross_at_ms": st.LastCrossAtMs, "last_cross_error": st.LastCrossError,
		"last_situation_pull_ms": st.LastSituationPullMs, "last_situation_error": st.LastSituationError,
	}
	if pr.catalog != nil {
		item["catalog"] = pr.catalog
	}
	if pr.peerSituation != nil {
		item["situation_summary"] = pr.peerSituation
		item["situation_pulled_at_ms"] = pr.situationPulledAtMs
	}
	if st.LastRejectedInbound > 0 {
		item["last_rejected_inbound_ms"] = st.LastRejectedInbound
	}
	pr.mu.Unlock()
	return item
}

func (b *Bridge) Status() map[string]any {
	b.mu.Lock()
	peers := make([]*peerRuntime, 0, len(b.peers))
	for _, pr := range b.peers {
		peers = append(peers, pr)
	}
	b.mu.Unlock()
	sort.Slice(peers, func(i, j int) bool { return peers[i].config().PeerID < peers[j].config().PeerID })
	peerList := make([]map[string]any, 0, len(peers))
	connected := 0
	quarantined := []string{}
	for _, pr := range peers {
		item := b.peerStatusItem(pr)
		peerList = append(peerList, item)
		if item["state"] == PeerStateConnected {
			connected++
		}
		if item["state"] == PeerStateQuarantined {
			quarantined = append(quarantined, item["peer_id"].(string))
		}
	}
	return map[string]any{
		"enabled": true, "bridge_id": b.bc.BridgeID, "core_id": b.cfg.CoreID,
		"touchpoint_id": b.bc.TouchpointID, "connected_peers": connected,
		"peers": peerList, "quarantined_peers": quarantined,
		"identity": b.Identity(),
	}
}

func (b *Bridge) PeerQuarantined(peerID string) bool {
	if pr := b.peerByID(peerID); pr != nil {
		pr.mu.Lock()
		st := pr.state
		pr.mu.Unlock()
		return st == PeerStateQuarantined
	}
	return false
}

func (b *Bridge) peerByID(peerID string) *peerRuntime {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.peers[strings.TrimSpace(peerID)]
}

func (b *Bridge) findPeerByID(peerID string) *peerRuntime {
	return b.peerByID(peerID)
}

func (b *Bridge) decodeEndpointHost(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return u.Host
}
