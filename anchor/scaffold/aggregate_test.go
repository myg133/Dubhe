package scaffold

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentos/anchor/lint"
)

func TestOpenAPIHostWhitelistUsesResolvedBaseURL(t *testing.T) {
	opts := Options{
		Kind: "business", Template: "openapi", ID: "pet-anchor", System: "pet", Dept: "it-ops",
		Spec: filepath.Join("testdata", "petstore.json"), Out: t.TempDir(),
	}
	imp, err := parseOpenAPI(opts, 0)
	if err != nil {
		t.Fatal(err)
	}
	if imp.BaseURL != "http://127.0.0.1:19999/api" {
		t.Fatalf("resolved base URL unexpected: %q", imp.BaseURL)
	}
	if len(imp.Drafts) != 2 {
		t.Fatalf("expected 2 drafts, got %d", len(imp.Drafts))
	}
	for _, d := range imp.Drafts {
		if !strings.Contains(d.SkillMD, "`http://127.0.0.1:19999/api`") {
			t.Fatalf("draft %s skill md missing resolved host whitelist: %s", d.SkillID, d.SkillMD)
		}
		if strings.Contains(d.SkillMD, "``") {
			t.Fatalf("draft %s skill md has blank host whitelist: %s", d.SkillID, d.SkillMD)
		}
	}
	opts.BaseURL = "https://api.example.test/v1"
	imp2, err := parseOpenAPI(opts, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range imp2.Drafts {
		if !strings.Contains(d.SkillMD, "`https://api.example.test/v1`") {
			t.Fatalf("draft %s must prefer --base-url override: %s", d.SkillID, d.SkillMD)
		}
	}
}

func buildGeneratedForTest(t *testing.T, aggregate bool) (map[string][]byte, *plan) {
	t.Helper()
	opts := Options{
		Kind: "business", Template: "openapi", ID: "pet-anchor", System: "pet", Dept: "it-ops",
		Spec: filepath.Join("testdata", "petstore.json"), Out: t.TempDir(), AggregateByTag: aggregate,
	}
	tmpl, ok := FindTemplate("openapi")
	if !ok {
		t.Fatal("openapi template missing")
	}
	p, berr := buildPlan(opts, tmpl, 18090, 18091)
	if berr != nil {
		t.Fatalf("buildPlan failed: %+v", berr)
	}
	p.drafts = normalizeDraftSkillIDs(p.drafts)
	files, ferr := buildFiles(p)
	if ferr != nil {
		t.Fatalf("buildFiles failed: %+v", ferr)
	}
	return files, p
}

func writeFilesForTest(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	for name, data := range files {
		target := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func decodeJSONFile(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestOpenAPIAggregateByTagDrafts(t *testing.T) {
	offFiles, _ := buildGeneratedForTest(t, false)
	onFiles, onPlan := buildGeneratedForTest(t, true)
	if len(onPlan.drafts) != 3 {
		t.Fatalf("expected 3 drafts with aggregate flag, got %d", len(onPlan.drafts))
	}
	for _, rel := range []string{
		"skills/getpet/1.0.0/manifest.json", "skills/getpet/1.0.0/procedure.json", "skills/getpet/1.0.0/SKILL.md",
		"skills/createpet/1.0.0/manifest.json", "skills/createpet/1.0.0/procedure.json", "skills/createpet/1.0.0/SKILL.md",
	} {
		if string(onFiles[rel]) != string(offFiles[rel]) {
			t.Fatalf("aggregate flag changed per-operation draft file %s", rel)
		}
	}
	aggDir := "skills/pets-aggregate/1.0.0/"
	for _, name := range []string{"manifest.json", "procedure.json", "SKILL.md"} {
		if _, ok := onFiles[aggDir+name]; !ok {
			t.Fatalf("missing aggregate draft file %s", aggDir+name)
		}
	}
	tmp := t.TempDir()
	writeFilesForTest(t, tmp, onFiles)
	aggPath := filepath.Join(tmp, "skills", "pets-aggregate", "1.0.0")
	mf := decodeJSONFile(t, filepath.Join(aggPath, "manifest.json"))
	if mf["status"] != "draft" || mf["sensitivity_confirmed"] != false {
		t.Fatalf("aggregate draft must stay draft/unconfirmed: %v %v", mf["status"], mf["sensitivity_confirmed"])
	}
	if mf["sensitivity"] != "S2" {
		t.Fatalf("aggregate sensitivity must be max of group (S2), got %v", mf["sensitivity"])
	}
	tools, _ := mf["bound_tools"].([]any)
	if len(tools) != 2 || tools[0] != "pet.createpet" || tools[1] != "pet.getpet" {
		t.Fatalf("aggregate bound_tools unexpected: %v", mf["bound_tools"])
	}
	perms, _ := mf["permissions"].([]any)
	if len(perms) != 2 || perms[0] != "pet.read" || perms[1] != "pet.write" {
		t.Fatalf("aggregate permissions unexpected: %v", mf["permissions"])
	}
	proc := decodeJSONFile(t, filepath.Join(aggPath, "procedure.json"))
	steps, _ := proc["steps"].([]any)
	if len(steps) != 2 {
		t.Fatalf("aggregate procedure should have 2 steps, got %v", proc["steps"])
	}
	first, _ := steps[0].(map[string]any)
	second, _ := steps[1].(map[string]any)
	if first["tool"] != "pet.createpet" || second["tool"] != "pet.getpet" {
		t.Fatalf("aggregate step order/tools unexpected: %v -> %v", first["tool"], second["tool"])
	}
	cfg := filepath.Join(tmp, "deploy", "touchpoint.json")
	rep, lerr := lint.Lint(aggPath, lint.Options{ConfigPath: cfg})
	if lerr != nil {
		t.Fatal(lerr)
	}
	if rep.Passed || resultStatus(rep, "LINT-10") != "reject" {
		t.Fatalf("aggregate draft must be blocked by LINT-10 until confirmed: %+v", rep)
	}
	confirmDraft(t, aggPath)
	rep, lerr = lint.Lint(aggPath, lint.Options{ConfigPath: cfg})
	if lerr != nil || !rep.Passed {
		t.Fatalf("confirmed aggregate draft should pass lint: %+v %v", rep, lerr)
	}
}

func TestAggregateFlagOnlyForOpenAPI(t *testing.T) {
	opts := validBlankOpts(t)
	opts.AggregateByTag = true
	if _, err := New(opts); err == nil || err.Code != 2 {
		t.Fatalf("expected exit 2 for --aggregate-by-tag on blank template, got %+v", err)
	}
}
