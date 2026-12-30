package scaffold

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentos/anchor/lint"
)

func validBlankOpts(t *testing.T) Options {
	t.Helper()
	return Options{
		Kind: "business", Template: "blank", ID: "demo-anchor", System: "demo",
		Dept: "it-ops", Out: t.TempDir(), Port: 0,
	}
}

func TestValidateOptionsErrors(t *testing.T) {
	cases := []Options{
		{Template: "unknown", ID: "demo", System: "demo", Dept: "it-ops", Out: "x"},
		{Kind: "os", Template: "blank", ID: "demo", System: "demo", Dept: "it-ops", Out: "x"},
		{Kind: "business", Template: "blank", ID: "Bad-ID", System: "demo", Dept: "it-ops", Out: "x"},
		{Kind: "business", Template: "blank", ID: "demo", System: "demo", Dept: "it-ops", Out: ""},
		{Kind: "business", Template: "openapi", ID: "demo", System: "demo", Dept: "it-ops", Out: "x"},
		{Kind: "business", Template: "blank", ID: "demo", System: "demo", Dept: "it-ops", Out: "x", Port: 80},
	}
	for i, opts := range cases {
		if _, err := New(opts); err == nil || err.Code != 2 {
			t.Fatalf("case %d expected exit 2, got %+v", i, err)
		}
	}
}

func TestTemplateListContainsPhaseOneTemplates(t *testing.T) {
	want := map[string]bool{"systemd": true, "nonsystemd": true, "redis": true, "pgsql": true, "blank": true, "openapi": true, "sql": true, "cli": true}
	for _, tpl := range TemplateList() {
		delete(want, tpl.ID)
	}
	if len(want) != 0 {
		t.Fatalf("missing templates: %v", want)
	}
}

func TestAllTemplatesDryRun(t *testing.T) {
	spec := filepath.Join("testdata", "petstore.json")
	for _, tpl := range TemplateList() {
		opts := Options{
			Template: tpl.ID, ID: "tpl-" + tpl.ID, System: "demo", Dept: "it-ops",
			Out: filepath.Join(t.TempDir(), "out"), DryRun: true, Port: 0,
		}
		if tpl.ID == "openapi" {
			opts.Spec = spec
		}
		res, err := New(opts)
		if err != nil {
			t.Fatalf("template %s dry-run failed: %+v", tpl.ID, err)
		}
		if !res.OK || len(res.Files) < 15 {
			t.Fatalf("template %s unexpected dry-run result: %+v", tpl.ID, res)
		}
		if _, statErr := os.Stat(res.Dir); statErr == nil {
			t.Fatalf("dry-run created target dir %s", res.Dir)
		}
	}
}

func TestScaffoldBlankAnchor(t *testing.T) {
	opts := validBlankOpts(t)
	res, err := New(opts)
	if err != nil {
		t.Fatalf("scaffold blank failed: %+v", err)
	}
	if !res.OK || res.DraftSkills != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
	for _, rel := range []string{
		"go.mod",
		"cmd/demo-anchor-mcp/main.go",
		"internal/anchor/server.go",
		"internal/anchor/backend.go",
		"internal/anchor/policy.go",
		"internal/anchor/tools.go",
		"skills/health/1.0.0/manifest.json",
		"skills/status/1.0.0/manifest.json",
		"skills/list/1.0.0/manifest.json",
		"deploy/touchpoint.json",
		"deploy/anchor-policy.json",
		"deploy/credentials.env.example",
		"deploy/core.json.snippet",
		"deploy/demo-anchor-mcp.service",
		"README.md",
	} {
		if _, statErr := os.Stat(filepath.Join(res.Dir, filepath.FromSlash(rel))); statErr != nil {
			t.Errorf("missing generated file %s: %v", rel, statErr)
		}
	}
	cfg := filepath.Join(res.Dir, "deploy", "touchpoint.json")
	for _, name := range []string{"health", "status", "list"} {
		rep, lerr := lint.Lint(filepath.Join(res.Dir, "skills", name, "1.0.0"), lint.Options{ConfigPath: cfg})
		if lerr != nil || !rep.Passed {
			t.Fatalf("baseline skill %s failed lint: %+v %v", name, rep, lerr)
		}
	}
	raw, rerr := os.ReadFile(filepath.Join(res.Dir, "skills", "health", "1.0.0", "manifest.json"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	var mf map[string]any
	if jerr := json.Unmarshal(raw, &mf); jerr != nil {
		t.Fatal(jerr)
	}
	tools, _ := mf["bound_tools"].([]any)
	if len(tools) != 1 || tools[0] != "demo.health" {
		t.Fatalf("health bound_tools unexpected: %v", mf["bound_tools"])
	}
}

func TestScaffoldOpenAPIImport(t *testing.T) {
	opts := validBlankOpts(t)
	opts.Template = "openapi"
	opts.ID = "pet-anchor"
	opts.System = "pet"
	opts.Spec = filepath.Join("testdata", "petstore.json")
	res, err := New(opts)
	if err != nil {
		t.Fatalf("scaffold openapi failed: %+v", err)
	}
	if res.DraftSkills != 2 {
		t.Fatalf("expected 2 draft skills, got %d", res.DraftSkills)
	}
	if len(res.Warnings) == 0 || !strings.Contains(strings.Join(res.Warnings, " "), "LINT-10") {
		t.Fatalf("expected draft confirmation warning, got %v", res.Warnings)
	}
	toolsGen, rerr := os.ReadFile(filepath.Join(res.Dir, "internal", "anchor", "tools_gen.go"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, tool := range []string{"pet.getpet", "pet.createpet"} {
		if !strings.Contains(string(toolsGen), tool) {
			t.Errorf("tools_gen.go missing %s", tool)
		}
	}
	draftDir := filepath.Join(res.Dir, "skills", "getpet", "1.0.0")
	rep, lerr := lint.Lint(draftDir, lint.Options{ConfigPath: filepath.Join(res.Dir, "deploy", "touchpoint.json")})
	if lerr != nil {
		t.Fatal(lerr)
	}
	if rep.Passed || resultStatus(rep, "LINT-10") != "reject" {
		t.Fatalf("draft skill should be blocked by LINT-10 until confirmed: %+v", rep)
	}
	confirmDraft(t, draftDir)
	rep, lerr = lint.Lint(draftDir, lint.Options{ConfigPath: filepath.Join(res.Dir, "deploy", "touchpoint.json")})
	if lerr != nil || !rep.Passed {
		t.Fatalf("confirmed draft skill should pass: %+v %v", rep, lerr)
	}
	writeDir := filepath.Join(res.Dir, "skills", "createpet", "1.0.0")
	confirmDraft(t, writeDir)
	rep, lerr = lint.Lint(writeDir, lint.Options{ConfigPath: filepath.Join(res.Dir, "deploy", "touchpoint.json")})
	if lerr != nil || !rep.Passed {
		t.Fatalf("confirmed write draft skill should pass: %+v %v", rep, lerr)
	}
}

func resultStatus(rep *lint.Report, ruleID string) string {
	for _, pr := range rep.Packages {
		for _, r := range pr.Results {
			if r.RuleID == ruleID {
				return r.Status
			}
		}
	}
	return ""
}

func confirmDraft(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var mf map[string]any
	if err := json.Unmarshal(raw, &mf); err != nil {
		t.Fatal(err)
	}
	mf["sensitivity_confirmed"] = true
	out, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScaffoldRejectsNonEmptyTarget(t *testing.T) {
	opts := validBlankOpts(t)
	target := filepath.Join(opts.Out, opts.ID)
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := New(opts)
	if err == nil || err.Code != 3 {
		t.Fatalf("expected exit 3 for non-empty target, got %+v", err)
	}
}
