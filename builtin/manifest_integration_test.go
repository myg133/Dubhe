package builtin_test

import (
	"context"
	"strings"
	"testing"

	"agentos/builtin"
	"agentos/tool"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func boolPtr(v bool) *bool { return &v }

func fakeBuiltinEntries() []tool.Entry {
	mk := func(name string) tool.Entry {
		return tool.Entry{
			Name:        name,
			Source:      tool.Source{Kind: tool.SourceBuiltin, Name: tool.SourceNameOSOps},
			Description: "fake " + name,
			InputSchema: `{"type":"object","properties":{},"additionalProperties":false}`,
			SideEffect:  tool.SideEffectReadOnly,
			Sensitivity: "S1",
			Idempotent:  true,
			Rollback:    "none",
			Handler: func(ctx context.Context, req tool.Request) (*tool.Result, error) {
				return &tool.Result{
					Content:           []map[string]any{{"type": "text", "text": `{"tool":"` + name + `"}`}},
					StructuredContent: map[string]any{"tool": name},
				}, nil
			},
		}
	}
	return []tool.Entry{mk("osops.alpha"), mk("osops.beta")}
}

func TestBuiltinToolGroupManifestIntegration(t *testing.T) {
	if err := builtin.Register(tool.SourceNameOSOps, nil, func(cfg builtin.GroupConfig) ([]tool.Entry, error) {
		return fakeBuiltinEntries(), nil
	}); err != nil {
		t.Fatal(err)
	}
	cfg := &touchpoint.Config{
		TouchpointID: "tp-builtin", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(), MCPTimeoutMs: 1000,
		Sources:   []touchpoint.SourceConfig{{Source: "alerting", Kind: "none"}},
		Transport: touchpoint.TransportConfig{Mode: "dev_plaintext"},
		BuiltinTools: touchpoint.BuiltinToolsConfig{
			"osops": {Enabled: true, AllowedUnits: []string{"cron.service"}},
		},
		ToolContracts: map[string]touchpoint.ToolContractConfig{
			"osops.alpha": {
				Permissions: []string{"osops.read"}, Sensitivity: "S2", SideEffect: "read_only",
				Idempotent: boolPtr(true), Rollback: "none", ToolVersion: "1.0.0", Tags: []string{"os", "read"},
			},
		},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("builtin-enabled config must validate: %v", err)
	}
	tp, err := touchpoint.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Close() })
	if err := tp.BuildManifest(context.Background()); err != nil {
		t.Fatalf("build manifest with builtin tools only: %v", err)
	}
	manifest := tp.ManifestSnapshot()
	if manifest == nil || len(manifest.Tools) != 2 {
		t.Fatalf("manifest tools mismatch: %+v", manifest)
	}
	byName := map[string]*pb.ToolContract{}
	for _, c := range manifest.Tools {
		byName[c.Name] = c
	}
	alpha := byName["osops.alpha"]
	if alpha == nil {
		t.Fatal("manifest missing osops.alpha")
	}
	if alpha.McpServer != "osops" || alpha.McpToolName != "osops.alpha" {
		t.Fatalf("builtin source mapping mismatch: %+v", alpha)
	}
	if alpha.SideEffect != pb.ToolContract_READ_ONLY || alpha.Sensitivity != "S2" || !alpha.Idempotent || alpha.ToolVersion != "1.0.0" {
		t.Fatalf("tool_contracts merge mismatch: %+v", alpha)
	}
	if len(alpha.Permissions) != 1 || alpha.Permissions[0] != "osops.read" || len(alpha.Tags) != 2 {
		t.Fatalf("tool_contracts permissions/tags mismatch: %+v", alpha)
	}
	beta := byName["osops.beta"]
	if beta == nil || beta.McpServer != "osops" || beta.SideEffect != pb.ToolContract_READ_ONLY || beta.Sensitivity != "S1" || beta.Rollback != "none" {
		t.Fatalf("builtin default contract mismatch: %+v", beta)
	}

	conflictCfg := &touchpoint.Config{
		TouchpointID: "tp-builtin2", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(), MCPTimeoutMs: 1000,
		Sources:   []touchpoint.SourceConfig{{Source: "alerting", Kind: "none"}},
		Transport: touchpoint.TransportConfig{Mode: "dev_plaintext"},
		BuiltinTools: touchpoint.BuiltinToolsConfig{
			"osops": {Enabled: true},
		},
		ToolContracts: map[string]touchpoint.ToolContractConfig{
			"osops.alpha": {Sensitivity: "S0", SideEffect: "read_only"},
		},
	}
	conflictCfg.ApplyDefaults()
	if err := conflictCfg.Validate(); err != nil {
		t.Fatalf("conflict config validate: %v", err)
	}
	tp2, err := touchpoint.New(conflictCfg)
	if err == nil {
		t.Cleanup(func() { _ = tp2.Close() })
		err = tp2.BuildManifest(context.Background())
	}
	if err == nil || !strings.Contains(err.Error(), "invalid sensitivity") {
		t.Fatalf("relaxed sensitivity must be rejected at startup or manifest build: %v", err)
	}
}

func TestBuiltinUnsupportedGroupFailsConfig(t *testing.T) {
	cfg := &touchpoint.Config{
		TouchpointID: "tp-builtin-anchor", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(),
		Sources:   []touchpoint.SourceConfig{{Source: "alerting", Kind: "none"}},
		Transport: touchpoint.TransportConfig{Mode: "dev_plaintext"},
		BuiltinTools: touchpoint.BuiltinToolsConfig{
			"anchor": {Enabled: true},
		},
	}
	cfg.ApplyDefaults()
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "ERR-CFG-32") || !strings.Contains(err.Error(), "not supported on this platform") {
		t.Fatalf("unsupported builtin group must fail validation: %v", err)
	}
}
