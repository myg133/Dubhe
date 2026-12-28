package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/northbound"
	"agentos/shared/sign"
)

func TestCut11TaskListPagination(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "cut11-tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	state := orchestration.NewStateStore(st)
	au := audit.New(st)
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	reg := registry.New()
	gov := governance.New(cfg, kp, st, au, reg)
	svc := hub.NewService(hub.Deps{Cfg: cfg, Gov: gov, State: state, Audit: au, Store: st, Reg: reg})
	for _, task := range []*orchestration.TaskState{
		{TaskID: "task-cut11-a", RunID: "run-1", WorkflowID: "wf-a", Status: orchestration.TaskReceived, DeptID: "it-ops", Requester: "alice", MaxSensitivity: "S1", CreatedAtMs: 1000},
		{TaskID: "task-cut11-b", RunID: "run-1", WorkflowID: "wf-b", Status: orchestration.TaskReceived, DeptID: "it-ops", Requester: "alice", MaxSensitivity: "S1", CreatedAtMs: 2000},
		{TaskID: "task-cut11-c", RunID: "run-1", WorkflowID: "wf-c", Status: orchestration.TaskSucceeded, DeptID: "it-ops", Requester: "alice", MaxSensitivity: "S1", CreatedAtMs: 3000},
		{TaskID: "task-cut11-x", RunID: "run-1", WorkflowID: "wf-x", Status: orchestration.TaskReceived, DeptID: "other-dept", Requester: "carol", MaxSensitivity: "S1", CreatedAtMs: 4000},
	} {
		if err := state.CreateTask(task); err != nil {
			t.Fatal(err)
		}
	}
	backend := &r15TokenBackend{Service: svc, tokens: map[string]hub.Identity{
		"alice-token": {Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1", JTI: "jti-cut11-alice"},
		"ops-token":   {Subject: "ops", DeptID: "platform", Roles: []string{"platform_ops"}, MaxSensitivity: "S3", JTI: "jti-cut11-ops"},
	}}
	srv := northbound.NewServer(northbound.Options{Backend: backend, MaxMessageBytes: 4096, PollInterval: 20 * time.Millisecond, UploadDir: t.TempDir()})
	ts := httptest.NewServer(srv)
	t.Cleanup(func() {
		ts.Close()
		srv.Stop()
	})
	base := ts.URL
	taskIDs := func(body map[string]any) []string {
		t.Helper()
		list, _ := body["tasks"].([]any)
		out := []string{}
		for _, raw := range list {
			m, _ := raw.(map[string]any)
			id, _ := m["task_id"].(string)
			out = append(out, id)
		}
		return out
	}
	expect := func(token, path string, want []string) {
		t.Helper()
		body, status := restCall(t, base, nil, http.MethodGet, path, token, nil)
		if status != http.StatusOK {
			t.Fatalf("%s status %d body=%v", path, status, body)
		}
		got := taskIDs(body)
		if len(got) != len(want) {
			t.Fatalf("%s tasks = %v, want %v", path, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s tasks = %v, want %v", path, got, want)
			}
		}
	}
	expect("alice-token", "/hub/v1/tasks", []string{"task-cut11-a", "task-cut11-b", "task-cut11-c"})
	expect("alice-token", "/hub/v1/tasks?limit=2", []string{"task-cut11-a", "task-cut11-b"})
	expect("alice-token", "/hub/v1/tasks?limit=2&offset=1", []string{"task-cut11-b", "task-cut11-c"})
	expect("alice-token", "/hub/v1/tasks?offset=2", []string{"task-cut11-c"})
	expect("alice-token", "/hub/v1/tasks?limit=1&offset=5", []string{})
	expect("alice-token", "/hub/v1/tasks?limit=0", []string{"task-cut11-a", "task-cut11-b", "task-cut11-c"})
	expect("alice-token", "/hub/v1/tasks?status=received&limit=1&offset=1", []string{"task-cut11-b"})
	expect("alice-token", "/tasks?limit=1&offset=2", []string{"task-cut11-c"})
	expect("ops-token", "/hub/v1/tasks", []string{"task-cut11-a", "task-cut11-b", "task-cut11-c", "task-cut11-x"})
	expect("ops-token", "/hub/v1/tasks?limit=2&offset=1", []string{"task-cut11-b", "task-cut11-c"})
	body, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/tasks?limit=abc", "alice-token", nil)
	if status != http.StatusBadRequest || body["code"] != hub.CodeUnsupportedType {
		t.Fatalf("invalid limit must be 400: %d %v", status, body)
	}
	body, status = restCall(t, base, nil, http.MethodGet, "/hub/v1/tasks?offset=-1", "alice-token", nil)
	if status != http.StatusBadRequest || body["code"] != hub.CodeUnsupportedType {
		t.Fatalf("negative offset must be 400: %d %v", status, body)
	}
}

func TestCut11NotificationsRequiresLiveWSSession(t *testing.T) {
	_, _, stub, tlsCfg, base := newTestHubServer(t, nil)
	seedStubTokens(stub)
	body, status := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications", "alice-token", nil)
	if status != http.StatusNotFound || body["code"] != hub.CodeNotFound || body["message"] != "session not found" {
		t.Fatalf("REST-only notifications must be 404 session not found: %d %v", status, body)
	}
	alice := mustDialClient(t, base, tlsCfg, "alice-token", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	events, latest, herr := alice.Pull(ctx, 0)
	if herr != nil || len(events) != 0 || latest != 0 {
		t.Fatalf("new session pull must be empty: %v latest=%d herr=%v", events, latest, herr)
	}
	body, status = restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?session_id="+alice.SessionID, "alice-token", nil)
	if status != http.StatusOK {
		t.Fatalf("live session notifications status %d %v", status, body)
	}
	if len(asList(body["events"])) != 0 || r04AsInt(body["latest_seq"]) != 0 {
		t.Fatalf("live new session notifications must be empty: %v", body)
	}
	if _, herr := alice.SubmitIntent(ctx, hub.IntentRequest{Text: "cut11 pull queue", IdempotencyKey: "cut11-pull-1"}); herr != nil {
		t.Fatalf("submit intent failed: %v", herr)
	}
	var pulled []northbound.PullEvent
	waitUntil(t, 3*time.Second, "cut11 pull events", func() bool {
		evs, _, perr := alice.Pull(ctx, 0)
		if perr != nil || len(evs) == 0 {
			return false
		}
		pulled = evs
		return true
	})
	body, status = restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?session_id="+alice.SessionID+"&since_seq=0", "alice-token", nil)
	if status != http.StatusOK {
		t.Fatalf("notifications with queue status %d %v", status, body)
	}
	if len(asList(body["events"])) != len(pulled) {
		t.Fatalf("notifications must match session pull queue: %v vs %d", body, len(pulled))
	}
	_ = alice.Close()
	waitUntil(t, 3*time.Second, "session removed after ws close", func() bool {
		b, st := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?session_id="+alice.SessionID, "alice-token", nil)
		return st == http.StatusNotFound && b["code"] == hub.CodeNotFound
	})
}

func TestCut11OnboardingSchemaAndNotes(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "docs", "onboarding", "hub-onboarding.md"))
	if err != nil {
		t.Fatal(err)
	}
	md := string(raw)
	for _, needle := range []string{
		"### 4.1 REST 请求体 schema",
		"### 4.2 行为口径与安全注记",
		"/hub/v1/uploads", "content_base64",
		"/hub/v1/situation/correct",
		"/hub/v1/memories/semantic", "/hub/v1/memories/procedural", "/hub/v1/memories/review", "/hub/v1/memories/correct", "/hub/v1/memories/flows",
		"/hub/v1/approvals/batch", "/hub/v1/unknown/resolve",
		"/hub/v1/estop/release", "/hub/v1/takeover/release",
		"/hub/v1/oob/approval/{id}", "/hub/v1/adapters/im/webhook",
		"system_catalog", "ownership", "relationship", "terminology", "reviewed_preference", "reviewed_rule", "conclusion_summary",
		"`observation`", "`not_executed`", "`approval_decision`", "`personal`", "`dept`", "`global`",
		"`executed`", "session not found", "chain.count", "out_of_band_url",
		"`limit`", "`offset`",
	} {
		if !strings.Contains(md, needle) {
			t.Fatalf("onboarding markdown missing %q", needle)
		}
	}
	jsonRaw, err := os.ReadFile(filepath.Join("..", "docs", "onboarding", "hub-onboarding.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(jsonRaw, &doc); err != nil {
		t.Fatal(err)
	}
	schemas, _ := doc["request_schemas"].([]any)
	if len(schemas) != 15 {
		t.Fatalf("request_schemas count %d, want 15", len(schemas))
	}
	eps := map[string]bool{}
	for _, rawSchema := range schemas {
		m, _ := rawSchema.(map[string]any)
		if m == nil || strAny(m["fields"]) == "" || strAny(m["constraints"]) == "" || m["example"] == nil {
			t.Fatalf("request schema incomplete: %v", rawSchema)
		}
		for _, rawEP := range asList(m["endpoints"]) {
			eps[strAny(rawEP)] = true
		}
	}
	for _, need := range []string{
		"POST /hub/v1/uploads", "POST /hub/v1/situation/correct",
		"POST /hub/v1/memories/semantic", "POST /hub/v1/memories/procedural", "POST /hub/v1/memories/review",
		"POST /hub/v1/memories/correct", "POST /hub/v1/memories/flows",
		"POST /hub/v1/approvals/batch", "POST /hub/v1/unknown/resolve",
		"POST /hub/v1/estop", "POST /hub/v1/estop/release",
		"POST /hub/v1/takeover", "POST /hub/v1/takeover/release",
		"POST /hub/v1/oob/approval/{id}", "POST /hub/v1/adapters/im/webhook",
		"POST /hub/v1/tasks/{id}/readonly-check", "POST /hub/v1/approvals/{id}/break_glass",
	} {
		if !eps[need] {
			t.Fatalf("request_schemas missing endpoint %q", need)
		}
	}
	notes, _ := doc["behavior_notes"].(map[string]any)
	for _, key := range []string{"notifications_pull", "subscription_pull_vs_events", "tasks_pagination", "audit_visibility", "approval_ticket_security"} {
		if notes == nil || strAny(notes[key]) == "" {
			t.Fatalf("behavior_notes missing %q: %v", key, notes)
		}
	}
}
