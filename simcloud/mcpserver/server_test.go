package mcpserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"agentos/simcloud"
)

var simInstanceIDPattern = regexp.MustCompile(`^simcloud-i-[0-9a-f]{4}$`)

func newTestServer(t *testing.T, statePath string) (*httptest.Server, *simcloud.Cloud) {
	t.Helper()
	cloud, err := simcloud.New(statePath)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(cloud).Handler())
	t.Cleanup(srv.Close)
	return srv, cloud
}

func postRPC(t *testing.T, base, method string, params any) map[string]any {
	t.Helper()
	body := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
	if params != nil {
		body["params"] = params
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(base+"/mcp", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode rpc response %s: %v", data, err)
	}
	return out
}

func callTool(t *testing.T, base, name string, args map[string]any) (map[string]any, bool, string) {
	t.Helper()
	out := postRPC(t, base, "tools/call", map[string]any{"name": name, "arguments": args})
	if errObj, ok := out["error"].(map[string]any); ok {
		msg, _ := errObj["message"].(string)
		return nil, true, msg
	}
	result, _ := out["result"].(map[string]any)
	isError, _ := result["isError"].(bool)
	text := ""
	if content, _ := result["content"].([]any); len(content) > 0 {
		if item, _ := content[0].(map[string]any); item != nil {
			text, _ = item["text"].(string)
		}
	}
	if isError {
		return nil, true, text
	}
	structured, _ := result["structuredContent"].(map[string]any)
	return structured, false, text
}

func toolByName(t *testing.T, tools []any, name string) map[string]any {
	t.Helper()
	for _, item := range tools {
		m, _ := item.(map[string]any)
		if m != nil && m["name"] == name {
			return m
		}
	}
	t.Fatalf("tool %s missing", name)
	return nil
}

func TestDiscoverAndToolsSchemaAnnotations(t *testing.T) {
	srv, _ := newTestServer(t, "")
	health, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(health.Body)
	health.Body.Close()
	if health.StatusCode != http.StatusOK || !strings.Contains(string(raw), ServerName) {
		t.Fatalf("healthz unexpected: %d %s", health.StatusCode, raw)
	}
	discover := postRPC(t, srv.URL, "server/discover", nil)
	result, _ := discover["result"].(map[string]any)
	info, _ := result["serverInfo"].(map[string]any)
	if info == nil || info["name"] != ServerName || result["protocolVersion"] != ProtocolVersion {
		t.Fatalf("discover unexpected: %v", discover)
	}
	listed := postRPC(t, srv.URL, "tools/list", nil)
	result, _ = listed["result"].(map[string]any)
	tools, _ := result["tools"].([]any)
	if len(tools) != 3 {
		t.Fatalf("expected 3 tools, got %d: %v", len(tools), tools)
	}
	create := toolByName(t, tools, "simcloud.instance_create")
	schema, _ := create["inputSchema"].(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	for _, field := range []string{"cpu", "memory_gb", "purpose", "environment"} {
		if props[field] == nil {
			t.Fatalf("create schema missing %s: %v", field, schema)
		}
	}
	if req, _ := schema["required"].([]any); len(req) != 4 {
		t.Fatalf("create required fields unexpected: %v", schema["required"])
	}
	ann, _ := create["annotations"].(map[string]any)
	if ann["readOnlyHint"] != false || ann["destructiveHint"] != false || ann["idempotentHint"] != true {
		t.Fatalf("create annotations unexpected: %v", ann)
	}
	for _, name := range []string{"simcloud.instance_create", "simcloud.instance_list", "simcloud.instance_terminate"} {
		tool := toolByName(t, tools, name)
		desc, _ := tool["description"].(string)
		if desc == "" {
			t.Fatalf("tool %s missing description", name)
		}
	}
	list := toolByName(t, tools, "simcloud.instance_list")
	listAnn, _ := list["annotations"].(map[string]any)
	if listAnn["readOnlyHint"] != true || listAnn["destructiveHint"] != false {
		t.Fatalf("list annotations unexpected: %v", listAnn)
	}
	term := toolByName(t, tools, "simcloud.instance_terminate")
	termAnn, _ := term["annotations"].(map[string]any)
	if termAnn["readOnlyHint"] != false || termAnn["destructiveHint"] != true {
		t.Fatalf("terminate annotations unexpected: %v", termAnn)
	}
	termSchema, _ := term["inputSchema"].(map[string]any)
	termProps, _ := termSchema["properties"].(map[string]any)
	confirm, _ := termProps["confirm"].(map[string]any)
	if confirm == nil || confirm["type"] != "boolean" || confirm["const"] != true {
		t.Fatalf("terminate confirm schema unexpected: %v", termSchema)
	}
	if req, _ := termSchema["required"].([]any); len(req) != 2 {
		t.Fatalf("terminate required fields unexpected: %v", termSchema["required"])
	}
}

func TestToolLifecycleEvidenceAndStrongConfirmation(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "simcloud-state.json")
	srv, _ := newTestServer(t, statePath)
	created, isErr, text := callTool(t, srv.URL, "simcloud.instance_create", map[string]any{
		"cpu": 2, "memory_gb": 4, "purpose": "api staging", "environment": "prod", "actor": "alice",
	})
	if isErr {
		t.Fatalf("create failed: %s", text)
	}
	inst, _ := created["instance"].(map[string]any)
	id, _ := inst["id"].(string)
	if !simInstanceIDPattern.MatchString(id) || inst["status"] != simcloud.StatusRunning || inst["environment"] != "prod" || created["simulated"] != true || created["backend"] != simcloud.BackendStateFile {
		t.Fatalf("create result unexpected: %v", created)
	}
	evidence, _ := created["evidence"].(map[string]any)
	if evidence["operation"] != "instance.create" || evidence["instance_id"] != id || evidence["simulated"] != true || evidence["status"] != simcloud.StatusRunning {
		t.Fatalf("create evidence unexpected: %v", created["evidence"])
	}
	spec, _ := evidence["spec"].(map[string]any)
	if spec["cpu"] != float64(2) || spec["memory_gb"] != float64(4) || spec["purpose"] != "api staging" || spec["environment"] != "prod" {
		t.Fatalf("create evidence spec unexpected: %v", spec)
	}
	listed, isErr, text := callTool(t, srv.URL, "simcloud.instance_list", map[string]any{})
	if isErr || listed["count"] != float64(1) || listed["simulated"] != true {
		t.Fatalf("list unexpected: %v err=%s", listed, text)
	}
	second, isErr, _ := callTool(t, srv.URL, "simcloud.instance_create", map[string]any{
		"cpu": 1, "memory_gb": 1, "purpose": "batch", "environment": "dev",
	})
	if isErr {
		t.Fatal("second create failed")
	}
	secondID, _ := second["instance"].(map[string]any)["id"].(string)
	_, isErr, text = callTool(t, srv.URL, "simcloud.instance_terminate", map[string]any{"instance_id": id})
	if !isErr || !strings.Contains(text, "strong_confirmation_required") {
		t.Fatalf("missing confirm must be rejected: isErr=%v text=%q", isErr, text)
	}
	_, isErr, text = callTool(t, srv.URL, "simcloud.instance_terminate", map[string]any{"instance_id": id, "confirm": false})
	if !isErr || !strings.Contains(text, "strong_confirmation_required") {
		t.Fatalf("confirm=false must be rejected: isErr=%v text=%q", isErr, text)
	}
	_, isErr, text = callTool(t, srv.URL, "simcloud.instance_terminate", map[string]any{"instance_id": id, "confirm": "true"})
	if !isErr || !strings.Contains(text, "strong_confirmation_required") {
		t.Fatalf("string confirm must be rejected: isErr=%v text=%q", isErr, text)
	}
	still, _, _ := callTool(t, srv.URL, "simcloud.instance_list", map[string]any{"status": "running"})
	if still["count"] != float64(2) {
		t.Fatalf("rejected termination must not change state: %v", still)
	}
	terminated, isErr, text := callTool(t, srv.URL, "simcloud.instance_terminate", map[string]any{
		"instance_id": id, "confirm": true, "reason": "cleanup drill", "actor": "bob",
	})
	if isErr {
		t.Fatalf("terminate failed: %s", text)
	}
	tInst, _ := terminated["instance"].(map[string]any)
	tEv, _ := terminated["evidence"].(map[string]any)
	if terminated["terminated"] != true || tInst["status"] != simcloud.StatusTerminated || tInst["terminated_by"] != "bob" || tInst["terminate_reason"] != "cleanup drill" {
		t.Fatalf("terminate result unexpected: %v", terminated)
	}
	if tEv["status_before"] != simcloud.StatusRunning || tEv["status_after"] != simcloud.StatusTerminated || tEv["confirmed"] != true || tEv["operation"] != "instance.terminate" {
		t.Fatalf("terminate evidence unexpected: %v", tEv)
	}
	if tEv["terminated_at_ms"] == float64(0) {
		t.Fatalf("terminate evidence timestamp missing: %v", tEv)
	}
	running, _, _ := callTool(t, srv.URL, "simcloud.instance_list", map[string]any{"status": "running"})
	if running["count"] != float64(1) {
		t.Fatalf("running filter unexpected: %v", running)
	}
	if list, _ := running["instances"].([]any); len(list) != 1 || list[0].(map[string]any)["id"] != secondID {
		t.Fatalf("running filter instance unexpected: %v", running)
	}
	done, _, _ := callTool(t, srv.URL, "simcloud.instance_list", map[string]any{"status": "terminated"})
	if done["count"] != float64(1) {
		t.Fatalf("terminated filter unexpected: %v", done)
	}
	_, isErr, text = callTool(t, srv.URL, "simcloud.instance_terminate", map[string]any{"instance_id": id, "confirm": true})
	if !isErr || !strings.Contains(text, "already terminated") {
		t.Fatalf("second terminate should fail: isErr=%v text=%q", isErr, text)
	}
}

func TestToolRejectsInvalidArgumentsAndUnknownTool(t *testing.T) {
	srv, _ := newTestServer(t, "")
	_, isErr, _ := callTool(t, srv.URL, "simcloud.instance_create", map[string]any{"cpu": 2})
	if !isErr {
		t.Fatal("missing create fields must fail")
	}
	_, isErr, _ = callTool(t, srv.URL, "simcloud.instance_create", map[string]any{"cpu": 1.5, "memory_gb": 2, "purpose": "x", "environment": "dev"})
	if !isErr {
		t.Fatal("fractional cpu must fail")
	}
	_, isErr, _ = callTool(t, srv.URL, "simcloud.instance_create", map[string]any{"cpu": 2, "memory_gb": 2, "purpose": "x", "environment": "qa"})
	if !isErr {
		t.Fatal("invalid environment must fail")
	}
	_, isErr, text := callTool(t, srv.URL, "simcloud.instance_list", map[string]any{"status": "paused"})
	if !isErr || !strings.Contains(text, "invalid status") {
		t.Fatalf("invalid status filter must fail: isErr=%v text=%q", isErr, text)
	}
	_, isErr, _ = callTool(t, srv.URL, "simcloud.instance_terminate", map[string]any{"confirm": true})
	if !isErr {
		t.Fatal("missing instance_id must fail")
	}
	_, isErr, text = callTool(t, srv.URL, "simcloud.no_such_tool", map[string]any{})
	if !isErr || !strings.Contains(text, "unknown tool") {
		t.Fatalf("unknown tool should fail: isErr=%v text=%q", isErr, text)
	}
	unknownMethod := postRPC(t, srv.URL, "tools/missing", nil)
	if errObj, _ := unknownMethod["error"].(map[string]any); errObj == nil || errObj["code"] != float64(-32601) {
		t.Fatalf("unknown method unexpected: %v", unknownMethod)
	}
}
