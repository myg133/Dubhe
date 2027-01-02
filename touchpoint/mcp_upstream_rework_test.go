package touchpoint

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestMCPUpstreamFatalClassificationIsTyped(t *testing.T) {
	if !isManifestFatalError(toolSourceError("typed config error")) {
		t.Fatal("typed tool source config error must be fatal")
	}
	if isManifestFatalError(fmt.Errorf("network error mentioning ERR-CFG-32")) {
		t.Fatal("plain error containing ERR-CFG-32 must not be fatal")
	}
	cfg := upstreamConfig(t, MCPUpstreamConfig{Name: "typed-up", URL: "http://127.0.0.1:1/ERR-CFG-32", TimeoutMs: 100})
	tp, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	err = tp.BuildManifest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") {
		t.Fatalf("URL probe must fail with URL text present: %v", err)
	}
	if isManifestFatalError(err) {
		t.Fatalf("URL containing ERR-CFG-32 must stay retryable: %v", err)
	}
	var mu sync.Mutex
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("ERR-CFG-32 TOP_SECRET_UPSTREAM_500_BODY"))
	}))
	t.Cleanup(srv.Close)
	cfg2 := upstreamConfig(t, MCPUpstreamConfig{Name: "typed-up", URL: srv.URL})
	tp2, err := New(cfg2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp2.Close() })
	err = tp2.BuildManifest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("500 probe must fail with HTTP 500: %v", err)
	}
	if strings.Contains(err.Error(), "ERR-CFG-32") || isManifestFatalError(err) {
		t.Fatalf("500 body containing ERR-CFG-32 must stay retryable: %v", err)
	}
	mu.Lock()
	n := requests
	mu.Unlock()
	if n != 1 {
		t.Fatalf("expected one probe request, got %d", n)
	}
}

func TestMCPUpstreamSecretsNotEchoed(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   []string
		fatal  bool
		secret string
	}{
		{"500_body_secret", http.StatusInternalServerError, "TOP_SECRET_UPSTREAM_500_BODY", []string{"unavailable", "HTTP 500"}, false, "TOP_SECRET_UPSTREAM_500_BODY"},
		{"500_body_with_cfg_marker", http.StatusInternalServerError, "ERR-CFG-32 TOP_SECRET_UPSTREAM_500_BODY", []string{"unavailable", "HTTP 500"}, false, "TOP_SECRET_UPSTREAM_500_BODY"},
		{"400_body_secret", http.StatusBadRequest, "TOP_SECRET_UPSTREAM_400_BODY", []string{"HTTP 400"}, true, "TOP_SECRET_UPSTREAM_400_BODY"},
		{"rpc_message_200", http.StatusOK, `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"TOP_SECRET_RPC_MESSAGE"}}`, []string{"mcp error -32000"}, true, "TOP_SECRET_RPC_MESSAGE"},
		{"rpc_message_400", http.StatusBadRequest, `{"jsonrpc":"2.0","id":1,"error":{"code":-32020,"message":"TOP_SECRET_RPC_MESSAGE"}}`, []string{"HTTP 400", "-32020"}, true, "TOP_SECRET_RPC_MESSAGE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			cfg := upstreamConfig(t, MCPUpstreamConfig{Name: "secret-up", URL: srv.URL})
			tp, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tp.Close() })
			err = tp.BuildManifest(context.Background())
			if err == nil {
				t.Fatalf("%s expected failure", tc.name)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("%s error %q missing %q", tc.name, err.Error(), want)
				}
			}
			if strings.Contains(err.Error(), tc.secret) {
				t.Fatalf("%s error leaked upstream content: %v", tc.name, err)
			}
			if gotFatal := isManifestFatalError(err); gotFatal != tc.fatal {
				t.Fatalf("%s fatal=%v want %v error=%v", tc.name, gotFatal, tc.fatal, err)
			}
		})
	}
}

func TestMCPUpstreamRedirectStatusPreserved(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://127.0.0.1:1/redirected")
		w.WriteHeader(http.StatusFound)
		_, _ = w.Write([]byte("TOP_SECRET_REDIRECT_BODY"))
	}))
	t.Cleanup(srv.Close)
	cfg := upstreamConfig(t, MCPUpstreamConfig{Name: "redirect-up", URL: srv.URL})
	tp, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	err = tp.BuildManifest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") || strings.Contains(err.Error(), "TOP_SECRET_REDIRECT_BODY") {
		t.Fatalf("redirect must preserve HTTP status without body: %v", err)
	}
	if !isManifestFatalError(err) {
		t.Fatalf("redirect status error must be fatal: %v", err)
	}
}

func TestMCPUpstreamToolResultErrorReasonSanitized(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
		secret string
	}{
		{"tool_error_secret", http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"TOP_SECRET_TOOL_ERROR_BODY"}],"isError":true}}`, "tool_error", "TOP_SECRET_TOOL_ERROR_BODY"},
		{"http_500_secret", http.StatusInternalServerError, "TOP_SECRET_UPSTREAM_500_BODY", "mcp_error: HTTP 500", "TOP_SECRET_UPSTREAM_500_BODY"},
		{"http_400_rpc_secret", http.StatusBadRequest, `{"jsonrpc":"2.0","id":1,"error":{"code":-32020,"message":"TOP_SECRET_RPC_MESSAGE"}}`, "mcp_error: HTTP 400: mcp error -32020", "TOP_SECRET_RPC_MESSAGE"},
		{"rpc_200_secret", http.StatusOK, `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"TOP_SECRET_RPC_MESSAGE"}}`, "mcp_error: mcp error -32000", "TOP_SECRET_RPC_MESSAGE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID     int64  `json:"id"`
					Method string `json:"method"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				switch req.Method {
				case "server/discover":
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": MCPProtocolVersion}})
				case "tools/list":
					_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"tools": []any{modernTool("probe.read", map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true})}}})
				default:
					body := strings.Replace(tc.body, `"id":1`, fmt.Sprintf(`"id":%d`, req.ID), 1)
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(body))
				}
			}))
			t.Cleanup(srv.Close)
			cfg := upstreamConfig(t, MCPUpstreamConfig{Name: "secret-up", URL: srv.URL})
			tp, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tp.Close() })
			if err := tp.BuildManifest(context.Background()); err != nil {
				t.Fatal(err)
			}
			coreKP, err := sign.GenerateKeyPair()
			if err != nil {
				t.Fatal(err)
			}
			tp.setCorePublicKey(coreKP.Public)
			tok := makeToken(t, coreKP, "tp-upstream", []string{"*"}, "S3", time.Minute)
			cmd := &pb.Command{
				CommandId: "cmd-secret", TaskId: "task-x", RunId: "run-1", StepId: "step-1",
				Action: "read", ToolName: "probe.read", Params: []byte(`{}`), Requester: tok,
			}
			r := tp.pepExecute(context.Background(), cmd)
			if r.Outcome != "failed" || r.Reason != tc.want {
				t.Fatalf("%s receipt reason=%q want %q", tc.name, r.Reason, tc.want)
			}
			if strings.Contains(r.Reason, tc.secret) {
				t.Fatalf("%s receipt reason leaked secret: %q", tc.name, r.Reason)
			}
		})
	}
}

func TestMCPUpstreamAnnotationValidation(t *testing.T) {
	longRollback := strings.Repeat("r", 300)
	cases := []struct {
		name string
		ann  map[string]any
		want string
	}{
		{"bad_tool_version", map[string]any{"readOnlyHint": true, "destructiveHint": false, "tool_version": "NOT_SEMVER_ANY_LENGTH_1234567890"}, "tool_version"},
		{"long_rollback", map[string]any{"readOnlyHint": true, "destructiveHint": false, "rollback": longRollback}, "rollback"},
		{"control_rollback", map[string]any{"readOnlyHint": true, "destructiveHint": false, "rollback": "line1\nline2"}, "rollback"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newModernMCPFixture(t, modernTool("demo.read", tc.ann))
			cfg := upstreamConfig(t, MCPUpstreamConfig{Name: "ann-up", URL: f.srv.URL})
			tp, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tp.Close() })
			err = tp.BuildManifest(context.Background())
			if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s expected ERR-CFG-32 %s, got %v", tc.name, tc.want, err)
			}
			if strings.Contains(err.Error(), longRollback) {
				t.Fatalf("%s error leaked annotation value", tc.name)
			}
		})
	}
	f := newModernMCPFixture(t, modernTool("demo.read", map[string]any{"readOnlyHint": true, "destructiveHint": false}))
	cfg := upstreamConfig(t, MCPUpstreamConfig{Name: "ann-up", URL: f.srv.URL})
	cfg.ToolContracts = map[string]ToolContractConfig{"demo.read": {Sensitivity: "S3", Rollback: longRollback}}
	tp2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp2.Close() })
	err = tp2.BuildManifest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), "rollback") {
		t.Fatalf("long configured rollback must be rejected with ERR-CFG-32: %v", err)
	}
}

func TestMCPUpstreamDiscoverPartialEnvelopeRejected(t *testing.T) {
	cases := []struct {
		name   string
		result any
		want   string
	}{
		{"result_type_without_supported", map[string]any{"protocolVersion": MCPProtocolVersion, "resultType": "complete"}, "missing supportedVersions"},
		{"supported_without_capabilities", map[string]any{"protocolVersion": MCPProtocolVersion, "resultType": "complete", "supportedVersions": []string{MCPProtocolVersion}}, "capabilities invalid"},
		{"fields_without_ttl", map[string]any{"protocolVersion": MCPProtocolVersion, "resultType": "complete", "supportedVersions": []string{MCPProtocolVersion}, "capabilities": map[string]any{}}, "ttlMs invalid"},
		{"missing_capabilities_with_ttl", map[string]any{"protocolVersion": MCPProtocolVersion, "resultType": "complete", "supportedVersions": []string{MCPProtocolVersion}, "ttlMs": 0, "cacheScope": "private"}, "capabilities invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID int64 `json:"id"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": tc.result})
			}))
			t.Cleanup(srv.Close)
			client := NewMCPClient(srv.URL, 1000)
			_, err := client.Discover(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s expected %q, got %v", tc.name, tc.want, err)
			}
		})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID int64 `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0", "id": req.ID,
			"result": map[string]any{"protocolVersion": MCPProtocolVersion},
		})
	}))
	t.Cleanup(srv.Close)
	client := NewMCPClient(srv.URL, 1000)
	if _, err := client.Discover(context.Background()); err != nil {
		t.Fatalf("legacy protocolVersion-only discover must stay compatible: %v", err)
	}
}

func TestMCPUpstreamReservedHeaderProviderRejected(t *testing.T) {
	for _, hdr := range []string{"Mcp-Custom", "mcp-custom", "Mcp-Method", "MCP-Protocol-Version"} {
		if _, err := parseUpstreamHeaders(fmt.Sprintf(`{%q:"x"}`, hdr)); err == nil {
			t.Fatalf("reserved header %s must be rejected by credential parser", hdr)
		}
	}
	if _, err := parseUpstreamHeaders(`{"Authorization":"Bearer ok"}`); err != nil {
		t.Fatalf("authorization header must be accepted: %v", err)
	}
	var mu sync.Mutex
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	client := NewMCPClient(srv.URL, 1000)
	client.SetHeaderProvider(func(ctx context.Context) (map[string]string, error) {
		return map[string]string{"Mcp-Custom": "x"}, nil
	})
	if _, err := client.Discover(context.Background()); err == nil || !strings.Contains(err.Error(), "invalid or reserved header") {
		t.Fatalf("client must reject reserved provider header: %v", err)
	}
	mu.Lock()
	n := requests
	mu.Unlock()
	if n != 0 {
		t.Fatalf("reserved header request must not be sent, got %d", n)
	}
	envFile := filepath.Join(t.TempDir(), "keys.env")
	if err := os.WriteFile(envFile, []byte("AGENTOS_SYS_IT_OPS__MODERN_UP__AUTH={\"Mcp-Custom\":\"x\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newModernMCPFixture(t, modernTool("demo.read", map[string]any{"readOnlyHint": true, "destructiveHint": false}))
	cfg := headersRefConfig(t, f.srv.URL, envFile)
	tp, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	err = tp.BuildManifest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), "credential invalid") {
		t.Fatalf("Mcp-Custom in headers_ref must fail closed: %v", err)
	}
}
