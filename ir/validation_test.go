package ir

import (
	"strings"
	"testing"
)

func expectLoadError(t *testing.T, dir string, raw []byte, category, substr string) {
	t.Helper()
	_, err := LoadPackage(dir, raw, Options{})
	if err == nil {
		t.Fatalf("expected %s error containing %q, got nil", category, substr)
	}
	if ErrorCategory(err) != category || !strings.Contains(err.Error(), substr) {
		t.Fatalf("expected %s error containing %q, got %v (category %q)", category, substr, err, ErrorCategory(err))
	}
}

func TestDeclarationStrictAndContractValidation(t *testing.T) {
	base := "http://127.0.0.1:1"
	spec := minimalSpec(base, paramsMap(endpoint("GET", "/echo", nil, nil)))
	wf := map[string]string{"echo.yaml": workflowQueryFile("echo", "test__GET__echo")}
	goodDecl := func() map[string]any {
		return baseDecl(base, toolDecl("test.echo", "workflow", "echo", "S1", "read_only"))
	}
	dir, raw := writeIRPackage(t, spec, nil, wf, goodDecl())
	if _, err := LoadPackage(dir, raw, Options{}); err != nil {
		t.Fatalf("baseline package must load: %v", err)
	}
	decl := goodDecl()
	decl["bogus"] = true
	dir, raw = writeIRPackage(t, spec, nil, wf, decl)
	expectLoadError(t, dir, raw, "files", "unknown field")
	decl = goodDecl()
	decl["tools"] = []any{}
	dir, raw = writeIRPackage(t, spec, nil, wf, decl)
	expectLoadError(t, dir, raw, "tools", "no tools")
	cases := []struct {
		name string
		edit func(map[string]any)
		cat  string
		sub  string
	}{
		{"confirmed false", func(tool map[string]any) { tool["sensitivity_confirmed"] = false }, "tools", "sensitivity_confirmed"},
		{"confirmed missing", func(tool map[string]any) {
			delete(tool, "sensitivity_confirmed")
			tool["name"] = "test.echo"
		}, "tools", "sensitivity_confirmed"},
		{"empty permissions", func(tool map[string]any) { tool["permissions"] = []string{} }, "tools", "permissions"},
		{"reserved namespace", func(tool map[string]any) { tool["name"] = "osops.echo" }, "tools", "reserved namespace"},
		{"missing namespace", func(tool map[string]any) { tool["name"] = "echo" }, "tools", "namespaced"},
		{"bad sensitivity", func(tool map[string]any) { tool["sensitivity"] = "S9" }, "tools", "sensitivity"},
		{"bad side effect", func(tool map[string]any) { tool["side_effect"] = "weird" }, "tools", "side_effect"},
		{"missing target", func(tool map[string]any) { tool["target"] = "nope" }, "tools", "not found"},
		{"cli missing config", func(tool map[string]any) {
			tool["kind"] = "cli"
			tool["target"] = "demo_echo"
		}, "cli", "requires cli declaration"},
		{"bounded write low sensitivity", func(tool map[string]any) {
			tool["sensitivity"] = "S1"
			tool["side_effect"] = "reversible_write"
			tool["workflow"] = map[string]any{"bounded_execution": true}
		}, "workflow", "bounded execution"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := goodDecl()
			tools := d["tools"].([]any)
			tools[0].(map[string]any)["sensitivity_confirmed"] = true
			d["sensitivity_confirmed"] = true
			tc.edit(tools[0].(map[string]any))
			dir, raw := writeIRPackage(t, spec, nil, wf, d)
			if tc.name == "confirmed missing" {
				delete(d, "sensitivity_confirmed")
				dir, raw = writeIRPackage(t, spec, nil, wf, d)
			}
			expectLoadError(t, dir, raw, tc.cat, tc.sub)
		})
	}
}

func TestSpecAndWorkflowValidationErrors(t *testing.T) {
	base := "http://127.0.0.1:1"
	decl := func() []byte {
		dir, raw := writeIRPackage(t, minimalSpec(base, paramsMap(endpoint("GET", "/echo", nil, nil))), nil, map[string]string{"echo.yaml": workflowQueryFile("echo", "test__GET__echo")}, baseDecl(base, toolDecl("test.echo", "workflow", "echo", "S1", "read_only")))
		_ = dir
		return raw
	}
	specExtra := minimalSpec(base, paramsMap(endpoint("GET", "/echo", nil, nil)))
	specExtra["extra_field"] = true
	dir, raw := writeIRPackage(t, specExtra, nil, map[string]string{"echo.yaml": workflowQueryFile("echo", "test__GET__echo")}, baseDecl(base, toolDecl("test.echo", "workflow", "echo", "S1", "read_only")))
	expectLoadError(t, dir, raw, "files", "unknown field")
	zero := minimalSpec(base, paramsMap())
	dir, raw = writeIRPackage(t, zero, nil, map[string]string{"echo.yaml": workflowQueryFile("echo", "test__GET__echo")}, baseDecl(base, toolDecl("test.echo", "workflow", "echo", "S1", "read_only")))
	expectLoadError(t, dir, raw, "files", "endpoint count")
	badKeyword := minimalSpec(base, paramsMap(endpointWithParam("GET", "/echo", "q", "query", map[string]any{"type": "string", "weird": true})))
	dir, raw = writeIRPackage(t, badKeyword, nil, map[string]string{"echo.yaml": workflowQueryFile("echo", "test__GET__echo")}, baseDecl(base, toolDecl("test.echo", "workflow", "echo", "S1", "read_only")))
	expectLoadError(t, dir, raw, "files", "unsupported schema keyword")
	externalRef := minimalSpec(base, paramsMap(endpointWithParam("GET", "/echo", "q", "query", map[string]any{"$ref": "https://evil.example/schema.json"})))
	dir, raw = writeIRPackage(t, externalRef, nil, map[string]string{"echo.yaml": workflowQueryFile("echo", "test__GET__echo")}, baseDecl(base, toolDecl("test.echo", "workflow", "echo", "S1", "read_only")))
	expectLoadError(t, dir, raw, "files", "$ref")
	cookieSpec := minimalSpec(base, paramsMap(endpointWithParam("GET", "/echo", "session", "cookie", map[string]any{"type": "string"})))
	dir, raw = writeIRPackage(t, cookieSpec, nil, map[string]string{"echo.yaml": workflowQueryFile("echo", "test__GET__echo")}, baseDecl(base, toolDecl("test.echo", "workflow", "echo", "S1", "read_only")))
	expectLoadError(t, dir, raw, "files", "cookie")
	pathMismatch := minimalSpec(base, paramsMap(map[string]any{
		"id": "test__GET__item", "domain": "test", "method": "GET", "path": "/items/{itemId}", "summary": "item",
		"tags": []any{}, "params": []any{}, "responses": []any{}, "deprecated": false,
	}))
	dir, raw = writeIRPackage(t, pathMismatch, nil, map[string]string{"echo.yaml": workflowQueryFile("echo", "test__GET__echo")}, baseDecl(base, toolDecl("test.echo", "workflow", "echo", "S1", "read_only")))
	expectLoadError(t, dir, raw, "files", "placeholder")
	badBody := minimalSpec(base, paramsMap(map[string]any{
		"id": "test__POST__x", "domain": "test", "method": "POST", "path": "/x", "summary": "x",
		"tags": []any{}, "params": []any{},
		"request_body": map[string]any{"required": true, "content_type": "text/plain", "schema": map[string]any{"name": "string", "json_schema": map[string]any{"type": "string"}}},
		"responses":    []any{}, "deprecated": false,
	}))
	dir, raw = writeIRPackage(t, badBody, nil, map[string]string{"echo.yaml": workflowQueryFile("echo", "test__GET__echo")}, baseDecl(base, toolDecl("test.echo", "workflow", "echo", "S1", "read_only")))
	expectLoadError(t, dir, raw, "files", "content_type")
	_ = decl
	escapeDecl := baseDecl(base, toolDecl("test.echo", "workflow", "echo", "S1", "read_only"))
	escapeDecl["api_spec"] = "../outside.json"
	dir, raw = writeIRPackage(t, minimalSpec(base, paramsMap(endpoint("GET", "/echo", nil, nil))), nil, map[string]string{"echo.yaml": workflowQueryFile("echo", "test__GET__echo")}, escapeDecl)
	expectLoadError(t, dir, raw, "files", "escapes package")
	wfEscape := baseDecl(base, toolDecl("test.echo", "workflow", "echo", "S1", "read_only"))
	wfEscape["workflows"] = []string{"../evil.yaml"}
	dir, raw = writeIRPackage(t, minimalSpec(base, paramsMap(endpoint("GET", "/echo", nil, nil))), nil, nil, wfEscape)
	expectLoadError(t, dir, raw, "workflow", "escapes package")
	dupSpec := minimalSpec(base, paramsMap(
		map[string]any{"id": "a", "domain": "d", "method": "GET", "path": "/a", "summary": "Dup", "tags": []any{}, "params": []any{}, "responses": []any{}, "deprecated": false},
		map[string]any{"id": "b", "domain": "d", "method": "GET", "path": "/b", "summary": "Dup", "tags": []any{}, "params": []any{}, "responses": []any{}, "deprecated": false},
	))
	dir, raw = writeIRPackage(t, dupSpec, nil, nil, baseDecl(base, toolDecl("test.dup", "workflow", "Dup", "S1", "read_only")))
	expectLoadError(t, dir, raw, "workflow", "duplicate auto workflow")
	unknownEP := map[string]string{"bad.yaml": "name: bad\nsteps:\n  - name: s\n    endpoint: missing\n"}
	dir, raw = writeIRPackage(t, minimalSpec(base, paramsMap(endpoint("GET", "/echo", nil, nil))), nil, unknownEP, baseDecl(base, toolDecl("test.bad", "workflow", "bad", "S1", "read_only")))
	expectLoadError(t, dir, raw, "workflow", "unknown endpoint")
	unknownInput := map[string]string{"bad.yaml": "name: bad\nsteps:\n  - name: s\n    endpoint: test__GET__echo\n    inputs:\n      query:\n        q: \"$input.missing\"\n"}
	dir, raw = writeIRPackage(t, minimalSpec(base, paramsMap(endpoint("GET", "/echo", nil, nil))), nil, unknownInput, baseDecl(base, toolDecl("test.bad", "workflow", "bad", "S1", "read_only")))
	expectLoadError(t, dir, raw, "workflow", "unknown input")
	forward := map[string]string{"fwd.yaml": "name: fwd\nsteps:\n  - name: a\n    endpoint: test__GET__echo\n    inputs:\n      query:\n        q: \"$steps.b.response.body.q\"\n  - name: b\n    endpoint: test__GET__echo\n    inputs:\n      query:\n        q: two\n"}
	dir, raw = writeIRPackage(t, minimalSpec(base, paramsMap(endpoint("GET", "/echo", nil, nil))), nil, forward, baseDecl(base, toolDecl("test.fwd", "workflow", "fwd", "S1", "read_only")))
	expectLoadError(t, dir, raw, "workflow", "not executed before")
}

func TestWorkflowRuntimeSideEffectAndSensitivityRecheck(t *testing.T) {
	base := "http://127.0.0.1:1"
	spec := minimalSpec(base, paramsMap(
		endpoint("POST", "/write", nil, nil),
		endpoint("DELETE", "/delete", nil, nil),
	))
	writeWF := map[string]string{"write.yaml": simpleCallWorkflow("writeflow", "test__POST__write")}
	deleteWF := map[string]string{"delete.yaml": simpleCallWorkflow("delflow", "test__DELETE__delete")}
	loadWith := func(wfs map[string]string, tool map[string]any) error {
		declMap := baseDecl(base, tool)
		dir, raw := writeIRPackage(t, spec, nil, wfs, declMap)
		_, err := LoadPackage(dir, raw, Options{})
		return err
	}
	readOnlyWrite := toolDecl("test.write", "workflow", "writeflow", "S1", "read_only")
	if err := loadWith(writeWF, readOnlyWrite); err == nil || ErrorCategory(err) != "workflow" || !strings.Contains(err.Error(), "side_effect") {
		t.Fatalf("read_only POST workflow must fail at load: %v", err)
	}
	lowSensWrite := toolDecl("test.write", "workflow", "writeflow", "S1", "reversible_write")
	if err := loadWith(writeWF, lowSensWrite); err == nil || ErrorCategory(err) != "workflow" || !strings.Contains(err.Error(), "S2") {
		t.Fatalf("write workflow with S1 must fail at load: %v", err)
	}
	okWrite := toolDecl("test.write", "workflow", "writeflow", "S2", "reversible_write")
	if err := loadWith(writeWF, okWrite); err != nil {
		t.Fatalf("valid S2 reversible POST workflow must load: %v", err)
	}
	deleteReversible := toolDecl("test.delete", "workflow", "delflow", "S2", "reversible_write")
	if err := loadWith(deleteWF, deleteReversible); err == nil || ErrorCategory(err) != "workflow" || !strings.Contains(err.Error(), "side_effect") {
		t.Fatalf("DELETE workflow declared reversible must fail at load: %v", err)
	}
}

func TestCLIValidationAndDefaults(t *testing.T) {
	base := "http://127.0.0.1:1"
	spec := minimalSpec(base, paramsMap(endpoint("GET", "/echo", nil, nil)))
	wf := map[string]string{"echo.yaml": workflowQueryFile("echo", "test__GET__echo")}
	defaultDecl := baseDecl(base, map[string]any{
		"name": "test.echo", "kind": "workflow", "target": "echo", "permissions": []string{"p"}, "sensitivity_confirmed": true,
	})
	dir, raw := writeIRPackage(t, spec, nil, wf, defaultDecl)
	pkg, err := LoadPackage(dir, raw, Options{})
	if err != nil {
		t.Fatalf("default contract must load: %v", err)
	}
	if pkg.Tools[0].Sensitivity != "S3" || pkg.Tools[0].SideEffect != "irreversible_write" {
		t.Fatalf("defaults must be strict S3/irreversible, got %s/%s", pkg.Tools[0].Sensitivity, pkg.Tools[0].SideEffect)
	}
	cliDir := t.TempDir()
	goodExe, goodSHA := writeExecutable(t, cliDir, "demo-echo", "binary")
	allowed := cliDir
	cliSpec := map[string]any{"tools": []any{map[string]any{
		"name": "demo_echo", "description": "echo", "command": "demo-echo", "subcommand": []string{"echo"},
		"args": []any{map[string]any{
			"name": "message", "description": "msg", "flag": "--message", "shorthand": "-m", "required": true,
			"schema": map[string]any{"name": "string", "json_schema": map[string]any{"type": "string"}},
		}},
		"output": "json",
	}}}
	cliTool := map[string]any{
		"name": "test.cli", "kind": "cli", "target": "demo_echo", "sensitivity": "S1", "side_effect": "read_only",
		"permissions": []string{"test.cli"}, "idempotent": true, "rollback": "none", "sensitivity_confirmed": true,
		"cli": map[string]any{"executable": goodExe, "sha256": goodSHA, "allowed_paths": []string{allowed}},
	}
	dir, raw = writeIRPackage(t, spec, cliSpec, wf, baseDecl(base, cliTool))
	if _, err := LoadPackage(dir, raw, Options{}); err != nil {
		t.Fatalf("valid cli package must load: %v", err)
	}
	badHash := baseDecl(base, map[string]any{
		"name": "test.cli", "kind": "cli", "target": "demo_echo", "sensitivity": "S1", "side_effect": "read_only",
		"permissions": []string{"p"}, "sensitivity_confirmed": true,
		"cli": map[string]any{"executable": goodExe, "sha256": strings.Repeat("0", 64), "allowed_paths": []string{allowed}},
	})
	dir, raw = writeIRPackage(t, spec, cliSpec, wf, badHash)
	expectLoadError(t, dir, raw, "cli", "sha256 mismatch")
	otherDir := t.TempDir()
	outsideExe, outsideSHA := writeExecutable(t, otherDir, "demo-echo", "binary2")
	notAllowed := baseDecl(base, map[string]any{
		"name": "test.cli", "kind": "cli", "target": "demo_echo", "sensitivity": "S1", "side_effect": "read_only",
		"permissions": []string{"p"}, "sensitivity_confirmed": true,
		"cli": map[string]any{"executable": outsideExe, "sha256": outsideSHA, "allowed_paths": []string{allowed}},
	})
	dir, raw = writeIRPackage(t, spec, cliSpec, wf, notAllowed)
	expectLoadError(t, dir, raw, "cli", "not in allowed_paths")
	shPath, shSHA := writeExecutable(t, cliDir, "sh", "shell")
	forbidden := baseDecl(base, map[string]any{
		"name": "test.cli", "kind": "cli", "target": "demo_echo", "sensitivity": "S1", "side_effect": "read_only",
		"permissions": []string{"p"}, "sensitivity_confirmed": true,
		"cli": map[string]any{"executable": shPath, "sha256": shSHA, "allowed_paths": []string{allowed}},
	})
	dir, raw = writeIRPackage(t, spec, cliSpec, wf, forbidden)
	expectLoadError(t, dir, raw, "cli", "forbidden interpreter")
	missingTarget := baseDecl(base, map[string]any{
		"name": "test.cli", "kind": "cli", "target": "nope", "sensitivity": "S1", "side_effect": "read_only",
		"permissions": []string{"p"}, "sensitivity_confirmed": true,
		"cli": map[string]any{"executable": goodExe, "sha256": goodSHA, "allowed_paths": []string{allowed}},
	})
	dir, raw = writeIRPackage(t, spec, cliSpec, wf, missingTarget)
	expectLoadError(t, dir, raw, "cli", "not found")
}

func endpointWithParam(method, path, name, location string, schema map[string]any) map[string]any {
	ep := endpoint(method, path, []any{map[string]any{
		"name": name, "location": location, "required": location == "path",
		"description": nil, "schema": map[string]any{"name": "string", "json_schema": schema},
	}}, nil)
	return ep
}
