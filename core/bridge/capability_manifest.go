package bridge

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"agentos/core/registry"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	SchemaCapabilityManifest = "bridge.capability.manifest.v1"
	SchemaCapabilityCard     = "bridge.capability.card.v1"
	CapManifestV1            = "cap.manifest.v1"
	CapCardV1                = "cap.card.v1"
	DelegEnvelopeV2          = "deleg.envelope.v2"
	DelegMultihopV1          = "deleg.multihop.v1"
	DelegCorrelationV1       = "deleg.correlation.v1"
	ErrCardInvalid           = "ERR_BRIDGE_CARD_INVALID"
)

const (
	manifestMaxIntentBytes  = 16384
	manifestMaxContextBytes = 32768
	manifestMaxDeadlineMs   = 600000
	defaultCapabilityTTLMs  = 86400000
)

type CapabilityKey struct {
	Alg       string `json:"alg"`
	KeyID     string `json:"key_id"`
	PublicKey string `json:"public_key"`
}

type CapabilityManifestLimits struct {
	MaxIntentBytes  int `json:"max_intent_bytes"`
	MaxContextBytes int `json:"max_context_bytes"`
	MaxDeadlineMs   int `json:"max_deadline_ms"`
}

type CapabilityManifest struct {
	Schema           string                    `json:"schema"`
	CoreID           string                    `json:"core_id"`
	BridgeID         string                    `json:"bridge_id"`
	SkillID          string                    `json:"skill_id"`
	Version          string                    `json:"version"`
	ManifestDigest   string                    `json:"manifest_digest"`
	Purpose          string                    `json:"purpose,omitempty"`
	System           string                    `json:"system,omitempty"`
	Domain           string                    `json:"domain,omitempty"`
	Sensitivity      string                    `json:"sensitivity,omitempty"`
	SideEffect       string                    `json:"side_effect,omitempty"`
	RequiresApproval bool                      `json:"requires_approval"`
	BoundTools       []string                  `json:"bound_tools,omitempty"`
	InputsSchema     json.RawMessage           `json:"inputs_schema,omitempty"`
	OutputsSchema    json.RawMessage           `json:"outputs_schema,omitempty"`
	Limits           *CapabilityManifestLimits `json:"limits,omitempty"`
	IssuedAtMs       int64                     `json:"issued_at_ms"`
	ExpiresAtMs      int64                     `json:"expires_at_ms"`
	Key              *CapabilityKey            `json:"key,omitempty"`
	Signature        string                    `json:"signature,omitempty"`
}

func capabilityKey(b *Bridge, bridgeID string) *CapabilityKey {
	return &CapabilityKey{Alg: "ed25519", KeyID: bridgeID, PublicKey: sign.EncodePublicKey(b.keyPair().Public)}
}

func capabilityManifestDigest(m *CapabilityManifest) (string, error) {
	cp := *m
	cp.Signature = ""
	cp.ManifestDigest = ""
	cp.IssuedAtMs = 0
	cp.ExpiresAtMs = 0
	raw, err := json.Marshal(cp)
	if err != nil {
		return "", err
	}
	return sign.DigestJSON(raw)
}

func signCapabilityManifest(b *Bridge, m *CapabilityManifest) error {
	m.Key = capabilityKey(b, b.bc.BridgeID)
	digest, err := capabilityManifestDigest(m)
	if err != nil {
		return err
	}
	m.ManifestDigest = digest
	m.Signature = base64.StdEncoding.EncodeToString(b.keyPair().Sign([]byte(digest)))
	return nil
}

func capabilityKeyMatches(key *CapabilityKey, pub ed25519.PublicKey, bridgeID string) bool {
	return key != nil && strings.ToLower(strings.TrimSpace(key.Alg)) == "ed25519" &&
		key.KeyID == bridgeID && key.PublicKey == sign.EncodePublicKey(pub)
}

func verifyCapabilitySignature(pub ed25519.PublicKey, digest, sig string) string {
	sigRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig))
	if err != nil || len(sigRaw) != ed25519.SignatureSize {
		return "signature_malformed"
	}
	if !sign.Verify(pub, []byte(digest), sigRaw) {
		return "signature_invalid"
	}
	return ""
}

func VerifyCapabilityManifest(pub ed25519.PublicKey, m *CapabilityManifest, coreID, bridgeID string, nowMs int64) (string, string) {
	if m == nil {
		return "", "manifest_missing"
	}
	if m.Schema != SchemaCapabilityManifest {
		return "", "schema_invalid"
	}
	if m.CoreID != coreID || m.BridgeID != bridgeID {
		return "", "identity_mismatch"
	}
	if m.ExpiresAtMs > 0 && nowMs >= m.ExpiresAtMs {
		return "", "manifest_expired"
	}
	if m.SkillID == "" || m.Version == "" {
		return "", "manifest_incomplete"
	}
	if !capabilityKeyMatches(m.Key, pub, bridgeID) {
		return "", "key_mismatch"
	}
	digest, err := capabilityManifestDigest(m)
	if err != nil || digest != m.ManifestDigest {
		return "", "digest_mismatch"
	}
	if reason := verifyCapabilitySignature(pub, digest, m.Signature); reason != "" {
		return "", reason
	}
	return digest, ""
}

func normalizeDomainName(v string) string {
	d := strings.TrimSpace(v)
	if d == "" {
		return "default"
	}
	return d
}

func sideEffectName(se pb.ToolContract_SideEffect) string {
	switch se {
	case pb.ToolContract_READ_ONLY:
		return "READ_ONLY"
	case pb.ToolContract_REVERSIBLE_WRITE:
		return "REVERSIBLE_WRITE"
	case pb.ToolContract_IRREVERSIBLE_WRITE:
		return "IRREVERSIBLE_WRITE"
	}
	return "IRREVERSIBLE_WRITE"
}

func sideEffectRank(name string) int {
	switch name {
	case "READ_ONLY":
		return 1
	case "REVERSIBLE_WRITE":
		return 2
	}
	return 3
}

func (b *Bridge) findSkillRuntime(skillID, version string) (*registry.TouchpointInfo, *pb.SkillIndex, bool) {
	if b.reg == nil {
		return nil, nil, false
	}
	skillID = strings.TrimSpace(skillID)
	version = strings.TrimSpace(version)
	if skillID == "" {
		return nil, nil, false
	}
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
			if sk == nil || sk.SkillId != skillID {
				continue
			}
			if version != "" && sk.Version != version {
				continue
			}
			return info, sk, true
		}
	}
	return nil, nil, false
}

func validSchemaJSON(raw string) json.RawMessage {
	raw = strings.TrimSpace(raw)
	if raw == "" || !json.Valid([]byte(raw)) {
		return nil
	}
	if raw[0] != '{' {
		return nil
	}
	return json.RawMessage(append([]byte(nil), raw...))
}

func manifestToolSummary(info *registry.TouchpointInfo, bound []string) (string, bool, json.RawMessage, json.RawMessage) {
	side := ""
	var inSchema json.RawMessage
	var outSchema json.RawMessage
	for _, name := range bound {
		if info == nil || info.Tools == nil {
			continue
		}
		tool := info.Tools[name]
		if tool == nil {
			continue
		}
		cur := sideEffectName(tool.SideEffect)
		if sideEffectRank(cur) > sideEffectRank(side) {
			side = cur
		}
		if len(inSchema) == 0 {
			inSchema = validSchemaJSON(tool.InputSchema)
		}
		if len(outSchema) == 0 {
			outSchema = validSchemaJSON(tool.OutputSchema)
		}
	}
	if side == "" {
		side = "IRREVERSIBLE_WRITE"
	}
	if len(inSchema) == 0 {
		inSchema = json.RawMessage(`{"type":"object"}`)
	}
	if len(outSchema) == 0 {
		outSchema = json.RawMessage(`{"type":"object"}`)
	}
	return side, side != "READ_ONLY", inSchema, outSchema
}

func (b *Bridge) manifestTTLMs() int64 {
	ttl := b.bc.Federation.CardTTLMs
	if ttl <= 0 {
		ttl = defaultCapabilityTTLMs
	}
	return ttl
}

func (b *Bridge) buildSkillManifest(info *registry.TouchpointInfo, sk *pb.SkillIndex, nowMs int64) (*CapabilityManifest, bool) {
	if info == nil || sk == nil {
		return nil, false
	}
	domain := normalizeDomainName(sk.System)
	sens := strings.TrimSpace(sk.Sensitivity)
	if sens == "" {
		sens = "S3"
	}
	bound := append([]string(nil), sk.BoundTools...)
	sort.Strings(bound)
	side, reqApproval, inSchema, outSchema := manifestToolSummary(info, bound)
	m := &CapabilityManifest{
		Schema: SchemaCapabilityManifest, CoreID: b.cfg.CoreID, BridgeID: b.bc.BridgeID,
		SkillID: sk.SkillId, Version: sk.Version, Purpose: sk.Purpose,
		System: domain, Domain: domain, Sensitivity: sens,
		SideEffect: side, RequiresApproval: reqApproval, BoundTools: bound,
		InputsSchema: inSchema, OutputsSchema: outSchema,
		Limits: &CapabilityManifestLimits{
			MaxIntentBytes: manifestMaxIntentBytes, MaxContextBytes: manifestMaxContextBytes, MaxDeadlineMs: manifestMaxDeadlineMs,
		},
		IssuedAtMs: nowMs, ExpiresAtMs: nowMs + b.manifestTTLMs(),
	}
	if err := signCapabilityManifest(b, m); err != nil {
		return nil, false
	}
	return m, true
}

func (b *Bridge) activeOutboundGrantAllows(peerID, domain, skillID, version string, nowMs int64) bool {
	if !b.bc.Federation.Enabled || !b.peerGrantsMode(peerID) {
		return false
	}
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	b.ensureGrantsLoadedLocked()
	for id, g := range b.grants {
		if b.expireGrantLocked(&g, nowMs) {
			b.grants[id] = g
		}
		if g.PeerID != peerID || normalizeGrantDirection(g.Direction) != GrantDirectionOutbound {
			continue
		}
		if g.Domain != domain || g.SkillID != skillID || g.State != GrantStateActive {
			continue
		}
		if g.ExpiresAtMs > 0 && nowMs >= g.ExpiresAtMs {
			continue
		}
		if versionSatisfies(g.VersionConstraint, version) {
			return true
		}
	}
	return false
}

func (b *Bridge) manifestExposureAllowed(peerID, domain, skillID, version string, nowMs int64) bool {
	if b.peerGrantsMode(peerID) {
		return b.activeOutboundGrantAllows(peerID, domain, skillID, version, nowMs)
	}
	return b.delegateSkillAllowed(skillID)
}

func manifestSkillFromPath(sub string) (string, bool) {
	rest := strings.TrimPrefix(sub, "capabilities/")
	if !strings.HasSuffix(rest, "/manifest") {
		return "", false
	}
	skill := strings.TrimSuffix(rest, "/manifest")
	if skill == "" || strings.Contains(skill, "/") {
		return "", false
	}
	return skill, true
}

func (b *Bridge) denyManifest(w http.ResponseWriter, peerID, skillID, reason string) {
	b.auditPeer("bridge_capability_manifest_denied", peerID, "skill_id="+truncate(skillID, 128)+" reason="+reason)
	writeBridgeReasonError(w, http.StatusNotFound, ErrCapabilityDenied, "capability_unavailable", "capability manifest unavailable")
}

func (b *Bridge) handleCapabilityManifest(w http.ResponseWriter, r *http.Request, sub string) {
	pr, _, ok := b.requirePeer(w, r)
	if !ok {
		return
	}
	peerID := pr.config().PeerID
	skillID, good := manifestSkillFromPath(sub)
	if !good {
		b.denyManifest(w, peerID, "", "bad_path")
		return
	}
	version := strings.TrimSpace(r.URL.Query().Get("version"))
	info, sk, found := b.findSkillRuntime(skillID, version)
	if !found {
		b.denyManifest(w, peerID, skillID, "not_found")
		return
	}
	domain := normalizeDomainName(sk.System)
	nowMs := b.nowMs()
	if !b.manifestExposureAllowed(peerID, domain, skillID, sk.Version, nowMs) {
		b.denyManifest(w, peerID, skillID, "not_exposed")
		return
	}
	m, built := b.buildSkillManifest(info, sk, nowMs)
	if !built {
		b.denyManifest(w, peerID, skillID, "build_failed")
		return
	}
	writeBridgeJSON(w, http.StatusOK, m)
}

func (b *Bridge) liveManifestDigest(skillID, version string) (string, bool) {
	info, sk, found := b.findSkillRuntime(skillID, version)
	if !found {
		return "", false
	}
	m, built := b.buildSkillManifest(info, sk, b.nowMs())
	if !built {
		return "", false
	}
	return m.ManifestDigest, true
}
