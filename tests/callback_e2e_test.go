package tests

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/northbound"
	"agentos/shared/identity"
	"agentos/shared/sign"
)

func startRealCallbackApp(t *testing.T, recv *cbReceiver, mutate func(*config.CallbackPushConfig)) (*app.App, string, func(sub, dept string, roles, scope []string, maxSens, jti string) string) {
	t.Helper()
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
	cfg := baseCoreConfig(t)
	cfg.NorthboundListen = "127.0.0.1:0"
	cfg.Approvers = config.ApproversConfig{Allowed: []string{"bob"}, Roles: []string{"approver"}, CredentialTTLMs: 60000, ApprovalTTLMs: 120000}
	cfg.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-local-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: idpKeyPath, LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local"},
	}
	cp := &cfg.Security.CallbackPush
	cp.Enabled = true
	cp.AllowedPorts = []int{443, recv.port}
	cp.AllowPrivate = true
	cp.AllowedPrivateHosts = []string{recv.hostPort()}
	cp.CAFile = recv.caFile
	cp.ChallengeTTLMs = 5000
	cp.SubscriptionTTLMs = 60000
	cp.ConnectTimeoutMs = 1000
	cp.RequestTimeoutMs = 1500
	cp.MaxAttempts = 3
	cp.BackoffBaseMs = 10
	cp.BackoffMaxMs = 40
	cp.MaxQueueDepth = 8
	cp.MaxQueueAgeMs = 60000
	cp.RateLimitPerMin = 600
	cp.GlobalRateLimitPerMin = 6000
	cp.ChallengeRateLimitPer10Min = 50
	cp.SecretKeyFile = filepath.Join(cfg.DataDir, "callback-push.key")
	if mutate != nil {
		mutate(cp)
	}
	a, err := app.New(cfg, app.Options{TemporalDisabled: true, ControlDisabled: true})
	if err != nil {
		t.Fatalf("start real app for callback e2e: %v", err)
	}
	t.Cleanup(a.Stop)
	mint := func(sub, dept string, roles, scope []string, maxSens, jti string) string {
		tok, serr := signer.Sign(identity.Claims{
			Issuer: "agentos-local-idp", Subject: sub, Audience: []string{"agentos"},
			ExpiresAt: time.Now().Add(20 * time.Minute).Unix(),
			DeptID:    dept, Roles: roles, Scope: scope, MaxSensitivity: maxSens,
			JTI: jti, ActChain: []string{sub, "agentos-core"},
		})
		if serr != nil {
			t.Fatal(serr)
		}
		return tok
	}
	return a, "http://" + a.NorthboundAddr(), mint
}

func realWsHello(t *testing.T, base, token, clientID string, decl *hub.CallbackDeclaration, caps *northbound.HelloCapabilities) (*northbound.WSConn, map[string]any) {
	t.Helper()
	wsURL := strings.Replace(base, "https://", "wss://", 1)
	wsURL = strings.Replace(wsURL, "http://", "ws://", 1) + "/hub/v1/ws"
	conn, _, err := northbound.DialWS(context.Background(), wsURL, nil, nil)
	if err != nil {
		t.Fatalf("real ws dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	payload := map[string]any{"client_id": clientID, "client_type": "other", "idp_token": token}
	if caps != nil {
		payload["capabilities"] = caps
	}
	if decl != nil {
		payload["callback"] = decl
	}
	rawSendEnv(t, conn, northbound.TypeClientHello, "hello-real", payload)
	reply := rawReadEnv(t, conn, 5*time.Second)
	if reply["type"] != northbound.TypeServerWelcome {
		t.Fatalf("real hello reply unexpected: %v", reply)
	}
	out, _ := reply["payload"].(map[string]any)
	return conn, out
}

func realRegisterCallback(t *testing.T, recv *cbReceiver, base, token, clientID string, decl hub.CallbackDeclaration) (*northbound.WSConn, string) {
	t.Helper()
	conn, welcome := realWsHello(t, base, token, clientID, &decl, fullCaps())
	cbw := callbackWelcomeOf(welcome)
	if cbw["state"] != hub.CallbackStateChallengePending {
		t.Fatalf("real welcome callback=%v", cbw)
	}
	ch := recv.waitChallenge(t, 4*time.Second)
	if !ch.SigValid || ch.Bearer != cbTestBearer {
		t.Fatalf("real challenge signature/bearer invalid: sig=%v bearer=%q", ch.SigValid, ch.Bearer)
	}
	cbID := strAny(cbw["callback_id"])
	wsWaitType(t, conn, 4*time.Second, northbound.TypeCallbackStatus, func(p map[string]any) bool {
		return strAny(p["callback_id"]) == cbID && strAny(p["state"]) == hub.CallbackStateActive
	})
	return conn, cbID
}

func waitNotifyType(t *testing.T, recv *cbReceiver, typ string, timeout time.Duration) cbReceived {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			t.Fatalf("timeout waiting notification type %s", typ)
		}
		rec := recv.waitNotify(t, left)
		if rec.NotificationType == typ {
			return rec
		}
	}
}

func primeHubFeed(t *testing.T, a *app.App) {
	t.Helper()
	if _, err := a.Hub.PollEvents(context.Background(), 0); err != nil {
		t.Fatalf("prime hub feed: %v", err)
	}
}

func realCreateTask(t *testing.T, a *app.App, id, status, summary string) {
	t.Helper()
	now := time.Now().UnixMilli()
	task := &orchestration.TaskState{
		TaskID: id, RunID: "run-1", WorkflowID: "wf-" + id, Status: status,
		TriggerID: "northbound", PolicyVersion: "northbound-v1", DeptID: "it-ops", Requester: "alice",
		MaxSensitivity: "S1", IntentSummary: "callback e2e " + id, ModelSummary: summary,
		Steps: []*orchestration.StepState{{
			StepID: "step-1", Index: 1, ToolName: "svc.write_item", Status: orchestration.StepSucceeded, TouchpointID: "tp-x",
		}},
		ApprovalIDs: []string{}, ReceiptIDs: []string{}, CreatedAtMs: now, UpdatedAtMs: now,
	}
	if err := a.State.CreateTask(task); err != nil {
		t.Fatalf("create task %s: %v", id, err)
	}
}

func waitRealCallbackState(t *testing.T, base, token, callbackID, want string, timeout time.Duration) map[string]any {
	t.Helper()
	var out map[string]any
	waitUntil(t, timeout, "real callback state "+want, func() bool {
		body, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/callbacks", token, nil)
		if status != 200 {
			return false
		}
		for _, raw := range asList(body["callbacks"]) {
			m, _ := raw.(map[string]any)
			if m != nil && m["callback_id"] == callbackID && m["state"] == want {
				out = m
				return true
			}
		}
		return false
	})
	return out
}

func TestCallbackE2ERealAppFullFlow(t *testing.T) {
	recv := newCallbackReceiver(t)
	a, base, mint := startRealCallbackApp(t, recv, nil)
	aliceTok := mint("alice", "it-ops", []string{"requester"}, []string{"*"}, "S1", "jti-cb-alice")
	bobTok := mint("bob", "it-ops", []string{"approver"}, []string{"*"}, "S2", "jti-cb-bob")
	aliceDecl := callbackTestDecl(recv.hookURL(), []string{"task.terminal"}, []string{"tasks"}, nil)
	bobDecl := callbackTestDecl(recv.hookURL(), []string{"approval.request"}, []string{"approvals"}, nil)
	aliceConn, aliceCB := realRegisterCallback(t, recv, base, aliceTok, "host-agent-alice", aliceDecl)
	bobConn, bobCB := realRegisterCallback(t, recv, base, bobTok, "host-agent-bob", bobDecl)
	defer bobConn.Close()
	chCount0, _ := recv.counts()
	primeHubFeed(t, a)

	realCreateTask(t, a, "task-cb-e2e-1", orchestration.TaskSucceeded, "e2e done")
	rec := waitNotifyType(t, recv, "task.terminal", 5*time.Second)
	if !rec.SigValid || rec.Bearer != cbTestBearer || rec.CallbackID != aliceCB || rec.Seq != "1" || rec.Attempt != "1" {
		t.Fatalf("real task.terminal notification unexpected: %+v", rec)
	}
	payload := notifyPayloadOf(t, rec)
	if payload["task_id"] != "task-cb-e2e-1" || payload["status"] != "succeeded" || payload["summary"] != "e2e done" {
		t.Fatalf("real task.terminal payload unexpected: %v", payload)
	}
	if strings.Contains(string(rec.Body), "steps") || strings.Contains(string(rec.Body), "params") {
		t.Fatalf("real task.terminal payload leaked raw fields: %s", string(rec.Body))
	}

	apr, err := a.Gov.CreateApproval("task-cb-e2e-1", "run-1", "step-1", "tp-x", "alice", "it-ops", "northbound-v1", "trace-cb-e2e", &governance.ApprovalRequirement{
		ToolName: "svc.write_item", ArgsDigest: "sha256:e2e", IdempotencyKey: "idem-cb-e2e-1",
		SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "e2e approval", Rollback: "revert",
	})
	if err != nil {
		t.Fatalf("create approval: %v", err)
	}
	recApr := waitNotifyType(t, recv, "approval.request", 5*time.Second)
	if recApr.CallbackID != bobCB || !recApr.SigValid || recApr.Bearer != cbTestBearer {
		t.Fatalf("real approval.request notification unexpected: %+v", recApr)
	}
	aprPayload := notifyPayloadOf(t, recApr)
	if aprPayload["approval_id"] != apr.ApprovalID || aprPayload["task_id"] != "task-cb-e2e-1" || aprPayload["tool_name"] != "svc.write_item" {
		t.Fatalf("real approval payload unexpected: %v", aprPayload)
	}
	if strings.Contains(string(recApr.Body), "ticket") || strings.Contains(string(recApr.Body), "out_of_band_url") {
		t.Fatalf("real approval notification leaked ticket/oob: %s", string(recApr.Body))
	}

	waitUntil(t, 3*time.Second, "alice delivered in audit", func() bool {
		return countDecision(callbackAuditDecisions(a.Audit), "delivered") >= 2
	})
	waitPullState(t, base, nil, aliceTok, aliceCB, 1, "delivered", 3*time.Second)
	waitPullState(t, base, nil, bobTok, bobCB, 1, "delivered", 3*time.Second)
	pullAlice, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/notifications?callback_id="+aliceCB+"&since_seq=0", aliceTok, nil)
	if status != 200 {
		t.Fatalf("real pull status=%d body=%v", status, pullAlice)
	}
	aliceEvents := asList(pullAlice["events"])
	if len(aliceEvents) != 1 {
		t.Fatalf("real pull alice events=%v", aliceEvents)
	}
	evA, _ := aliceEvents[0].(map[string]any)
	if evA["seq"] != float64(1) || evA["delivery_state"] != "delivered" || evA["delivery_id"] != rec.DeliveryID {
		t.Fatalf("real pull alice entry unexpected: %v", evA)
	}
	pullBob, _ := restCall(t, base, nil, http.MethodGet, "/hub/v1/notifications?callback_id="+bobCB+"&since_seq=0", bobTok, nil)
	bobEvents := asList(pullBob["events"])
	if len(bobEvents) != 1 {
		t.Fatalf("real pull bob events=%v", bobEvents)
	}
	evB, _ := bobEvents[0].(map[string]any)
	if evB["notification_type"] != "approval.request" || evB["delivery_state"] != "delivered" {
		t.Fatalf("real pull bob entry unexpected: %v", evB)
	}

	_, status = restCall(t, base, nil, http.MethodGet, "/hub/v1/callbacks", "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("unauth callbacks status=%d", status)
	}
	auditResp, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/audit?limit=200", bobTok, nil)
	chain, _ := auditResp["chain"].(map[string]any)
	if status != 200 || chain == nil || chain["valid"] != true {
		t.Fatalf("real audit chain via REST unexpected: %d %v", status, auditResp)
	}
	verify, verr := a.Audit.Verify()
	if verr != nil || !verify.Valid {
		t.Fatalf("real audit verify invalid: %+v err=%v", verify, verr)
	}
	recs, _ := a.Audit.List(0)
	hasAuthDenied := false
	hasCallback := false
	for _, r := range recs {
		if r.EventType == audit.TypeAuth && r.Decision == "denied" {
			hasAuthDenied = true
		}
		if r.EventType == audit.TypeCallback {
			hasCallback = true
		}
	}
	if !hasAuthDenied || !hasCallback {
		t.Fatalf("real audit chain must contain auth/denied and callback records: auth=%v callback=%v", hasAuthDenied, hasCallback)
	}

	_ = aliceConn.Close()
	realCreateTask(t, a, "task-cb-e2e-2", orchestration.TaskSucceeded, "second")
	rec2 := waitNotifyType(t, recv, "task.terminal", 5*time.Second)
	if rec2.CallbackID != aliceCB || rec2.Seq != "2" || rec2.DeliveryID == rec.DeliveryID {
		t.Fatalf("offline delivery unexpected: %+v", rec2)
	}
	reconn, welcome2 := realWsHello(t, base, aliceTok, "host-agent-alice", &aliceDecl, fullCaps())
	defer reconn.Close()
	cbw2 := callbackWelcomeOf(welcome2)
	if cbw2["callback_id"] != aliceCB || cbw2["state"] != hub.CallbackStateActive {
		t.Fatalf("reconnect must reuse active callback without re-challenge: %v", cbw2)
	}
	if chCount1, _ := recv.counts(); chCount1 != chCount0 {
		t.Fatalf("reconnect re-challenged: challenges=%d want %d", chCount1, chCount0)
	}
	realCreateTask(t, a, "task-cb-e2e-3", orchestration.TaskSucceeded, "third")
	rec3 := waitNotifyType(t, recv, "task.terminal", 5*time.Second)
	if rec3.Seq != "3" || rec3.CallbackID != aliceCB || !rec3.SigValid {
		t.Fatalf("post-reconnect delivery unexpected: %+v", rec3)
	}
	pullAfter, _ := restCall(t, base, nil, http.MethodGet, "/hub/v1/notifications?callback_id="+aliceCB+"&since_seq=2", aliceTok, nil)
	afterEvents := asList(pullAfter["events"])
	if len(afterEvents) != 1 {
		t.Fatalf("real pull since 2 unexpected: %v", pullAfter)
	}
	seenIDs := map[string]bool{rec.DeliveryID: true, rec2.DeliveryID: true, rec3.DeliveryID: true}
	if len(seenIDs) != 3 {
		t.Fatalf("delivery ids must be unique per seq: %v", seenIDs)
	}
}

func TestCallbackE2ERealAppDeadLetterDegradePullRecover(t *testing.T) {
	recv := newCallbackReceiver(t)
	a, base, mint := startRealCallbackApp(t, recv, func(cp *config.CallbackPushConfig) {
		cp.MaxAttempts = 2
	})
	aliceTok := mint("alice", "it-ops", []string{"requester"}, []string{"*"}, "S1", "jti-cb-deg")
	decl := callbackTestDecl(recv.hookURL(), []string{"task.terminal"}, []string{"tasks"}, nil)
	conn, cbID := realRegisterCallback(t, recv, base, aliceTok, "host-agent-deg", decl)
	_ = conn.Close()
	primeHubFeed(t, a)
	recv.setNotifyStatusFn(func(n int, rec cbReceived) int {
		if n <= 2 {
			return 500
		}
		return 401
	})
	realCreateTask(t, a, "task-cb-deg-1", orchestration.TaskSucceeded, "first")
	first := waitNotifyType(t, recv, "task.terminal", 5*time.Second)
	second := waitNotifyType(t, recv, "task.terminal", 5*time.Second)
	if first.Attempt != "1" || second.Attempt != "2" || first.DeliveryID != second.DeliveryID {
		t.Fatalf("dead letter retries unexpected: %+v %+v", first, second)
	}
	waitUntil(t, 4*time.Second, "dead letter audited", func() bool {
		return countDecision(callbackAuditDecisions(a.Audit), "dead_letter") >= 1
	})
	waitPullState(t, base, nil, aliceTok, cbID, 1, "dead_letter", 3*time.Second)
	pullDL, _ := restCall(t, base, nil, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", aliceTok, nil)
	dlEvents := asList(pullDL["events"])
	if len(dlEvents) != 1 {
		t.Fatalf("dead letter pull unexpected: %v", pullDL)
	}
	dlEv, _ := dlEvents[0].(map[string]any)
	if dlEv["delivery_state"] != "dead_letter" {
		t.Fatalf("first item must be dead_letter: %v", dlEv)
	}
	realCreateTask(t, a, "task-cb-deg-2", orchestration.TaskSucceeded, "second")
	unauth := waitNotifyType(t, recv, "task.terminal", 5*time.Second)
	if unauth.Seq != "2" || unauth.Attempt != "1" {
		t.Fatalf("unauthorized attempt unexpected: %+v", unauth)
	}
	waitRealCallbackState(t, base, aliceTok, cbID, hub.CallbackStateDegraded, 4*time.Second)
	pullDeg, _ := restCall(t, base, nil, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", aliceTok, nil)
	degEvents := asList(pullDeg["events"])
	if len(degEvents) != 2 {
		t.Fatalf("pull fallback while degraded unexpected: %v", pullDeg)
	}
	recv.setNotifyStatusFn(nil)
	reconn, cbw := realWsHello(t, base, aliceTok, "host-agent-deg", &decl, fullCaps())
	defer reconn.Close()
	pending := callbackWelcomeOf(cbw)
	if pending["state"] != hub.CallbackStateChallengePending {
		t.Fatalf("degraded re-hello welcome=%v", pending)
	}
	recv.waitChallenge(t, 4*time.Second)
	wsWaitType(t, reconn, 4*time.Second, northbound.TypeCallbackStatus, func(p map[string]any) bool {
		return strAny(p["callback_id"]) == cbID && strAny(p["state"]) == hub.CallbackStateActive
	})
	realCreateTask(t, a, "task-cb-deg-3", orchestration.TaskSucceeded, "third")
	rec3 := waitNotifyType(t, recv, "task.terminal", 5*time.Second)
	if rec3.Seq != "3" || !rec3.SigValid || rec3.CallbackID != cbID {
		t.Fatalf("post-recovery delivery unexpected: %+v", rec3)
	}
	waitUntil(t, 4*time.Second, "third delivered", func() bool {
		body, _ := restCall(t, base, nil, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=2", aliceTok, nil)
		evs := asList(body["events"])
		if len(evs) != 1 {
			return false
		}
		m, _ := evs[0].(map[string]any)
		return m["delivery_state"] == "delivered"
	})
	all, _ := restCall(t, base, nil, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", aliceTok, nil)
	if len(asList(all["events"])) != 3 {
		t.Fatalf("all inbox entries unexpected: %v", all)
	}
	if findAuditDetailByAudit(t, a.Audit, "recovered") == nil {
		t.Fatal("recovered audit missing on real app")
	}
	verify, verr := a.Audit.Verify()
	if verr != nil || !verify.Valid {
		t.Fatalf("real audit chain invalid: %+v err=%v", verify, verr)
	}
}

func findAuditDetailByAudit(t *testing.T, au *audit.Logger, decision string) map[string]any {
	t.Helper()
	recs, _ := au.List(0)
	for _, r := range recs {
		if r.EventType == audit.TypeCallback && r.Decision == decision {
			d := map[string]any{}
			if json.Unmarshal([]byte(r.Detail), &d) == nil {
				return d
			}
		}
	}
	return nil
}

func TestCallbackE2ERealAppSSRFNegatives(t *testing.T) {
	recv := newCallbackReceiver(t)
	a, base, mint := startRealCallbackApp(t, recv, nil)
	_ = a
	aliceTok := mint("alice", "it-ops", []string{"requester"}, []string{"*"}, "S1", "jti-cb-ssrf")
	hitListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer hitListener.Close()
	var hits int32
	go func() {
		for {
			c, aerr := hitListener.Accept()
			if aerr != nil {
				return
			}
			atomic.AddInt32(&hits, 1)
			_ = c.Close()
		}
	}()
	_, portStr, _ := net.SplitHostPort(hitListener.Addr().String())
	urls := []string{
		"http://127.0.0.1:" + portStr + "/hook",
		"https://127.0.0.1:" + portStr + "/hook",
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.8/hook",
		"https://localhost/hook",
	}
	for i, rawURL := range urls {
		decl := callbackTestDecl(rawURL, []string{"event"}, []string{"tasks"}, nil)
		_, welcome := realWsHello(t, base, aliceTok, "cb-ssrf-"+strInt(i), &decl, fullCaps())
		cbw := callbackWelcomeOf(welcome)
		if cbw["state"] != hub.CallbackStateRejected || cbw["reason"] != "url_blocked" {
			t.Fatalf("ssrf url %q welcome=%v", rawURL, cbw)
		}
		if strings.Contains(asJSON(cbw), "private_target") || strings.Contains(asJSON(cbw), "scheme") || strings.Contains(asJSON(cbw), "port_not_allowed") {
			t.Fatalf("welcome leaked detailed block reason for %q: %v", rawURL, cbw)
		}
	}
	time.Sleep(150 * time.Millisecond)
	if atomic.LoadInt32(&hits) != 0 {
		t.Fatalf("internal listener was hit %d times", hits)
	}
	blocked := 0
	for _, r := range callbackAuditRecords(a.Audit) {
		if r.Decision == "blocked_ssrf" {
			blocked++
		}
	}
	if blocked != len(urls) {
		t.Fatalf("blocked_ssrf audits=%d want %d", blocked, len(urls))
	}
}
