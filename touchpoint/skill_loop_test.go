package touchpoint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentos/shared/anchorloop"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func validBoundedManifest() map[string]any {
	return map[string]any{
		"skill_id": "ui_input_text", "version": "1.0.0", "name": "窗口文本输入",
		"purpose":      "在白名单客户端窗口的指定输入框输入文本并确认结果",
		"summary":      "功能面：向白名单窗口输入文本并返回证据",
		"side_effects": "可逆写（输入框内容可撤销）",
		"system":       "erp-client", "execution_mode": "bounded_loop", "sensitivity": "S2",
		"permissions":      []string{"desktop.input.click", "desktop.input.type"},
		"bound_mcp_server": "desktop",
		"bound_tools":      []string{"desktop.screenshot", "desktop.mouse_click", "desktop.type_text"},
		"internal_tools":   []string{"desktop.screenshot", "desktop.mouse_click", "desktop.type_text"},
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

func skillTestContentDigest(skillMD, procedure []byte) string {
	files := []*pb.FileDigest{
		{Path: "SKILL.md", Sha256: sign.FileSHA256Hex(skillMD), Size: int64(len(skillMD))},
		{Path: "procedure.json", Sha256: sign.FileSHA256Hex(procedure), Size: int64(len(procedure))},
	}
	return sign.PackageDigest(files)
}

func writeSkillPackage(t *testing.T, manifest map[string]any) string {
	t.Helper()
	dir := t.TempDir()
	verDir := filepath.Join(dir, "ui_input_text", "1.0.0")
	if err := os.MkdirAll(verDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillMD := []byte("# secret internal procedure prompt DO_NOT_LEAK")
	procedure := []byte(`{"steps":[{"tool":"desktop.mouse_click"}]}`)
	placeholder := "#sha256:" + strings.Repeat("a", 64)
	if ref, ok := manifest["model_ref"].(string); ok && strings.HasSuffix(ref, placeholder) {
		manifest["model_ref"] = strings.TrimSuffix(ref, placeholder) + "#" + skillTestContentDigest(skillMD, procedure)
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(verDir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(verDir, "SKILL.md"), skillMD, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(verDir, "procedure.json"), procedure, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestBoundedSkillExposesFunctionSurfaceOnly(t *testing.T) {
	src := writeSkillPackage(t, validBoundedManifest())
	kp, _ := sign.GenerateKeyPair()
	mgr := NewSkillManager(kp, filepath.Join(t.TempDir(), "store"))
	if err := mgr.LoadFromSource(src, map[string]string{"ui_input_text": "1.0.0"}); err != nil {
		t.Fatalf("load valid bounded skill: %v", err)
	}
	idx := mgr.Index()
	if len(idx) != 1 || idx[0].ExecutionMode != anchorloop.ExecutionModeBoundedLoop {
		t.Fatalf("index unexpected: %+v", idx)
	}
	if len(idx[0].BoundTools) != 1 || idx[0].BoundTools[0] != "ui.input_text" {
		t.Fatalf("index must expose function tool only: %+v", idx[0].BoundTools)
	}
	if len(idx[0].FunctionTools) != 1 || idx[0].FunctionTools[0].Name != "ui.input_text" {
		t.Fatalf("function tools missing: %+v", idx[0].FunctionTools)
	}
	sum := mgr.Describe("req-1", "ui_input_text", "1.0.0")
	if !sum.Found || sum.ExecutionMode != anchorloop.ExecutionModeBoundedLoop || len(sum.FunctionTools) != 1 || len(sum.EvidenceTypes) != 3 {
		t.Fatalf("summary unexpected: %+v", sum)
	}
	if len(sum.BoundTools) != 1 || sum.BoundTools[0] != "ui.input_text" {
		t.Fatalf("summary bound tools leaked primitives: %+v", sum.BoundTools)
	}
	tools := map[string]*pb.ToolSchema{
		"ui.input_text": {Name: "ui.input_text", Description: "function", InputSchema: `{"type":"object"}`, SideEffect: "REVERSIBLE_WRITE", Sensitivity: "S2"},
	}
	doc := mgr.Fetch("req-2", "ui_input_text", "1.0.0", sum.Digest, tools)
	if !doc.Found || doc.ProcedureJson != "" || strings.Contains(doc.Content, "DO_NOT_LEAK") {
		t.Fatalf("fetch leaked internal procedure/prompt: %+v", doc)
	}
	if len(doc.Tools) != 1 || doc.Tools[0].Name != "ui.input_text" {
		t.Fatalf("doc tools should be function tool only: %+v", doc.Tools)
	}
	if len(doc.FunctionTools) != 1 || doc.FunctionTools[0].Postconditions[0] != "field_value_equals_text_digest" {
		t.Fatalf("doc function tools unexpected: %+v", doc.FunctionTools)
	}
}

func TestBoundedSkillLintRejections(t *testing.T) {
	cases := []struct {
		name string
		mut  func(m map[string]any)
		want string
	}{
		{"missing_postconditions", func(m map[string]any) {
			ft := m["function_tools"].([]map[string]any)[0]
			delete(ft, "postconditions")
		}, "postconditions are required"},
		{"missing_evidence_types", func(m map[string]any) {
			ft := m["function_tools"].([]map[string]any)[0]
			delete(ft, "evidence_types")
		}, "evidence_types are required"},
		{"s3_bounded_forbidden", func(m map[string]any) { m["sensitivity"] = "S3" }, "bounded_tool_forbidden"},
		{"irreversible_bounded_forbidden", func(m map[string]any) { m["side_effects"] = "不可逆写" }, "bounded_tool_forbidden"},
		{"budget_over_hard_limit", func(m map[string]any) {
			ft := m["function_tools"].([]map[string]any)[0]
			b := ft["bounds_hint"].(map[string]any)
			b["max_steps"] = 40
		}, "hard limits"},
		{"wildcard_process_schema", func(m map[string]any) {
			ft := m["function_tools"].([]map[string]any)[0]
			ps := ft["params_schema"].(map[string]any)
			props := ps["properties"].(map[string]any)
			props["target_process"] = map[string]any{"type": "string", "enum": []string{"*"}}
		}, "wildcard"},
		{"wildcard_process_prefix", func(m map[string]any) {
			ft := m["function_tools"].([]map[string]any)[0]
			ps := ft["params_schema"].(map[string]any)
			props := ps["properties"].(map[string]any)
			props["target_process"] = map[string]any{"type": "string", "enum": []string{"notepad*"}}
		}, "wildcard"},
		{"wildcard_region_suffix", func(m map[string]any) {
			ft := m["function_tools"].([]map[string]any)[0]
			ps := ft["params_schema"].(map[string]any)
			props := ps["properties"].(map[string]any)
			props["window_id"] = map[string]any{"type": "string", "enum": []string{"win-*"}}
		}, "wildcard"},
		{"wildcard_allowed_processes", func(m map[string]any) {
			m["allowed_processes"] = []string{"notepad*"}
		}, "wildcard"},
		{"wildcard_allowed_regions", func(m map[string]any) {
			m["allowed_regions"] = []string{"win-*"}
		}, "wildcard"},
		{"primitive_coordinate_field", func(m map[string]any) {
			ft := m["function_tools"].([]map[string]any)[0]
			ps := ft["params_schema"].(map[string]any)
			props := ps["properties"].(map[string]any)
			props["x"] = map[string]any{"type": "integer"}
		}, "primitive field"},
		{"description_exposes_primitive", func(m map[string]any) {
			ft := m["function_tools"].([]map[string]any)[0]
			ft["description"] = "click with desktop.mouse_click at coords x y using prompt script"
		}, "primitive"},
		{"result_schema_exposes_primitive", func(m map[string]any) {
			ft := m["function_tools"].([]map[string]any)[0]
			ft["result_schema"] = `{"type":"object","properties":{"x":{"type":"integer"},"script":{"type":"string"}}}`
		}, "primitive"},
		{"model_ref_missing_digest", func(m map[string]any) { m["model_ref"] = "ui-navigator@1.0.0" }, "model_ref"},
		{"model_ref_digest_mismatch", func(m map[string]any) {
			m["model_ref"] = "ui-navigator@1.0.0#sha256:" + strings.Repeat("f", 64)
		}, "does not match skill version package digest"},
		{"missing_internal_tools", func(m map[string]any) { delete(m, "internal_tools") }, "internal_tools"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := validBoundedManifest()
			tc.mut(m)
			src := writeSkillPackage(t, m)
			kp, _ := sign.GenerateKeyPair()
			mgr := NewSkillManager(kp, filepath.Join(t.TempDir(), "store"))
			err := mgr.LoadFromSource(src, map[string]string{"ui_input_text": "1.0.0"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q got %v", tc.want, err)
			}
		})
	}
}

func TestBuildLoopProjectionInternalizesPrimitives(t *testing.T) {
	manifests := []SkillManifest{{
		SkillID: "ui_input_text", Version: "1.0.0", Sensitivity: "S2", ExecutionMode: "bounded_loop",
		Permissions: []string{"desktop.input.click"}, SideEffects: "可逆写",
		BoundTools: []string{"desktop.screenshot", "desktop.mouse_click"}, InternalTools: []string{"desktop.screenshot", "desktop.mouse_click"},
		FunctionTools: []FunctionToolManifest{{
			Name: "ui.input_text", Description: "input", ParamsSchema: json.RawMessage(`{"type":"object"}`),
			Postconditions: []string{"field_value_equals_text_digest"}, EvidenceTypes: []string{"action_log"},
			BoundsHint: BoundsHintManifest{MaxSteps: 12, MaxActions: 10, MaxChars: 2000, MaxRetries: 2, TimeBudgetMs: 20000, StepTimeoutMs: 1500, TTLMs: 120000},
		}},
		ModelRef: "ui-navigator@1.0.0#sha256:" + strings.Repeat("a", 64),
	}}
	p, err := buildLoopProjection(manifests)
	if err != nil {
		t.Fatal(err)
	}
	if !p.internal["desktop.mouse_click"] || len(p.contracts) != 1 || p.contracts[0].Name != "ui.input_text" {
		t.Fatalf("projection unexpected: %+v", p)
	}
	pol := p.contracts[0].ExecutionPolicy
	if pol.ExecutionMode != anchorloop.ExecutionModeBoundedLoop || pol.S3Excluded != true || len(pol.Postconditions) == 0 {
		t.Fatalf("function contract policy unexpected: %+v", pol)
	}
	if p.contracts[0].SideEffect != pb.ToolContract_REVERSIBLE_WRITE || p.contracts[0].Sensitivity != "S2" {
		t.Fatalf("function contract classification unexpected: %+v", p.contracts[0])
	}
}
