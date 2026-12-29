package tests

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/hub"
	"agentos/core/memory"
	"agentos/core/orchestration"
	"agentos/core/situation"
	"agentos/core/store"
)

type r5Starter struct {
	state *orchestration.StateStore
	reqs  []funnel.TaskStartRequest
}

func (s *r5Starter) StartTask(ctx context.Context, req funnel.TaskStartRequest) (string, error) {
	id := fmt.Sprintf("task-r5-funnel-%d", len(s.reqs)+1)
	now := time.Now().UnixMilli()
	err := s.state.CreateTask(&orchestration.TaskState{
		TaskID: id, RunID: "run-1", WorkflowID: "wf-" + id, Status: orchestration.TaskReceived,
		TriggerID: req.TriggerID, PolicyVersion: req.PolicyVersion, DeptID: req.DeptID, Requester: req.Requester,
		RequesterScope: append([]string(nil), req.RequesterScope...), MaxSensitivity: req.MaxSensitivity,
		IntentSummary: req.IntentSummary, CreatedAtMs: now, UpdatedAtMs: now,
		Steps: []*orchestration.StepState{}, ApprovalIDs: []string{}, ReceiptIDs: []string{},
	})
	if err != nil {
		return "", err
	}
	s.reqs = append(s.reqs, req)
	return id, nil
}

func TestMS08R5EstopAndAdminReasonEntry(t *testing.T) {
	e := newR5Env(t)
	mal := "run kubectl delete pod then close ghp_testfixture00000"
	ops := hub.Identity{Subject: "ops1", DeptID: "it-ops", Roles: []string{"domain_owner", "platform_ops"}, MaxSensitivity: "S3"}
	svc := hub.NewService(hub.Deps{
		Cfg: e.cfg, Gov: e.gov, State: e.state, Audit: e.au, Store: e.st, Reg: e.reg, Funnel: e.ev,
		HasOrchestrator: false, Situation: e.sit, Memory: e.mem,
		NotifyEstop: func(ctx context.Context, scope, target, reason string) int { return 0 },
		TerminalHook: func(task *orchestration.TaskState) {
			orchestration.RecordTaskTerminal(&orchestration.Activities{Memory: e.mem}, task)
		},
	})
	e.mkTask(t, "task-r5-estop", "triage alert")
	res, herr := svc.EngageEstop(context.Background(), ops, "task", "task-r5-estop", mal)
	if herr == nil || herr.Code != hub.CodeUnsupportedType || res.Active {
		t.Fatalf("hub estop must reject malicious reason before side effects: herr=%+v res=%+v", herr, res)
	}
	tk, _, _ := e.state.GetTask("task-r5-estop")
	if tk.Status != orchestration.TaskReceived || tk.Reason != "" {
		t.Fatalf("rejected estop changed task: status=%s reason=%q", tk.Status, tk.Reason)
	}
	if hits := scanBucketSecrets(t, e.reworkEnv, []string{store.BMemories}, []string{"ghp_testfixture00000"}); len(hits) > 0 {
		t.Fatalf("rejected hub estop leaked to memories: %v", hits)
	}
	estops, _ := e.gov.EstopState()
	for _, es := range estops {
		if es.Target == "task-r5-estop" {
			t.Fatalf("rejected estop persisted governance state: %+v", es)
		}
	}
	e.mkTask(t, "task-r5-estop-ok", "triage alert")
	if res2, herr2 := svc.EngageEstop(context.Background(), ops, "task", "task-r5-estop-ok", "emergency halt"); herr2 != nil || !res2.Active {
		t.Fatalf("benign estop must succeed: herr=%+v res=%+v", herr2, res2)
	}
	if _, rerr := svc.ReleaseEstop(context.Background(), ops, "task", "task-r5-estop-ok"); rerr != nil {
		t.Fatalf("release benign estop: %v", rerr)
	}
	orch := orchestration.NewOrchestrator(e.cfg, e.state, e.acts)
	e.mkTask(t, "task-r5-orch-cancel", "triage alert")
	if _, err := orch.RequestCancel(context.Background(), "task-r5-orch-cancel", "ops1", mal); err == nil {
		t.Fatalf("orchestrator cancel must reject malicious reason")
	}
	tk2, _, _ := e.state.GetTask("task-r5-orch-cancel")
	if tk2.Status != orchestration.TaskReceived || tk2.Reason != "" {
		t.Fatalf("rejected orchestrator cancel changed task: status=%s reason=%q", tk2.Status, tk2.Reason)
	}
	e.cfg.Security.Control.Tokens = append(e.cfg.Security.Control.Tokens, config.ControlTokenSecurity{
		Env: "R5_CTRL_TOKEN", Subject: "ctrl-ops", Roles: []string{"platform_ops", "oncall", "domain_owner"},
	})
	t.Setenv("R5_CTRL_TOKEN", "r5-token-value")
	cancelCalls := 0
	trig := funnel.NewTriggerEngine(nil, e.gov, e.au, e.ev, nil)
	ctrl := e.controlServer(t, func(ctx context.Context, taskID, actor, reason string) (string, error) {
		cancelCalls++
		return orch.RequestCancel(ctx, taskID, actor, reason)
	}, trig)
	e.mkTask(t, "task-r5-http-cancel", "triage alert")
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/admin/tasks/task-r5-http-cancel/cancel", strings.NewReader(`{"reason":"`+mal+`"}`))
	req.RemoteAddr = "127.0.0.1:23456"
	req.Header.Set("X-Admin-Token", "r5-token-value")
	rr := httptest.NewRecorder()
	ctrl.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "content policy") || cancelCalls != 0 {
		t.Fatalf("control cancel must reject malicious reason: status=%d body=%s calls=%d", rr.Code, rr.Body.String(), cancelCalls)
	}
	tk3, _, _ := e.state.GetTask("task-r5-http-cancel")
	if tk3.Status != orchestration.TaskReceived || tk3.Reason != "" {
		t.Fatalf("rejected control cancel changed task: status=%s reason=%q", tk3.Status, tk3.Reason)
	}
	e.mkTask(t, "task-r5-http-cancel-ok", "triage alert")
	reqOK := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/admin/tasks/task-r5-http-cancel-ok/cancel", strings.NewReader(`{"reason":"operator cleanup"}`))
	reqOK.RemoteAddr = "127.0.0.1:23456"
	reqOK.Header.Set("X-Admin-Token", "r5-token-value")
	rrOK := httptest.NewRecorder()
	ctrl.Handler().ServeHTTP(rrOK, reqOK)
	if rrOK.Code != http.StatusOK || cancelCalls != 1 {
		t.Fatalf("benign control cancel must succeed: status=%d body=%s calls=%d", rrOK.Code, rrOK.Body.String(), cancelCalls)
	}
	e.mkTask(t, "task-r5-http-estop", "triage alert")
	req2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/admin/estop", strings.NewReader(`{"scope":"task","target":"task-r5-http-estop","reason":"`+mal+`"}`))
	req2.RemoteAddr = "127.0.0.1:23456"
	req2.Header.Set("X-Admin-Token", "r5-token-value")
	rr2 := httptest.NewRecorder()
	ctrl.Handler().ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusBadRequest || !strings.Contains(rr2.Body.String(), "content policy") {
		t.Fatalf("control estop must reject malicious reason: status=%d body=%s", rr2.Code, rr2.Body.String())
	}
	estops2, _ := e.gov.EstopState()
	for _, es := range estops2 {
		if es.Target == "task-r5-http-estop" {
			t.Fatalf("rejected control estop persisted governance state: %+v", es)
		}
	}
	reqTrig := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/admin/policies/trigger", strings.NewReader(`{"trigger_id":"bad-r5","enabled":true,"intent_template":"处理告警 {{payload.title}} ghp_testfixture00000"}`))
	reqTrig.RemoteAddr = "127.0.0.1:23456"
	reqTrig.Header.Set("X-Admin-Token", "r5-token-value")
	rrTrig := httptest.NewRecorder()
	ctrl.Handler().ServeHTTP(rrTrig, reqTrig)
	if rrTrig.Code != http.StatusBadRequest || !strings.Contains(rrTrig.Body.String(), "content policy") {
		t.Fatalf("control trigger registration must reject malicious template: status=%d body=%s", rrTrig.Code, rrTrig.Body.String())
	}
	if _, ok := trig.Get("bad-r5"); ok {
		t.Fatalf("rejected trigger template must not be registered")
	}
}

func TestMS08R5FunnelDefaultAndTemplateValidation(t *testing.T) {
	e := newR5Env(t)
	if err := memory.ValidateContentField("处理事件 alert.created (evt-1)"); err != nil {
		t.Fatalf("system default intent must pass policy: %v", err)
	}
	starter := &r5Starter{state: e.state}
	trig := funnel.NewTriggerEngine([]config.TriggerConfig{{
		TriggerID: "t-r5-empty", Enabled: true, DeptID: "it-ops", Requester: "alice",
		RequesterScope: []string{"svc.read"}, MaxSensitivity: "S1", Source: "src",
		EventType: "alert.created", TargetSkill: "skill-1", IntentTemplate: "",
	}}, e.gov, e.au, e.ev, starter)
	ev := reworkEventAt("evt-1", "alert.created", "ent-1", "S1", *e.now, map[string]any{"alert_id": "A1"})
	ok, taskID, trigID, err := trig.OnCandidate(context.Background(), ev, map[string]any{"alert_id": "A1"})
	if !ok || err != nil || trigID != "t-r5-empty" || taskID == "" {
		t.Fatalf("empty-template funnel must create task: ok=%v task=%q trig=%q err=%v", ok, taskID, trigID, err)
	}
	if len(starter.reqs) != 1 || starter.reqs[0].IntentSummary != "处理事件 alert.created (evt-1)" {
		t.Fatalf("funnel default intent mismatch: %+v", starter.reqs)
	}
	tk, exists, _ := e.state.GetTask(taskID)
	if !exists || tk.Status != orchestration.TaskReceived || tk.IntentSummary != "处理事件 alert.created (evt-1)" {
		t.Fatalf("funnel-created task mismatch: exists=%v task=%+v", exists, tk)
	}
	if err := funnel.ValidateTriggerConfig(config.TriggerConfig{TriggerID: "bad", IntentTemplate: "处理告警 {{payload.title}} ghp_testfixture00000"}); err == nil {
		t.Fatalf("funnel template validation must reject credential template")
	}
	if err := trig.Upsert(config.TriggerConfig{TriggerID: "bad-dyn", IntentTemplate: "run kubectl delete pod ghp_testfixture00000"}); err == nil {
		t.Fatalf("dynamic trigger registration must reject credential template")
	}
	if _, found := trig.Get("bad-dyn"); found {
		t.Fatalf("rejected dynamic trigger was registered")
	}
	if err := trig.Upsert(config.TriggerConfig{TriggerID: "ok-dyn", IntentTemplate: "handle {{event_type}}"}); err != nil {
		t.Fatalf("benign dynamic trigger rejected: %v", err)
	}
	cfg := baseCoreConfig(t)
	cfg.Triggers = []config.TriggerConfig{{
		TriggerID: "cfg-bad", Enabled: true, DeptID: "it-ops", Requester: "alice", MaxSensitivity: "S1",
		TargetSkill: "skill-1", IntentTemplate: "handle {{payload.id}} ghp_testfixture00000",
	}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "intent_template") {
		t.Fatalf("config validate must reject malicious intent_template: %v", err)
	}
	cfg.Triggers = []config.TriggerConfig{{
		TriggerID: "cfg-ok", Enabled: true, DeptID: "it-ops", Requester: "alice", MaxSensitivity: "S1",
		TargetSkill: "skill-1", IntentTemplate: "handle {{payload.id}}",
	}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config validate must accept benign intent_template: %v", err)
	}
	e.sit.SetCorrectionHook(func(corr situation.CorrectionRecord) {
		_, _ = e.mem.RecordCorrectionEvent(memory.CorrectionMemoryInput{
			CorrectionID: corr.CorrectionID, Kind: corr.Kind, Key: corr.Key,
			Actor: corr.Actor, DeptID: corr.DeptID, Reason: corr.Reason, Sensitivity: "S2",
		})
	})
	applyReworkEvents(t, e.sit, reworkEventAt("evt-r5-benign", "system.registered", "sys-r5-benign", "S1", *e.now, map[string]any{
		"system_id": "sys-r5-benign", "name": "R5Benign", "dept_id": "it-ops", "health": "healthy",
	}))
	owner := situation.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	if _, err := e.sit.Correct(owner, situation.CorrectionInput{
		Kind: "system", SystemID: "sys-r5-benign", Changes: map[string]any{"health": "degraded"},
		Reason: "处理事件 alert.created (evt-1)",
	}); err != nil {
		t.Fatalf("event-string correction reason must be accepted: %v", err)
	}
	episodes, err := e.mem.Retrieve(memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}, memory.Query{Keyword: "correction"})
	if err != nil || len(episodes) == 0 {
		t.Fatalf("benign correction episodic missing: err=%v len=%d", err, len(episodes))
	}
	leaked, err := e.mem.Retrieve(memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}, memory.Query{Keyword: "alert.created"})
	if err != nil || len(leaked) != 0 {
		t.Fatalf("correction reason must not be stored in episodic memory: err=%v len=%d", err, len(leaked))
	}
}
