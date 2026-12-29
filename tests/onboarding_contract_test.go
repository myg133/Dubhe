package tests

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/hub"
	"agentos/northbound/adapters/onboarding"
)

func fetchOnboardingRaw(t *testing.T, base string, tlsCfg *tls.Config, method, path, token string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, base+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, raw
}

func TestR13AgentCardDocsURLAndExistingFields(t *testing.T) {
	docsDir := filepath.Join("..", "docs", "onboarding")
	_, hubSrv, _, tlsCfg, base := newTestHubServer(t, nil)
	hubSrv.SetOnboarding(onboarding.Handler(docsDir))

	card, status := restCall(t, base, tlsCfg, http.MethodGet, "/.well-known/agent-card.json", "", nil)
	if status != 200 {
		t.Fatalf("agent card status %d", status)
	}
	wantDocs := base + "/hub/v1/docs/hub-onboarding.md"
	if card["docs_url"] != wantDocs {
		t.Fatalf("docs_url = %v, want %s", card["docs_url"], wantDocs)
	}
	if card["name"] != "天枢 · Dubhe Hub" || card["url"] != base+"/hub/v1/a2a" || card["version"] != "hub.v1" || card["protocolVersion"] != "0.3.0" {
		t.Fatalf("existing agent card identity fields changed: %v", card)
	}
	caps, _ := card["capabilities"].(map[string]any)
	if caps == nil || caps["streaming"] != true || caps["pushNotifications"] != false || caps["stateTransitionHistory"] != false {
		t.Fatalf("existing agent card capabilities changed: %v", card["capabilities"])
	}
	eps, _ := card["endpoints"].(map[string]any)
	if eps == nil || eps["websocket"] != "/hub/v1/ws" || eps["rest"] != "/hub/v1" || eps["a2a"] != "/hub/v1/a2a" {
		t.Fatalf("existing agent card endpoints changed: %v", card["endpoints"])
	}
	auth, _ := card["authentication"].(map[string]any)
	if auth == nil || auth["idp_token"] != "OAuth2/OIDC access token" {
		t.Fatalf("existing agent card authentication changed: %v", card["authentication"])
	}
	for _, key := range []string{"description", "provider", "defaultInputModes", "defaultOutputModes", "skills"} {
		if _, ok := card[key]; !ok {
			t.Fatalf("existing agent card field %s missing", key)
		}
	}

	status, headers, body := fetchOnboardingRaw(t, base, tlsCfg, http.MethodGet, "/hub/v1/docs/hub-onboarding.md", "")
	if status != 200 {
		t.Fatalf("markdown docs status %d body=%s", status, string(body[:minInt(len(body), 200)]))
	}
	if !strings.HasPrefix(headers.Get("Content-Type"), "text/markdown") {
		t.Fatalf("markdown content-type %q", headers.Get("Content-Type"))
	}
	md := string(body)
	for _, needle := range []string{
		"星门接入手册", "hub.v1", "OIDC / OAuth 2.1", "go run ./scripts/idp-mint",
		"client.hello", "intent.submit", "task.progress", "task.terminal", "approval.decision", "approval.request",
		"subscription.set", "subscription.pull", "server.welcome", "error",
		"/hub/v1/intents", "/hub/v1/tasks/{id}", "/hub/v1/approvals/{id}/decision", "/hub/v1/approvals/batch",
		"/hub/v1/oob/approval/{id}", "/hub/v1/capabilities", "/hub/v1/events", "/hub/v1/docs/hub-onboarding.json",
		"ERR_CN_AUTH_INVALID", "ERR_CN_RATE_LIMITED", "ERR_CN_MEMORY_NOT_FOUND", "ERR_CN_CALLBACK_REJECTED",
		"3.11 回调推送（R-21，可选）", "security.callback_push.enabled=true", "X-Dubhe-Signature", "X-Dubhe-Delivery-Id",
		"/hub/v1/callbacks", "pushNotificationConfig", "callback_id=<callback_id>",
		"after_seq", "Last-Event-ID", "不可代签审批", "公开安全红线",
	} {
		if !strings.Contains(md, needle) {
			t.Fatalf("markdown missing required content %q", needle)
		}
	}
	for _, forbidden := range []string{
		"idp.key", "core.key", "admin.token", "secrets/", "PRIVATE KEY", "192.168.", "127.0.0.1", "localhost",
		"core/hub", "northbound/", "shared/", "web/console", "docs/design", "AGENTOS_ANSPIRE",
	} {
		if strings.Contains(md, forbidden) {
			t.Fatalf("markdown leaked forbidden content %q", forbidden)
		}
	}
	if len(body) < 10000 {
		t.Fatalf("markdown suspiciously short: %d bytes", len(body))
	}

	status, headers, body = fetchOnboardingRaw(t, base, tlsCfg, http.MethodGet, "/hub/v1/docs/hub-onboarding.json", "")
	if status != 200 {
		t.Fatalf("json docs status %d", status)
	}
	if !strings.HasPrefix(headers.Get("Content-Type"), "application/json") {
		t.Fatalf("json content-type %q", headers.Get("Content-Type"))
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("json docs invalid: %v", err)
	}
	if doc["schema"] != "agentos.hub.onboarding.v1" || doc["protocol"] != "hub.v1" {
		t.Fatalf("json docs identity unexpected: %v %v", doc["schema"], doc["protocol"])
	}
	authDoc, _ := doc["authentication"].(map[string]any)
	if authDoc == nil {
		t.Fatalf("json docs missing authentication")
	}
	prod, _ := authDoc["production"].(map[string]any)
	if prod == nil || prod["rest"] != "Authorization: Bearer <IdP access token>" {
		t.Fatalf("json docs production auth unexpected: %v", prod)
	}
	mint, _ := authDoc["development_local_mint"].(map[string]any)
	if mint == nil || !strings.Contains(strAny(mint["command"]), "go run ./scripts/idp-mint") {
		t.Fatalf("json docs dev mint unexpected: %v", mint)
	}
	params, _ := mint["parameters"].([]any)
	if len(params) < 8 {
		t.Fatalf("json docs mint parameters too few: %d", len(params))
	}
	msgs, _ := doc["message_types"].(map[string]any)
	clientMsgs, _ := msgs["client_to_hub"].([]any)
	serverMsgs, _ := msgs["hub_to_client"].([]any)
	if len(clientMsgs) < 11 || len(serverMsgs) < 15 {
		t.Fatalf("json docs message types incomplete: %d %d", len(clientMsgs), len(serverMsgs))
	}
	for _, typ := range []string{"client.hello", "intent.submit", "approval.decision", "subscription.set", "subscription.pull", "approval.request", "task.progress", "task.terminal", "error"} {
		found := false
		for _, raw := range append(clientMsgs, serverMsgs...) {
			m, _ := raw.(map[string]any)
			if m != nil && m["type"] == typ {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("json docs missing message type %q", typ)
		}
	}
	endpoints, _ := doc["rest_endpoints"].([]any)
	if len(endpoints) < 35 {
		t.Fatalf("json docs endpoints too few: %d", len(endpoints))
	}
	epSeen := map[string]bool{}
	for _, raw := range endpoints {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		epSeen[strAny(m["method"])+" "+strAny(m["path"])] = true
	}
	for _, key := range []string{
		"GET /hub/v1/docs/hub-onboarding.md", "GET /hub/v1/docs/hub-onboarding.json",
		"GET /hub/v1/oob/approval/{id}", "POST /hub/v1/oob/approval/{id}",
		"POST /hub/v1/intents", "GET /hub/v1/capabilities", "GET /hub/v1/events", "POST /hub/v1/approvals/batch",
		"GET /.well-known/agent-card.json", "GET /hub/v1/healthz",
		"GET /hub/v1/callbacks", "DELETE /hub/v1/callbacks/{id}", "GET /hub/v1/notifications",
	} {
		if !epSeen[key] {
			t.Fatalf("json docs endpoint missing %q", key)
		}
	}
	errs, _ := doc["errors"].([]any)
	if len(errs) != 25 {
		t.Fatalf("json docs errors count %d, want 25", len(errs))
	}
	errCodes := map[string]bool{}
	for _, raw := range errs {
		m, _ := raw.(map[string]any)
		if m != nil {
			errCodes[strAny(m["code"])] = true
		}
	}
	for _, code := range []string{"ERR_CN_CALLBACK_REJECTED", "ERR_CN_RATE_LIMITED", "ERR_CN_NOT_FOUND"} {
		if !errCodes[code] {
			t.Fatalf("json docs errors missing %q", code)
		}
	}
	for _, key := range []string{"event_resume", "capabilities_catalog", "limits_and_notes", "security_boundary", "public_redlines", "envelope", "a2a", "approval_binding", "state_mapping", "capability_negotiation", "callback_push"} {
		if _, ok := doc[key]; !ok {
			t.Fatalf("json docs missing section %q", key)
		}
	}
	cbPush, _ := doc["callback_push"].(map[string]any)
	if cbPush == nil || cbPush["switch"] != "security.callback_push.enabled=true" || cbPush["enabled_by_default"] != false {
		t.Fatalf("json docs callback_push switch unexpected: %v", cbPush)
	}
	cbDelivery, _ := cbPush["delivery"].(map[string]any)
	cbDefaults, _ := cbDelivery["defaults"].(map[string]any)
	if cbDefaults == nil || cbDefaults["challenge_ttl_ms"] != float64(60000) || cbDefaults["max_attempts"] != float64(8) || cbDefaults["max_in_flight"] != float64(1) || cbDefaults["max_queue_depth"] != float64(512) || cbDefaults["timestamp_window_ms"] != float64(300000) {
		t.Fatalf("json docs callback_push defaults unexpected: %v", cbDefaults)
	}
	cbExample, _ := cbPush["example"].(map[string]any)
	cbObj, _ := cbExample["callback"].(map[string]any)
	if cbObj == nil || !strings.HasPrefix(strAny(cbObj["url"]), "https://") {
		t.Fatalf("json docs callback_push example unexpected: %v", cbExample)
	}
	cbA2A, _ := cbPush["a2a"].(map[string]any)
	if cbA2A == nil || len(asAnyList(cbA2A["methods"])) != 4 {
		t.Fatalf("json docs callback_push a2a methods unexpected: %v", cbA2A)
	}
	boundary, _ := doc["security_boundary"].([]any)
	joined := ""
	for _, b := range boundary {
		joined += strAny(b)
	}
	if !strings.Contains(joined, "不可代签审批") {
		t.Fatalf("json docs security boundary missing cannot-sign statement: %s", joined)
	}

	status, _, _ = fetchOnboardingRaw(t, base, tlsCfg, http.MethodGet, "/hub/v1/docs/not-listed.md", "")
	if status != http.StatusNotFound {
		t.Fatalf("non-whitelisted docs path status %d", status)
	}
	status, _, _ = fetchOnboardingRaw(t, base, tlsCfg, http.MethodPost, "/hub/v1/docs/hub-onboarding.md", "")
	if status != http.StatusMethodNotAllowed {
		t.Fatalf("POST docs status %d", status)
	}

	_, _, _, plainTLS, plainBase := newTestHubServer(t, nil)
	bodyMap, status := restCall(t, plainBase, plainTLS, http.MethodGet, "/hub/v1/docs/hub-onboarding.md", "", nil)
	if status != http.StatusNotFound || bodyMap["code"] != hub.CodeNotFound {
		t.Fatalf("disabled onboarding unexpected: %d %v", status, bodyMap)
	}
}

func strAny(v any) string {
	s, _ := v.(string)
	return s
}

func asAnyList(v any) []any {
	l, _ := v.([]any)
	return l
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestR13OnboardingFilesLFNoBOM(t *testing.T) {
	for _, name := range []string{"hub-onboarding.md", "hub-onboarding.json"} {
		raw, err := os.ReadFile(filepath.Join("..", "docs", "onboarding", name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(string(raw), "\ufeff") {
			t.Fatalf("%s has BOM", name)
		}
		if strings.Contains(string(raw), "\r") {
			t.Fatalf("%s contains CR", name)
		}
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
