package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/governance"
	"agentos/demo/mcpserver"
	sys "agentos/demo/system"
	"agentos/shared/sign"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func r07HTTPGet(t *testing.T, method, url string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	body := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body
}

func r07TouchpointConfig(t *testing.T, tpID, coreAddr, demoURL, mcpURL, keyPath string, mutate func(*touchpoint.Config)) *touchpoint.Config {
	t.Helper()
	dir := t.TempDir()
	cfg := &touchpoint.Config{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: coreAddr, DataDir: dir, KeyFile: keyPath,
		MCPServerURL: mcpURL, MCPServerName: "alerting-test",
		MCPTimeoutMs: 3000, HeartbeatIntervalMs: 120, PollIntervalMs: 30,
		ReconnectMinMs: 100, ReconnectMaxMs: 200, MaxUnackedQueue: 64,
		PEPPolicyVersion: "pep.v1", EventLogMaxEvents: 200,
		Sources: []touchpoint.SourceConfig{{
			Source: "alerting", Kind: "alert-poll", URL: demoURL,
			SchemaID: "alerting.alert", SchemaVersion: "1", PriorityDefault: "NORMAL", Sensitivity: "S1",
		}},
		Skills: touchpoint.SkillConfig{
			SourceDir: filepath.Join("..", "demo", "skills"),
			StoreDir:  filepath.Join(dir, "skills"),
			Current:   map[string]string{"alert-triage": "1.0.0"},
		},
		ToolContracts: map[string]touchpoint.ToolContractConfig{
			"alerting.list_alerts":  {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.get_alert":    {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.get_ticket":   {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.ack_ticket":   {Permissions: []string{"alerting.ticket.ack"}, Sensitivity: "S1", Rollback: "manual reopen"},
			"alerting.close_ticket": {Permissions: []string{"alerting.ticket.close"}, Sensitivity: "S1", Rollback: "none"},
		},
		Transport: touchpoint.TransportConfig{Mode: "dev_plaintext"},
	}
	cfg.ApplyDefaults()
	if mutate != nil {
		mutate(cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("touchpoint config: %v", err)
	}
	return cfg
}

func r07StartTouchpoint(t *testing.T, cfg *touchpoint.Config) *touchpoint.Touchpoint {
	t.Helper()
	tp, err := touchpoint.New(cfg)
	if err != nil {
		t.Fatalf("new touchpoint: %v", err)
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
	return tp
}

func TestR07TouchpointHealthProbeAndReadyz(t *testing.T) {
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-health", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, _ := startCore(t, cfg)
	demoSys := sys.New()
	demoSrv := httptest.NewServer(demoSys.Handler())
	defer demoSrv.Close()
	mcpSrv := httptest.NewServer(mcpserver.New(demoSrv.URL).Handler())
	mcpClosed := false
	defer func() {
		if !mcpClosed {
			mcpSrv.Close()
		}
	}()
	tcfg := r07TouchpointConfig(t, "tp-health", a.GRPCAddr(), demoSrv.URL, mcpSrv.URL+"/mcp", keyPath, func(tc *touchpoint.Config) {
		tc.Health.Enabled = true
		tc.Health.Listen = "127.0.0.1:0"
	})
	tp := r07StartTouchpoint(t, tcfg)
	waitTouchpointActive(t, a, "tp-health")
	addr := ""
	waitUntil(t, 5*time.Second, "health listener started", func() bool {
		addr = tp.HealthAddr()
		return addr != ""
	})
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("health addr %q: %v", addr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		t.Fatalf("health listener must bind loopback by default, got %q", addr)
	}
	base := "http://" + addr
	code, body := r07HTTPGet(t, http.MethodGet, base+"/healthz")
	if code != 200 || body["status"] != "ok" {
		t.Fatalf("/healthz unexpected: code=%d body=%v", code, body)
	}
	code, _ = r07HTTPGet(t, http.MethodPost, base+"/healthz")
	if code != http.StatusMethodNotAllowed {
		t.Fatalf("/healthz non-GET must be 405, got %d", code)
	}
	ready := false
	waitUntil(t, 5*time.Second, "readyz becomes ready", func() bool {
		code, body = r07HTTPGet(t, http.MethodGet, base+"/readyz")
		if code != 200 {
			return false
		}
		checks, _ := body["checks"].(map[string]any)
		if body["status"] != "ready" || checks == nil {
			return false
		}
		ok := checks["storage"] == "ok" && checks["mcp"] == "ok" && checks["channel"] == "ok"
		ready = ok
		return ok
	})
	if !ready {
		t.Fatal("readyz did not report all checks ok")
	}
	mcpSrv.Close()
	mcpClosed = true
	code, body = r07HTTPGet(t, http.MethodGet, base+"/readyz")
	if code != http.StatusServiceUnavailable || body["status"] != "not_ready" {
		t.Fatalf("readyz with MCP down must be 503 not_ready, got code=%d body=%v", code, body)
	}
	checks, _ := body["checks"].(map[string]any)
	if checks == nil || checks["mcp"] != "error" || checks["storage"] != "ok" || checks["channel"] != "ok" {
		t.Fatalf("readyz checks with MCP down unexpected: %v", checks)
	}
	code, body = r07HTTPGet(t, http.MethodGet, base+"/healthz")
	if code != 200 || body["status"] != "ok" {
		t.Fatalf("/healthz must stay alive when MCP is down: code=%d body=%v", code, body)
	}
}

func TestR07ReadyzRequiresActiveChannel(t *testing.T) {
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	demoSys := sys.New()
	demoSrv := httptest.NewServer(demoSys.Handler())
	defer demoSrv.Close()
	mcpSrv := httptest.NewServer(mcpserver.New(demoSrv.URL).Handler())
	defer mcpSrv.Close()
	tcfg := r07TouchpointConfig(t, "tp-nochannel", "127.0.0.1:1", demoSrv.URL, mcpSrv.URL+"/mcp", keyPath, func(tc *touchpoint.Config) {
		tc.Health.Enabled = true
		tc.Health.Listen = "127.0.0.1:0"
		tc.ReconnectMinMs = 50
		tc.ReconnectMaxMs = 100
	})
	tp := r07StartTouchpoint(t, tcfg)
	addr := ""
	waitUntil(t, 5*time.Second, "health listener started without core", func() bool {
		addr = tp.HealthAddr()
		return addr != ""
	})
	base := "http://" + addr
	waitUntil(t, 5*time.Second, "readyz reports channel not connected", func() bool {
		code, body := r07HTTPGet(t, http.MethodGet, base+"/readyz")
		if code != http.StatusServiceUnavailable || body["status"] != "not_ready" {
			return false
		}
		checks, _ := body["checks"].(map[string]any)
		return checks != nil && checks["storage"] == "ok" && checks["mcp"] == "ok" && checks["channel"] == "not_connected"
	})
	code, body := r07HTTPGet(t, http.MethodGet, base+"/healthz")
	if code != 200 || body["status"] != "ok" {
		t.Fatalf("/healthz must be alive without core: code=%d body=%v", code, body)
	}
}

func TestR07TouchpointMCPSideBreaker(t *testing.T) {
	tpID := "tp-r07-mcp"
	tpKeys, _ := sign.GenerateKeyPair()
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, _ := startCore(t, cfg)
	demoURL, mcpURL, s := startDemoEnv(t)
	startRealTouchpoint(t, tpID, a.GRPCAddr(), demoURL, mcpURL, keyPath, func(tc *touchpoint.Config) {
		tc.Resilience.CircuitBreaker = touchpoint.CircuitBreakerConfig{Enabled: true, FailureThreshold: 1, OpenMs: 150}
	})
	waitTouchpointActive(t, a, tpID)
	alert, _ := s.CreateAlert("r07-visible", 1, "svc")
	tok, err := a.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: "requester", DeptID: "it-ops", Scope: []string{"alerting.read"},
		MaxSensitivity: "S1", TouchpointID: tpID,
	})
	if err != nil {
		t.Fatal(err)
	}
	sendRead := func(cmdID, tool, idem, params string) *pb.Receipt {
		t.Helper()
		cmd := &pb.Command{
			CommandId: cmdID, Action: "read", ToolName: tool, Params: []byte(params),
			IdempotencyKey: idem, Requester: tok, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		receipt, err := a.Gateway.SendCommandAndWaitReceipt(ctx, cmd)
		if err != nil {
			t.Fatalf("read %s failed: %v", cmdID, err)
		}
		return receipt
	}
	missing := sendRead("cmd-r07-miss", "alerting.get_alert", "idem-r07-miss", `{"alert_id":"missing"}`)
	if missing.Outcome != "failed" || !strings.Contains(missing.Reason, "tool_error") {
		t.Fatalf("missing alert read should fail via tool_error: %+v", missing)
	}
	other := sendRead("cmd-r07-other", "alerting.list_alerts", "idem-r07-other", `{}`)
	if other.Outcome != "succeeded" {
		t.Fatalf("other tool must stay available when one tool circuit opens: %+v", other)
	}
	open := sendRead("cmd-r07-open", "alerting.get_alert", "idem-r07-open", fmt.Sprintf(`{"alert_id":%q}`, alert.ID))
	if open.Outcome != "failed" || !strings.Contains(open.Reason, "circuit_open: alerting.get_alert") {
		t.Fatalf("touchpoint breaker must reject open tool without MCP call: %+v", open)
	}
	time.Sleep(250 * time.Millisecond)
	probe := sendRead("cmd-r07-probe", "alerting.get_alert", "idem-r07-probe", fmt.Sprintf(`{"alert_id":%q}`, alert.ID))
	if probe.Outcome != "succeeded" {
		t.Fatalf("read-only half-open probe must recover touchpoint breaker: %+v", probe)
	}
	after := sendRead("cmd-r07-after", "alerting.get_alert", "idem-r07-after", fmt.Sprintf(`{"alert_id":%q}`, alert.ID))
	if after.Outcome != "succeeded" {
		t.Fatalf("closed touchpoint breaker must allow reads again: %+v", after)
	}
}

func TestR07SingleActiveConnectionSemantics(t *testing.T) {
	tpKeys, _ := sign.GenerateKeyPair()
	cfg := baseCoreConfig(t)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-single", OwnerDept: "it-ops", Scope: "shared",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	a, _ := startCore(t, cfg)
	f1 := dialFakeTP(t, a.GRPCAddr(), "tp-single", tpKeys)
	if w := f1.sendHello("tp.v1"); !w.Accepted {
		t.Fatalf("first hello rejected: %s", w.RejectReason)
	}
	if ack := f1.sendRegister(testManifest(t, tpKeys, "tp-single")); !ack.Accepted {
		t.Fatalf("first register rejected: %s", ack.Reason)
	}
	waitUntil(t, 4*time.Second, "first connection active after registration millisecond", func() bool {
		info, ok := a.Registry.Get("tp-single")
		return ok && info.Connected && time.Now().UnixMilli() > info.RegisteredAtMs
	})
	f2 := dialFakeTP(t, a.GRPCAddr(), "tp-single", tpKeys)
	w2 := f2.sendHello("tp.v1")
	if !w2.Accepted {
		t.Fatalf("second hello rejected: %s", w2.RejectReason)
	}
	if ack := f2.sendRegister(testManifest(t, tpKeys, "tp-single")); !ack.Accepted {
		t.Fatalf("second register rejected: %s", ack.Reason)
	}
	waitUntil(t, 4*time.Second, "reconnect replaces old connection", func() bool {
		count := 0
		id := ""
		for _, c := range a.Gateway.Status().Connections {
			if c.TouchpointID == "tp-single" {
				count++
				id = c.ConnectionID
			}
		}
		return count == 1 && id == w2.ConnectionId
	})
	tok, err := a.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: "tester", DeptID: "it-ops", Scope: []string{"svc.read"},
		MaxSensitivity: "S1", TouchpointID: "tp-single",
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := &pb.Command{
		CommandId: "cmd-r07-single", Action: "read", ToolName: "svc.read_item",
		Params: []byte(`{"id":"x"}`), IdempotencyKey: "idem-r07-single", Requester: tok,
		DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
	}
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := a.Gateway.SendCommandAndWaitReceipt(ctx, cmd)
		done <- err
	}()
	msg := f2.waitMsg(3*time.Second, func(m *pb.CoreMessage) bool {
		return m.GetCommand() != nil && m.GetCommand().GetCommandId() == "cmd-r07-single"
	})
	if msg == nil {
		t.Fatal("new connection did not receive command")
	}
	if n := f1.countMessages(func(m *pb.CoreMessage) bool {
		return m.GetCommand() != nil && m.GetCommand().GetCommandId() == "cmd-r07-single"
	}); n != 0 {
		t.Fatalf("replaced old connection must not receive commands, got %d", n)
	}
	now := time.Now().UnixMilli()
	argsDigest, _ := sign.DigestJSON(cmd.Params)
	resDigest, _ := sign.DigestJSON([]byte(`{"ok":true}`))
	rcpt := &pb.Receipt{
		ReceiptId: "rcpt-r07-single", CommandId: cmd.CommandId, IdempotencyKey: cmd.IdempotencyKey,
		Decision: "allowed", Outcome: "succeeded", PolicyVersion: "pep.v1",
		TouchpointId: "tp-single", Kind: "command", ToolName: cmd.ToolName,
		ArgsDigest: argsDigest, ResultDigest: resDigest, StartedAtMs: now, FinishedAtMs: now,
	}
	if err := sign.SignReceipt(tpKeys, rcpt); err != nil {
		t.Fatal(err)
	}
	if err := f2.send(&pb.TouchpointMessage{ProtocolVersion: "tp.v1", Body: &pb.TouchpointMessage_Receipt{Receipt: rcpt}}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("command on new connection failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("command receipt not routed from new connection")
	}
}
