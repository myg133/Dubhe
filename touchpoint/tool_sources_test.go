package touchpoint

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agentos/tool"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type fakeMCPServer struct {
	tools []map[string]any
	mu    sync.Mutex
	calls []string
	srv   *httptest.Server
}

func newFakeMCPServer(t *testing.T, toolNames ...string) *fakeMCPServer {
	t.Helper()
	tools := make([]map[string]any, 0, len(toolNames))
	for _, name := range toolNames {
		tools = append(tools, map[string]any{
			"name": name, "description": "desc " + name,
			"inputSchema": map[string]any{"type": "object"},
		})
	}
	f := &fakeMCPServer{tools: tools}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMCPServer) handle(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     int64          `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var result any
	switch req.Method {
	case "server/discover":
		result = map[string]any{"protocolVersion": "2026-07-28"}
	case "tools/list":
		result = map[string]any{"tools": f.tools}
	case "tools/call":
		name, _ := req.Params["name"].(string)
		f.mu.Lock()
		f.calls = append(f.calls, name)
		f.mu.Unlock()
		result = map[string]any{"content": []map[string]any{{"type": "text", "text": "ok:" + name}}}
	default:
		result = map[string]any{}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
}

func (f *fakeMCPServer) toolCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func toolTestConfig(t *testing.T, url string) *Config {
	t.Helper()
	cfg := &Config{
		TouchpointID: "tp-tool-reg", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(),
		MCPServerURL: url, MCPServerName: "alerting-demo", MCPTimeoutMs: 1000,
		Sources:   []SourceConfig{{Source: "alerting", Kind: "none"}},
		Transport: TransportConfig{Mode: "dev_plaintext"},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config validate: %v", err)
	}
	return cfg
}

func TestBuildManifestRegistersLegacyUpstream(t *testing.T) {
	tp, _, _ := newTestTouchpoint(t)
	contracts := tp.toolContracts()
	if len(contracts) == 0 {
		t.Fatal("manifest has no tools")
	}
	for name, c := range contracts {
		if c.McpServer != "alerting-demo" || c.McpToolName != name {
			t.Fatalf("legacy contract semantics changed for %s: server=%q tool=%q", name, c.McpServer, c.McpToolName)
		}
		entry, ok := tp.registryEntry(name)
		if !ok {
			t.Fatalf("tool %s missing from registry", name)
		}
		if entry.Source.Kind != tool.SourceUpstream || entry.Source.Name != "alerting-demo" || entry.Source.MCPServer() != "alerting-demo" {
			t.Fatalf("tool %s source unexpected: %+v", name, entry.Source)
		}
		if entry.Handler == nil || entry.Description != c.Description || entry.Sensitivity != c.Sensitivity || entry.SideEffect != sideEffectLabel(c.SideEffect) {
			t.Fatalf("tool %s registry entry mismatch: %+v contract=%+v", name, entry, c)
		}
	}
}

func TestBuildManifestRejectsDuplicateToolName(t *testing.T) {
	f := newFakeMCPServer(t, "dupe.one", "dupe.one")
	cfg := toolTestConfig(t, f.srv.URL)
	tp, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	err = tp.BuildManifest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "conflict") || !strings.Contains(err.Error(), "ERR-CFG-32") {
		t.Fatalf("duplicate tool names must reject manifest with ERR-CFG-32: %v", err)
	}
	if tp.registryLoaded() {
		t.Fatal("failed manifest build must not install registry")
	}
}

func TestBuildManifestMultiUpstreamsUnionAndConflict(t *testing.T) {
	f1 := newFakeMCPServer(t, "one.read")
	f2 := newFakeMCPServer(t, "two.read")
	cfg := &Config{
		TouchpointID: "tp-multi", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(), MCPTimeoutMs: 1000,
		Sources:   []SourceConfig{{Source: "alerting", Kind: "none"}},
		Transport: TransportConfig{Mode: "dev_plaintext"},
		MCPUpstreams: []MCPUpstreamConfig{
			{Name: "up-one", URL: f1.srv.URL},
			{Name: "up-two", URL: f2.srv.URL, TimeoutMs: 1500},
		},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config validate: %v", err)
	}
	tp, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	if err := tp.BuildManifest(context.Background()); err != nil {
		t.Fatalf("multi upstream manifest: %v", err)
	}
	contracts := tp.toolContracts()
	if len(contracts) != 2 {
		t.Fatalf("multi upstream tools union size=%d want 2", len(contracts))
	}
	if contracts["one.read"].McpServer != "up-one" || contracts["two.read"].McpServer != "up-two" {
		t.Fatalf("upstream source names mismatch: %+v", contracts)
	}
	for name, wantSource := range map[string]string{"one.read": "up-one", "two.read": "up-two"} {
		entry, ok := tp.registryEntry(name)
		if !ok || entry.Source.Kind != tool.SourceUpstream || entry.Source.Name != wantSource || entry.Handler == nil {
			t.Fatalf("registry entry %s unexpected: %+v", name, entry)
		}
	}
	if _, err := tp.invokeTool(context.Background(), commandForTool("one.read"), map[string]any{}); err != nil {
		t.Fatalf("invoke one.read: %v", err)
	}
	if _, err := tp.invokeTool(context.Background(), commandForTool("two.read"), map[string]any{}); err != nil {
		t.Fatalf("invoke two.read: %v", err)
	}
	if calls := f1.toolCalls(); len(calls) != 1 || calls[0] != "one.read" {
		t.Fatalf("up-one calls unexpected: %v", calls)
	}
	if calls := f2.toolCalls(); len(calls) != 1 || calls[0] != "two.read" {
		t.Fatalf("up-two calls unexpected: %v", calls)
	}

	f3 := newFakeMCPServer(t, "one.read")
	conflictCfg := &Config{
		TouchpointID: "tp-multi-conflict", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(), MCPTimeoutMs: 1000,
		Sources:   []SourceConfig{{Source: "alerting", Kind: "none"}},
		Transport: TransportConfig{Mode: "dev_plaintext"},
		MCPUpstreams: []MCPUpstreamConfig{
			{Name: "up-one", URL: f1.srv.URL},
			{Name: "up-two", URL: f3.srv.URL},
		},
	}
	conflictCfg.ApplyDefaults()
	if err := conflictCfg.Validate(); err != nil {
		t.Fatal(err)
	}
	tp2, err := New(conflictCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp2.Close() })
	if err := tp2.BuildManifest(context.Background()); err == nil || !strings.Contains(err.Error(), "conflict") || !strings.Contains(err.Error(), "ERR-CFG-32") {
		t.Fatalf("cross upstream duplicate tool must conflict with ERR-CFG-32: %v", err)
	}
}

func TestBuildManifestIRSourceFailsClosed(t *testing.T) {
	trust := filepath.Join(t.TempDir(), "trust.json")
	if err := os.WriteFile(trust, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{
		TouchpointID: "tp-ir", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(),
		Sources:   []SourceConfig{{Source: "alerting", Kind: "none"}},
		Transport: TransportConfig{Mode: "dev_plaintext"},
		IRTools:   IRToolsConfig{Enabled: true, TrustFile: trust},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("ir config validate: %v", err)
	}
	tp, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	if err := tp.BuildManifest(context.Background()); err == nil || !strings.Contains(err.Error(), "no tools available") {
		t.Fatalf("ir source with no signed ir package must fail closed: %v", err)
	}
}

func TestReadyzToolsCheck(t *testing.T) {
	f := newFakeMCPServer(t, "demo.read")
	cfg := toolTestConfig(t, f.srv.URL)
	tp, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	if err := tp.BuildManifest(context.Background()); err != nil {
		t.Fatalf("build manifest: %v", err)
	}
	tp.ch.mu.Lock()
	tp.ch.state = "active"
	tp.ch.mu.Unlock()
	code, checks := readyzCall(t, tp)
	if code != http.StatusOK || checks["storage"] != "ok" || checks["mcp"] != "ok" || checks["channel"] != "ok" || checks["tools"] != "ok" {
		t.Fatalf("readyz expected all ok: code=%d checks=%v", code, checks)
	}
	f.srv.Close()
	code, checks = readyzCall(t, tp)
	if code != http.StatusServiceUnavailable || checks["mcp"] != "error" || checks["tools"] != "error" || checks["storage"] != "ok" || checks["channel"] != "ok" {
		t.Fatalf("readyz with upstream down unexpected: code=%d checks=%v", code, checks)
	}

	trust := filepath.Join(t.TempDir(), "trust.json")
	if err := os.WriteFile(trust, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	noUpstreamCfg := &Config{
		TouchpointID: "tp-no-upstream", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(),
		Sources:   []SourceConfig{{Source: "alerting", Kind: "none"}},
		Transport: TransportConfig{Mode: "dev_plaintext"},
		IRTools:   IRToolsConfig{Enabled: true, TrustFile: trust},
	}
	noUpstreamCfg.ApplyDefaults()
	if err := noUpstreamCfg.Validate(); err != nil {
		t.Fatal(err)
	}
	tp2, err := New(noUpstreamCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp2.Close() })
	tp2.ch.mu.Lock()
	tp2.ch.state = "active"
	tp2.ch.mu.Unlock()
	code, checks = readyzCall(t, tp2)
	if code != http.StatusServiceUnavailable || checks["mcp"] != "disabled" || checks["tools"] != "error" || checks["storage"] != "ok" || checks["channel"] != "ok" {
		t.Fatalf("readyz without upstream unexpected: code=%d checks=%v", code, checks)
	}
	if err := tp2.registry.Register(tool.Entry{Name: "anchor.health", Source: tool.Source{Kind: tool.SourceBuiltin, Name: tool.SourceNameAnchor}}); err != nil {
		t.Fatal(err)
	}
	code, checks = readyzCall(t, tp2)
	if code != http.StatusOK || checks["mcp"] != "disabled" || checks["tools"] != "ok" || checks["storage"] != "ok" || checks["channel"] != "ok" {
		t.Fatalf("readyz with disabled mcp and loaded registry unexpected: code=%d checks=%v", code, checks)
	}
}

func commandForTool(name string) *pb.Command {
	return &pb.Command{ToolName: name}
}

func readyzCall(t *testing.T, tp *Touchpoint) (int, map[string]string) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	tp.handleReadyz(rec, req)
	var body struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("readyz decode: %v body=%s", err, rec.Body.String())
	}
	return rec.Code, body.Checks
}
