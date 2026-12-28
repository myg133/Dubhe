package tests

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"agentos/core/app"
	"agentos/core/config"
	sys "agentos/demo/system"
	"agentos/shared/identity"
	"agentos/shared/sign"
	"agentos/touchpoint"
)

type r20Env struct {
	temporalAddr   string
	a, b           *app.App
	cfgA, cfgB     *config.Config
	demo           *sys.System
	tp             *touchpoint.Touchpoint
	dirA, dirB     string
	northA, northB string
	baseA, baseB   string
	kpA, kpB       *sign.KeyPair
	idpA, idpB     *sign.KeyPair
}

func r20BridgeCfg(bridgeID, keyFile string, delegate bool) config.BridgeConfig {
	bc := config.BridgeConfig{
		Enabled: true, BridgeID: bridgeID, KeyFile: keyFile,
		TouchpointID: "bridge", OwnerDept: "it-ops", Scope: "platform-internal",
		HeartbeatIntervalMs: 100, ReconnectMinMs: 40, ReconnectMaxMs: 300, RequestTimeoutMs: 1500,
		PollIntervalMs: 25, DelegationTimeoutMs: 15000, CrossIntervalMs: 80,
		MaxSensitivity: "S1", DelegateMaxSensitivity: "S1", InviteTTLMs: 60000,
	}
	if delegate {
		bc.DelegateAllowedSkills = []string{"alert-triage"}
		bc.DelegateDept = "it-ops"
		bc.DelegateScope = []string{"alerting.read", "alerting.ticket.ack"}
	}
	return bc
}

func r20StartEnv(t *testing.T) *r20Env {
	t.Helper()
	temporalAddr := startTestTemporal(t)
	dirA := t.TempDir()
	dirB := t.TempDir()
	northA := freeAddr(t)
	northB := freeAddr(t)
	grpcA := freeAddr(t)
	grpcB := freeAddr(t)
	kpA, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := kpA.Save(filepath.Join(dirA, "bridge.key")); err != nil {
		t.Fatal(err)
	}
	kpB, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := kpB.Save(filepath.Join(dirB, "bridge.key")); err != nil {
		t.Fatal(err)
	}
	idpA, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := idpA.Save(filepath.Join(dirA, "idp.key")); err != nil {
		t.Fatal(err)
	}
	idpB, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := idpB.Save(filepath.Join(dirB, "idp.key")); err != nil {
		t.Fatal(err)
	}
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpKeyPath := filepath.Join(dirB, "tp.key")
	if err := tpKeys.Save(tpKeyPath); err != nil {
		t.Fatal(err)
	}
	cfgA := r19BridgeBase(t, "hub-a", "r20-hub-a", temporalAddr, grpcA, northA, dirA)
	cfgA.NorthboundBaseURL = "http://" + northA
	cfgA.ConsoleDir = filepath.Join("..", "web", "console")
	cfgA.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-local-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: filepath.Join(dirA, "idp.key"), LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local"},
	}
	cfgA.Security.Control.Tokens = []config.ControlTokenSecurity{{Env: "AGENTOS_TEST_APPROVER_A_TOKEN", Subject: "approver-a", Roles: []string{"approver"}}}
	cfgA.Bridge = r20BridgeCfg("hub-a", filepath.Join(dirA, "bridge.key"), false)
	cfgB := r19BridgeBase(t, "hub-b", "r20-hub-b", temporalAddr, grpcB, northB, dirB)
	cfgB.NorthboundBaseURL = "http://" + northB
	cfgB.ConsoleDir = filepath.Join("..", "web", "console")
	cfgB.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-b", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	cfgB.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "hub-b.agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-hub-b-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: filepath.Join(dirB, "idp.key"), LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local"},
	}
	cfgB.Security.Control.Tokens = []config.ControlTokenSecurity{{Env: "AGENTOS_TEST_APPROVER_B_TOKEN", Subject: "approver-b", Roles: []string{"approver"}}}
	cfgB.Bridge = r20BridgeCfg("hub-b", filepath.Join(dirB, "bridge.key"), true)
	cfgA.ApplyDefaults()
	cfgB.ApplyDefaults()
	if err := cfgA.Validate(); err != nil {
		t.Fatalf("config A validate: %v", err)
	}
	if err := cfgB.Validate(); err != nil {
		t.Fatalf("config B validate: %v", err)
	}
	t.Setenv("AGENTOS_TEST_APPROVER_A_TOKEN", "approver-token-a")
	t.Setenv("AGENTOS_TEST_APPROVER_B_TOKEN", "approver-token-b")
	bApp, err := app.New(cfgB, app.Options{TemporalDisabled: false, ControlDisabled: false})
	if err != nil {
		t.Fatalf("start hub-b: %v", err)
	}
	t.Cleanup(bApp.Stop)
	demoURL, mcpURL, demoSystem := startDemoEnv(t)
	tp := startRealTouchpoint(t, "tp-b", bApp.GRPCAddr(), demoURL, mcpURL, tpKeyPath, nil)
	waitTouchpointActive(t, bApp, "tp-b")
	aApp, err := app.New(cfgA, app.Options{TemporalDisabled: false, ControlDisabled: false})
	if err != nil {
		t.Fatalf("start hub-a: %v", err)
	}
	t.Cleanup(aApp.Stop)
	return &r20Env{
		temporalAddr: temporalAddr, a: aApp, b: bApp, cfgA: cfgA, cfgB: cfgB,
		demo: demoSystem, tp: tp, dirA: dirA, dirB: dirB, northA: northA, northB: northB,
		baseA: "http://" + northA, baseB: "http://" + northB, kpA: kpA, kpB: kpB, idpA: idpA, idpB: idpB,
	}
}

func (e *r20Env) mint(which, subject string, roles, scope []string, maxSens string) string {
	var kp *sign.KeyPair
	issuer := "agentos-local-idp"
	if which == "b" {
		kp = e.idpB
		issuer = "agentos-hub-b-idp"
	} else {
		kp = e.idpA
	}
	signer := identity.NewLocalSigner(issuer, "local-idp-1", kp)
	tok, err := signer.Sign(identity.Claims{
		Issuer: issuer, Subject: subject, Audience: []string{"agentos"},
		ExpiresAt: time.Now().Add(30 * time.Minute).Unix(), NotBefore: time.Now().Add(-5 * time.Second).Unix(),
		IssuedAt: time.Now().Unix(),
		DeptID:   "it-ops", Roles: roles, Scope: scope, MaxSensitivity: maxSens,
		JTI: "jti-r20-" + uuid.NewString(), ActChain: []string{subject, "agentos-core"},
	})
	if err != nil {
		panic(err)
	}
	return tok
}

func r20OpsToken(e *r20Env, which string) string {
	return e.mint(which, "user/it-ops", []string{"platform_ops", "oncall"}, []string{"*"}, "S3")
}

func r20ApproverToken(e *r20Env, which string) string {
	subject := "approver-a"
	if which == "b" {
		subject = "approver-b"
	}
	return e.mint(which, subject, []string{"approver"}, []string{"*"}, "S1")
}

func r20ViewerToken(e *r20Env, which string) string {
	return e.mint(which, "viewer.li", []string{"requester"}, []string{"alerting.read"}, "S0")
}

func r20DoJSON(t *testing.T, method, url string, headers map[string]string, body any) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(data, &out)
	return resp.StatusCode, out
}

func r20Control(t *testing.T, method, addr, path, token string, body any) (int, map[string]any) {
	t.Helper()
	headers := map[string]string{}
	if token != "" {
		headers["X-Admin-Token"] = token
	}
	return r20DoJSON(t, method, "http://"+addr+path, headers, body)
}

func r20Hub(t *testing.T, method, base, path, bearer string, body any) (int, map[string]any) {
	t.Helper()
	headers := map[string]string{}
	if bearer != "" {
		headers["Authorization"] = "Bearer " + bearer
	}
	return r20DoJSON(t, method, base+path, headers, body)
}

func r20PeerIDs(a *app.App) []string {
	if a == nil || a.Bridge == nil {
		return nil
	}
	st := a.Bridge.Status()
	peers, _ := st["peers"].([]map[string]any)
	out := make([]string, 0, len(peers))
	for _, p := range peers {
		if id, _ := p["peer_id"].(string); id != "" {
			out = append(out, id)
		}
	}
	return out
}

func r20WaitConnected(t *testing.T, a *app.App, peerID string, want bool) {
	t.Helper()
	waitUntil(t, 12*time.Second, "peer "+peerID+" connected="+boolStr(want), func() bool {
		p := r19PeerStatus(a, peerID)
		if p == nil {
			return false
		}
		c, _ := p["connected"].(bool)
		return c == want
	})
}

func boolStr(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func r20HasPeer(a *app.App, peerID string) bool {
	return r19PeerStatus(a, peerID) != nil
}

func r20DeletePeerViaControl(t *testing.T, addr, peerID, token string) (int, map[string]any) {
	t.Helper()
	return r20Control(t, http.MethodDelete, addr, "/api/admin/bridge/peers/"+peerID+"?confirm="+peerID, token, nil)
}

func r20AuditDetail(a *app.App, decision, part string) string {
	recs, err := a.Audit.List(0)
	if err != nil {
		return ""
	}
	for i := len(recs) - 1; i >= 0; i-- {
		r := recs[i]
		if r.Decision == decision && strings.Contains(r.Detail, part) {
			return r.Detail
		}
	}
	return ""
}
