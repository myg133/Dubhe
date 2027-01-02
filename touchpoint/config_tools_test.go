package touchpoint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentos/tool"
)

func boolPointer(v bool) *bool {
	return &v
}

func toolSourceBaseConfig(t *testing.T) *Config {
	t.Helper()
	cfg := &Config{
		TouchpointID: "tp-tools", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(),
		MCPServerURL: "http://127.0.0.1:9000/mcp",
		Sources:      []SourceConfig{{Source: "alerting", Kind: "none"}},
		Transport:    TransportConfig{Mode: "dev_plaintext"},
	}
	cfg.ApplyDefaults()
	return cfg
}

func assertCFG32(t *testing.T, err error, needle string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") {
		t.Fatalf("expected ERR-CFG-32, got %v", err)
	}
	if needle != "" && !strings.Contains(err.Error(), needle) {
		t.Fatalf("expected error containing %q, got %v", needle, err)
	}
}

func TestToolSourceConfigLegacyOnlyAndMissingSource(t *testing.T) {
	cfg := toolSourceBaseConfig(t)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("legacy single mcp_server_url config must stay valid: %v", err)
	}
	if cfg.BuiltinTools != nil || cfg.IRTools.Enabled || len(cfg.MCPUpstreams) != 0 {
		t.Fatalf("new tool source fields must default off: %+v", cfg)
	}
	missing := toolSourceBaseConfig(t)
	missing.MCPServerURL = ""
	assertCFG32(t, missing.Validate(), "at least one tool source is required")
}

func TestToolSourceConfigValidateMCPUpstreams(t *testing.T) {
	cfg := toolSourceBaseConfig(t)
	cfg.MCPServerURL = ""
	cfg.MCPUpstreams = []MCPUpstreamConfig{
		{Name: "up-one", URL: "http://127.0.0.1:9001/mcp"},
		{Name: "up-two", URL: "https://127.0.0.1:9002/mcp", Enabled: boolPointer(false), TimeoutMs: 2500},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid mcp_upstreams config rejected: %v", err)
	}
	if !cfg.MCPUpstreams[0].EffectiveEnabled() || cfg.MCPUpstreams[1].EffectiveEnabled() {
		t.Fatal("upstream enabled default must be true and explicit false preserved")
	}
	disabledOnly := toolSourceBaseConfig(t)
	disabledOnly.MCPServerURL = ""
	disabledOnly.MCPUpstreams = []MCPUpstreamConfig{{Name: "up-one", URL: "http://127.0.0.1:9001/mcp", Enabled: boolPointer(false)}}
	assertCFG32(t, disabledOnly.Validate(), "at least one tool source is required")

	conflict := toolSourceBaseConfig(t)
	conflict.MCPUpstreams = []MCPUpstreamConfig{{Name: "up-one", URL: "http://127.0.0.1:9001/mcp"}}
	assertCFG32(t, conflict.Validate(), "mutually exclusive")

	conflictDisabled := toolSourceBaseConfig(t)
	conflictDisabled.MCPUpstreams = []MCPUpstreamConfig{{Name: "up-one", URL: "http://127.0.0.1:9001/mcp", Enabled: boolPointer(false)}}
	assertCFG32(t, conflictDisabled.Validate(), "mutually exclusive")

	duplicate := toolSourceBaseConfig(t)
	duplicate.MCPServerURL = ""
	duplicate.MCPUpstreams = []MCPUpstreamConfig{
		{Name: "up-one", URL: "http://127.0.0.1:9001/mcp"},
		{Name: "up-one", URL: "http://127.0.0.1:9002/mcp"},
	}
	assertCFG32(t, duplicate.Validate(), "duplicated")

	for _, name := range []string{"osops", "armops", "desktop", "simcloud", "anchor", "ir", "wasm-sandbox", "bounded-loop"} {
		reserved := toolSourceBaseConfig(t)
		reserved.MCPServerURL = ""
		reserved.MCPUpstreams = []MCPUpstreamConfig{{Name: name, URL: "http://127.0.0.1:9001/mcp"}}
		assertCFG32(t, reserved.Validate(), "reserved")
	}
	for _, name := range []string{"", "Bad", "has space", "a.b", strings.Repeat("a", 65)} {
		badName := toolSourceBaseConfig(t)
		badName.MCPServerURL = ""
		badName.MCPUpstreams = []MCPUpstreamConfig{{Name: name, URL: "http://127.0.0.1:9001/mcp"}}
		assertCFG32(t, badName.Validate(), "name is invalid")
	}
	for _, raw := range []string{"", "ftp://127.0.0.1/mcp", "http://", "http://localhost:9000/a b", "http://user:pass@localhost/mcp", "/mcp", "http://[::1"} {
		badURL := toolSourceBaseConfig(t)
		badURL.MCPServerURL = ""
		badURL.MCPUpstreams = []MCPUpstreamConfig{{Name: "up-one", URL: raw}}
		assertCFG32(t, badURL.Validate(), "url is invalid")
	}
	badTimeout := toolSourceBaseConfig(t)
	badTimeout.MCPServerURL = ""
	badTimeout.MCPUpstreams = []MCPUpstreamConfig{{Name: "up-one", URL: "http://127.0.0.1:9001/mcp", TimeoutMs: -1}}
	assertCFG32(t, badTimeout.Validate(), "timeout_ms")
	for _, huge := range []int{300001, 9223372036854775807} {
		badHuge := toolSourceBaseConfig(t)
		badHuge.MCPServerURL = ""
		badHuge.MCPUpstreams = []MCPUpstreamConfig{{Name: "up-one", URL: "http://127.0.0.1:9001/mcp", TimeoutMs: huge}}
		assertCFG32(t, badHuge.Validate(), "timeout_ms")
	}
	okTimeout := toolSourceBaseConfig(t)
	okTimeout.MCPServerURL = ""
	okTimeout.MCPUpstreams = []MCPUpstreamConfig{{Name: "up-one", URL: "http://127.0.0.1:9001/mcp", TimeoutMs: 300000}}
	if err := okTimeout.Validate(); err != nil {
		t.Fatalf("max allowed timeout rejected: %v", err)
	}
	badHeaders := toolSourceBaseConfig(t)
	badHeaders.MCPServerURL = ""
	badHeaders.MCPUpstreams = []MCPUpstreamConfig{{Name: "up-one", URL: "http://127.0.0.1:9001/mcp", HeadersRef: "bad header"}}
	assertCFG32(t, badHeaders.Validate(), "headers_ref")
	for _, ref := range []string{"../secret", "a..b", "path/../x", "..", "/../x"} {
		dotDot := toolSourceBaseConfig(t)
		dotDot.MCPServerURL = ""
		dotDot.MCPUpstreams = []MCPUpstreamConfig{{Name: "up-one", URL: "http://127.0.0.1:9001/mcp", HeadersRef: ref}}
		assertCFG32(t, dotDot.Validate(), "headers_ref")
	}
	validHeaders := toolSourceBaseConfig(t)
	validHeaders.MCPServerURL = ""
	validHeaders.MCPUpstreams = []MCPUpstreamConfig{{Name: "up-one", URL: "http://127.0.0.1:9001/mcp", HeadersRef: "auth/main"}}
	if err := validHeaders.Validate(); err != nil {
		t.Fatalf("valid headers_ref rejected: %v", err)
	}
	hugeGlobal := toolSourceBaseConfig(t)
	hugeGlobal.MCPTimeoutMs = 9223372036854775807
	if err := hugeGlobal.Validate(); err == nil || !strings.Contains(err.Error(), "mcp_timeout_ms") {
		t.Fatalf("huge global mcp_timeout_ms must be rejected: %v", err)
	}
}

func TestToolSourceConfigBuiltinToolsValidation(t *testing.T) {
	absPath := filepath.Join(t.TempDir(), "data")
	stateFile := filepath.Join(t.TempDir(), "state.json")
	cfg := toolSourceBaseConfig(t)
	cfg.BuiltinTools = BuiltinToolsConfig{
		"osops": {
			Enabled:             false,
			AllowedUnits:        []string{"cron.service", "rsyslog.service"},
			AllowedRestartUnits: []string{"cron.service"},
			AllowedServices:     []string{"sshd"},
			AllowedPaths:        []string{absPath},
			AllowedLogs:         []string{filepath.Join(t.TempDir(), "app.log")},
			StateFile:           stateFile,
			TimeoutMs:           1500,
		},
		"simcloud": {Enabled: false, ReadOnly: boolPointer(false), WriteTools: []string{"instance_create"}},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid builtin_tools config rejected: %v", err)
	}
	if !cfg.BuiltinTools["osops"].EffectiveReadOnly() {
		t.Fatal("builtin read_only default must be true")
	}
	if cfg.BuiltinTools["simcloud"].EffectiveReadOnly() {
		t.Fatal("explicit read_only=false must be preserved")
	}

	unknown := toolSourceBaseConfig(t)
	unknown.BuiltinTools = BuiltinToolsConfig{"bogus": {Enabled: false}}
	assertCFG32(t, unknown.Validate(), "known builtin group")

	enabled := toolSourceBaseConfig(t)
	enabled.BuiltinTools = BuiltinToolsConfig{"osops": {Enabled: true, AllowedUnits: []string{"cron.service"}}}
	if tool.BuiltinGroupRegistered("osops") {
		if err := enabled.Validate(); err != nil {
			t.Fatalf("registered osops group must validate: %v", err)
		}
	} else {
		assertCFG32(t, enabled.Validate(), "not supported on this platform")
	}

	enabledUnknownPlatform := toolSourceBaseConfig(t)
	enabledUnknownPlatform.BuiltinTools = BuiltinToolsConfig{"anchor": {Enabled: true}}
	assertCFG32(t, enabledUnknownPlatform.Validate(), "not supported on this platform")

	readOnlyFalse := toolSourceBaseConfig(t)
	readOnlyFalse.BuiltinTools = BuiltinToolsConfig{"osops": {ReadOnly: boolPointer(false)}}
	assertCFG32(t, readOnlyFalse.Validate(), "requires write_tools")

	badCases := []BuiltinToolGroupConfig{
		{WriteTools: []string{"bad tool"}},
		{WriteTools: []string{"dup", "dup"}},
		{AllowedUnits: []string{}},
		{AllowedUnits: []string{"bad unit"}},
		{AllowedUnits: []string{"cron.service", "cron.service"}},
		{AllowedServices: []string{"bad unit"}},
		{AllowedPaths: []string{"relative/path"}},
		{AllowedPaths: []string{}},
		{AllowedPaths: []string{"/tmp/*"}},
		{AllowedLogs: []string{"relative.log"}},
		{StateFile: "relative.json"},
		{TimeoutMs: -1},
	}
	for i, group := range badCases {
		bad := toolSourceBaseConfig(t)
		bad.BuiltinTools = BuiltinToolsConfig{"osops": group}
		if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") {
			t.Fatalf("bad builtin group case %d accepted or wrong error: %+v -> %v", i, group, err)
		}
	}
}

func TestToolSourceConfigIRToolsValidation(t *testing.T) {
	validTrust := filepath.Join(t.TempDir(), "trust.json")
	if err := os.WriteFile(validTrust, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := toolSourceBaseConfig(t)
	cfg.MCPServerURL = ""
	cfg.IRTools = IRToolsConfig{
		Enabled: true, TrustFile: validTrust, HostAllowlist: []string{"api.example.com", "127.0.0.1"},
		AllowedPaths: []string{filepath.Join(t.TempDir(), "bin")}, TimeoutMs: 3000, MaxSteps: 32, MaxResponseBytes: 65536,
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid ir_tools config rejected: %v", err)
	}

	missingTrust := toolSourceBaseConfig(t)
	missingTrust.IRTools = IRToolsConfig{Enabled: true}
	assertCFG32(t, missingTrust.Validate(), "trust_file")

	missingFile := toolSourceBaseConfig(t)
	missingFile.IRTools = IRToolsConfig{Enabled: true, TrustFile: filepath.Join(t.TempDir(), "missing.json")}
	assertCFG32(t, missingFile.Validate(), "not found")

	dirTrust := toolSourceBaseConfig(t)
	dirTrust.IRTools = IRToolsConfig{Enabled: true, TrustFile: t.TempDir()}
	assertCFG32(t, dirTrust.Validate(), "must be a file")

	badJSON := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badJSON, []byte(`{"x":`), 0o600); err != nil {
		t.Fatal(err)
	}
	invalidTrust := toolSourceBaseConfig(t)
	invalidTrust.IRTools = IRToolsConfig{Enabled: true, TrustFile: badJSON}
	assertCFG32(t, invalidTrust.Validate(), "invalid json")

	nullTrust := filepath.Join(t.TempDir(), "null.json")
	if err := os.WriteFile(nullTrust, []byte(`null`), 0o600); err != nil {
		t.Fatal(err)
	}
	nullCfg := toolSourceBaseConfig(t)
	nullCfg.IRTools = IRToolsConfig{Enabled: true, TrustFile: nullTrust}
	assertCFG32(t, nullCfg.Validate(), "json object")

	badLimits := toolSourceBaseConfig(t)
	badLimits.IRTools = IRToolsConfig{Enabled: false, MaxSteps: -1}
	assertCFG32(t, badLimits.Validate(), "limits")

	badHost := toolSourceBaseConfig(t)
	badHost.IRTools = IRToolsConfig{Enabled: false, HostAllowlist: []string{"http://api.example.com"}}
	assertCFG32(t, badHost.Validate(), "host_allowlist")

	badPath := toolSourceBaseConfig(t)
	badPath.IRTools = IRToolsConfig{Enabled: false, AllowedPaths: []string{"relative/bin"}}
	assertCFG32(t, badPath.Validate(), "allowed_paths")

	duplicatePath := toolSourceBaseConfig(t)
	abs := filepath.Join(t.TempDir(), "bin")
	duplicatePath.IRTools = IRToolsConfig{Enabled: false, AllowedPaths: []string{abs, abs}}
	assertCFG32(t, duplicatePath.Validate(), "duplicate path")
}

func TestToolSourceConfigLoadJSON(t *testing.T) {
	trustFile := filepath.Join(t.TempDir(), "trust.json")
	if err := os.WriteFile(trustFile, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "touchpoint.json")
	raw := `{
  "touchpoint_id": "tp-json",
  "owner_dept": "it-ops",
  "core_addr": "127.0.0.1:7443",
  "data_dir": "` + filepath.ToSlash(t.TempDir()) + `",
  "transport": {"mode": "dev_plaintext"},
  "sources": [{"source": "alerting", "kind": "none"}],
  "mcp_upstreams": [
    {"name": "alerting-demo", "url": "http://127.0.0.1:9001/mcp", "timeout_ms": 2000},
    {"name": "audit-demo", "url": "https://127.0.0.1:9002/mcp", "enabled": false}
  ],
  "builtin_tools": {
    "desktop": {"enabled": false, "read_only": false, "write_tools": ["mouse_click"], "timeout_ms": 1200}
  },
  "ir_tools": {"enabled": false, "trust_file": "` + filepath.ToSlash(trustFile) + `", "host_allowlist": ["api.example.com"]}
}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("load tool source json config: %v", err)
	}
	if cfg.MCPServerURL != "" || len(cfg.MCPUpstreams) != 2 {
		t.Fatalf("upstreams not parsed: %+v", cfg.MCPUpstreams)
	}
	if cfg.MCPUpstreams[0].TimeoutMs != 2000 || !cfg.MCPUpstreams[0].EffectiveEnabled() || cfg.MCPUpstreams[1].EffectiveEnabled() {
		t.Fatalf("upstream defaults mismatch: %+v", cfg.MCPUpstreams)
	}
	desktop := cfg.BuiltinTools["desktop"]
	if desktop.Enabled || desktop.EffectiveReadOnly() || len(desktop.WriteTools) != 1 || desktop.TimeoutMs != 1200 {
		t.Fatalf("builtin_tools parse mismatch: %+v", desktop)
	}
	if cfg.IRTools.Enabled || filepath.Clean(cfg.IRTools.TrustFile) != filepath.Clean(trustFile) || len(cfg.IRTools.HostAllowlist) != 1 {
		t.Fatalf("ir_tools parse mismatch: %+v", cfg.IRTools)
	}
}
