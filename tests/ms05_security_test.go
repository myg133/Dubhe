package tests

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/identity"
	"agentos/shared/sign"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type mtlsTP struct {
	t       *testing.T
	stream  pb.TouchpointCore_ChannelClient
	cancel  context.CancelFunc
	conn    *grpc.ClientConn
	mu      sync.Mutex
	msgs    []*pb.CoreMessage
	notify  chan struct{}
	closed  chan error
	once    sync.Once
	initErr error
}

func openMTLS(t *testing.T, addr string, cert *tls.Certificate, roots *x509.CertPool) *mtlsTP {
	t.Helper()
	tlsCfg := &tls.Config{RootCAs: roots, ServerName: "localhost", MinVersion: tls.VersionTLS12}
	if cert != nil {
		tlsCfg.Certificates = []tls.Certificate{*cert}
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)))
	if err != nil {
		t.Fatalf("dial mtls: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stream, streamErr := pb.NewTouchpointCoreClient(conn).Channel(ctx)
	f := &mtlsTP{t: t, stream: stream, cancel: cancel, conn: conn, notify: make(chan struct{}, 1), closed: make(chan error, 1), initErr: streamErr}
	t.Cleanup(func() {
		cancel()
		_ = conn.Close()
	})
	if streamErr != nil {
		f.once.Do(func() { f.closed <- streamErr })
		return f
	}
	go func() {
		for {
			msg, err := stream.Recv()
			if err != nil {
				f.once.Do(func() { f.closed <- err })
				return
			}
			f.mu.Lock()
			f.msgs = append(f.msgs, msg)
			f.mu.Unlock()
			select {
			case f.notify <- struct{}{}:
			default:
			}
		}
	}()
	return f
}

func (f *mtlsTP) send(msg *pb.TouchpointMessage) error {
	return f.stream.Send(msg)
}

func (f *mtlsTP) sendHello(tpID, ownerDept, scope, protoVer string, kp *sign.KeyPair) error {
	if f.initErr != nil {
		return f.initErr
	}
	ts := time.Now().UnixMilli()
	h := &pb.Hello{
		TouchpointId: tpID, OwnerDept: ownerDept, Scope: scope,
		ProtocolVersion: protoVer, SupportedVersions: []string{protoVer},
		PublicKey: append([]byte(nil), kp.Public...), TimestampMs: ts,
	}
	h.AuthSignature = kp.Sign(sign.HelloSignMessage(tpID, protoVer, ts))
	return f.send(&pb.TouchpointMessage{ProtocolVersion: protoVer, Body: &pb.TouchpointMessage_Hello{Hello: h}})
}

func (f *mtlsTP) waitMsg(timeout time.Duration, pred func(*pb.CoreMessage) bool) *pb.CoreMessage {
	deadline := time.Now().Add(timeout)
	for {
		f.mu.Lock()
		for _, m := range f.msgs {
			if pred(m) {
				f.mu.Unlock()
				return m
			}
		}
		f.mu.Unlock()
		if time.Now().After(deadline) {
			return nil
		}
		select {
		case <-f.notify:
		case <-time.After(15 * time.Millisecond):
		}
	}
}

func (f *mtlsTP) waitClosed(timeout time.Duration) error {
	select {
	case err := <-f.closed:
		return err
	case <-time.After(timeout):
		return nil
	}
}

func expectMTLSRejected(t *testing.T, f *mtlsTP, tpID, ownerDept, scope string, kp *sign.KeyPair) {
	t.Helper()
	if f.initErr != nil {
		return
	}
	_ = f.sendHello(tpID, ownerDept, scope, "tp.v1", kp)
	if w := f.waitMsg(5*time.Second, func(m *pb.CoreMessage) bool { return m.GetWelcome() != nil }); w != nil {
		if w.GetWelcome().GetAccepted() {
			t.Fatalf("mtls handshake unexpectedly accepted for %s", tpID)
		}
		return
	}
	err := f.waitClosed(5 * time.Second)
	if err == nil {
		t.Fatalf("mtls connection was not rejected for %s", tpID)
	}
}

func writeTestCert(t *testing.T, dir, name string, ic *identity.IssuedCert) (string, string) {
	t.Helper()
	certPath := filepath.Join(dir, name+".crt")
	keyPath := filepath.Join(dir, name+".key")
	if err := ic.Save(certPath, keyPath); err != nil {
		t.Fatalf("save cert %s: %v", name, err)
	}
	return certPath, keyPath
}

func mtlsCoreConfig(t *testing.T, caPath, coreCert, coreKey string, expected []config.ExpectedTouchpoint) *config.Config {
	t.Helper()
	cfg := baseCoreConfig(t)
	cfg.Security = config.SecurityConfig{
		Transport: config.TransportSecurity{
			Mode: "mtls", CAFile: caPath, ServerCertFile: coreCert, ServerKeyFile: coreKey, ClientCAFile: caPath,
		},
		Identity: config.IdentitySecurity{Provider: "local", TrustDomain: "agentos.local"},
	}
	cfg.ExpectedTouchpoints = expected
	cfg.ColdStart = config.ColdStartConfig{}
	return cfg
}

func findAudit(records []audit.Record, pred func(audit.Record) bool) *audit.Record {
	for i := range records {
		if pred(records[i]) {
			cp := records[i]
			return &cp
		}
	}
	return nil
}

func TestMS05MTLSIntegration(t *testing.T) {
	dir := t.TempDir()
	ca, err := identity.NewLocalCA("agentos-test-ca", "agentos.local")
	if err != nil {
		t.Fatal(err)
	}
	rogueCA, err := identity.NewLocalCA("rogue-ca", "agentos.local")
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(dir, "ca.crt")
	if err := ca.SaveCert(caPath); err != nil {
		t.Fatal(err)
	}
	coreCert, err := ca.IssueServer("core", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	coreCertPath, coreKeyPath := writeTestCert(t, dir, "core", coreCert)
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpACert, err := ca.IssueTouchpoint("tp-a", "it-ops", "shared", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = writeTestCert(t, dir, "tp-a", tpACert)
	tpA2Cert, err := ca.IssueTouchpoint("tp-a", "it-ops", "shared", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	tpA2CertPath, tpA2KeyPath := writeTestCert(t, dir, "tp-a-rotated", tpA2Cert)
	tpBIdentityCert, err := ca.IssueTouchpoint("tp-b", "it-ops", "shared", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	rogueCert, err := rogueCA.IssueTouchpoint("tp-a", "it-ops", "shared", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	expected := []config.ExpectedTouchpoint{{
		TouchpointID: "tp-a", OwnerDept: "it-ops", Scope: "shared",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	cfg := mtlsCoreConfig(t, caPath, coreCertPath, coreKeyPath, expected)
	a, _ := startCore(t, cfg)
	roots, err := identity.LoadCertPool(caPath)
	if err != nil {
		t.Fatal(err)
	}

	noCert := openMTLS(t, a.GRPCAddr(), nil, roots)
	expectMTLSRejected(t, noCert, "tp-a", "it-ops", "shared", tpKeys)

	wrong := openMTLS(t, a.GRPCAddr(), &rogueCert.TLSCert, roots)
	expectMTLSRejected(t, wrong, "tp-a", "it-ops", "shared", tpKeys)

	valid := openMTLS(t, a.GRPCAddr(), &tpACert.TLSCert, roots)
	if err := valid.sendHello("tp-a", "it-ops", "shared", "tp.v1", tpKeys); err != nil {
		t.Fatalf("send hello: %v", err)
	}
	welcomeMsg := valid.waitMsg(5*time.Second, func(m *pb.CoreMessage) bool { return m.GetWelcome() != nil })
	if welcomeMsg == nil || !welcomeMsg.GetWelcome().GetAccepted() {
		t.Fatalf("valid mtls hello rejected: %v", welcomeMsg)
	}
	manifest := testManifest(t, tpKeys, "tp-a")
	if err := valid.send(&pb.TouchpointMessage{ProtocolVersion: "tp.v1", Body: &pb.TouchpointMessage_Register{Register: &pb.CapabilityManifestRegister{Manifest: manifest}}}); err != nil {
		t.Fatalf("send register: %v", err)
	}
	ackMsg := valid.waitMsg(5*time.Second, func(m *pb.CoreMessage) bool { return m.GetRegisterAck() != nil })
	if ackMsg == nil || !ackMsg.GetRegisterAck().GetAccepted() {
		t.Fatalf("register over mtls rejected: %v", ackMsg)
	}
	waitUntil(t, 3*time.Second, "tp-a registered over mtls", func() bool {
		info, ok := a.Registry.Get("tp-a")
		return ok && info.Connected
	})
	gs := a.Gateway.Status()
	if gs.TransportMode != "mtls" {
		t.Fatalf("transport_mode=%s want mtls", gs.TransportMode)
	}
	foundConn := false
	for _, c := range gs.Connections {
		if c.TouchpointID == "tp-a" && c.CertIdentity == "tp-a" && c.CertSerial == identity.NormalizeSerial(tpACert.SerialHex) {
			foundConn = true
		}
	}
	if !foundConn {
		t.Fatalf("mtls connection identity not bound: %+v", gs.Connections)
	}
	valid.cancel()
	_ = valid.conn.Close()

	mismatch := openMTLS(t, a.GRPCAddr(), &tpBIdentityCert.TLSCert, roots)
	if err := mismatch.sendHello("tp-a", "it-ops", "shared", "tp.v1", tpKeys); err != nil {
		t.Fatalf("send mismatch hello: %v", err)
	}
	mismatchWelcome := mismatch.waitMsg(5*time.Second, func(m *pb.CoreMessage) bool { return m.GetWelcome() != nil })
	if mismatchWelcome == nil || mismatchWelcome.GetWelcome().GetAccepted() || !strings.Contains(mismatchWelcome.GetWelcome().GetRejectReason(), "workload identity mismatch") {
		t.Fatalf("expected workload identity mismatch rejection, got %v", mismatchWelcome)
	}
	waitUntil(t, 3*time.Second, "identity mismatch audited", func() bool {
		recs, _ := a.Audit.List(200)
		rec := findAudit(recs, func(r audit.Record) bool {
			return r.Decision == "hello_rejected" && strings.Contains(r.Detail, identity.CodeWorkloadIdentityMismatch) && strings.Contains(r.Detail, "cert_identity=tp-b")
		})
		return rec != nil
	})
	if a.Gateway.Status().Stats.IdentityMismatchRejected < 1 {
		t.Fatalf("identity_mismatch_rejected counter not incremented: %+v", a.Gateway.Status().Stats)
	}

	if err := a.Gateway.RevokeCertificate(tpACert.SerialHex, "test-admin", "compromised"); err != nil {
		t.Fatalf("revoke cert: %v", err)
	}
	revoked := openMTLS(t, a.GRPCAddr(), &tpACert.TLSCert, roots)
	expectMTLSRejected(t, revoked, "tp-a", "it-ops", "shared", tpKeys)
	waitUntil(t, 3*time.Second, "revoked cert audited", func() bool {
		recs, _ := a.Audit.List(200)
		return findAudit(recs, func(r audit.Record) bool {
			return r.Decision == "mtls_rejected" && strings.Contains(r.Detail, identity.CodeCertRevoked)
		}) != nil
	})
	if a.Gateway.Status().Stats.CertRevokedRejected < 1 {
		t.Fatalf("cert_revoked_rejected counter not incremented: %+v", a.Gateway.Status().Stats)
	}

	rotated := openMTLS(t, a.GRPCAddr(), &tpA2Cert.TLSCert, roots)
	if err := rotated.sendHello("tp-a", "it-ops", "shared", "tp.v1", tpKeys); err != nil {
		t.Fatalf("send rotated hello: %v", err)
	}
	rotatedWelcome := rotated.waitMsg(5*time.Second, func(m *pb.CoreMessage) bool { return m.GetWelcome() != nil })
	if rotatedWelcome == nil || !rotatedWelcome.GetWelcome().GetAccepted() {
		t.Fatalf("rotated certificate should be accepted, got %v", rotatedWelcome)
	}
	rotated.cancel()
	_ = rotated.conn.Close()

	demoURL, mcpURL, _ := startDemoEnv(t)
	tpDir := t.TempDir()
	tcfg := &touchpoint.Config{
		TouchpointID: "tp-a", OwnerDept: "it-ops", Scope: "shared",
		CoreAddr: a.GRPCAddr(), DataDir: tpDir, KeyFile: filepath.Join(tpDir, "tp.key"),
		MCPServerURL: mcpURL, MCPServerName: "alerting-test",
		MCPTimeoutMs: 3000, HeartbeatIntervalMs: 120, PollIntervalMs: 50,
		ReconnectMinMs: 100, ReconnectMaxMs: 300, MaxUnackedQueue: 64,
		Sources: []touchpoint.SourceConfig{{
			Source: "alerting", Kind: "alert-poll", URL: demoURL,
			SchemaID: "alerting.alert", SchemaVersion: "1", PriorityDefault: "NORMAL", Sensitivity: "S1",
		}},
		Skills: touchpoint.SkillConfig{
			SourceDir: filepath.Join("..", "demo", "skills"),
			StoreDir:  filepath.Join(tpDir, "skills"),
			Current:   map[string]string{"alert-triage": "1.0.0"},
		},
		ToolContracts: map[string]touchpoint.ToolContractConfig{
			"alerting.list_alerts":  {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.get_alert":    {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.get_ticket":   {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.ack_ticket":   {Permissions: []string{"alerting.ticket.ack"}, Sensitivity: "S1", Rollback: "manual reopen"},
			"alerting.close_ticket": {Permissions: []string{"alerting.ticket.close"}, Sensitivity: "S1", Rollback: "none"},
		},
		Transport: touchpoint.TransportConfig{
			Mode: "mtls", CAFile: caPath, CertFile: tpA2CertPath, KeyFile: tpA2KeyPath,
			ServerName: "localhost", TrustDomain: "agentos.local",
		},
	}
	if err := tpKeys.Save(tcfg.KeyFile); err != nil {
		t.Fatal(err)
	}
	tcfg.ApplyDefaults()
	if err := tcfg.Validate(); err != nil {
		t.Fatalf("touchpoint mtls config: %v", err)
	}
	tp, err := touchpoint.New(tcfg)
	if err != nil {
		t.Fatalf("new mtls touchpoint: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = tp.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
		_ = tp.Close()
	})
	waitUntil(t, 8*time.Second, "real touchpoint active over mtls with rotated certificate", func() bool {
		info, ok := a.Registry.Get("tp-a")
		return ok && info.Connected && info.ManifestVersion != ""
	})

	badCfg := &touchpoint.Config{
		TouchpointID: "tp-a", OwnerDept: "it-ops", Scope: "shared", CoreAddr: "127.0.0.1:7443",
		DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:1/mcp",
		Sources: []touchpoint.SourceConfig{{Source: "s"}},
	}
	badCfg.ApplyDefaults()
	if badCfg.Transport.Mode != "mtls" {
		t.Fatalf("default touchpoint transport mode=%s want mtls", badCfg.Transport.Mode)
	}
	if err := badCfg.Validate(); err == nil || !strings.Contains(err.Error(), "mtls transport requires") {
		t.Fatalf("expected mtls transport validation error, got %v", err)
	}
}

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

func writeTestJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func controlReq(t *testing.T, method, base, path string, body any, headers map[string]string) (map[string]any, int, string) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out, resp.StatusCode, string(raw)
}

func TestMS05ControlPlaneAuthRolesAndApprovals(t *testing.T) {
	dir := t.TempDir()
	idpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	idpKeyPath := filepath.Join(dir, "idp.key")
	if err := idpKeys.Save(idpKeyPath); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTOS_VIEWER_TOKEN", "viewer-secret-token")
	cfg := baseCoreConfig(t)
	cfg.ControlListen = freeAddr(t)
	cfg.AdminTokenEnv = "AGENTOS_TEST_ADMIN_TOKEN"
	cfg.Security.Control.Tokens = []config.ControlTokenSecurity{{
		Env: "AGENTOS_VIEWER_TOKEN", Subject: "viewer", Roles: []string{"viewer"},
	}}
	cfg.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-local-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: idpKeyPath, LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local", AllowedAudiences: []string{"agentos-control"}},
	}
	cfg.Approvers = config.ApproversConfig{Allowed: []string{"approver-a"}, Roles: []string{"approver"}, CredentialTTLMs: 60000, ApprovalTTLMs: 120000}

	loopCfg := *cfg
	loopCfg.ControlListen = "0.0.0.0:7444"
	if err := loopCfg.ValidateSecurity(); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("non-loopback control_listen must be rejected, got %v", err)
	}
	loopCfg2 := *cfg
	loopCfg2.ControlListen = "192.168.1.20:7444"
	if err := loopCfg2.ValidateSecurity(); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("non-loopback control_listen must be rejected, got %v", err)
	}

	a, err := app.New(cfg, app.Options{TemporalDisabled: true})
	if err != nil {
		t.Fatalf("start core with control: %v", err)
	}
	t.Cleanup(a.Stop)
	base := "http://" + a.ControlAddr()
	admin := map[string]string{"X-Admin-Token": "test-admin-token"}
	viewer := map[string]string{"X-Admin-Token": "viewer-secret-token"}

	rec := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1/api/admin/estop", strings.NewReader(`{"scope":"global","reason":"x"}`))
	req.RemoteAddr = "10.1.2.3:5555"
	req.Header.Set("X-Admin-Token", "test-admin-token")
	a.Control.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), identity.CodeRoleForbidden) {
		t.Fatalf("non-loopback remote must be rejected: code=%d body=%s", rec.Code, rec.Body.String())
	}

	if _, code, _ := controlReq(t, http.MethodPost, base, "/api/admin/estop", map[string]any{"scope": "global"}, nil); code != http.StatusUnauthorized {
		t.Fatalf("missing token must be 401, got %d", code)
	}
	badResp, code, _ := controlReq(t, http.MethodPost, base, "/api/admin/estop", map[string]any{"scope": "global"}, map[string]string{"X-Admin-Token": "wrong-token"})
	if code != http.StatusUnauthorized || badResp["error"] != identity.CodeControlTokenInvalid {
		t.Fatalf("wrong token must be 401 control token invalid, got %d %v", code, badResp)
	}
	if _, code, _ := controlReq(t, http.MethodGet, base, "/api/status", nil, viewer); code != http.StatusOK {
		t.Fatalf("authenticated read should be 200, got %d", code)
	}
	denied, code, _ := controlReq(t, http.MethodPost, base, "/api/admin/estop", map[string]any{"scope": "global", "reason": "x"}, viewer)
	if code != http.StatusForbidden || denied["error"] != identity.CodeRoleForbidden {
		t.Fatalf("roleless action must be 403 role forbidden, got %d %v", code, denied)
	}
	if _, code, _ := controlReq(t, http.MethodPost, base, "/api/admin/replay", map[string]any{"touchpoint_id": "tp-x", "source": "s", "from_cursor": 1, "to_cursor": 1}, viewer); code != http.StatusForbidden {
		t.Fatalf("roleless replay must be 403, got %d", code)
	}
	engageResp, code, _ := controlReq(t, http.MethodPost, base, "/api/admin/estop", map[string]any{"scope": "global", "reason": "security test"}, admin)
	if code != http.StatusOK || engageResp["actor"] != "admin" {
		t.Fatalf("admin global estop failed: %d %v", code, engageResp)
	}
	if _, code, _ := controlReq(t, http.MethodPost, base, "/api/admin/estop/release", map[string]any{"scope": "global"}, admin); code != http.StatusOK {
		t.Fatalf("admin estop release failed: %d", code)
	}
	if _, code, _ := controlReq(t, http.MethodPost, base, "/api/admin/estop", map[string]any{"scope": "task", "target": "task-1", "reason": "scope test"}, admin); code != http.StatusOK {
		t.Fatalf("admin local estop failed: %d", code)
	}
	if _, code, _ := controlReq(t, http.MethodPost, base, "/api/admin/estop/release", map[string]any{"scope": "task", "target": "task-1"}, admin); code != http.StatusOK {
		t.Fatalf("admin local estop release failed: %d", code)
	}
	if _, code, _ := controlReq(t, http.MethodPost, base, "/api/admin/takeover", map[string]any{"scope": "task", "target": "task-1", "reason": "x"}, viewer); code != http.StatusForbidden {
		t.Fatalf("roleless takeover must be 403, got %d", code)
	}
	takeoverResp, code, _ := controlReq(t, http.MethodPost, base, "/api/admin/takeover", map[string]any{"scope": "task", "target": "task-1", "reason": "incident bridge"}, admin)
	if code != http.StatusOK {
		t.Fatalf("takeover failed: %d %v", code, takeoverResp)
	}
	listResp, code, _ := controlReq(t, http.MethodGet, base, "/api/takeover", nil, viewer)
	if code != http.StatusOK || len(asTestList(listResp["takeovers"])) != 1 {
		t.Fatalf("takeover list unexpected: %d %v", code, listResp)
	}
	if _, code, _ := controlReq(t, http.MethodPost, base, "/api/admin/takeover/release", map[string]any{"scope": "task", "target": "task-1"}, admin); code != http.StatusOK {
		t.Fatalf("takeover release failed: %d", code)
	}
	recs, _ := a.Audit.List(500)
	if findAudit(recs, func(r audit.Record) bool { return r.EventType == audit.TypeTakeover && r.Decision == "taken_over" }) == nil ||
		findAudit(recs, func(r audit.Record) bool { return r.EventType == audit.TypeTakeover && r.Decision == "released" }) == nil {
		t.Fatalf("takeover audit records missing")
	}

	signer, err := identity.LoadLocalSigner("agentos-local-idp", "local-idp-1", idpKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	userTok, err := signer.Sign(identity.Claims{
		Subject: "alice-approver", Audience: []string{"agentos"}, ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
		DeptID: "it-ops", Scope: []string{"alerting.read", "alerting.ticket.ack"}, MaxSensitivity: "S2",
	})
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{}
	form.Set("grant_type", identity.GrantTypeTokenExchange)
	form.Set("subject_token", userTok)
	form.Set("audience", "agentos-control")
	form.Set("scope", "alerting.read")
	form.Set("actor", "agentos-core")
	exReq, _ := http.NewRequest(http.MethodPost, base+"/api/auth/token", strings.NewReader(form.Encode()))
	exReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	exReq.Header.Set("X-Admin-Token", "test-admin-token")
	exResp, err := http.DefaultClient.Do(exReq)
	if err != nil {
		t.Fatal(err)
	}
	exRaw, _ := io.ReadAll(exResp.Body)
	_ = exResp.Body.Close()
	var exBody map[string]any
	_ = json.Unmarshal(exRaw, &exBody)
	if exResp.StatusCode != http.StatusOK || exBody["act"] != "agentos-core" || exBody["sub"] != "alice-approver" {
		t.Fatalf("http token exchange failed: %d %s", exResp.StatusCode, string(exRaw))
	}
	if chain := asTestStrings(exBody["act_chain"]); len(chain) != 2 || chain[0] != "alice-approver" || chain[1] != "agentos-core" {
		t.Fatalf("http token exchange act_chain unexpected: %v", exBody["act_chain"])
	}
	badFormReq, _ := http.NewRequest(http.MethodPost, base+"/api/auth/token", strings.NewReader(form.Encode()))
	badFormReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badFormReq.Header.Set("X-Admin-Token", "viewer-secret-token")
	badFormResp, err := http.DefaultClient.Do(badFormReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = badFormResp.Body.Close()
	if badFormResp.StatusCode != http.StatusForbidden {
		t.Fatalf("roleless token exchange must be 403, got %d", badFormResp.StatusCode)
	}

	mkApproval := func(requester string, required int) *governance.ApprovalRecord {
		rec, err := a.Gov.CreateApproval("task-a", "run-1", "step-1", "tp-x", requester, "it-ops", "policy-v1", "trace-1", &governance.ApprovalRequirement{
			ToolName: "svc.write", ArgsDigest: "sha256:args", IdempotencyKey: "idem-1", SideEffect: "REVERSIBLE_WRITE",
			RequiredApprovals: required, Risk: "reversible_write", Summary: "approval test", Rollback: "revert",
		})
		if err != nil {
			t.Fatalf("create approval: %v", err)
		}
		return rec
	}
	signApprover := func(subject string, roles []string, jti string) string {
		tok, err := signer.Sign(identity.Claims{
			Subject: subject, Audience: []string{"agentos-control"}, ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
			DeptID: "it-ops", Roles: roles, JTI: jti,
		})
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}

	apr1 := mkApproval("requester-x", 1)
	headersAlice := map[string]string{"X-Admin-Token": "test-admin-token", "Authorization": "Bearer " + signApprover("alice-approver", []string{"approver"}, "jti-alice-approve-1")}
	dec1, code, raw1 := controlReq(t, http.MethodPost, base, "/api/approvals/"+apr1.ApprovalID+"/decision", map[string]any{
		"decision": "approved", "approver": "alice-approver", "comment": "role based approval",
	}, headersAlice)
	if code != http.StatusOK || dec1["final"] != true {
		t.Fatalf("role-based approval failed: %d %s", code, raw1)
	}
	recs, _ = a.Audit.List(500)
	audApproval := findAudit(recs, func(r audit.Record) bool {
		return r.EventType == audit.TypeApproval && r.Decision == "approved" && r.TokenID == "jti-alice-approve-1"
	})
	if audApproval == nil || len(audApproval.ActChain) < 1 || audApproval.ActChain[0] != "alice-approver" {
		t.Fatalf("approval audit missing jti/act_chain: %+v", audApproval)
	}
	if len(audApproval.ActChain) != 2 || audApproval.ActChain[1] != "agentos-core" {
		t.Fatalf("approval audit act_chain unexpected: %+v", audApproval.ActChain)
	}

	aprSelf := mkApproval("alice-approver", 1)
	selfResp, code, _ := controlReq(t, http.MethodPost, base, "/api/approvals/"+aprSelf.ApprovalID+"/decision", map[string]any{
		"decision": "approved", "approver": "alice-approver",
	}, headersAlice)
	if code != http.StatusForbidden || !strings.Contains(fmt.Sprint(selfResp["message"]), "cannot approve") {
		t.Fatalf("requester self-approval must be 403, got %d %v", code, selfResp)
	}

	aprNoRole := mkApproval("requester-y", 1)
	bobHeaders := map[string]string{"X-Admin-Token": "test-admin-token", "Authorization": "Bearer " + signApprover("bob-viewer", []string{"viewer"}, "jti-bob-1")}
	noRoleResp, code, _ := controlReq(t, http.MethodPost, base, "/api/approvals/"+aprNoRole.ApprovalID+"/decision", map[string]any{
		"decision": "approved", "approver": "bob-viewer",
	}, bobHeaders)
	if code != http.StatusForbidden || !strings.Contains(fmt.Sprint(noRoleResp["message"]), "lacks approver role") {
		t.Fatalf("non-whitelisted no-role approver must be 403, got %d %v", code, noRoleResp)
	}

	bodyOnly, code, _ := controlReq(t, http.MethodPost, base, "/api/approvals/"+aprNoRole.ApprovalID+"/decision", map[string]any{
		"decision": "approved", "approver": "approver-a",
	}, admin)
	if code != http.StatusForbidden {
		t.Fatalf("string-only approver assertion with admin token must be 403, got %d %v", code, bodyOnly)
	}

	whitelistHeaders := map[string]string{"X-Admin-Token": "test-admin-token", "Authorization": "Bearer " + signApprover("approver-a", []string{"ops"}, "jti-approver-a-list")}
	whResp, code, _ := controlReq(t, http.MethodPost, base, "/api/approvals/"+aprNoRole.ApprovalID+"/decision", map[string]any{
		"decision": "approved", "approver": "approver-a",
	}, whitelistHeaders)
	if code != http.StatusOK || whResp["final"] != true {
		t.Fatalf("whitelisted approver must succeed: %d %v", code, whResp)
	}

	aprDual := mkApproval("requester-z", 2)
	daveHeaders := map[string]string{"X-Admin-Token": "test-admin-token", "Authorization": "Bearer " + signApprover("dave", []string{"approver"}, "jti-dave-1")}
	part1, code, _ := controlReq(t, http.MethodPost, base, "/api/approvals/"+aprDual.ApprovalID+"/decision", map[string]any{
		"decision": "approved", "approver": "dave",
	}, daveHeaders)
	if code != http.StatusOK || part1["final"] != false {
		t.Fatalf("first of two approvers should be partial: %d %v", code, part1)
	}
	again, code, _ := controlReq(t, http.MethodPost, base, "/api/approvals/"+aprDual.ApprovalID+"/decision", map[string]any{
		"decision": "approved", "approver": "dave",
	}, daveHeaders)
	if code != http.StatusConflict || !strings.Contains(fmt.Sprint(again["message"]), "already approved") {
		t.Fatalf("same approver twice must be 409, got %d %v", code, again)
	}
	erinHeaders := map[string]string{"X-Admin-Token": "test-admin-token", "Authorization": "Bearer " + signApprover("erin", []string{"approver"}, "jti-erin-1")}
	finalResp, code, _ := controlReq(t, http.MethodPost, base, "/api/approvals/"+aprDual.ApprovalID+"/decision", map[string]any{
		"decision": "approved", "approver": "erin",
	}, erinHeaders)
	if code != http.StatusOK || finalResp["final"] != true {
		t.Fatalf("second distinct approver must finalize: %d %v", code, finalResp)
	}
	finalApproval := asTestMap(finalResp["approval"])
	if len(asTestList(finalApproval["approvers"])) != 2 {
		t.Fatalf("dual approvers not recorded: %v", finalApproval["approvers"])
	}

	statusBody, _, statusRaw := controlReq(t, http.MethodGet, base, "/api/status", nil, admin)
	if statusBody == nil || asTestStr(statusBody["core_id"]) == "" {
		t.Fatalf("status response unexpected")
	}
	registryRaw := ""
	_, _, registryRaw = controlReq(t, http.MethodGet, base, "/api/registry", nil, admin)
	auditRaw := ""
	_, _, auditRaw = controlReq(t, http.MethodGet, base, "/api/audit?limit=500", nil, admin)
	privB64 := base64.StdEncoding.EncodeToString(a.Keys.Private)
	idpFileRaw, _ := os.ReadFile(idpKeyPath)
	var idpKeyFile struct {
		PrivateKey string `json:"private_key"`
	}
	_ = json.Unmarshal(idpFileRaw, &idpKeyFile)
	for _, secret := range []string{"test-admin-token", "viewer-secret-token", privB64, idpKeyFile.PrivateKey} {
		if secret == "" {
			continue
		}
		for name, body := range map[string]string{"status": statusRaw, "registry": registryRaw, "audit": auditRaw} {
			if strings.Contains(body, secret) {
				t.Fatalf("%s response leaked secret material", name)
			}
		}
	}
	errBody, _, errRaw := controlReq(t, http.MethodGet, base, "/api/status", nil, map[string]string{"X-Admin-Token": "secret-wrong-token-xyz"})
	if errBody == nil || strings.Contains(errRaw, "secret-wrong-token-xyz") {
		t.Fatalf("error response leaked presented token: %s", errRaw)
	}

	verify, err := a.Audit.Verify()
	if err != nil || !verify.Valid {
		t.Fatalf("audit chain invalid after control tests: %+v err=%v", verify, err)
	}
}

func TestMS05ControlPlaneMTLS(t *testing.T) {
	dir := t.TempDir()
	ca, err := identity.NewLocalCA("agentos-control-ca", "agentos.local")
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(dir, "ca.crt")
	if err := ca.SaveCert(caPath); err != nil {
		t.Fatal(err)
	}
	serverCert, err := ca.IssueServer("control", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	serverCertPath, serverKeyPath := writeTestCert(t, dir, "control-server", serverCert)
	opsCert, err := ca.IssueControlClient("ops-cert", nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	viewerCert, err := ca.IssueControlClient("viewer-cert", nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.ControlListen = freeAddr(t)
	cfg.AdminTokenEnv = ""
	cfg.Security.Control = config.ControlSecurity{
		MTLS: config.ControlMTLSSecurity{
			Enabled: true, ServerCertFile: serverCertPath, ServerKeyFile: serverKeyPath,
			ClientCAFile: caPath, RequireClientCert: false,
			RoleBindings: []config.RoleBindingSecurity{{Subject: "ops-cert", Roles: []string{"platform_ops", "oncall"}}},
			DefaultRoles: []string{"viewer"},
		},
	}
	cfg.ApplyDefaults()
	a, err := app.New(cfg, app.Options{TemporalDisabled: true})
	if err != nil {
		t.Fatalf("start core with control mtls: %v", err)
	}
	t.Cleanup(a.Stop)
	roots, err := identity.LoadCertPool(caPath)
	if err != nil {
		t.Fatal(err)
	}
	clientFor := func(cert *tls.Certificate) *http.Client {
		tlsCfg := &tls.Config{RootCAs: roots, ServerName: "localhost", MinVersion: tls.VersionTLS12}
		if cert != nil {
			tlsCfg.Certificates = []tls.Certificate{*cert}
		}
		return &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg}, Timeout: 10 * time.Second}
	}
	urlBase := "https://" + a.ControlAddr()
	do := func(c *http.Client, method, path string, body any) (map[string]any, int) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rd = bytes.NewReader(raw)
		}
		req, _ := http.NewRequest(method, urlBase+path, rd)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out, resp.StatusCode
	}
	noCert := clientFor(nil)
	resp, code := do(noCert, http.MethodGet, "/api/status", nil)
	if code != http.StatusUnauthorized || resp["error"] != identity.CodeAdminMTLSRequired {
		t.Fatalf("no client cert must be 401 admin mtls required, got %d %v", code, resp)
	}
	viewerClient := clientFor(&viewerCert.TLSCert)
	if _, code := do(viewerClient, http.MethodGet, "/api/status", nil); code != http.StatusOK {
		t.Fatalf("mtls viewer read should be 200, got %d", code)
	}
	resp, code = do(viewerClient, http.MethodPost, "/api/admin/estop", map[string]any{"scope": "global"})
	if code != http.StatusForbidden || resp["error"] != identity.CodeRoleForbidden {
		t.Fatalf("mtls viewer estop must be 403, got %d %v", code, resp)
	}
	opsClient := clientFor(&opsCert.TLSCert)
	estopResp, code := do(opsClient, http.MethodPost, "/api/admin/estop", map[string]any{"scope": "global", "reason": "mtls test"})
	if code != http.StatusOK || estopResp["actor"] != "ops-cert" {
		t.Fatalf("mtls ops estop failed: %d %v", code, estopResp)
	}
	if _, code := do(opsClient, http.MethodPost, "/api/admin/estop/release", map[string]any{"scope": "global"}); code != http.StatusOK {
		t.Fatalf("mtls ops estop release failed: %d", code)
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

func asTestMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func asTestList(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return nil
}

func asTestStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func asTestStrings(v any) []string {
	var out []string
	for _, it := range asTestList(v) {
		if s, ok := it.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
