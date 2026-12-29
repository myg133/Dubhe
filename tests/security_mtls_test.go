package tests

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/shared/identity"
	"agentos/shared/sign"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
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
