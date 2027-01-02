package ir

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func minimalSpec(baseURL string, endpoints map[string]any) map[string]any {
	return map[string]any{
		"title": "Test API", "version": "1.0.0", "description": nil, "base_url": baseURL,
		"domains": []any{}, "endpoints": endpoints,
	}
}

func endpoint(method, path string, params []any, body any) map[string]any {
	safe := strings.ReplaceAll(strings.Trim(path, "/"), "/", "_")
	if safe == "" {
		safe = "root"
	}
	id := "test__" + method + "__" + safe
	ep := map[string]any{
		"id": id, "domain": "test", "method": method, "path": path,
		"operation_id": nil, "summary": "endpoint " + path, "description": nil,
		"tags": []any{}, "params": params, "request_body": body, "responses": []any{}, "deprecated": false,
	}
	return ep
}

func paramsMap(eps ...map[string]any) map[string]any {
	out := map[string]any{}
	for _, ep := range eps {
		out[ep["id"].(string)] = ep
	}
	return out
}

func toolDecl(name, kind, target, sensitivity, sideEffect string) map[string]any {
	return map[string]any{
		"name": name, "kind": kind, "target": target, "sensitivity": sensitivity, "side_effect": sideEffect,
		"permissions": []string{name + ".use"}, "idempotent": true, "rollback": "none",
		"sensitivity_confirmed": true,
	}
}

func workflowQueryFile(name, endpointID string) string {
	return "name: " + name + "\ninputs:\n  - name: q\n    type: string\nsteps:\n  - name: call\n    endpoint: " + endpointID + "\n    inputs:\n      query:\n        q: $input.q\n"
}

func writeIRPackage(t *testing.T, spec map[string]any, cli map[string]any, workflows map[string]string, decl map[string]any) (string, []byte) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".x-cli"), 0o755); err != nil {
		t.Fatal(err)
	}
	specRaw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".x-cli", "ir.json"), specRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if cli != nil {
		cliRaw, err := json.Marshal(cli)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".x-cli", "cli.json"), cliRaw, 0o644); err != nil {
			t.Fatal(err)
		}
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
	declRaw, err := json.Marshal(decl)
	if err != nil {
		t.Fatal(err)
	}
	return dir, declRaw
}

func baseDecl(baseURL string, tools ...any) map[string]any {
	return map[string]any{
		"source": "ir", "base_url": baseURL, "host_allowlist": []string{"127.0.0.1"},
		"timeout_ms": 3000, "max_steps": 32, "sensitivity_confirmed": true, "tools": tools,
	}
}

func writeExecutable(t *testing.T, dir, name, content string) (string, string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(content))
	return path, hex.EncodeToString(sum[:])
}
