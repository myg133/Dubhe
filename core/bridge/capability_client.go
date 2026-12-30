package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type manifestCacheEntry struct {
	Manifest    *CapabilityManifest
	Digest      string
	ExpiresAtMs int64
}

type PeerCardState struct {
	Supported      bool   `json:"supported"`
	Version        int64  `json:"version,omitempty"`
	Digest         string `json:"digest,omitempty"`
	PreviousDigest string `json:"previous_digest,omitempty"`
	IssuedAtMs     int64  `json:"issued_at_ms,omitempty"`
	ExpiresAtMs    int64  `json:"expires_at_ms,omitempty"`
	Verified       bool   `json:"verified"`
	LastSyncMs     int64  `json:"last_sync_ms,omitempty"`
	Error          string `json:"error,omitempty"`
	Capabilities   int    `json:"capabilities_count,omitempty"`
}

func (b *Bridge) bridgeCapabilities() []string {
	if !b.bc.Federation.Enabled {
		return nil
	}
	return []string{CapManifestV1, CapCardV1, DelegEnvelopeV2, DelegMultihopV1, DelegCorrelationV1}
}

func manifestCacheKey(peerID, skillID, version string) string {
	return peerID + "\x00" + skillID + "\x00" + version
}

func cloneManifest(m *CapabilityManifest) *CapabilityManifest {
	if m == nil {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	var cp CapabilityManifest
	if json.Unmarshal(raw, &cp) != nil {
		return nil
	}
	return &cp
}

func (b *Bridge) cachedManifest(peerID, skillID, version string, nowMs int64) *manifestCacheEntry {
	b.capMu.Lock()
	defer b.capMu.Unlock()
	if b.manifestCache == nil {
		return nil
	}
	key := manifestCacheKey(peerID, skillID, version)
	entry := b.manifestCache[key]
	if entry == nil || entry.Manifest == nil {
		return nil
	}
	if nowMs >= entry.ExpiresAtMs {
		delete(b.manifestCache, key)
		return nil
	}
	return entry
}

func (b *Bridge) peerCardNeedsFetch(peerID string) bool {
	b.capMu.Lock()
	defer b.capMu.Unlock()
	st := b.peerCards[peerID]
	if st == nil || st.LastSyncMs == 0 {
		return true
	}
	if !st.Verified && b.nowMs()-st.LastSyncMs > 5000 {
		return true
	}
	return false
}

func (b *Bridge) cardRefForPeer(peerID string) (int64, string) {
	if !b.bc.Federation.Enabled {
		return 0, ""
	}
	card, err := b.capabilityCardForPeer(peerID)
	if err != nil || card == nil {
		return 0, ""
	}
	return card.CardVersion, card.CardDigest
}

func (b *Bridge) peerCapabilityAvailable(peerID string) (bool, error) {
	if !b.bc.Federation.Enabled {
		return false, errors.New("bridge: federation is not enabled")
	}
	pr := b.peerByID(peerID)
	if pr == nil {
		return false, errors.New("bridge: peer not found")
	}
	if !pr.config().IsEnabled() || b.PeerQuarantined(peerID) {
		return false, errors.New("bridge: peer unavailable")
	}
	return true, nil
}

func (b *Bridge) peerRequestContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond)
}

func (b *Bridge) verifyFetchedManifest(pr *peerRuntime, m *CapabilityManifest, skillID, version string, nowMs int64) (string, string) {
	digest, reason := VerifyCapabilityManifest(pr.publicKey(), m, pr.config().CoreID, pr.config().PeerID, nowMs)
	if reason != "" {
		return "", reason
	}
	if m.SkillID != skillID {
		return "", "skill_mismatch"
	}
	if version != "" && m.Version != version {
		return "", "version_mismatch"
	}
	return digest, ""
}

func (b *Bridge) storeManifestCache(peerID, skillID, version, digest string, m *CapabilityManifest, nowMs int64) {
	ttl := b.bc.Federation.ManifestCacheTTLMs
	if ttl <= 0 {
		ttl = 300000
	}
	expiresAt := nowMs + ttl
	if m.ExpiresAtMs > 0 && m.ExpiresAtMs < expiresAt {
		expiresAt = m.ExpiresAtMs
	}
	b.capMu.Lock()
	if b.manifestCache == nil {
		b.manifestCache = map[string]*manifestCacheEntry{}
	}
	b.manifestCache[manifestCacheKey(peerID, skillID, version)] = &manifestCacheEntry{
		Manifest: cloneManifest(m), Digest: digest, ExpiresAtMs: expiresAt,
	}
	b.capMu.Unlock()
}

func (b *Bridge) FetchCapabilityManifest(peerID, skillID, version string) (*CapabilityManifest, error) {
	peerID = strings.TrimSpace(peerID)
	skillID = strings.TrimSpace(skillID)
	version = strings.TrimSpace(version)
	ok, err := b.peerCapabilityAvailable(peerID)
	if !ok {
		return nil, err
	}
	if skillID == "" {
		return nil, errors.New("bridge: skill_id required")
	}
	nowMs := b.nowMs()
	if entry := b.cachedManifest(peerID, skillID, version, nowMs); entry != nil {
		return cloneManifest(entry.Manifest), nil
	}
	pr := b.peerByID(peerID)
	path := "/hub/v1/bridge/capabilities/" + url.PathEscape(skillID) + "/manifest"
	if version != "" {
		path += "?version=" + url.QueryEscape(version)
	}
	ctx, cancel := b.peerRequestContext()
	defer cancel()
	var m CapabilityManifest
	if derr := b.doPeerJSON(ctx, pr, http.MethodGet, path, nil, &m); derr != nil {
		return nil, derr
	}
	digest, reason := b.verifyFetchedManifest(pr, &m, skillID, version, nowMs)
	if reason != "" {
		return nil, fmt.Errorf("bridge: capability manifest rejected: %s", reason)
	}
	b.storeManifestCache(peerID, skillID, version, digest, &m, nowMs)
	return &m, nil
}

func (b *Bridge) purgePeerManifestCache(peerID string) {
	b.capMu.Lock()
	defer b.capMu.Unlock()
	for key := range b.manifestCache {
		if strings.HasPrefix(key, peerID+"\x00") {
			delete(b.manifestCache, key)
		}
	}
	delete(b.peerCards, peerID)
}

func (b *Bridge) recordCardFailure(peerID, reason string) {
	nowMs := b.nowMs()
	b.capMu.Lock()
	defer b.capMu.Unlock()
	if b.peerCards == nil {
		b.peerCards = map[string]*PeerCardState{}
	}
	st := b.peerCards[peerID]
	if st == nil {
		st = &PeerCardState{}
		b.peerCards[peerID] = st
	}
	st.Supported = true
	st.Verified = false
	st.Error = reason
	st.LastSyncMs = nowMs
}

func (b *Bridge) recordCardSuccess(peerID string, card *CapabilityCard, digest string) {
	nowMs := b.nowMs()
	b.capMu.Lock()
	defer b.capMu.Unlock()
	if b.peerCards == nil {
		b.peerCards = map[string]*PeerCardState{}
	}
	b.peerCards[peerID] = &PeerCardState{
		Supported: true, Version: card.CardVersion, Digest: digest,
		PreviousDigest: card.PreviousDigest, IssuedAtMs: card.IssuedAtMs, ExpiresAtMs: card.ExpiresAtMs,
		Verified: true, LastSyncMs: nowMs, Error: "", Capabilities: len(card.Capabilities),
	}
}

func (b *Bridge) checkCardChain(peerID string, card *CapabilityCard, digest string) string {
	b.capMu.Lock()
	defer b.capMu.Unlock()
	if b.peerCards == nil {
		return ""
	}
	st := b.peerCards[peerID]
	if st == nil || !st.Verified || st.Version <= 0 {
		return ""
	}
	if card.CardVersion < st.Version {
		return "card_stale"
	}
	if card.CardVersion == st.Version {
		if digest != st.Digest {
			return "card_forked"
		}
		return ""
	}
	if card.PreviousDigest == "" || card.PreviousDigest != st.Digest {
		return "chain_broken"
	}
	return ""
}

func (b *Bridge) FetchCapabilityCard(peerID string) (*CapabilityCard, error) {
	peerID = strings.TrimSpace(peerID)
	ok, err := b.peerCapabilityAvailable(peerID)
	if !ok {
		b.recordCardFailure(peerID, "peer_unavailable")
		return nil, err
	}
	pr := b.peerByID(peerID)
	ctx, cancel := b.peerRequestContext()
	defer cancel()
	var card CapabilityCard
	if derr := b.doPeerJSON(ctx, pr, http.MethodGet, "/hub/v1/bridge/capability-card", nil, &card); derr != nil {
		b.recordCardFailure(peerID, classifyRemoteErr(derr))
		return nil, derr
	}
	digest, reason := VerifyCapabilityCard(pr.publicKey(), &card, pr.config().CoreID, pr.config().PeerID, b.nowMs())
	if reason == "" {
		reason = b.checkCardChain(peerID, &card, digest)
	}
	if reason != "" {
		b.recordCardFailure(peerID, reason)
		return nil, fmt.Errorf("bridge: capability card rejected: %s", reason)
	}
	b.recordCardSuccess(peerID, &card, digest)
	return &card, nil
}

func (b *Bridge) peerCardBlockReason(peerID string) string {
	if !b.bc.Federation.Enabled || !b.peerGrantsMode(peerID) {
		return ""
	}
	b.capMu.Lock()
	st := b.peerCards[peerID]
	if st == nil {
		b.capMu.Unlock()
		return ""
	}
	verified := st.Verified
	expiresAt := st.ExpiresAtMs
	reason := st.Error
	b.capMu.Unlock()
	if !verified {
		if reason == "card_expired" {
			return "card_expired"
		}
		return "card_invalid"
	}
	if expiresAt > 0 && b.nowMs() >= expiresAt {
		return "card_expired"
	}
	return ""
}

func (b *Bridge) peerCardStateView(peerID string) map[string]any {
	b.capMu.Lock()
	st := PeerCardState{}
	if b.peerCards != nil && b.peerCards[peerID] != nil {
		st = *b.peerCards[peerID]
	}
	b.capMu.Unlock()
	out := map[string]any{
		"supported": st.Supported, "version": st.Version, "digest": st.Digest,
		"previous_digest": st.PreviousDigest, "issued_at_ms": st.IssuedAtMs, "expires_at_ms": st.ExpiresAtMs,
		"verified": st.Verified, "last_sync_ms": st.LastSyncMs, "error": st.Error,
		"capabilities_count": st.Capabilities,
		"local_supported":    b.bc.Federation.Enabled,
	}
	if raw, ok := b.kvGet(cardCurrentKey(peerID)); ok {
		var cur capabilityCardPointer
		if json.Unmarshal([]byte(raw), &cur) == nil {
			out["local_version"] = cur.Version
			out["local_digest"] = cur.Digest
			out["local_expires_at_ms"] = cur.ExpiresAtMs
		}
	}
	return out
}
