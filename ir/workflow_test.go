package ir

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type orderRecorder struct {
	mu    sync.Mutex
	order []string
}

func (o *orderRecorder) add(v string) {
	o.mu.Lock()
	o.order = append(o.order, v)
	o.mu.Unlock()
}

func (o *orderRecorder) list() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.order...)
}

func TestWorkflowDAGOrderAndArrayOrder(t *testing.T) {
	rec := &orderRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		rec.add(q)
		_ = json.NewEncoder(w).Encode(map[string]any{"q": q})
	}))
	t.Cleanup(srv.Close)
	spec := minimalSpec(srv.URL, paramsMap(endpoint("GET", "/echo", nil, nil)))
	dagYAML := "name: dag\ninputs:\n  - name: q\n    type: string\nsteps:\n  - name: last\n    endpoint: test__GET__echo\n    depends_on: [first, second]\n    inputs:\n      query:\n        q: \"$input.q\"\n  - name: first\n    endpoint: test__GET__echo\n    inputs:\n      query:\n        q: first\n  - name: second\n    endpoint: test__GET__echo\n    inputs:\n      query:\n        q: second\n"
	arrayYAML := "name: array\nsteps:\n  - name: first\n    endpoint: test__GET__echo\n    inputs:\n      query:\n        q: one\n  - name: second\n    endpoint: test__GET__echo\n    inputs:\n      query:\n        q: two\n"
	declMap := baseDecl(srv.URL, toolDecl("test.dag", "workflow", "dag", "S1", "read_only"), toolDecl("test.array", "workflow", "array", "S1", "read_only"))
	dir, raw := writeIRPackage(t, spec, nil, map[string]string{"dag.yaml": dagYAML, "array.yaml": arrayYAML}, declMap)
	pkg, err := LoadPackage(dir, raw, Options{})
	if err != nil {
		t.Fatal(err)
	}
	dagTool := findTool(t, pkg, "test.dag")
	res := dagTool.Invoke(context.Background(), map[string]any{"q": "last"}, nil)
	if res == nil || res.IsError {
		t.Fatalf("dag run failed: %+v", res)
	}
	got := strings.Join(rec.list(), ",")
	if got != "second,first,last" {
		t.Fatalf("dag order mismatch: %s", got)
	}
	rec.mu.Lock()
	rec.order = nil
	rec.mu.Unlock()
	arrTool := findTool(t, pkg, "test.array")
	res = arrTool.Invoke(context.Background(), map[string]any{}, nil)
	if res == nil || res.IsError {
		t.Fatalf("array run failed: %+v", res)
	}
	if got := strings.Join(rec.list(), ","); got != "one,two" {
		t.Fatalf("array order mismatch: %s", got)
	}
}

func TestWorkflowFailureStopsAndValidatesInputs(t *testing.T) {
	var calls sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Store(r.URL.Path, true)
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
			return
		}
		if r.URL.Path == "/empty" {
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	spec := minimalSpec(srv.URL, paramsMap(
		endpoint("GET", "/fail", nil, nil), endpoint("GET", "/ok", nil, nil), endpoint("GET", "/empty", nil, nil),
	))
	failYAML := "name: fails\nsteps:\n  - name: s1\n    endpoint: test__GET__fail\n  - name: s2\n    endpoint: test__GET__ok\n"
	missingPathYAML := "name: missingpath\nsteps:\n  - name: s1\n    endpoint: test__GET__empty\n  - name: s2\n    endpoint: test__GET__echo\n    inputs:\n      path_params:\n        id: \"$steps.s1.response.body.missing\"\n"
	_ = missingPathYAML
	missingStepYAML := "name: missingstep\nsteps:\n  - name: s1\n    endpoint: test__GET__empty\n  - name: s2\n    endpoint: test__GET__ok\n    inputs:\n      query:\n        q: \"$steps.s1.response.body.id\"\n"
	declMap := baseDecl(srv.URL, toolDecl("test.fails", "workflow", "fails", "S1", "read_only"), toolDecl("test.missing", "workflow", "missingstep", "S1", "read_only"), toolDecl("test.echo", "workflow", "echo", "S1", "read_only"))
	dir, raw := writeIRPackage(t, spec, nil, map[string]string{"fails.yaml": failYAML, "missing.yaml": missingStepYAML, "echo.yaml": workflowQueryFile("echo", "test__GET__ok")}, declMap)
	pkg, err := LoadPackage(dir, raw, Options{})
	if err != nil {
		t.Fatal(err)
	}
	res := findTool(t, pkg, "test.fails").Invoke(context.Background(), map[string]any{}, nil)
	if res == nil || !res.IsError || !strings.Contains(res.RawText(), "workflow_step_failed") || !strings.Contains(res.RawText(), "500") {
		t.Fatalf("4xx/5xx step must fail: %+v", res)
	}
	if _, ok := calls.Load("/ok"); ok {
		t.Fatal("workflow continued after failed step")
	}
	missing := findTool(t, pkg, "test.missing").Invoke(context.Background(), map[string]any{}, nil)
	if missing == nil || !missing.IsError || !strings.Contains(missing.RawText(), "workflow_input_invalid") {
		t.Fatalf("missing step path must fail: %+v", missing)
	}
	invalidInput := findTool(t, pkg, "test.echo").Invoke(context.Background(), map[string]any{}, nil)
	if invalidInput == nil || !invalidInput.IsError || !strings.Contains(invalidInput.RawText(), "invalid_params") {
		t.Fatalf("missing required input must fail: %+v", invalidInput)
	}
}

func TestWorkflowFailureStatusDeterminesClassification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/html404":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("<html><body>not found page</body></html>"))
		case "/text500":
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("upstream failure text"))
		case "/empty404":
			w.WriteHeader(http.StatusNotFound)
		case "/empty500":
			w.WriteHeader(http.StatusInternalServerError)
		case "/text302":
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusFound)
			_, _ = w.Write([]byte("moved body"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	cases := []struct {
		name   string
		path   string
		status int
		body   string
	}{
		{"html404", "/html404", 404, "not found page"},
		{"text500", "/text500", 500, "upstream failure text"},
		{"empty404", "/empty404", 404, ""},
		{"empty500", "/empty500", 500, ""},
		{"text302", "/text302", 302, "moved body"},
	}
	eps := []map[string]any{}
	wfs := map[string]string{}
	tools := []any{}
	for _, tc := range cases {
		ep := endpoint("GET", tc.path, nil, nil)
		eps = append(eps, ep)
		wfs[tc.name+".yaml"] = simpleCallWorkflow(tc.name, ep["id"].(string))
		tools = append(tools, toolDecl("test."+tc.name, "workflow", tc.name, "S1", "read_only"))
	}
	dir, raw := writeIRPackage(t, minimalSpec(srv.URL, paramsMap(eps...)), nil, wfs, baseDecl(srv.URL, tools...))
	pkg, err := LoadPackage(dir, raw, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := findTool(t, pkg, "test."+tc.name).Invoke(context.Background(), map[string]any{}, nil)
			if res == nil || !res.IsError {
				t.Fatalf("failure status must fail: %+v", res)
			}
			want := "workflow_step_failed: step \"call\" returned " + strconv.Itoa(tc.status)
			if !strings.Contains(res.RawText(), want) {
				t.Fatalf("expected %q, got %s", want, res.RawText())
			}
			if strings.Contains(res.RawText(), "invalid_json_response") || strings.Contains(res.RawText(), "empty_response_body") {
				t.Fatalf("body parsing must not override status classification: %s", res.RawText())
			}
			if tc.body != "" && strings.Contains(res.RawText(), tc.body) {
				t.Fatalf("error must not leak response body: %s", res.RawText())
			}
		})
	}
}

func TestWorkflowValidationRejectsCyclesBudgetsAndBoundedForbidden(t *testing.T) {
	spec := minimalSpec("http://127.0.0.1:1", paramsMap(endpoint("GET", "/echo", nil, nil)))
	cycleYAML := "name: cyc\nsteps:\n  - name: a\n    endpoint: test__GET__echo\n    depends_on: [b]\n  - name: b\n    endpoint: test__GET__echo\n    depends_on: [a]\n"
	declMap := baseDecl("http://127.0.0.1:1", toolDecl("test.cyc", "workflow", "cyc", "S1", "read_only"))
	dir, raw := writeIRPackage(t, spec, nil, map[string]string{"cyc.yaml": cycleYAML}, declMap)
	if _, err := LoadPackage(dir, raw, Options{}); err == nil || ErrorCategory(err) != "workflow" || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("cycle must reject: %v", err)
	}
	twoStepYAML := "name: two\nsteps:\n  - name: a\n    endpoint: test__GET__echo\n  - name: b\n    endpoint: test__GET__echo\n"
	declMap = baseDecl("http://127.0.0.1:1", toolDecl("test.two", "workflow", "two", "S1", "read_only"))
	declMap["tools"].([]any)[0].(map[string]any)["workflow"] = map[string]any{"max_steps": 1}
	dir, raw = writeIRPackage(t, spec, nil, map[string]string{"two.yaml": twoStepYAML}, declMap)
	if _, err := LoadPackage(dir, raw, Options{}); err == nil || ErrorCategory(err) != "workflow" {
		t.Fatalf("max_steps exceed must reject: %v", err)
	}
	boundedDecl := baseDecl("http://127.0.0.1:1", toolDecl("test.two", "workflow", "two", "S3", "reversible_write"))
	boundedDecl["tools"].([]any)[0].(map[string]any)["workflow"] = map[string]any{"bounded_execution": true}
	dir, raw = writeIRPackage(t, spec, nil, map[string]string{"two.yaml": twoStepYAML}, boundedDecl)
	if _, err := LoadPackage(dir, raw, Options{}); err == nil || ErrorCategory(err) != "workflow" || !strings.Contains(err.Error(), "S3") {
		t.Fatalf("bounded S3 must reject: %v", err)
	}
	irrevDecl := baseDecl("http://127.0.0.1:1", toolDecl("test.two", "workflow", "two", "S2", "irreversible_write"))
	irrevDecl["tools"].([]any)[0].(map[string]any)["workflow"] = map[string]any{"bounded_execution": true}
	dir, raw = writeIRPackage(t, spec, nil, map[string]string{"two.yaml": twoStepYAML}, irrevDecl)
	if _, err := LoadPackage(dir, raw, Options{}); err == nil || ErrorCategory(err) != "workflow" || !strings.Contains(err.Error(), "irreversible") {
		t.Fatalf("bounded irreversible must reject: %v", err)
	}
}

func TestWorkflowTimeBudget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(300 * time.Millisecond):
			_, _ = w.Write([]byte(`{"ok":true}`))
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	spec := minimalSpec(srv.URL, paramsMap(endpoint("GET", "/slow", nil, nil)))
	slowYAML := "name: slow\nsteps:\n  - name: a\n    endpoint: test__GET__slow\n  - name: b\n    endpoint: test__GET__slow\n"
	declMap := baseDecl(srv.URL, toolDecl("test.slow", "workflow", "slow", "S1", "read_only"))
	declMap["tools"].([]any)[0].(map[string]any)["workflow"] = map[string]any{"time_budget_ms": 80}
	dir, raw := writeIRPackage(t, spec, nil, map[string]string{"slow.yaml": slowYAML}, declMap)
	pkg, err := LoadPackage(dir, raw, Options{})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	res := pkg.Tools[0].Invoke(context.Background(), map[string]any{}, nil)
	if res == nil || !res.IsError || !strings.Contains(res.RawText(), "tool_timeout") {
		t.Fatalf("time budget must fail: %+v", res)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("time budget took too long: %v", time.Since(start))
	}
}
