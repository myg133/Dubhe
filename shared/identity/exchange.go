package identity

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	GrantTypeTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange"
	TokenTypeJWT           = "urn:ietf:params:oauth:token-type:jwt"
	TokenTypeAccess        = "urn:ietf:params:oauth:token-type:access_token"
	CoreActor              = "agentos-core"
)

type ExchangeRequest struct {
	SubjectToken   string
	Audience       string
	Scope          []string
	Actor          string
	TaskID         string
	RunID          string
	MaxSensitivity string
	TTL            time.Duration
}

type Exchanged struct {
	JTI            string
	Sub            string
	DeptID         string
	Roles          []string
	Scope          []string
	Audience       string
	Actor          string
	ActChain       []string
	MaxSensitivity string
	IssuedAtMs     int64
	ExpiresAtMs    int64
	TokenType      string
	AccessToken    string
}

type Exchanger interface {
	Mode() string
	Exchange(ctx context.Context, req ExchangeRequest) (*Exchanged, error)
}

func sensitivityRank(v string) (int, bool) {
	s := strings.ToUpper(strings.TrimSpace(v))
	if !strings.HasPrefix(s, "S") {
		return 0, false
	}
	switch s[1:] {
	case "0":
		return 0, true
	case "1":
		return 1, true
	case "2":
		return 2, true
	case "3":
		return 3, true
	}
	return 0, false
}

func audienceAllowed(aud string, allowed []string) bool {
	if aud == "" {
		return false
	}
	if len(allowed) == 0 {
		return true
	}
	for _, a := range allowed {
		if a == aud {
			return true
		}
	}
	return false
}

func scopeWithin(requested []string, permitted []string) ([]string, bool) {
	if len(permitted) == 0 {
		return nil, len(requested) == 0
	}
	if len(requested) == 0 {
		return append([]string(nil), permitted...), true
	}
	c := &Claims{Scope: permitted}
	out := make([]string, 0, len(requested))
	for _, s := range requested {
		if strings.TrimSpace(s) == "" {
			continue
		}
		if !c.ScopePermits(s) {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func buildActChain(sub string, actors []string, finalActor string) []string {
	chain := []string{}
	if sub != "" {
		chain = append(chain, sub)
	}
	for _, a := range actors {
		if a != "" && (len(chain) == 0 || chain[len(chain)-1] != a) {
			chain = append(chain, a)
		}
	}
	if finalActor != "" && (len(chain) == 0 || chain[len(chain)-1] != finalActor) {
		chain = append(chain, finalActor)
	}
	return chain
}

type LocalExchanger struct {
	SubjectVerifier  *Verifier
	Signer           *Signer
	AllowedAudiences []string
	Actor            string
	DefaultTTL       time.Duration
	MaxTTL           time.Duration
	Now              func() time.Time
}

func (e *LocalExchanger) Mode() string { return "local" }

func (e *LocalExchanger) clock() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *LocalExchanger) Exchange(ctx context.Context, req ExchangeRequest) (*Exchanged, error) {
	if strings.TrimSpace(req.SubjectToken) == "" {
		return nil, NewAuthError(CodeTokenExchangeFailed, "missing subject_token")
	}
	if e.SubjectVerifier == nil {
		return nil, NewAuthError(CodeTokenExchangeFailed, "idp verifier is not configured")
	}
	claims, err := e.SubjectVerifier.Verify(req.SubjectToken)
	if err != nil {
		return nil, err
	}
	actor := req.Actor
	if actor == "" {
		actor = e.Actor
	}
	if actor == "" {
		actor = CoreActor
	}
	if actor != CoreActor {
		return nil, NewAuthError(CodeTokenExchangeFailed, fmt.Sprintf("act mismatch: requested actor %q != %q", actor, CoreActor))
	}
	if !audienceAllowed(req.Audience, e.AllowedAudiences) {
		return nil, NewAuthError(CodeAudienceMismatch, fmt.Sprintf("requested audience %q is not allowed", req.Audience))
	}
	scope, ok := scopeWithin(req.Scope, claims.Scope)
	if !ok {
		return nil, NewAuthError(CodeScopeEscalation, fmt.Sprintf("requested scope %v exceeds subject token scope %v", req.Scope, claims.Scope))
	}
	subjectCeiling := claims.MaxSensitivity
	if subjectCeiling == "" {
		subjectCeiling = "S3"
	}
	maxSens := req.MaxSensitivity
	if maxSens == "" {
		maxSens = subjectCeiling
	} else {
		cr, ok1 := sensitivityRank(maxSens)
		sr, ok2 := sensitivityRank(subjectCeiling)
		if !ok1 || !ok2 || cr > sr {
			return nil, NewAuthError(CodeScopeEscalation, fmt.Sprintf("requested max_sensitivity %q exceeds subject ceiling %q", maxSens, subjectCeiling))
		}
	}
	now := e.clock()
	ttl := req.TTL
	if ttl <= 0 {
		ttl = e.DefaultTTL
	}
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	maxTTL := e.MaxTTL
	if maxTTL <= 0 {
		maxTTL = 5 * time.Minute
	}
	if ttl > maxTTL {
		ttl = maxTTL
	}
	exp := now.Add(ttl)
	if claims.ExpiresAt > 0 {
		subjExp := time.Unix(claims.ExpiresAt, 0)
		if subjExp.Before(exp) {
			exp = subjExp
		}
	}
	if !exp.After(now) {
		return nil, NewAuthError(CodeTokenExchangeFailed, "subject token expired")
	}
	jti := uuid.NewString()
	chain := buildActChain(claims.Subject, claims.Actors, actor)
	if len(claims.ActChain) > 0 {
		combined := []string{}
		for _, x := range claims.ActChain {
			if x != "" && (len(combined) == 0 || combined[len(combined)-1] != x) {
				combined = append(combined, x)
			}
		}
		if len(combined) > 0 {
			chain = buildActChain("", combined, actor)
		}
	}
	ex := &Exchanged{
		JTI:            jti,
		Sub:            claims.Subject,
		DeptID:         claims.DeptID,
		Roles:          append([]string(nil), claims.Roles...),
		Scope:          scope,
		Audience:       req.Audience,
		Actor:          actor,
		ActChain:       chain,
		MaxSensitivity: maxSens,
		IssuedAtMs:     now.UnixMilli(),
		ExpiresAtMs:    exp.UnixMilli(),
		TokenType:      "urn:agentos:params:oauth:token-type:requester-token",
	}
	if e.Signer != nil {
		tok, err := e.Signer.Sign(Claims{
			Issuer:         e.Signer.Issuer,
			Subject:        ex.Sub,
			Audience:       []string{ex.Audience},
			ExpiresAt:      exp.Unix(),
			DeptID:         ex.DeptID,
			Roles:          ex.Roles,
			Scope:          ex.Scope,
			MaxSensitivity: ex.MaxSensitivity,
			JTI:            ex.JTI,
			Actors:         []string{actor},
			ActChain:       ex.ActChain,
		})
		if err != nil {
			return nil, WrapAuthError(CodeTokenExchangeFailed, "sign local access token failed", err)
		}
		ex.AccessToken = tok
	}
	return ex, nil
}

type IdPExchanger struct {
	TokenURL         string
	ClientID         string
	ClientSecret     string
	SubjectVerifier  *Verifier
	AccessVerifier   *Verifier
	AllowedAudiences []string
	Actor            string
	HTTPClient       *http.Client
	Now              func() time.Time
	MaxTTL           time.Duration
}

func (e *IdPExchanger) Mode() string { return "idp" }

func (e *IdPExchanger) clock() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *IdPExchanger) Exchange(ctx context.Context, req ExchangeRequest) (*Exchanged, error) {
	if strings.TrimSpace(req.SubjectToken) == "" {
		return nil, NewAuthError(CodeTokenExchangeFailed, "missing subject_token")
	}
	if e.TokenURL == "" {
		return nil, NewAuthError(CodeTokenExchangeFailed, "idp token_url is not configured")
	}
	actor := req.Actor
	if actor == "" {
		actor = e.Actor
	}
	if actor == "" {
		actor = CoreActor
	}
	if actor != CoreActor {
		return nil, NewAuthError(CodeTokenExchangeFailed, fmt.Sprintf("act mismatch: requested actor %q != %q", actor, CoreActor))
	}
	if !audienceAllowed(req.Audience, e.AllowedAudiences) {
		return nil, NewAuthError(CodeAudienceMismatch, fmt.Sprintf("requested audience %q is not allowed", req.Audience))
	}
	var subjectClaims *Claims
	if e.SubjectVerifier != nil {
		c, err := e.SubjectVerifier.Verify(req.SubjectToken)
		if err != nil {
			return nil, err
		}
		subjectClaims = c
		if _, ok := scopeWithin(req.Scope, c.Scope); !ok {
			return nil, NewAuthError(CodeScopeEscalation, fmt.Sprintf("requested scope %v exceeds subject token scope %v", req.Scope, c.Scope))
		}
	}
	form := url.Values{}
	form.Set("grant_type", GrantTypeTokenExchange)
	form.Set("subject_token", req.SubjectToken)
	form.Set("subject_token_type", TokenTypeJWT)
	form.Set("requested_token_type", TokenTypeAccess)
	form.Set("audience", req.Audience)
	if len(req.Scope) > 0 {
		form.Set("scope", strings.Join(req.Scope, " "))
	}
	if e.ClientID != "" {
		form.Set("client_id", e.ClientID)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, e.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, WrapAuthError(CodeTokenExchangeFailed, "build token exchange request failed", err)
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if e.ClientID != "" && e.ClientSecret != "" {
		httpReq.SetBasicAuth(e.ClientID, e.ClientSecret)
	}
	client := e.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, WrapAuthError(CodeTokenExchangeFailed, "token exchange request failed", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, WrapAuthError(CodeTokenExchangeFailed, "read token exchange response failed", err)
	}
	var body struct {
		AccessToken     string `json:"access_token"`
		IssuedTokenType string `json:"issued_token_type"`
		TokenType       string `json:"token_type"`
		ExpiresIn       int64  `json:"expires_in"`
		Error           string `json:"error"`
		ErrorDesc       string `json:"error_description"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, WrapAuthError(CodeTokenExchangeFailed, "decode token exchange response failed", err)
	}
	if resp.StatusCode != http.StatusOK || body.AccessToken == "" {
		return nil, NewAuthError(CodeTokenExchangeFailed, fmt.Sprintf("idp token exchange failed: status=%d error=%s detail=%s", resp.StatusCode, body.Error, body.ErrorDesc))
	}
	if e.AccessVerifier == nil {
		return nil, NewAuthError(CodeTokenExchangeFailed, "idp access token verifier is not configured")
	}
	claims, err := e.AccessVerifier.Verify(body.AccessToken)
	if err != nil {
		return nil, err
	}
	if claims.Actor != CoreActor {
		return nil, NewAuthError(CodeTokenExchangeFailed, fmt.Sprintf("act mismatch: exchanged token actor %q != %q", claims.Actor, CoreActor))
	}
	if !audienceAllowed(req.Audience, e.AllowedAudiences) {
		return nil, NewAuthError(CodeAudienceMismatch, fmt.Sprintf("requested audience %q is not allowed", req.Audience))
	}
	if subjectClaims != nil {
		if _, ok := scopeWithin(claims.Scope, subjectClaims.Scope); !ok {
			return nil, NewAuthError(CodeScopeEscalation, "exchanged token scope exceeds subject token scope")
		}
	}
	if len(req.Scope) > 0 {
		if _, ok := scopeWithin(claims.Scope, req.Scope); !ok {
			return nil, NewAuthError(CodeScopeEscalation, "exchanged token scope exceeds requested scope")
		}
	} else if subjectClaims != nil {
		if _, ok := scopeWithin(claims.Scope, subjectClaims.Scope); !ok {
			return nil, NewAuthError(CodeScopeEscalation, "exchanged token scope exceeds subject token scope")
		}
	}
	now := e.clock()
	expMs := claims.ExpiresAt * 1000
	if expMs == 0 {
		expMs = now.Add(time.Duration(body.ExpiresIn) * time.Second).UnixMilli()
	}
	if e.MaxTTL > 0 {
		maxExpMs := now.Add(e.MaxTTL).UnixMilli()
		if expMs > maxExpMs {
			expMs = maxExpMs
		}
	}
	jti := claims.JTI
	if jti == "" {
		jti = uuid.NewString()
	}
	chain := claims.EffectiveActChain()
	if len(chain) == 0 {
		chain = buildActChain(claims.Subject, nil, CoreActor)
	}
	maxSens := claims.MaxSensitivity
	if maxSens == "" {
		maxSens = req.MaxSensitivity
	}
	if maxSens == "" {
		maxSens = "S3"
	}
	return &Exchanged{
		JTI:            jti,
		Sub:            claims.Subject,
		DeptID:         claims.DeptID,
		Roles:          append([]string(nil), claims.Roles...),
		Scope:          append([]string(nil), claims.Scope...),
		Audience:       req.Audience,
		Actor:          CoreActor,
		ActChain:       chain,
		MaxSensitivity: maxSens,
		IssuedAtMs:     now.UnixMilli(),
		ExpiresAtMs:    expMs,
		TokenType:      "urn:agentos:params:oauth:token-type:requester-token",
		AccessToken:    body.AccessToken,
	}, nil
}
