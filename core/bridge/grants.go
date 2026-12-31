package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/core/store"
)

const (
	GrantDirectionOutbound    = "outbound_expose"
	GrantDirectionInbound     = "inbound_use"
	GrantStatePendingApproval = "pending_approval"
	GrantStateActive          = "active"
	GrantStateSuspended       = "suspended"
	GrantStateRevoked         = "revoked"
	GrantStateRejected        = "rejected"
	GrantStateExpired         = "expired"
	FederationModeLegacy      = "legacy"
	FederationModeGrants      = "grants"
)

type CapabilityGrant = hub.CapabilityGrant
type CapabilityGrantInput = hub.CapabilityGrantInput
type CapabilityGrantPatch = hub.CapabilityGrantPatch
type CapabilityGrantDecisionItem = hub.CapabilityGrantDecisionItem

type GrantDecision struct {
	Allowed      bool
	Mode         string
	Reason       string
	LocalGrantID string
	PeerGrantID  string
}

type semVersion struct {
	major int
	minor int
	patch int
	pre   string
}

type versionTerm struct {
	op  string
	ver semVersion
}

func normalizeGrantDirection(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case GrantDirectionOutbound, "egress":
		return GrantDirectionOutbound
	case GrantDirectionInbound, "ingress":
		return GrantDirectionInbound
	}
	return ""
}

func peerGrantDirection(localDirection string) string {
	switch normalizeGrantDirection(localDirection) {
	case GrantDirectionOutbound:
		return GrantDirectionInbound
	case GrantDirectionInbound:
		return GrantDirectionOutbound
	}
	return ""
}

func validGrantToken(v string) bool {
	if v == "" || len(v) > 128 {
		return false
	}
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' || r == ':' {
			continue
		}
		return false
	}
	return true
}

func validGrantDigest(v string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	if !strings.HasPrefix(v, "sha256:") {
		return false
	}
	hexPart := strings.TrimPrefix(v, "sha256:")
	if len(hexPart) < 16 || len(hexPart) > 128 {
		return false
	}
	for _, r := range hexPart {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') {
			continue
		}
		return false
	}
	return true
}

func parseSemVersion(v string) (semVersion, bool) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	if v == "" {
		return semVersion{}, false
	}
	pre := ""
	core := v
	if i := strings.IndexByte(v, '-'); i >= 0 {
		core = v[:i]
		pre = v[i+1:]
		if pre == "" || strings.ContainsAny(pre, "*? ") {
			return semVersion{}, false
		}
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return semVersion{}, false
	}
	vals := make([]int, 3)
	for i, p := range parts {
		if p == "" {
			return semVersion{}, false
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return semVersion{}, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return semVersion{}, false
		}
		vals[i] = n
	}
	return semVersion{major: vals[0], minor: vals[1], patch: vals[2], pre: pre}, true
}

func compareSemVersion(a, b semVersion) int {
	if a.major != b.major {
		if a.major < b.major {
			return -1
		}
		return 1
	}
	if a.minor != b.minor {
		if a.minor < b.minor {
			return -1
		}
		return 1
	}
	if a.patch != b.patch {
		if a.patch < b.patch {
			return -1
		}
		return 1
	}
	if a.pre == b.pre {
		return 0
	}
	if a.pre == "" {
		return 1
	}
	if b.pre == "" {
		return -1
	}
	if a.pre < b.pre {
		return -1
	}
	return 1
}

func parseVersionConstraint(s string) ([]versionTerm, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, errors.New("version_constraint is required")
	}
	if strings.ContainsAny(s, "*?^~") {
		return nil, errors.New("version_constraint wildcards are not allowed")
	}
	s = strings.ReplaceAll(s, ",", " ")
	fields := strings.Fields(s)
	if len(fields) == 0 || len(fields) > 8 {
		return nil, errors.New("version_constraint must use semver (e.g. =1.0.0 or >=1.0.0 <2.0.0)")
	}
	out := make([]versionTerm, 0, len(fields))
	for _, f := range fields {
		term, ok := parseVersionTerm(f)
		if !ok {
			return nil, errors.New("version_constraint must use semver (e.g. =1.0.0 or >=1.0.0 <2.0.0)")
		}
		out = append(out, term)
	}
	return out, nil
}

func parseVersionTerm(f string) (versionTerm, bool) {
	op := "="
	rest := f
	switch {
	case strings.HasPrefix(f, ">="):
		op, rest = ">=", f[2:]
	case strings.HasPrefix(f, "<="):
		op, rest = "<=", f[2:]
	case strings.HasPrefix(f, ">"):
		op, rest = ">", f[1:]
	case strings.HasPrefix(f, "<"):
		op, rest = "<", f[1:]
	case strings.HasPrefix(f, "="):
		op, rest = "=", f[1:]
	}
	rest = strings.TrimSpace(rest)
	if rest == "" || strings.EqualFold(rest, "x") || strings.ContainsAny(rest, "*?") {
		return versionTerm{}, false
	}
	v, ok := parseSemVersion(rest)
	if !ok {
		return versionTerm{}, false
	}
	return versionTerm{op: op, ver: v}, true
}

func versionSatisfies(constraint, version string) bool {
	terms, err := parseVersionConstraint(constraint)
	if err != nil {
		return false
	}
	v, ok := parseSemVersion(version)
	if !ok {
		return false
	}
	for _, t := range terms {
		c := compareSemVersion(v, t.ver)
		switch t.op {
		case "=":
			if c != 0 {
				return false
			}
		case ">=":
			if c < 0 {
				return false
			}
		case "<=":
			if c > 0 {
				return false
			}
		case ">":
			if c <= 0 {
				return false
			}
		case "<":
			if c >= 0 {
				return false
			}
		}
	}
	return true
}

func grantSensitivityCap(bc config.BridgeConfig, peer config.BridgePeerConfig) string {
	cap := strings.ToUpper(strings.TrimSpace(bc.DelegateMaxSensitivity))
	if !validSensitivityValue(cap) {
		cap = strings.ToUpper(strings.TrimSpace(bc.MaxSensitivity))
	}
	if !validSensitivityValue(cap) {
		cap = "S1"
	}
	ps := strings.ToUpper(strings.TrimSpace(peer.MaxSensitivity))
	if validSensitivityValue(ps) && sensitivityRank(ps) < sensitivityRank(cap) {
		cap = ps
	}
	return cap
}

func validateGrantSensitivity(bc config.BridgeConfig, peer config.BridgePeerConfig, raw string) (string, error) {
	cap := grantSensitivityCap(bc, peer)
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" {
		v = cap
	}
	if !validSensitivityValue(v) {
		return "", adminErr(http.StatusBadRequest, "bad_request", "max_sensitivity must be S0, S1, S2 or S3")
	}
	if sensitivityRank(v) > sensitivityRank(cap) {
		return "", adminErr(http.StatusBadRequest, "bad_request", "max_sensitivity exceeds bridge cap "+cap)
	}
	return v, nil
}

func grantRequesterDepts(peer config.BridgePeerConfig, direction string, in []string) ([]string, error) {
	if direction != GrantDirectionOutbound {
		return nil, nil
	}
	if in == nil {
		return normalizeDepts(peer.AllowedDepts), nil
	}
	out := normalizeDepts(in)
	for _, d := range out {
		if !validDeptToken(d) {
			return nil, adminErr(http.StatusBadRequest, "bad_request", "allowed_requester_depts contains invalid department identifier")
		}
	}
	return out, nil
}

func applyOutboundGrantDefaults(bc config.BridgeConfig, g *hub.CapabilityGrant, in hub.CapabilityGrantInput) error {
	if strings.TrimSpace(bc.DelegateDept) == "" || len(bc.DelegateScope) == 0 {
		return adminErr(http.StatusBadRequest, "bad_request", "delegate_dept and delegate_scope must be configured for outbound exposure grants")
	}
	dept := strings.TrimSpace(in.LocalDept)
	if dept == "" {
		dept = strings.TrimSpace(bc.DelegateDept)
	}
	if !validDeptToken(dept) {
		return adminErr(http.StatusBadRequest, "bad_request", "local_dept is invalid")
	}
	g.LocalDept = dept
	g.Budget = nil
	g.AllowSubdelegation = false
	g.MaxHops = 1
	return nil
}

func applyInboundGrantDefaults(g *hub.CapabilityGrant, in hub.CapabilityGrantInput) error {
	g.LocalDept = ""
	g.AllowedRequesterDepts = nil
	budget := in.Budget
	if budget == nil {
		budget = &hub.CapabilityGrantBudget{Owner: "target_core"}
	}
	owner := strings.ToLower(strings.TrimSpace(budget.Owner))
	if owner == "" {
		owner = "target_core"
	}
	if owner != "target_core" && owner != "origin_core" {
		return adminErr(http.StatusBadRequest, "bad_request", "budget.owner must be target_core or origin_core")
	}
	if budget.MaxSteps < 0 || budget.MaxSteps > 100 {
		return adminErr(http.StatusBadRequest, "bad_request", "budget.max_steps must be between 0 and 100")
	}
	g.Budget = &hub.CapabilityGrantBudget{Owner: owner, MaxSteps: budget.MaxSteps}
	hops := in.MaxHops
	if hops == 0 {
		hops = 1
	}
	if hops < 1 || hops > 3 {
		return adminErr(http.StatusBadRequest, "bad_request", "max_hops must be between 1 and 3")
	}
	if in.AllowSubdelegation && hops < 2 {
		return adminErr(http.StatusBadRequest, "bad_request", "allow_subdelegation requires max_hops >= 2")
	}
	g.AllowSubdelegation = in.AllowSubdelegation
	g.MaxHops = hops
	return nil
}

func normalizeGrantInput(in hub.CapabilityGrantInput) (string, string, string, string, error) {
	direction := normalizeGrantDirection(in.Direction)
	if direction == "" {
		return "", "", "", "", adminErr(http.StatusBadRequest, "bad_request", "direction must be outbound_expose or inbound_use")
	}
	domain := strings.TrimSpace(in.Domain)
	if !validGrantToken(domain) || strings.ContainsAny(domain, "*?") {
		return "", "", "", "", adminErr(http.StatusBadRequest, "bad_request", "domain is required and must not contain wildcards")
	}
	skill := strings.TrimSpace(in.SkillID)
	if !validGrantToken(skill) || strings.ContainsAny(skill, "*?") {
		return "", "", "", "", adminErr(http.StatusBadRequest, "bad_request", "skill_id is required and must not contain wildcards")
	}
	constraint := strings.TrimSpace(in.VersionConstraint)
	if _, err := parseVersionConstraint(constraint); err != nil {
		return "", "", "", "", adminErr(http.StatusBadRequest, "bad_request", err.Error())
	}
	return direction, domain, skill, constraint, nil
}

func validateGrantExtras(in hub.CapabilityGrantInput, direction, domain, skillSystem string, skillFound bool, nowMs int64) (string, error) {
	if direction == GrantDirectionOutbound && skillFound && skillSystem != "" && !strings.EqualFold(domain, skillSystem) {
		return "", adminErr(http.StatusBadRequest, "bad_request", "domain does not match skill metadata system")
	}
	digest := strings.TrimSpace(in.ManifestDigest)
	if digest != "" && !validGrantDigest(digest) {
		return "", adminErr(http.StatusBadRequest, "bad_request", "manifest_digest must be sha256:<hex>")
	}
	if in.ExpiresAtMs < 0 || (in.ExpiresAtMs > 0 && in.ExpiresAtMs <= nowMs) {
		return "", adminErr(http.StatusBadRequest, "bad_request", "expires_at_ms must be in the future")
	}
	return digest, nil
}

func buildGrantFromInput(bc config.BridgeConfig, peer config.BridgePeerConfig, in hub.CapabilityGrantInput, actor string, nowMs int64, skillSystem, skillVersion string, skillFound bool) (hub.CapabilityGrant, error) {
	direction, domain, skill, constraint, err := normalizeGrantInput(in)
	if err != nil {
		return hub.CapabilityGrant{}, err
	}
	digest, err := validateGrantExtras(in, direction, domain, skillSystem, skillFound, nowMs)
	if err != nil {
		return hub.CapabilityGrant{}, err
	}
	maxSens, err := validateGrantSensitivity(bc, peer, in.MaxSensitivity)
	if err != nil {
		return hub.CapabilityGrant{}, err
	}
	reqDepts, err := grantRequesterDepts(peer, direction, in.AllowedRequesterDepts)
	if err != nil {
		return hub.CapabilityGrant{}, err
	}
	g := hub.CapabilityGrant{
		GrantID: newGrantID(), PeerID: peer.PeerID, Direction: direction, Domain: domain,
		SkillID: skill, VersionConstraint: constraint, AllowedRequesterDepts: reqDepts,
		ManifestDigest: digest, MaxSensitivity: maxSens, State: GrantStatePendingApproval,
		RequestedBy: actor, CreatedAtMs: nowMs, UpdatedAtMs: nowMs, Revision: 1, ExpiresAtMs: in.ExpiresAtMs,
	}
	if direction == GrantDirectionOutbound {
		if err := applyOutboundGrantDefaults(bc, &g, in); err != nil {
			return hub.CapabilityGrant{}, err
		}
	} else if err := applyInboundGrantDefaults(&g, in); err != nil {
		return hub.CapabilityGrant{}, err
	}
	return g, nil
}

func newGrantID() string {
	return "cg-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
}

func newApprovalRef() string {
	return "gapr-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
}

func grantKey(peerID, direction, domain, skillID string) string {
	return peerID + "\x00" + normalizeGrantDirection(direction) + "\x00" + domain + "\x00" + skillID
}

func peerModeKey(peerID string) string {
	return "bridge:federation_mode:" + peerID
}

func isTerminalGrantState(state string) bool {
	return state == GrantStateRevoked || state == GrantStateRejected || state == GrantStateExpired
}

func (b *Bridge) ensureGrantsLoadedLocked() {
	if b.grantsLoaded {
		return
	}
	if b.grants == nil {
		b.grants = map[string]hub.CapabilityGrant{}
	}
	_ = b.st.View(func(tx *store.Tx) error {
		bk := tx.Bucket([]byte(store.BBridgeGrants))
		if bk == nil {
			return nil
		}
		return bk.ForEach(func(k, v []byte) error {
			var g hub.CapabilityGrant
			if json.Unmarshal(v, &g) == nil && g.GrantID != "" {
				b.grants[g.GrantID] = g
			}
			return nil
		})
	})
	b.grantsLoaded = true
}

func (b *Bridge) persistGrantsLocked(grants ...hub.CapabilityGrant) error {
	return b.st.Update(func(tx *store.Tx) error {
		bk := tx.Bucket([]byte(store.BBridgeGrants))
		if bk == nil {
			return errors.New("bridge: capability grants bucket missing")
		}
		for _, g := range grants {
			raw, err := json.Marshal(g)
			if err != nil {
				return err
			}
			if err := bk.Put([]byte(g.GrantID), raw); err != nil {
				return err
			}
		}
		return nil
	})
}

func (b *Bridge) persistGrantLocked(g hub.CapabilityGrant) error {
	return b.persistGrantsLocked(g)
}

func (b *Bridge) effectiveGrantState(g hub.CapabilityGrant, nowMs int64) string {
	if g.State == GrantStatePendingApproval {
		ttl := b.bc.Federation.PendingApprovalTTLMs
		if ttl > 0 && g.UpdatedAtMs > 0 && nowMs-g.UpdatedAtMs >= ttl {
			return GrantStateExpired
		}
	}
	if (g.State == GrantStateActive || g.State == GrantStateSuspended) && g.ExpiresAtMs > 0 && nowMs >= g.ExpiresAtMs {
		return GrantStateExpired
	}
	return g.State
}

func (b *Bridge) expireGrantLocked(g *hub.CapabilityGrant, nowMs int64) bool {
	eff := b.effectiveGrantState(*g, nowMs)
	if eff == g.State {
		return false
	}
	g.State = eff
	g.UpdatedAtMs = nowMs
	if err := b.persistGrantLocked(*g); err != nil {
		return false
	}
	b.auditGrant("bridge_capability_grant_expired", "system:bridge", *g, nil)
	return true
}

func (b *Bridge) keyOccupiedLocked(key, excludeID string, nowMs int64) bool {
	for id, g := range b.grants {
		if id == excludeID {
			continue
		}
		if grantKey(g.PeerID, g.Direction, g.Domain, g.SkillID) != key {
			continue
		}
		st := b.effectiveGrantState(g, nowMs)
		if st == GrantStatePendingApproval || st == GrantStateActive || st == GrantStateSuspended {
			return true
		}
	}
	return false
}

func (b *Bridge) requireFederationLocked() error {
	if !b.bc.Federation.Enabled {
		return adminErr(http.StatusBadRequest, "bad_request", "bridge federation is not enabled")
	}
	return nil
}

func (b *Bridge) requirePeerConfigLocked(peerID string) (config.BridgePeerConfig, error) {
	pr := b.peerByID(peerID)
	if pr == nil {
		return config.BridgePeerConfig{}, adminErr(http.StatusNotFound, "not_found", "bridge peer not found: "+peerID)
	}
	return pr.config(), nil
}

func (b *Bridge) FederationEnabled() bool {
	return b.bc.Federation.Enabled
}

func (b *Bridge) skillMeta(skillID string) (string, string, bool) {
	skillID = strings.TrimSpace(skillID)
	if b.reg == nil || skillID == "" {
		return "", "", false
	}
	for _, info := range b.reg.All() {
		if info == nil || info.Quarantined || !info.Connected {
			continue
		}
		for _, sk := range info.Skills {
			if sk == nil || sk.SkillId != skillID {
				continue
			}
			sys := strings.TrimSpace(sk.System)
			if sys == "" {
				sys = "default"
			}
			return sys, strings.TrimSpace(sk.Version), true
		}
	}
	return "", "", false
}

func (b *Bridge) skillDomain(skillID string) string {
	sys, _, found := b.skillMeta(skillID)
	if !found || sys == "" {
		return "default"
	}
	return sys
}

func (b *Bridge) buildGrantForPeerLocked(peerCfg config.BridgePeerConfig, in hub.CapabilityGrantInput, actor string, nowMs int64) (hub.CapabilityGrant, error) {
	sys, ver, found := b.skillMeta(strings.TrimSpace(in.SkillID))
	if sys == "" {
		sys = "default"
	}
	return buildGrantFromInput(b.bc, peerCfg, in, actor, nowMs, sys, ver, found)
}

func (b *Bridge) loadGrantForMutationLocked(peerID, grantID string, nowMs int64) (hub.CapabilityGrant, error) {
	g, ok := b.grants[grantID]
	if !ok || g.PeerID != peerID {
		return hub.CapabilityGrant{}, adminErr(http.StatusNotFound, "not_found", "capability grant not found: "+grantID)
	}
	if b.expireGrantLocked(&g, nowMs) {
		b.grants[g.GrantID] = g
	}
	return g, nil
}

func (b *Bridge) peerMode(peerID string) string {
	if !b.bc.Federation.Enabled {
		return FederationModeLegacy
	}
	if raw, ok := b.kvGet(peerModeKey(peerID)); ok {
		m := strings.ToLower(strings.TrimSpace(raw))
		if m == FederationModeLegacy || m == FederationModeGrants {
			return m
		}
	}
	if strings.ToLower(strings.TrimSpace(b.bc.Federation.DefaultMode)) == FederationModeGrants {
		return FederationModeGrants
	}
	return FederationModeLegacy
}

func (b *Bridge) PeerFederationMode(peerID string) string {
	return b.peerMode(peerID)
}

func (b *Bridge) peerGrantsMode(peerID string) bool {
	return b.peerMode(peerID) == FederationModeGrants
}

func (b *Bridge) SetPeerFederationMode(actor, peerID, mode string) (map[string]any, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "admin"
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != FederationModeLegacy && mode != FederationModeGrants {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "mode must be legacy or grants")
	}
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if err := b.requireFederationLocked(); err != nil {
		return nil, err
	}
	if _, err := b.requirePeerConfigLocked(peerID); err != nil {
		return nil, err
	}
	prev := b.peerMode(peerID)
	if perr := b.kvPut(peerModeKey(peerID), mode); perr != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "persist federation mode: "+perr.Error())
	}
	b.auditAdmin(actor, "bridge_federation_mode_changed", map[string]string{"peer_id": peerID, "mode": mode, "previous": prev})
	return map[string]any{"ok": true, "peer_id": peerID, "federation_mode": mode}, nil
}

func (b *Bridge) auditGrant(action, actor string, g hub.CapabilityGrant, extra map[string]string) {
	fields := map[string]string{
		"grant_id": g.GrantID, "peer_id": g.PeerID, "direction": g.Direction,
		"domain": g.Domain, "skill_id": g.SkillID, "version_constraint": g.VersionConstraint,
		"max_sensitivity": g.MaxSensitivity, "state": g.State, "revision": strconv.Itoa(g.Revision),
		"requested_by": g.RequestedBy,
	}
	for k, v := range extra {
		fields[k] = v
	}
	b.auditAdmin(actor, action, fields)
}

func (b *Bridge) ListCapabilityGrants(peerID, direction, state string) []hub.CapabilityGrant {
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if !b.bc.Federation.Enabled {
		return []hub.CapabilityGrant{}
	}
	b.ensureGrantsLoadedLocked()
	now := b.nowMs()
	dir := normalizeGrantDirection(direction)
	if strings.TrimSpace(direction) != "" && dir == "" {
		return []hub.CapabilityGrant{}
	}
	stFilter := strings.ToLower(strings.TrimSpace(state))
	out := []hub.CapabilityGrant{}
	for id, g := range b.grants {
		if b.expireGrantLocked(&g, now) {
			b.grants[id] = g
		}
		if !grantFilterMatch(g, strings.TrimSpace(peerID), dir, stFilter) {
			continue
		}
		out = append(out, g)
	}
	sortGrants(out)
	return out
}

func grantFilterMatch(g hub.CapabilityGrant, peerID, direction, state string) bool {
	if peerID != "" && g.PeerID != peerID {
		return false
	}
	if direction != "" && normalizeGrantDirection(g.Direction) != direction {
		return false
	}
	if state != "" && g.State != state {
		return false
	}
	return true
}

func sortGrants(grants []hub.CapabilityGrant) {
	sort.SliceStable(grants, func(i, j int) bool {
		a, b := grants[i], grants[j]
		if a.PeerID != b.PeerID {
			return a.PeerID < b.PeerID
		}
		if a.Direction != b.Direction {
			return a.Direction < b.Direction
		}
		if a.Domain != b.Domain {
			return a.Domain < b.Domain
		}
		if a.SkillID != b.SkillID {
			return a.SkillID < b.SkillID
		}
		return a.GrantID < b.GrantID
	})
}

func (b *Bridge) CreateCapabilityGrants(actor, peerID string, inputs []CapabilityGrantInput) ([]hub.CapabilityGrant, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "admin"
	}
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if err := b.requireFederationLocked(); err != nil {
		return nil, err
	}
	peerCfg, err := b.requirePeerConfigLocked(peerID)
	if err != nil {
		return nil, err
	}
	if len(inputs) == 0 {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "items must contain at least one capability grant")
	}
	if len(inputs) > 100 {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "too many capability grants in one request")
	}
	b.ensureGrantsLoadedLocked()
	now := b.nowMs()
	created := make([]hub.CapabilityGrant, 0, len(inputs))
	seenKeys := map[string]bool{}
	for _, in := range inputs {
		g, berr := b.buildGrantForPeerLocked(peerCfg, in, actor, now)
		if berr != nil {
			return nil, berr
		}
		key := grantKey(g.PeerID, g.Direction, g.Domain, g.SkillID)
		if seenKeys[key] || b.keyOccupiedLocked(key, "", now) {
			return nil, adminErr(http.StatusConflict, "conflict", "capability grant already exists for peer/direction/domain/skill: "+g.SkillID)
		}
		seenKeys[key] = true
		created = append(created, g)
	}
	if perr := b.persistGrantsLocked(created...); perr != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "persist capability grants: "+perr.Error())
	}
	for _, g := range created {
		b.grants[g.GrantID] = g
		b.auditGrant("bridge_capability_grant_requested", actor, g, map[string]string{"requested_by": actor})
	}
	return append([]hub.CapabilityGrant(nil), created...), nil
}

func applyGrantPatch(g hub.CapabilityGrant, patch CapabilityGrantPatch) hub.CapabilityGrant {
	next := g
	if patch.VersionConstraint != nil {
		next.VersionConstraint = strings.TrimSpace(*patch.VersionConstraint)
	}
	if patch.LocalDept != nil {
		next.LocalDept = strings.TrimSpace(*patch.LocalDept)
	}
	if patch.AllowedRequesterDepts != nil {
		if *patch.AllowedRequesterDepts == nil {
			next.AllowedRequesterDepts = nil
		} else {
			next.AllowedRequesterDepts = append([]string{}, (*patch.AllowedRequesterDepts)...)
		}
	}
	if patch.ManifestDigest != nil {
		next.ManifestDigest = strings.TrimSpace(*patch.ManifestDigest)
	}
	if patch.MaxSensitivity != nil {
		next.MaxSensitivity = strings.TrimSpace(*patch.MaxSensitivity)
	}
	if patch.Budget != nil {
		cp := *patch.Budget
		next.Budget = &cp
	}
	if patch.AllowSubdelegation != nil {
		next.AllowSubdelegation = *patch.AllowSubdelegation
	}
	if patch.MaxHops != nil {
		next.MaxHops = *patch.MaxHops
	}
	if patch.ExpiresAtMs != nil {
		next.ExpiresAtMs = *patch.ExpiresAtMs
	}
	return next
}

func grantInputFromGrant(g hub.CapabilityGrant) hub.CapabilityGrantInput {
	return hub.CapabilityGrantInput{
		Direction: g.Direction, Domain: g.Domain, SkillID: g.SkillID, VersionConstraint: g.VersionConstraint,
		LocalDept: g.LocalDept, AllowedRequesterDepts: g.AllowedRequesterDepts, ManifestDigest: g.ManifestDigest,
		MaxSensitivity: g.MaxSensitivity, Budget: g.Budget, AllowSubdelegation: g.AllowSubdelegation,
		MaxHops: g.MaxHops, ExpiresAtMs: g.ExpiresAtMs,
	}
}

func mergeBuiltGrantFields(dst *hub.CapabilityGrant, built hub.CapabilityGrant) {
	dst.VersionConstraint = built.VersionConstraint
	dst.LocalDept = built.LocalDept
	dst.AllowedRequesterDepts = built.AllowedRequesterDepts
	dst.ManifestDigest = built.ManifestDigest
	dst.MaxSensitivity = built.MaxSensitivity
	dst.Budget = built.Budget
	dst.AllowSubdelegation = built.AllowSubdelegation
	dst.MaxHops = built.MaxHops
	dst.ExpiresAtMs = built.ExpiresAtMs
}

func sameGrantBudget(a, b *hub.CapabilityGrantBudget) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Owner == b.Owner && a.MaxSteps == b.MaxSteps
}

func diffGrantFields(a, b hub.CapabilityGrant) string {
	parts := []string{}
	if a.VersionConstraint != b.VersionConstraint {
		parts = append(parts, "version_constraint")
	}
	if a.LocalDept != b.LocalDept {
		parts = append(parts, "local_dept")
	}
	if strings.Join(a.AllowedRequesterDepts, ",") != strings.Join(b.AllowedRequesterDepts, ",") {
		parts = append(parts, "allowed_requester_depts")
	}
	if a.ManifestDigest != b.ManifestDigest {
		parts = append(parts, "manifest_digest")
	}
	if a.MaxSensitivity != b.MaxSensitivity {
		parts = append(parts, "max_sensitivity")
	}
	if !sameGrantBudget(a.Budget, b.Budget) {
		parts = append(parts, "budget")
	}
	if a.AllowSubdelegation != b.AllowSubdelegation {
		parts = append(parts, "allow_subdelegation")
	}
	if a.MaxHops != b.MaxHops {
		parts = append(parts, "max_hops")
	}
	if a.ExpiresAtMs != b.ExpiresAtMs {
		parts = append(parts, "expires_at_ms")
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ",")
}

func (b *Bridge) UpdateCapabilityGrant(actor, peerID, grantID string, patch CapabilityGrantPatch) (hub.CapabilityGrant, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "admin"
	}
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if err := b.requireFederationLocked(); err != nil {
		return hub.CapabilityGrant{}, err
	}
	b.ensureGrantsLoadedLocked()
	now := b.nowMs()
	g, err := b.loadGrantForMutationLocked(peerID, grantID, now)
	if err != nil {
		return hub.CapabilityGrant{}, err
	}
	if isTerminalGrantState(g.State) {
		return hub.CapabilityGrant{}, adminErr(http.StatusConflict, "conflict", "capability grant is terminal (state="+g.State+")")
	}
	peerCfg, perr := b.requirePeerConfigLocked(peerID)
	if perr != nil {
		return hub.CapabilityGrant{}, perr
	}
	before := g
	next := applyGrantPatch(g, patch)
	next.RequestedBy = actor
	next.State = GrantStatePendingApproval
	next.EffectiveAtMs = 0
	next.UpdatedAtMs = now
	next.Revision = g.Revision + 1
	built, berr := b.buildGrantForPeerLocked(peerCfg, grantInputFromGrant(next), actor, now)
	if berr != nil {
		return hub.CapabilityGrant{}, berr
	}
	mergeBuiltGrantFields(&next, built)
	if perr := b.persistGrantLocked(next); perr != nil {
		return hub.CapabilityGrant{}, adminErr(http.StatusInternalServerError, "internal", "persist capability grant: "+perr.Error())
	}
	b.grants[next.GrantID] = next
	b.auditGrant("bridge_capability_grant_updated", actor, next, map[string]string{"changed": diffGrantFields(before, next), "requested_by": actor})
	return next, nil
}

func normalizeGrantDecision(decision, comment string) (string, string, error) {
	decision = strings.ToLower(strings.TrimSpace(decision))
	comment = strings.TrimSpace(comment)
	if decision == "approve" {
		decision = "approved"
	}
	if decision == "reject" {
		decision = "rejected"
	}
	if decision != "approved" && decision != "rejected" {
		return "", "", adminErr(http.StatusBadRequest, "bad_request", "decision must be approved or rejected")
	}
	if decision == "rejected" && comment == "" {
		return "", "", adminErr(http.StatusBadRequest, "bad_request", "rejection requires a non-empty reason")
	}
	return decision, comment, nil
}

func buildGrantDecision(g hub.CapabilityGrant, actor, decision, comment string, now int64) hub.CapabilityGrant {
	entry := hub.CapabilityGrantApproval{Subject: actor, Decision: decision, DecidedAtMs: now, ApprovalRef: newApprovalRef(), Revision: g.Revision, Comment: comment}
	g.Approvals = append(append([]hub.CapabilityGrantApproval(nil), g.Approvals...), entry)
	g.UpdatedAtMs = now
	if decision == "approved" {
		g.State = GrantStateActive
		g.EffectiveAtMs = now
	} else {
		g.State = GrantStateRejected
	}
	return g
}

func grantDecisionAudit(actor string, g hub.CapabilityGrant, decision, comment string) (string, map[string]string) {
	action := "bridge_capability_grant_approved"
	if decision != "approved" {
		action = "bridge_capability_grant_rejected"
	}
	extra := map[string]string{"approver": actor}
	if decision == "rejected" {
		extra["reason"] = comment
	} else if comment != "" {
		extra["comment"] = comment
	}
	return action, extra
}

func (b *Bridge) applyGrantDecisionLocked(actor string, g hub.CapabilityGrant, decision, comment string, now int64) (hub.CapabilityGrant, error) {
	next := buildGrantDecision(g, actor, decision, comment, now)
	if perr := b.persistGrantLocked(next); perr != nil {
		return hub.CapabilityGrant{}, adminErr(http.StatusInternalServerError, "internal", "persist capability grant: "+perr.Error())
	}
	b.grants[next.GrantID] = next
	action, extra := grantDecisionAudit(actor, next, decision, comment)
	b.auditGrant(action, actor, next, extra)
	return next, nil
}

func (b *Bridge) checkGrantDecisionLocked(actor, peerID, grantID, decision, comment string, now int64) (hub.CapabilityGrant, string, string, error) {
	g, err := b.loadGrantForMutationLocked(peerID, grantID, now)
	if err != nil {
		return hub.CapabilityGrant{}, "", "", err
	}
	if g.State != GrantStatePendingApproval {
		return hub.CapabilityGrant{}, "", "", adminErr(http.StatusConflict, "conflict", "capability grant is not pending approval (state="+g.State+")")
	}
	if actor == g.RequestedBy {
		return hub.CapabilityGrant{}, "", "", adminErr(http.StatusForbidden, "self_approval_forbidden", "applicant cannot approve their own capability grant")
	}
	decision, comment, derr := normalizeGrantDecision(decision, comment)
	if derr != nil {
		return hub.CapabilityGrant{}, "", "", derr
	}
	return g, decision, comment, nil
}

func (b *Bridge) DecideCapabilityGrant(actor, peerID, grantID, decision, comment string) (hub.CapabilityGrant, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return hub.CapabilityGrant{}, adminErr(http.StatusBadRequest, "bad_request", "approver subject is required")
	}
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if err := b.requireFederationLocked(); err != nil {
		return hub.CapabilityGrant{}, err
	}
	b.ensureGrantsLoadedLocked()
	now := b.nowMs()
	g, normDecision, normComment, err := b.checkGrantDecisionLocked(actor, peerID, grantID, decision, comment, now)
	if err != nil {
		return hub.CapabilityGrant{}, err
	}
	return b.applyGrantDecisionLocked(actor, g, normDecision, normComment, now)
}

func (b *Bridge) BatchDecideCapabilityGrants(actor, decision, comment string, items []hub.CapabilityGrantDecisionItem) ([]hub.CapabilityGrant, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "approver subject is required")
	}
	if len(items) == 0 {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "items must contain at least one explicit grant reference")
	}
	if len(items) > 100 {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "too many grant decisions in one request")
	}
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if err := b.requireFederationLocked(); err != nil {
		return nil, err
	}
	b.ensureGrantsLoadedLocked()
	now := b.nowMs()
	seen := map[string]bool{}
	type checkedGrant struct {
		g        hub.CapabilityGrant
		decision string
		comment  string
	}
	checked := make([]checkedGrant, 0, len(items))
	for _, it := range items {
		peerID := strings.TrimSpace(it.PeerID)
		grantID := strings.TrimSpace(it.GrantID)
		if peerID == "" || grantID == "" {
			return nil, adminErr(http.StatusBadRequest, "bad_request", "each item requires peer_id and grant_id")
		}
		key := peerID + "\x00" + grantID
		if seen[key] {
			return nil, adminErr(http.StatusBadRequest, "bad_request", "duplicate grant in batch decision")
		}
		seen[key] = true
		g, normDecision, normComment, err := b.checkGrantDecisionLocked(actor, peerID, grantID, decision, comment, now)
		if err != nil {
			return nil, err
		}
		checked = append(checked, checkedGrant{g: g, decision: normDecision, comment: normComment})
	}
	out := make([]hub.CapabilityGrant, 0, len(checked))
	for _, cg := range checked {
		out = append(out, buildGrantDecision(cg.g, actor, cg.decision, cg.comment, now))
	}
	if perr := b.persistGrantsLocked(out...); perr != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "persist capability grants: "+perr.Error())
	}
	for i, g := range out {
		b.grants[g.GrantID] = g
		action, extra := grantDecisionAudit(actor, g, checked[i].decision, checked[i].comment)
		b.auditGrant(action, actor, g, extra)
	}
	return out, nil
}

func (b *Bridge) SuspendCapabilityGrant(actor, peerID, grantID, reason string) (hub.CapabilityGrant, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "admin"
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return hub.CapabilityGrant{}, adminErr(http.StatusBadRequest, "bad_request", "suspend requires a non-empty reason")
	}
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if err := b.requireFederationLocked(); err != nil {
		return hub.CapabilityGrant{}, err
	}
	b.ensureGrantsLoadedLocked()
	now := b.nowMs()
	g, err := b.loadGrantForMutationLocked(peerID, grantID, now)
	if err != nil {
		return hub.CapabilityGrant{}, err
	}
	if g.State != GrantStateActive {
		return hub.CapabilityGrant{}, adminErr(http.StatusConflict, "conflict", "capability grant is not active (state="+g.State+")")
	}
	g.State = GrantStateSuspended
	g.UpdatedAtMs = now
	if perr := b.persistGrantLocked(g); perr != nil {
		return hub.CapabilityGrant{}, adminErr(http.StatusInternalServerError, "internal", "persist capability grant: "+perr.Error())
	}
	b.grants[g.GrantID] = g
	tasks, approvals := b.cancelGrantTasksLocked(actor, g, reason)
	b.auditGrant("bridge_capability_grant_suspended", actor, g, map[string]string{
		"reason": reason, "canceled_tasks": strconv.Itoa(tasks), "canceled_approvals": strconv.Itoa(approvals),
	})
	return g, nil
}

func (b *Bridge) ResumeCapabilityGrant(actor, peerID, grantID string) (hub.CapabilityGrant, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "admin"
	}
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if err := b.requireFederationLocked(); err != nil {
		return hub.CapabilityGrant{}, err
	}
	b.ensureGrantsLoadedLocked()
	now := b.nowMs()
	g, err := b.loadGrantForMutationLocked(peerID, grantID, now)
	if err != nil {
		return hub.CapabilityGrant{}, err
	}
	if g.State != GrantStateSuspended {
		return hub.CapabilityGrant{}, adminErr(http.StatusConflict, "conflict", "capability grant is not suspended (state="+g.State+")")
	}
	g.State = GrantStateActive
	if g.EffectiveAtMs == 0 {
		g.EffectiveAtMs = now
	}
	g.UpdatedAtMs = now
	if perr := b.persistGrantLocked(g); perr != nil {
		return hub.CapabilityGrant{}, adminErr(http.StatusInternalServerError, "internal", "persist capability grant: "+perr.Error())
	}
	b.grants[g.GrantID] = g
	b.auditGrant("bridge_capability_grant_resumed", actor, g, nil)
	return g, nil
}

func (b *Bridge) RevokeCapabilityGrant(actor, peerID, grantID, reason string) (hub.CapabilityGrant, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "admin"
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return hub.CapabilityGrant{}, adminErr(http.StatusBadRequest, "bad_request", "revoke requires a non-empty reason")
	}
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if err := b.requireFederationLocked(); err != nil {
		return hub.CapabilityGrant{}, err
	}
	b.ensureGrantsLoadedLocked()
	now := b.nowMs()
	g, err := b.loadGrantForMutationLocked(peerID, grantID, now)
	if err != nil {
		return hub.CapabilityGrant{}, err
	}
	if g.State != GrantStatePendingApproval && g.State != GrantStateActive && g.State != GrantStateSuspended {
		return hub.CapabilityGrant{}, adminErr(http.StatusConflict, "conflict", "capability grant is not revocable (state="+g.State+")")
	}
	g.State = GrantStateRevoked
	g.RevokedAtMs = now
	g.RevokeReason = reason
	g.UpdatedAtMs = now
	if perr := b.persistGrantLocked(g); perr != nil {
		return hub.CapabilityGrant{}, adminErr(http.StatusInternalServerError, "internal", "persist capability grant: "+perr.Error())
	}
	b.grants[g.GrantID] = g
	tasks, approvals := b.cancelGrantTasksLocked(actor, g, reason)
	b.auditGrant("bridge_capability_grant_revoked", actor, g, map[string]string{
		"reason": reason, "canceled_tasks": strconv.Itoa(tasks), "canceled_approvals": strconv.Itoa(approvals),
	})
	return g, nil
}

func (b *Bridge) importGrantInputLocked(peerCfg config.BridgePeerConfig, skill string) (hub.CapabilityGrantInput, string) {
	sys, ver, found := b.skillMeta(skill)
	if !found || ver == "" {
		return hub.CapabilityGrantInput{}, "skill_not_registered"
	}
	if sys == "" {
		sys = "default"
	}
	return hub.CapabilityGrantInput{
		Direction: GrantDirectionOutbound, Domain: sys, SkillID: skill, VersionConstraint: "=" + ver,
		LocalDept: b.bc.DelegateDept, AllowedRequesterDepts: append([]string(nil), peerCfg.AllowedDepts...),
		MaxSensitivity: b.bc.DelegateMaxSensitivity, MaxHops: 1,
	}, ""
}

func (b *Bridge) ImportCapabilityGrants(actor, peerID string) (map[string]any, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "admin"
	}
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if err := b.requireFederationLocked(); err != nil {
		return nil, err
	}
	peerCfg, err := b.requirePeerConfigLocked(peerID)
	if err != nil {
		return nil, err
	}
	b.ensureGrantsLoadedLocked()
	now := b.nowMs()
	created := []hub.CapabilityGrant{}
	skipped := []map[string]any{}
	seen := map[string]bool{}
	for _, raw := range b.bc.DelegateAllowedSkills {
		skill := strings.TrimSpace(raw)
		if skill == "" || seen[skill] {
			continue
		}
		seen[skill] = true
		in, reason := b.importGrantInputLocked(peerCfg, skill)
		if reason != "" {
			skipped = append(skipped, map[string]any{"skill_id": skill, "reason": reason})
			continue
		}
		g, berr := b.buildGrantForPeerLocked(peerCfg, in, actor, now)
		if berr != nil {
			skipped = append(skipped, map[string]any{"skill_id": skill, "reason": berr.Error()})
			continue
		}
		if b.keyOccupiedLocked(grantKey(g.PeerID, g.Direction, g.Domain, g.SkillID), "", now) {
			skipped = append(skipped, map[string]any{"skill_id": skill, "reason": "already_exists"})
			continue
		}
		created = append(created, g)
	}
	if len(created) > 0 {
		if perr := b.persistGrantsLocked(created...); perr != nil {
			return nil, adminErr(http.StatusInternalServerError, "internal", "persist capability grants: "+perr.Error())
		}
		for _, g := range created {
			b.grants[g.GrantID] = g
			b.auditGrant("bridge_capability_grant_requested", actor, g, map[string]string{"requested_by": actor, "imported_from": "delegate_allowed_skills"})
		}
	}
	b.auditAdmin(actor, "bridge_capability_grants_imported", map[string]string{
		"peer_id": peerID, "imported": strconv.Itoa(len(created)), "skipped": strconv.Itoa(len(skipped)),
	})
	return map[string]any{
		"ok": true, "peer_id": peerID, "imported": len(created), "skipped": len(skipped),
		"grants": created, "skipped_items": skipped,
	}, nil
}

func (b *Bridge) cancelGrantTasksLocked(actor string, g hub.CapabilityGrant, reason string) (int, int) {
	canceledTasks, canceledApprovals := 0, 0
	for _, taskID := range b.grantTaskIDsLocked(g) {
		t, ok, err := b.state.GetTask(taskID)
		if err != nil || !ok || t == nil || t.IsTerminal() {
			continue
		}
		if b.cancelTask != nil && t.WorkflowID != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, _ = b.cancelTask(ctx, t.TaskID, actor, "bridge_capability_"+g.State+": "+g.SkillID)
			cancel()
		}
		n, _ := b.gov.CancelOpenApprovalsForTask(t.TaskID, "bridge capability "+g.State+": "+g.SkillID)
		canceledApprovals += n
		b.markTaskCanceledForGrant(t, g, reason, n, actor)
		canceledTasks++
	}
	return canceledTasks, canceledApprovals
}

func (b *Bridge) grantTaskIDsLocked(g hub.CapabilityGrant) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if normalizeGrantDirection(g.Direction) == GrantDirectionOutbound {
		for _, raw := range b.kvList("bridge:deleg_in:" + g.PeerID + ":") {
			var rec delegInRecord
			if json.Unmarshal([]byte(raw), &rec) == nil && rec.Skill == g.SkillID {
				add(rec.TaskID)
			}
		}
		return out
	}
	for _, raw := range b.kvList("bridge:deleg_out:") {
		var rec delegOutRecord
		if json.Unmarshal([]byte(raw), &rec) == nil && rec.PeerID == g.PeerID && rec.TargetSkill == g.SkillID {
			add(rec.TaskID)
		}
	}
	return out
}

func (b *Bridge) markTaskCanceledForGrant(t *orchestration.TaskState, g hub.CapabilityGrant, reason string, canceledApprovals int, actor string) {
	fnow := b.nowMs()
	_, _ = b.state.UpdateTask(t.TaskID, func(cur *orchestration.TaskState) error {
		if cur.IsTerminal() {
			return nil
		}
		cur.Status = orchestration.TaskCanceled
		cur.Reason = "canceled: bridge_capability_" + g.State + ": " + g.SkillID
		cur.FinishedAtMs = fnow
		if cur.UpdatedAtMs != 0 {
			cur.UpdatedAtMs = fnow
		}
		for _, st := range cur.Steps {
			if st == nil {
				continue
			}
			switch st.Status {
			case orchestration.StepWaitingApproval, orchestration.StepDispatched, orchestration.StepAcked, orchestration.StepReconciling, orchestration.StepPending:
				st.Status = orchestration.StepFailed
				st.Outcome = "failed"
				st.Reason = "bridge_capability_" + g.State + ": " + g.SkillID
				st.FinishedAtMs = fnow
			}
		}
		return nil
	})
	_, _ = b.au.Append(audit.Record{
		EventType: audit.TypeAdmin, DeptID: t.DeptID, RequesterID: actor,
		Principal: &audit.Principal{UserID: actor, AgentID: "star-bridge"},
		TaskID:    t.TaskID, RunID: t.RunID, TouchpointID: b.bc.TouchpointID, TraceID: t.TraceID,
		Decision: "bridge_task_capability_revoked_canceled",
		Detail:   fmt.Sprintf("task=%s peer=%s skill=%s direction=%s approvals_canceled=%d reason=%s", t.TaskID, g.PeerID, g.SkillID, g.Direction, canceledApprovals, truncate(reason, 120)),
	})
}

func (b *Bridge) purgePeerFederationState(actor, peerID string) {
	b.ensureGrantsLoadedLocked()
	ids := []string{}
	for id, g := range b.grants {
		if g.PeerID == peerID {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		err := b.st.Update(func(tx *store.Tx) error {
			bk := tx.Bucket([]byte(store.BBridgeGrants))
			for _, id := range ids {
				if derr := bk.Delete([]byte(id)); derr != nil {
					return derr
				}
			}
			return nil
		})
		if err == nil {
			for _, id := range ids {
				delete(b.grants, id)
			}
			b.auditAdmin(actor, "bridge_capability_grants_removed", map[string]string{"peer_id": peerID, "count": strconv.Itoa(len(ids))})
		}
	}
	_ = b.kvDelete(peerModeKey(peerID))
	delete(b.peerDeclared, peerID)
	b.purgePeerManifestCache(peerID)
}

func grantMatches(g hub.CapabilityGrant, direction, version, requesterDept, maxSensitivity string, nowMs int64) (bool, string) {
	if g.State == GrantStateActive && g.ExpiresAtMs > 0 && nowMs >= g.ExpiresAtMs {
		return false, "capability_expired"
	}
	if g.State != GrantStateActive {
		switch g.State {
		case GrantStateSuspended:
			return false, "capability_suspended"
		case GrantStateRevoked:
			return false, "capability_revoked"
		case GrantStateExpired:
			return false, "capability_expired"
		case GrantStateRejected:
			return false, "capability_rejected"
		case GrantStatePendingApproval:
			return false, "capability_pending_approval"
		default:
			return false, "capability_inactive"
		}
	}
	if !versionSatisfies(g.VersionConstraint, version) {
		return false, "version_not_allowed"
	}
	if sensitivityRank(maxSensitivity) > sensitivityRank(g.MaxSensitivity) {
		return false, "sensitivity_exceeded"
	}
	if direction == GrantDirectionOutbound && !requesterDeptAllowed(g.AllowedRequesterDepts, requesterDept) {
		return false, "requester_dept_not_allowed"
	}
	return true, ""
}

func requesterDeptAllowed(depts []string, want string) bool {
	want = strings.TrimSpace(want)
	if len(depts) == 0 || want == "" {
		return false
	}
	for _, d := range depts {
		if strings.TrimSpace(d) == want {
			return true
		}
	}
	return false
}

func grantReasonPriority(g hub.CapabilityGrant, nowMs int64) int {
	if g.State == GrantStateActive && g.ExpiresAtMs > 0 && nowMs >= g.ExpiresAtMs {
		return 1
	}
	switch g.State {
	case GrantStateActive:
		return 0
	case GrantStateExpired:
		return 1
	case GrantStateSuspended:
		return 2
	case GrantStatePendingApproval:
		return 3
	case GrantStateRevoked:
		return 4
	case GrantStateRejected:
		return 5
	}
	return 6
}

func matchAnyGrant(grants []hub.CapabilityGrant, direction, domain, skillID, version, requesterDept, maxSensitivity string, nowMs int64) (string, string) {
	reason := "capability_not_found"
	bestPriority := 99
	for i := range grants {
		g := grants[i]
		if normalizeGrantDirection(g.Direction) != direction || g.Domain != domain || g.SkillID != skillID {
			continue
		}
		ok, why := grantMatches(g, direction, version, requesterDept, maxSensitivity, nowMs)
		if ok {
			return g.GrantID, ""
		}
		priority := grantReasonPriority(g, nowMs)
		if why != "" && priority < bestPriority {
			reason = why
			bestPriority = priority
		}
	}
	return "", reason
}

func evaluateGrantsAND(local, peerDeclared []hub.CapabilityGrant, localDirection, domain, skillID, version, requesterDept, maxSensitivity string, nowMs int64) GrantDecision {
	peerDirection := peerGrantDirection(localDirection)
	if peerDirection == "" {
		return GrantDecision{Allowed: false, Mode: FederationModeGrants, Reason: "bad_direction"}
	}
	localID, localReason := matchAnyGrant(local, localDirection, domain, skillID, version, requesterDept, maxSensitivity, nowMs)
	if localID == "" {
		return GrantDecision{Allowed: false, Mode: FederationModeGrants, Reason: "local_" + localReason}
	}
	if len(peerDeclared) == 0 {
		return GrantDecision{Allowed: false, Mode: FederationModeGrants, Reason: "peer_declaration_missing", LocalGrantID: localID}
	}
	peerID, peerReason := matchAnyGrant(peerDeclared, peerDirection, domain, skillID, version, requesterDept, maxSensitivity, nowMs)
	if peerID == "" {
		return GrantDecision{Allowed: false, Mode: FederationModeGrants, Reason: "peer_" + peerReason, LocalGrantID: localID}
	}
	return GrantDecision{Allowed: true, Mode: FederationModeGrants, LocalGrantID: localID, PeerGrantID: peerID}
}

func (b *Bridge) filterGrantsLocked(peerID, direction string) []hub.CapabilityGrant {
	out := []hub.CapabilityGrant{}
	dir := normalizeGrantDirection(direction)
	for _, g := range b.grants {
		if g.PeerID == peerID && normalizeGrantDirection(g.Direction) == dir {
			out = append(out, g)
		}
	}
	return out
}

func (b *Bridge) EvaluateFederationGrants(peerID, direction, domain, skillID, version, requesterDept, maxSensitivity string) GrantDecision {
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if !b.bc.Federation.Enabled {
		return GrantDecision{Allowed: true, Mode: FederationModeLegacy, Reason: "federation_disabled"}
	}
	if b.peerByID(peerID) == nil {
		return GrantDecision{Allowed: false, Mode: FederationModeGrants, Reason: "peer_unknown"}
	}
	if !b.peerGrantsMode(peerID) {
		return GrantDecision{Allowed: true, Mode: FederationModeLegacy, Reason: "peer_legacy"}
	}
	b.ensureGrantsLoadedLocked()
	local := b.filterGrantsLocked(peerID, direction)
	peerDeclared := append([]hub.CapabilityGrant(nil), b.peerDeclared[peerID]...)
	return evaluateGrantsAND(local, peerDeclared, direction, domain, skillID, version, requesterDept, maxSensitivity, b.nowMs())
}

func (b *Bridge) SetPeerDeclaredGrants(peerID string, grants []hub.CapabilityGrant) {
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if b.peerDeclared == nil {
		b.peerDeclared = map[string][]hub.CapabilityGrant{}
	}
	b.peerDeclared[peerID] = append([]hub.CapabilityGrant(nil), grants...)
}

func (b *Bridge) delegateSkillAllowedForPeer(peerID, skill, version, requesterDept, maxSensitivity string) (bool, string, string) {
	if !b.peerGrantsMode(peerID) {
		if b.delegateSkillAllowed(skill) {
			return true, "", ""
		}
		return false, ErrDelegationDenied, "target_skill not allowed for delegation"
	}
	dec := b.EvaluateFederationGrants(peerID, GrantDirectionOutbound, b.skillDomain(skill), skill, version, requesterDept, maxSensitivity)
	if dec.Allowed {
		return false, ErrCapabilityRequired, "grants mode requires bridge.delegation.v2 capability reference"
	}
	return false, ErrCapabilityRequired, "grants mode requires bridge.delegation.v2 capability reference: " + dec.Reason
}
