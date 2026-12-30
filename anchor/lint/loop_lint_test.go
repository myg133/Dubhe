package lint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestBadFixtureRejectsExpectedRules(t *testing.T) {
	root := repoRoot(t)
	rep, err := Lint(filepath.Join(root, "anchor", "lint", "testdata", "bad_anchor"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Passed || len(rep.Packages) != 1 || rep.Errors == 0 {
		t.Fatalf("expected rejected report, got passed=%v errors=%d", rep.Passed, rep.Errors)
	}
	status := map[string]string{}
	for _, r := range rep.Packages[0].Results {
		status[r.RuleID] = r.Status
	}
	for _, id := range []string{"LINT-03", "LINT-05", "LINT-06", "LINT-07", "LINT-08", "LINT-09", "LINT-10", "LINT-11", "LINT-13", "LINT-16", "LINT-19"} {
		if status[id] != "reject" {
			t.Errorf("expected %s reject, got %s", id, status[id])
		}
	}
	if status["LINT-14"] != "warn" {
		t.Errorf("expected LINT-14 warn, got %s", status["LINT-14"])
	}
	strict, err := Lint(filepath.Join(root, "anchor", "lint", "testdata", "bad_anchor"), Options{Strict: true})
	if err != nil {
		t.Fatal(err)
	}
	if strict.Errors != rep.Errors+1 {
		t.Fatalf("strict mode should escalate warning: base=%d strict=%d", rep.Errors, strict.Errors)
	}
}

func boundedManifest() map[string]any {
	return map[string]any{
		"skill_id": "ui_input_text", "version": "1.0.0", "name": "窗口文本输入",
		"purpose":      "在白名单客户端窗口的指定输入框输入文本并确认结果",
		"summary":      "功能面：向白名单窗口输入文本并返回证据",
		"inputs":       "event.payload.text（输入文本）",
		"outputs":      "动作证据与自检结果",
		"side_effects": "可逆写（输入框内容可撤销）",
		"system":       "erp-client", "execution_mode": "bounded_loop", "sensitivity": "S2",
		"sensitivity_confirmed": true,
		"permissions":           []string{"desktop.input.click", "desktop.input.type"},
		"bound_mcp_server":      "desktop",
		"bound_tools":           []string{"desktop.screenshot", "desktop.mouse_click", "desktop.type_text"},
		"internal_tools":        []string{"desktop.screenshot", "desktop.mouse_click", "desktop.type_text"},
		"function_tools": []map[string]any{{
			"name": "ui.input_text", "description": "向白名单窗口输入文本",
			"params_schema": map[string]any{
				"type": "object", "required": []string{"target_process", "text"}, "additionalProperties": false,
				"properties": map[string]any{
					"target_process": map[string]any{"type": "string"},
					"text":           map[string]any{"type": "string"},
				},
			},
			"result_schema":  "agentos.ui.input_text.result.v1",
			"postconditions": []string{"field_value_equals_text_digest"},
			"evidence_types": []string{"masked_screenshot_sequence", "action_log", "selfcheck"},
			"bounds_hint": map[string]any{
				"max_steps": 12, "max_actions": 10, "max_chars": 2000, "max_retries": 2,
				"time_budget_ms": 20000, "step_timeout_ms": 1500, "ttl_ms": 120000,
			},
		}},
		"model_ref":      "ui-navigator@1.0.0#sha256:" + strings.Repeat("a", 64),
		"procedure_file": "procedure.json",
	}
}

func boundedSkillMD() string {
	return "# 窗口文本输入\n\n## 何时使用\n\n白名单窗口输入。\n\n## 输入\n\n文本。\n\n## 流程\n\n1. 调用功能工具。\n\n## 边界\n\n- 回滚：输入内容可撤销。\n- shadow verify_only 先行。\n\n## 只读说明\n\n- 本技能为 S2 可逆写，需审批。\n"
}

func contentDigest(skillMD, procedure []byte) string {
	files := []*pb.FileDigest{
		{Path: "SKILL.md", Sha256: sign.FileSHA256Hex(skillMD), Size: int64(len(skillMD))},
		{Path: "procedure.json", Sha256: sign.FileSHA256Hex(procedure), Size: int64(len(procedure))},
	}
	return sign.PackageDigest(files)
}

func writeBoundedPkg(t *testing.T, manifest map[string]any) string {
	t.Helper()
	base := t.TempDir()
	dir := filepath.Join(base, "ui_input_text", "1.0.0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := []byte(boundedSkillMD())
	procedure := []byte(`{"steps":[{"tool":"desktop.mouse_click","params":{},"reason":"click","expected_impact":"S2"}]}`)
	digest := contentDigest(md, procedure)
	if ref, ok := manifest["model_ref"].(string); ok && strings.HasSuffix(ref, "#sha256:"+strings.Repeat("a", 64)) {
		manifest["model_ref"] = strings.TrimSuffix(ref, "#sha256:"+strings.Repeat("a", 64)) + "#sha256:" + strings.TrimPrefix(digest, "sha256:")
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), md, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "procedure.json"), procedure, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func resultByRule(rep *Report, ruleID string) RuleResult {
	for _, pr := range rep.Packages {
		for _, r := range pr.Results {
			if r.RuleID == ruleID {
				return r
			}
		}
	}
	return RuleResult{}
}

func TestBoundedLoopRulesPassAndRejectByRule(t *testing.T) {
	validDir := writeBoundedPkg(t, boundedManifest())
	rep, err := Lint(validDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Passed || rep.Errors != 0 {
		for _, pr := range rep.Packages {
			for _, r := range pr.Results {
				if r.Status == "reject" {
					t.Errorf("valid bounded skill rejected %s: %s", r.RuleID, r.Message)
				}
			}
		}
		t.Fatalf("valid bounded skill should pass")
	}
	cases := []struct {
		name string
		mut  func(map[string]any)
		rule string
	}{
		{"missing_postconditions", func(m map[string]any) {
			ft := m["function_tools"].([]map[string]any)[0]
			delete(ft, "postconditions")
		}, "LINT-21"},
		{"missing_evidence_types", func(m map[string]any) {
			ft := m["function_tools"].([]map[string]any)[0]
			delete(ft, "evidence_types")
		}, "LINT-21"},
		{"s3_bounded_forbidden", func(m map[string]any) { m["sensitivity"] = "S3" }, "LINT-22"},
		{"irreversible_forbidden", func(m map[string]any) { m["side_effects"] = "不可逆写" }, "LINT-22"},
		{"budget_over_hard", func(m map[string]any) {
			ft := m["function_tools"].([]map[string]any)[0]
			ft["bounds_hint"].(map[string]any)["max_steps"] = 40
		}, "LINT-23"},
		{"wildcard_process", func(m map[string]any) { m["allowed_processes"] = []string{"notepad*"} }, "LINT-24"},
		{"primitive_exposure", func(m map[string]any) {
			ft := m["function_tools"].([]map[string]any)[0]
			ft["description"] = "click with desktop.mouse_click at coords x y using prompt script"
		}, "LINT-25"},
		{"model_ref_mismatch", func(m map[string]any) {
			m["model_ref"] = "ui-navigator@1.0.0#sha256:" + strings.Repeat("f", 64)
		}, "LINT-26"},
		{"missing_internal_tools", func(m map[string]any) { delete(m, "internal_tools") }, "LINT-27"},
		{"invalid_params_schema", func(m map[string]any) {
			ft := m["function_tools"].([]map[string]any)[0]
			ft["params_schema"] = map[string]any{"type": "string"}
		}, "LINT-28"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := boundedManifest()
			tc.mut(m)
			dir := writeBoundedPkg(t, m)
			rep, err := Lint(dir, Options{})
			if err != nil {
				t.Fatal(err)
			}
			r := resultByRule(rep, tc.rule)
			if r.Status != "reject" {
				t.Fatalf("rule %s expected reject, got %+v", tc.rule, r)
			}
		})
	}
}
