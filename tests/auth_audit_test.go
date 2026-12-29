package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"agentos/core/governance"
	"agentos/core/hub"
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
