package bridge

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/orchestration"
	"agentos/shared/sign"
)

const (
	PeerOriginConfig = "config"
	PeerOriginManual = "manual"
	PeerOriginInvite = "invite"
)

type AdminError struct {
	Status  int
	Code    string
	Message string
}

func (e *AdminError) Error() string { return e.Message }

func (e *AdminError) HTTPStatus() int { return e.Status }

func (e *AdminError) ErrorCode() string { return e.Code }

func adminErr(status int, code, msg string) *AdminError {
	return &AdminError{Status: status, Code: code, Message: msg}
}

type peerRecord struct {
	config.BridgePeerConfig
	Origin      string `json:"origin,omitempty"`
	AddedAtMs   int64  `json:"added_at_ms,omitempty"`
	UpdatedAtMs int64  `json:"updated_at_ms,omitempty"`
}

type PeerSpec struct {
	PeerID         string   `json:"peer_id"`
	CoreID         string   `json:"core_id"`
	Endpoint       string   `json:"endpoint"`
	PublicKey      string   `json:"public_key"`
	CAFile         string   `json:"ca_file,omitempty"`
	AllowedDepts   []string `json:"allowed_depts"`
	MaxSensitivity string   `json:"max_sensitivity,omitempty"`
	Note           string   `json:"note,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
}

type PeerPatch struct {
	CoreID         *string   `json:"core_id,omitempty"`
	Endpoint       *string   `json:"endpoint,omitempty"`
	PublicKey      *string   `json:"public_key,omitempty"`
	CAFile         *string   `json:"ca_file,omitempty"`
	AllowedDepts   *[]string `json:"allowed_depts,omitempty"`
	MaxSensitivity *string   `json:"max_sensitivity,omitempty"`
	Note           *string   `json:"note,omitempty"`
	Enabled        *bool     `json:"enabled,omitempty"`
}

func KeyFingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

func CertFingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

func normalizeDepts(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, d := range in {
		d = strings.TrimSpace(d)
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out
}

func validDeptToken(d string) bool {
	if d == "" || len(d) > 64 {
		return false
	}
	for _, r := range d {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func formatAuditFields(fields map[string]string) string {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		v := strings.TrimSpace(fields[k])
		v = strings.Join(strings.Fields(v), "_")
		if len(v) > 160 {
			v = v[:160]
		}
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, " ")
}

func (b *Bridge) auditAdmin(actor, decision string, fields map[string]string) {
	if actor == "" {
		actor = "admin"
	}
	if fields == nil {
		fields = map[string]string{}
	}
	fields["actor"] = actor
	_, _ = b.au.Append(audit.Record{
		EventType: audit.TypeAdmin, RequesterID: actor,
		Principal:    &audit.Principal{UserID: actor, AgentID: "star-bridge"},
		TouchpointID: b.bc.TouchpointID, Decision: decision, Detail: formatAuditFields(fields),
	})
}

func (b *Bridge) initialPeerRecords() map[string]peerRecord {
	if raw, ok, err := b.state.GetKVValue(orchestration.KVBridgePeers); err == nil && ok && strings.TrimSpace(raw) != "" {
		var m map[string]peerRecord
		if json.Unmarshal([]byte(raw), &m) == nil && m != nil {
			out := map[string]peerRecord{}
			for id, rec := range m {
				rec.PeerID = strings.TrimSpace(rec.PeerID)
				if rec.PeerID == "" {
					rec.PeerID = id
				}
				if rec.Origin == "" {
					rec.Origin = PeerOriginManual
				}
				out[rec.PeerID] = rec
			}
			return out
		}
	}
	out := map[string]peerRecord{}
	nowMs := b.nowMs()
	for _, p := range b.bc.Peers {
		cp := p
		out[cp.PeerID] = peerRecord{BridgePeerConfig: cp, Origin: PeerOriginConfig, AddedAtMs: nowMs, UpdatedAtMs: nowMs}
	}
	return out
}

func (b *Bridge) peerRecordsLocked() map[string]peerRecord {
	out := map[string]peerRecord{}
	for id, pr := range b.peers {
		snap := pr.snap.Load()
		out[id] = peerRecord{
			BridgePeerConfig: snap.cfg, Origin: snap.origin,
			AddedAtMs: snap.addedAtMs, UpdatedAtMs: snap.updatedAtMs,
		}
	}
	return out
}

func (b *Bridge) persistPeerRecords(m map[string]peerRecord) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return b.state.PutKVValue(orchestration.KVBridgePeers, string(raw))
}

func (b *Bridge) Identity() map[string]any {
	pub := b.PublicKey()
	return map[string]any{
		"enabled": true, "bridge_id": b.bc.BridgeID, "core_id": b.cfg.CoreID,
		"touchpoint_id": b.bc.TouchpointID,
		"public_key":    sign.EncodePublicKey(pub),
		"fingerprint":   KeyFingerprint(pub),
	}
}

func (b *Bridge) peerCAPath(peerID string) string {
	safe := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '_'
	}, peerID)
	return filepath.Join(b.cfg.DataDir, "bridge-peers", safe+".ca.pem")
}

func validateCertPEM(raw []byte) error {
	rest := raw
	found := 0
	for {
		block, next := pem.Decode(rest)
		if block == nil {
			break
		}
		rest = next
		if block.Type != "CERTIFICATE" {
			continue
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return err
		}
		found++
	}
	if found == 0 {
		return errors.New("no certificate found in PEM")
	}
	return nil
}

func (b *Bridge) writePeerCAFile(peerID string, pemBytes []byte) (string, error) {
	pemBytes = []byte(strings.TrimSpace(string(pemBytes)))
	path := b.peerCAPath(peerID)
	if len(pemBytes) == 0 {
		_ = os.Remove(path)
		return "", nil
	}
	if err := validateCertPEM(pemBytes); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, append(pemBytes, '\n'), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func (b *Bridge) validatePeerConfig(p config.BridgePeerConfig) (config.BridgePeerConfig, error) {
	p.PeerID = strings.TrimSpace(p.PeerID)
	p.CoreID = strings.TrimSpace(p.CoreID)
	p.Endpoint = strings.TrimRight(strings.TrimSpace(p.Endpoint), "/")
	p.PublicKey = strings.TrimSpace(p.PublicKey)
	p.CAFile = strings.TrimSpace(p.CAFile)
	p.Note = strings.TrimSpace(p.Note)
	p.AllowedDepts = normalizeDepts(p.AllowedDepts)
	if !validBridgeID(p.PeerID) {
		return p, adminErr(http.StatusBadRequest, "bad_request", "peer_id is required and must be an identifier")
	}
	if p.PeerID == b.bc.BridgeID {
		return p, adminErr(http.StatusBadRequest, "bad_request", "peer_id must not equal local bridge_id")
	}
	if p.CoreID == "" || !validBridgeID(p.CoreID) {
		return p, adminErr(http.StatusBadRequest, "bad_request", "core_id is required and must be an identifier")
	}
	if p.CoreID == strings.TrimSpace(b.cfg.CoreID) {
		return p, adminErr(http.StatusBadRequest, "bad_request", "core_id must not equal local core_id")
	}
	u, err := url.Parse(p.Endpoint)
	if err != nil || u == nil || u.Host == "" {
		return p, adminErr(http.StatusBadRequest, "bad_request", "endpoint must be a valid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return p, adminErr(http.StatusBadRequest, "bad_request", "endpoint must use http or https")
	}
	if scheme == "http" && !isLoopbackHost(u.Hostname()) && strings.EqualFold(strings.TrimSpace(b.cfg.DeploymentMode), "production") {
		return p, adminErr(http.StatusBadRequest, "bad_request", "endpoint must use https in production")
	}
	pub, err := sign.DecodePublicKey(p.PublicKey)
	if err != nil {
		return p, adminErr(http.StatusBadRequest, "bad_request", "public_key must be a base64 ed25519 public key")
	}
	if ed25519.PublicKey(pub).Equal(b.kp.Public) {
		return p, adminErr(http.StatusBadRequest, "bad_request", "public_key must not equal local bridge public key")
	}
	p.PublicKey = sign.EncodePublicKey(pub)
	if len(p.AllowedDepts) == 0 || len(p.AllowedDepts) > 20 {
		return p, adminErr(http.StatusBadRequest, "bad_request", "allowed_depts must contain 1-20 entries")
	}
	for _, d := range p.AllowedDepts {
		if !validDeptToken(d) {
			return p, adminErr(http.StatusBadRequest, "bad_request", "allowed_depts contains invalid department identifier")
		}
	}
	if p.MaxSensitivity == "" {
		p.MaxSensitivity = b.bc.MaxSensitivity
	}
	p.MaxSensitivity = strings.ToUpper(strings.TrimSpace(p.MaxSensitivity))
	if sensitivityRank(p.MaxSensitivity) > 3 || !validSensitivityValue(p.MaxSensitivity) {
		return p, adminErr(http.StatusBadRequest, "bad_request", "max_sensitivity must be S0, S1, S2 or S3")
	}
	if len(p.Note) > 512 {
		return p, adminErr(http.StatusBadRequest, "bad_request", "note is too long")
	}
	if p.CAFile != "" {
		raw, rerr := os.ReadFile(p.CAFile)
		if rerr != nil {
			return p, adminErr(http.StatusBadRequest, "bad_request", "ca_file is not readable")
		}
		if perr := validateCertPEM(raw); perr != nil {
			return p, adminErr(http.StatusBadRequest, "bad_request", "ca_file must contain a PEM certificate")
		}
	}
	if p.Enabled == nil {
		en := true
		p.Enabled = &en
	}
	return p, nil
}

func validSensitivityValue(v string) bool {
	switch v {
	case "S0", "S1", "S2", "S3":
		return true
	}
	return false
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func peerFields(pr *peerRuntime) map[string]string {
	snap := pr.snap.Load()
	return map[string]string{
		"peer_id": snap.cfg.PeerID, "core_id": snap.cfg.CoreID,
		"endpoint": snap.cfg.Endpoint, "public_key_fingerprint": KeyFingerprint(snap.pub),
		"allowed_depts": strings.Join(snap.cfg.AllowedDepts, ","), "max_sensitivity": snap.cfg.MaxSensitivity,
		"enabled": fmt.Sprintf("%t", snap.cfg.IsEnabled()), "origin": snap.origin,
	}
}

func (b *Bridge) AddPeer(actor string, spec PeerSpec) (map[string]any, error) {
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	return b.addPeerLocked(actor, spec, PeerOriginManual, "", nil)
}

func (b *Bridge) addPeerLocked(actor string, spec PeerSpec, origin, requestID string, extra map[string]string) (map[string]any, error) {
	enabled := spec.Enabled
	cfg := config.BridgePeerConfig{
		PeerID: spec.PeerID, CoreID: spec.CoreID, Endpoint: spec.Endpoint, PublicKey: spec.PublicKey,
		CAFile: spec.CAFile, AllowedDepts: spec.AllowedDepts, MaxSensitivity: spec.MaxSensitivity,
		Note: spec.Note, Enabled: enabled,
	}
	norm, verr := b.validatePeerConfig(cfg)
	if verr != nil {
		return nil, verr
	}
	if existing := b.peerByID(norm.PeerID); existing != nil {
		return nil, adminErr(http.StatusConflict, "conflict", "bridge peer already exists: "+norm.PeerID)
	}
	b.mu.Lock()
	if len(b.peers) >= 64 {
		b.mu.Unlock()
		return nil, adminErr(http.StatusBadRequest, "bad_request", "bridge peer limit reached")
	}
	records := b.peerRecordsLocked()
	b.mu.Unlock()
	nowMs := b.nowMs()
	snap, serr := buildPeerSnapshot(norm, time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond)
	if serr != nil {
		return nil, adminErr(http.StatusBadRequest, "bad_request", serr.Error())
	}
	snap.origin = origin
	snap.addedAtMs = nowMs
	snap.updatedAtMs = nowMs
	records[snap.cfg.PeerID] = peerRecord{BridgePeerConfig: snap.cfg, Origin: origin, AddedAtMs: nowMs, UpdatedAtMs: nowMs}
	if perr := b.persistPeerRecords(records); perr != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "persist bridge peers: "+perr.Error())
	}
	pr := newPeerRuntime(snap.cfg, snap.pub, snap.client)
	pr.snap.Store(snap)
	if q, ok := b.quarantineState(snap.cfg.PeerID); ok {
		pr.state = PeerStateQuarantined
		pr.lastError = "quarantined"
		pr.lastConnectedAtMs = q.AtMs
	}
	b.mu.Lock()
	b.peers[snap.cfg.PeerID] = pr
	if snap.cfg.IsEnabled() {
		b.startPeerLoopLocked(pr)
	}
	b.mu.Unlock()
	fields := peerFields(pr)
	if requestID != "" {
		fields["request_id"] = requestID
	}
	for k, v := range extra {
		fields[k] = v
	}
	b.auditAdmin(actor, "bridge_peer_added", fields)
	return b.peerStatusItem(pr), nil
}

func (b *Bridge) UpdatePeer(actor, peerID string, patch PeerPatch) (map[string]any, error) {
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	return b.updatePeerLocked(actor, peerID, patch, nil)
}

func (b *Bridge) updatePeerLocked(actor, peerID string, patch PeerPatch, extra map[string]string) (map[string]any, error) {
	pr := b.peerByID(peerID)
	if pr == nil {
		return nil, adminErr(http.StatusNotFound, "not_found", "bridge peer not found: "+peerID)
	}
	old := pr.config()
	cfg := old
	changed := []string{}
	if patch.CoreID != nil && strings.TrimSpace(*patch.CoreID) != old.CoreID {
		cfg.CoreID = strings.TrimSpace(*patch.CoreID)
		changed = append(changed, "core_id")
	}
	if patch.Endpoint != nil && strings.TrimRight(strings.TrimSpace(*patch.Endpoint), "/") != old.Endpoint {
		cfg.Endpoint = strings.TrimRight(strings.TrimSpace(*patch.Endpoint), "/")
		changed = append(changed, "endpoint")
	}
	if patch.PublicKey != nil && strings.TrimSpace(*patch.PublicKey) != old.PublicKey {
		cfg.PublicKey = strings.TrimSpace(*patch.PublicKey)
		changed = append(changed, "public_key")
	}
	if patch.CAFile != nil && strings.TrimSpace(*patch.CAFile) != strings.TrimSpace(old.CAFile) {
		cfg.CAFile = strings.TrimSpace(*patch.CAFile)
		changed = append(changed, "ca_file")
	}
	if patch.AllowedDepts != nil {
		nd := normalizeDepts(*patch.AllowedDepts)
		if strings.Join(nd, ",") != strings.Join(old.AllowedDepts, ",") {
			cfg.AllowedDepts = nd
			changed = append(changed, "allowed_depts")
		}
	}
	if patch.MaxSensitivity != nil {
		ns := strings.ToUpper(strings.TrimSpace(*patch.MaxSensitivity))
		if ns != old.MaxSensitivity {
			cfg.MaxSensitivity = ns
			changed = append(changed, "max_sensitivity")
		}
	}
	if patch.Note != nil && strings.TrimSpace(*patch.Note) != old.Note {
		cfg.Note = strings.TrimSpace(*patch.Note)
		changed = append(changed, "note")
	}
	if patch.Enabled != nil && *patch.Enabled != old.IsEnabled() {
		en := *patch.Enabled
		cfg.Enabled = &en
		changed = append(changed, "enabled")
	}
	if len(changed) == 0 {
		return b.peerStatusItem(pr), nil
	}
	norm, verr := b.validatePeerConfig(cfg)
	if verr != nil {
		return nil, verr
	}
	snap, serr := buildPeerSnapshot(norm, time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond)
	if serr != nil {
		return nil, adminErr(http.StatusBadRequest, "bad_request", serr.Error())
	}
	snap.origin = pr.snap.Load().origin
	snap.addedAtMs = pr.snap.Load().addedAtMs
	snap.updatedAtMs = b.nowMs()
	b.mu.Lock()
	records := b.peerRecordsLocked()
	b.mu.Unlock()
	records[snap.cfg.PeerID] = peerRecord{BridgePeerConfig: snap.cfg, Origin: snap.origin, AddedAtMs: snap.addedAtMs, UpdatedAtMs: snap.updatedAtMs}
	if perr := b.persistPeerRecords(records); perr != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "persist bridge peers: "+perr.Error())
	}
	pr.snap.Store(snap)
	linkChanged := containsString(changed, "endpoint") || containsString(changed, "public_key") || containsString(changed, "ca_file")
	b.mu.Lock()
	if containsString(changed, "enabled") {
		if snap.cfg.IsEnabled() {
			pr.mu.Lock()
			if pr.state != PeerStateQuarantined {
				pr.state = PeerStateDisconnected
				pr.lastHeartbeatMs = 0
				pr.lastError = ""
			}
			pr.mu.Unlock()
			b.startPeerLoopLocked(pr)
		} else {
			b.stopPeerLoopLocked(pr)
			pr.mu.Lock()
			if pr.state != PeerStateQuarantined {
				pr.state = PeerStateDisconnected
				pr.lastError = "disabled"
			}
			pr.lastHeartbeatMs = 0
			pr.mu.Unlock()
			b.emitPeerEvent(snap.cfg.PeerID, "disabled", "disabled")
		}
	} else if linkChanged && snap.cfg.IsEnabled() {
		pr.mu.Lock()
		if pr.state == PeerStateConnected {
			pr.state = PeerStateDisconnected
			pr.lastError = "peer_config_changed"
		}
		pr.lastHeartbeatMs = 0
		pr.mu.Unlock()
	}
	b.mu.Unlock()
	fields := peerFields(pr)
	fields["changed"] = strings.Join(changed, ",")
	for k, v := range extra {
		fields[k] = v
	}
	b.auditAdmin(actor, "bridge_peer_updated", fields)
	return b.peerStatusItem(pr), nil
}

func (b *Bridge) SetPeerEnabled(actor, peerID string, enabled bool) (map[string]any, error) {
	return b.UpdatePeer(actor, peerID, PeerPatch{Enabled: &enabled})
}

func (b *Bridge) RemovePeer(actor, peerID, reason string) (map[string]any, error) {
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	return b.removePeerLocked(actor, peerID, reason, nil)
}

func (b *Bridge) removePeerLocked(actor, peerID, reason string, extra map[string]string) (map[string]any, error) {
	pr := b.peerByID(peerID)
	if pr == nil {
		return nil, adminErr(http.StatusNotFound, "not_found", "bridge peer not found: "+peerID)
	}
	fields := peerFields(pr)
	b.mu.Lock()
	records := b.peerRecordsLocked()
	delete(records, strings.TrimSpace(peerID))
	b.mu.Unlock()
	if perr := b.persistPeerRecords(records); perr != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "persist bridge peers: "+perr.Error())
	}
	b.mu.Lock()
	if cur := b.peers[strings.TrimSpace(peerID)]; cur != nil {
		b.stopPeerLoopLocked(cur)
		delete(b.peers, strings.TrimSpace(peerID))
	}
	b.mu.Unlock()
	_ = b.kvDelete(quarantineKey(peerID))
	_ = b.kvDelete("bridge:cursor:" + peerID)
	b.removePeerSnapshotState(peerID)
	_ = os.Remove(b.peerCAPath(peerID))
	if reason != "" {
		fields["reason"] = reason
	}
	for k, v := range extra {
		fields[k] = v
	}
	b.auditAdmin(actor, "bridge_peer_removed", fields)
	return map[string]any{"ok": true, "peer_id": peerID}, nil
}

func (b *Bridge) removePeerSnapshotState(peerID string) {
	if raw, ok := b.kvGet("bridge:catalog"); ok {
		m := map[string]Catalog{}
		if json.Unmarshal([]byte(raw), &m) == nil {
			if _, exists := m[peerID]; exists {
				delete(m, peerID)
				_ = b.kvPutJSON("bridge:catalog", m)
			}
		}
	}
	if raw, ok := b.kvGet("bridge:peer_situation"); ok {
		m := map[string]json.RawMessage{}
		if json.Unmarshal([]byte(raw), &m) == nil {
			if _, exists := m[peerID]; exists {
				delete(m, peerID)
				_ = b.kvPutJSON("bridge:peer_situation", m)
			}
		}
	}
}

func (b *Bridge) PeerStatus(peerID string) (map[string]any, bool) {
	pr := b.peerByID(peerID)
	if pr == nil {
		return nil, false
	}
	return b.peerStatusItem(pr), true
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func (b *Bridge) AdminIdentity() map[string]any {
	return b.Identity()
}

func (b *Bridge) AdminOverview() map[string]any {
	status := b.Status()
	return map[string]any{
		"enabled": true, "identity": status["identity"], "peers": status["peers"],
		"connected_peers": status["connected_peers"], "quarantined_peers": status["quarantined_peers"],
		"invitations": b.AdminListInvitations(), "requests": b.AdminJoinRequests(), "joins": b.AdminJoinOut(),
	}
}
