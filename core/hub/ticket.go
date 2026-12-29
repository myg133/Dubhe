package hub

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"agentos/shared/sign"
)

type ticketPayload struct {
	ApprovalID  string `json:"approval_id"`
	ArgsDigest  string `json:"args_digest"`
	IssuedAtMs  int64  `json:"iat_ms"`
	ExpiresAtMs int64  `json:"exp_ms"`
}

func (s *Service) SignTicket(approvalID, argsDigest string, expiresAtMs int64) (string, error) {
	if expiresAtMs <= 0 {
		expiresAtMs = s.nowMs() + s.d.Cfg.ApprovalSLA()
	}
	raw, err := json.Marshal(ticketPayload{ApprovalID: approvalID, ArgsDigest: argsDigest, IssuedAtMs: s.nowMs(), ExpiresAtMs: expiresAtMs})
	if err != nil {
		return "", err
	}
	sig := s.d.Gov.KeyPair().Sign(raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (s *Service) VerifyTicket(ticket, approvalID, argsDigest string) (bool, string) {
	parts := strings.Split(strings.TrimSpace(ticket), ".")
	if len(parts) != 2 {
		return false, "malformed ticket"
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return false, "malformed ticket payload"
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false, "malformed ticket signature"
	}
	if !sign.Verify(s.d.Gov.KeyPair().Public, raw, sig) {
		return false, "ticket signature invalid"
	}
	var p ticketPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return false, "malformed ticket json"
	}
	if p.ApprovalID != approvalID {
		return false, "ticket approval_id mismatch"
	}
	if argsDigest != "" && p.ArgsDigest != argsDigest {
		return false, "ticket args_digest mismatch"
	}
	if p.ExpiresAtMs > 0 && s.nowMs() > p.ExpiresAtMs {
		return false, "ticket expired"
	}
	return true, ""
}
