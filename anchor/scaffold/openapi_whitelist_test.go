package scaffold

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parseWhitelistSpecDoc(t *testing.T, doc map[string]any) *openAPIImport {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	specPath := filepath.Join(t.TempDir(), "spec.json")
	if err := os.WriteFile(specPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	opts := Options{
		Kind: "business", Template: "openapi", ID: "pet-anchor", System: "pet", Dept: "it-ops",
		Spec: specPath, Out: t.TempDir(), ResponseWhitelist: true,
	}
	imp, err := parseOpenAPI(opts, 0)
	if err != nil {
		t.Fatalf("parseOpenAPI must not abort on fail-closed whitelist input: %v", err)
	}
	return imp
}

func whitelistSpecDoc(responses map[string]any, schemas map[string]any) map[string]any {
	comps := map[string]any{}
	if schemas != nil {
		comps["schemas"] = schemas
	}
	return map[string]any{
		"openapi": "3.0.3",
		"info":    map[string]any{"title": "Whitelist", "version": "1.0.0"},
		"servers": []any{map[string]any{"url": "http://127.0.0.1:19999/api"}},
		"paths": map[string]any{
			"/things": map[string]any{
				"get": map[string]any{"operationId": "listThing", "responses": responses},
			},
		},
		"components": comps,
	}
}

func jsonResponse(schema map[string]any) map[string]any {
	return map[string]any{
		"description": "ok",
		"content": map[string]any{
			"application/json": map[string]any{"schema": schema},
		},
	}
}

func hasFailClosedWarning(imp *openAPIImport, tool string) bool {
	for _, w := range imp.Warnings {
		if strings.Contains(w, tool) && strings.Contains(w, "fail-closed") {
			return true
		}
	}
	return false
}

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

func TestOpenAPIResponseWhitelistWildcardFailClosed(t *testing.T) {
	okSchema := map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}}
	cases := map[string]map[string]any{
		"200+2XX":       {"200": jsonResponse(okSchema), "2XX": map[string]any{"description": "range"}},
		"200+2xx":       {"200": jsonResponse(okSchema), "2xx": map[string]any{"description": "range"}},
		"only2XX":       {"2XX": jsonResponse(okSchema)},
		"only2xx":       {"2xx": jsonResponse(okSchema)},
		"2XX+schema400": {"2XX": jsonResponse(okSchema), "400": map[string]any{"description": "bad"}},
	}
	for name, responses := range cases {
		imp := parseWhitelistSpecDoc(t, whitelistSpecDoc(responses, nil))
		op := imp.Ops[0]
		if len(op.Op.ResponseFields) != 0 || !op.Op.ResponseWhitelist {
			t.Fatalf("case %s wildcard must fail closed with empty fields: %+v", name, op.Op.ResponseFields)
		}
		if !hasFailClosedWarning(imp, op.ToolName) {
			t.Fatalf("case %s must warn fail-closed: %v", name, imp.Warnings)
		}
		t.Logf("case %s: fields=%v warnings=%v", name, op.Op.ResponseFields, imp.Warnings)
	}
}

func TestOpenAPIResponseWhitelistRefDepthBoundary(t *testing.T) {
	buildDoc := func(hops int) map[string]any {
		schemas := map[string]any{}
		for i := 0; i < hops-1; i++ {
			schemas["S"+string(rune('0'+i))] = map[string]any{"$ref": "#/components/schemas/S" + string(rune('0'+i+1))}
		}
		last := "S" + string(rune('0'+hops-1))
		schemas[last] = map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}}
		responses := map[string]any{"200": jsonResponse(map[string]any{"$ref": "#/components/schemas/S0"})}
		return whitelistSpecDoc(responses, schemas)
	}
	imp8 := parseWhitelistSpecDoc(t, buildDoc(8))
	fields8 := imp8.Ops[0].Op.ResponseFields
	if len(fields8) != 1 || fields8[0] != "id" {
		t.Fatalf("8-hop $ref chain must succeed with [id], got %v warnings=%v", fields8, imp8.Warnings)
	}
	if hasFailClosedWarning(imp8, imp8.Ops[0].ToolName) {
		t.Fatalf("8-hop chain must not warn fail-closed: %v", imp8.Warnings)
	}
	imp9 := parseWhitelistSpecDoc(t, buildDoc(9))
	fields9 := imp9.Ops[0].Op.ResponseFields
	if len(fields9) != 0 || !imp9.Ops[0].Op.ResponseWhitelist {
		t.Fatalf("9-hop $ref chain must fail closed to empty fields, got %v", fields9)
	}
	if !hasFailClosedWarning(imp9, imp9.Ops[0].ToolName) {
		t.Fatalf("9-hop chain must warn fail-closed: %v", imp9.Warnings)
	}
	t.Logf("8-hop fields=%v; 9-hop fields=%v warnings=%v", fields8, fields9, imp9.Warnings)
}

func TestOpenAPIResponseWhitelistBadRefFailClosed(t *testing.T) {
	okProps := map[string]any{"properties": map[string]any{"id": map[string]any{"type": "string"}}, "type": "object"}
	refs := map[string]map[string]any{
		"externalSchema":   {"$ref": "other.json#/Pet"},
		"unresolvedSchema": {"$ref": "#/components/schemas/Nope"},
	}
	for name, schema := range refs {
		doc := whitelistSpecDoc(map[string]any{"200": jsonResponse(schema)}, map[string]any{"Pet": okProps})
		imp := parseWhitelistSpecDoc(t, doc)
		op := imp.Ops[0]
		if len(op.Op.ResponseFields) != 0 || !op.Op.ResponseWhitelist {
			t.Fatalf("case %s must fail closed to empty fields, got %v", name, op.Op.ResponseFields)
		}
		if !hasFailClosedWarning(imp, op.ToolName) {
			t.Fatalf("case %s must warn fail-closed: %v", name, imp.Warnings)
		}
		t.Logf("case %s: fields=%v warnings=%v", name, op.Op.ResponseFields, imp.Warnings)
	}
	entryDocs := map[string]map[string]any{
		"unresolvedEntry": {"200": map[string]any{"$ref": "#/components/responses/Missing"}},
		"externalEntry":   {"200": map[string]any{"$ref": "other.json#/Responses/Pet"}},
	}
	for name, responses := range entryDocs {
		imp := parseWhitelistSpecDoc(t, whitelistSpecDoc(responses, map[string]any{"Pet": okProps}))
		op := imp.Ops[0]
		if len(op.Op.ResponseFields) != 0 || !hasFailClosedWarning(imp, op.ToolName) {
			t.Fatalf("case %s must fail closed with warning: fields=%v warnings=%v", name, op.Op.ResponseFields, imp.Warnings)
		}
		t.Logf("case %s: fields=%v warnings=%v", name, op.Op.ResponseFields, imp.Warnings)
	}
}

func TestOpenAPIResponseWhitelistFieldNameRuneLength(t *testing.T) {
	name64 := strings.Repeat("字", 64)
	name65 := strings.Repeat("字", 65)
	props := map[string]any{
		"ok":     map[string]any{"type": "string"},
		name64:   map[string]any{"type": "string"},
		name65:   map[string]any{"type": "string"},
		"hidden": map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "string"}}},
	}
	schema := map[string]any{"type": "object", "properties": props}
	imp := parseWhitelistSpecDoc(t, whitelistSpecDoc(map[string]any{"200": jsonResponse(schema)}, nil))
	fields := imp.Ops[0].Op.ResponseFields
	if len(fields) != 2 || fields[0] != "ok" || fields[1] != name64 {
		t.Fatalf("64-rune field must be kept and 65-rune field excluded, got names=%d", len(fields))
	}
	if utf8RuneLen(fields[1]) != 64 || len(fields[1]) <= 64 {
		t.Fatalf("test fixture must use multibyte 64-rune name, bytes=%d", len(fields[1]))
	}
	t.Logf("fields=%d ok=true 64-rune-bytes=%d 65-rune-excluded=true", len(fields), len(fields[1]))
}

func utf8RuneLen(s string) int {
	n := 0
	for range s {
		n++
	}
	return n
}
