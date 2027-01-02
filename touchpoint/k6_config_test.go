package touchpoint

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func k6WriteConfig(t *testing.T, raw string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "touchpoint.json")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestK6ToolSourceUnknownFieldsPolicy(t *testing.T) {
	base := `"touchpoint_id":"tp-k6-unknown","owner_dept":"it-ops","core_addr":"127.0.0.1:7443","data_dir":"` + filepath.ToSlash(t.TempDir()) + `","transport":{"mode":"dev_plaintext"},"sources":[{"source":"alerting","kind":"none"}]`
	if _, err := Load(k6WriteConfig(t, `{`+base+`,"mcp_server_url":"http://127.0.0.1:9000/mcp","future_top_level_field":{"x":1}}`)); err != nil {
		t.Fatalf("top-level legacy unknown field must stay tolerated: %v", err)
	}
	cases := []struct {
		name string
		raw  string
	}{
		{"builtin_tools", `{` + base + `,"mcp_server_url":"http://127.0.0.1:9000/mcp","builtin_tools":{"osops":{"enabled":false,"read_only":true,"unknown_knob":1}}}`},
		{"mcp_upstreams", `{` + base + `,"mcp_upstreams":[{"name":"up-one","url":"http://127.0.0.1:9001/mcp","unknown_knob":1}]}`},
		{"ir_tools", `{` + base + `,"mcp_server_url":"http://127.0.0.1:9000/mcp","ir_tools":{"enabled":false,"unknown_knob":1}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(k6WriteConfig(t, tc.raw))
			if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), "unknown field") {
				t.Fatalf("%s unknown field must be rejected with ERR-CFG-32: %v", tc.name, err)
			}
			if !isToolSourceConfigError(err) {
				t.Fatalf("%s unknown field error must be typed config error: %v", tc.name, err)
			}
		})
	}
}

func TestK6ToolSourceContainerTypeErrorsUseERRCFG32(t *testing.T) {
	base := `"touchpoint_id":"tp-k6-type","owner_dept":"it-ops","core_addr":"127.0.0.1:7443","data_dir":"` + filepath.ToSlash(t.TempDir()) + `","transport":{"mode":"dev_plaintext"},"sources":[{"source":"alerting","kind":"none"}]`
	cases := []struct {
		name string
		raw  string
	}{
		{"builtin_tools_array", `{` + base + `,"mcp_server_url":"http://127.0.0.1:9000/mcp","builtin_tools":[]}`},
		{"builtin_tools_scalar", `{` + base + `,"mcp_server_url":"http://127.0.0.1:9000/mcp","builtin_tools":"bad"}`},
		{"mcp_upstreams_object", `{` + base + `,"mcp_upstreams":{}}`},
		{"mcp_upstreams_element_scalar", `{` + base + `,"mcp_upstreams":[1]}`},
		{"ir_tools_array", `{` + base + `,"mcp_server_url":"http://127.0.0.1:9000/mcp","ir_tools":[]}`},
		{"builtin_group_field_type", `{` + base + `,"mcp_server_url":"http://127.0.0.1:9000/mcp","builtin_tools":{"osops":{"enabled":"yes"}}}`},
		{"mcp_upstream_field_type", `{` + base + `,"mcp_upstreams":[{"name":"up-one","url":"http://127.0.0.1:9001/mcp","timeout_ms":"fast"}]}`},
		{"ir_tools_field_type", `{` + base + `,"mcp_server_url":"http://127.0.0.1:9000/mcp","ir_tools":{"enabled":"yes"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(k6WriteConfig(t, tc.raw))
			if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") {
				t.Fatalf("%s must fail with ERR-CFG-32: %v", tc.name, err)
			}
			if !isToolSourceConfigError(err) {
				t.Fatalf("%s type error must be typed config error: %v", tc.name, err)
			}
			if strings.Contains(err.Error(), "touchpoint.plain") || strings.Contains(err.Error(), "type touchpoint.") {
				t.Fatalf("%s error leaked internal type name: %v", tc.name, err)
			}
		})
	}
}

func TestK6GlobalTimeoutUsesERRCFG32AndTyped(t *testing.T) {
	cfg := toolSourceBaseConfig(t)
	cfg.MCPTimeoutMs = maxToolTimeoutMs + 1
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), "mcp_timeout_ms") {
		t.Fatalf("global timeout must fail with ERR-CFG-32: %v", err)
	}
	if !isToolSourceConfigError(err) {
		t.Fatalf("global timeout error must be typed config error: %v", err)
	}
}

func TestK6NoToolsAvailableTypedFatal(t *testing.T) {
	trust := filepath.Join(t.TempDir(), "trust.json")
	if err := os.WriteFile(trust, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{
		TouchpointID: "tp-k6-notools", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(),
		Sources:   []SourceConfig{{Source: "alerting", Kind: "none"}},
		Transport: TransportConfig{Mode: "dev_plaintext"},
		IRTools:   IRToolsConfig{Enabled: true, TrustFile: trust},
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
	err = tp.BuildManifest(context.Background())
	if err == nil || !strings.Contains(err.Error(), "no tools available") || !isToolSourceConfigError(err) || !isManifestFatalError(err) {
		t.Fatalf("no tools available must be typed fatal config error: %v", err)
	}
}

type k6CredProvider struct {
	fail atomic.Bool
	val  string
}

func (p *k6CredProvider) Name() string { return "k6" }

func (p *k6CredProvider) Resolve(ctx context.Context, req CredentialRequest) (*SystemCredential, error) {
	if p.fail.Load() {
		return nil, errors.New("credential backend down")
	}
	return &SystemCredential{Name: req.Name, Value: p.val, Source: "k6"}, nil
}

func k6RunReadPEP(t *testing.T, tp *Touchpoint, toolName string) *pb.Receipt {
	t.Helper()
	coreKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tp.setCorePublicKey(coreKP.Public)
	tok := makeToken(t, coreKP, tp.cfg.TouchpointID, []string{"*"}, "S3", time.Minute)
	cmd := &pb.Command{
		CommandId: "cmd-k6", TaskId: "task-k6", RunId: "run-k6", StepId: "step-1",
		Action: "read", ToolName: toolName, Params: []byte(`{}`), Requester: tok,
	}
	return tp.pepExecute(context.Background(), cmd)
}

func TestK6ReceiptDistinguishesUnreachableAndCredentialFailure(t *testing.T) {
	f := newModernMCPFixture(t, modernTool("probe.read", map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true}))
	cfg := &Config{
		TouchpointID: "tp-k6-up", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(), MCPTimeoutMs: 2000,
		Sources:      []SourceConfig{{Source: "probe", Kind: "none"}},
		Transport:    TransportConfig{Mode: "dev_plaintext"},
		MCPUpstreams: []MCPUpstreamConfig{{Name: "up-auth", URL: f.srv.URL, HeadersRef: "auth/main"}},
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
	provider := &k6CredProvider{val: `{"Authorization":"Bearer test-token"}`}
	tp.SetCredentialProvider(provider)
	if err := tp.BuildManifest(context.Background()); err != nil {
		t.Fatalf("build manifest: %v", err)
	}
	provider.fail.Store(true)
	r := k6RunReadPEP(t, tp, "probe.read")
	if r.Outcome != "failed" || r.Reason != "mcp_error: credential_unavailable" {
		t.Fatalf("runtime credential failure reason=%q want mcp_error: credential_unavailable", r.Reason)
	}
	provider.val = `{"Mcp-Custom":"bad"}`
	provider.fail.Store(false)
	r = k6RunReadPEP(t, tp, "probe.read")
	if r.Outcome != "failed" || r.Reason != "mcp_error: credential_invalid" {
		t.Fatalf("runtime invalid credential reason=%q want mcp_error: credential_invalid", r.Reason)
	}
	provider.val = `{"Authorization":"Bearer test-token"}`
	f.srv.Close()
	r = k6RunReadPEP(t, tp, "probe.read")
	if r.Outcome != "failed" || r.Reason != "mcp_error: unreachable" {
		t.Fatalf("upstream unreachable reason=%q want mcp_error: unreachable", r.Reason)
	}
}

func TestK6ReceiptClassificationTypedNotTextBased(t *testing.T) {
	unrelated := toolSourceError("totally unrelated future failure")
	if got := toolCallErrorReasonFor(unrelated, context.Background(), true); got != "mcp_error: config" {
		t.Fatalf("unrelated typed config error reason=%q want mcp_error: config", got)
	}
	spoofed := toolSourceError("mcp upstream %s tool %s: %v", "up", "probe.read", errors.New("upstream said: credential unavailable SECRET_UPSTREAM_TEXT"))
	got := toolCallErrorReasonFor(spoofed, context.Background(), true)
	if got != "mcp_error: config" || strings.Contains(got, "SECRET_UPSTREAM_TEXT") || strings.Contains(got, "credential_unavailable") {
		t.Fatalf("error text must not change classification or leak: %q", got)
	}
	unavailable := toolSourceKindError(toolSourceKindCredentialUnavailable, "headers_ref credential unavailable SECRET_UPSTREAM_TEXT")
	got = toolCallErrorReasonFor(unavailable, context.Background(), true)
	if got != "mcp_error: credential_unavailable" || strings.Contains(got, "SECRET_UPSTREAM_TEXT") {
		t.Fatalf("typed unavailable kind reason=%q", got)
	}
	invalid := toolSourceKindError(toolSourceKindCredentialInvalid, "headers_ref credential invalid SECRET_UPSTREAM_TEXT")
	got = toolCallErrorReasonFor(invalid, context.Background(), true)
	if got != "mcp_error: credential_invalid" || strings.Contains(got, "SECRET_UPSTREAM_TEXT") {
		t.Fatalf("typed invalid kind reason=%q", got)
	}
	legacy := toolCallErrorReason(unavailable, context.Background())
	if legacy != "mcp_error" {
		t.Fatalf("legacy classification must remain mcp_error, got %q", legacy)
	}
}

func TestK6LegacyReceiptClassificationUnchanged(t *testing.T) {
	f := newModernMCPFixture(t, modernTool("probe.read", map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true}))
	cfg := &Config{
		TouchpointID: "tp-k6-legacy", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(), MCPTimeoutMs: 2000,
		MCPServerURL: f.srv.URL, MCPServerName: "alerting-demo",
		Sources:   []SourceConfig{{Source: "probe", Kind: "none"}},
		Transport: TransportConfig{Mode: "dev_plaintext"},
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
		t.Fatalf("build manifest: %v", err)
	}
	f.srv.Close()
	r := k6RunReadPEP(t, tp, "probe.read")
	if r.Outcome != "failed" || r.Reason != "mcp_error" {
		t.Fatalf("legacy unreachable reason=%q want mcp_error", r.Reason)
	}
}
