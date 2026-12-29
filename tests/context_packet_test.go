package tests

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"agentos/core/config"
	"agentos/core/inference"
)

func TestR16PromptPacketOmitsToolSchemaDigest(t *testing.T) {
	var mu sync.Mutex
	var rawBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		mu.Lock()
		rawBody = raw
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "req-r16-trim")
		_, _ = w.Write([]byte(`{"id":"r16-trim","choices":[{"message":{"content":"{\"summary\":\"ok\",\"steps\":[{\"tool_name\":\"svc.read_item\",\"params\":{\"id\":\"T-1\"},\"reason\":\"read\",\"expected_impact\":\"none\"}]}"}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer srv.Close()
	t.Setenv("R16_TRIM_BASE", srv.URL+"/v6")
	t.Setenv("R16_TRIM_KEY", "fake-r16-key")
	t.Setenv("R16_TRIM_MODEL", "model-r16")
	provider := inference.NewAnspire(config.AnspireConf{
		BaseURLEnv: "R16_TRIM_BASE", APIKeyEnv: "R16_TRIM_KEY", ModelEnv: "R16_TRIM_MODEL",
		TimeoutMs: 2000, MaxSensitivity: "S1", MaxRetryAfterMs: 2000,
	})
	req := &inference.Request{
		TaskID: "task-r16-trim", RunID: "run-1", TriggerID: "trg-r16",
		DeptID: "it-ops", Requester: "alice", IntentSummary: "handle alert",
		TraceID: "r1600000000000000000000000000001", ModelTier: "tier-a", ModelProfile: "anspire:model-r16",
		MaxSensitivity: "S1", Budget: config.BudgetConfig{MaxToolCalls: 3, MaxTokens: 512, MaxCostUsd: 0.01},
		Event: map[string]any{"payload": map[string]any{"id": "T-1"}},
		Skill: &inference.SkillContext{
			TouchpointID: "tp-1", SkillID: "skill-1", Version: "1.0.0", Digest: "sha256:skilldigest",
			SkillRef: "tp-1/skill-1@1.0.0#sha256:skilldigest", Content: "# Skill\nread item", BoundTools: []string{"svc.read_item"},
		},
		Tools: []inference.ToolContext{{Name: "svc.read_item", Description: "read item", SideEffect: "READ_ONLY", Sensitivity: "S1", RequiredPermissions: []string{"svc.read"}, Idempotent: true, Rollback: "none"}},
	}
	dec, err := provider.Decide(context.Background(), req)
	if err != nil || dec == nil || len(dec.Steps) != 1 {
		t.Fatalf("decide failed: dec=%+v err=%v", dec, err)
	}
	mu.Lock()
	body := append([]byte(nil), rawBody...)
	mu.Unlock()
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	messages, _ := payload["messages"].([]any)
	if len(messages) != 2 {
		t.Fatalf("messages=%d", len(messages))
	}
	userContent, _ := messages[1].(map[string]any)["content"].(string)
	var packet map[string]any
	if err := json.Unmarshal([]byte(userContent), &packet); err != nil {
		t.Fatal(err)
	}
	if _, ok := packet["content_guard"]; !ok {
		t.Fatalf("content_guard key must stay in packet")
	}
	tools, _ := packet["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools=%d", len(tools))
	}
	tool := tools[0].(map[string]any)
	if _, has := tool["SchemaDigest"]; has {
		t.Fatalf("SchemaDigest must not be sent to model: %v", tool)
	}
	if tool["Name"] != "svc.read_item" || tool["Description"] == "" || tool["SideEffect"] != "READ_ONLY" {
		t.Fatalf("tool fields changed unexpectedly: %v", tool)
	}
}
