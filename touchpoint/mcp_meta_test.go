package touchpoint

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestMCPCallToolWithMeta(t *testing.T) {
	type capturedRequest struct {
		method  string
		headers http.Header
		params  map[string]any
	}
	var got []capturedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int64          `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad", 400)
			return
		}
		got = append(got, capturedRequest{method: req.Method, headers: r.Header.Clone(), params: req.Params})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0", "id": req.ID,
			"result": map[string]any{"content": []map[string]any{{"type": "text", "text": "{}"}}, "structuredContent": map[string]any{"ok": true}},
		})
	}))
	defer srv.Close()
	client := NewMCPClient(srv.URL, 1000)
	if _, err := client.CallToolWithMeta(context.Background(), "demo.read", map[string]any{"a": 1}, map[string]any{
		"command_ref": "cmd-1", "approval_ref": "apr-1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CallTool(context.Background(), "demo.read", map[string]any{"a": 1}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(got))
	}
	for i, req := range got {
		if req.method != "tools/call" {
			t.Fatalf("request %d method=%q", i, req.method)
		}
		if !strings.Contains(req.headers.Get("Accept"), "application/json") || !strings.Contains(req.headers.Get("Accept"), "text/event-stream") {
			t.Fatalf("request %d Accept header mismatch: %q", i, req.headers.Get("Accept"))
		}
		if req.headers.Get("Content-Type") != "application/json" {
			t.Fatalf("request %d Content-Type header mismatch: %q", i, req.headers.Get("Content-Type"))
		}
		if req.headers.Get("MCP-Protocol-Version") != MCPProtocolVersion {
			t.Fatalf("request %d protocol header mismatch: %q", i, req.headers.Get("MCP-Protocol-Version"))
		}
		if req.headers.Get("Mcp-Method") != "tools/call" || req.headers.Get("Mcp-Name") != "demo.read" {
			t.Fatalf("request %d mirror headers mismatch: method=%q name=%q", i, req.headers.Get("Mcp-Method"), req.headers.Get("Mcp-Name"))
		}
		meta, ok := req.params["_meta"].(map[string]any)
		if !ok {
			t.Fatalf("request %d standard meta missing: %v", i, req.params)
		}
		if meta["io.modelcontextprotocol/protocolVersion"] != MCPProtocolVersion {
			t.Fatalf("request %d meta protocol version mismatch: %v", i, meta)
		}
		info, ok := meta["io.modelcontextprotocol/clientInfo"].(map[string]any)
		if !ok || info["name"] != mcpClientName || info["version"] != mcpClientVersion {
			t.Fatalf("request %d clientInfo mismatch: %v", i, meta)
		}
		if _, ok := meta["io.modelcontextprotocol/clientCapabilities"].(map[string]any); !ok {
			t.Fatalf("request %d clientCapabilities mismatch: %v", i, meta)
		}
	}
	firstMeta, _ := got[0].params["_meta"].(map[string]any)
	agentos, _ := firstMeta["agentos"].(map[string]any)
	if agentos["command_ref"] != "cmd-1" || agentos["approval_ref"] != "apr-1" {
		t.Fatalf("agentos meta refs unexpected: %v", firstMeta)
	}
	secondMeta, _ := got[1].params["_meta"].(map[string]any)
	if _, exists := secondMeta["agentos"]; exists {
		t.Fatalf("agentos meta must be omitted without meta: %v", secondMeta)
	}
}

func TestToolCallMeta(t *testing.T) {
	meta := toolCallMeta(&pb.Command{CommandId: "cmd-1", Approval: &pb.ApprovalCredential{ApprovalId: "apr-1"}})
	if meta["command_ref"] != "cmd-1" || meta["approval_ref"] != "apr-1" {
		t.Fatalf("toolCallMeta refs unexpected: %v", meta)
	}
	empty := toolCallMeta(&pb.Command{})
	if len(empty) != 0 {
		t.Fatalf("empty command must yield empty meta: %v", empty)
	}
	noApproval := toolCallMeta(&pb.Command{CommandId: "cmd-2"})
	if noApproval["command_ref"] != "cmd-2" {
		t.Fatalf("command ref missing: %v", noApproval)
	}
	if _, ok := noApproval["approval_ref"]; ok {
		t.Fatalf("approval_ref must be omitted without approval: %v", noApproval)
	}
}
