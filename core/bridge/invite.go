package bridge

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/core/config"
	"agentos/shared/sign"
)

type invitePayload struct {
	V      string `json:"v"`
	ID     string `json:"id"`
	Secret string `json:"s"`
	CertFP string `json:"fp"`
}

type invitationRecord struct {
	InviteID    string `json:"invite_id"`
	SecretHash  string `json:"secret_hash"`
	CertFP      string `json:"cert_fp,omitempty"`
	Status      string `json:"status"`
	CreatedBy   string `json:"created_by,omitempty"`
	CreatedAtMs int64  `json:"created_at_ms"`
	ExpiresAtMs int64  `json:"expires_at_ms"`
	RequestID   string `json:"request_id,omitempty"`
	PeerID      string `json:"peer_id,omitempty"`
	UsedAtMs    int64  `json:"used_at_ms,omitempty"`
}

type joinRequestRecord struct {
	RequestID         string   `json:"request_id"`
	InviteID          string   `json:"invite_id"`
	OriginCoreID      string   `json:"origin_core_id"`
	OriginBridgeID    string   `json:"origin_bridge_id"`
	OriginEndpoint    string   `json:"origin_endpoint"`
	OriginPublicKey   string   `json:"origin_public_key"`
	OriginFingerprint string   `json:"origin_fingerprint"`
	OriginCAPEM       string   `json:"origin_ca_pem,omitempty"`
	AllowedDepts      []string `json:"allowed_depts"`
	MaxSensitivity    string   `json:"max_sensitivity"`
	Note              string   `json:"note,omitempty"`
	Requester         string   `json:"requester,omitempty"`
	TraceID           string   `json:"trace_id,omitempty"`
	ResponderEndpoint string   `json:"responder_endpoint,omitempty"`
	Status            string   `json:"status"`
	CreatedAtMs       int64    `json:"created_at_ms"`
	DecidedAtMs       int64    `json:"decided_at_ms,omitempty"`
	DecidedBy         string   `json:"decided_by,omitempty"`
	DecisionComment   string   `json:"decision_comment,omitempty"`
	PollTokenHash     string   `json:"poll_token_hash"`
	AppliedPeerID     string   `json:"applied_peer_id,omitempty"`
}

type joinOutRecord struct {
	RequestID      string   `json:"request_id"`
	PollToken      string   `json:"poll_token"`
	Endpoint       string   `json:"endpoint"`
	CertFP         string   `json:"cert_fp,omitempty"`
	InviteID       string   `json:"invite_id,omitempty"`
	AllowedDepts   []string `json:"allowed_depts"`
	MaxSensitivity string   `json:"max_sensitivity"`
	Note           string   `json:"note,omitempty"`
	OriginEndpoint string   `json:"origin_endpoint,omitempty"`
	RequestedBy    string   `json:"requested_by,omitempty"`
	PeerID         string   `json:"peer_id,omitempty"`
	CoreID         string   `json:"core_id,omitempty"`
	Status         string   `json:"status"`
	Reason         string   `json:"reason,omitempty"`
	LastError      string   `json:"last_error,omitempty"`
	CreatedAtMs    int64    `json:"created_at_ms"`
	UpdatedAtMs    int64    `json:"updated_at_ms,omitempty"`
}

type JoinStartInput struct {
	Endpoint       string   `json:"endpoint"`
	InviteCode     string   `json:"invite_code"`
	AllowedDepts   []string `json:"allowed_depts"`
	MaxSensitivity string   `json:"max_sensitivity,omitempty"`
	Note           string   `json:"note,omitempty"`
	OriginEndpoint string   `json:"origin_endpoint,omitempty"`
}

type JoinRequestBody struct {
	ProtocolVersion string   `json:"protocol_version"`
	InviteCode      string   `json:"invite_code"`
	OriginCoreID    string   `json:"origin_core_id"`
	OriginBridgeID  string   `json:"origin_bridge_id"`
	OriginEndpoint  string   `json:"origin_endpoint"`
	OriginPublicKey string   `json:"origin_public_key"`
	OriginCAPEM     string   `json:"origin_ca_pem,omitempty"`
	AllowedDepts    []string `json:"allowed_depts"`
	MaxSensitivity  string   `json:"max_sensitivity"`
	Note            string   `json:"note,omitempty"`
	Requester       string   `json:"requester,omitempty"`
	TraceID         string   `json:"trace_id,omitempty"`
}

type JoinRequestResponse struct {
	Accepted       bool   `json:"accepted"`
	RequestID      string `json:"request_id"`
	Status         string `json:"status"`
	PollToken      string `json:"poll_token"`
	PollIntervalMs int64  `json:"poll_interval_ms"`
	ServerTimeMs   int64  `json:"server_time_ms"`
}

type JoinStatusQuery struct {
	RequestID string `json:"request_id"`
	PollToken string `json:"poll_token"`
}

type JoinStatusResponse struct {
	RequestID      string   `json:"request_id"`
	Status         string   `json:"status"`
	Reason         string   `json:"reason,omitempty"`
	DecidedAtMs    int64    `json:"decided_at_ms,omitempty"`
	DecidedBy      string   `json:"decided_by,omitempty"`
	PeerBridgeID   string   `json:"peer_bridge_id,omitempty"`
	PeerCoreID     string   `json:"peer_core_id,omitempty"`
	PeerPublicKey  string   `json:"peer_public_key,omitempty"`
	PeerEndpoint   string   `json:"peer_endpoint,omitempty"`
	PeerCAPEM      string   `json:"peer_ca_pem,omitempty"`
	AllowedDepts   []string `json:"allowed_depts,omitempty"`
	MaxSensitivity string   `json:"max_sensitivity,omitempty"`
}

func inviteKey(id string) string  { return "bridge:invite:" + id }
func joinReqKey(id string) string { return "bridge:join_req:" + id }
func joinOutKey(id string) string { return "bridge:join_out:" + id }

func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func randomToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func ParseInviteCode(code string) (invitePayload, error) {
	code = strings.TrimSpace(code)
	if !strings.HasPrefix(code, InviteCodePrefix) {
		return invitePayload{}, errors.New("invite code prefix invalid")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(strings.TrimPrefix(code, InviteCodePrefix)))
	if err != nil {
		return invitePayload{}, errors.New("invite code is malformed")
	}
	var p invitePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return invitePayload{}, errors.New("invite code is malformed")
	}
	if p.V != "invite.v1" || strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.Secret) == "" {
		return invitePayload{}, errors.New("invite code is malformed")
	}
	return p, nil
}

func (b *Bridge) northboundCertFingerprint() (string, error) {
	path := strings.TrimSpace(b.cfg.NorthboundTLSCertFile)
	if path == "" {
		return "", nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", errors.New("northbound TLS certificate file has no PEM certificate")
	}
	if _, perr := x509.ParseCertificate(block.Bytes); perr != nil {
		return "", perr
	}
	return CertFingerprint(block.Bytes), nil
}

func (b *Bridge) transportCAPEM() string {
	path := strings.TrimSpace(b.cfg.Security.Transport.CAFile)
	if path == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if perr := validateCertPEM(raw); perr != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func (b *Bridge) CreateInvitation(actor string, ttlMs int64) (map[string]any, error) {
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	if ttlMs <= 0 {
		ttlMs = b.bc.InviteTTLMs
	}
	if ttlMs <= 0 {
		ttlMs = 24 * 60 * 60 * 1000
	}
	if ttlMs > 30*24*60*60*1000 {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "invite ttl must not exceed 30 days")
	}
	fp, err := b.northboundCertFingerprint()
	if err != nil {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "cannot read northbound TLS certificate: "+err.Error())
	}
	secret, err := randomToken(24)
	if err != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "generate invite secret failed")
	}
	nowMs := b.nowMs()
	rec := invitationRecord{
		InviteID: "inv-" + uuid.NewString(), SecretHash: hashSecret(secret), CertFP: fp,
		Status: InviteStateIssued, CreatedBy: actor, CreatedAtMs: nowMs, ExpiresAtMs: nowMs + ttlMs,
	}
	if perr := b.kvPutJSON(inviteKey(rec.InviteID), rec); perr != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "persist invitation failed")
	}
	payload := invitePayload{V: "invite.v1", ID: rec.InviteID, Secret: secret, CertFP: fp}
	raw, _ := json.Marshal(payload)
	code := InviteCodePrefix + base64.RawURLEncoding.EncodeToString(raw)
	b.auditAdmin(actor, "bridge_invitation_created", map[string]string{
		"invite_id": rec.InviteID, "expires_at_ms": fmt.Sprintf("%d", rec.ExpiresAtMs),
		"cert_fingerprint": fp, "ttl_ms": fmt.Sprintf("%d", ttlMs),
	})
	return map[string]any{
		"ok": true, "invite_id": rec.InviteID, "code": code,
		"created_at_ms": rec.CreatedAtMs, "expires_at_ms": rec.ExpiresAtMs,
		"cert_fingerprint": fp,
	}, nil
}

func (b *Bridge) loadInvitation(id string) (invitationRecord, bool) {
	raw, ok := b.kvGet(inviteKey(strings.TrimSpace(id)))
	if !ok || strings.TrimSpace(raw) == "" {
		return invitationRecord{}, false
	}
	var rec invitationRecord
	if json.Unmarshal([]byte(raw), &rec) != nil {
		return invitationRecord{}, false
	}
	return rec, true
}

func (b *Bridge) AdminListInvitations() []map[string]any {
	out := []map[string]any{}
	nowMs := b.nowMs()
	for _, raw := range b.kvList("bridge:invite:") {
		var rec invitationRecord
		if json.Unmarshal([]byte(raw), &rec) != nil {
			continue
		}
		status := rec.Status
		if status == InviteStateIssued && rec.ExpiresAtMs > 0 && nowMs > rec.ExpiresAtMs {
			status = InviteStateExpired
		}
		out = append(out, map[string]any{
			"invite_id": rec.InviteID, "status": status, "created_by": rec.CreatedBy,
			"created_at_ms": rec.CreatedAtMs, "expires_at_ms": rec.ExpiresAtMs,
			"request_id": rec.RequestID, "peer_id": rec.PeerID, "used_at_ms": rec.UsedAtMs,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		ai, _ := out[i]["created_at_ms"].(int64)
		aj, _ := out[j]["created_at_ms"].(int64)
		if ai != aj {
			return ai > aj
		}
		return fmt.Sprint(out[i]["invite_id"]) < fmt.Sprint(out[j]["invite_id"])
	})
	return out
}

func (b *Bridge) updateInvitation(id, status, requestID, peerID string, nowMs int64) {
	rec, ok := b.loadInvitation(id)
	if !ok {
		return
	}
	rec.Status = status
	if requestID != "" {
		rec.RequestID = requestID
	}
	if peerID != "" {
		rec.PeerID = peerID
	}
	if status == InviteStateUsed || status == InviteStateRejected {
		rec.UsedAtMs = nowMs
	}
	_ = b.kvPutJSON(inviteKey(id), rec)
}

func (b *Bridge) allowRate(bucket string, limit int, windowMs, nowMs int64) bool {
	b.rateMu.Lock()
	defer b.rateMu.Unlock()
	if b.rateHits == nil {
		b.rateHits = map[string][]int64{}
	}
	cutoff := nowMs - windowMs
	hits := b.rateHits[bucket]
	kept := make([]int64, 0, len(hits)+1)
	for _, t := range hits {
		if t > cutoff {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		b.rateHits[bucket] = kept
		return false
	}
	kept = append(kept, nowMs)
	b.rateHits[bucket] = kept
	if len(b.rateHits) > 512 {
		for k, v := range b.rateHits {
			if len(v) == 0 || v[len(v)-1] <= cutoff {
				delete(b.rateHits, k)
			}
		}
	}
	return true
}

func remoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return host
}

func (b *Bridge) sameSecretHash(stored, candidate string) bool {
	sum := sha256.Sum256([]byte(candidate))
	return stored == hex.EncodeToString(sum[:])
}

func (b *Bridge) validateJoinBody(req *JoinRequestBody) (config.BridgePeerConfig, error) {
	var cfg config.BridgePeerConfig
	req.OriginCoreID = strings.TrimSpace(req.OriginCoreID)
	req.OriginBridgeID = strings.TrimSpace(req.OriginBridgeID)
	req.OriginEndpoint = strings.TrimRight(strings.TrimSpace(req.OriginEndpoint), "/")
	req.OriginPublicKey = strings.TrimSpace(req.OriginPublicKey)
	req.Note = strings.TrimSpace(req.Note)
	req.Requester = strings.TrimSpace(req.Requester)
	if req.ProtocolVersion != ProtocolVersion {
		return cfg, adminErr(http.StatusBadRequest, ErrBadRequest, "protocol_version must be "+ProtocolVersion)
	}
	if !validBridgeID(req.OriginCoreID) || !validBridgeID(req.OriginBridgeID) {
		return cfg, adminErr(http.StatusBadRequest, ErrBadRequest, "origin_core_id and origin_bridge_id are required identifiers")
	}
	if req.OriginBridgeID == b.bc.BridgeID || req.OriginCoreID == strings.TrimSpace(b.cfg.CoreID) {
		return cfg, adminErr(http.StatusBadRequest, ErrBadRequest, "origin must not equal local bridge identity")
	}
	if !validEndpointURL(req.OriginEndpoint, b.bc, b.cfg) {
		return cfg, adminErr(http.StatusBadRequest, ErrBadRequest, "origin_endpoint must be a valid http(s) URL")
	}
	pub, err := sign.DecodePublicKey(req.OriginPublicKey)
	if err != nil {
		return cfg, adminErr(http.StatusBadRequest, ErrBadRequest, "origin_public_key must be a base64 ed25519 public key")
	}
	req.OriginPublicKey = sign.EncodePublicKey(pub)
	depts := normalizeDepts(req.AllowedDepts)
	if len(depts) == 0 || len(depts) > 20 {
		return cfg, adminErr(http.StatusBadRequest, ErrBadRequest, "allowed_depts must contain 1-20 entries")
	}
	for _, d := range depts {
		if !validDeptToken(d) {
			return cfg, adminErr(http.StatusBadRequest, ErrBadRequest, "allowed_depts contains invalid department identifier")
		}
	}
	maxSens := strings.ToUpper(strings.TrimSpace(req.MaxSensitivity))
	if maxSens == "" {
		maxSens = b.bc.MaxSensitivity
	}
	if !validSensitivityValue(maxSens) {
		return cfg, adminErr(http.StatusBadRequest, ErrBadRequest, "max_sensitivity must be S0, S1, S2 or S3")
	}
	if len(req.Note) > 512 || len(req.Requester) > 128 {
		return cfg, adminErr(http.StatusBadRequest, ErrBadRequest, "note or requester is too long")
	}
	if len(req.OriginCAPEM) > 16384 {
		return cfg, adminErr(http.StatusBadRequest, ErrBadRequest, "origin_ca_pem is too large")
	}
	if strings.TrimSpace(req.OriginCAPEM) != "" {
		if perr := validateCertPEM([]byte(req.OriginCAPEM)); perr != nil {
			return cfg, adminErr(http.StatusBadRequest, ErrBadRequest, "origin_ca_pem must contain a PEM certificate")
		}
	}
	req.AllowedDepts = depts
	req.MaxSensitivity = maxSens
	cfg = config.BridgePeerConfig{
		PeerID: req.OriginBridgeID, CoreID: req.OriginCoreID, Endpoint: req.OriginEndpoint,
		PublicKey: req.OriginPublicKey, AllowedDepts: depts, MaxSensitivity: maxSens, Note: req.Note,
	}
	return cfg, nil
}

func validEndpointURL(raw string, bc config.BridgeConfig, c *config.Config) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if scheme == "http" && !isLoopbackHost(u.Hostname()) && strings.EqualFold(strings.TrimSpace(c.DeploymentMode), "production") {
		return false
	}
	return true
}

func (b *Bridge) handleJoinRequest(w http.ResponseWriter, r *http.Request) {
	nowMs := b.nowMs()
	host := remoteHost(r)
	if !b.allowRate("join-ip:"+host, 20, 60000, nowMs) || !b.allowRate("join-global", 120, 60000, nowMs) {
		b.auditAdmin("system:bridge", "bridge_join_rejected", map[string]string{"reason": "rate_limited", "remote": host})
		writeBridgeError(w, http.StatusTooManyRequests, ErrRateLimited, "too many join requests")
		return
	}
	var req JoinRequestBody
	if !decodeBridgeBody(w, r, &req) {
		return
	}
	payload, perr := ParseInviteCode(req.InviteCode)
	if perr != nil {
		b.auditAdmin("system:bridge", "bridge_join_rejected", map[string]string{"reason": "invite_malformed", "remote": host})
		writeBridgeError(w, http.StatusUnauthorized, ErrInviteInvalid, "invite code is invalid")
		return
	}
	inv, ok := b.loadInvitation(payload.ID)
	if !ok {
		b.auditAdmin("system:bridge", "bridge_join_rejected", map[string]string{"reason": "invite_not_found", "invite_id": payload.ID, "remote": host})
		writeBridgeError(w, http.StatusUnauthorized, ErrInviteInvalid, "invite code is invalid")
		return
	}
	if inv.Status == InviteStateIssued && inv.ExpiresAtMs > 0 && nowMs > inv.ExpiresAtMs {
		b.updateInvitation(inv.InviteID, InviteStateExpired, "", "", nowMs)
		b.auditAdmin("system:bridge", "bridge_join_rejected", map[string]string{"reason": "invite_expired", "invite_id": inv.InviteID, "remote": host})
		writeBridgeError(w, http.StatusUnauthorized, ErrInviteExpired, "invitation expired")
		return
	}
	if !b.sameSecretHash(inv.SecretHash, payload.Secret) {
		b.auditAdmin("system:bridge", "bridge_join_rejected", map[string]string{"reason": "invite_secret_mismatch", "invite_id": inv.InviteID, "remote": host})
		writeBridgeError(w, http.StatusUnauthorized, ErrInviteInvalid, "invite code is invalid")
		return
	}
	if _, verr := b.validateJoinBody(&req); verr != nil {
		ae, _ := verr.(*AdminError)
		code, msg := ErrBadRequest, verr.Error()
		if ae != nil {
			code, msg = ae.Code, ae.Message
		}
		writeBridgeError(w, http.StatusBadRequest, code, msg)
		return
	}
	pub, _ := sign.DecodePublicKey(req.OriginPublicKey)
	fp := KeyFingerprint(pub)
	switch inv.Status {
	case InviteStateIssued:
		reqID := "breq-" + uuid.NewString()
		pollToken, terr := randomToken(24)
		if terr != nil {
			writeBridgeError(w, http.StatusInternalServerError, ErrInternal, "generate poll token failed")
			return
		}
		rec := joinRequestRecord{
			RequestID: reqID, InviteID: inv.InviteID,
			OriginCoreID: req.OriginCoreID, OriginBridgeID: req.OriginBridgeID,
			OriginEndpoint: req.OriginEndpoint, OriginPublicKey: req.OriginPublicKey,
			OriginFingerprint: fp, OriginCAPEM: strings.TrimSpace(req.OriginCAPEM),
			AllowedDepts: req.AllowedDepts, MaxSensitivity: req.MaxSensitivity,
			Note: req.Note, Requester: req.Requester, TraceID: req.TraceID,
			ResponderEndpoint: strings.TrimRight(strings.TrimSpace(b.cfg.NorthboundBaseURL), "/"),
			Status:            JoinStatePending, CreatedAtMs: nowMs, PollTokenHash: hashSecret(pollToken),
		}
		pending := 0
		for _, raw := range b.kvList("bridge:join_req:") {
			var other joinRequestRecord
			if json.Unmarshal([]byte(raw), &other) == nil && other.Status == JoinStatePending {
				pending++
			}
		}
		if pending >= 32 {
			b.auditAdmin("system:bridge", "bridge_join_rejected", map[string]string{"reason": "pending_limit", "invite_id": inv.InviteID, "remote": host})
			writeBridgeError(w, http.StatusTooManyRequests, ErrRateLimited, "too many pending join requests")
			return
		}
		if perr2 := b.kvPutJSON(joinReqKey(reqID), rec); perr2 != nil {
			writeBridgeError(w, http.StatusInternalServerError, ErrInternal, "persist join request failed")
			return
		}
		b.updateInvitation(inv.InviteID, InviteStatePending, reqID, "", nowMs)
		b.auditAdmin(req.Requester, "bridge_invite_used", map[string]string{
			"invite_id": inv.InviteID, "request_id": reqID, "origin_bridge_id": req.OriginBridgeID,
			"origin_core_id": req.OriginCoreID,
		})
		b.auditAdmin(req.Requester, "bridge_join_requested", map[string]string{
			"request_id": reqID, "invite_id": inv.InviteID, "origin_core_id": req.OriginCoreID,
			"origin_bridge_id": req.OriginBridgeID, "origin_fingerprint": fp,
			"origin_endpoint": req.OriginEndpoint, "allowed_depts": strings.Join(req.AllowedDepts, ","),
			"max_sensitivity": req.MaxSensitivity,
		})
		writeBridgeJSON(w, http.StatusOK, JoinRequestResponse{
			Accepted: true, RequestID: reqID, Status: JoinStatePending, PollToken: pollToken,
			PollIntervalMs: b.joinPollIntervalMs(), ServerTimeMs: nowMs,
		})
		return
	case InviteStatePending:
		raw, found := b.kvGet(joinReqKey(inv.RequestID))
		if !found {
			writeBridgeError(w, http.StatusUnauthorized, ErrInviteInvalid, "invite code is invalid")
			return
		}
		var existing joinRequestRecord
		if json.Unmarshal([]byte(raw), &existing) != nil {
			writeBridgeError(w, http.StatusInternalServerError, ErrInternal, "join request unreadable")
			return
		}
		if existing.OriginBridgeID != req.OriginBridgeID || existing.OriginCoreID != req.OriginCoreID || existing.OriginPublicKey != req.OriginPublicKey {
			b.auditAdmin("system:bridge", "bridge_join_rejected", map[string]string{"reason": "invite_bound_other_origin", "invite_id": inv.InviteID, "request_id": existing.RequestID, "remote": host})
			writeBridgeError(w, http.StatusConflict, ErrConflict, "invite code is already bound to another request")
			return
		}
		pollToken, terr := randomToken(24)
		if terr != nil {
			writeBridgeError(w, http.StatusInternalServerError, ErrInternal, "generate poll token failed")
			return
		}
		existing.PollTokenHash = hashSecret(pollToken)
		_ = b.kvPutJSON(joinReqKey(existing.RequestID), existing)
		writeBridgeJSON(w, http.StatusOK, JoinRequestResponse{
			Accepted: true, RequestID: existing.RequestID, Status: JoinStatePending, PollToken: pollToken,
			PollIntervalMs: b.joinPollIntervalMs(), ServerTimeMs: nowMs,
		})
		return
	default:
		b.auditAdmin("system:bridge", "bridge_join_rejected", map[string]string{"reason": "invite_not_available", "invite_id": inv.InviteID, "status": inv.Status, "remote": host})
		writeBridgeError(w, http.StatusUnauthorized, ErrInviteInvalid, "invite code is no longer valid")
		return
	}
}

func (b *Bridge) joinPollIntervalMs() int64 {
	v := b.bc.PollIntervalMs
	if v < 250 {
		v = 250
	}
	return v
}

func (b *Bridge) handleJoinStatus(w http.ResponseWriter, r *http.Request) {
	nowMs := b.nowMs()
	host := remoteHost(r)
	if !b.allowRate("join-status:"+host, 240, 60000, nowMs) {
		writeBridgeError(w, http.StatusTooManyRequests, ErrRateLimited, "too many join status requests")
		return
	}
	var q JoinStatusQuery
	if !decodeBridgeBody(w, r, &q) {
		return
	}
	q.RequestID = strings.TrimSpace(q.RequestID)
	q.PollToken = strings.TrimSpace(q.PollToken)
	if q.RequestID == "" || q.PollToken == "" {
		writeBridgeError(w, http.StatusBadRequest, ErrBadRequest, "request_id and poll_token are required")
		return
	}
	raw, ok := b.kvGet(joinReqKey(q.RequestID))
	if !ok {
		writeBridgeError(w, http.StatusNotFound, ErrJoinNotFound, "join request not found")
		return
	}
	var rec joinRequestRecord
	if json.Unmarshal([]byte(raw), &rec) != nil {
		writeBridgeError(w, http.StatusInternalServerError, ErrInternal, "join request unreadable")
		return
	}
	if !b.sameSecretHash(rec.PollTokenHash, q.PollToken) {
		writeBridgeError(w, http.StatusUnauthorized, ErrAuth, "poll token invalid")
		return
	}
	resp := JoinStatusResponse{RequestID: rec.RequestID, Status: rec.Status, DecidedAtMs: rec.DecidedAtMs, DecidedBy: rec.DecidedBy}
	switch rec.Status {
	case JoinStateRejected:
		resp.Reason = rec.DecisionComment
	case JoinStateApproved:
		resp.PeerBridgeID = b.bc.BridgeID
		resp.PeerCoreID = strings.TrimSpace(b.cfg.CoreID)
		resp.PeerPublicKey = sign.EncodePublicKey(b.PublicKey())
		resp.PeerEndpoint = strings.TrimRight(strings.TrimSpace(b.cfg.NorthboundBaseURL), "/")
		resp.PeerCAPEM = b.transportCAPEM()
		resp.AllowedDepts = append([]string(nil), rec.AllowedDepts...)
		resp.MaxSensitivity = rec.MaxSensitivity
	}
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *Bridge) loadJoinRequest(id string) (joinRequestRecord, bool) {
	raw, ok := b.kvGet(joinReqKey(strings.TrimSpace(id)))
	if !ok || strings.TrimSpace(raw) == "" {
		return joinRequestRecord{}, false
	}
	var rec joinRequestRecord
	if json.Unmarshal([]byte(raw), &rec) != nil {
		return joinRequestRecord{}, false
	}
	return rec, true
}

func (b *Bridge) DecideJoinRequest(requestID, decision, actor, comment string) (map[string]any, error) {
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	requestID = strings.TrimSpace(requestID)
	rec, ok := b.loadJoinRequest(requestID)
	if !ok {
		return nil, adminErr(http.StatusNotFound, "not_found", "join request not found")
	}
	if rec.Status != JoinStatePending {
		return nil, adminErr(http.StatusConflict, "conflict", "join request is not pending (status="+rec.Status+")")
	}
	decision = strings.ToLower(strings.TrimSpace(decision))
	comment = strings.TrimSpace(comment)
	nowMs := b.nowMs()
	switch decision {
	case JoinStateRejected:
		if comment == "" {
			return nil, adminErr(http.StatusBadRequest, "bad_request", "rejection requires a non-empty reason")
		}
		rec.Status = JoinStateRejected
		rec.DecidedAtMs = nowMs
		rec.DecidedBy = actor
		rec.DecisionComment = comment
		if perr := b.kvPutJSON(joinReqKey(rec.RequestID), rec); perr != nil {
			return nil, adminErr(http.StatusInternalServerError, "internal", "persist join request failed")
		}
		b.updateInvitation(rec.InviteID, InviteStateRejected, rec.RequestID, "", nowMs)
		b.auditAdmin(actor, "bridge_join_rejected", map[string]string{
			"request_id": rec.RequestID, "invite_id": rec.InviteID, "origin_core_id": rec.OriginCoreID,
			"origin_bridge_id": rec.OriginBridgeID, "origin_fingerprint": rec.OriginFingerprint, "reason": comment,
		})
		return map[string]any{"ok": true, "request_id": rec.RequestID, "status": JoinStateRejected}, nil
	case JoinStateApproved:
		en := true
		spec := PeerSpec{
			PeerID: rec.OriginBridgeID, CoreID: rec.OriginCoreID, Endpoint: rec.OriginEndpoint,
			PublicKey: rec.OriginPublicKey, AllowedDepts: rec.AllowedDepts, MaxSensitivity: rec.MaxSensitivity,
			Note: rec.Note, Enabled: &en,
		}
		if strings.TrimSpace(rec.OriginCAPEM) != "" {
			path, werr := b.writePeerCAFile(rec.OriginBridgeID, []byte(rec.OriginCAPEM))
			if werr != nil {
				return nil, adminErr(http.StatusBadRequest, "bad_request", "origin ca pem invalid: "+werr.Error())
			}
			spec.CAFile = path
		} else {
			_ = os.Remove(b.peerCAPath(rec.OriginBridgeID))
		}
		if _, verr := b.validatePeerConfig(config.BridgePeerConfig{
			PeerID: spec.PeerID, CoreID: spec.CoreID, Endpoint: spec.Endpoint, PublicKey: spec.PublicKey,
			CAFile: spec.CAFile, AllowedDepts: spec.AllowedDepts, MaxSensitivity: spec.MaxSensitivity,
			Note: spec.Note, Enabled: &en,
		}); verr != nil {
			return nil, verr
		}
		extra := map[string]string{"join_request_id": rec.RequestID}
		if b.peerByID(spec.PeerID) == nil {
			if _, aerr := b.addPeerLocked(actor, spec, PeerOriginInvite, rec.RequestID, extra); aerr != nil {
				return nil, aerr
			}
		} else {
			patch := PeerPatch{
				CoreID: &spec.CoreID, Endpoint: &spec.Endpoint, PublicKey: &spec.PublicKey, CAFile: &spec.CAFile,
				AllowedDepts: &spec.AllowedDepts, MaxSensitivity: &spec.MaxSensitivity, Note: &spec.Note, Enabled: &en,
			}
			if _, uerr := b.updatePeerLocked(actor, spec.PeerID, patch, extra); uerr != nil {
				return nil, uerr
			}
		}
		rec.Status = JoinStateApproved
		rec.DecidedAtMs = nowMs
		rec.DecidedBy = actor
		rec.DecisionComment = comment
		rec.AppliedPeerID = spec.PeerID
		if perr := b.kvPutJSON(joinReqKey(rec.RequestID), rec); perr != nil {
			return nil, adminErr(http.StatusInternalServerError, "internal", "persist join request failed")
		}
		b.updateInvitation(rec.InviteID, InviteStateUsed, rec.RequestID, spec.PeerID, nowMs)
		b.auditAdmin(actor, "bridge_join_approved", map[string]string{
			"request_id": rec.RequestID, "invite_id": rec.InviteID, "peer_id": spec.PeerID,
			"core_id": spec.CoreID, "origin_fingerprint": rec.OriginFingerprint,
			"allowed_depts": strings.Join(spec.AllowedDepts, ","), "max_sensitivity": spec.MaxSensitivity,
		})
		return map[string]any{"ok": true, "request_id": rec.RequestID, "status": JoinStateApproved, "peer_id": spec.PeerID, "core_id": spec.CoreID}, nil
	default:
		return nil, adminErr(http.StatusBadRequest, "bad_request", "decision must be approved or rejected")
	}
}

func (b *Bridge) AdminJoinRequests() []map[string]any {
	out := []map[string]any{}
	for _, raw := range b.kvList("bridge:join_req:") {
		var rec joinRequestRecord
		if json.Unmarshal([]byte(raw), &rec) != nil {
			continue
		}
		out = append(out, map[string]any{
			"request_id": rec.RequestID, "invite_id": rec.InviteID,
			"origin_core_id": rec.OriginCoreID, "origin_bridge_id": rec.OriginBridgeID,
			"origin_endpoint": rec.OriginEndpoint, "origin_fingerprint": rec.OriginFingerprint,
			"allowed_depts": rec.AllowedDepts, "max_sensitivity": rec.MaxSensitivity,
			"note": rec.Note, "requester": rec.Requester, "status": rec.Status,
			"created_at_ms": rec.CreatedAtMs, "decided_at_ms": rec.DecidedAtMs,
			"decided_by": rec.DecidedBy, "decision_comment": rec.DecisionComment,
			"applied_peer_id": rec.AppliedPeerID,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		si, sj := fmt.Sprint(out[i]["status"]), fmt.Sprint(out[j]["status"])
		if (si == JoinStatePending) != (sj == JoinStatePending) {
			return si == JoinStatePending
		}
		return fmt.Sprint(out[i]["created_at_ms"]) > fmt.Sprint(out[j]["created_at_ms"])
	})
	return out
}

func (b *Bridge) AdminJoinOut() []map[string]any {
	out := []map[string]any{}
	for _, raw := range b.kvList("bridge:join_out:") {
		var rec joinOutRecord
		if json.Unmarshal([]byte(raw), &rec) != nil {
			continue
		}
		out = append(out, map[string]any{
			"request_id": rec.RequestID, "endpoint": rec.Endpoint, "invite_id": rec.InviteID,
			"allowed_depts": rec.AllowedDepts, "max_sensitivity": rec.MaxSensitivity, "note": rec.Note,
			"status": rec.Status, "reason": rec.Reason, "last_error": rec.LastError,
			"peer_id": rec.PeerID, "core_id": rec.CoreID, "requested_by": rec.RequestedBy,
			"created_at_ms": rec.CreatedAtMs, "updated_at_ms": rec.UpdatedAtMs,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return fmt.Sprint(out[i]["created_at_ms"]) > fmt.Sprint(out[j]["created_at_ms"])
	})
	return out
}

func certPinnedClient(timeout time.Duration, certFP string) *http.Client {
	tlsCfg := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}
	tlsCfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return errors.New("peer presented no certificate")
		}
		if strings.TrimSpace(certFP) == "" {
			return errors.New("invite code carries no certificate fingerprint")
		}
		if CertFingerprint(rawCerts[0]) != certFP {
			return errors.New("peer certificate fingerprint mismatch")
		}
		return nil
	}
	return &http.Client{Timeout: timeout, Transport: &http.Transport{TLSClientConfig: tlsCfg}}
}

func (b *Bridge) postJoinJSON(client *http.Client, endpoint, path string, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(b.ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var be BridgeError
		_ = json.Unmarshal(data, &be)
		if be.Code == "" {
			be.Code = ErrInternal
		}
		if be.Message == "" {
			be.Message = strings.TrimSpace(string(data))
		}
		return &remoteError{Status: resp.StatusCode, Code: be.Code, Message: truncate(be.Message, 240)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode %s response: %w", path, err)
	}
	return nil
}

func (b *Bridge) StartJoin(actor string, in JoinStartInput) (map[string]any, error) {
	in.Endpoint = strings.TrimRight(strings.TrimSpace(in.Endpoint), "/")
	in.InviteCode = strings.TrimSpace(in.InviteCode)
	in.Note = strings.TrimSpace(in.Note)
	in.OriginEndpoint = strings.TrimRight(strings.TrimSpace(in.OriginEndpoint), "/")
	if !validEndpointURL(in.Endpoint, b.bc, b.cfg) {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "endpoint must be a valid http(s) URL")
	}
	payload, perr := ParseInviteCode(in.InviteCode)
	if perr != nil {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "invite code is malformed")
	}
	depts := normalizeDepts(in.AllowedDepts)
	if len(depts) == 0 || len(depts) > 20 {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "allowed_depts must contain 1-20 entries")
	}
	for _, d := range depts {
		if !validDeptToken(d) {
			return nil, adminErr(http.StatusBadRequest, "bad_request", "allowed_depts contains invalid department identifier")
		}
	}
	maxSens := strings.ToUpper(strings.TrimSpace(in.MaxSensitivity))
	if maxSens == "" {
		maxSens = b.bc.MaxSensitivity
	}
	if !validSensitivityValue(maxSens) {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "max_sensitivity must be S0, S1, S2 or S3")
	}
	if len(in.Note) > 512 {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "note is too long")
	}
	if in.OriginEndpoint == "" {
		in.OriginEndpoint = strings.TrimRight(strings.TrimSpace(b.cfg.NorthboundBaseURL), "/")
	}
	if !validEndpointURL(in.OriginEndpoint, b.bc, b.cfg) {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "origin endpoint is not configured; set northbound_base_url or pass origin_endpoint")
	}
	u, _ := url.Parse(in.Endpoint)
	if strings.EqualFold(u.Scheme, "https") && strings.TrimSpace(payload.CertFP) == "" {
		return nil, adminErr(http.StatusBadRequest, "bad_request", "invite code carries no certificate fingerprint for https endpoint")
	}
	client := certPinnedClient(time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond+2*time.Second, payload.CertFP)
	reqBody := JoinRequestBody{
		ProtocolVersion: ProtocolVersion, InviteCode: in.InviteCode,
		OriginCoreID: strings.TrimSpace(b.cfg.CoreID), OriginBridgeID: b.bc.BridgeID,
		OriginEndpoint: in.OriginEndpoint, OriginPublicKey: sign.EncodePublicKey(b.PublicKey()),
		OriginCAPEM: b.transportCAPEM(), AllowedDepts: depts, MaxSensitivity: maxSens,
		Note: in.Note, Requester: actor,
	}
	var resp JoinRequestResponse
	if err := b.postJoinJSON(client, in.Endpoint, "/hub/v1/bridge/join/request", reqBody, &resp); err != nil {
		msg := err.Error()
		var re *remoteError
		if errors.As(err, &re) {
			status := http.StatusBadGateway
			switch re.Status {
			case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusConflict, http.StatusTooManyRequests:
				status = re.Status
				if status == http.StatusUnauthorized || status == http.StatusForbidden {
					status = http.StatusBadRequest
				}
			}
			return nil, &AdminError{Status: status, Code: "peer_rejected", Message: "peer rejected join request: " + re.Message}
		}
		return nil, adminErr(http.StatusBadGateway, "peer_unreachable", "cannot reach peer stargate: "+truncate(msg, 200))
	}
	if !resp.Accepted || strings.TrimSpace(resp.RequestID) == "" || strings.TrimSpace(resp.PollToken) == "" {
		return nil, adminErr(http.StatusBadGateway, "bad_response", "peer returned an invalid join response")
	}
	nowMs := b.nowMs()
	rec := joinOutRecord{
		RequestID: resp.RequestID, PollToken: resp.PollToken, Endpoint: in.Endpoint,
		CertFP: payload.CertFP, InviteID: payload.ID, AllowedDepts: depts, MaxSensitivity: maxSens,
		Note: in.Note, OriginEndpoint: in.OriginEndpoint, RequestedBy: actor,
		Status: JoinStatePending, CreatedAtMs: nowMs, UpdatedAtMs: nowMs,
	}
	if perr2 := b.kvPutJSON(joinOutKey(rec.RequestID), rec); perr2 != nil {
		return nil, adminErr(http.StatusInternalServerError, "internal", "persist join request failed")
	}
	b.auditAdmin(actor, "bridge_join_started", map[string]string{
		"request_id": rec.RequestID, "invite_id": rec.InviteID, "endpoint": rec.Endpoint,
		"allowed_depts": strings.Join(depts, ","), "max_sensitivity": maxSens,
	})
	return map[string]any{
		"ok": true, "request_id": rec.RequestID, "status": JoinStatePending,
		"invite_id": rec.InviteID, "endpoint": rec.Endpoint,
		"allowed_depts": rec.AllowedDepts, "max_sensitivity": rec.MaxSensitivity,
		"created_at_ms": rec.CreatedAtMs,
	}, nil
}

func (b *Bridge) runJoinPoller() {
	interval := time.Duration(b.bc.PollIntervalMs) * time.Millisecond
	if interval < 300*time.Millisecond {
		interval = 300 * time.Millisecond
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-b.ctx.Done():
			return
		case <-tick.C:
		}
		b.pollJoinsOnce()
	}
}

func (b *Bridge) pollJoinsOnce() {
	for _, raw := range b.kvList("bridge:join_out:") {
		var rec joinOutRecord
		if json.Unmarshal([]byte(raw), &rec) != nil || rec.Status != JoinStatePending {
			continue
		}
		b.pollJoinOnce(&rec)
	}
}

func (b *Bridge) pollJoinOnce(rec *joinOutRecord) {
	client := certPinnedClient(time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond+2*time.Second, rec.CertFP)
	var resp JoinStatusResponse
	err := b.postJoinJSON(client, rec.Endpoint, "/hub/v1/bridge/join/status", JoinStatusQuery{RequestID: rec.RequestID, PollToken: rec.PollToken}, &resp)
	if err != nil {
		reason := truncate(err.Error(), 160)
		var re *remoteError
		if errors.As(err, &re) && re.Code == ErrJoinNotFound {
			rec.Status = JoinStateRejected
			rec.Reason = "request_not_found"
			rec.UpdatedAtMs = b.nowMs()
			_ = b.kvPutJSON(joinOutKey(rec.RequestID), *rec)
			b.auditAdmin(rec.RequestedBy, "bridge_join_rejected", map[string]string{"request_id": rec.RequestID, "reason": "request_not_found"})
			return
		}
		if rec.LastError != reason {
			rec.LastError = reason
			rec.UpdatedAtMs = b.nowMs()
			_ = b.kvPutJSON(joinOutKey(rec.RequestID), *rec)
		}
		return
	}
	switch resp.Status {
	case JoinStatePending:
		if rec.LastError != "" {
			rec.LastError = ""
			rec.UpdatedAtMs = b.nowMs()
			_ = b.kvPutJSON(joinOutKey(rec.RequestID), *rec)
		}
	case JoinStateApproved:
		if aerr := b.applyApprovedJoin(rec, resp); aerr != nil {
			reason := truncate(aerr.Error(), 160)
			if rec.LastError != reason {
				rec.LastError = reason
				rec.UpdatedAtMs = b.nowMs()
				_ = b.kvPutJSON(joinOutKey(rec.RequestID), *rec)
			}
		}
	case JoinStateRejected:
		rec.Status = JoinStateRejected
		rec.Reason = resp.Reason
		rec.LastError = ""
		rec.UpdatedAtMs = b.nowMs()
		_ = b.kvPutJSON(joinOutKey(rec.RequestID), *rec)
		b.auditAdmin(rec.RequestedBy, "bridge_join_rejected", map[string]string{
			"request_id": rec.RequestID, "invite_id": rec.InviteID, "reason": truncate(resp.Reason, 160),
		})
	}
}

func (b *Bridge) applyApprovedJoin(rec *joinOutRecord, resp JoinStatusResponse) error {
	if strings.TrimSpace(resp.PeerBridgeID) == "" || strings.TrimSpace(resp.PeerPublicKey) == "" {
		return errors.New("approved response missing peer identity")
	}
	en := true
	spec := PeerSpec{
		PeerID: resp.PeerBridgeID, CoreID: resp.PeerCoreID, Endpoint: rec.Endpoint,
		PublicKey: resp.PeerPublicKey, AllowedDepts: resp.AllowedDepts, MaxSensitivity: resp.MaxSensitivity,
		Note: rec.Note, Enabled: &en,
	}
	if len(spec.AllowedDepts) == 0 {
		spec.AllowedDepts = rec.AllowedDepts
	}
	if strings.TrimSpace(spec.MaxSensitivity) == "" {
		spec.MaxSensitivity = rec.MaxSensitivity
	}
	if strings.TrimSpace(resp.PeerCAPEM) != "" {
		if perr := validateCertPEM([]byte(resp.PeerCAPEM)); perr != nil {
			return errors.New("peer ca pem invalid")
		}
		path, werr := b.writePeerCAFile(spec.PeerID, []byte(resp.PeerCAPEM))
		if werr != nil {
			return werr
		}
		spec.CAFile = path
	} else {
		_ = os.Remove(b.peerCAPath(spec.PeerID))
	}
	b.adminMu.Lock()
	defer b.adminMu.Unlock()
	extra := map[string]string{"join_request_id": rec.RequestID}
	if b.peerByID(spec.PeerID) == nil {
		if _, aerr := b.addPeerLocked(rec.RequestedBy, spec, PeerOriginInvite, rec.RequestID, extra); aerr != nil {
			return aerr
		}
	} else {
		patch := PeerPatch{
			CoreID: &spec.CoreID, Endpoint: &spec.Endpoint, PublicKey: &spec.PublicKey, CAFile: &spec.CAFile,
			AllowedDepts: &spec.AllowedDepts, MaxSensitivity: &spec.MaxSensitivity, Note: &spec.Note, Enabled: &en,
		}
		if _, uerr := b.updatePeerLocked(rec.RequestedBy, spec.PeerID, patch, extra); uerr != nil {
			return uerr
		}
	}
	rec.Status = JoinStateApproved
	rec.PeerID = spec.PeerID
	rec.CoreID = spec.CoreID
	rec.Reason = ""
	rec.LastError = ""
	rec.UpdatedAtMs = b.nowMs()
	if perr := b.kvPutJSON(joinOutKey(rec.RequestID), *rec); perr != nil {
		return perr
	}
	b.auditAdmin(rec.RequestedBy, "bridge_join_completed", map[string]string{
		"request_id": rec.RequestID, "invite_id": rec.InviteID, "peer_id": spec.PeerID, "core_id": spec.CoreID,
		"public_key_fingerprint": KeyFingerprint(b.peerByID(spec.PeerID).publicKey()),
	})
	return nil
}

func (b *Bridge) AdminOverview() map[string]any {
	status := b.Status()
	return map[string]any{
		"enabled": true, "identity": status["identity"], "peers": status["peers"],
		"connected_peers": status["connected_peers"], "quarantined_peers": status["quarantined_peers"],
		"invitations": b.AdminListInvitations(), "requests": b.AdminJoinRequests(), "joins": b.AdminJoinOut(),
	}
}
