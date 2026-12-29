package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/identity"
	"agentos/shared/sign"
	"agentos/touchpoint"
)

func TestMS05TokenExchangeAndVerification(t *testing.T) {
	dir := t.TempDir()
	idpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "idp.key")
	if err := idpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Command:   config.CommandConfig{TokenTTLMs: 30000},
		Approvers: config.ApproversConfig{Allowed: []string{"approver-a"}, CredentialTTLMs: 60000, ApprovalTTLMs: 120000},
		Security: config.SecurityConfig{
			Transport: config.TransportSecurity{Mode: "dev_plaintext"},
			Identity: config.IdentitySecurity{
				Provider: "local", TrustDomain: "agentos.local",
				IdP: config.IdPSecurity{
					Issuer: "agentos-local-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
					LocalKeyFile: keyPath, LocalKeyID: "local-idp-1",
				},
				TokenExchange: config.TokenExchangeSecurity{Mode: "local", AllowedAudiences: []string{"tp-sec", "agentos-control"}},
			},
		},
	}
	cfg.ApplyDefaults()
	st, err := store.Open(filepath.Join(dir, "gov.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	coreKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	au := audit.New(st)
	reg := registry.New()
	gov := governance.New(cfg, coreKP, st, au, reg)
	rt, err := governance.BuildIdentityRuntime(cfg)
	if err != nil {
		t.Fatalf("build identity runtime: %v", err)
	}
	gov.SetIdentity(rt)
	signer, err := identity.LoadLocalSigner("agentos-local-idp", "local-idp-1", keyPath)
	if err != nil {
		t.Fatal(err)
	}

	subjectTok, err := signer.Sign(identity.Claims{
		Subject: "alice", Audience: []string{"agentos"}, ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
		DeptID: "it-ops", Roles: []string{"approver"}, Scope: []string{"alerting.read", "alerting.ticket.ack"},
		MaxSensitivity: "S2", JTI: "subj-jti-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	tok, ex, err := gov.ExchangeRequesterToken(context.Background(), identity.ExchangeRequest{
		SubjectToken: subjectTok, Audience: "tp-sec", Scope: []string{"alerting.read"},
		Actor: "agentos-core", TaskID: "task-sec-1", RunID: "run-1", MaxSensitivity: "S1",
	})
	if err != nil {
		t.Fatalf("exchange normal token: %v", err)
	}
	if err := sign.VerifyTokenSignature(coreKP.Public, tok); err != nil {
		t.Fatalf("exchanged requester token signature invalid: %v", err)
	}
	if tok.Sub != "alice" || tok.Act != "agentos-core" || tok.DeptId != "it-ops" || tok.Audience != "tp-sec" ||
		tok.MaxSensitivity != "S1" || tok.TaskId != "task-sec-1" || tok.RunId != "run-1" {
		t.Fatalf("unexpected requester token claims: %+v", tok)
	}
	if len(tok.Scope) != 1 || tok.Scope[0] != "alerting.read" {
		t.Fatalf("unexpected requester token scope: %v", tok.Scope)
	}
	if tok.TokenId == "" || tok.TokenId == "subj-jti-1" || tok.TokenId != ex.JTI {
		t.Fatalf("unexpected jti mapping: token=%s ex=%s", tok.TokenId, ex.JTI)
	}
	if len(ex.ActChain) != 2 || ex.ActChain[0] != "alice" || ex.ActChain[1] != "agentos-core" {
		t.Fatalf("unexpected act_chain: %v", ex.ActChain)
	}
	if tok.ExpiresAtMs <= time.Now().UnixMilli() {
		t.Fatalf("requester token not valid in future: %d", tok.ExpiresAtMs)
	}
	recs, err := au.List(100)
	if err != nil {
		t.Fatal(err)
	}
	aud := findAudit(recs, func(r audit.Record) bool { return r.EventType == audit.TypeIdentity && r.Decision == "token_exchanged" })
	if aud == nil {
		t.Fatalf("token exchange audit record missing")
	}
	if aud.TokenID != tok.TokenId || len(aud.ActChain) != 2 || aud.ActChain[0] != "alice" || aud.ActChain[1] != "agentos-core" {
		t.Fatalf("audit missing jti/act_chain: %+v", aud)
	}

	baseClaims := func() identity.Claims {
		return identity.Claims{
			Subject: "alice", Audience: []string{"agentos"}, ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
			DeptID: "it-ops", Roles: []string{"approver"}, Scope: []string{"alerting.read"},
			MaxSensitivity: "S2", JTI: "subj-jti-neg",
		}
	}
	assertExchangeErr := func(name string, req identity.ExchangeRequest, wantCode string) {
		t.Helper()
		_, _, err := gov.ExchangeRequesterToken(context.Background(), req)
		if err == nil {
			t.Fatalf("%s: expected rejection", name)
		}
		if identity.ErrorCode(err) != wantCode {
			t.Fatalf("%s: code=%s want=%s err=%v", name, identity.ErrorCode(err), wantCode, err)
		}
	}

	c := baseClaims()
	c.ExpiresAt = time.Now().Add(-10 * time.Minute).Unix()
	expiredTok, _ := signer.Sign(c)
	assertExchangeErr("expired", identity.ExchangeRequest{SubjectToken: expiredTok, Audience: "tp-sec"}, identity.CodeTokenExchangeFailed)

	otherKeys, _ := sign.GenerateKeyPair()
	wrongSigner := identity.NewLocalSigner("agentos-local-idp", "local-idp-1", otherKeys)
	wrongSigTok, _ := wrongSigner.Sign(baseClaims())
	assertExchangeErr("wrong signature", identity.ExchangeRequest{SubjectToken: wrongSigTok, Audience: "tp-sec"}, identity.CodeTokenExchangeFailed)

	wrongAudClaims := baseClaims()
	wrongAudClaims.Audience = []string{"other-service"}
	wrongAudTok, _ := signer.Sign(wrongAudClaims)
	assertExchangeErr("wrong subject audience", identity.ExchangeRequest{SubjectToken: wrongAudTok, Audience: "tp-sec"}, identity.CodeAudienceMismatch)

	assertExchangeErr("wrong target audience", identity.ExchangeRequest{SubjectToken: subjectTok, Audience: "tp-unknown"}, identity.CodeAudienceMismatch)

	assertExchangeErr("wrong act", identity.ExchangeRequest{SubjectToken: subjectTok, Audience: "tp-sec", Actor: "evil-actor"}, identity.CodeTokenExchangeFailed)

	assertExchangeErr("scope escalation", identity.ExchangeRequest{SubjectToken: subjectTok, Audience: "tp-sec", Scope: []string{"alerting.ticket.close"}}, identity.CodeScopeEscalation)

	assertExchangeErr("sensitivity escalation", identity.ExchangeRequest{SubjectToken: subjectTok, Audience: "tp-sec", MaxSensitivity: "S3"}, identity.CodeScopeEscalation)

	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseForm()
		if r.PostForm.Get("grant_type") != identity.GrantTypeTokenExchange || r.PostForm.Get("subject_token") != subjectTok ||
			r.PostForm.Get("audience") != "tp-sec" || r.PostForm.Get("scope") != "alerting.read" {
			writeTestJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
			return
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != "core" || pass != "secret-value" {
			writeTestJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_client"})
			return
		}
		accessTok, _ := signer.Sign(identity.Claims{
			Subject: "alice", Audience: []string{"tp-sec"}, ExpiresAt: time.Now().Add(2 * time.Minute).Unix(),
			DeptID: "it-ops", Roles: []string{"approver"}, Scope: []string{"alerting.read"},
			MaxSensitivity: "S1", JTI: "idp-jti-1", Actors: []string{"agentos-core"}, ActChain: []string{"alice", "agentos-core"},
		})
		writeTestJSON(w, http.StatusOK, map[string]any{
			"access_token": accessTok, "issued_token_type": identity.TokenTypeAccess, "token_type": "Bearer", "expires_in": 120,
		})
	}))
	defer httpSrv.Close()
	userV := identity.NewVerifier("agentos-local-idp", []string{"agentos"}, signer.JWKS())
	accessV := identity.NewVerifier("agentos-local-idp", []string{"tp-sec", "agentos-control"}, signer.JWKS())
	idpEx := &identity.IdPExchanger{
		TokenURL: httpSrv.URL + "/token", ClientID: "core", ClientSecret: "secret-value",
		SubjectVerifier: userV, AccessVerifier: accessV,
		AllowedAudiences: []string{"tp-sec", "agentos-control"}, Actor: identity.CoreActor,
	}
	idpExRes, err := idpEx.Exchange(context.Background(), identity.ExchangeRequest{
		SubjectToken: subjectTok, Audience: "tp-sec", Scope: []string{"alerting.read"},
	})
	if err != nil {
		t.Fatalf("idp rfc8693 exchange: %v", err)
	}
	if idpExRes.JTI != "idp-jti-1" || idpExRes.Sub != "alice" || idpExRes.Actor != "agentos-core" ||
		len(idpExRes.ActChain) != 2 || idpExRes.ActChain[0] != "alice" || idpExRes.ActChain[1] != "agentos-core" {
		t.Fatalf("unexpected idp exchange result: %+v", idpExRes)
	}
	badActSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		accessTok, _ := signer.Sign(identity.Claims{
			Subject: "alice", Audience: []string{"tp-sec"}, ExpiresAt: time.Now().Add(2 * time.Minute).Unix(),
			DeptID: "it-ops", Scope: []string{"alerting.read"}, MaxSensitivity: "S1", JTI: "idp-jti-bad",
			Actors: []string{"evil-actor"},
		})
		writeTestJSON(w, http.StatusOK, map[string]any{"access_token": accessTok, "token_type": "Bearer", "expires_in": 120})
	}))
	defer badActSrv.Close()
	badEx := *idpEx
	badEx.TokenURL = badActSrv.URL + "/token"
	if _, err := badEx.Exchange(context.Background(), identity.ExchangeRequest{SubjectToken: subjectTok, Audience: "tp-sec", Scope: []string{"alerting.read"}}); err == nil || identity.ErrorCode(err) != identity.CodeTokenExchangeFailed {
		t.Fatalf("expected bad act rejection from idp token, got %v", err)
	}
}

func TestMS05SensitivityDefaultsAndOwnerless(t *testing.T) {
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	m := testManifest(t, tpKeys, "tp-x")
	m.Tools[0].Sensitivity = ""
	m.Tools[0].InputSchema = "{}"
	m.Events[0].SensitivityDefault = ""
	norm, warnings, err := registry.ValidateManifest(m, "tp-x")
	if err != nil {
		t.Fatalf("validate manifest: %v", err)
	}
	if norm.Tools[0].Sensitivity != "S3" {
		t.Fatalf("tool missing sensitivity must default S3, got %s", norm.Tools[0].Sensitivity)
	}
	if norm.Events[0].SensitivityDefault != "S3" {
		t.Fatalf("event source missing sensitivity must default S3, got %s", norm.Events[0].SensitivityDefault)
	}
	joined := strings.Join(warnings, "|")
	if !strings.Contains(joined, "sensitivity -> defaulted S3") || !strings.Contains(joined, "sensitivity_default -> defaulted S3") {
		t.Fatalf("missing warning for defaulted sensitivity: %v", warnings)
	}

	cfg := baseCoreConfig(t)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-x", OwnerDept: "", Scope: "shared", PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	if err := cfg.ValidateSecurity(); err == nil || !strings.Contains(err.Error(), "owner_dept") {
		t.Fatalf("owner-less expected touchpoint must be rejected, got %v", err)
	}

	tcfg := &touchpoint.Config{
		TouchpointID: "tp-x", OwnerDept: "it-ops", CoreAddr: "127.0.0.1:7443",
		DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:1/mcp",
		Transport: touchpoint.TransportConfig{Mode: "dev_plaintext"},
		Sources:   []touchpoint.SourceConfig{{Source: "src"}},
	}
	tcfg.ApplyDefaults()
	if tcfg.Sources[0].Sensitivity != "S3" {
		t.Fatalf("touchpoint source missing sensitivity must default S3, got %s", tcfg.Sources[0].Sensitivity)
	}
	if tcfg.Transport.Mode != "dev_plaintext" {
		t.Fatalf("explicit dev_plaintext changed: %s", tcfg.Transport.Mode)
	}
	devCfg := &touchpoint.Config{
		TouchpointID: "tp-x", OwnerDept: "it-ops", CoreAddr: "10.0.0.5:7443",
		DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:1/mcp",
		Transport: touchpoint.TransportConfig{Mode: "dev_plaintext"},
		Sources:   []touchpoint.SourceConfig{{Source: "src"}},
	}
	devCfg.ApplyDefaults()
	if err := devCfg.Validate(); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("dev_plaintext to non-loopback core must be rejected, got %v", err)
	}

	coreCfg := baseCoreConfig(t)
	coreCfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-fake", OwnerDept: "it-ops", Scope: "shared",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	coreCfg.ColdStart = config.ColdStartConfig{}
	a, _ := startCore(t, coreCfg)
	f := dialFakeTP(t, a.GRPCAddr(), "tp-fake", tpKeys)
	w := f.sendHello("tp.v1")
	if w == nil || !w.Accepted {
		t.Fatalf("plaintext dev handshake failed: %v", w)
	}
	ack := f.sendRegister(testManifest(t, tpKeys, "tp-fake"))
	if !ack.GetAccepted() {
		t.Fatalf("plaintext dev register failed: %v", ack)
	}
	ev := testEvent("e-nosens", "d-nosens", 1)
	ev.Sensitivity = ""
	if err := f.sendEvent(ev); err != nil {
		t.Fatalf("send event: %v", err)
	}
	waitUntil(t, 3*time.Second, "event stored", func() bool {
		seq, _ := a.Store.LastEventSeq()
		return seq >= 1
	})
	recs, err := a.Store.ReadEventsAfter(0, 10)
	if err != nil || len(recs) == 0 {
		t.Fatalf("read events: %v", err)
	}
	evpb, err := recs[0].EventPB()
	if err != nil {
		t.Fatal(err)
	}
	if evpb.Sensitivity != "S3" {
		t.Fatalf("event missing sensitivity must be stored as S3, got %q", evpb.Sensitivity)
	}
}
