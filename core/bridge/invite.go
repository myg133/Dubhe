package bridge

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"

	"github.com/google/uuid"

	"agentos/core/config"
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

func inviteKey(id string) string { return "bridge:invite:" + id }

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
