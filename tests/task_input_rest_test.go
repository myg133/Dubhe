package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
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

func TestR15TaskInputRESTSemantics(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "r15-input.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	state := orchestration.NewStateStore(st)
	au := audit.New(st)
	type signal struct {
		taskID string
		text   string
		actor  string
	}
	var mu sync.Mutex
	var signals []signal
	signalFn := func(ctx context.Context, taskID, text, actor string) error {
		mu.Lock()
		signals = append(signals, signal{taskID: taskID, text: text, actor: actor})
		mu.Unlock()
		_, uerr := state.UpdateTask(taskID, func(ts *orchestration.TaskState) error {
			if ts.Status == orchestration.TaskWaitingInput {
				ts.Status = orchestration.TaskPlanning
				ts.WaitingPrompt = ""
			}
			return nil
		})
		return uerr
	}
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	reg := registry.New()
	gov := governance.New(cfg, kp, st, au, reg)
	svc := hub.NewService(hub.Deps{Cfg: cfg, Gov: gov, State: state, Audit: au, Store: st, Reg: reg, SignalInput: signalFn})
	task := &orchestration.TaskState{
		TaskID: "task-r15-wait", RunID: "run-1", WorkflowID: "wf-r15-wait", Status: orchestration.TaskWaitingInput,
		DeptID: "it-ops", Requester: "alice", MaxSensitivity: "S1", WaitingPrompt: "请确认操作范围", Steps: []*orchestration.StepState{},
	}
	if err := state.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	backend := &r15TokenBackend{Service: svc, tokens: map[string]hub.Identity{
		"alice-token": {Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1", JTI: "jti-r15-alice"},
		"bob-token":   {Subject: "bob", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1", JTI: "jti-r15-bob"},
		"ops-token":   {Subject: "ops", DeptID: "platform", Roles: []string{"platform_ops"}, MaxSensitivity: "S3", JTI: "jti-r15-ops"},
	}}
	srv := northbound.NewServer(northbound.Options{Backend: backend, MaxMessageBytes: 4096, PollInterval: 20 * time.Millisecond, UploadDir: t.TempDir()})
	ts := httptest.NewServer(srv)
	t.Cleanup(func() {
		ts.Close()
		srv.Stop()
	})
	base := ts.URL
	reset := func(status string) {
		t.Helper()
		if _, err := state.UpdateTask("task-r15-wait", func(ts *orchestration.TaskState) error {
			ts.Status = status
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	signalCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(signals)
	}
	lastSignal := func() signal {
		mu.Lock()
		defer mu.Unlock()
		if len(signals) == 0 {
			t.Fatalf("no signal captured")
		}
		return signals[len(signals)-1]
	}
	body, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "", map[string]any{"kind": "clarification_answer", "data": "x"})
	if status != http.StatusUnauthorized || body["code"] != hub.CodeAuthInvalid {
		t.Fatalf("missing token must be 401: status=%d body=%v", status, body)
	}
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "alice-token", map[string]any{"kind": "unknown_kind"})
	if status != http.StatusBadRequest || body["code"] != hub.CodeUnsupportedType {
		t.Fatalf("unknown kind must be 400: status=%d body=%v", status, body)
	}
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "alice-token", map[string]any{"kind": "selection"})
	if status != http.StatusOK || body["status"] != "accepted" {
		t.Fatalf("selection without data follows ws semantics: status=%d body=%v", status, body)
	}
	mu.Lock()
	signals = nil
	mu.Unlock()
	reset(orchestration.TaskWaitingInput)
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-missing/input", "alice-token", map[string]any{"kind": "clarification_answer", "data": "x"})
	if status != http.StatusNotFound || body["code"] != hub.CodeTaskNotFound {
		t.Fatalf("missing task must be 404: status=%d body=%v", status, body)
	}
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "bob-token", map[string]any{"kind": "clarification_answer", "data": "x"})
	if status != http.StatusForbidden || body["code"] != hub.CodeForbidden {
		t.Fatalf("non-requester without ops role must be 403: status=%d body=%v", status, body)
	}
	if signalCount() != 0 {
		t.Fatalf("forbidden input must not signal workflow: %v", signals)
	}
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "alice-token", map[string]any{
		"kind": "clarification_answer", "ref": "ignored-ref", "data": "请只做主机状态检查",
	})
	if status != http.StatusOK || body["ref"] != "task-r15-wait" || body["kind"] != "clarification_answer" || body["status"] != "accepted" {
		t.Fatalf("clarification_answer failed: status=%d body=%v", status, body)
	}
	sig := lastSignal()
	if sig.taskID != "task-r15-wait" || sig.text != "请只做主机状态检查" || sig.actor != "alice" {
		t.Fatalf("clarification signal unexpected: %+v", sig)
	}
	taskNow, ok, err := state.GetTask("task-r15-wait")
	gotStatus := ""
	if taskNow != nil {
		gotStatus = taskNow.Status
	}
	if err != nil || !ok || gotStatus != orchestration.TaskPlanning {
		t.Fatalf("waiting_input task not resumed after input: ok=%v status=%q err=%v", ok, gotStatus, err)
	}
	reset(orchestration.TaskWaitingInput)
	body, status = restCall(t, base, nil, http.MethodPost, "/tasks/task-r15-wait/input", "alice-token", map[string]any{
		"kind": "selection", "data": map[string]any{"text": "选项A"},
	})
	if status != http.StatusOK || body["kind"] != "selection" || body["status"] != "accepted" {
		t.Fatalf("selection via root alias failed: status=%d body=%v", status, body)
	}
	sig = lastSignal()
	if sig.text != "选项A" || sig.actor != "alice" {
		t.Fatalf("selection signal unexpected: %+v", sig)
	}
	reset(orchestration.TaskWaitingInput)
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "ops-token", map[string]any{
		"kind": "clarification_answer", "data": "ops confirms",
	})
	if status != http.StatusOK || body["status"] != "accepted" {
		t.Fatalf("ops role input failed: status=%d body=%v", status, body)
	}
	sig = lastSignal()
	if sig.actor != "ops" || sig.text != "ops confirms" {
		t.Fatalf("ops signal unexpected: %+v", sig)
	}
	beforeCount := signalCount()
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "alice-token", map[string]any{
		"kind": "upload", "data": map[string]any{"attachment_ref": "att-r15"},
	})
	if status != http.StatusOK || body["kind"] != "upload" || body["status"] != "accepted" || signalCount() != beforeCount {
		t.Fatalf("upload kind parity failed: status=%d body=%v signals=%d", status, body, signalCount())
	}
	body, status = restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "alice-token", map[string]any{
		"kind": "takeover_request",
	})
	if status != http.StatusForbidden || body["code"] != hub.CodeTakeoverForbidden {
		t.Fatalf("takeover_request without role must be 403: status=%d body=%v", status, body)
	}
	reset(orchestration.TaskWaitingInput)
	mu.Lock()
	signals = nil
	mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	wsClient := mustDialClient(t, base, nil, "alice-token", fullCaps())
	wsRes, herr := wsClient.SensoryInput(ctx, hub.SensoryInputRequest{Ref: "task-r15-wait", Kind: "selection", Data: map[string]any{"text": "WS-A"}})
	if herr != nil || wsRes.Status != "accepted" || wsRes.Ref != "task-r15-wait" || wsRes.Kind != "selection" {
		t.Fatalf("ws sensory.input parity failed: %+v %v", wsRes, herr)
	}
	wsSig := lastSignal()
	reset(orchestration.TaskWaitingInput)
	restBody, restStatus := restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "alice-token", map[string]any{
		"kind": "selection", "data": map[string]any{"text": "WS-A"},
	})
	if restStatus != http.StatusOK || restBody["ref"] != wsRes.Ref || restBody["kind"] != wsRes.Kind || restBody["status"] != wsRes.Status {
		t.Fatalf("REST and WS sensory.input results differ: rest=%v status=%d ws=%+v", restBody, restStatus, wsRes)
	}
	restSig := lastSignal()
	if restSig.text != wsSig.text || restSig.actor != wsSig.actor || restSig.taskID != wsSig.taskID {
		t.Fatalf("REST and WS signal differ: rest=%+v ws=%+v", restSig, wsSig)
	}
	_, wsErr := wsClient.SensoryInput(ctx, hub.SensoryInputRequest{Ref: "task-r15-wait", Kind: "unknown_kind"})
	restErrBody, restErrStatus := restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-r15-wait/input", "alice-token", map[string]any{"kind": "unknown_kind"})
	if wsErr == nil || wsErr.Code != hub.CodeUnsupportedType || restErrStatus != http.StatusBadRequest || restErrBody["code"] != wsErr.Code {
		t.Fatalf("REST and WS invalid kind differ: ws=%v rest=%d %v", wsErr, restErrStatus, restErrBody)
	}
	verify, err := au.Verify()
	if err != nil || !verify.Valid {
		t.Fatalf("audit chain invalid after task input: %+v err=%v", verify, err)
	}
	recs, err := au.List(0)
	if err != nil {
		t.Fatal(err)
	}
	foundSensory := false
	for _, rec := range recs {
		if rec.TaskID == "task-r15-wait" && rec.Decision == "sensory_input" {
			foundSensory = true
		}
	}
	if !foundSensory {
		t.Fatalf("sensory_input audit record missing")
	}
}
