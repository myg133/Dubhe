package ir

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type recordedRequest struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

type echoRecorder struct {
	mu   sync.Mutex
	reqs []recordedRequest
}

func (r *echoRecorder) record(req recordedRequest) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	r.mu.Unlock()
}

func (r *echoRecorder) list() []recordedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedRequest(nil), r.reqs...)
}

func newSampleServer(t *testing.T, recorder *echoRecorder) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := recordedRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery}
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&rec.Body)
		}
		recorder.record(rec)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/pets":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "pet-42", "name": rec.Body["name"]})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/store/orders":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "order-7"})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/pets/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"id": strings.TrimPrefix(r.URL.Path, "/v1/pets/"), "ok": true})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/pets":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}, "limit": r.URL.Query().Get("limit")})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func writeDummyCLI(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "demo-echo")
	if err := os.WriteFile(path, []byte("dummy-cli-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return path, hex.EncodeToString(sum[:])
}

func sampleDeclaration(baseURL, cliPath, cliSHA, allowedDir string) []byte {
	tools := []map[string]any{
		{
			"name": "petstore.list_pets", "kind": "workflow", "target": "列出宠物",
			"sensitivity": "S1", "side_effect": "read_only", "permissions": []string{"petstore.read"},
			"idempotent": true, "rollback": "none", "sensitivity_confirmed": true,
			"description": "list pets",
		},
		{
			"name": "petstore.create_pet", "kind": "workflow", "target": "创建一只宠物",
			"sensitivity": "S2", "side_effect": "reversible_write", "permissions": []string{"petstore.write"},
			"idempotent": false, "rollback": "manual delete", "sensitivity_confirmed": true,
		},
		{
			"name": "petstore.buy_pet_and_order", "kind": "workflow", "target": "买宠物并查询订单",
			"sensitivity": "S2", "side_effect": "reversible_write", "permissions": []string{"petstore.write"},
			"idempotent": false, "rollback": "manual delete", "sensitivity_confirmed": true,
		},
		{
			"name": "petstore.parallel_fetch", "kind": "workflow", "target": "平行获取宠物和订单",
			"sensitivity": "S1", "side_effect": "read_only", "permissions": []string{"petstore.read"},
			"idempotent": true, "rollback": "none", "sensitivity_confirmed": true,
		},
		{
			"name": "petstore.demo_echo", "kind": "cli", "target": "demo_echo",
			"sensitivity": "S1", "side_effect": "read_only", "permissions": []string{"petstore.cli"},
			"idempotent": true, "rollback": "none", "sensitivity_confirmed": true,
			"cli": map[string]any{
				"executable": cliPath, "sha256": cliSHA, "allowed_paths": []string{allowedDir},
				"env_allowlist": []string{}, "timeout_ms": 2000, "max_output_bytes": 1024,
			},
		},
	}
	decl := map[string]any{
		"source": "ir", "base_url": baseURL, "host_allowlist": []string{"127.0.0.1", "petstore.example.com"},
		"allowed_paths": []string{allowedDir}, "timeout_ms": 3000, "max_steps": 32,
		"sensitivity_confirmed": true, "tools": tools,
	}
	raw, _ := json.Marshal(decl)
	return raw
}

func loadRealSample(t *testing.T, baseURL string) *Package {
	t.Helper()
	cliPath, cliSHA := writeDummyCLI(t)
	dir := filepath.Dir(cliPath)
	decl := sampleDeclaration(baseURL, cliPath, cliSHA, dir)
	pkg, err := LoadPackage(filepath.Join("testdata", "xcli-real"), decl, Options{})
	if err != nil {
		t.Fatalf("load real x-cli sample: %v", err)
	}
	return pkg
}

func findTool(t *testing.T, pkg *Package, name string) *Tool {
	t.Helper()
	for _, tool := range pkg.Tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("tool %s not found", name)
	return nil
}

func TestLoadRealXCLISample(t *testing.T) {
	pkg := loadRealSample(t, "https://petstore.example.com/v1")
	if len(pkg.Tools) != 5 {
		t.Fatalf("expected 5 ir tools, got %d", len(pkg.Tools))
	}
	for _, name := range []string{"列出宠物", "创建一只宠物", "买宠物并查询订单", "平行获取宠物和订单", "获取一只宠物", "下单", "查询订单"} {
		if _, ok := pkg.Workflows[name]; !ok {
			t.Fatalf("workflow %q missing from loaded package", name)
		}
	}
	cliTool := findTool(t, pkg, "petstore.demo_echo")
	if !strings.Contains(cliTool.InputSchema, `"message"`) || !strings.Contains(cliTool.InputSchema, `"count"`) {
		t.Fatalf("cli input schema missing args: %s", cliTool.InputSchema)
	}
	listTool := findTool(t, pkg, "petstore.list_pets")
	if !strings.Contains(listTool.InputSchema, `"limit"`) {
		t.Fatalf("auto workflow input schema missing limit: %s", listTool.InputSchema)
	}
	if len(pkg.Decl.Tools) != 5 || pkg.Spec.Title != "Pet Store API" || pkg.CLI == nil || len(pkg.CLI.Tools) != 1 {
		t.Fatalf("loaded package metadata mismatch")
	}
}

func TestRealSampleHTTPWorkflowExecution(t *testing.T) {
	recorder := &echoRecorder{}
	srv := newSampleServer(t, recorder)
	pkg := loadRealSample(t, srv.URL+"/v1")
	tool := findTool(t, pkg, "petstore.buy_pet_and_order")
	res := tool.Invoke(context.Background(), map[string]any{"petName": "fluffy", "petId": "tag-1"}, nil)
	if res == nil || res.IsError {
		t.Fatalf("workflow execution failed: %+v", res)
	}
	var structured map[string]any
	if err := json.Unmarshal([]byte(res.RawText()), &structured); err != nil {
		t.Fatalf("decode result: %v text=%s", err, res.RawText())
	}
	if structured["status"] != "ok" {
		t.Fatalf("unexpected workflow status: %+v", structured)
	}
	reqs := recorder.list()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 requests, got %d: %+v", len(reqs), reqs)
	}
	if reqs[0].Method != http.MethodPost || reqs[0].Path != "/v1/pets" || reqs[0].Body["name"] != "fluffy" || reqs[0].Body["tag"] != "tag-1" {
		t.Fatalf("first step request mismatch: %+v", reqs[0])
	}
	if reqs[1].Method != http.MethodGet || reqs[1].Path != "/v1/pets/pet-42" {
		t.Fatalf("second step should chain response body id: %+v", reqs[1])
	}
	outputs, _ := structured["outputs"].(map[string]any)
	if outputs["id"] != "pet-42" || outputs["ok"] != true {
		t.Fatalf("workflow outputs mismatch: %+v", outputs)
	}
}

func TestRealSampleAutoWorkflowPassThrough(t *testing.T) {
	recorder := &echoRecorder{}
	srv := newSampleServer(t, recorder)
	pkg := loadRealSample(t, srv.URL+"/v1")
	listTool := findTool(t, pkg, "petstore.list_pets")
	res := listTool.Invoke(context.Background(), map[string]any{"limit": 5}, nil)
	if res == nil || res.IsError {
		t.Fatalf("auto GET workflow failed: %+v", res)
	}
	reqs := recorder.list()
	if len(reqs) != 1 || reqs[0].Method != http.MethodGet || reqs[0].Path != "/v1/pets" || reqs[0].Query != "limit=5" {
		t.Fatalf("auto GET request mismatch: %+v", reqs)
	}
	recorder.mu.Lock()
	recorder.reqs = nil
	recorder.mu.Unlock()
	createTool := findTool(t, pkg, "petstore.create_pet")
	body := map[string]any{"name": "rex"}
	res = createTool.Invoke(context.Background(), map[string]any{"body": body}, nil)
	if res == nil || res.IsError {
		t.Fatalf("auto POST workflow failed: %+v", res)
	}
	reqs = recorder.list()
	if len(reqs) != 1 || reqs[0].Method != http.MethodPost || reqs[0].Path != "/v1/pets" {
		t.Fatalf("auto POST request mismatch: %+v", reqs)
	}
	if reqs[0].Body["name"] != "rex" {
		t.Fatalf("auto POST raw body not passed through: %+v", reqs[0].Body)
	}
}
