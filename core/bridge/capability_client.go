package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type manifestCacheEntry struct {
	Manifest    *CapabilityManifest
	Digest      string
	ExpiresAtMs int64
}

type PeerCardState struct {
	Supported      bool                `json:"supported"`
	Version        int64               `json:"version,omitempty"`
	Digest         string              `json:"digest,omitempty"`
	PreviousDigest string              `json:"previous_digest,omitempty"`
	IssuedAtMs     int64               `json:"issued_at_ms,omitempty"`
	ExpiresAtMs    int64               `json:"expires_at_ms,omitempty"`
	Verified       bool                `json:"verified"`
	LastSyncMs     int64               `json:"last_sync_ms,omitempty"`
	Error          string              `json:"error,omitempty"`
	Capabilities   int                 `json:"capabilities_count,omitempty"`
	Diff           *CapabilityCardDiff `json:"diff,omitempty"`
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
	var diff *CapabilityCardDiff
	if prev := b.loadPeerCardSnapshot(peerID); prev != nil && prev.CardVersion > 0 && prev.CardVersion != card.CardVersion {
		diff = buildCapabilityCardDiff(prev, card, nowMs)
	}
	b.capMu.Lock()
	if b.peerCards == nil {
		b.peerCards = map[string]*PeerCardState{}
	}
	old := b.peerCards[peerID]
	if diff == nil && old != nil && old.Version == card.CardVersion && old.Digest == digest {
		diff = old.Diff
	}
	b.peerCards[peerID] = &PeerCardState{
		Supported: true, Version: card.CardVersion, Digest: digest,
		PreviousDigest: card.PreviousDigest, IssuedAtMs: card.IssuedAtMs, ExpiresAtMs: card.ExpiresAtMs,
		Verified: true, LastSyncMs: nowMs, Error: "", Capabilities: len(card.Capabilities), Diff: diff,
	}
	b.capMu.Unlock()
	_ = b.kvPutJSON(peerCardSnapshotKey(peerID), card)
}

func peerCardSnapshotKey(peerID string) string {
	return "bridge:peer_card:" + peerID
}

func (b *Bridge) loadPeerCardSnapshot(peerID string) *CapabilityCard {
	raw, ok := b.kvGet(peerCardSnapshotKey(peerID))
	if !ok || strings.TrimSpace(raw) == "" {
		return nil
	}
	var card CapabilityCard
	if json.Unmarshal([]byte(raw), &card) != nil || card.CardVersion <= 0 {
		return nil
	}
	return &card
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

func (b *Bridge) cardRenewalWarnBeforeMs() int64 {
	ttl := b.bc.Federation.CardTTLMs
	if ttl <= 0 {
		ttl = 86400000
	}
	return ttl / 4
}

func cardRenewalView(nowMs, expiresAtMs int64, warnBeforeMs int64, present, verified bool, errText string) map[string]any {
	state := "unsynced"
	remaining := int64(0)
	if errText == "card_expired" {
		state = "expired"
	} else if errText != "" && !verified {
		state = "invalid"
	} else if present {
		remaining = expiresAtMs - nowMs
		if expiresAtMs <= 0 || remaining <= 0 {
			remaining = 0
			state = "expired"
		} else if remaining <= warnBeforeMs {
			state = "due_soon"
		} else {
			state = "ok"
		}
	}
	due := state == "due_soon" || state == "expired"
	return map[string]any{
		"state": state, "due": due, "remaining_ms": remaining,
		"warn_before_ms": warnBeforeMs, "expires_at_ms": expiresAtMs,
		"auto_renew": true,
	}
}

func (b *Bridge) peerCardStateView(peerID string) map[string]any {
	nowMs := b.nowMs()
	b.capMu.Lock()
	st := PeerCardState{}
	if b.peerCards != nil && b.peerCards[peerID] != nil {
		st = *b.peerCards[peerID]
	}
	b.capMu.Unlock()
	warnBefore := b.cardRenewalWarnBeforeMs()
	out := map[string]any{
		"supported": st.Supported, "version": st.Version, "digest": st.Digest,
		"previous_digest": st.PreviousDigest, "issued_at_ms": st.IssuedAtMs, "expires_at_ms": st.ExpiresAtMs,
		"verified": st.Verified, "last_sync_ms": st.LastSyncMs, "error": st.Error,
		"capabilities_count": st.Capabilities,
		"local_supported":    b.bc.Federation.Enabled,
		"renewal":            cardRenewalView(nowMs, st.ExpiresAtMs, warnBefore, st.Version > 0 || st.LastSyncMs > 0, st.Verified, st.Error),
	}
	if st.Diff != nil {
		out["diff"] = st.Diff
	}
	if raw, ok := b.kvGet(cardCurrentKey(peerID)); ok {
		var cur capabilityCardPointer
		if json.Unmarshal([]byte(raw), &cur) == nil {
			out["local_version"] = cur.Version
			out["local_digest"] = cur.Digest
			out["local_expires_at_ms"] = cur.ExpiresAtMs
			out["local_renewal"] = cardRenewalView(nowMs, cur.ExpiresAtMs, warnBefore, cur.Version > 0, true, "")
		}
	}
	if _, ok := out["local_renewal"]; !ok {
		out["local_renewal"] = cardRenewalView(nowMs, 0, warnBefore, false, true, "")
	}
	return out
}

func (b *Bridge) RenewCapabilityCard(actor, peerID string) (map[string]any, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "admin"
	}
	peerID = strings.TrimSpace(peerID)
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if !b.bc.Federation.Enabled {
		return nil, adminErr(http.StatusNotFound, "not_found", "bridge federation is not enabled")
	}
	pr := b.peerByID(peerID)
	if pr == nil {
		return nil, adminErr(http.StatusNotFound, "not_found", "bridge peer not found: "+peerID)
	}
	if raw, ok := b.kvGet(cardCurrentKey(peerID)); ok {
		var cur capabilityCardPointer
		if json.Unmarshal([]byte(raw), &cur) == nil && cur.Version > 0 {
			cur.ExpiresAtMs = 0
			_ = b.kvPutJSON(cardCurrentKey(peerID), cur)
		}
	}
	card, err := b.cardForPeerLocked(peerID, pr.config(), b.nowMs())
	if err != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "issue capability card: "+err.Error())
	}
	b.auditAdmin(actor, "bridge_capability_card_renewed", map[string]string{
		"peer_id": peerID, "card_version": strconv.FormatInt(card.CardVersion, 10), "card_digest": card.CardDigest,
	})
	return b.peerCardStateView(peerID), nil
}

func (b *Bridge) RefreshPeerCapabilityCard(actor, peerID string) (map[string]any, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "admin"
	}
	peerID = strings.TrimSpace(peerID)
	if !b.bc.Federation.Enabled {
		return nil, adminErr(http.StatusNotFound, "not_found", "bridge federation is not enabled")
	}
	pr := b.peerByID(peerID)
	if pr == nil {
		return nil, adminErr(http.StatusNotFound, "not_found", "bridge peer not found: "+peerID)
	}
	card, ferr := b.FetchCapabilityCard(peerID)
	view := b.peerCardStateView(peerID)
	result := "ok"
	errText := "none"
	if ferr != nil || card == nil {
		result = "failed"
		errText = fmt.Sprint(view["error"])
		if errText == "" || errText == "<nil>" {
			errText = truncate(ferr.Error(), 160)
		}
	}
	version := ""
	if v, ok := view["version"].(int64); ok && v > 0 {
		version = strconv.FormatInt(v, 10)
	}
	digest, _ := view["digest"].(string)
	b.auditAdmin(actor, "bridge_capability_card_refreshed", map[string]string{
		"peer_id": peerID, "result": result, "card_version": version,
		"card_digest": digest, "error": errText,
	})
	return view, nil
}

func schemaFieldNames(raw json.RawMessage) ([]string, []string) {
	fields := []string{}
	required := []string{}
	if len(raw) == 0 {
		return fields, required
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return fields, required
	}
	if props, ok := doc["properties"].(map[string]any); ok {
		for k := range props {
			fields = append(fields, k)
		}
		sort.Strings(fields)
	}
	if req, ok := doc["required"].([]any); ok {
		for _, v := range req {
			if s, ok := v.(string); ok {
				required = append(required, s)
			}
		}
		sort.Strings(required)
	}
	return fields, required
}

func manifestSummaryView(peerID string, m *CapabilityManifest, cached bool, nowMs int64) map[string]any {
	bound := append([]string(nil), m.BoundTools...)
	if bound == nil {
		bound = []string{}
	}
	inFields, inReq := schemaFieldNames(m.InputsSchema)
	outFields, _ := schemaFieldNames(m.OutputsSchema)
	domain := strings.TrimSpace(m.Domain)
	if domain == "" {
		domain = normalizeDomainName(m.System)
	}
	var limits any
	if m.Limits != nil {
		limits = m.Limits
	}
	return map[string]any{
		"peer_id": peerID, "skill_id": m.SkillID, "version": m.Version,
		"domain": domain, "system": m.System, "purpose": m.Purpose,
		"manifest_digest": m.ManifestDigest, "sensitivity": m.Sensitivity,
		"side_effect": m.SideEffect, "requires_approval": m.RequiresApproval,
		"bound_tools": bound, "limits": limits,
		"inputs_fields": inFields, "inputs_required": inReq, "outputs_fields": outFields,
		"issued_at_ms": m.IssuedAtMs, "expires_at_ms": m.ExpiresAtMs,
		"cached": cached, "fetched_at_ms": nowMs,
	}
}

func manifestPullReason(err error) string {
	var re *remoteError
	if errors.As(err, &re) {
		switch {
		case re.Code == ErrCapabilityDenied || re.Status == http.StatusNotFound:
			return "capability_unavailable"
		case re.Status == http.StatusTooManyRequests || re.Code == ErrRateLimited:
			return "rate_limited"
		case re.Status >= http.StatusInternalServerError:
			return "upstream_error"
		default:
			return "peer_rejected"
		}
	}
	if strings.Contains(err.Error(), "capability manifest rejected") {
		return "manifest_invalid"
	}
	lower := strings.ToLower(err.Error())
	if errors.Is(err, context.DeadlineExceeded) || strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded") {
		return "peer_timeout"
	}
	return "peer_unreachable"
}

func manifestPullHTTPError(err error) bool {
	var re *remoteError
	return errors.As(err, &re)
}

func manifestPullAdminError(reason string) error {
	switch reason {
	case "capability_unavailable":
		return adminErr(http.StatusNotFound, "capability_unavailable", "capability manifest unavailable")
	case "manifest_invalid":
		return adminErr(http.StatusBadGateway, "capability_manifest_invalid", "capability manifest rejected")
	case "rate_limited":
		return adminErr(http.StatusTooManyRequests, "rate_limited", "peer rate limited capability manifest pull")
	case "upstream_error":
		return adminErr(http.StatusBadGateway, "upstream_error", "peer capability manifest request failed with server error")
	case "peer_rejected":
		return adminErr(http.StatusBadGateway, "peer_rejected", "peer rejected capability manifest pull")
	case "peer_timeout":
		return adminErr(http.StatusBadGateway, "upstream_unavailable", "peer capability manifest pull timed out")
	default:
		return adminErr(http.StatusBadGateway, "upstream_unavailable", "peer unreachable")
	}
}

func (b *Bridge) PullCapabilityManifestSummary(actor, peerID, skillID, version string) (map[string]any, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "admin"
	}
	peerID = strings.TrimSpace(peerID)
	skillID = strings.TrimSpace(skillID)
	version = strings.TrimSpace(version)
	if !b.bc.Federation.Enabled {
		return nil, adminErr(http.StatusNotFound, "not_found", "bridge federation is not enabled")
	}
	if b.peerByID(peerID) == nil {
		return nil, adminErr(http.StatusNotFound, "not_found", "bridge peer not found: "+peerID)
	}
	if skillID == "" {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "skill_id is required")
	}
	nowMs := b.nowMs()
	cached := b.cachedManifest(peerID, skillID, version, nowMs) != nil
	m, err := b.FetchCapabilityManifest(peerID, skillID, version)
	if err != nil {
		reason := manifestPullReason(err)
		b.auditAdmin(actor, "bridge_capability_manifest_pull_failed", map[string]string{
			"peer_id": peerID, "skill_id": skillID, "version": version, "reason": reason,
		})
		return nil, manifestPullAdminError(reason)
	}
	if m == nil || m.ManifestDigest == "" {
		return nil, adminErr(http.StatusBadGateway, "capability_manifest_invalid", "capability manifest rejected")
	}
	view := manifestSummaryView(peerID, m, cached, nowMs)
	b.auditAdmin(actor, "bridge_capability_manifest_pulled", map[string]string{
		"peer_id": peerID, "skill_id": m.SkillID, "version": m.Version,
		"manifest_digest": m.ManifestDigest, "cached": strconv.FormatBool(cached),
	})
	return view, nil
}
