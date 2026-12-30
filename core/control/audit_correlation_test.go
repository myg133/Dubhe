package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/orchestration"
	"agentos/core/store"
	"agentos/shared/federation"
)

func TestControlAuditCorrelationIncludesTaskScopedRecordsAndTasks(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "audit-correlation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	au := audit.New(st)
	state := orchestration.NewStateStore(st)
	corr := "fcor-0123456789abcdef01234567"
	origin := &federation.OriginTaskRef{
		CoreID: "core-cabin1", TaskID: "task-origin-1", RunID: "run-1", StepID: "step-1",
		IdempotencyKey: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	if err := state.CreateTask(&orchestration.TaskState{
		TaskID: "task-corr-1", Status: orchestration.TaskSucceeded, Requester: "bridge:bridge-core-cabin1", DeptID: "it-ops",
		Federation: &federation.TaskContext{CorrelationID: corr, RootCoreID: "core-cabin1", OriginTaskRef: origin, HopIndex: 1, MaxHops: 1},
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.CreateTask(&orchestration.TaskState{TaskID: "task-local-1", Status: orchestration.TaskSucceeded, Requester: "user/other", DeptID: "it-ops"}); err != nil {
		t.Fatal(err)
	}
	for _, rec := range []audit.Record{
		{EventType: audit.TypeIntent, TaskID: "task-corr-1", Decision: "task_created", RequesterID: "user/alice"},
		{EventType: audit.TypeAdmin, Decision: "bridge_delegation_sent", CorrelationID: corr},
		{EventType: audit.TypeIntent, TaskID: "task-local-1", Decision: "task_created", RequesterID: "user/other"},
		{EventType: audit.TypeAdmin, Decision: "other_correlation", CorrelationID: "fcor-aaaaaaaaaaaaaaaaaaaaaaaa"},
	} {
		if _, err := au.Append(rec); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("AGENTOS_TEST_CONTROL_TOKEN", "test-control-token")
	srv, err := New(Deps{Cfg: &config.Config{AdminTokenEnv: "AGENTOS_TEST_CONTROL_TOKEN"}, Audit: au, State: state})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/audit?limit=200&correlation_id="+corr, nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("X-Admin-Token", "test-control-token")
	resp := httptest.NewRecorder()
	srv.Handler().ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("control audit status=%d body=%s", resp.Code, resp.Body.String())
	}
	body := map[string]any{}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["correlation_id"] != corr {
		t.Fatalf("correlation_id unexpected: %v", body["correlation_id"])
	}
	records, _ := body["records"].([]any)
	if len(records) != 2 || body["count"] != float64(2) {
		t.Fatalf("correlation records unexpected: count=%v records=%v", body["count"], records)
	}
	decisions := map[string]bool{}
	for _, item := range records {
		rec, _ := item.(map[string]any)
		decisions[rec["decision"].(string)] = true
	}
	if !decisions["task_created"] || !decisions["bridge_delegation_sent"] || decisions["other_correlation"] {
		t.Fatalf("correlation record selection unexpected: %v", decisions)
	}
	tasks, _ := body["tasks"].([]any)
	if len(tasks) != 1 {
		t.Fatalf("correlation tasks unexpected: %v", body["tasks"])
	}
	task, _ := tasks[0].(map[string]any)
	if task["task_id"] != "task-corr-1" || task["status"] != orchestration.TaskSucceeded || task["requester"] != "bridge:bridge-core-cabin1" ||
		task["dept_id"] != "it-ops" || task["correlation_id"] != corr {
		t.Fatalf("correlation task summary unexpected: %v", task)
	}
	fed, _ := task["federation"].(map[string]any)
	if fed == nil || fed["correlation_id"] != corr || fed["root_core_id"] != "core-cabin1" {
		t.Fatalf("correlation task federation summary unexpected: %v", task["federation"])
	}
	chain, _ := body["chain"].(map[string]any)
	if chain == nil || chain["valid"] != true {
		t.Fatalf("correlation audit chain unexpected: %v", body["chain"])
	}
}
