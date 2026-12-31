package lint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func stepRefLintPkg(t *testing.T, procedure string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "skills", "agg", "1.0.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{
		"skill_id": "agg", "version": "1.0.0", "name": "agg step ref test",
		"purpose": "multi step procedure step result references",
		"summary": "multi step procedure with step result references",
		"inputs":  "event.payload.id", "outputs": "ok",
		"side_effects": "可逆写：写操作需人工审批与幂等键；支持回滚",
		"system":       "svc", "permissions": []string{"svc.write"}, "sensitivity": "S2",
		"bound_mcp_server": "svc", "bound_tools": []string{"svc.read", "svc.write"},
		"category": "test", "tags": []string{"test"}, "procedure_file": "procedure.json",
		"status": "draft", "sensitivity_confirmed": true,
	}
	rawManifest, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), rawManifest, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "procedure.json"), []byte(procedure), 0o644); err != nil {
		t.Fatal(err)
	}
	md := "# agg\n\n## 何时使用\n\n多步测试。\n\n## 输入\n\nevent.payload.id\n\n## 流程\n\n1. read\n2. write\n\n## 边界\n\n- 仅绑定工具；回滚与影子模式兼容性见人工确认。\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func lintRuleStatus(t *testing.T, dir string) (map[string]RuleResult, *Report) {
	t.Helper()
	rep, err := Lint(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]RuleResult{}
	for _, pr := range rep.Packages {
		for _, r := range pr.Results {
			out[r.RuleID] = r
		}
	}
	return out, rep
}

func TestLintStepResultReferencesValid(t *testing.T) {
	proc := `{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"read","expected_impact":"只读"},{"tool":"svc.write","params":{"instance_id":"{{step.1.result.instance_id}}","label":"ref-{{step.1.result.name}}"},"reason":"write","expected_impact":"写操作"}]}`
	dir := stepRefLintPkg(t, proc)
	results, rep := lintRuleStatus(t, dir)
	if !rep.Passed {
		t.Fatalf("valid step reference package should pass: %+v", results)
	}
	if results["LINT-29"].Status != "pass" || results["LINT-06"].Status != "pass" || results["LINT-19"].Status != "pass" {
		t.Fatalf("relevant rules not passing: %+v", results)
	}
}

func TestLintStepResultReferencesRejections(t *testing.T) {
	cases := []struct {
		name string
		proc string
	}{
		{
			name: "future reference in first step",
			proc: `{"steps":[{"tool":"svc.read","params":{"id":"{{step.2.result.id}}"},"reason":"read","expected_impact":"只读"},{"tool":"svc.write","params":{"id":"{{event.payload.id}}"},"reason":"write","expected_impact":"写操作"}]}`,
		},
		{
			name: "self reference",
			proc: `{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"read","expected_impact":"只读"},{"tool":"svc.write","params":{"id":"{{step.2.result.id}}"},"reason":"write","expected_impact":"写操作"}]}`,
		},
		{
			name: "zero step number",
			proc: `{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"read","expected_impact":"只读"},{"tool":"svc.write","params":{"id":"{{step.0.result.id}}"},"reason":"write","expected_impact":"写操作"}]}`,
		},
		{
			name: "path depth over limit",
			proc: `{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"read","expected_impact":"只读"},{"tool":"svc.write","params":{"id":"{{step.1.result.a.b.c.d.e}}"},"reason":"write","expected_impact":"写操作"}]}`,
		},
		{
			name: "malformed namespace",
			proc: `{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"read","expected_impact":"只读"},{"tool":"svc.write","params":{"id":"{{step.1.id}}"},"reason":"write","expected_impact":"写操作"}]}`,
		},
		{
			name: "too many references",
			proc: `{"steps":[{"tool":"svc.read","params":{"id":"{{event.payload.id}}"},"reason":"read","expected_impact":"只读"},{"tool":"svc.write","params":{` + manyStepRefs() + `},"reason":"write","expected_impact":"写操作"}]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := stepRefLintPkg(t, tc.proc)
			results, rep := lintRuleStatus(t, dir)
			if rep.Passed {
				t.Fatalf("expected rejection: %+v", results)
			}
			if results["LINT-29"].Status != "reject" {
				t.Fatalf("expected LINT-29 reject, got %+v", results["LINT-29"])
			}
		})
	}
}

func manyStepRefs() string {
	parts := make([]string, 0, 17)
	for i := 0; i < 17; i++ {
		k := "k" + strings.Repeat("a", i+1)
		parts = append(parts, `"`+k+`":"{{step.1.result.id}}"`)
	}
	return strings.Join(parts, ",")
}
