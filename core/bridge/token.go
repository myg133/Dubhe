package bridge

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/shared/sign"
)

const (
	tokenPrefix    = "bridge1."
	tokenSignLabel = "bridge-token-v1|"
	tokenTTLMs     = 60_000
	tokenSkewMs    = 5 * 60_000
)

type TokenClaims struct {
	Issuer      string `json:"iss"`
	Subject     string `json:"sub"`
	Audience    string `json:"aud"`
	IssuedAtMs  int64  `json:"iat_ms"`
	ExpiresAtMs int64  `json:"exp_ms"`
	JTI         string `json:"jti"`
}

func IssueToken(kp *sign.KeyPair, claims TokenClaims) (string, error) {
	if kp == nil {
		return "", errors.New("bridge: keypair required")
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	sig := kp.Sign([]byte(tokenSignLabel + payload))
	return tokenPrefix + payload + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func NewTokenClaims(issuer, subject, audience string, nowMs int64) TokenClaims {
	return TokenClaims{
		Issuer: issuer, Subject: subject, Audience: audience,
		IssuedAtMs: nowMs, ExpiresAtMs: nowMs + tokenTTLMs, JTI: "jti-" + uuid.NewString(),
	}
}

func ParseToken(raw string) (*TokenClaims, string, []byte, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, tokenPrefix) {
		return nil, "", nil, errors.New("token prefix")
	}
	rest := strings.TrimPrefix(raw, tokenPrefix)
	parts := strings.Split(rest, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, "", nil, errors.New("token format")
	}
	payloadRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, "", nil, errors.New("token payload")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, "", nil, errors.New("token signature")
	}
	var claims TokenClaims
	if err := json.Unmarshal(payloadRaw, &claims); err != nil {
		return nil, "", nil, errors.New("token claims")
	}
	if claims.Issuer == "" || claims.Subject == "" || claims.Audience == "" || claims.JTI == "" {
		return nil, "", nil, errors.New("token claims incomplete")
	}
	return &claims, parts[0], sig, nil
}

func VerifyTokenSignature(pub []byte, payloadPart string, sig []byte) bool {
	return sign.Verify(pub, []byte(tokenSignLabel+payloadPart), sig)
}

func nowMsOf(now func() time.Time) int64 {
	if now == nil {
		return time.Now().UnixMilli()
	}
	return now().UnixMilli()
}
