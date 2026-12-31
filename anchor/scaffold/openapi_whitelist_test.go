package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readGeneratedFile(dir, rel string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func whitelistOpts(t *testing.T, enabled bool) Options {
	t.Helper()
	return Options{
		Kind: "business", Template: "openapi", ID: "pet-anchor", System: "pet", Dept: "it-ops",
		Spec: filepath.Join("testdata", "petstore_responses.json"), Out: t.TempDir(),
		ResponseWhitelist: enabled,
	}
}

func TestOpenAPIResponseWhitelistExtraction(t *testing.T) {
	imp, err := parseOpenAPI(whitelistOpts(t, true), 0)
	if err != nil {
		t.Fatal(err)
	}
	byTool := map[string][]string{}
	for _, op := range imp.Ops {
		byTool[op.ToolName] = op.Op.ResponseFields
	}
	wantGet := []string{"active", "age", "id", "name", "score", "secret_note"}
	gotGet := byTool["pet.getpet"]
	if len(gotGet) != len(wantGet) {
		t.Fatalf("getPet response fields unexpected: %v", gotGet)
	}
	for i := range wantGet {
		if gotGet[i] != wantGet[i] {
			t.Fatalf("getPet response fields unexpected: %v", gotGet)
		}
	}
	gotCreate := byTool["pet.createpet"]
	if len(gotCreate) != 2 || gotCreate[0] != "created" || gotCreate[1] != "id" {
		t.Fatalf("createPet response fields unexpected: %v", gotCreate)
	}
	if len(byTool["pet.gethealth"]) != 0 {
		t.Fatalf("health has no response schema and must fail closed: %v", byTool["pet.gethealth"])
	}
	foundWarn := false
	for _, w := range imp.Warnings {
		if strings.Contains(w, "pet.gethealth") && strings.Contains(w, "fail-closed") {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("expected fail-closed warning for pet.gethealth, got %v", imp.Warnings)
	}
	for _, d := range imp.Drafts {
		if d.SkillID == "getpet" {
			if !strings.Contains(d.Outputs, "白名单字段") || !strings.Contains(d.Outputs, "secret_note") {
				t.Fatalf("getpet outputs must describe response whitelist: %s", d.Outputs)
			}
			if !strings.Contains(d.SkillMD, "响应只取白名单字段") {
				t.Fatalf("getpet SKILL.md missing response whitelist boundary: %s", d.SkillMD)
			}
		}
		if d.SkillID == "gethealth" && (!strings.Contains(d.Outputs, "仅摘要") || !strings.Contains(d.SkillMD, "fail-closed")) {
			t.Fatalf("gethealth draft must state fail-closed summary-only contract: %s / %s", d.Outputs, d.SkillMD)
		}
	}
}

func TestOpenAPIResponseWhitelistDefaultUnchanged(t *testing.T) {
	optsOff := whitelistOpts(t, false)
	impOff, err := parseOpenAPI(optsOff, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range impOff.Ops {
		if op.Op.ResponseWhitelist || len(op.Op.ResponseFields) != 0 {
			t.Fatalf("whitelist must stay disabled by default: %+v", op.Op)
		}
	}
	for _, d := range impOff.Drafts {
		if strings.Contains(d.Outputs, "白名单字段") || strings.Contains(d.SkillMD, "响应只取白名单字段") {
			t.Fatalf("default draft must not mention response whitelist: %s", d.SkillID)
		}
	}
	tmpl, ok := FindTemplate("openapi")
	if !ok {
		t.Fatal("openapi template missing")
	}
	p, berr := buildPlan(optsOff, tmpl, 18090, 18091)
	if berr != nil {
		t.Fatalf("buildPlan failed: %+v", berr)
	}
	p.drafts = normalizeDraftSkillIDs(p.drafts)
	files, ferr := buildFiles(p)
	if ferr != nil {
		t.Fatalf("buildFiles failed: %+v", ferr)
	}
	if strings.Contains(string(files["internal/anchor/tools_gen.go"]), "response_whitelist") || strings.Contains(string(files["internal/anchor/tools.go"]), "ResponseWhitelist") {
		t.Fatal("default generated tools must not include response whitelist fields")
	}
	if _, exists := files["internal/anchor/response_whitelist_test.go"]; exists {
		t.Fatal("default generated files must not include response whitelist test")
	}
}

func TestOpenAPIResponseWhitelistScaffoldSelfCheck(t *testing.T) {
	opts := whitelistOpts(t, true)
	res, exitErr := New(opts)
	if exitErr != nil {
		t.Fatalf("scaffold with response whitelist failed: %+v", exitErr)
	}
	if !res.OK || res.DraftSkills != 3 {
		t.Fatalf("unexpected scaffold result: %+v", res)
	}
	toolsGen, rerr := readGeneratedFile(res.Dir, "internal/anchor/tools_gen.go")
	if rerr != nil {
		t.Fatal(rerr)
	}
	if !strings.Contains(toolsGen, `response_whitelist`) || !strings.Contains(toolsGen, `response_fields`) {
		t.Fatalf("tools_gen.go missing response whitelist metadata")
	}
	backend, rerr := readGeneratedFile(res.Dir, "internal/anchor/backend.go")
	if rerr != nil {
		t.Fatal(rerr)
	}
	if !strings.Contains(backend, "whitelistedResponseFields") || !strings.Contains(backend, "def.ResponseWhitelist") {
		t.Fatalf("generated backend missing response whitelist filtering")
	}
	manifest, rerr := readGeneratedFile(res.Dir, "skills/getpet/1.0.0/manifest.json")
	if rerr != nil {
		t.Fatal(rerr)
	}
	if !strings.Contains(manifest, "白名单字段") {
		t.Fatalf("generated draft manifest missing response whitelist outputs: %s", manifest)
	}
	foundWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "pet.gethealth") && strings.Contains(w, "fail-closed") {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("scaffold warnings missing fail-closed response whitelist warning: %v", res.Warnings)
	}
}

func TestResponseWhitelistFlagOnlyForOpenAPI(t *testing.T) {
	opts := validBlankOpts(t)
	opts.ResponseWhitelist = true
	if _, err := New(opts); err == nil || err.Code != 2 {
		t.Fatalf("expected exit 2 for --response-whitelist on blank template, got %+v", err)
	}
}
