package tests

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/hub"
	"agentos/northbound"
	"agentos/shared/identity"
	"agentos/shared/sign"
	"agentos/shared/temporalcli"
)

func startTestTemporal(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	bin, err := temporalcli.Locate(root)
	if err != nil {
		t.Skipf("temporal binary unavailable for real e2e test: %v", err)
	}
	addr := freeAddr(t)
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	logFile, err := os.Create(filepath.Join(dir, "temporal.log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "server", "start-dev", "--headless", "--ip", "127.0.0.1", "--port", port, "--db-filename", filepath.Join(dir, "temporal.db"))
	cmd.Dir = dir
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		t.Fatalf("start temporal dev server: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
		_ = logFile.Close()
	})
	deadline := time.Now().Add(40 * time.Second)
	for {
		conn, derr := net.DialTimeout("tcp", addr, 300*time.Millisecond)
		if derr == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			raw, _ := os.ReadFile(filepath.Join(dir, "temporal.log"))
			t.Fatalf("temporal dev server not ready at %s: %s", addr, string(raw))
		}
		time.Sleep(150 * time.Millisecond)
	}
	return addr
}

func envData(env northbound.Envelope) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(env.Payload, &out)
	return out
}

func TestMS06NorthboundRealEndToEnd(t *testing.T) {
	temporalAddr := startTestTemporal(t)
	dir := t.TempDir()
	idpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	idpKeyPath := filepath.Join(dir, "idp.key")
	if err := idpKeys.Save(idpKeyPath); err != nil {
		t.Fatal(err)
	}
	signer := identity.NewLocalSigner("agentos-local-idp", "local-idp-1", idpKeys)
	signToken := func(sub, dept string, roles, scope []string, maxSens, jti string) string {
		tok, serr := signer.Sign(identity.Claims{
			Subject: sub, Audience: []string{"agentos"}, ExpiresAt: time.Now().Add(10 * time.Minute).Unix(),
			DeptID: dept, Roles: roles, Scope: scope, MaxSensitivity: maxSens, JTI: jti,
			ActChain: []string{sub, "agentos-core"},
		})
		if serr != nil {
			t.Fatal(serr)
		}
		return tok
	}
	tpID := "tp-nb-e2e"
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpKeyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(tpKeyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator(tpID)(cfg)
	cfg.Temporal = config.TemporalConfig{Address: temporalAddr, Namespace: "default", TaskQueue: "agent-os-core"}
	cfg.ColdStart = config.ColdStartConfig{ExpectedTouchpoints: []string{tpID}, MaxWaitMs: 15000}
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	cfg.NorthboundListen = "127.0.0.1:0"
	cfg.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-local-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: idpKeyPath, LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local"},
	}
	cfg.Approvers = config.ApproversConfig{Allowed: []string{"bob"}, Roles: []string{"approver"}, CredentialTTLMs: 300000, ApprovalTTLMs: 300000}
	cfg.Reconcile = config.ReconcileConfig{Enabled: true}
	a, err := app.New(cfg, app.Options{TemporalDisabled: false, ControlDisabled: true})
	if err != nil {
		t.Fatalf("start core with temporal and northbound: %v", err)
	}
	t.Cleanup(a.Stop)
	demoURL, mcpURL, demoSystem := startDemoEnv(t)
	tp := startRealTouchpoint(t, tpID, a.GRPCAddr(), demoURL, mcpURL, tpKeyPath, nil)
	_ = tp
	waitTouchpointActive(t, a, tpID)
	waitUntil(t, 10*time.Second, "gateway cold start ended", func() bool {
		return !a.Gateway.Status().ColdStart
	})

	base := "http://" + a.NorthboundAddr()
	aliceTok := signToken("alice", "it-ops", []string{"requester"}, []string{"alerting.read", "alerting.ticket.ack"}, "S1", "jti-e2e-alice")
	bobTok := signToken("bob", "it-ops", []string{"approver"}, []string{"alerting.read", "alerting.ticket.ack"}, "S1", "jti-e2e-bob")
	carolTok := signToken("carol", "other-dept", []string{"viewer"}, []string{"alerting.read"}, "S1", "jti-e2e-carol")

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	alice := mustDialClient(t, base, nil, aliceTok, fullCaps())
	bob := mustDialClient(t, base, nil, bobTok, fullCaps())
	carol := mustDialClient(t, base, nil, carolTok, fullCaps())

	alert1, ticket1 := demoSystem.CreateAlert("Northbound e2e ticket ack", 3, "checkout-api")
	res, herr := alice.SubmitIntent(ctx, hub.IntentRequest{
		Text: "请确认告警 " + alert1.ID + " 对应的工单", IdempotencyKey: "e2e-real-1",
		TaskHint: &hub.TaskHint{SkillID: "alert-triage", SkillVersion: "1.0.0", Context: map[string]any{
			"alert_id": alert1.ID, "ticket_id": ticket1.ID,
		}},
	})
	if herr != nil {
		t.Fatalf("real intent submit failed: %v", herr)
	}
	taskID := res.TaskID
	if taskID == "" || res.Status == "" {
		t.Fatalf("unexpected task.accepted: %+v", res)
	}
	var progressStates []string
	waitForEnvelope(t, alice, 25*time.Second, func(env northbound.Envelope) bool {
		if env.Type != northbound.TypeTaskProgress && env.Type != northbound.TypeTaskTerminal {
			return false
		}
		data := envData(env)
		if asStr(data["task_id"]) != taskID {
			return false
		}
		progressStates = append(progressStates, asStr(data["state"]))
		return asStr(data["state"]) == "waiting_approval"
	})
	if len(progressStates) < 2 {
		t.Fatalf("expected multiple task.progress updates, got %v", progressStates)
	}
	_, apr := waitForEnvelopeType(t, bob, 10*time.Second, northbound.TypeApprovalRequest, func(data map[string]any) bool {
		return asStr(data["task_id"]) == taskID
	})
	approvalID := asStr(apr["approval_id"])
	argsDigest := asStr(apr["args_digest"])
	if approvalID == "" || argsDigest == "" || asStr(apr["ticket"]) == "" || asStr(apr["tool_name"]) != "alerting.ack_ticket" {
		t.Fatalf("approval.request unexpected: %v", apr)
	}
	if asStr(apr["risk"]) == "" || asStr(apr["impact"]) == "" || asStr(apr["rollback"]) == "" || apr["required_approvals"] != float64(1) || apr["expires_at_ms"] == nil {
		t.Fatalf("approval.request fields incomplete: %v", apr)
	}
	if tk, ok := demoSystem.GetTicket(ticket1.ID); !ok || tk.Status != "open" {
		t.Fatalf("ticket must remain open before approval: %+v", tk)
	}
	if _, herr := bob.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: "sha256:wrong", Decision: "approved"}); herr == nil || herr.Code != hub.CodeApprovalArgsMismatch || herr.Status != 409 {
		t.Fatalf("wrong args_digest must be rejected 409, got %v", herr)
	}
	if _, herr := carol.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: argsDigest, Decision: "approved"}); herr == nil || herr.Code != hub.CodeApprovalForbidden || herr.Status != 403 {
		t.Fatalf("non-approver must be rejected 403, got %v", herr)
	}
	if _, herr := alice.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: argsDigest, Decision: "approved"}); herr == nil || herr.Code != hub.CodeApprovalForbidden || herr.Status != 403 {
		t.Fatalf("requester self approval must be rejected 403, got %v", herr)
	}
	dec, herr := bob.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: argsDigest, Decision: "approved", Comment: "real e2e approve"})
	if herr != nil || !dec.Final || dec.Status != "approved" {
		t.Fatalf("real approval decision failed: %+v %v", dec, herr)
	}
	if _, herr := bob.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: argsDigest, Decision: "approved"}); herr == nil || herr.Code != hub.CodeApprovalNotPending || herr.Status != 409 {
		t.Fatalf("duplicate real approval must be rejected 409, got %v", herr)
	}
	var term map[string]any
	waitForEnvelope(t, alice, 25*time.Second, func(env northbound.Envelope) bool {
		if env.Type != northbound.TypeTaskTerminal {
			return false
		}
		data := envData(env)
		if asStr(data["task_id"]) == taskID {
			term = data
			return true
		}
		return false
	})
	if asStr(term["status"]) != "succeeded" || asStr(term["manifest_id"]) == "" || len(asList(term["artifacts"])) == 0 {
		t.Fatalf("real terminal event unexpected: %v", term)
	}
	waitUntil(t, 5*time.Second, "ticket acknowledged once", func() bool {
		tk, ok := demoSystem.GetTicket(ticket1.ID)
		return ok && tk.Status == "acknowledged" && len(tk.Actions) == 1
	})

	alert2, ticket2 := demoSystem.CreateAlert("Northbound e2e oob ticket ack", 3, "search-api")
	oobCaps := &northbound.HelloCapabilities{
		Streaming: boolPtr(true), ApprovalUI: boolPtr(false), RichMedia: boolPtr(true), Push: boolPtr(true), Async: boolPtr(true),
	}
	bobOOB := mustDialClient(t, base, nil, bobTok, oobCaps)
	res2, herr := alice.SubmitIntent(ctx, hub.IntentRequest{
		Text: "请通过带外链接确认告警 " + alert2.ID, IdempotencyKey: "e2e-real-oob-1",
		TaskHint: &hub.TaskHint{SkillID: "alert-triage", SkillVersion: "1.0.0", Context: map[string]any{
			"alert_id": alert2.ID, "ticket_id": ticket2.ID,
		}},
	})
	if herr != nil {
		t.Fatalf("real oob intent submit failed: %v", herr)
	}
	_, oobApr := waitForEnvelopeType(t, bobOOB, 10*time.Second, northbound.TypeApprovalRequest, func(data map[string]any) bool {
		return asStr(data["task_id"]) == res2.TaskID
	})
	oobURL := asStr(oobApr["out_of_band_url"])
	oobApprovalID := asStr(oobApr["approval_id"])
	oobDigest := asStr(oobApr["args_digest"])
	oobTicket := asStr(oobApr["ticket"])
	if oobURL == "" || oobTicket == "" || oobDigest == "" {
		t.Fatalf("oob approval.request missing link/ticket/digest: %v", oobApr)
	}
	httpClient := &http.Client{Timeout: 5 * time.Second}
	pageResp, err := httpClient.Get(oobURL)
	if err != nil {
		t.Fatalf("get oob page: %v", err)
	}
	pageRaw, _ := io.ReadAll(pageResp.Body)
	_ = pageResp.Body.Close()
	if pageResp.StatusCode != 200 || !strings.Contains(string(pageRaw), oobApprovalID) || !strings.Contains(string(pageRaw), oobDigest) {
		t.Fatalf("oob page unexpected: %d %s", pageResp.StatusCode, string(pageRaw))
	}
	oobParsed, _ := url.Parse(oobURL)
	oobRes, oobStatus := restCall(t, base, nil, http.MethodPost, oobParsed.RequestURI(), bobTok, map[string]any{
		"decision": "approved", "args_digest": oobDigest, "comment": "real oob approval",
	})
	if oobStatus != 200 || oobRes["status"] != "approved" || oobRes["final"] != true {
		t.Fatalf("real oob approval failed: %d %v", oobStatus, oobRes)
	}
	var term2 map[string]any
	waitForEnvelope(t, alice, 25*time.Second, func(env northbound.Envelope) bool {
		if env.Type != northbound.TypeTaskTerminal {
			return false
		}
		data := envData(env)
		if asStr(data["task_id"]) == res2.TaskID {
			term2 = data
			return true
		}
		return false
	})
	if asStr(term2["status"]) != "succeeded" {
		t.Fatalf("real oob task did not succeed: %v", term2)
	}
	waitUntil(t, 5*time.Second, "oob ticket acknowledged once", func() bool {
		tk, ok := demoSystem.GetTicket(ticket2.ID)
		return ok && tk.Status == "acknowledged" && len(tk.Actions) == 1
	})

	recs, _ := a.Audit.List(1000)
	deg := findAudit(recs, func(r audit.Record) bool {
		return r.EventType == audit.TypeDegradation && r.Decision == "degraded" && strings.Contains(r.Detail, "degraded:approval_mode:ui->out_of_band_link")
	})
	if deg == nil {
		t.Fatalf("real hub must write approval_mode degradation audit record")
	}
	decAudit := findAudit(recs, func(r audit.Record) bool {
		return r.EventType == audit.TypeApproval && r.Decision == "approved" && r.TaskID == taskID
	})
	if decAudit == nil || decAudit.TokenID != "jti-e2e-bob" || len(decAudit.ActChain) < 2 {
		t.Fatalf("real approval audit must carry jti/act_chain: %+v", decAudit)
	}
	if verify, _ := a.Audit.Verify(); !verify.Valid {
		t.Fatalf("audit chain invalid after real e2e: %+v", verify)
	}
	intentAudit := findAudit(recs, func(r audit.Record) bool {
		return r.EventType == audit.TypeIntent && r.Decision == "task_created" && r.TaskID == taskID
	})
	if intentAudit == nil || intentAudit.TokenID != "jti-e2e-alice" {
		t.Fatalf("real intent audit missing jti: %+v", intentAudit)
	}
	taskResp, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/tasks/"+taskID, aliceTok, nil)
	if status != 200 || taskResp["status"] != "succeeded" || taskResp["manifest_id"] == nil {
		t.Fatalf("real task query after success unexpected: %d %v", status, taskResp)
	}
	a2aCheck, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/a2a", aliceTok, map[string]any{
		"jsonrpc": "2.0", "id": "e2e-a2a-1", "method": "GetTask", "params": map[string]any{"id": taskID},
	})
	if status != 200 || a2aCheck["error"] != nil {
		t.Fatalf("real a2a GetTask failed: %d %v", status, a2aCheck)
	}
	a2aTask := asMap(a2aCheck["result"])
	if asStr(asMap(a2aTask["status"])["state"]) != "completed" {
		t.Fatalf("real a2a state mapping unexpected: %v", a2aTask)
	}
}
