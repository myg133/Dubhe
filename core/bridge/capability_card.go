package bridge

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"agentos/core/config"
	"agentos/core/hub"
	"agentos/shared/sign"
)

type CapabilityCardPolicy struct {
	MaxSensitivity         string   `json:"max_sensitivity"`
	AllowedDepts           []string `json:"allowed_depts"`
	MaxHops                int      `json:"max_hops"`
	AllowSubdelegation     bool     `json:"allow_subdelegation"`
	ApprovalModel          string   `json:"approval_model"`
	DelegateMaxSensitivity string   `json:"delegate_max_sensitivity"`
}

type CapabilityCardEntry struct {
	SkillID          string   `json:"skill_id"`
	Versions         []string `json:"versions"`
	ManifestDigest   string   `json:"manifest_digest"`
	Domain           string   `json:"domain"`
	Sensitivity      string   `json:"sensitivity"`
	SideEffect       string   `json:"side_effect"`
	RequiresApproval bool     `json:"requires_approval"`
}

type CapabilityCard struct {
	Schema         string                `json:"schema"`
	CoreID         string                `json:"core_id"`
	BridgeID       string                `json:"bridge_id"`
	CardVersion    int64                 `json:"card_version"`
	CardDigest     string                `json:"card_digest"`
	PreviousDigest string                `json:"previous_digest,omitempty"`
	IssuedAtMs     int64                 `json:"issued_at_ms"`
	ExpiresAtMs    int64                 `json:"expires_at_ms"`
	Policy         CapabilityCardPolicy  `json:"policy"`
	Capabilities   []CapabilityCardEntry `json:"capabilities"`
	Key            *CapabilityKey        `json:"key,omitempty"`
	Signature      string                `json:"signature,omitempty"`
}

type CapabilityCardFieldChange struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type CapabilityCardCapabilityChange struct {
	SkillID string              `json:"skill_id"`
	Fields  []string            `json:"fields"`
	Before  CapabilityCardEntry `json:"before"`
	After   CapabilityCardEntry `json:"after"`
}

type CapabilityCardDiff struct {
	FromVersion   int64                            `json:"from_version"`
	ToVersion     int64                            `json:"to_version"`
	FromDigest    string                           `json:"from_digest"`
	ToDigest      string                           `json:"to_digest"`
	ChangedAtMs   int64                            `json:"changed_at_ms"`
	Added         []CapabilityCardEntry            `json:"added,omitempty"`
	Removed       []CapabilityCardEntry            `json:"removed,omitempty"`
	Changed       []CapabilityCardCapabilityChange `json:"changed,omitempty"`
	PolicyChanges []CapabilityCardFieldChange      `json:"policy_changes,omitempty"`
	RenewalOnly   bool                             `json:"renewal_only"`
}

type capabilityCardPointer struct {
	Version       int64  `json:"version"`
	Digest        string `json:"digest"`
	ContentDigest string `json:"content_digest"`
	ExpiresAtMs   int64  `json:"expires_at_ms"`
}

type capabilityCardPayload struct {
	Policy       CapabilityCardPolicy  `json:"policy"`
	Capabilities []CapabilityCardEntry `json:"capabilities"`
}

func cardCurrentKey(peerID string) string {
	return "bridge:card_current:" + peerID
}

func cardSnapshotKey(peerID string, version int64) string {
	return "bridge:card:" + peerID + ":" + strconv.FormatInt(version, 10)
}

func capabilityCardDigest(card *CapabilityCard) (string, error) {
	cp := *card
	cp.Signature = ""
	cp.CardDigest = ""
	cp.IssuedAtMs = 0
	cp.ExpiresAtMs = 0
	raw, err := json.Marshal(cp)
	if err != nil {
		return "", err
	}
	return sign.DigestJSON(raw)
}

func cardContentDigest(policy CapabilityCardPolicy, caps []CapabilityCardEntry) string {
	raw, err := json.Marshal(capabilityCardPayload{Policy: policy, Capabilities: caps})
	if err != nil {
		return ""
	}
	d, derr := sign.DigestJSON(raw)
	if derr != nil {
		return ""
	}
	return d
}

func minSensitivityValue(a, b string) string {
	na := normalizeSensitivity(a)
	nb := normalizeSensitivity(b)
	if sensitivityRank(na) <= sensitivityRank(nb) {
		return na
	}
	return nb
}

func (b *Bridge) cardPolicyForPeerLocked(peerCfg config.BridgePeerConfig) CapabilityCardPolicy {
	depts := append([]string(nil), peerCfg.AllowedDepts...)
	maxHops := b.bc.Federation.DefaultMaxHops
	if maxHops <= 0 {
		maxHops = 1
	}
	return CapabilityCardPolicy{
		MaxSensitivity:         minSensitivityValue(b.bc.DelegateMaxSensitivity, peerCfg.MaxSensitivity),
		AllowedDepts:           depts,
		MaxHops:                maxHops,
		AllowSubdelegation:     b.bc.Federation.AllowSubdelegation,
		ApprovalModel:          "local-governance",
		DelegateMaxSensitivity: normalizeSensitivity(b.bc.DelegateMaxSensitivity),
	}
}

func (b *Bridge) activeOutboundGrantsLocked(peerID string, nowMs int64) []hub.CapabilityGrant {
	out := []hub.CapabilityGrant{}
	for id, g := range b.grants {
		if b.expireGrantLocked(&g, nowMs) {
			b.grants[id] = g
		}
		if g.PeerID != peerID || normalizeGrantDirection(g.Direction) != GrantDirectionOutbound {
			continue
		}
		if g.State != GrantStateActive {
			continue
		}
		if g.ExpiresAtMs > 0 && nowMs >= g.ExpiresAtMs {
			continue
		}
		out = append(out, g)
	}
	return out
}

func (b *Bridge) cardEntryForGrantLocked(g hub.CapabilityGrant, nowMs int64) (*CapabilityCardEntry, string, bool) {
	info, sk, found := b.findSkillRuntime(g.SkillID, "")
	if !found {
		return nil, "", false
	}
	if normalizeDomainName(sk.System) != g.Domain || !versionSatisfies(g.VersionConstraint, sk.Version) {
		return nil, "", false
	}
	m, built := b.buildSkillManifest(info, sk, nowMs)
	if !built {
		return nil, "", false
	}
	return &CapabilityCardEntry{
		SkillID: g.SkillID, ManifestDigest: m.ManifestDigest, Domain: m.Domain,
		Sensitivity: m.Sensitivity, SideEffect: m.SideEffect, RequiresApproval: m.RequiresApproval,
	}, sk.Version, true
}

func (b *Bridge) cardEntriesForPeerLocked(peerID string, nowMs int64) []CapabilityCardEntry {
	entries := map[string]*CapabilityCardEntry{}
	for _, g := range b.activeOutboundGrantsLocked(peerID, nowMs) {
		e, ver, ok := b.cardEntryForGrantLocked(g, nowMs)
		if !ok {
			continue
		}
		cur := entries[g.SkillID]
		if cur == nil {
			cur = e
			entries[g.SkillID] = cur
		}
		if !containsString(cur.Versions, ver) {
			cur.Versions = append(cur.Versions, ver)
		}
	}
	out := make([]CapabilityCardEntry, 0, len(entries))
	for _, e := range entries {
		sort.Strings(e.Versions)
		out = append(out, *e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SkillID != out[j].SkillID {
			return out[i].SkillID < out[j].SkillID
		}
		return out[i].Domain < out[j].Domain
	})
	return out
}

func (b *Bridge) loadCardSnapshot(peerID string, version int64) (*CapabilityCard, bool) {
	raw, ok := b.kvGet(cardSnapshotKey(peerID, version))
	if !ok {
		return nil, false
	}
	var card CapabilityCard
	if json.Unmarshal([]byte(raw), &card) != nil || card.CardDigest == "" {
		return nil, false
	}
	return &card, true
}

func (b *Bridge) cardForPeerLocked(peerID string, peerCfg config.BridgePeerConfig, nowMs int64) (*CapabilityCard, error) {
	b.ensureGrantsLoadedLocked()
	policy := b.cardPolicyForPeerLocked(peerCfg)
	caps := b.cardEntriesForPeerLocked(peerID, nowMs)
	contentDigest := cardContentDigest(policy, caps)
	var cur capabilityCardPointer
	rawCur, hasCur := b.kvGet(cardCurrentKey(peerID))
	if hasCur {
		_ = json.Unmarshal([]byte(rawCur), &cur)
	}
	if hasCur && cur.Version > 0 && cur.ContentDigest == contentDigest && nowMs < cur.ExpiresAtMs {
		if snap, ok := b.loadCardSnapshot(peerID, cur.Version); ok {
			return snap, nil
		}
	}
	version := int64(1)
	prevDigest := ""
	if hasCur && cur.Version > 0 {
		version = cur.Version + 1
		prevDigest = cur.Digest
	}
	card := &CapabilityCard{
		Schema: SchemaCapabilityCard, CoreID: b.cfg.CoreID, BridgeID: b.bc.BridgeID,
		CardVersion: version, PreviousDigest: prevDigest,
		IssuedAtMs: nowMs, ExpiresAtMs: nowMs + b.manifestTTLMs(),
		Policy: policy, Capabilities: caps,
	}
	card.Key = capabilityKey(b, b.bc.BridgeID)
	digest, err := capabilityCardDigest(card)
	if err != nil {
		return nil, err
	}
	card.CardDigest = digest
	card.Signature = base64.StdEncoding.EncodeToString(b.keyPair().Sign([]byte(digest)))
	_ = b.kvPutJSON(cardSnapshotKey(peerID, version), card)
	_ = b.kvPutJSON(cardCurrentKey(peerID), capabilityCardPointer{
		Version: version, Digest: digest, ContentDigest: contentDigest, ExpiresAtMs: card.ExpiresAtMs,
	})
	b.auditAdmin("system:bridge", "bridge_capability_card_issued", map[string]string{
		"peer_id": peerID, "card_version": strconv.FormatInt(version, 10),
		"card_digest": digest, "previous_digest": prevDigest,
	})
	return card, nil
}

func (b *Bridge) capabilityCardForPeer(peerID string) (*CapabilityCard, error) {
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if !b.bc.Federation.Enabled {
		return nil, adminErr(http.StatusNotFound, "not_found", "bridge federation is not enabled")
	}
	pr := b.peerByID(peerID)
	if pr == nil {
		return nil, adminErr(http.StatusNotFound, "not_found", "bridge peer not found: "+peerID)
	}
	return b.cardForPeerLocked(peerID, pr.config(), b.nowMs())
}

func (b *Bridge) handleCapabilityCard(w http.ResponseWriter, r *http.Request) {
	pr, _, ok := b.requirePeer(w, r)
	if !ok {
		return
	}
	card, err := b.capabilityCardForPeer(pr.config().PeerID)
	if err != nil {
		writeBridgeError(w, http.StatusInternalServerError, ErrInternal, "capability card unavailable")
		return
	}
	writeBridgeJSON(w, http.StatusOK, card)
}

func cardEntryChangedFields(oe, ne CapabilityCardEntry) []string {
	fields := []string{}
	if oe.Domain != ne.Domain {
		fields = append(fields, "domain")
	}
	if strings.Join(oe.Versions, ",") != strings.Join(ne.Versions, ",") {
		fields = append(fields, "versions")
	}
	if oe.ManifestDigest != ne.ManifestDigest {
		fields = append(fields, "manifest_digest")
	}
	if oe.Sensitivity != ne.Sensitivity {
		fields = append(fields, "sensitivity")
	}
	if oe.SideEffect != ne.SideEffect {
		fields = append(fields, "side_effect")
	}
	if oe.RequiresApproval != ne.RequiresApproval {
		fields = append(fields, "requires_approval")
	}
	return fields
}

func cardPolicyChanges(prev, next CapabilityCardPolicy) []CapabilityCardFieldChange {
	pairs := [][3]string{
		{"max_sensitivity", prev.MaxSensitivity, next.MaxSensitivity},
		{"allowed_depts", strings.Join(prev.AllowedDepts, ","), strings.Join(next.AllowedDepts, ",")},
		{"max_hops", strconv.Itoa(prev.MaxHops), strconv.Itoa(next.MaxHops)},
		{"allow_subdelegation", strconv.FormatBool(prev.AllowSubdelegation), strconv.FormatBool(next.AllowSubdelegation)},
		{"approval_model", prev.ApprovalModel, next.ApprovalModel},
		{"delegate_max_sensitivity", prev.DelegateMaxSensitivity, next.DelegateMaxSensitivity},
	}
	out := []CapabilityCardFieldChange{}
	for _, p := range pairs {
		if p[1] != p[2] {
			out = append(out, CapabilityCardFieldChange{Field: p[0], Before: p[1], After: p[2]})
		}
	}
	return out
}

func buildCapabilityCardDiff(prev, next *CapabilityCard, nowMs int64) *CapabilityCardDiff {
	diff := &CapabilityCardDiff{
		FromVersion: prev.CardVersion, ToVersion: next.CardVersion,
		FromDigest: prev.CardDigest, ToDigest: next.CardDigest, ChangedAtMs: nowMs,
	}
	oldCaps := map[string]CapabilityCardEntry{}
	for _, e := range prev.Capabilities {
		oldCaps[e.SkillID] = e
	}
	newCaps := map[string]CapabilityCardEntry{}
	for _, e := range next.Capabilities {
		newCaps[e.SkillID] = e
	}
	for id, ne := range newCaps {
		oe, ok := oldCaps[id]
		if !ok {
			diff.Added = append(diff.Added, ne)
			continue
		}
		if fields := cardEntryChangedFields(oe, ne); len(fields) > 0 {
			diff.Changed = append(diff.Changed, CapabilityCardCapabilityChange{SkillID: id, Fields: fields, Before: oe, After: ne})
		}
	}
	for id, oe := range oldCaps {
		if _, ok := newCaps[id]; !ok {
			diff.Removed = append(diff.Removed, oe)
		}
	}
	sort.SliceStable(diff.Added, func(i, j int) bool { return diff.Added[i].SkillID < diff.Added[j].SkillID })
	sort.SliceStable(diff.Removed, func(i, j int) bool { return diff.Removed[i].SkillID < diff.Removed[j].SkillID })
	sort.SliceStable(diff.Changed, func(i, j int) bool { return diff.Changed[i].SkillID < diff.Changed[j].SkillID })
	diff.PolicyChanges = cardPolicyChanges(prev.Policy, next.Policy)
	diff.RenewalOnly = len(diff.Added) == 0 && len(diff.Removed) == 0 && len(diff.Changed) == 0 && len(diff.PolicyChanges) == 0
	return diff
}

func VerifyCapabilityCard(pub ed25519.PublicKey, card *CapabilityCard, coreID, bridgeID string, nowMs int64) (string, string) {
	if card == nil {
		return "", "card_missing"
	}
	if card.Schema != SchemaCapabilityCard {
		return "", "schema_invalid"
	}
	if card.CoreID != coreID || card.BridgeID != bridgeID {
		return "", "identity_mismatch"
	}
	if card.CardVersion <= 0 {
		return "", "card_version_invalid"
	}
	if card.ExpiresAtMs <= 0 || nowMs >= card.ExpiresAtMs {
		return "", "card_expired"
	}
	if !capabilityKeyMatches(card.Key, pub, bridgeID) {
		return "", "key_mismatch"
	}
	digest, err := capabilityCardDigest(card)
	if err != nil || digest != card.CardDigest {
		return "", "digest_mismatch"
	}
	if reason := verifyCapabilitySignature(pub, digest, card.Signature); reason != "" {
		return "", reason
	}
	return digest, ""
}
