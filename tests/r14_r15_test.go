package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
)

type r15TokenBackend struct {
	*hub.Service
	mu     sync.Mutex
	tokens map[string]hub.Identity
}

func (b *r15TokenBackend) AuthenticateToken(raw string) (hub.Identity, *hub.HubError) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ident, ok := b.tokens[raw]
	if !ok {
		return hub.Identity{}, hub.NewError(hub.CodeAuthInvalid, "invalid idp token")
	}
	return ident, nil
}

type r14Response struct {
	status int
	header http.Header
	body   map[string]any
}

func r14HTTPCall(t *testing.T, method, url, token string, body any) r14Response {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return r14Response{status: resp.StatusCode, header: resp.Header, body: out}
}

func r14AuthDetail(t *testing.T, rec audit.Record) map[string]any {
	t.Helper()
	detail := map[string]any{}
	if err := json.Unmarshal([]byte(rec.Detail), &detail); err != nil {
		t.Fatalf("auth detail is not structured JSON: %q err=%v", rec.Detail, err)
	}
	if len(detail) != 6 {
		t.Fatalf("auth detail must contain exactly six structured fields, got %v", detail)
	}
	for _, key := range []string{"principal", "dept_id", "method", "path", "code", "correlation_id"} {
		if _, ok := detail[key]; !ok {
			t.Fatalf("auth detail missing field %q: %v", key, detail)
		}
	}
	for _, forbidden := range []string{"lacks", "cannot approve", "invalid approval ticket", "invalid idp token"} {
		if strings.Contains(rec.Detail, forbidden) {
			t.Fatalf("auth detail leaked free-form error text %q: %s", forbidden, rec.Detail)
		}
	}
	return detail
}

type r14ExpectedDenial struct {
	correlationID string
	principal     string
	deptID        string
	method        string
	path          string
	code          string
}

func startR14App(t *testing.T) (*app.App, string, func(name, subject, dept string, roles, scope []string, maxSens string) string) {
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
	cfg.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-local-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: idpKeyPath, LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local"},
	}
	cfg.Approvers = config.ApproversConfig{Allowed: []string{"user/it-ops"}, Roles: []string{"approver"}, CredentialTTLMs: 300000, ApprovalTTLMs: 300000}
	a, err := app.New(cfg, app.Options{TemporalDisabled: true, ControlDisabled: true})
	if err != nil {
		t.Fatalf("start core for r14: %v", err)
	}
	t.Cleanup(a.Stop)
	mint := func(name, subject, dept string, roles, scope []string, maxSens string) string {
		tok, serr := signer.Sign(identity.Claims{
			Issuer: "agentos-local-idp", Subject: subject, Audience: []string{"agentos"},
			ExpiresAt: time.Now().Add(20 * time.Minute).Unix(),
			DeptID:    dept, Roles: roles, Scope: scope, MaxSensitivity: maxSens,
			JTI:      "jti-r14-" + name,
			ActChain: []string{subject, "agentos-core"},
		})
		if serr != nil {
			t.Fatal(serr)
		}
		return tok
	}
	return a, "http://" + a.NorthboundAddr(), mint
}

func r14WSDial(t *testing.T, base string) *northbound.WSConn {
	t.Helper()
	wsURL := strings.Replace(base, "http://", "ws://", 1) + "/hub/v1/ws"
	conn, _, err := northbound.DialWS(context.Background(), wsURL, nil, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func r14WSExchange(t *testing.T, conn *northbound.WSConn, env map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteText(raw); err != nil {
		t.Fatalf("ws write: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	in, err := conn.ReadText()
	if err != nil {
		t.Fatalf("ws read: %v", err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(in, &out); err != nil {
		t.Fatalf("ws decode: %v", err)
	}
	return out
}

func TestR14AuthDeniedAuditChain(t *testing.T) {
	a, base, mint := startR14App(t)
	aliceTok := mint("alice", "alice", "it-ops", []string{"requester"}, []string{"osops.read"}, "S1")
	auditorTok := mint("auditor", "auditor", "it-ops", []string{"platform_ops"}, []string{"*"}, "S3")
	approval, err := a.Gov.CreateApproval("task-r14-approval", "run-1", "step-1", "cabin1-vm", "alice", "it-ops", "northbound-v1", "trace-r14-approval", &governance.ApprovalRequirement{
		ToolName: "osops.restart_unit", ArgsDigest: "sha256:r14args", IdempotencyKey: "idem-r14-approval",
		SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "r14 approval", Rollback: "restart unit",
	})
	if err != nil {
		t.Fatalf("create approval: %v", err)
	}
	before, err := a.Audit.List(0)
	if err != nil {
		t.Fatal(err)
	}
	expected := []r14ExpectedDenial{}
	checkDenied := func(resp r14Response, wantStatus int, code, principal, dept, method, path string) {
		t.Helper()
		if resp.status != wantStatus {
			t.Fatalf("%s %s status=%d want %d body=%v", method, path, resp.status, wantStatus, resp.body)
		}
		if resp.body["code"] != code {
			t.Fatalf("%s %s code=%v want %s body=%v", method, path, resp.body["code"], code, resp.body)
		}
		corr := resp.header.Get("X-Correlation-Id")
		if corr == "" || resp.header.Get("X-Trace-Id") != corr {
			t.Fatalf("%s %s correlation header unexpected: corr=%q trace=%q", method, path, corr, resp.header.Get("X-Trace-Id"))
		}
		expected = append(expected, r14ExpectedDenial{correlationID: corr, principal: principal, deptID: dept, method: method, path: path, code: code})
	}
	resp := r14HTTPCall(t, http.MethodGet, base+"/hub/v1/tasks", "", nil)
	checkDenied(resp, http.StatusUnauthorized, hub.CodeAuthInvalid, "", "", http.MethodGet, "/hub/v1/tasks")
	resp = r14HTTPCall(t, http.MethodPost, base+"/hub/v1/estop", "not-a-valid-token", map[string]any{"scope": "global"})
	checkDenied(resp, http.StatusUnauthorized, hub.CodeAuthInvalid, "", "", http.MethodPost, "/hub/v1/estop")
	resp = r14HTTPCall(t, http.MethodPost, base+"/hub/v1/approvals/"+approval.ApprovalID+"/decision", aliceTok, map[string]any{
		"approval_id": approval.ApprovalID, "args_digest": approval.ArgsDigest, "decision": "approved",
	})
	checkDenied(resp, http.StatusForbidden, hub.CodeApprovalForbidden, "alice", "it-ops", http.MethodPost, "/hub/v1/approvals/"+approval.ApprovalID+"/decision")
	resp = r14HTTPCall(t, http.MethodPost, base+"/hub/v1/oob/approval/"+approval.ApprovalID+"?ticket=invalid-r14-ticket", aliceTok, map[string]any{
		"decision": "approved", "args_digest": approval.ArgsDigest,
	})
	checkDenied(resp, http.StatusForbidden, hub.CodeApprovalForbidden, "alice", "it-ops", http.MethodPost, "/hub/v1/oob/approval/"+approval.ApprovalID)
	resp = r14HTTPCall(t, http.MethodPost, base+"/hub/v1/estop", aliceTok, map[string]any{"scope": "task", "target": "task-r14-x", "reason": "r14-test"})
	checkDenied(resp, http.StatusForbidden, hub.CodeForbidden, "alice", "it-ops", http.MethodPost, "/hub/v1/estop")
	resp = r14HTTPCall(t, http.MethodPost, base+"/hub/v1/takeover", aliceTok, map[string]any{"scope": "task", "target": "task-r14-x", "reason": "r14-test"})
	checkDenied(resp, http.StatusForbidden, hub.CodeTakeoverForbidden, "alice", "it-ops", http.MethodPost, "/hub/v1/takeover")
	resp = r14HTTPCall(t, http.MethodPost, base+"/hub/v1/unknown/resolve", aliceTok, map[string]any{
		"task_id": "task-r14-x", "run_id": "run-1", "step_id": "step-1", "resolution": "executed",
	})
	checkDenied(resp, http.StatusForbidden, hub.CodeForbidden, "alice", "it-ops", http.MethodPost, "/hub/v1/unknown/resolve")
	resp = r14HTTPCall(t, http.MethodPost, base+"/hub/v1/situation/correct", aliceTok, map[string]any{
		"kind": "entity", "key": "r14-key", "reason": "r14-test",
	})
	checkDenied(resp, http.StatusForbidden, hub.CodeForbidden, "alice", "it-ops", http.MethodPost, "/hub/v1/situation/correct")
	resp = r14HTTPCall(t, http.MethodPost, base+"/hub/v1/approvals/"+approval.ApprovalID+"/decision", aliceTok, map[string]any{
		"approval_id": approval.ApprovalID, "args_digest": "sha256:wrong", "decision": "approved",
	})
	if resp.status != http.StatusConflict || resp.body["code"] != hub.CodeApprovalArgsMismatch {
		t.Fatalf("409 conflict must stay unchanged: status=%d body=%v", resp.status, resp.body)
	}
	ws403 := r14WSDial(t, base)
	welcome := r14WSExchange(t, ws403, map[string]any{
		"v": "hub.v1", "id": "msg-r14-hello-1", "type": "client.hello", "ts_ms": time.Now().UnixMilli(), "trace_id": "trace-r14-ws-hello",
		"payload": map[string]any{"client_id": "r14-ws", "client_type": "cli", "idp_token": aliceTok},
	})
	if welcome["type"] != "server.welcome" {
		t.Fatalf("ws welcome unexpected: %v", welcome)
	}
	wsErr := r14WSExchange(t, ws403, map[string]any{
		"v": "hub.v1", "id": "msg-r14-estop-1", "type": "estop.engage", "ts_ms": time.Now().UnixMilli(), "trace_id": "trace-r14-ws-estop",
		"payload": map[string]any{"scope": "task", "target": "task-r14-ws", "reason": "r14-ws"},
	})
	wsPayload, _ := wsErr["payload"].(map[string]any)
	if wsErr["type"] != "error" || wsPayload["code"] != hub.CodeForbidden || wsPayload["http_status"] != float64(http.StatusForbidden) || wsPayload["correlation_id"] != "trace-r14-ws-estop" {
		t.Fatalf("ws 403 error envelope unexpected: %v", wsErr)
	}
	expected = append(expected, r14ExpectedDenial{correlationID: "trace-r14-ws-estop", principal: "alice", deptID: "it-ops", method: northbound.TypeEstopEngage, path: "/hub/v1/ws", code: hub.CodeForbidden})
	ws401 := r14WSDial(t, base)
	wsBad := r14WSExchange(t, ws401, map[string]any{
		"v": "hub.v1", "id": "msg-r14-hello-2", "type": "client.hello", "ts_ms": time.Now().UnixMilli(), "trace_id": "trace-r14-ws-bad",
		"payload": map[string]any{"client_id": "r14-ws-bad", "client_type": "cli", "idp_token": "bogus-token"},
	})
	badPayload, _ := wsBad["payload"].(map[string]any)
	if wsBad["type"] != "error" || badPayload["code"] != hub.CodeAuthInvalid || badPayload["http_status"] != float64(http.StatusUnauthorized) || badPayload["correlation_id"] != "trace-r14-ws-bad" {
		t.Fatalf("ws 401 error envelope unexpected: %v", wsBad)
	}
	expected = append(expected, r14ExpectedDenial{correlationID: "trace-r14-ws-bad", principal: "", deptID: "", method: northbound.TypeClientHello, path: "/hub/v1/ws", code: hub.CodeAuthInvalid})
	all, err := a.Audit.List(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) <= len(before) {
		t.Fatalf("no audit records appended: before=%d after=%d", len(before), len(all))
	}
	authByCorr := map[string]audit.Record{}
	for _, rec := range all[len(before):] {
		if rec.EventType != audit.TypeAuth {
			continue
		}
		if rec.Decision != "denied" {
			t.Fatalf("auth record decision=%q want denied", rec.Decision)
		}
		detail := r14AuthDetail(t, rec)
		corr, _ := detail["correlation_id"].(string)
		if _, dup := authByCorr[corr]; dup {
			t.Fatalf("duplicate auth audit for correlation_id %q", corr)
		}
		authByCorr[corr] = rec
		if rec.TraceID != corr {
			t.Fatalf("audit trace_id=%q want correlation_id %q", rec.TraceID, corr)
		}
	}
	if len(authByCorr) != len(expected) {
		t.Fatalf("auth audit count=%d want %d", len(authByCorr), len(expected))
	}
	aliceJTI := "jti-r14-alice"
	for _, want := range expected {
		rec, ok := authByCorr[want.correlationID]
		if !ok {
			t.Fatalf("missing auth audit for correlation_id %q (%s %s)", want.correlationID, want.method, want.path)
		}
		detail := r14AuthDetail(t, rec)
		if detail["principal"] != want.principal || detail["dept_id"] != want.deptID || detail["method"] != want.method || detail["path"] != want.path || detail["code"] != want.code {
			t.Fatalf("auth detail mismatch: got=%v want=%+v", detail, want)
		}
		if want.principal != "" {
			if rec.RequesterID != want.principal || rec.DeptID != want.deptID || rec.TokenID != aliceJTI {
				t.Fatalf("auth record identity fields mismatch: %+v", rec)
			}
			if rec.Principal == nil || rec.Principal.UserID != want.principal || rec.Principal.AgentID != "northbound" {
				t.Fatalf("auth record principal mismatch: %+v", rec.Principal)
			}
		} else if rec.RequesterID != "" || rec.DeptID != "" || rec.Principal == nil || rec.Principal.AgentID != "northbound" {
			t.Fatalf("unauthenticated auth record unexpected: %+v", rec)
		}
	}
	verify, err := a.Audit.Verify()
	if err != nil || !verify.Valid || verify.Count != len(all) {
		t.Fatalf("audit chain invalid after denials: %+v err=%v", verify, err)
	}
	auditRes := r14HTTPCall(t, http.MethodGet, base+"/hub/v1/audit?limit=200", auditorTok, nil)
	if auditRes.status != http.StatusOK {
		t.Fatalf("audit query status=%d body=%v", auditRes.status, auditRes.body)
	}
	chain, _ := auditRes.body["chain"].(map[string]any)
	if chain["valid"] != true || int(chain["count"].(float64)) != verify.Count {
		t.Fatalf("audit query chain unexpected: %v", chain)
	}
	records, _ := auditRes.body["records"].([]any)
	foundAuth := 0
	for _, raw := range records {
		m, _ := raw.(map[string]any)
		if m != nil && m["event_type"] == "auth" && m["decision"] == "denied" {
			foundAuth++
		}
	}
	if foundAuth != len(expected) {
		t.Fatalf("audit API visible auth records=%d want %d", foundAuth, len(expected))
	}
}

func TestR14AuditFailureUsesExistingOutbox(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "r14-outbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	au := audit.New(st)
	svc := hub.NewService(hub.Deps{Cfg: cfg, Audit: au})
	au.SetFailHook(func(audit.Record) error { return errors.New("injected audit failure") })
	ident := hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, JTI: "jti-r14-outbox", ActChain: []string{"alice", "agentos-core"}}
	svc.RecordAuthDenied(ident, hub.AuthDeniedRecord{
		Principal: "alice", DeptID: "it-ops", Method: http.MethodPost, Path: "/hub/v1/estop", Code: hub.CodeForbidden, CorrelationID: "trace-r14-outbox",
	})
	if au.PendingOutbox() != 1 {
		t.Fatalf("audit failure must enqueue outbox, pending=%d", au.PendingOutbox())
	}
	au.SetFailHook(nil)
	if n, err := au.FlushOutbox(); err != nil || n != 1 {
		t.Fatalf("flush outbox: n=%d err=%v", n, err)
	}
	verify, err := au.Verify()
	if err != nil || !verify.Valid || verify.Count != 1 {
		t.Fatalf("outbox flushed chain unexpected: %+v err=%v", verify, err)
	}
	recs, err := au.List(0)
	if err != nil || len(recs) != 1 || recs[0].EventType != audit.TypeAuth || recs[0].Decision != "denied" {
		t.Fatalf("outbox flushed record unexpected: %+v err=%v", recs, err)
	}
}

func TestR15TaskInputRESTSemantics(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "r15-input.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	state := orchestration.NewStateStore(st)
	au := audit.New(st)
	type signal struct {
		taskID string
		text   string
		actor  string
	}
	var mu sync.Mutex
	var signals []signal
	signalFn := func(ctx context.Context, taskID, text, actor string) error {
		mu.Lock()
		signals = append(signals, signal{taskID: taskID, text: text, actor: actor})
		mu.Unlock()
		_, uerr := state.UpdateTask(taskID, func(ts *orchestration.TaskState) error {
			if ts.Status == orchestration.TaskWaitingInput {
				ts.Status = orchestration.TaskPlanning
				ts.WaitingPrompt = ""
			}
			return nil
		})
		return uerr
	}
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	reg := registry.New()
	gov := governance.New(cfg, kp, st, au, reg)
	svc := hub.NewService(hub.Deps{Cfg: cfg, Gov: gov, State: state, Audit: au, Store: st, Reg: reg, SignalInput: signalFn})
	task := &orchestration.TaskState{
		TaskID: "task-r15-wait", RunID: "run-1", WorkflowID: "wf-r15-wait", Status: orchestration.TaskWaitingInput,
		DeptID: "it-ops", Requester: "alice", MaxSensitivity: "S1", WaitingPrompt: "请确认操作范围", Steps: []*orchestration.StepState{},
	}
	if err := state.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	backend := &r15TokenBackend{Service: svc, tokens: map[string]hub.Identity{
		"alice-token": {Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1", JTI: "jti-r15-alice"},
		"bob-token":   {Subject: "bob", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1", JTI: "jti-r15-bob"},
		"ops-token":   {Subject: "ops", DeptID: "platform", Roles: []string{"platform_ops"}, MaxSensitivity: "S3", JTI: "jti-r15-ops"},
	}}
	srv := northbound.NewServer(northbound.Options{Backend: backend, MaxMessageBytes: 4096, PollInterval: 20 * time.Millisecond, UploadDir: t.TempDir()})
	ts := httptest.NewServer(srv)
	t.Cleanup(func() {
		ts.Close()
		srv.Stop()
	})
	base := ts.URL
	reset := func(status string) {
		t.Helper()
		if _, err := state.UpdateTask("task-r15-wait", func(ts *orchestration.TaskState) error {
			ts.Status = status
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	signalCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(signals)
	}
	lastSignal := func() signal {
		mu.Lock()
		defer mu.Unlock()
		if len(signals) == 0 {
			t.Fatalf("no signal captured")
		}
		return signals[len(signals)-1]
	}
	body, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "", map[string]any{"kind": "clarification_answer", "data": "x"})
	if status != http.StatusUnauthorized || body["code"] != hub.CodeAuthInvalid {
		t.Fatalf("missing token must be 401: status=%d body=%v", status, body)
	}
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "alice-token", map[string]any{"kind": "unknown_kind"})
	if status != http.StatusBadRequest || body["code"] != hub.CodeUnsupportedType {
		t.Fatalf("unknown kind must be 400: status=%d body=%v", status, body)
	}
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "alice-token", map[string]any{"kind": "selection"})
	if status != http.StatusOK || body["status"] != "accepted" {
		t.Fatalf("selection without data follows ws semantics: status=%d body=%v", status, body)
	}
	mu.Lock()
	signals = nil
	mu.Unlock()
	reset(orchestration.TaskWaitingInput)
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-missing/input", "alice-token", map[string]any{"kind": "clarification_answer", "data": "x"})
	if status != http.StatusNotFound || body["code"] != hub.CodeTaskNotFound {
		t.Fatalf("missing task must be 404: status=%d body=%v", status, body)
	}
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "bob-token", map[string]any{"kind": "clarification_answer", "data": "x"})
	if status != http.StatusForbidden || body["code"] != hub.CodeForbidden {
		t.Fatalf("non-requester without ops role must be 403: status=%d body=%v", status, body)
	}
	if signalCount() != 0 {
		t.Fatalf("forbidden input must not signal workflow: %v", signals)
	}
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "alice-token", map[string]any{
		"kind": "clarification_answer", "ref": "ignored-ref", "data": "请只做主机状态检查",
	})
	if status != http.StatusOK || body["ref"] != "task-r15-wait" || body["kind"] != "clarification_answer" || body["status"] != "accepted" {
		t.Fatalf("clarification_answer failed: status=%d body=%v", status, body)
	}
	sig := lastSignal()
	if sig.taskID != "task-r15-wait" || sig.text != "请只做主机状态检查" || sig.actor != "alice" {
		t.Fatalf("clarification signal unexpected: %+v", sig)
	}
	taskNow, ok, err := state.GetTask("task-r15-wait")
	gotStatus := ""
	if taskNow != nil {
		gotStatus = taskNow.Status
	}
	if err != nil || !ok || gotStatus != orchestration.TaskPlanning {
		t.Fatalf("waiting_input task not resumed after input: ok=%v status=%q err=%v", ok, gotStatus, err)
	}
	reset(orchestration.TaskWaitingInput)
	body, status = restCall(t, base, nil, http.MethodPost, "/tasks/task-r15-wait/input", "alice-token", map[string]any{
		"kind": "selection", "data": map[string]any{"text": "选项A"},
	})
	if status != http.StatusOK || body["kind"] != "selection" || body["status"] != "accepted" {
		t.Fatalf("selection via root alias failed: status=%d body=%v", status, body)
	}
	sig = lastSignal()
	if sig.text != "选项A" || sig.actor != "alice" {
		t.Fatalf("selection signal unexpected: %+v", sig)
	}
	reset(orchestration.TaskWaitingInput)
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "ops-token", map[string]any{
		"kind": "clarification_answer", "data": "ops confirms",
	})
	if status != http.StatusOK || body["status"] != "accepted" {
		t.Fatalf("ops role input failed: status=%d body=%v", status, body)
	}
	sig = lastSignal()
	if sig.actor != "ops" || sig.text != "ops confirms" {
		t.Fatalf("ops signal unexpected: %+v", sig)
	}
	beforeCount := signalCount()
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "alice-token", map[string]any{
		"kind": "upload", "data": map[string]any{"attachment_ref": "att-r15"},
	})
	if status != http.StatusOK || body["kind"] != "upload" || body["status"] != "accepted" || signalCount() != beforeCount {
		t.Fatalf("upload kind parity failed: status=%d body=%v signals=%d", status, body, signalCount())
	}
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "alice-token", map[string]any{
		"kind": "takeover_request",
	})
	if status != http.StatusForbidden || body["code"] != hub.CodeTakeoverForbidden {
		t.Fatalf("takeover_request without role must be 403: status=%d body=%v", status, body)
	}
	reset(orchestration.TaskWaitingInput)
	mu.Lock()
	signals = nil
	mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	wsClient := mustDialClient(t, base, nil, "alice-token", fullCaps())
	wsRes, herr := wsClient.SensoryInput(ctx, hub.SensoryInputRequest{Ref: "task-r15-wait", Kind: "selection", Data: map[string]any{"text": "WS-A"}})
	if herr != nil || wsRes.Status != "accepted" || wsRes.Ref != "task-r15-wait" || wsRes.Kind != "selection" {
		t.Fatalf("ws sensory.input parity failed: %+v %v", wsRes, herr)
	}
	wsSig := lastSignal()
	reset(orchestration.TaskWaitingInput)
	restBody, restStatus := restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "alice-token", map[string]any{
		"kind": "selection", "data": map[string]any{"text": "WS-A"},
	})
	if restStatus != http.StatusOK || restBody["ref"] != wsRes.Ref || restBody["kind"] != wsRes.Kind || restBody["status"] != wsRes.Status {
		t.Fatalf("REST and WS sensory.input results differ: rest=%v status=%d ws=%+v", restBody, restStatus, wsRes)
	}
	restSig := lastSignal()
	if restSig.text != wsSig.text || restSig.actor != wsSig.actor || restSig.taskID != wsSig.taskID {
		t.Fatalf("REST and WS signal differ: rest=%+v ws=%+v", restSig, wsSig)
	}
	_, wsErr := wsClient.SensoryInput(ctx, hub.SensoryInputRequest{Ref: "task-r15-wait", Kind: "unknown_kind"})
	restErrBody, restErrStatus := restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "alice-token", map[string]any{"kind": "unknown_kind"})
	if wsErr == nil || wsErr.Code != hub.CodeUnsupportedType || restErrStatus != http.StatusBadRequest || restErrBody["code"] != wsErr.Code {
		t.Fatalf("REST and WS invalid kind differ: ws=%v rest=%d %v", wsErr, restErrStatus, restErrBody)
	}
	verify, err := au.Verify()
	if err != nil || !verify.Valid {
		t.Fatalf("audit chain invalid after task input: %+v err=%v", verify, err)
	}
	recs, err := au.List(0)
	if err != nil {
		t.Fatal(err)
	}
	foundSensory := false
	for _, rec := range recs {
		if rec.TaskID == "task-r15-wait" && rec.Decision == "sensory_input" {
			foundSensory = true
		}
	}
	if !foundSensory {
		t.Fatalf("sensory_input audit record missing")
	}
}

func TestR14R15OnboardingDocs(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "docs", "onboarding", "hub-onboarding.md"))
	if err != nil {
		t.Fatal(err)
	}
	md := string(raw)
	for _, needle := range []string{
		"| POST | `/hub/v1/tasks/{id}/input` |",
		"waiting_input",
		"`kind` 合法枚举：`clarification_answer`、`selection`、`upload`、`takeover_request`",
		`"kind": "clarification_answer"`,
		"鉴权拒绝审计",
		"event_type=auth",
		"GET /hub/v1/audit",
	} {
		if !strings.Contains(md, needle) {
			t.Fatalf("onboarding markdown missing %q", needle)
		}
	}
	jsonRaw, err := os.ReadFile(filepath.Join("..", "docs", "onboarding", "hub-onboarding.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(jsonRaw, &doc); err != nil {
		t.Fatal(err)
	}
	examples, _ := doc["examples"].(map[string]any)
	taskInput, _ := examples["task_input"].(map[string]any)
	if taskInput == nil || taskInput["body"] == nil || strAny(taskInput["note"]) == "" {
		t.Fatalf("json docs task_input example missing: %v", examples)
	}
	body, _ := taskInput["body"].(map[string]any)
	if body["kind"] != "clarification_answer" || body["data"] == nil {
		t.Fatalf("json docs task_input example body unexpected: %v", body)
	}
	eps, _ := doc["rest_endpoints"].([]any)
	found := false
	for _, raw := range eps {
		m, _ := raw.(map[string]any)
		if m != nil && m["method"] == "POST" && m["path"] == "/hub/v1/tasks/{id}/input" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("json docs rest_endpoints missing POST /hub/v1/tasks/{id}/input")
	}
	if !strings.Contains(md, "/hub/v1/tasks/{id}/input") {
		t.Fatal("markdown missing task input endpoint")
	}
}
