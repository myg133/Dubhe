package bridge

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"agentos/core/config"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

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
	peerCapabilities    []string
	peerCardVersion     int64
	peerCardDigest      string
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
		"federation_enabled": b.bc.Federation.Enabled, "federation_mode": b.peerMode(cfg.PeerID),
		"peer_capabilities": append([]string(nil), pr.peerCapabilities...),
		"peer_card_version": pr.peerCardVersion, "peer_card_digest": pr.peerCardDigest,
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
	item["capability_card"] = b.peerCardStateView(cfg.PeerID)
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
		"identity": b.Identity(), "federation_enabled": b.bc.Federation.Enabled,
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
