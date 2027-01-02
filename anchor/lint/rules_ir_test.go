package lint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLintIRPackage(t *testing.T, root string, irBlock map[string]any, spec map[string]any, workflows map[string]string, boundTools []string) string {
	t.Helper()
	dir := filepath.Join(root, "echo.ir", "1.0.0")
	if err := os.MkdirAll(filepath.Join(dir, ".x-cli"), 0o755); err != nil {
		t.Fatal(err)
	}
	if len(workflows) > 0 {
		if err := os.MkdirAll(filepath.Join(dir, "workflows"), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, content := range workflows {
			if err := os.WriteFile(filepath.Join(dir, "workflows", name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	specRaw, _ := json.Marshal(spec)
	if err := os.WriteFile(filepath.Join(dir, ".x-cli", "ir.json"), specRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{
		"skill_id": "echo.ir", "version": "1.0.0", "name": "echo ir", "purpose": "lint ir",
		"summary": "lint ir skill", "inputs": "q", "outputs": "echo", "side_effects": "只读，无副作用",
		"system": "echo", "permissions": []string{"echo.read"}, "sensitivity": "S1",
		"bound_mcp_server": "ir", "bound_tools": boundTools, "category": "ir", "tags": []string{"ir"},
		"procedure_file": "procedure.json", "sensitivity_confirmed": true, "ir": irBlock,
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	proc := map[string]any{"steps": []any{map[string]any{
		"tool": boundTools[0], "params": map[string]any{}, "reason": "call", "expected_impact": "read only",
	}}}
	procRaw, _ := json.MarshalIndent(proc, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "procedure.json"), append(procRaw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	md := "# Echo IR Skill\n\n## 何时使用\n\nRead-only echo.\n\n## 输入\n\nq.\n\n## 流程\n\n1. Call tool.\n\n## 边界\n\n只读，无副作用。\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func lintResultsByID(t *testing.T, dir string) map[string]RuleResult {
	t.Helper()
	rep, err := Lint(dir, Options{Strict: true})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]RuleResult{}
	for _, pkg := range rep.Packages {
		for _, r := range pkg.Results {
			out[r.RuleID] = r
		}
	}
	return out
}

func irLintSpec(base string) map[string]any {
	return map[string]any{
		"title": "Echo", "version": "1.0.0", "base_url": base, "domains": []any{},
		"endpoints": map[string]any{
			"echo__get__echo": map[string]any{
				"id": "echo__get__echo", "domain": "echo", "method": "GET", "path": "/echo", "summary": "echo",
				"tags": []any{}, "params": []any{}, "responses": []any{}, "deprecated": false,
			},
		},
	}
}

func irLintWorkflow(name string) map[string]string {
	return map[string]string{
		"echo.yaml": "name: " + name + "\ninputs:\n  - name: q\n    type: string\nsteps:\n  - name: call\n    endpoint: echo__get__echo\n    inputs:\n      query:\n        q: $input.q\n",
	}
}

func irLintToolDecl() map[string]any {
	return map[string]any{
		"name": "echo.call", "kind": "workflow", "target": "echo", "sensitivity": "S1", "side_effect": "read_only",
		"permissions": []string{"echo.read"}, "idempotent": true, "rollback": "none", "sensitivity_confirmed": true,
	}
}

func irLintBlock(tools ...any) map[string]any {
	return map[string]any{
		"source": "ir", "host_allowlist": []string{"api.example.com"}, "timeout_ms": 3000,
		"sensitivity_confirmed": true, "tools": tools,
	}
}

func TestLintIRRulesPassOnValidPackage(t *testing.T) {
	dir := writeLintIRPackage(t, t.TempDir(), irLintBlock(irLintToolDecl()), irLintSpec("https://api.example.com"), irLintWorkflow("echo"), []string{"echo.call"})
	results := lintResultsByID(t, dir)
	for _, id := range []string{"LINT-03", "LINT-04", "LINT-30", "LINT-31", "LINT-32", "LINT-33", "LINT-34"} {
		if results[id].Status != "pass" {
			t.Fatalf("rule %s should pass, got %+v", id, results[id])
		}
	}
}

func TestLintIRRulesRejectBadPackages(t *testing.T) {
	t.Run("unknown ir json field", func(t *testing.T) {
		spec := irLintSpec("https://api.example.com")
		spec["extra"] = true
		dir := writeLintIRPackage(t, t.TempDir(), irLintBlock(irLintToolDecl()), spec, irLintWorkflow("echo"), []string{"echo.call"})
		if r := lintResultsByID(t, dir)["LINT-30"]; r.Status != "reject" {
			t.Fatalf("LINT-30 should reject: %+v", r)
		}
	})
	t.Run("tool target missing", func(t *testing.T) {
		tool := irLintToolDecl()
		tool["target"] = "missing"
		dir := writeLintIRPackage(t, t.TempDir(), irLintBlock(tool), irLintSpec("https://api.example.com"), irLintWorkflow("echo"), []string{"echo.call"})
		if r := lintResultsByID(t, dir)["LINT-31"]; r.Status != "reject" {
			t.Fatalf("LINT-31 should reject: %+v", r)
		}
	})
	t.Run("bound tool not declared", func(t *testing.T) {
		dir := writeLintIRPackage(t, t.TempDir(), irLintBlock(irLintToolDecl()), irLintSpec("https://api.example.com"), irLintWorkflow("echo"), []string{"other.tool"})
		results := lintResultsByID(t, dir)
		if r := results["LINT-31"]; r.Status != "reject" {
			t.Fatalf("LINT-31 should reject mismatched bound_tools: %+v", r)
		}
	})
	t.Run("host allowlist missing", func(t *testing.T) {
		block := irLintBlock(irLintToolDecl())
		delete(block, "host_allowlist")
		dir := writeLintIRPackage(t, t.TempDir(), block, irLintSpec("https://api.example.com"), irLintWorkflow("echo"), []string{"echo.call"})
		if r := lintResultsByID(t, dir)["LINT-32"]; r.Status != "reject" {
			t.Fatalf("LINT-32 should reject: %+v", r)
		}
	})
	t.Run("bad cli declaration", func(t *testing.T) {
		tool := map[string]any{
			"name": "echo.cli", "kind": "cli", "target": "demo", "sensitivity": "S1", "side_effect": "read_only",
			"permissions": []string{"echo.read"}, "sensitivity_confirmed": true,
			"cli": map[string]any{"executable": "/opt/echo", "sha256": "not-a-sha", "allowed_paths": []string{"/opt"}},
		}
		dir := writeLintIRPackage(t, t.TempDir(), irLintBlock(tool), irLintSpec("https://api.example.com"), irLintWorkflow("echo"), []string{"echo.cli"})
		if r := lintResultsByID(t, dir)["LINT-33"]; r.Status != "reject" {
			t.Fatalf("LINT-33 should reject: %+v", r)
		}
	})
	t.Run("workflow read_only for write method", func(t *testing.T) {
		spec := irLintSpec("https://api.example.com")
		spec["endpoints"].(map[string]any)["echo__post__write"] = map[string]any{
			"id": "echo__post__write", "domain": "echo", "method": "POST", "path": "/write", "summary": "write",
			"tags": []any{}, "params": []any{}, "responses": []any{}, "deprecated": false,
		}
		wf := map[string]string{"write.yaml": "name: write\ninputs:\n  - name: q\n    type: string\nsteps:\n  - name: call\n    endpoint: echo__post__write\n    inputs:\n      query:\n        q: $input.q\n"}
		tool := irLintToolDecl()
		tool["target"] = "write"
		dir := writeLintIRPackage(t, t.TempDir(), irLintBlock(tool), spec, wf, []string{"echo.call"})
		results := lintResultsByID(t, dir)
		if r := results["LINT-34"]; r.Status != "reject" || !strings.Contains(r.Message, "side_effect") {
			t.Fatalf("LINT-34 should reject write workflow declared read_only: %+v", r)
		}
	})
	t.Run("bounded S3 workflow", func(t *testing.T) {
		tool := irLintToolDecl()
		tool["sensitivity"] = "S3"
		tool["side_effect"] = "reversible_write"
		tool["workflow"] = map[string]any{"bounded_execution": true}
		dir := writeLintIRPackage(t, t.TempDir(), irLintBlock(tool), irLintSpec("https://api.example.com"), irLintWorkflow("echo"), []string{"echo.call"})
		if r := lintResultsByID(t, dir)["LINT-34"]; r.Status != "reject" {
			t.Fatalf("LINT-34 should reject bounded S3: %+v", r)
		}
	})
}
