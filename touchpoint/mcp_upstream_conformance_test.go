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
	"time"

	pb "agentos/var/gen/proto/touchpoint/v1"
)

type modernMCPFixture struct {
	tools             []map[string]any
	version           string
	discoverSupported []string
	requiredHeaders   map[string]string
	delay             time.Duration
	inputRequired     bool
	missingContent    bool
	rawBody           string
	forceStatus       int
	forceCode         int
	forceMessage      string
	mu                sync.Mutex
	methods           []string
	headers           []http.Header
	metas             []map[string]any
	calls             []string
	violations        []string
	srv               *httptest.Server
}

func newModernMCPFixture(t *testing.T, tools ...map[string]any) *modernMCPFixture {
	t.Helper()
	f := &modernMCPFixture{tools: tools}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func modernTool(name string, annotations map[string]any) map[string]any {
	return map[string]any{
		"name": name, "description": "desc " + name,
		"inputSchema": map[string]any{"type": "object"},
		"annotations": annotations,
	}
}

func writeMCPTestJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeMCPTestError(w http.ResponseWriter, status int, id int64, code int, message string) {
	writeMCPTestJSON(w, status, map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message},
	})
}

func (f *modernMCPFixture) validateRequest(r *http.Request, method string, params map[string]any) (int, int, string) {
	if !strings.Contains(r.Header.Get("Accept"), "application/json") || !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		return http.StatusNotAcceptable, 0, "Accept required"
	}
	headerVersion := r.Header.Get("MCP-Protocol-Version")
	if headerVersion == "" {
		return http.StatusBadRequest, -32020, "missing protocol version"
	}
	meta, _ := params["_meta"].(map[string]any)
	if meta == nil {
		return http.StatusBadRequest, -32602, "missing _meta"
	}
	bodyVersion, _ := meta["io.modelcontextprotocol/protocolVersion"].(string)
	if bodyVersion == "" {
		return http.StatusBadRequest, -32602, "missing _meta protocolVersion"
	}
	if headerVersion != bodyVersion {
		return http.StatusBadRequest, -32020, "protocol version mismatch"
	}
	if _, ok := meta["io.modelcontextprotocol/clientInfo"].(map[string]any); !ok {
		return http.StatusBadRequest, -32602, "missing clientInfo"
	}
	if _, ok := meta["io.modelcontextprotocol/clientCapabilities"].(map[string]any); !ok {
		return http.StatusBadRequest, -32602, "missing clientCapabilities"
	}
	if r.Header.Get("Mcp-Method") != method {
		return http.StatusBadRequest, -32020, "method header mismatch"
	}
	if method == "tools/call" {
		name, _ := params["name"].(string)
		if name == "" || r.Header.Get("Mcp-Name") != name {
			return http.StatusBadRequest, -32020, "name header mismatch"
		}
	}
	for k, v := range f.requiredHeaders {
		if r.Header.Get(k) != v {
			return http.StatusUnauthorized, 0, "unauthorized"
		}
	}
	supported := f.version
	if supported == "" {
		supported = MCPProtocolVersion
	}
	if headerVersion != supported {
		return http.StatusBadRequest, -32022, "unsupported protocol version"
	}
	return 0, 0, ""
}

func (f *modernMCPFixture) handle(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID     int64          `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeMCPTestError(w, http.StatusBadRequest, 0, -32700, "parse error")
		return
	}
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	meta, _ := req.Params["_meta"].(map[string]any)
	f.mu.Lock()
	f.methods = append(f.methods, req.Method)
	f.headers = append(f.headers, r.Header.Clone())
	f.metas = append(f.metas, meta)
	f.mu.Unlock()
	if f.rawBody != "" {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(f.rawBody))
		return
	}
	if f.forceStatus != 0 {
		writeMCPTestError(w, f.forceStatus, req.ID, f.forceCode, f.forceMessage)
		return
	}
	if status, code, msg := f.validateRequest(r, req.Method, req.Params); code != 0 || status != 0 {
		if code == 0 {
			writeMCPTestJSON(w, status, map[string]any{"error": msg})
			return
		}
		writeMCPTestError(w, status, req.ID, code, msg)
		return
	}
	f.respond(w, req.ID, req.Method, req.Params)
}

func (f *modernMCPFixture) respond(w http.ResponseWriter, id int64, method string, params map[string]any) {
	switch method {
	case "server/discover":
		supported := f.discoverSupported
		if len(supported) == 0 {
			version := f.version
			if version == "" {
				version = MCPProtocolVersion
			}
			supported = []string{version}
		}
		writeMCPTestJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0", "id": id,
			"result": map[string]any{
				"resultType": "complete", "supportedVersions": supported,
				"capabilities": map[string]any{"tools": map[string]any{}}, "ttlMs": 0, "cacheScope": "private",
			},
		})
	case "tools/list":
		writeMCPTestJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0", "id": id,
			"result": map[string]any{"tools": f.tools, "resultType": "complete", "ttlMs": 0, "cacheScope": "private"},
		})
	case "tools/call":
		name, _ := params["name"].(string)
		f.mu.Lock()
		f.calls = append(f.calls, name)
		f.mu.Unlock()
		if f.inputRequired {
			writeMCPTestJSON(w, http.StatusOK, map[string]any{
				"jsonrpc": "2.0", "id": id,
				"result": map[string]any{"resultType": "input_required", "requestState": "stub", "inputRequests": map[string]any{}},
			})
			return
		}
		result := map[string]any{"resultType": "complete", "isError": false}
		if !f.missingContent {
			result["content"] = []map[string]any{{"type": "text", "text": "ok:" + name}}
		}
		writeMCPTestJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	default:
		writeMCPTestError(w, http.StatusNotFound, id, -32601, "method not found")
	}
}

func (f *modernMCPFixture) methodsSeen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.methods...)
}

func (f *modernMCPFixture) callsSeen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func upstreamConfig(t *testing.T, upstreams ...MCPUpstreamConfig) *Config {
	t.Helper()
	cfg := &Config{
		TouchpointID: "tp-upstream", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(), MCPTimeoutMs: 2000,
		Sources:      []SourceConfig{{Source: "probe", Kind: "none"}},
		Transport:    TransportConfig{Mode: "dev_plaintext"},
		MCPUpstreams: upstreams,
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config validate: %v", err)
	}
	return cfg
}

func TestMCPUpstreamModernConformanceHandshakeListCall(t *testing.T) {
	f := newModernMCPFixture(t, modernTool("demo.read", map[string]any{
		"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true,
	}))
	cfg := upstreamConfig(t, MCPUpstreamConfig{Name: "modern-up", URL: f.srv.URL})
	tp, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	if err := tp.BuildManifest(context.Background()); err != nil {
		t.Fatalf("build manifest: %v", err)
	}
	methods := f.methodsSeen()
	if len(methods) != 2 || methods[0] != "server/discover" || methods[1] != "tools/list" {
		t.Fatalf("handshake/list sequence mismatch: %v", methods)
	}
	contracts := tp.toolContracts()
	c := contracts["demo.read"]
	if c == nil || c.McpServer != "modern-up" || c.McpToolName != "demo.read" {
		t.Fatalf("modern upstream contract mismatch: %+v", c)
	}
	if c.SideEffect != pb.ToolContract_READ_ONLY || c.Sensitivity != "S3" || !c.Idempotent {
		t.Fatalf("modern upstream contract strict defaults mismatch: %+v", c)
	}
	res, err := tp.invokeTool(context.Background(), &pb.Command{ToolName: "demo.read"}, map[string]any{})
	if err != nil {
		t.Fatalf("invoke upstream tool: %v", err)
	}
	if res.RawText() != "ok:demo.read" {
		t.Fatalf("upstream result mismatch: %q", res.RawText())
	}
	if calls := f.callsSeen(); len(calls) != 1 || calls[0] != "demo.read" {
		t.Fatalf("upstream calls mismatch: %v", calls)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.headers) != 3 {
		t.Fatalf("expected 3 upstream requests, got %d", len(f.headers))
	}
	for i, h := range f.headers {
		if h.Get("MCP-Protocol-Version") != MCPProtocolVersion || h.Get("Mcp-Method") == "" {
			t.Fatalf("request %d missing protocol headers: %v", i, h)
		}
	}
	if f.headers[2].Get("Mcp-Name") != "demo.read" {
		t.Fatalf("tools/call missing Mcp-Name: %v", f.headers[2])
	}
	if f.metas[0]["io.modelcontextprotocol/protocolVersion"] != MCPProtocolVersion {
		t.Fatalf("discover meta mismatch: %v", f.metas[0])
	}
}

func TestMCPUpstreamModernProtocolFailureCases(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(*modernMCPFixture)
		want    []string
		fatal   bool
		wantNot string
	}{
		{"unsupported_header_version", func(f *modernMCPFixture) { f.version = "2025-11-25" }, []string{"ERR-CFG-32", "HTTP 400", "-32022"}, true, ""},
		{"unsupported_discover_version", func(f *modernMCPFixture) { f.discoverSupported = []string{"2025-11-25"} }, []string{"ERR-CFG-32", "unsupported protocol version"}, true, ""},
		{"method_not_found_404", func(f *modernMCPFixture) {
			f.forceStatus = http.StatusNotFound
			f.forceCode = -32601
			f.forceMessage = "method not found"
		}, []string{"ERR-CFG-32", "HTTP 404", "-32601"}, true, ""},
		{"non_json_body", func(f *modernMCPFixture) { f.rawBody = "<html>login</html>" }, []string{"ERR-CFG-32", "invalid json"}, true, ""},
		{"empty_body", func(f *modernMCPFixture) { f.rawBody = " " }, []string{"ERR-CFG-32", "empty body"}, true, ""},
		{"http_500_unavailable", func(f *modernMCPFixture) { f.forceStatus = http.StatusInternalServerError; f.forceMessage = "boom" }, []string{"unavailable", "HTTP 500"}, false, "ERR-CFG-32"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newModernMCPFixture(t, modernTool("demo.read", map[string]any{"readOnlyHint": true, "destructiveHint": false}))
			tc.setup(f)
			cfg := upstreamConfig(t, MCPUpstreamConfig{Name: "modern-up", URL: f.srv.URL})
			tp, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tp.Close() })
			err = tp.BuildManifest(context.Background())
			if err == nil {
				t.Fatalf("expected failure for %s", tc.name)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("%s error=%q missing %q", tc.name, err.Error(), want)
				}
			}
			if tc.wantNot != "" && strings.Contains(err.Error(), tc.wantNot) {
				t.Fatalf("%s error=%q must not contain %q", tc.name, err.Error(), tc.wantNot)
			}
			if gotFatal := isManifestFatalError(err); gotFatal != tc.fatal {
				t.Fatalf("%s fatal=%v want %v error=%v", tc.name, gotFatal, tc.fatal, err)
			}
		})
	}
}

func TestMCPUpstreamCallProtocolFailureCases(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*modernMCPFixture)
		want  string
	}{
		{"input_required", func(f *modernMCPFixture) { f.inputRequired = true }, "input_required"},
		{"missing_content", func(f *modernMCPFixture) { f.missingContent = true }, "missing content"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newModernMCPFixture(t, modernTool("demo.read", map[string]any{"readOnlyHint": true, "destructiveHint": false}))
			tc.setup(f)
			cfg := upstreamConfig(t, MCPUpstreamConfig{Name: "modern-up", URL: f.srv.URL})
			tp, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tp.Close() })
			if err := tp.BuildManifest(context.Background()); err != nil {
				t.Fatal(err)
			}
			if _, err := tp.invokeTool(context.Background(), &pb.Command{ToolName: "demo.read"}, map[string]any{}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s expected error containing %q, got %v", tc.name, tc.want, err)
			}
		})
	}
}

func TestMCPUpstreamContractTighteningOnly(t *testing.T) {
	baseTool := MCPTool{
		Name: "demo.write",
		Annotations: map[string]any{
			"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false,
			"permissions": []any{"demo.read"}, "tags": []any{"base"},
			"rollback": "manual", "tool_version": "1.0.0",
		},
	}
	base := upstreamBaseContractFromToolForTest(t, baseTool)
	if base.Sensitivity != "S3" || base.SideEffect != pb.ToolContract_REVERSIBLE_WRITE || base.Idempotent ||
		base.Rollback != "manual" || base.ToolVersion != "1.0.0" ||
		strings.Join(base.Permissions, ",") != "demo.read" || strings.Join(base.Tags, ",") != "base" {
		t.Fatalf("upstream base contract mismatch: %+v", base)
	}
	rejects := []struct {
		name string
		cc   ToolContractConfig
		sub  string
	}{
		{"lower_sensitivity", ToolContractConfig{Sensitivity: "S2"}, "cannot lower sensitivity"},
		{"invalid_sensitivity", ToolContractConfig{Sensitivity: "S0"}, "invalid sensitivity"},
		{"relax_side_effect", ToolContractConfig{SideEffect: "read_only"}, "cannot relax side_effect"},
		{"drop_permission", ToolContractConfig{Permissions: []string{"other"}}, "cannot drop upstream permission"},
		{"wildcard_permission", ToolContractConfig{Permissions: []string{"demo.read", "*"}}, "permissions invalid"},
		{"drop_tag", ToolContractConfig{Tags: []string{"other"}}, "cannot remove upstream tag"},
		{"duplicate_tag", ToolContractConfig{Tags: []string{"base", "base"}}, "tags invalid"},
		{"relax_idempotent", ToolContractConfig{Idempotent: boolPointer(true)}, "cannot relax idempotent"},
		{"weaken_rollback", ToolContractConfig{Rollback: "none"}, "cannot weaken or clear rollback"},
		{"blank_rollback", ToolContractConfig{Rollback: "   "}, "cannot weaken or clear rollback"},
		{"change_tool_version", ToolContractConfig{ToolVersion: "2.0.0"}, "cannot change tool_version"},
	}
	for _, tc := range rejects {
		t.Run(tc.name, func(t *testing.T) {
			tp := &Touchpoint{cfg: &Config{ToolContracts: map[string]ToolContractConfig{baseTool.Name: tc.cc}}}
			ut := mcpUpstreamTool{source: upstreamSource{Name: "up"}, tool: baseTool}
			if _, err := tp.buildUpstreamContract(ut); err == nil || !strings.Contains(err.Error(), tc.sub) {
				t.Fatalf("%s expected %q, got %v", tc.name, tc.sub, err)
			}
		})
	}
	tight := ToolContractConfig{
		Permissions: []string{"demo.read", "demo.write"}, Sensitivity: "S3",
		SideEffect: "irreversible_write", Idempotent: boolPointer(false),
		Rollback: "manual undo", ToolVersion: "1.0.0", Tags: []string{"base", "pinned"},
	}
	tp := &Touchpoint{cfg: &Config{ToolContracts: map[string]ToolContractConfig{baseTool.Name: tight}}}
	c, err := tp.buildUpstreamContract(mcpUpstreamTool{source: upstreamSource{Name: "up"}, tool: baseTool})
	if err != nil {
		t.Fatalf("tightened upstream contract rejected: %v", err)
	}
	if c.Sensitivity != "S3" || c.SideEffect != pb.ToolContract_IRREVERSIBLE_WRITE || c.Idempotent ||
		c.Rollback != "manual undo" || c.ToolVersion != "1.0.0" ||
		strings.Join(c.Permissions, ",") != "demo.read,demo.write" ||
		strings.Join(c.Tags, ",") != "base,pinned" {
		t.Fatalf("tightened upstream contract mismatch: %+v", c)
	}
	noAnnotations := MCPTool{Name: "bare.tool"}
	bareTp := &Touchpoint{cfg: &Config{ToolContracts: map[string]ToolContractConfig{}}}
	bare, err := bareTp.buildUpstreamContract(mcpUpstreamTool{source: upstreamSource{Name: "up"}, tool: noAnnotations})
	if err != nil || bare.SideEffect != pb.ToolContract_IRREVERSIBLE_WRITE || bare.Idempotent || bare.Sensitivity != "S3" {
		t.Fatalf("bare upstream tool must default strictest: %+v err=%v", bare, err)
	}
	legacyCC := ToolContractConfig{
		Permissions: []string{"legacy.read"}, Sensitivity: "S1", Rollback: "none",
		SideEffect: "reversible_write", Idempotent: boolPointer(true), Tags: []string{"legacy"},
	}
	legacyTp := &Touchpoint{cfg: &Config{ToolContracts: map[string]ToolContractConfig{"legacy.read": legacyCC}}}
	legacyTool := MCPTool{Name: "legacy.read", Annotations: map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": false}}
	lc, err := legacyTp.buildUpstreamContract(mcpUpstreamTool{source: upstreamSource{Name: "legacy", Legacy: true}, tool: legacyTool})
	if err != nil || lc.Sensitivity != "S1" || lc.SideEffect != pb.ToolContract_REVERSIBLE_WRITE || !lc.Idempotent {
		t.Fatalf("legacy upstream contract behavior changed: %+v err=%v", lc, err)
	}
}

func upstreamBaseContractFromToolForTest(t *testing.T, mt MCPTool) upstreamBaseContract {
	t.Helper()
	base, err := upstreamBaseContractFromTool(mt)
	if err != nil {
		t.Fatal(err)
	}
	return base
}

func TestMCPUpstreamManifestConflictErrors(t *testing.T) {
	f := newModernMCPFixture(t, modernTool("dup.tool", nil), modernTool("dup.tool", nil))
	cfg := upstreamConfig(t, MCPUpstreamConfig{Name: "dup-up", URL: f.srv.URL})
	tp, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	err = tp.BuildManifest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("duplicate upstream tool must fail with ERR-CFG-32 conflict: %v", err)
	}

	builtinF := newModernMCPFixture(t, modernTool("simcloud.instance_list", map[string]any{"readOnlyHint": true, "destructiveHint": false}))
	builtinCfg := upstreamConfig(t, MCPUpstreamConfig{Name: "simcloud-up", URL: builtinF.srv.URL})
	builtinCfg.BuiltinTools = BuiltinToolsConfig{"simcloud": {Enabled: true, StateFile: filepath.Join(t.TempDir(), "state.json")}}
	if err := builtinCfg.Validate(); err != nil {
		t.Fatalf("builtin+upstream config validate: %v", err)
	}
	tpBuiltin, err := New(builtinCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tpBuiltin.Close() })
	err = tpBuiltin.BuildManifest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("upstream vs builtin conflict must fail with ERR-CFG-32: %v", err)
	}
}

func signedIRConfig(t *testing.T, skillID, version string) *Config {
	t.Helper()
	srv, _, _ := newEchoServer(t)
	tmp := t.TempDir()
	srcRoot := filepath.Join(tmp, "skills-src")
	skillDir := writeIRSkillFiles(t, srcRoot, skillID, version, srv.URL, false)
	keyPath, trustPath := newIRKeyAndTrust(t, tmp)
	packDir := packIRSkill(t, skillDir, filepath.Join(tmp, "out"), keyPath, trustPath, false)
	installSignedPack(t, packDir, srcRoot, skillID, version)
	return irTestConfig(t, srcRoot, trustPath, skillID, version)
}

func TestMCPUpstreamConflictWithIRAndCoexistence(t *testing.T) {
	conflictF := newModernMCPFixture(t, modernTool("echo.call", map[string]any{"readOnlyHint": true, "destructiveHint": false}))
	cfg := signedIRConfig(t, "echo.ir", "1.0.0")
	cfg.MCPUpstreams = []MCPUpstreamConfig{{Name: "ir-up", URL: conflictF.srv.URL}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("ir+upstream conflict config validate: %v", err)
	}
	tp, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	err = tp.BuildManifest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("upstream vs IR conflict must fail with ERR-CFG-32: %v", err)
	}

	coexistF := newModernMCPFixture(t, modernTool("demo.read", map[string]any{"readOnlyHint": true, "destructiveHint": false}))
	coexistCfg := signedIRConfig(t, "echo.ir", "1.0.0")
	coexistCfg.MCPUpstreams = []MCPUpstreamConfig{{Name: "demo-up", URL: coexistF.srv.URL}}
	coexistCfg.BuiltinTools = BuiltinToolsConfig{"simcloud": {Enabled: true, StateFile: filepath.Join(t.TempDir(), "state.json")}}
	if err := coexistCfg.Validate(); err != nil {
		t.Fatalf("coexist config validate: %v", err)
	}
	tpCoexist, err := New(coexistCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tpCoexist.Close() })
	if err := tpCoexist.BuildManifest(context.Background()); err != nil {
		t.Fatalf("builtin+IR+upstream manifest: %v", err)
	}
	contracts := tpCoexist.toolContracts()
	sources := map[string]bool{}
	for _, c := range contracts {
		sources[c.McpServer] = true
	}
	for _, want := range []string{"simcloud", "ir", "demo-up"} {
		if !sources[want] {
			t.Fatalf("coexist manifest missing source %q: %+v", want, sources)
		}
	}
	if contracts["echo.call"] == nil || contracts["demo.read"] == nil || contracts["simcloud.instance_list"] == nil {
		t.Fatalf("coexist manifest tools missing: %+v", contracts)
	}
}

func headersRefConfig(t *testing.T, url, envFile string) *Config {
	t.Helper()
	cfg := &Config{
		TouchpointID: "tp-headers", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(), MCPTimeoutMs: 2000,
		Sources:      []SourceConfig{{Source: "probe", Kind: "none"}},
		Transport:    TransportConfig{Mode: "dev_plaintext"},
		Credentials:  CredentialConfig{EnvFile: envFile},
		MCPUpstreams: []MCPUpstreamConfig{{Name: "modern-up", URL: url, HeadersRef: "auth"}},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("headers_ref config validate: %v", err)
	}
	return cfg
}

func TestMCPUpstreamHeadersRefConsumedAndFailures(t *testing.T) {
	f := newModernMCPFixture(t, modernTool("demo.read", map[string]any{"readOnlyHint": true, "destructiveHint": false}))
	f.requiredHeaders = map[string]string{"Authorization": "Bearer topsecret", "X-Tenant": "acme"}
	envFile := filepath.Join(t.TempDir(), "keys.env")
	raw := "AGENTOS_SYS_IT_OPS__MODERN_UP__AUTH={\"Authorization\":\"Bearer topsecret\",\"X-Tenant\":\"acme\"}\n"
	if err := os.WriteFile(envFile, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := headersRefConfig(t, f.srv.URL, envFile)
	tp, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	if err := tp.BuildManifest(context.Background()); err != nil {
		t.Fatalf("headers_ref manifest: %v", err)
	}
	if _, err := tp.invokeTool(context.Background(), &pb.Command{ToolName: "demo.read"}, map[string]any{}); err != nil {
		t.Fatalf("headers_ref tool call: %v", err)
	}
	f.mu.Lock()
	if len(f.headers) != 3 {
		f.mu.Unlock()
		t.Fatalf("expected 3 requests, got %d", len(f.headers))
	}
	for i, h := range f.headers {
		if h.Get("Authorization") != "Bearer topsecret" || h.Get("X-Tenant") != "acme" {
			f.mu.Unlock()
			t.Fatalf("request %d missing credential headers: %v", i, h)
		}
	}
	f.mu.Unlock()

	missingCfg := headersRefConfig(t, f.srv.URL, filepath.Join(t.TempDir(), "missing.env"))
	tpMissing, err := New(missingCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tpMissing.Close() })
	err = tpMissing.BuildManifest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), "credential unavailable") {
		t.Fatalf("missing credential must fail closed with ERR-CFG-32: %v", err)
	}

	invalidEnv := filepath.Join(t.TempDir(), "bad.env")
	if err := os.WriteFile(invalidEnv, []byte("AGENTOS_SYS_IT_OPS__MODERN_UP__AUTH={bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	invalidCfg := headersRefConfig(t, f.srv.URL, invalidEnv)
	tpInvalid, err := New(invalidCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tpInvalid.Close() })
	err = tpInvalid.BuildManifest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), "credential invalid") {
		t.Fatalf("invalid credential must fail closed with ERR-CFG-32: %v", err)
	}

	forbiddenEnv := filepath.Join(t.TempDir(), "forbidden.env")
	if err := os.WriteFile(forbiddenEnv, []byte("AGENTOS_SYS_IT_OPS__MODERN_UP__AUTH={\"MCP-Protocol-Version\":\"2025-11-25\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	forbiddenCfg := headersRefConfig(t, f.srv.URL, forbiddenEnv)
	tpForbidden, err := New(forbiddenCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tpForbidden.Close() })
	err = tpForbidden.BuildManifest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), "credential invalid") {
		t.Fatalf("forbidden header credential must fail closed: %v", err)
	}
}

func TestMCPUpstreamRunFailsFastOnContractRelaxation(t *testing.T) {
	f := newModernMCPFixture(t, modernTool("demo.write", map[string]any{
		"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false,
	}))
	cfg := upstreamConfig(t, MCPUpstreamConfig{Name: "modern-up", URL: f.srv.URL})
	cfg.ToolContracts = map[string]ToolContractConfig{"demo.write": {Sensitivity: "S1"}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("relaxed contract must pass schema validation until startup: %v", err)
	}
	tp, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	done := make(chan error, 1)
	go func() { done <- tp.Run(context.Background()) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), "cannot lower sensitivity") {
			t.Fatalf("startup must reject relaxed upstream contract: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not fail fast on upstream contract relaxation")
	}
}

func TestMCPUpstreamIsolationAndDisabledSource(t *testing.T) {
	f1 := newModernMCPFixture(t, modernTool("one.read", map[string]any{"readOnlyHint": true, "destructiveHint": false}))
	f2 := newModernMCPFixture(t, modernTool("two.read", map[string]any{"readOnlyHint": true, "destructiveHint": false}))
	cfg := upstreamConfig(t,
		MCPUpstreamConfig{Name: "up-one", URL: f1.srv.URL},
		MCPUpstreamConfig{Name: "up-two", URL: f2.srv.URL, TimeoutMs: 500},
		MCPUpstreamConfig{Name: "up-off", URL: "http://127.0.0.1:1/mcp", Enabled: boolPointer(false)},
	)
	tp, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	if err := tp.BuildManifest(context.Background()); err != nil {
		t.Fatalf("multi upstream manifest: %v", err)
	}
	contracts := tp.toolContracts()
	if len(contracts) != 2 || contracts["one.read"] == nil || contracts["two.read"] == nil {
		t.Fatalf("enabled upstream union mismatch: %+v", contracts)
	}
	f2.srv.Close()
	if _, err := tp.invokeTool(context.Background(), &pb.Command{ToolName: "one.read"}, map[string]any{}); err != nil {
		t.Fatalf("other upstream must stay usable when one is down: %v", err)
	}
	if _, err := tp.invokeTool(context.Background(), &pb.Command{ToolName: "two.read"}, map[string]any{}); err == nil {
		t.Fatal("down upstream tool call must fail, not switch source")
	}
	tp.ch.mu.Lock()
	tp.ch.state = "active"
	tp.ch.mu.Unlock()
	code, checks := readyzCall(t, tp)
	if code != http.StatusServiceUnavailable || checks["mcp"] != "error" || checks["tools"] != "error" || checks["storage"] != "ok" {
		t.Fatalf("readyz with one upstream down unexpected: code=%d checks=%v", code, checks)
	}
}
