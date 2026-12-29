package tests

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/shared/identity"
	"agentos/shared/sign"
)

type r05Signer func(sub, dept string, roles, scope []string, maxSens, jti string) string

func r05ConfigAndSigner(t *testing.T, mutate func(*config.Config)) (*config.Config, r05Signer) {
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
	cfg.Approvers = config.ApproversConfig{Allowed: []string{"bob"}, Roles: []string{"approver"}, CredentialTTLMs: 60000, ApprovalTTLMs: 120000}
	cfg.Approval = config.ApprovalConfig{Mode: "precheck"}
	cfg.Approvals = config.ApprovalsConfig{}
	if mutate != nil {
		mutate(cfg)
	}
	cfg.ApplyDefaults()
	return cfg, signToken
}

func r05StartApp(t *testing.T, mutate func(*config.Config)) (*app.App, string, r05Signer) {
	t.Helper()
	cfg, signToken := r05ConfigAndSigner(t, mutate)
	a, err := app.New(cfg, app.Options{TemporalDisabled: true, ControlDisabled: true})
	if err != nil {
		t.Fatalf("start r05 app: %v", err)
	}
	t.Cleanup(a.Stop)
	return a, "http://" + a.NorthboundAddr(), signToken
}

func r05Approval(t *testing.T, a *app.App, requester, dept, tp, tool, digest, se, risk string, required int, summary string) string {
	t.Helper()
	rec, err := a.Gov.CreateApproval("task-"+digest, "run-1", "step-1", tp, requester, dept, "northbound-v1", "trace-r05", &governance.ApprovalRequirement{
		ToolName: tool, ArgsDigest: digest, IdempotencyKey: "idem-" + digest,
		SideEffect: se, RequiredApprovals: required, Risk: risk, Summary: summary, Rollback: "revert",
	})
	if err != nil {
		t.Fatal(err)
	}
	return rec.ApprovalID
}

func r05Ident(t *testing.T, a *app.App, token string) hub.Identity {
	t.Helper()
	ident, herr := a.Hub.AuthenticateToken(token)
	if herr != nil {
		t.Fatalf("authenticate token: %v", herr)
	}
	return ident
}

func TestR05BatchApprovalPartialSuccess(t *testing.T) {
	a, base, sign := r05StartApp(t, nil)
	bobTok := sign("bob", "it-ops", []string{"approver"}, []string{"svc.read", "svc.write"}, "S2", "jti-bob-r05")
	erinTok := sign("erin", "it-ops", []string{"approver"}, []string{"svc.read", "svc.write"}, "S2", "jti-erin-r05")
	daveTok := sign("dave", "it-ops", []string{"viewer"}, []string{"svc.read"}, "S1", "jti-dave-r05")
	apr1 := r05Approval(t, a, "alice", "it-ops", "tp-x", "svc.write", "sha256:batch-1", "REVERSIBLE_WRITE", "reversible_write", 1, "batch secret password=fixpass")
	apr2 := r05Approval(t, a, "alice", "it-ops", "tp-x", "svc.write", "sha256:batch-2", "REVERSIBLE_WRITE", "reversible_write", 1, "second")
	apr3 := r05Approval(t, a, "alice", "it-ops", "tp-x", "payments.delete", "sha256:batch-3", "IRREVERSIBLE_WRITE", "irreversible_write", 2, "irreversible")
	apr4 := r05Approval(t, a, "alice", "it-ops", "tp-x", "svc.write", "sha256:batch-4", "REVERSIBLE_WRITE", "reversible_write", 1, "fourth")
	aprSelf := r05Approval(t, a, "bob", "it-ops", "tp-x", "svc.write", "sha256:batch-self", "REVERSIBLE_WRITE", "reversible_write", 1, "self")
	aprDenied := r05Approval(t, a, "alice", "it-ops", "tp-x", "svc.write", "sha256:batch-denied", "REVERSIBLE_WRITE", "reversible_write", 1, "denied")

	batch1 := map[string]any{"items": []map[string]any{
		{"approval_id": apr1, "args_digest": "sha256:batch-1", "decision": "approved", "comment": "ok", "idempotency_key": "k1"},
		{"approval_id": apr2, "args_digest": "sha256:wrong", "decision": "approved", "comment": "ok", "idempotency_key": "k2"},
		{"approval_id": apr3, "args_digest": "sha256:batch-3", "decision": "approved", "comment": "first", "idempotency_key": "k3"},
		{"approval_id": apr4, "args_digest": "sha256:batch-4", "decision": "rejected", "comment": "   ", "idempotency_key": "k4"},
		{"approval_id": apr4, "args_digest": "sha256:batch-4", "decision": "approved", "comment": "looks good", "idempotency_key": "k5"},
		{"approval_id": aprSelf, "args_digest": "sha256:batch-self", "decision": "approved", "comment": "self", "idempotency_key": "k6"},
		{"approval_id": "apr-missing-r05", "args_digest": "sha256:x", "decision": "approved", "comment": "x", "idempotency_key": "k7"},
	}}
	resp, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/batch", bobTok, batch1)
	if status != 200 {
		t.Fatalf("batch status=%d body=%v", status, resp)
	}
	if asStr(resp["total"]) != "7" || asStr(resp["succeeded"]) != "3" || asStr(resp["failed"]) != "4" {
		t.Fatalf("batch totals unexpected: %v", resp)
	}
	results := asList(resp["results"])
	if len(results) != 7 {
		t.Fatalf("results len=%d", len(results))
	}
	item0 := asMap(results[0])
	if item0["ok"] != true || asStr(asMap(item0["result"])["status"]) != "approved" || asMap(item0["result"])["final"] != true {
		t.Fatalf("item0 unexpected: %v", item0)
	}
	item1 := asMap(results[1])
	if item1["ok"] != false || asStr(asMap(item1["error"])["code"]) != hub.CodeApprovalArgsMismatch || asStr(asMap(item1["error"])["correlation_id"]) == "" {
		t.Fatalf("item1 unexpected: %v", item1)
	}
	item2 := asMap(results[2])
	if item2["ok"] != true || asStr(asMap(item2["result"])["status"]) != "pending" || asMap(item2["result"])["final"] != false || asStr(asMap(item2["result"])["required_approvals"]) != "2" || len(asList(asMap(item2["result"])["approvers"])) != 1 {
		t.Fatalf("item2 unexpected: %v", item2)
	}
	item3 := asMap(results[3])
	if item3["ok"] != false || asStr(asMap(item3["error"])["code"]) != hub.CodeApprovalReasonNeeded {
		t.Fatalf("item3 unexpected: %v", item3)
	}
	item4 := asMap(results[4])
	if item4["ok"] != true || asStr(asMap(item4["result"])["status"]) != "approved" || asMap(item4["result"])["final"] != true {
		t.Fatalf("item4 unexpected: %v", item4)
	}
	item5 := asMap(results[5])
	if item5["ok"] != false || asStr(asMap(item5["error"])["code"]) != hub.CodeApprovalForbidden {
		t.Fatalf("item5 unexpected: %v", item5)
	}
	item6 := asMap(results[6])
	if item6["ok"] != false || asStr(asMap(item6["error"])["code"]) != hub.CodeNotFound {
		t.Fatalf("item6 unexpected: %v", item6)
	}
	risk := asMap(resp["risk_summary"])
	if asStr(risk["total"]) != "7" || asStr(risk["succeeded"]) != "3" || asStr(risk["failed"]) != "4" || asStr(risk["approved_final"]) != "2" || asStr(risk["rejected"]) != "0" || asStr(risk["partial_approved"]) != "1" || asStr(risk["irreversible"]) != "1" {
		t.Fatalf("risk summary unexpected: %v", risk)
	}
	bySE := asMap(risk["by_side_effect"])
	if asStr(bySE["REVERSIBLE_WRITE"]) != "5" || asStr(bySE["IRREVERSIBLE_WRITE"]) != "1" || asStr(bySE["unknown"]) != "1" {
		t.Fatalf("by_side_effect unexpected: %v", bySE)
	}
	byRisk := asMap(risk["by_risk"])
	if asStr(byRisk["reversible_write"]) != "5" || asStr(byRisk["irreversible_write"]) != "1" || asStr(byRisk["unknown"]) != "1" {
		t.Fatalf("by_risk unexpected: %v", byRisk)
	}
	if rec, _, _ := a.Gov.GetApproval(apr2); rec.Status != governance.ApprovalPending || len(rec.Approvers) != 0 {
		t.Fatalf("apr2 must stay pending after digest mismatch: %+v", rec)
	}
	if rec, _, _ := a.Gov.GetApproval(aprSelf); rec.Status != governance.ApprovalPending || len(rec.Approvers) != 0 {
		t.Fatalf("self approval item must not change record: %+v", rec)
	}
	if rec, _, _ := a.Gov.GetApproval(apr3); rec.Status != governance.ApprovalPending || len(rec.Approvers) != 1 || rec.Approvers[0] != "bob" {
		t.Fatalf("apr3 partial record unexpected: %+v", rec)
	}
	if rec, _, _ := a.Gov.GetApproval(apr4); rec.Status != governance.ApprovalApproved || len(rec.Approvers) != 1 {
		t.Fatalf("apr4 must be approved: %+v", rec)
	}
	again, s2 := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/batch", bobTok, map[string]any{"items": []map[string]any{
		{"approval_id": apr3, "args_digest": "sha256:batch-3", "decision": "approved", "comment": "again", "idempotency_key": "k8"},
	}})
	if s2 != 200 || asStr(again["failed"]) != "1" {
		t.Fatalf("repeat approver batch unexpected: %d %v", s2, again)
	}
	if code := asStr(asMap(asMap(asList(again["results"])[0])["error"])["code"]); code != hub.CodeApprovalForbidden {
		t.Fatalf("duplicate approver code=%s want %s", code, hub.CodeApprovalForbidden)
	}
	final3, s3 := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/batch", erinTok, map[string]any{"items": []map[string]any{
		{"approval_id": apr3, "args_digest": "sha256:batch-3", "decision": "approved", "comment": "second approver", "idempotency_key": "k9"},
	}})
	if s3 != 200 || asStr(final3["succeeded"]) != "1" {
		t.Fatalf("second distinct approver batch failed: %d %v", s3, final3)
	}
	r3 := asMap(asList(final3["results"])[0])
	if r3["ok"] != true || asStr(asMap(r3["result"])["status"]) != "approved" || asModeBool(asMap(r3["result"])["final"]) != true || len(asList(asMap(r3["result"])["approvers"])) != 2 {
		t.Fatalf("irreversible final unexpected: %v", r3)
	}
	rec3, _, _ := a.Gov.GetApproval(apr3)
	if rec3.Status != governance.ApprovalApproved || len(rec3.Approvers) != 2 || rec3.Approvers[0] == rec3.Approvers[1] {
		t.Fatalf("irreversible dual distinct approvers broken: %+v", rec3)
	}
	denied, s4 := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/batch", daveTok, map[string]any{"items": []map[string]any{
		{"approval_id": aprDenied, "args_digest": "sha256:batch-denied", "decision": "approved", "comment": "not approver", "idempotency_key": "k10"},
	}})
	if s4 != 200 || asStr(denied["failed"]) != "1" {
		t.Fatalf("non-approver batch unexpected: %d %v", s4, denied)
	}
	if code := asStr(asMap(asMap(asList(denied["results"])[0])["error"])["code"]); code != hub.CodeApprovalForbidden {
		t.Fatalf("non-approver item code=%s", code)
	}
	if rec, _, _ := a.Gov.GetApproval(aprDenied); rec.Status != governance.ApprovalPending || len(rec.Approvers) != 0 {
		t.Fatalf("denied approval must stay pending: %+v", rec)
	}
	single, s5 := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+aprDenied+"/decision", bobTok, map[string]any{
		"args_digest": "sha256:batch-denied", "decision": "approved", "comment": "single endpoint still works", "idempotency_key": "k11",
	})
	if s5 != 200 || asStr(single["status"]) != "approved" || single["final"] != true {
		t.Fatalf("single endpoint regression: %d %v", s5, single)
	}
	empty, s6 := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/batch", bobTok, map[string]any{"items": []map[string]any{}})
	if s6 != 400 || asStr(empty["code"]) != hub.CodeUnsupportedType {
		t.Fatalf("empty batch unexpected: %d %v", s6, empty)
	}
	badJSON, s7 := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/batch", bobTok, []byte("{bad-json"))
	if s7 != 400 || asStr(badJSON["code"]) != hub.CodeUnsupportedType {
		t.Fatalf("invalid batch json unexpected: %d %v", s7, badJSON)
	}
	unauth, s8 := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/batch", "", batch1)
	if s8 != 401 || asStr(unauth["code"]) != hub.CodeAuthInvalid {
		t.Fatalf("unauthenticated batch unexpected: %d %v", s8, unauth)
	}
	recs, _ := a.Audit.List(1000)
	deniedAudits := 0
	submittedAudits := 0
	for _, r := range recs {
		if r.EventType == audit.TypeApproval && r.Decision == "batch_denied" {
			deniedAudits++
		}
		if r.EventType == audit.TypeApproval && r.Decision == "batch_submitted" {
			submittedAudits++
		}
		if strings.Contains(r.Detail, "fixpass") {
			t.Fatalf("audit detail leaked raw summary: %s", r.Detail)
		}
	}
	if deniedAudits != 6 || submittedAudits != 4 {
		t.Fatalf("batch audit counts denied=%d submitted=%d", deniedAudits, submittedAudits)
	}
	if rec := findAudit(recs, func(r audit.Record) bool {
		return r.EventType == audit.TypeApproval && r.Decision == "approved" && r.ApprovalTicketID == apr1
	}); rec == nil || rec.TokenID != "jti-bob-r05" {
		t.Fatalf("approved item audit missing jti: %+v", rec)
	}
}

func asModeBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func TestR05BatchApprovalDeniedPerItemIsolation(t *testing.T) {
	a, base, sign := r05StartApp(t, nil)
	bobTok := sign("bob", "it-ops", []string{"approver"}, []string{"svc.read", "svc.write"}, "S2", "jti-bob-iso")
	aprA := r05Approval(t, a, "alice", "it-ops", "tp-x", "svc.write", "sha256:iso-a", "REVERSIBLE_WRITE", "reversible_write", 1, "a")
	aprB := r05Approval(t, a, "bob", "it-ops", "tp-x", "svc.write", "sha256:iso-b", "REVERSIBLE_WRITE", "reversible_write", 1, "b")
	aprC := r05Approval(t, a, "alice", "it-ops", "tp-x", "svc.write", "sha256:iso-c", "REVERSIBLE_WRITE", "reversible_write", 1, "c")
	resp, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/batch", bobTok, map[string]any{"items": []map[string]any{
		{"approval_id": aprA, "args_digest": "sha256:iso-a", "decision": "approved", "comment": "ok", "idempotency_key": "iso-1"},
		{"approval_id": aprB, "args_digest": "sha256:iso-b", "decision": "approved", "comment": "self", "idempotency_key": "iso-2"},
		{"approval_id": aprC, "args_digest": "sha256:wrong-wrap", "decision": "approved", "comment": "bad digest", "idempotency_key": "iso-3"},
		{"approval_id": aprC, "args_digest": "sha256:iso-c", "decision": "deferred", "comment": "bad decision", "idempotency_key": "iso-4"},
	}})
	if status != 200 || asStr(resp["total"]) != "4" || asStr(resp["succeeded"]) != "1" || asStr(resp["failed"]) != "3" {
		t.Fatalf("isolation batch totals unexpected: %d %v", status, resp)
	}
	results := asList(resp["results"])
	if asMap(results[1])["ok"] != false || asStr(asMap(asMap(results[1])["error"])["code"]) != hub.CodeApprovalForbidden {
		t.Fatalf("self item unexpected: %v", results[1])
	}
	if asMap(results[2])["ok"] != false || asStr(asMap(asMap(results[2])["error"])["code"]) != hub.CodeApprovalArgsMismatch {
		t.Fatalf("digest item unexpected: %v", results[2])
	}
	if asMap(results[3])["ok"] != false || asStr(asMap(asMap(results[3])["error"])["code"]) != hub.CodeUnsupportedType {
		t.Fatalf("decision item unexpected: %v", results[3])
	}
	if rec, _, _ := a.Gov.GetApproval(aprA); rec.Status != governance.ApprovalApproved {
		t.Fatalf("valid item must succeed beside denied items: %+v", rec)
	}
	if rec, _, _ := a.Gov.GetApproval(aprB); rec.Status != governance.ApprovalPending || len(rec.Approvers) != 0 {
		t.Fatalf("self item must not change state: %+v", rec)
	}
	if rec, _, _ := a.Gov.GetApproval(aprC); rec.Status != governance.ApprovalPending || len(rec.Approvers) != 0 || len(rec.Actions) != 0 {
		t.Fatalf("denied items must leave approval untouched: %+v", rec)
	}
	ok, status2 := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/batch", bobTok, map[string]any{"items": []map[string]any{
		{"approval_id": aprC, "args_digest": "sha256:iso-c", "decision": "approved", "comment": "now ok", "idempotency_key": "iso-5"},
	}})
	if status2 != 200 || asStr(ok["succeeded"]) != "1" {
		t.Fatalf("subsequent valid batch failed: %d %v", status2, ok)
	}
	if rec, _, _ := a.Gov.GetApproval(aprC); rec.Status != governance.ApprovalApproved {
		t.Fatalf("aprC must approve after prior per-item failures: %+v", rec)
	}
}
