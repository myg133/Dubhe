package touchpoint

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestMCPCallToolWithMeta(t *testing.T) {
	var got map[string]any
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
		got = req.Params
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
	meta, ok := got["_meta"].(map[string]any)
	if !ok {
		t.Fatalf("meta missing from MCP request: %v", got)
	}
	agentos, _ := meta["agentos"].(map[string]any)
	if agentos["command_ref"] != "cmd-1" || agentos["approval_ref"] != "apr-1" {
		t.Fatalf("meta refs unexpected: %v", meta)
	}
	if _, err := client.CallTool(context.Background(), "demo.read", map[string]any{"a": 1}); err != nil {
		t.Fatal(err)
	}
	if _, exists := got["_meta"]; exists {
		t.Fatalf("legacy CallTool must not send _meta: %v", got)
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
