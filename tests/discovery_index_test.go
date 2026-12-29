package tests

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentos/northbound/adapters/a2a"
	"agentos/northbound/adapters/console"
	"agentos/northbound/adapters/onboarding"
)

func TestR13DiscoveryIndexPublicAndLinksReachable(t *testing.T) {
	_, hubSrv, stub, tlsCfg, base := newTestHubServer(t, nil)
	seedStubTokens(stub)
	hubSrv.SetOnboarding(onboarding.Handler(filepath.Join("..", "docs", "onboarding")))
	hubSrv.SetConsole(console.Handler(filepath.Join("..", "web", "console")))
	hubSrv.SetA2A(a2a.New(hubSrv))

	status, headers, raw := fetchOnboardingRaw(t, base, tlsCfg, http.MethodGet, "/", "")
	if status != 200 {
		t.Fatalf("GET / status=%d", status)
	}
	if !strings.HasPrefix(headers.Get("Content-Type"), "application/json") {
		t.Fatalf("GET / content-type=%q", headers.Get("Content-Type"))
	}
	var index map[string]any
	if err := json.Unmarshal(raw, &index); err != nil {
		t.Fatalf("GET / invalid json: %v", err)
	}
	if index["name"] != "天枢 · Dubhe Hub" || index["protocol"] != "hub.v1" {
		t.Fatalf("discovery identity unexpected: %v", index)
	}
	links, _ := index["links"].(map[string]any)
	want := map[string]string{
		"agent_card":      "/.well-known/agent-card.json",
		"onboarding_md":   "/hub/v1/docs/hub-onboarding.md",
		"onboarding_json": "/hub/v1/docs/hub-onboarding.json",
		"console":         "/console/",
		"healthz":         "/hub/v1/healthz",
		"a2a":             "/hub/v1/a2a",
	}
	if len(links) != len(want) {
		t.Fatalf("discovery links count=%d", len(links))
	}
	for name, url := range want {
		entry, _ := links[name].(map[string]any)
		if entry == nil {
			t.Fatalf("discovery link %q missing", name)
		}
		if entry["url"] != url {
			t.Fatalf("discovery link %q url=%v want %s", name, entry["url"], url)
		}
		if strings.TrimSpace(strAny(entry["description"])) == "" || strAny(entry["method"]) == "" || strAny(entry["auth"]) == "" {
			t.Fatalf("discovery link %q incomplete: %v", name, entry)
		}
	}

	for _, name := range []string{"agent_card", "onboarding_md", "onboarding_json", "console", "healthz"} {
		entry := links[name].(map[string]any)
		st, hdr, body := fetchOnboardingRaw(t, base, tlsCfg, http.MethodGet, strAny(entry["url"]), "")
		if st != 200 {
			t.Fatalf("discovery link %s (%s) status=%d", name, strAny(entry["url"]), st)
		}
		if name == "console" {
			html := string(body)
			for _, needle := range []string{`href="/hub/v1/docs/hub-onboarding.md"`, `href="/.well-known/agent-card.json"`} {
				if !strings.Contains(html, needle) {
					t.Fatalf("console index missing %s", needle)
				}
			}
			link := hdr.Get("Link")
			if !strings.Contains(link, "</hub/v1/docs/hub-onboarding.md>") || !strings.Contains(link, `rel="describedby"`) {
				t.Fatalf("console Link header unexpected: %q", link)
			}
		}
	}

	resp, st := a2aRPC(t, base, tlsCfg, "alice-token", "disc-rpc-1", "message/send", map[string]any{
		"message": map[string]any{
			"role": "user", "messageId": "msg-disc-1",
			"parts": []map[string]any{{"kind": "text", "text": "检查主机状态"}},
		},
		"metadata": map[string]any{"idempotency_key": "disc-a2a-001"},
	})
	if st != 200 || resp["result"] == nil {
		t.Fatalf("a2a message/send via discovery link failed: status=%d resp=%v", st, resp)
	}
	result, _ := resp["result"].(map[string]any)
	if result == nil || result["kind"] != "task" {
		t.Fatalf("a2a result unexpected: %v", resp)
	}
	if _, st := a2aRPC(t, base, tlsCfg, "", "disc-rpc-2", "message/send", map[string]any{
		"message": map[string]any{"role": "user", "parts": []map[string]any{{"kind": "text", "text": "x"}}},
	}); st != 401 {
		t.Fatalf("a2a without token must be 401, got %d", st)
	}
	if _, st := restCall(t, base, tlsCfg, http.MethodPost, "/", "", nil); st != http.StatusNotFound {
		t.Fatalf("POST / must stay 404, got %d", st)
	}

	_, _, _, plainTLS, plainBase := newTestHubServer(t, nil)
	if body, st := restCall(t, plainBase, plainTLS, http.MethodGet, "/", "", nil); st != 200 || body["links"] == nil {
		t.Fatalf("GET / must work without console/onboarding/a2a adapters: %d %v", st, body)
	}
}

func TestR13ManualExamplesAndRootAliases(t *testing.T) {
	mdRaw, err := os.ReadFile(filepath.Join("..", "docs", "onboarding", "hub-onboarding.md"))
	if err != nil {
		t.Fatal(err)
	}
	md := string(mdRaw)
	for _, needle := range []string{
		"## 12. 最小可复制示例",
		`"type": "client.hello"`,
		`"client_type": "a2a"`,
		"`client_type` 合法枚举：`web`、`desktop`、`im`、`cli`、`ide`、`a2a`、`other`",
		`"idempotency_key": "intent-diag-001"`,
		`"task_hint"`,
		`"status": "succeeded"`,
		"`status` 枚举：`received`、`planning`、`running`、`waiting_approval`、`waiting_input`、`waiting_budget`、`canceling`、`succeeded`、`failed`、`canceled`、`rejected`",
		"`steps[].status` 枚举：`pending`、`waiting_approval`、`dispatched`、`acked`、`succeeded`、`failed`、`timed_out`、`unknown`、`reconciling`",
		`"method": "message/send"`,
		"## 13. 根级兼容别名（G2）",
		"等价于 `/hub/v1/*` 的兼容别名",
		"`/tasks`", "`/tasks/{id}`", "`/events`", "`/situation`", "`/registry`", "`/registry/{touchpoint_id}`",
		"`/audit`", "`/audit/records`", "`/audit/chain`", "`/approvals`", "`/receipts`", "`/memories`",
		"| GET | `/` |",
	} {
		if !strings.Contains(md, needle) {
			t.Fatalf("manual markdown missing %q", needle)
		}
	}

	jsonRaw, err := os.ReadFile(filepath.Join("..", "docs", "onboarding", "hub-onboarding.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(jsonRaw, &doc); err != nil {
		t.Fatalf("manual json invalid: %v", err)
	}
	ex, _ := doc["examples"].(map[string]any)
	for _, key := range []string{"client_hello", "intent_submit", "task_response", "a2a_message_send"} {
		item, _ := ex[key].(map[string]any)
		if item == nil || item["body"] == nil || strAny(item["note"]) == "" || strAny(item["title"]) == "" {
			t.Fatalf("manual json example %q incomplete: %v", key, item)
		}
	}
	hello, _ := ex["client_hello"].(map[string]any)
	helloBody, _ := hello["body"].(map[string]any)
	helloPayload, _ := helloBody["payload"].(map[string]any)
	if helloBody["v"] != "hub.v1" || helloBody["type"] != "client.hello" || helloPayload["client_type"] != "a2a" {
		t.Fatalf("client.hello example unexpected: %v", helloBody)
	}
	intent, _ := ex["intent_submit"].(map[string]any)
	intentBody, _ := intent["body"].(map[string]any)
	if strAny(intentBody["text"]) == "" || intentBody["idempotency_key"] != "intent-diag-001" || intentBody["task_hint"] == nil {
		t.Fatalf("intent example unexpected: %v", intentBody)
	}
	taskEx, _ := ex["task_response"].(map[string]any)
	taskBody, _ := taskEx["body"].(map[string]any)
	if taskBody["status"] != "succeeded" || strAny(taskBody["task_id"]) == "" {
		t.Fatalf("task response example unexpected: %v", taskBody)
	}
	a2aEx, _ := ex["a2a_message_send"].(map[string]any)
	a2aBody, _ := a2aEx["body"].(map[string]any)
	if a2aBody["jsonrpc"] != "2.0" || a2aBody["method"] != "message/send" {
		t.Fatalf("a2a example unexpected: %v", a2aBody)
	}
	aliases := strAny(doc["root_aliases"])
	for _, needle := range []string{"等价于 `/hub/v1/*` 的兼容别名", "/audit/records", "/audit/chain", "/memories", "/registry/{touchpoint_id}"} {
		if !strings.Contains(aliases, needle) {
			t.Fatalf("root_aliases missing %q: %s", needle, aliases)
		}
	}
	disc, _ := doc["discovery"].(map[string]any)
	discLinks, _ := disc["links"].([]any)
	if len(discLinks) != 6 {
		t.Fatalf("discovery links in json manual = %d, want 6", len(discLinks))
	}
	eps, _ := doc["rest_endpoints"].([]any)
	foundRoot := false
	for _, raw := range eps {
		m, _ := raw.(map[string]any)
		if m != nil && m["method"] == "GET" && m["path"] == "/" {
			foundRoot = true
			break
		}
	}
	if !foundRoot {
		t.Fatal("manual rest_endpoints missing GET /")
	}
}
