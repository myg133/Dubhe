package tests

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/northbound"
	"agentos/shared/identity"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func ms07ConsoleDir(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", "web", "console"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(abs, "index.html")); err != nil {
		t.Fatalf("console static artifact missing at %s: %v", abs, err)
	}
	return abs
}

func startMS07App(t *testing.T, mutate func(*config.Config)) (*app.App, func(subject, dept string, roles, scope []string, maxSens, jti string) string, *sign.KeyPair) {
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
	signToken := func(subject, dept string, roles, scope []string, maxSens, jti string) string {
		tok, serr := signer.Sign(identity.Claims{
			Subject: subject, Audience: []string{"agentos"}, ExpiresAt: time.Now().Add(10 * time.Minute).Unix(),
			DeptID: dept, Roles: roles, Scope: scope, MaxSensitivity: maxSens, JTI: jti,
			ActChain: []string{subject, "agentos-core"},
		})
		if serr != nil {
			t.Fatal(serr)
		}
		return tok
	}
	cfg := baseCoreConfig(t)
	cfg.Temporal = config.TemporalConfig{Address: "127.0.0.1:1", Namespace: "default", TaskQueue: "agent-os-core"}
	cfg.NorthboundListen = "127.0.0.1:0"
	cfg.ConsoleDir = ms07ConsoleDir(t)
	cfg.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-local-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: idpKeyPath, LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local"},
	}
	cfg.Approvers = config.ApproversConfig{Allowed: []string{"bob", "dave"}, Roles: []string{"approver"}, CredentialTTLMs: 300000, ApprovalTTLMs: 300000}
	if mutate != nil {
		mutate(cfg)
	}
	a, err := app.New(cfg, app.Options{TemporalDisabled: true, ControlDisabled: true})
	if err != nil {
		t.Fatalf("start app with northbound console: %v", err)
	}
	t.Cleanup(a.Stop)
	return a, signToken, idpKeys
}

func ms07RegisterTouchpoint(t *testing.T, a *app.App, tpID string, kp *sign.KeyPair) {
	t.Helper()
	m := testManifest(t, kp, tpID)
	tools := map[string]*pb.ToolContract{}
	for _, tc := range m.Tools {
		tools[tc.Name] = tc
	}
	a.Registry.Register(&registry.TouchpointInfo{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private", PublicKey: kp.Public,
		Manifest: m, ManifestVersion: "v1", Tools: tools, Skills: m.Skills, EventSources: m.Events,
		Connected: true, RegisteredAtMs: time.Now().UnixMilli(),
	})
}

func ms07MkTask(t *testing.T, a *app.App, taskID, status, requester, dept, sens, sourceTP string, steps []*orchestration.StepState) {
	t.Helper()
	now := time.Now().UnixMilli()
	task := &orchestration.TaskState{
		TaskID: taskID, RunID: "run-1", WorkflowID: "wf-" + taskID, Status: status,
		TriggerID: "northbound", PolicyVersion: "northbound-v1", DeptID: dept, Requester: requester,
		RequesterScope: []string{"svc.read", "svc.write"}, MaxSensitivity: sens, IntentSummary: "intent " + taskID,
		SourceTouchpoint: sourceTP, Steps: steps, ApprovalIDs: []string{}, ReceiptIDs: []string{},
		CreatedAtMs: now, UpdatedAtMs: now,
	}
	if err := a.State.CreateTask(task); err != nil {
		t.Fatal(err)
	}
}

func ms07MkApproval(t *testing.T, a *app.App, taskID, stepID, tool, requester, dept, digest string, required int, sideEffect string) string {
	t.Helper()
	rec, err := a.Gov.CreateApproval(taskID, "run-1", stepID, "tp-x", requester, dept, "northbound-v1", "trace-ms07", &governance.ApprovalRequirement{
		ToolName: tool, ArgsDigest: digest, IdempotencyKey: "idem-" + taskID + "-" + stepID,
		SideEffect: sideEffect, RequiredApprovals: required, Risk: "reversible_write", Summary: "approve " + tool + " for " + taskID, Rollback: "revert",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = a.State.UpdateTask(taskID, func(t *orchestration.TaskState) error {
		t.ApprovalIDs = append(t.ApprovalIDs, rec.ApprovalID)
		if st := t.FindStep(stepID); st != nil {
			st.ApprovalID = rec.ApprovalID
			st.ArgsDigest = digest
		}
		return nil
	})
	return rec.ApprovalID
}

func TestMS07ConsoleStaticHeadersAndSession(t *testing.T) {
	a, signToken, idpKeys := startMS07App(t, nil)
	base := "http://" + a.NorthboundAddr()
	client := &http.Client{Timeout: 5 * time.Second}

	resp, err := client.Get(base + "/console/")
	if err != nil {
		t.Fatalf("get console: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("console index status=%d, want 200", resp.StatusCode)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	wantCSP := "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self' ws: wss:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	if csp != wantCSP {
		t.Fatalf("console CSP must stay unchanged, got %q", csp)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("X-Frame-Options") != "DENY" || resp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("console security headers incomplete: %v", resp.Header)
	}
	body, _ := os.ReadFile(filepath.Join(ms07ConsoleDir(t), "index.html"))
	html := string(body)
	if strings.Contains(html, "<script>") || strings.Contains(html, "<style>") || strings.Contains(html, "style=\"") {
		t.Fatalf("console index must not use inline script/style with strict CSP")
	}
	for _, asset := range []string{
		"app.js", "styles.css",
		"vendor/preact.module.js", "vendor/hooks.module.js", "vendor/htm.module.js", "vendor/manifest.json",
	} {
		ar, gerr := client.Get(base + "/console/" + asset)
		if gerr != nil {
			t.Fatalf("get console asset %s: %v", asset, gerr)
		}
		_ = ar.Body.Close()
		if ar.StatusCode != 200 || ar.Header.Get("Content-Security-Policy") != wantCSP {
			t.Fatalf("console asset %s status=%d csp=%q", asset, ar.StatusCode, ar.Header.Get("Content-Security-Policy"))
		}
	}
	for _, p := range []string{
		"/console/../../core/config.go", "/console/%2e%2e/%2e%2e/core/config.go", "/console/unknown.js",
		"/console/vendor/unknown.js", "/console/vendor/.hidden", "/console/js/.hidden.js", "/console/js/notes.txt",
		"/console/js/%2e%2e/app.js", "/console/vendor/../index.html",
	} {
		req, _ := http.NewRequest(http.MethodGet, base+p, nil)
		rr, rerr := client.Do(req)
		if rerr != nil {
			continue
		}
		_ = rr.Body.Close()
		if rr.StatusCode == 200 {
			t.Fatalf("console must not serve unexpected path %s", p)
		}
	}
	if _, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/events", "", nil); status != 401 {
		t.Fatalf("unauthenticated events API must be 401, got %d", status)
	}

	aliceTok := signToken("alice", "it-ops", []string{"requester"}, []string{"alerting.read"}, "S1", "jti-ms07-alice")
	bobTok := signToken("bob", "it-ops", []string{"approver"}, []string{"alerting.read"}, "S1", "jti-ms07-bob")
	ownerTok := signToken("owner", "it-ops", []string{"domain_owner", "oncall"}, []string{"*"}, "S3", "jti-ms07-owner")
	opsTok := signToken("ops", "it-ops", []string{"platform_ops", "oncall"}, []string{"*"}, "S3", "jti-ms07-ops")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	alice := mustDialClient(t, base, nil, aliceTok, fullCaps())
	if alice.Welcome.Permissions == nil {
		t.Fatalf("server.welcome must expose computed permissions for console")
	}
	if alice.Welcome.Permissions.Approver || alice.Welcome.Permissions.Takeover || alice.Welcome.Permissions.Ops ||
		alice.Welcome.Permissions.EstopLocal || alice.Welcome.Permissions.Auditor || alice.Welcome.Permissions.ReadOnly ||
		!alice.Welcome.Permissions.EstopGlobal {
		t.Fatalf("requester must receive only the global estop safety fallback: %+v", alice.Welcome.Permissions)
	}
	bob := mustDialClient(t, base, nil, bobTok, fullCaps())
	if bob.Welcome.Permissions == nil || !bob.Welcome.Permissions.Approver || bob.Welcome.Permissions.Takeover {
		t.Fatalf("approver permissions unexpected: %+v", bob.Welcome.Permissions)
	}
	owner := mustDialClient(t, base, nil, ownerTok, fullCaps())
	if owner.Welcome.Permissions == nil || !owner.Welcome.Permissions.Takeover || !owner.Welcome.Permissions.EstopGlobal || !owner.Welcome.Permissions.EstopLocal {
		t.Fatalf("owner permissions unexpected: %+v", owner.Welcome.Permissions)
	}
	ops := mustDialClient(t, base, nil, opsTok, fullCaps())
	if ops.Welcome.Permissions == nil || !ops.Welcome.Permissions.Ops || !ops.Welcome.Permissions.EstopGlobal {
		t.Fatalf("ops permissions unexpected: %+v", ops.Welcome.Permissions)
	}
	_ = ctx

	expiredTok, err := identity.NewLocalSigner("agentos-local-idp", "local-idp-1", idpKeys).Sign(identity.Claims{
		Issuer: "agentos-local-idp", Subject: "alice", Audience: []string{"agentos"}, ExpiresAt: time.Now().Add(-time.Hour).Unix(),
		DeptID: "it-ops", Roles: []string{"requester"}, Scope: []string{"alerting.read"}, MaxSensitivity: "S1", JTI: "expired",
		ActChain: []string{"alice", "agentos-core"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, derr := northbound.Dial(context.Background(), base, northbound.ClientOptions{Token: expiredTok, Capabilities: fullCaps()})
	var he *hub.HubError
	if derr == nil || !errors.As(derr, &he) || he.Code != hub.CodeAuthInvalid || !strings.Contains(strings.ToLower(he.Message), "expired") {
		t.Fatalf("validly-signed expired IdP token must be rejected specifically for expiry, got %v", derr)
	}
}

func TestMS07ConsoleAPIsEventsPipelineReceiptsAndTakeover(t *testing.T) {
	a, signToken, _ := startMS07App(t, nil)
	base := "http://" + a.NorthboundAddr()
	aliceTok := signToken("alice", "it-ops", []string{"requester"}, []string{"svc.read", "svc.write"}, "S1", "jti-api-alice")
	bobTok := signToken("bob", "it-ops", []string{"approver"}, []string{"svc.read", "svc.write"}, "S1", "jti-api-bob")
	daveTok := signToken("dave", "it-ops", []string{"approver"}, []string{"svc.read", "svc.write"}, "S1", "jti-api-dave")
	carolTok := signToken("carol", "other-dept", []string{"viewer"}, []string{"svc.read"}, "S1", "jti-api-carol")
	ownerTok := signToken("owner", "it-ops", []string{"domain_owner", "oncall"}, []string{"*"}, "S3", "jti-api-owner")
	opsTok := signToken("ops", "it-ops", []string{"platform_ops", "oncall"}, []string{"*"}, "S3", "jti-api-ops")

	tpKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	ms07RegisterTouchpoint(t, a, "tp-x", tpKP)

	now := time.Now().UnixMilli()
	ms07MkTask(t, a, "task-real-1", orchestration.TaskWaitingApproval, "alice", "it-ops", "S1", "tp-x", []*orchestration.StepState{
		{StepID: "step-1", Index: 1, ToolName: "svc.write_item", Status: orchestration.StepWaitingApproval, TouchpointID: "tp-x", SideEffect: "REVERSIBLE_WRITE"},
	})
	apr1 := ms07MkApproval(t, a, "task-real-1", "step-1", "svc.write_item", "alice", "it-ops", "sha256:real-1", 1, "REVERSIBLE_WRITE")
	ms07MkTask(t, a, "task-real-2", orchestration.TaskWaitingApproval, "alice", "it-ops", "S1", "tp-x", []*orchestration.StepState{
		{StepID: "step-1", Index: 1, ToolName: "svc.write_item", Status: orchestration.StepUnknown, TouchpointID: "tp-x", SideEffect: "REVERSIBLE_WRITE"},
	})
	apr2 := ms07MkApproval(t, a, "task-real-2", "step-1", "svc.write_item", "alice", "it-ops", "sha256:real-2", 2, "IRREVERSIBLE_WRITE")
	ms07MkTask(t, a, "task-tk", orchestration.TaskWaitingApproval, "alice", "it-ops", "S2", "tp-x", []*orchestration.StepState{
		{StepID: "step-1", Index: 1, ToolName: "svc.read_item", Status: orchestration.StepSucceeded, TouchpointID: "tp-x"},
		{StepID: "step-2", Index: 2, ToolName: "svc.write_item", Status: orchestration.StepWaitingApproval, TouchpointID: "tp-x", Params: json.RawMessage(`{"ticket_id":"TK-9","secret":"TAKEOVER_SECRET_PARAM"}`), SideEffect: "REVERSIBLE_WRITE", PlanReason: "TAKEOVER_SECRET_PLAN", ExpectedImpact: "TAKEOVER_SECRET_IMPACT"},
	})
	aprTK := ms07MkApproval(t, a, "task-tk", "step-2", "svc.write_item", "alice", "it-ops", "sha256:tk-2", 1, "REVERSIBLE_WRITE")
	ms07MkTask(t, a, "task-s2", orchestration.TaskWaitingApproval, "alice", "it-ops", "S2", "tp-x", []*orchestration.StepState{
		{StepID: "step-1", Index: 1, ToolName: "svc.write_item", Status: orchestration.StepPending, TouchpointID: "tp-x", Params: json.RawMessage(`{"secret":"TOP_SECRET_PARAM"}`), PlanReason: "secret plan", SideEffect: "REVERSIBLE_WRITE"},
	})
	_, _ = a.State.UpdateTask("task-s2", func(ts *orchestration.TaskState) error {
		ts.Manifest = &orchestration.Manifest{
			ManifestID: "man-s2", ManifestHash: "sha256:man-s2", TaskID: "task-s2", RunID: "run-1",
			PolicyDecision: "allow", PolicyVersion: "p1", ActiveSkillRef: "tp-x/skill@1.0.0", StepIDs: []string{"step-1"},
		}
		return nil
	})

	if err := a.Store.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BSituation)), "src/ent-1", map[string]any{
			"source": "src", "entity_id": "ent-1", "last_event_type": "created", "last_cursor": 3,
			"sensitivity": "S1", "last_seen_ms": now, "event_count": 4, "detail_secret": "SITUATION_SECRET",
		})
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BSituation)), "src/ent-s2", map[string]any{
			"source": "src", "entity_id": "ent-s2", "last_event_type": "created",
			"sensitivity": "S2", "last_seen_ms": now, "event_count": 9, "detail_secret": "S2_DETAIL_SECRET",
		})
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BSituation)), "src/ent-tk-s2", map[string]any{
			"source": "src", "entity_id": "ent-tk-s2", "last_event_type": "created",
			"sensitivity": "S2", "last_seen_ms": now, "event_count": 3, "detail_secret": "TAKEOVER_SITUATION_SECRET",
		})
	}); err != nil {
		t.Fatal(err)
	}

	payloadS1, _ := json.Marshal(map[string]any{"alert_id": "A-1", "note": "visible-event"})
	payloadS2, _ := json.Marshal(map[string]any{"alert_id": "A-2", "secret": "EVENT_SECRET_S2"})
	ev1 := &pb.Event{
		EventId: "ev-1", TouchpointId: "tp-x", Source: "src", SchemaId: "src.event", SchemaVersion: "1",
		Cursor: 1, DedupKey: "dedup-1", Priority: pb.Event_HIGH, Sensitivity: "S1",
		OccurredAtMs: now, Payload: payloadS1, TraceId: "trace-ev-1", EntityId: "ent-1", EventType: "src.created",
	}
	ev2 := &pb.Event{
		EventId: "ev-2", TouchpointId: "tp-x", Source: "src", SchemaId: "src.event", SchemaVersion: "1",
		Cursor: 2, DedupKey: "dedup-2", Priority: pb.Event_CRITICAL, Sensitivity: "S2",
		OccurredAtMs: now, Payload: payloadS2, TraceId: "trace-ev-2", EntityId: "ent-s2", EventType: "src.created", Replay: true,
	}
	if _, err := a.Store.AppendEvent(ev1.TouchpointId, ev1, now, 60000); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Store.AppendEvent(ev2.TouchpointId, ev2, now, 60000); err != nil {
		t.Fatal(err)
	}
	a.Funnel.Inc("l1_entered")
	a.Funnel.Inc("l1_passed")
	a.Funnel.Inc("triggered")
	a.Funnel.Inc("estop_blocked")
	a.Funnel.Inc("takeover_blocked")
	if err := a.Store.SetConsumerCursor("consumer_funnel", 1); err != nil {
		t.Fatal(err)
	}

	evResp, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/events?limit=50", aliceTok, nil)
	if status != 200 {
		t.Fatalf("events API failed: %d %v", status, evResp)
	}
	evList := asList(evResp["events"])
	if len(evList) != 2 || evResp["latest_seq"].(float64) < 2 {
		t.Fatalf("events payload unexpected: %v", evResp)
	}
	evS1 := asMap(evList[0])
	evS2 := asMap(evList[1])
	if evS1["source"] != "src" || evS1["cursor"].(float64) != 1 || evS1["priority"] == "" || evS1["replay"] != false {
		t.Fatalf("event fields incomplete: %v", evS1)
	}
	if evS1["payload"] == nil {
		t.Fatalf("S1 event payload must be visible to S1 requester: %v", evS1)
	}
	if evS2["trimmed"] != true || evS2["payload"] != nil || evS2["replay"] != true {
		t.Fatalf("S2 event must be summarized for S1 ceiling: %v", evS2)
	}
	ownerEv, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/events?limit=50", ownerTok, nil)
	if status != 200 {
		t.Fatalf("owner events API failed: %d", status)
	}
	ownerEvS2 := asMap(asList(ownerEv["events"])[1])
	if ownerEvS2["trimmed"] == true || ownerEvS2["payload"] == nil {
		t.Fatalf("S3 owner should see full S2 event: %v", ownerEvS2)
	}

	pipe, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/pipeline", aliceTok, nil)
	if status != 200 {
		t.Fatalf("pipeline API failed: %d %v", status, pipe)
	}
	funnel := asMap(pipe["funnel"])
	for _, k := range []string{"l1_entered", "l1_passed", "triggered", "estop_blocked", "takeover_blocked"} {
		if funnel[k] == nil || funnel[k].(float64) < 1 {
			t.Fatalf("funnel counter %s missing in pipeline: %v", k, funnel)
		}
	}
	consumersMap := asMap(pipe["consumers"])
	if consumersMap["consumer_funnel"] == nil || consumersMap["consumer_funnel"].(float64) < 1 {
		t.Fatalf("consumer cursor missing: %v", pipe["consumers"])
	}
	if pipe["backlog"] == nil || pipe["credit_action"] == nil {
		t.Fatalf("pipeline must expose backlog and credit status: %v", pipe)
	}

	rcpt := &pb.Receipt{
		ReceiptId: "rcpt-ms07-1", CommandId: "cmd-ms07-1", TaskId: "task-real-1", RunId: "run-1", StepId: "step-1",
		IdempotencyKey: "idem-ms07-1", Decision: "allowed", PolicyVersion: "pep.v1",
		ArgsDigest: "sha256:args-ms07", ResultDigest: "sha256:result-ms07", SideEffect: true,
		Outcome: "succeeded", StartedAtMs: now, FinishedAtMs: now + 10, TouchpointId: "tp-x",
		Kind: "command", ToolName: "svc.write_item", ResultJson: `{"ticket_id":"TK-9","ok":true}`,
	}
	if err := sign.SignReceipt(tpKP, rcpt); err != nil {
		t.Fatal(err)
	}
	rawR, err := store.MarshalProto(rcpt)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Store.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BReceipts)).Put([]byte(rcpt.IdempotencyKey), rawR)
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeReconcile, TaskID: "task-real-1", RunID: "run-1", StepID: "step-1",
		TouchpointID: "tp-x", Decision: "matched", ReceiptID: rcpt.ReceiptId, ArgsDigest: rcpt.ArgsDigest, ResultDigest: rcpt.ResultDigest,
		Detail: "receipt verified",
	})
	rcResp, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/receipts?task_id=task-real-1", aliceTok, nil)
	if status != 200 {
		t.Fatalf("receipts API failed: %d %v", status, rcResp)
	}
	rcList := asList(rcResp["receipts"])
	if len(rcList) != 1 {
		t.Fatalf("receipts count=%d, want 1", len(rcList))
	}
	rv := asMap(rcList[0])
	if rv["signature_valid"] != true || rv["signature_status"] != "verified" || rv["args_digest"] != "sha256:args-ms07" || rv["result_digest"] != "sha256:result-ms07" {
		t.Fatalf("receipt detail signature/digests unexpected: %v", rv)
	}
	if rv["reconcile_status"] != "matched" || rv["idempotency_hit"] == nil || rv["idempotent_replay"] == nil {
		t.Fatalf("receipt reconcile/idempotency fields unexpected: %v", rv)
	}
	if _, s := restCall(t, base, nil, http.MethodGet, "/hub/v1/receipts?task_id=task-real-1", carolTok, nil); s != 404 {
		t.Fatalf("cross-dept receipt query must be 404, got %d", s)
	}

	taskS1, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/tasks/task-real-1", aliceTok, nil)
	if status != 200 || taskS1["trimmed"] == true || taskS1["status"] != "waiting_approval" {
		t.Fatalf("task view unexpected: %d %v", status, taskS1)
	}
	_, _ = restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+apr1+"/decision", bobTok, map[string]any{
		"args_digest": "sha256:real-1", "decision": "approved", "comment": "api approve",
	})
	_, _ = restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+apr1+"/decision", bobTok, map[string]any{
		"args_digest": "sha256:real-1", "decision": "approved",
	})
	conflict, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+apr1+"/decision", bobTok, map[string]any{
		"args_digest": "sha256:real-1", "decision": "approved",
	})
	if status != 409 || conflict["code"] != hub.CodeApprovalNotPending || asMap(conflict["approval"])["status"] != "approved" {
		t.Fatalf("approved conflict response unexpected: %d %v", status, conflict)
	}
	if _, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+apr2+"/decision", bobTok, map[string]any{
		"args_digest": "sha256:real-2", "decision": "approved",
	}); status != 200 {
		t.Fatalf("first approver of irreversible approval failed: %d", status)
	}
	partial, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/approvals/"+apr2, bobTok, nil)
	if status != 200 || partial["status"] != "pending" || len(asList(partial["approvers"])) != 1 || asInt(partial["required_approvals"]) != 2 {
		t.Fatalf("two-person progress view unexpected: %d %v", status, partial)
	}
	if _, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+apr2+"/decision", daveTok, map[string]any{
		"args_digest": "sha256:real-2", "decision": "approved",
	}); status != 200 {
		t.Fatalf("second approver of irreversible approval failed: %d", status)
	}
	aprSelf := ms07MkApproval(t, a, "task-real-1", "step-1", "svc.write_item", "alice", "it-ops", "sha256:self", 1, "REVERSIBLE_WRITE")
	if _, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+aprSelf+"/decision", aliceTok, map[string]any{
		"args_digest": "sha256:self", "decision": "approved",
	}); status != 403 {
		t.Fatalf("requester self approval must be 403, got %d", status)
	}

	expID := ms07MkApproval(t, a, "task-real-1", "step-1", "svc.write_item", "alice", "it-ops", "sha256:exp", 1, "REVERSIBLE_WRITE")
	if err := a.Store.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BApprovals))
		var rec governance.ApprovalRecord
		ok, err := store.GetJSON(b, expID, &rec)
		if err != nil || !ok {
			return err
		}
		rec.ExpiresAtMs = time.Now().Add(-time.Second).UnixMilli()
		return store.PutJSON(b, expID, &rec)
	}); err != nil {
		t.Fatal(err)
	}
	expView, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/approvals/"+expID, bobTok, nil)
	if status != 200 || expView["status"] != "expired" {
		t.Fatalf("expired approval effective status unexpected: %d %v", status, expView)
	}
	if _, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+expID+"/decision", bobTok, map[string]any{
		"args_digest": "sha256:exp", "decision": "approved",
	}); status != 409 {
		t.Fatalf("deciding expired approval must be 409, got %d", status)
	}

	rejectEmpty := ms07MkApproval(t, a, "task-real-1", "step-1", "svc.write_item", "alice", "it-ops", "sha256:reject-empty", 1, "REVERSIBLE_WRITE")
	emptyRej, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+rejectEmpty+"/decision", bobTok, map[string]any{
		"args_digest": "sha256:reject-empty", "decision": "rejected", "comment": "   ",
	})
	if status != 400 || emptyRej["code"] != hub.CodeApprovalReasonNeeded {
		t.Fatalf("empty rejection reason must be rejected 400 %s, got %d %v", hub.CodeApprovalReasonNeeded, status, emptyRej)
	}
	if recStill, ok, _ := a.Gov.GetApproval(rejectEmpty); !ok || recStill.Status != governance.ApprovalPending {
		t.Fatalf("empty rejection must leave approval pending: %+v", recStill)
	}
	if _, _, _, gerr := a.Gov.DecideApprovalAs(rejectEmpty, "rejected", governance.ApproverIdentity{Subject: "bob"}, "  "); gerr == nil {
		t.Fatalf("governance must reject rejection without reason")
	}
	if recStill, ok, _ := a.Gov.GetApproval(rejectEmpty); !ok || recStill.Status != governance.ApprovalPending {
		t.Fatalf("governance empty rejection must leave approval pending: %+v", recStill)
	}
	rejOK, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+rejectEmpty+"/decision", bobTok, map[string]any{
		"args_digest": "sha256:reject-empty", "decision": "rejected", "comment": "unsafe change",
	})
	if status != 200 || rejOK["status"] != "rejected" {
		t.Fatalf("rejection with reason failed: %d %v", status, rejOK)
	}
	rejRec, ok, _ := a.Gov.GetApproval(rejectEmpty)
	if !ok || len(rejRec.Actions) != 1 || rejRec.Actions[0].Comment != "unsafe change" {
		t.Fatalf("rejection audit/action comment missing: %+v", rejRec)
	}

	_, _ = a.State.UpdateTask("task-real-2", func(ts *orchestration.TaskState) error {
		ts.Status = orchestration.TaskFailed
		ts.Reason = "manual_reconciliation_required"
		ts.UnknownReconcile = true
		if st := ts.FindStep("step-1"); st != nil {
			st.Status = orchestration.StepUnknown
		}
		return nil
	})
	if err := a.State.PutUnknown(&orchestration.UnknownRecord{
		TaskID: "task-real-2", RunID: "run-1", StepID: "step-1", ToolName: "svc.write_item",
		TouchpointID: "tp-x", IdempotencyKey: "idem-unknown", ArgsDigest: "sha256:unk",
		Reason: "receipt lost", Status: "pending_manual_reconciliation", CreatedAtMs: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/unknown/resolve", aliceTok, map[string]any{
		"task_id": "task-real-2", "run_id": "run-1", "step_id": "step-1", "resolution": "executed",
	}); status != 403 {
		t.Fatalf("non-ops resolve unknown must be 403, got %d", status)
	}
	resolved, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/unknown/resolve", opsTok, map[string]any{
		"task_id": "task-real-2", "run_id": "run-1", "step_id": "step-1", "resolution": "executed", "reason": "manual check",
	})
	if status != 200 || resolved["status"] != "resolved_executed" {
		t.Fatalf("resolve unknown failed: %d %v", status, resolved)
	}
	unkList, _ := restCall(t, base, nil, http.MethodGet, "/hub/v1/unknown", opsTok, nil)
	if len(asList(unkList["unknown_queue"])) < 1 || asMap(asList(unkList["unknown_queue"])[0])["status"] != "resolved_executed" {
		t.Fatalf("unknown status not updated: %v", unkList)
	}
	if _, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/unknown/resolve", opsTok, map[string]any{
		"task_id": "task-real-2", "run_id": "run-1", "step_id": "step-1", "resolution": "not_executed",
	}); status != 409 {
		t.Fatalf("conflicting unknown resolution must be 409, got %d", status)
	}
	recs, _ := a.Audit.List(500)
	if findAudit(recs, func(r audit.Record) bool {
		return r.EventType == audit.TypeReconcile && r.Decision == "resolved_executed" && r.TaskID == "task-real-2" && r.RequesterID == "ops"
	}) == nil {
		t.Fatalf("unknown resolution audit record missing")
	}

	if _, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/takeover", aliceTok, map[string]any{"scope": "task", "target": "task-tk", "reason": "no role"}); status != 403 {
		t.Fatalf("takeover without role must be 403, got %d", status)
	}
	tkResp, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/takeover", ownerTok, map[string]any{"scope": "task", "target": "task-tk", "reason": "human in loop"})
	if status != 200 || tkResp["active"] != true {
		t.Fatalf("takeover failed: %d %v", status, tkResp)
	}
	ho := asMap(tkResp["handoff"])
	if ho["scope"] != "task" || len(asList(ho["unclosed_steps"])) < 1 || len(asList(ho["pending_approvals"])) < 1 || len(asList(ho["operation_sheet"])) < 1 || len(asList(ho["suggestions"])) < 1 {
		t.Fatalf("takeover handoff incomplete: %v", ho)
	}
	if asMap(ho["situation"])["situation"] == nil {
		t.Fatalf("takeoff handoff must include minimal situation: %v", ho["situation"])
	}
	pendingIDs := map[string]bool{}
	for _, it := range asList(ho["pending_approvals"]) {
		pendingIDs[asStr(asMap(it)["approval_id"])] = true
	}
	if !pendingIDs[aprTK] {
		t.Fatalf("handoff pending approvals missing %s: %v", aprTK, pendingIDs)
	}
	ownerList, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/takeover", ownerTok, nil)
	if status != 200 || len(asList(ownerList["takeovers"])) != 1 {
		t.Fatalf("owner takeover list unexpected: %d %v", status, ownerList)
	}
	ownerHO := asMap(asMap(asList(ownerList["takeovers"])[0])["handoff"])
	ownerSteps := asList(ownerHO["unclosed_steps"])
	if len(ownerSteps) != 1 || asMap(ownerSteps[0])["params"] == nil || asStr(asMap(ownerSteps[0])["plan_reason"]) != "TAKEOVER_SECRET_PLAN" {
		t.Fatalf("owner takeover handoff must keep full step details: %v", ownerSteps)
	}
	ownerSit := asMap(asMap(asMap(ownerHO["situation"])["situation"])["src/ent-tk-s2"])
	if ownerSit["detail_secret"] != "TAKEOVER_SITUATION_SECRET" || ownerSit["trimmed"] == true {
		t.Fatalf("owner takeover handoff must keep full situation: %v", ownerSit)
	}
	aliceList, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/takeover", aliceTok, nil)
	if status != 200 || len(asList(aliceList["takeovers"])) != 1 {
		t.Fatalf("same-dept low-priv takeover list unexpected: %d %v", status, aliceList)
	}
	aliceRaw, _ := json.Marshal(aliceList)
	for _, secret := range []string{"TAKEOVER_SECRET_PARAM", "TAKEOVER_SECRET_PLAN", "TAKEOVER_SECRET_IMPACT", "TAKEOVER_SITUATION_SECRET"} {
		if strings.Contains(string(aliceRaw), secret) {
			t.Fatalf("low-priv takeover list leaked %s: %s", secret, string(aliceRaw))
		}
	}
	aliceHO := asMap(asMap(asList(aliceList["takeovers"])[0])["handoff"])
	aliceSteps := asList(aliceHO["unclosed_steps"])
	if len(aliceSteps) != 1 || asMap(aliceSteps[0])["trimmed"] != true || asMap(aliceSteps[0])["params"] != nil || asMap(aliceSteps[0])["plan_reason"] != nil || asMap(aliceSteps[0])["expected_impact"] != nil {
		t.Fatalf("low-priv takeover handoff must trim step fields: %v", aliceSteps)
	}
	aliceSit := asMap(asMap(asMap(aliceHO["situation"])["situation"])["src/ent-tk-s2"])
	if aliceSit["trimmed"] != true || aliceSit["detail_secret"] != nil {
		t.Fatalf("low-priv takeover handoff must trim situation: %v", aliceSit)
	}
	carolList, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/takeover", carolTok, nil)
	if status != 200 || len(asList(carolList["takeovers"])) != 0 {
		t.Fatalf("cross-dept takeover list must be empty: %d %v", status, carolList)
	}
	taskTK, _, _ := a.State.GetTask("task-tk")
	if taskTK == nil || !taskTK.TakenOver || taskTK.TakenOverBy != "owner" {
		t.Fatalf("task takeover state not persisted: %+v", taskTK)
	}
	if blocked, _ := a.Gov.TakeoverBlocking("tp-x", "task-tk"); !blocked {
		t.Fatalf("governance takeover blocking must be active for task-tk")
	}
	_, gateErr := a.Gov.PrepareStep(governance.StepInput{
		TaskID: "task-tk", RunID: "run-1", StepID: "step-2", TouchpointID: "tp-x", ToolName: "svc.write_item",
		Params: []byte(`{"ticket_id":"TK-9"}`), Requester: "alice", DeptID: "it-ops",
		RequesterScope: []string{"svc.read", "svc.write"}, MaxSensitivity: "S1",
		Budget: config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000}, TaskStartedAtMs: now,
	})
	if _, ok := governance.IsGateCode(gateErr, "takeover_active"); !ok {
		t.Fatalf("PrepareStep must be blocked with takeover_active, got %v", gateErr)
	}
	relResp, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/takeover/release", ownerTok, map[string]any{"scope": "task", "target": "task-tk"})
	if status != 200 || relResp["active"] != false || asMap(relResp["handoff"])["scope"] != "task" {
		t.Fatalf("release takeover unexpected: %d %v", status, relResp)
	}
	if taskTK, _, _ = a.State.GetTask("task-tk"); taskTK.TakenOver || taskTK.TakenOverBy != "" {
		t.Fatalf("task takeover flags not cleared: %+v", taskTK)
	}
	auditResp, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/audit?limit=300", ownerTok, nil)
	if status != 200 || asMap(auditResp["chain"])["valid"] != true {
		t.Fatalf("audit chain invalid or query failed: %d %v", status, auditResp)
	}
	recs = nil
	for _, it := range asList(auditResp["records"]) {
		m := asMap(it)
		if m["event_type"] == "takeover" && m["decision"] == "taken_over" {
			recs = append(recs, audit.Record{EventType: "takeover", Decision: "taken_over", Detail: asStr(m["detail"])})
		}
		if m["event_type"] == "takeover" && m["decision"] == "released" {
			recs = append(recs, audit.Record{EventType: "takeover", Decision: "released", Detail: asStr(m["detail"])})
		}
	}
	hasTaken, hasReleased := false, false
	for _, r := range recs {
		if r.Decision == "taken_over" && strings.Contains(r.Detail, "unclosed_steps=") {
			hasTaken = true
		}
		if r.Decision == "released" && strings.Contains(r.Detail, "unclosed_steps=") {
			hasReleased = true
		}
	}
	if !hasTaken || !hasReleased {
		t.Fatalf("takeover audit records missing handoff summary: %+v", recs)
	}

	ms07MkTask(t, a, "task-tk2", orchestration.TaskWaitingApproval, "alice", "it-ops", "S1", "tp-x", []*orchestration.StepState{
		{StepID: "step-1", Index: 1, ToolName: "svc.write_item", Status: orchestration.StepWaitingApproval, TouchpointID: "tp-x"},
	})
	tpResp, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/takeover", ownerTok, map[string]any{"scope": "touchpoint", "target": "tp-x", "reason": "touchpoint manual"})
	if status != 200 || tpResp["active"] != true {
		t.Fatalf("touchpoint takeover failed: %d %v", status, tpResp)
	}
	taskTK2, _, _ := a.State.GetTask("task-tk2")
	if taskTK2 == nil || !taskTK2.TakenOver {
		t.Fatalf("touchpoint takeover must mark affected tasks taken over: %+v", taskTK2)
	}
	if _, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/takeover/release", ownerTok, map[string]any{"scope": "touchpoint", "target": "tp-x"}); status != 200 {
		t.Fatalf("touchpoint takeover release failed: %d", status)
	}

	esResp, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/estop", ownerTok, map[string]any{"scope": "dept", "target": "it-ops", "reason": "dept drill"})
	if status != 200 || esResp["active"] != true {
		t.Fatalf("dept estop engage failed: %d %v", status, esResp)
	}
	if blocked, _ := a.Gov.EstopBlockingDept("it-ops"); !blocked {
		t.Fatalf("dept estop blocking must be active")
	}
	if _, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/estop/release", ownerTok, map[string]any{"scope": "dept", "target": "it-ops"}); status != 200 {
		t.Fatalf("dept estop release failed: %d", status)
	}
	if blocked, _ := a.Gov.EstopBlockingDept("it-ops"); blocked {
		t.Fatalf("dept estop blocking must clear after release")
	}

	sitAlice, _ := restCall(t, base, nil, http.MethodGet, "/hub/v1/situation", aliceTok, nil)
	sitA := asMap(asMap(sitAlice["situation"])["src/ent-s2"])
	if sitA["trimmed"] != true || sitA["detail_secret"] != nil {
		t.Fatalf("situation S2 item must be summarized for S1 ceiling: %v", sitA)
	}
	sitOwner, _ := restCall(t, base, nil, http.MethodGet, "/hub/v1/situation", ownerTok, nil)
	sitO := asMap(asMap(sitOwner["situation"])["src/ent-s2"])
	if sitO["trimmed"] == true || sitO["source"] != "src" || sitO["entity_id"] != "ent-s2" {
		t.Fatalf("situation S2 item should be full for S3 owner: %v", sitO)
	}
	taskS2Alice, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/tasks/task-s2", aliceTok, nil)
	if status != 200 || taskS2Alice["trimmed"] != true {
		t.Fatalf("S2 task view for S1 alice must be trimmed: %d %v", status, taskS2Alice)
	}
	rawAliceTask, _ := json.Marshal(taskS2Alice)
	if strings.Contains(string(rawAliceTask), "TOP_SECRET_PARAM") || strings.Contains(string(rawAliceTask), "man-s2") {
		t.Fatalf("trimmed S2 task leaked forbidden fields: %s", string(rawAliceTask))
	}
	taskS2Owner, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/tasks/task-s2", ownerTok, nil)
	if status != 200 || taskS2Owner["trimmed"] == true || taskS2Owner["manifest"] == nil {
		t.Fatalf("S3 owner must see full S2 task: %d %v", status, taskS2Owner)
	}

	rawAudit, _ := json.Marshal(auditResp)
	if strings.Contains(string(rawAudit), "PRIVATE KEY") || strings.Contains(string(rawAudit), "admin-token") {
		t.Fatalf("audit API leaked secrets")
	}
}

func asInt(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case int64:
		return int(t)
	}
	return 0
}
