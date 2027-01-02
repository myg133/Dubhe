package scaffold

import (
	"os"
	"path/filepath"
	"testing"

	"agentos/touchpoint"
)

func k6BlankPlan(t *testing.T) *plan {
	t.Helper()
	opts := validBlankOpts(t)
	opts.Template = "blank"
	tmpl, ok := FindTemplate("blank")
	if !ok {
		t.Fatal("blank template missing")
	}
	p, err := buildPlan(opts, tmpl, 18990, 18991)
	if err != nil {
		t.Fatalf("build plan: %+v", err)
	}
	return p
}

func k6LoadMap(t *testing.T, cfg map[string]any) *touchpoint.Config {
	t.Helper()
	raw, err := jsonIndent(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "touchpoint.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := touchpoint.Load(path)
	if err != nil {
		t.Fatalf("generated config rejected: %v", err)
	}
	return out
}

func TestK6ScaffoldDefaultConfigCoversToolSources(t *testing.T) {
	p := k6BlankPlan(t)
	cfg := buildTouchpointConfig(p)
	loaded := k6LoadMap(t, cfg)
	for _, group := range []string{"osops", "desktop", "simcloud"} {
		raw, ok := cfg["builtin_tools"].(map[string]any)[group].(map[string]any)
		if !ok {
			t.Fatalf("builtin_tools.%s missing in generated config", group)
		}
		if raw["enabled"] != false || raw["read_only"] != true {
			t.Fatalf("builtin_tools.%s defaults unexpected: %v", group, raw)
		}
		if _, hasWrite := raw["write_tools"]; hasWrite {
			t.Fatalf("builtin_tools.%s must not expose write_tools by default", group)
		}
		if raw["timeout_ms"] != 300000 {
			t.Fatalf("builtin_tools.%s timeout_ms unexpected: %v", group, raw["timeout_ms"])
		}
		g := loaded.BuiltinTools[group]
		if !g.EffectiveReadOnly() || len(g.WriteTools) != 0 {
			t.Fatalf("loaded builtin_tools.%s read-only default broken: %+v", group, g)
		}
	}
	if loaded.MCPServerURL == "" || len(loaded.MCPUpstreams) != 0 {
		t.Fatalf("legacy default config must keep mcp_server_url only: url=%q upstreams=%d", loaded.MCPServerURL, len(loaded.MCPUpstreams))
	}
}

func TestK6ScaffoldSingleProcessExampleCoversUpstreams(t *testing.T) {
	p := k6BlankPlan(t)
	example := buildSingleProcessExampleConfig(p)
	if _, hasLegacy := example["mcp_server_url"]; hasLegacy {
		t.Fatal("single-process example must not set mcp_server_url")
	}
	ups, ok := example["mcp_upstreams"].([]any)
	if !ok || len(ups) != 2 {
		t.Fatalf("mcp_upstreams unexpected: %v", example["mcp_upstreams"])
	}
	sample, ok := ups[1].(map[string]any)
	if !ok || sample["headers_ref"] != "auth/main" || sample["enabled"] != false || sample["timeout_ms"] != 300000 {
		t.Fatalf("external upstream sample unexpected: %v", ups[1])
	}
	loaded := k6LoadMap(t, example)
	if len(loaded.MCPUpstreams) != 2 || loaded.MCPUpstreams[1].HeadersRef != "auth/main" || loaded.MCPUpstreams[1].Enabled == nil || *loaded.MCPUpstreams[1].Enabled {
		t.Fatalf("loaded single-process example mismatch: %+v", loaded.MCPUpstreams)
	}
}
