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

func simpleCallWorkflow(name, endpointID string) string {
	return "name: " + name + "\nsteps:\n  - name: call\n    endpoint: " + endpointID + "\n"
}

func decodeResultMap(t *testing.T, res interface{ RawText() string }) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(res.RawText()), &out); err != nil {
		t.Fatalf("decode result map: %v text=%s", err, res.RawText())
	}
	return out
}

func loadResponseCases(t *testing.T) (*Package, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/text":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("plain text body"))
		case "/badjson":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{not json"))
		case "/empty":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
		case "/null":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("null"))
		case "/nocontent":
			w.WriteHeader(http.StatusNoContent)
		case "/notmodified":
			w.WriteHeader(http.StatusNotModified)
		case "/head":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	eps := []map[string]any{
		endpoint("GET", "/text", nil, nil),
		endpoint("GET", "/badjson", nil, nil),
		endpoint("GET", "/empty", nil, nil),
		endpoint("GET", "/null", nil, nil),
		endpoint("GET", "/nocontent", nil, nil),
		endpoint("GET", "/notmodified", nil, nil),
		endpoint("HEAD", "/head", nil, nil),
	}
	spec := minimalSpec(srv.URL, paramsMap(eps...))
	wfs := map[string]string{
		"text.yaml":        simpleCallWorkflow("text", "test__GET__text"),
		"badjson.yaml":     simpleCallWorkflow("badjson", "test__GET__badjson"),
		"empty.yaml":       simpleCallWorkflow("empty", "test__GET__empty"),
		"nullbody.yaml":    simpleCallWorkflow("nullbody", "test__GET__null"),
		"nocontent.yaml":   simpleCallWorkflow("nocontent", "test__GET__nocontent"),
		"notmodified.yaml": simpleCallWorkflow("notmodified", "test__GET__notmodified"),
		"head.yaml":        simpleCallWorkflow("head", "test__HEAD__head"),
	}
	tools := []any{
		toolDecl("test.text", "workflow", "text", "S1", "read_only"),
		toolDecl("test.badjson", "workflow", "badjson", "S1", "read_only"),
		toolDecl("test.empty", "workflow", "empty", "S1", "read_only"),
		toolDecl("test.null", "workflow", "nullbody", "S1", "read_only"),
		toolDecl("test.nocontent", "workflow", "nocontent", "S1", "read_only"),
		toolDecl("test.notmodified", "workflow", "notmodified", "S1", "read_only"),
		toolDecl("test.head", "workflow", "head", "S1", "read_only"),
	}
	dir, raw := writeIRPackage(t, spec, nil, wfs, baseDecl(srv.URL, tools...))
	pkg, err := LoadPackage(dir, raw, Options{})
	if err != nil {
		t.Fatalf("load response cases: %v", err)
	}
	return pkg, srv
}

func TestHTTPInvalidAndEmptyResponsesFailClosed(t *testing.T) {
	pkg, _ := loadResponseCases(t)
	cases := []struct {
		tool string
		code string
	}{
		{"test.text", "invalid_json_response"},
		{"test.badjson", "invalid_json_response"},
		{"test.empty", "empty_response_body"},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			res := findTool(t, pkg, tc.tool).Invoke(context.Background(), map[string]any{}, nil)
			if res == nil || !res.IsError || !strings.Contains(res.RawText(), tc.code) {
				t.Fatalf("expected %s failure, got %+v", tc.code, res)
			}
			if !strings.HasPrefix(res.RawText(), "ir_error: ") {
				t.Fatalf("error must use stable ir_error prefix: %s", res.RawText())
			}
			if strings.Contains(res.RawText(), "plain text body") {
				t.Fatalf("error must not echo response/params: %s", res.RawText())
			}
		})
	}
}

func TestHTTPJSONNullAndNoBodyAreDistinguishable(t *testing.T) {
	pkg, _ := loadResponseCases(t)
	nullRes := findTool(t, pkg, "test.null").Invoke(context.Background(), map[string]any{}, nil)
	if nullRes == nil || nullRes.IsError {
		t.Fatalf("json null literal must parse successfully: %+v", nullRes)
	}
	nullMap := decodeResultMap(t, nullRes)
	nullSteps := nullMap["steps"].([]any)
	nullStep := nullSteps[0].(map[string]any)
	if nullStep["body_present"] != true || nullStep["body"] != nil || nullMap["outputs_present"] != true {
		t.Fatalf("json null must be marked present: %+v", nullMap)
	}
	for _, name := range []string{"test.nocontent", "test.head"} {
		t.Run(name, func(t *testing.T) {
			res := findTool(t, pkg, name).Invoke(context.Background(), map[string]any{}, nil)
			if res == nil || res.IsError {
				t.Fatalf("no-body HTTP response should succeed: %+v", res)
			}
			m := decodeResultMap(t, res)
			steps := m["steps"].([]any)
			step := steps[0].(map[string]any)
			if step["body_present"] != false || step["body"] != nil || m["outputs_present"] != false {
				t.Fatalf("no-body response must be marked absent: %+v", m)
			}
		})
	}
	t.Run("test.notmodified", func(t *testing.T) {
		res := findTool(t, pkg, "test.notmodified").Invoke(context.Background(), map[string]any{}, nil)
		if res == nil || !res.IsError || !strings.Contains(res.RawText(), "workflow_step_failed: step \"call\" returned 304") {
			t.Fatalf("3xx response must fail with status: %+v", res)
		}
	})
}

func TestHTTPNoBodyStepReferenceFailsExplicitly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nocontent":
			w.WriteHeader(http.StatusNoContent)
		case "/second":
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	eps := []map[string]any{endpoint("GET", "/nocontent", nil, nil), endpoint("GET", "/second", nil, nil)}
	wf := "name: ref\nsteps:\n  - name: s1\n    endpoint: test__GET__nocontent\n  - name: s2\n    endpoint: test__GET__second\n    inputs:\n      query:\n        q: \"$steps.s1.response.body.value\"\n"
	decl := baseDecl(srv.URL, toolDecl("test.ref", "workflow", "ref", "S1", "read_only"))
	dir, raw := writeIRPackage(t, minimalSpec(srv.URL, paramsMap(eps...)), nil, map[string]string{"ref.yaml": wf}, decl)
	pkg, err := LoadPackage(dir, raw, Options{})
	if err != nil {
		t.Fatal(err)
	}
	res := findTool(t, pkg, "test.ref").Invoke(context.Background(), map[string]any{}, nil)
	if res == nil || !res.IsError || !strings.Contains(res.RawText(), "response has no body") {
		t.Fatalf("referencing no-body step must fail explicitly: %+v", res)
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
