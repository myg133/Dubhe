package tests

import (
	"bytes"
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
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/shared/identity"
	"agentos/shared/sign"
)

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
