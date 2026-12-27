package governance

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/shared/identity"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type IdentityRuntime struct {
	Provider         string
	TrustDomain      string
	Mode             string
	UserVerifier     *identity.Verifier
	AccessVerifier   *identity.Verifier
	ControlVerifier  *identity.Verifier
	Exchanger        identity.Exchanger
	Signer           *identity.Signer
	AllowedAudiences []string
	ControlAudience  string
}

func BuildIdentityRuntime(cfg *config.Config) (*IdentityRuntime, error) {
	sec := cfg.Security.Identity
	rt := &IdentityRuntime{Provider: sec.Provider, TrustDomain: sec.TrustDomain, Mode: sec.TokenExchange.Mode}
	if rt.Provider == "" {
		rt.Provider = "local"
	}
	if rt.TrustDomain == "" {
		rt.TrustDomain = "agentos.local"
	}
	if rt.Mode == "" {
		rt.Mode = "local"
	}
	idp := sec.IdP
	idpConfigured := idp.LocalKeyFile != "" || idp.JWKSURL != "" || idp.JWKSFile != "" || idp.Issuer != ""
	if !idpConfigured {
		return rt, nil
	}
	issuer := idp.Issuer
	if issuer == "" {
		issuer = "agentos-local-idp"
	}
	var keys *identity.JWKS
	var signer *identity.Signer
	var err error
	if idp.LocalKeyFile != "" {
		signer, err = identity.LoadLocalSigner(issuer, idp.LocalKeyID, idp.LocalKeyFile)
		if err != nil {
			return nil, err
		}
		keys = signer.JWKS()
	} else if idp.JWKSFile != "" {
		keys, err = identity.LoadJWKSFile(idp.JWKSFile)
		if err != nil {
			return nil, err
		}
	}
	userAud := append([]string(nil), idp.Audience...)
	if len(userAud) == 0 {
		userAud = []string{"agentos"}
	}
	controlAud := idp.ControlAudience
	if controlAud == "" {
		controlAud = "agentos-control"
	}
	allowed := append([]string(nil), sec.TokenExchange.AllowedAudiences...)
	if len(allowed) == 0 {
		allowed = append(allowed, controlAud)
		for _, tp := range cfg.ExpectedTouchpoints {
			if tp.TouchpointID != "" {
				allowed = append(allowed, tp.TouchpointID)
			}
		}
	} else {
		found := false
		for _, a := range allowed {
			if a == controlAud {
				found = true
				break
			}
		}
		if !found {
			allowed = append(allowed, controlAud)
		}
	}
	userVerifier := identity.NewVerifier(issuer, userAud, keys)
	if keys == nil {
		userVerifier.JWKSURL = idp.JWKSURL
	}
	accessVerifier := identity.NewVerifier(issuer, allowed, keys)
	if keys == nil {
		accessVerifier.JWKSURL = idp.JWKSURL
	}
	controlVerifier := identity.NewVerifier(issuer, []string{controlAud}, keys)
	if keys == nil {
		controlVerifier.JWKSURL = idp.JWKSURL
	}
	rt.UserVerifier = userVerifier
	rt.AccessVerifier = accessVerifier
	rt.ControlVerifier = controlVerifier
	rt.Signer = signer
	rt.AllowedAudiences = allowed
	rt.ControlAudience = controlAud
	ttl := time.Duration(sec.TokenExchange.TTLMs) * time.Millisecond
	maxTTLMs := sec.TokenExchange.MaxTTLMs
	if maxTTLMs <= 0 {
		maxTTLMs = config.DefaultTokenTTLAbsoluteMs
	}
	if capMs := cfg.EffectiveTokenTTLMaxMs(); capMs > 0 && capMs < maxTTLMs {
		maxTTLMs = capMs
	}
	maxTTL := time.Duration(maxTTLMs) * time.Millisecond
	idpMaxTTL := time.Duration(0)
	if capMs := cfg.EffectiveTokenTTLMaxMs(); capMs > 0 {
		idpMaxTTL = time.Duration(capMs) * time.Millisecond
	}
	switch rt.Mode {
	case "local":
		rt.Exchanger = &identity.LocalExchanger{
			SubjectVerifier:  userVerifier,
			Signer:           signer,
			AllowedAudiences: allowed,
			Actor:            CoreActor,
			DefaultTTL:       ttl,
			MaxTTL:           maxTTL,
		}
	case "idp":
		secret := ""
		if sec.TokenExchange.ClientSecretEnv != "" {
			secret = os.Getenv(sec.TokenExchange.ClientSecretEnv)
		}
		rt.Exchanger = &identity.IdPExchanger{
			TokenURL:         sec.TokenExchange.TokenURL,
			ClientID:         sec.TokenExchange.ClientID,
			ClientSecret:     secret,
			SubjectVerifier:  userVerifier,
			AccessVerifier:   accessVerifier,
			AllowedAudiences: allowed,
			Actor:            CoreActor,
			MaxTTL:           idpMaxTTL,
		}
	default:
		return nil, fmt.Errorf("governance: unknown token exchange mode %q", rt.Mode)
	}
	return rt, nil
}

func (rt *IdentityRuntime) VerifyControlToken(raw string) (*identity.Claims, error) {
	if rt == nil || rt.ControlVerifier == nil {
		return nil, identity.NewAuthError(identity.CodeTokenExchangeFailed, "idp is not configured")
	}
	return rt.ControlVerifier.Verify(raw)
}

func (g *Governance) SetIdentity(rt *IdentityRuntime) { g.idrt = rt }

func (g *Governance) Identity() *IdentityRuntime { return g.idrt }

func (g *Governance) ExchangeRequesterToken(ctx context.Context, req identity.ExchangeRequest) (*pb.RequesterToken, *identity.Exchanged, error) {
	if g.idrt == nil || g.idrt.Exchanger == nil {
		return nil, nil, identity.NewAuthError(identity.CodeTokenExchangeFailed, "token exchange is not configured")
	}
	ex, err := g.idrt.Exchanger.Exchange(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	tok := &pb.RequesterToken{
		TokenId:        ex.JTI,
		Sub:            ex.Sub,
		Act:            ex.Actor,
		DeptId:         ex.DeptID,
		Scope:          append([]string(nil), ex.Scope...),
		Audience:       ex.Audience,
		IssuedAtMs:     ex.IssuedAtMs,
		ExpiresAtMs:    ex.ExpiresAtMs,
		TaskId:         req.TaskID,
		RunId:          req.RunID,
		MaxSensitivity: ex.MaxSensitivity,
	}
	if err := sign.SignToken(g.kp, tok); err != nil {
		return nil, nil, err
	}
	rec := audit.Record{
		EventType:   audit.TypeIdentity,
		DeptID:      ex.DeptID,
		RequesterID: ex.Sub,
		Principal:   &audit.Principal{UserID: ex.Sub, ClientID: "idp", AgentID: "star-core"},
		TokenID:     ex.JTI,
		ActChain:    append([]string(nil), ex.ActChain...),
		TaskID:      req.TaskID,
		RunID:       req.RunID,
		Decision:    "token_exchanged",
		Detail:      fmt.Sprintf("mode=%s audience=%s actor=%s scope=%s max_sensitivity=%s", g.idrt.Exchanger.Mode(), ex.Audience, ex.Actor, strings.Join(ex.Scope, ","), ex.MaxSensitivity),
	}
	if _, err := g.audit.Append(rec); err != nil {
		return nil, nil, err
	}
	return tok, ex, nil
}
