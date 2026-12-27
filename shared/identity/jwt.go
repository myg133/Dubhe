package identity

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"agentos/shared/sign"
)

type Claims struct {
	Issuer         string
	Subject        string
	Audience       []string
	ExpiresAt      int64
	NotBefore      int64
	IssuedAt       int64
	JTI            string
	DeptID         string
	Roles          []string
	Scope          []string
	MaxSensitivity string
	Actor          string
	Actors         []string
	ActChain       []string
	TokenUse       string
}

func decodeJSONString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

func decodeJSONInt(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0
	}
	if i, err := n.Int64(); err == nil {
		return i
	}
	if f, err := n.Float64(); err == nil {
		return int64(f)
	}
	return 0
}

func decodeJSONStringSlice(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err == nil {
		return out
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil && single != "" {
		return []string{single}
	}
	return nil
}

func decodeJSONScope(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err == nil {
		return out
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.Fields(s)
	}
	return nil
}

func parseActClaim(raw json.RawMessage) []string {
	var out []string
	depth := 0
	cur := raw
	for len(cur) > 0 && depth < 16 {
		var s string
		if err := json.Unmarshal(cur, &s); err == nil {
			if s != "" {
				out = append(out, s)
			}
			break
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(cur, &obj); err != nil {
			break
		}
		sub := decodeJSONString(obj["sub"])
		if sub != "" {
			out = append(out, sub)
		}
		cur = obj["act"]
		depth++
	}
	return out
}

func (c Claims) MarshalJSON() ([]byte, error) {
	m := map[string]any{}
	if c.Issuer != "" {
		m["iss"] = c.Issuer
	}
	if c.Subject != "" {
		m["sub"] = c.Subject
	}
	if len(c.Audience) == 1 {
		m["aud"] = c.Audience[0]
	} else if len(c.Audience) > 1 {
		m["aud"] = c.Audience
	}
	if c.ExpiresAt != 0 {
		m["exp"] = c.ExpiresAt
	}
	if c.NotBefore != 0 {
		m["nbf"] = c.NotBefore
	}
	if c.IssuedAt != 0 {
		m["iat"] = c.IssuedAt
	}
	if c.JTI != "" {
		m["jti"] = c.JTI
	}
	if c.DeptID != "" {
		m["dept_id"] = c.DeptID
	}
	if len(c.Roles) > 0 {
		m["roles"] = c.Roles
	}
	if len(c.Scope) > 0 {
		m["scope"] = c.Scope
	}
	if c.MaxSensitivity != "" {
		m["max_sensitivity"] = c.MaxSensitivity
	}
	if c.TokenUse != "" {
		m["token_use"] = c.TokenUse
	}
	actors := c.Actors
	if len(actors) == 0 && c.Actor != "" {
		actors = []string{c.Actor}
	}
	if len(actors) > 0 {
		var node map[string]any
		for i := len(actors) - 1; i >= 0; i-- {
			if actors[i] == "" {
				continue
			}
			n := map[string]any{"sub": actors[i]}
			if node != nil {
				n["act"] = node
			}
			node = n
		}
		if node != nil {
			m["act"] = node
		}
	}
	if len(c.ActChain) > 0 {
		m["act_chain"] = c.ActChain
	}
	return json.Marshal(m)
}

func (c *Claims) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	c.Issuer = decodeJSONString(raw["iss"])
	c.Subject = decodeJSONString(raw["sub"])
	c.Audience = decodeJSONStringSlice(raw["aud"])
	c.ExpiresAt = decodeJSONInt(raw["exp"])
	c.NotBefore = decodeJSONInt(raw["nbf"])
	c.IssuedAt = decodeJSONInt(raw["iat"])
	c.JTI = decodeJSONString(raw["jti"])
	c.DeptID = decodeJSONString(raw["dept_id"])
	c.Roles = decodeJSONStringSlice(raw["roles"])
	c.Scope = decodeJSONScope(raw["scope"])
	c.MaxSensitivity = decodeJSONString(raw["max_sensitivity"])
	c.TokenUse = decodeJSONString(raw["token_use"])
	c.ActChain = decodeJSONStringSlice(raw["act_chain"])
	c.Actors = nil
	c.Actor = ""
	if a, ok := raw["act"]; ok && len(a) > 0 {
		c.Actors = parseActClaim(a)
	}
	for _, a := range c.Actors {
		if a != "" {
			c.Actor = a
			break
		}
	}
	return nil
}

func (c *Claims) AudienceContains(aud string) bool {
	for _, a := range c.Audience {
		if a == aud {
			return true
		}
	}
	return false
}

func (c *Claims) HasRole(role string) bool {
	for _, r := range c.Roles {
		if r == role || r == "*" {
			return true
		}
	}
	return false
}

func (c *Claims) HasAnyRole(roles []string) bool {
	for _, r := range roles {
		if c.HasRole(r) {
			return true
		}
	}
	return false
}

func (c *Claims) ScopePermits(scope string) bool {
	for _, s := range c.Scope {
		if s == scope || s == "*" {
			return true
		}
	}
	return false
}

func (c *Claims) EffectiveActChain() []string {
	if len(c.ActChain) > 0 {
		return append([]string(nil), c.ActChain...)
	}
	out := []string{}
	if c.Subject != "" {
		out = append(out, c.Subject)
	}
	for _, a := range c.Actors {
		if a != "" && (len(out) == 0 || out[len(out)-1] != a) {
			out = append(out, a)
		}
	}
	return out
}

type JWK struct {
	Kty string `json:"kty"`
	Kid string `json:"kid,omitempty"`
	Use string `json:"use,omitempty"`
	Alg string `json:"alg,omitempty"`
	Crv string `json:"crv,omitempty"`
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
}

type JWKS struct {
	Keys []JWK `json:"keys"`
}

type Signer struct {
	Issuer string
	KeyID  string
	Keys   *sign.KeyPair
	TTL    time.Duration
	mu     sync.Mutex
	now    func() time.Time
}

func NewLocalSigner(issuer, keyID string, keys *sign.KeyPair) *Signer {
	if keyID == "" {
		keyID = "local-idp-1"
	}
	if issuer == "" {
		issuer = "agentos-local-idp"
	}
	return &Signer{Issuer: issuer, KeyID: keyID, Keys: keys, TTL: 5 * time.Minute}
}

func LoadLocalSigner(issuer, keyID, keyFile string) (*Signer, error) {
	if keyFile == "" {
		return nil, nil
	}
	kp, err := sign.LoadKeyPair(keyFile)
	if err != nil {
		return nil, fmt.Errorf("identity: load local signer key %s: %w", keyFile, err)
	}
	return NewLocalSigner(issuer, keyID, kp), nil
}

func (s *Signer) SetClock(fn func() time.Time) {
	s.mu.Lock()
	s.now = fn
	s.mu.Unlock()
}

func (s *Signer) clock() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func b64url(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *Signer) Sign(claims Claims) (string, error) {
	if s == nil || s.Keys == nil {
		return "", NewAuthError(CodeTokenExchangeFailed, "local signer is not configured")
	}
	now := s.clock()
	if claims.Issuer == "" {
		claims.Issuer = s.Issuer
	}
	if claims.IssuedAt == 0 {
		claims.IssuedAt = now.Unix()
	}
	if claims.ExpiresAt == 0 {
		ttl := s.TTL
		if ttl <= 0 {
			ttl = 5 * time.Minute
		}
		claims.ExpiresAt = now.Add(ttl).Unix()
	}
	if claims.JTI == "" {
		claims.JTI = uuid.NewString()
	}
	header := map[string]any{"alg": "EdDSA", "typ": "JWT", "kid": s.KeyID}
	hb, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	pb, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := b64url(hb) + "." + b64url(pb)
	sig := s.Keys.Sign([]byte(input))
	return input + "." + b64url(sig), nil
}

func (s *Signer) JWKS() *JWKS {
	if s == nil || s.Keys == nil {
		return &JWKS{Keys: []JWK{}}
	}
	return &JWKS{Keys: []JWK{{
		Kty: "OKP",
		Kid: s.KeyID,
		Use: "sig",
		Alg: "EdDSA",
		Crv: "Ed25519",
		X:   b64url(s.Keys.Public),
	}}}
}

func LoadJWKSFile(path string) (*JWKS, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("identity: read jwks file %s: %w", path, err)
	}
	var jwks JWKS
	if err := json.Unmarshal(raw, &jwks); err != nil {
		return nil, fmt.Errorf("identity: parse jwks file %s: %w", path, err)
	}
	return &jwks, nil
}

type Verifier struct {
	Issuer     string
	Audiences  []string
	Keys       *JWKS
	JWKSURL    string
	HTTPClient *http.Client
	CacheTTL   time.Duration
	Leeway     time.Duration
	mu         sync.Mutex
	now        func() time.Time
	fetchedAt  time.Time
	cached     *JWKS
}

func NewVerifier(issuer string, audiences []string, keys *JWKS) *Verifier {
	return &Verifier{Issuer: issuer, Audiences: append([]string(nil), audiences...), Keys: keys, CacheTTL: 5 * time.Minute, Leeway: 30 * time.Second}
}

func (v *Verifier) SetClock(fn func() time.Time) {
	v.mu.Lock()
	v.now = fn
	v.mu.Unlock()
}

func (v *Verifier) clock() time.Time {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.now != nil {
		return v.now()
	}
	return time.Now()
}

func (v *Verifier) loadKeys() (*JWKS, error) {
	if v.Keys != nil && len(v.Keys.Keys) > 0 {
		return v.Keys, nil
	}
	if v.JWKSURL == "" {
		return nil, errors.New("identity: no verification keys configured")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	ttl := v.CacheTTL
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if v.cached != nil && time.Since(v.fetchedAt) < ttl {
		return v.cached, nil
	}
	client := v.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	resp, err := client.Get(v.JWKSURL)
	if err != nil {
		if v.cached != nil {
			return v.cached, nil
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if v.cached != nil {
			return v.cached, nil
		}
		return nil, fmt.Errorf("identity: jwks http status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var jwks JWKS
	if err := json.Unmarshal(raw, &jwks); err != nil {
		return nil, err
	}
	v.cached = &jwks
	v.fetchedAt = time.Now()
	return &jwks, nil
}

func jwkPublicKey(j JWK) (crypto.PublicKey, bool) {
	switch j.Kty {
	case "OKP":
		if j.Crv != "" && j.Crv != "Ed25519" {
			return nil, false
		}
		x, err := base64.RawURLEncoding.DecodeString(j.X)
		if err != nil || len(x) != ed25519.PublicKeySize {
			return nil, false
		}
		return ed25519.PublicKey(x), true
	case "RSA":
		nb, err1 := base64.RawURLEncoding.DecodeString(j.N)
		eb, err2 := base64.RawURLEncoding.DecodeString(j.E)
		if err1 != nil || err2 != nil || len(nb) == 0 || len(eb) == 0 {
			return nil, false
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: int(new(big.Int).SetBytes(eb).Int64())}, true
	case "EC":
		if j.Crv != "P-256" {
			return nil, false
		}
		xb, err1 := base64.RawURLEncoding.DecodeString(j.X)
		yb, err2 := base64.RawURLEncoding.DecodeString(j.Y)
		if err1 != nil || err2 != nil {
			return nil, false
		}
		return &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(xb), Y: new(big.Int).SetBytes(yb)}, true
	}
	return nil, false
}

func algMatchesJKty(alg, kty string) bool {
	switch alg {
	case "EdDSA":
		return kty == "OKP"
	case "RS256":
		return kty == "RSA"
	case "ES256":
		return kty == "EC"
	}
	return false
}

func verifySignature(alg string, key crypto.PublicKey, signingInput, sig []byte) bool {
	switch alg {
	case "EdDSA":
		pub, ok := key.(ed25519.PublicKey)
		return ok && ed25519.Verify(pub, signingInput, sig)
	case "RS256":
		pub, ok := key.(*rsa.PublicKey)
		if !ok {
			return false
		}
		sum := sha256.Sum256(signingInput)
		return rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig) == nil
	case "ES256":
		pub, ok := key.(*ecdsa.PublicKey)
		if !ok || len(sig) != 64 {
			return false
		}
		sum := sha256.Sum256(signingInput)
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		return ecdsa.Verify(pub, sum[:], r, s)
	}
	return false
}

func (v *Verifier) Verify(raw string) (*Claims, error) {
	if v == nil {
		return nil, NewAuthError(CodeTokenExchangeFailed, "token verifier is not configured")
	}
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(parts) != 3 {
		return nil, NewAuthError(CodeTokenExchangeFailed, "malformed token")
	}
	hb, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, NewAuthError(CodeTokenExchangeFailed, "malformed token header")
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(hb, &header); err != nil {
		return nil, NewAuthError(CodeTokenExchangeFailed, "malformed token header")
	}
	if header.Alg == "" || strings.EqualFold(header.Alg, "none") {
		return nil, NewAuthError(CodeTokenExchangeFailed, "token alg not allowed")
	}
	keys, err := v.loadKeys()
	if err != nil {
		return nil, WrapAuthError(CodeTokenExchangeFailed, "verification keys unavailable", err)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, NewAuthError(CodeTokenExchangeFailed, "malformed token signature")
	}
	signingInput := []byte(parts[0] + "." + parts[1])
	verified := false
	matchedKey := false
	for _, j := range keys.Keys {
		if !algMatchesJKty(header.Alg, j.Kty) {
			continue
		}
		if header.Kid != "" && j.Kid != "" && header.Kid != j.Kid {
			continue
		}
		pub, ok := jwkPublicKey(j)
		if !ok {
			continue
		}
		matchedKey = true
		if verifySignature(header.Alg, pub, signingInput, sig) {
			verified = true
			break
		}
	}
	if !matchedKey {
		return nil, NewAuthError(CodeTokenExchangeFailed, "no matching verification key")
	}
	if !verified {
		return nil, NewAuthError(CodeTokenExchangeFailed, "token signature invalid")
	}
	pb, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, NewAuthError(CodeTokenExchangeFailed, "malformed token payload")
	}
	var claims Claims
	if err := json.Unmarshal(pb, &claims); err != nil {
		return nil, NewAuthError(CodeTokenExchangeFailed, "malformed token claims")
	}
	now := v.clock()
	leeway := v.Leeway
	if leeway < 0 {
		leeway = 0
	}
	if v.Issuer != "" && claims.Issuer != v.Issuer {
		return nil, NewAuthError(CodeTokenExchangeFailed, fmt.Sprintf("token issuer mismatch: got %q want %q", claims.Issuer, v.Issuer))
	}
	if claims.ExpiresAt <= 0 {
		return nil, NewAuthError(CodeTokenExchangeFailed, "token missing exp")
	}
	if now.After(time.Unix(claims.ExpiresAt, 0).Add(leeway)) {
		return nil, NewAuthError(CodeTokenExchangeFailed, "token expired")
	}
	if claims.NotBefore > 0 && now.Add(leeway).Before(time.Unix(claims.NotBefore, 0)) {
		return nil, NewAuthError(CodeTokenExchangeFailed, "token not yet valid")
	}
	if len(v.Audiences) > 0 {
		ok := false
		for _, want := range v.Audiences {
			if claims.AudienceContains(want) {
				ok = true
				break
			}
		}
		if !ok {
			return nil, NewAuthError(CodeAudienceMismatch, fmt.Sprintf("token audience %v not accepted", claims.Audience))
		}
	}
	if strings.TrimSpace(claims.Subject) == "" {
		return nil, NewAuthError(CodeTokenExchangeFailed, "token missing sub")
	}
	return &claims, nil
}
