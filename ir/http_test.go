package ir

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type declMutator func(map[string]any)

func loadMinimalWorkflowPackage(t *testing.T, baseURL string, mutate declMutator) *Package {
	t.Helper()
	spec := minimalSpec(baseURL, paramsMap(endpoint("GET", "/echo", nil, nil)))
	declMap := baseDecl(baseURL, toolDecl("test.echo", "workflow", "echo", "S1", "read_only"))
	if mutate != nil {
		mutate(declMap)
	}
	dir, declRaw := writeIRPackage(t, spec, nil, map[string]string{"echo.yaml": workflowQueryFile("echo", "test__GET__echo")}, declMap)
	pkg, err := LoadPackage(dir, declRaw, Options{})
	if err != nil {
		t.Fatalf("load package: %v", err)
	}
	return pkg
}

func TestHTTPHostAllowlistRequiredAndEnforced(t *testing.T) {
	spec := minimalSpec("http://127.0.0.1:1", paramsMap(endpoint("GET", "/echo", nil, nil)))
	declMap := baseDecl("http://127.0.0.1:1", toolDecl("test.echo", "workflow", "echo", "S1", "read_only"))
	declMap["host_allowlist"] = []string{}
	dir, raw := writeIRPackage(t, spec, nil, map[string]string{"echo.yaml": workflowQueryFile("echo", "test__GET__echo")}, declMap)
	if _, err := LoadPackage(dir, raw, Options{}); err == nil || ErrorCategory(err) != "host" {
		t.Fatalf("missing host allowlist must fail host: %v", err)
	}
	declMap = baseDecl("http://evil.example", toolDecl("test.echo", "workflow", "echo", "S1", "read_only"))
	dir, raw = writeIRPackage(t, spec, nil, map[string]string{"echo.yaml": workflowQueryFile("echo", "test__GET__echo")}, declMap)
	if _, err := LoadPackage(dir, raw, Options{}); err == nil || ErrorCategory(err) != "host" || !strings.Contains(err.Error(), "not in allowlist") {
		t.Fatalf("host not in allowlist must fail: %v", err)
	}
}

func TestHTTPRedirectBlocked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	pkg := loadMinimalWorkflowPackage(t, srv.URL, nil)
	res := pkg.Tools[0].Invoke(context.Background(), map[string]any{"q": "x"}, nil)
	if res == nil || !res.IsError || !strings.Contains(res.RawText(), "redirect_not_allowed") {
		t.Fatalf("redirect must fail closed: %+v", res)
	}
}

func TestHTTPResponseSizeLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"padding":"` + strings.Repeat("a", 200) + `"}`))
	}))
	t.Cleanup(srv.Close)
	pkg := loadMinimalWorkflowPackage(t, srv.URL, func(decl map[string]any) {
		tools := decl["tools"].([]any)
		tools[0].(map[string]any)["http"] = map[string]any{"max_response_bytes": 32}
	})
	res := pkg.Tools[0].Invoke(context.Background(), map[string]any{"q": "x"}, nil)
	if res == nil || !res.IsError || !strings.Contains(res.RawText(), "response_too_large") {
		t.Fatalf("oversized response must fail: %+v", res)
	}
}

func TestHTTPTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(600 * time.Millisecond):
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	pkg := loadMinimalWorkflowPackage(t, srv.URL, func(decl map[string]any) {
		tools := decl["tools"].([]any)
		tools[0].(map[string]any)["http"] = map[string]any{"timeout_ms": 80}
	})
	start := time.Now()
	res := pkg.Tools[0].Invoke(context.Background(), map[string]any{"q": "x"}, nil)
	if res == nil || !res.IsError || !strings.Contains(res.RawText(), "tool_timeout") {
		t.Fatalf("timeout must fail: %+v", res)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("timeout took too long: %v", time.Since(start))
	}
}

func TestHTTPCredentialInjectionAndReservedHeader(t *testing.T) {
	var seenAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": seenAuth == "Bearer secret-token"})
	}))
	t.Cleanup(srv.Close)
	pkg := loadMinimalWorkflowPackage(t, srv.URL, func(decl map[string]any) {
		tools := decl["tools"].([]any)
		tools[0].(map[string]any)["http"] = map[string]any{
			"credential": map[string]any{"connection": "echo", "name": "token", "header": "Authorization", "prefix": "Bearer "},
		}
	})
	resolver := func(ctx context.Context, connection, name string) (string, error) {
		if connection != "echo" || name != "token" {
			return "", fail("credential_missing", "bad key")
		}
		return "secret-token", nil
	}
	res := pkg.Tools[0].Invoke(context.Background(), map[string]any{"q": "x"}, resolver)
	if res == nil || res.IsError {
		t.Fatalf("credential call failed: %+v", res)
	}
	if seenAuth != "Bearer secret-token" || !strings.Contains(res.RawText(), `"ok":true`) {
		t.Fatalf("credential header not injected: auth=%q res=%s", seenAuth, res.RawText())
	}
	missing := pkg.Tools[0].Invoke(context.Background(), map[string]any{"q": "x"}, nil)
	if missing == nil || !missing.IsError || !strings.Contains(missing.RawText(), "credential_missing") {
		t.Fatalf("missing credential must fail: %+v", missing)
	}
	headerWorkflow := "name: echo\nsteps:\n  - name: call\n    endpoint: test__GET__echo\n    inputs:\n      headers:\n        Authorization: \"leak\"\n"
	dir, raw := writeIRPackage(t, minimalSpec(srv.URL, paramsMap(endpoint("GET", "/echo", nil, nil))), nil, map[string]string{"echo.yaml": headerWorkflow}, baseDecl(srv.URL, toolDecl("test.echo", "workflow", "echo", "S1", "read_only")))
	pkg3, err := LoadPackage(dir, raw, Options{})
	if err != nil {
		t.Fatal(err)
	}
	res2 := pkg3.Tools[0].Invoke(context.Background(), map[string]any{}, nil)
	if res2 == nil || !res2.IsError || !strings.Contains(res2.RawText(), "reserved header") {
		t.Fatalf("reserved auth header must fail: %+v", res2)
	}
}
