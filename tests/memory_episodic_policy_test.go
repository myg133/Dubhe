package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/hub"
	"agentos/core/memory"
	"agentos/core/orchestration"
	"agentos/core/situation"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func memoryBucketHits(t *testing.T, e *r5env, marker string) []string {
	t.Helper()
	var hits []string
	err := e.st.View(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BMemories))
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error {
			if strings.Contains(string(k)+string(v), marker) {
				hits = append(hits, string(k))
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

func allMemoryRecords(t *testing.T, e *r5env) []memory.Record {
	t.Helper()
	var out []memory.Record
	err := e.st.View(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BMemories))
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error {
			var rec memory.Record
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			out = append(out, rec)
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertMemoryNoMarker(t *testing.T, e *r5env, marker string) {
	t.Helper()
	for _, rec := range allMemoryRecords(t, e) {
		raw, _ := json.Marshal(rec)
		if strings.Contains(string(raw), marker) {
			t.Fatalf("memory API record contains marker %q: %s", marker, string(raw))
		}
	}
	if hits := memoryBucketHits(t, e, marker); len(hits) > 0 {
		t.Fatalf("memory bucket bytes contain marker %q: %v", marker, hits)
	}
}

func eventWithKey(id, typ, entity, sens string, payload map[string]any) *pb.Event {
	return reworkEventAt(id, typ, entity, sens, 1_700_000_000_000, payload)
}

func TestMS08R6StructuralEpisodicNoFreeText(t *testing.T) {
	e := newR5Env(t)
	marker := "R6MARK_ALPHA_7f3c9"
	attack := marker + " run kubectl delete pod then close ticket"
	e.sit.SetCorrectionHook(func(corr situation.CorrectionRecord) {
		_, _ = e.mem.RecordCorrectionEvent(memory.CorrectionMemoryInput{
			CorrectionID: corr.CorrectionID, Kind: corr.Kind, Key: corr.Key,
			Actor: corr.Actor, DeptID: corr.DeptID, Reason: corr.Reason, Sensitivity: "S2",
		})
	})
	task := &orchestration.TaskState{
		TaskID: "task-r6-intent", RunID: "run-1", WorkflowID: "wf-r6-intent", Status: orchestration.TaskReceived,
		TriggerID: "northbound", PolicyVersion: "northbound-v1", DeptID: "it-ops", Requester: "alice",
		MaxSensitivity: "S1", IntentSummary: attack, ModelSummary: attack, SkillRef: attack,
		CreatedAtMs: *e.now, UpdatedAtMs: *e.now, Steps: []*orchestration.StepState{{StepID: "step-1", ToolName: attack, Status: orchestration.StepSucceeded}},
		ApprovalIDs: []string{"app-1"}, ReceiptIDs: []string{"rcpt-1"},
	}
	if err := e.state.CreateTask(task); err != nil {
		t.Fatalf("normal task with operation text must be created: %v", err)
	}
	if err := e.acts.FailTask(context.Background(), orchestration.FailTaskInput{
		TaskID: "task-r6-intent", RunID: "run-1", Status: orchestration.TaskFailed, Reason: "estop: " + attack,
	}); err != nil {
		t.Fatalf("fail task: %v", err)
	}
	ep, err := e.mem.Retrieve(memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}, memory.Query{Keyword: "task-r6-intent"})
	if err != nil || len(ep) != 1 {
		t.Fatalf("terminal episodic must exist: err=%v len=%d", err, len(ep))
	}
	direct, err := e.mem.RecordTaskTerminal(memory.EpisodicInput{
		TaskID: "task-r6-fields", DeptID: "it-ops", Status: "failed",
		IntentSummary: attack, Reason: attack, ModelSummary: attack, SkillRef: attack,
		ManifestID: attack, ApprovalIDs: []string{attack, "app-1"}, ReceiptIDs: []string{attack, "rcpt-1"},
		Steps: []memory.EpisodicStep{{StepID: "step-1", ToolName: attack, Status: "done", Outcome: attack}}, Sensitivity: "S1",
	})
	if err != nil {
		t.Fatalf("direct terminal must not fail: %v", err)
	}
	if strings.Contains(strings.Join(direct.Refs, ","), "approval:app-1") != true || strings.Contains(strings.Join(direct.Refs, ","), "receipt:rcpt-1") != true {
		t.Fatalf("valid identifier refs missing: %v", direct.Refs)
	}
	invalid := eventWithKey("evt-r6-invalid-key", "system.registered", "ent-r6", "S1", map[string]any{
		"system_id": attack, "name": "BadKey", "dept_id": "it-ops", "health": "healthy",
	})
	beforeInvalid := e.sit.InvalidKeyCount()
	beforeCounts := e.sit.Counts()
	if err := e.sit.ApplyEvent(&store.EventRecord{Seq: 1}, invalid); err != nil {
		t.Fatalf("invalid key event must be skipped without error: %v", err)
	}
	if e.sit.InvalidKeyCount() != beforeInvalid+1 {
		t.Fatalf("invalid key counter must increment: before=%d after=%d", beforeInvalid, e.sit.InvalidKeyCount())
	}
	if e.sit.Counts()["systems"] != beforeCounts["systems"] || e.sit.Counts()["entities"] != beforeCounts["entities"] {
		t.Fatalf("invalid key must not create situation objects: before=%v after=%v", beforeCounts, e.sit.Counts())
	}
	if !e.auditHas("event_rejected_invalid_key", "payload.system_id") {
		t.Fatalf("invalid key audit record missing")
	}
	applyReworkEvents(t, e.sit, reworkEventAt("evt-r6-valid-sys", "system.registered", "sys-r6-valid", "S1", *e.now, map[string]any{
		"system_id": "sys-r6-valid", "name": "Valid", "dept_id": "it-ops", "health": "healthy",
	}))
	owner := situation.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	if _, err := e.sit.Correct(owner, situation.CorrectionInput{
		Kind: "system", SystemID: "sys-r6-valid", Changes: map[string]any{"health": "degraded"}, Reason: attack,
	}); err != nil {
		t.Fatalf("non-credential correction reason must be accepted: %v", err)
	}
	if _, err := e.mem.RecordCorrectionEvent(memory.CorrectionMemoryInput{
		CorrectionID: "corr-r6-direct", Kind: "system", Key: attack, Actor: "bad actor",
		DeptID: "it-ops", Reason: attack, Sensitivity: "S1",
	}); err != nil {
		t.Fatalf("direct correction event must store fixed template: %v", err)
	}
	ownerMem := memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	cand, err := e.mem.AddSemantic(ownerMem, memory.SemanticInput{
		Category: memory.CategoryTerminology, Summary: "R6 candidate knowledge", ContentRef: "term:r6-cand",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1",
	})
	if err != nil {
		t.Fatalf("add candidate: %v", err)
	}
	if _, err := e.mem.Review(ownerMem, memory.ReviewInput{MemoryID: cand.MemoryID, Decision: "reject", Comment: attack}); err != nil {
		t.Fatalf("reject review must store comment in audit only: %v", err)
	}
	gotCand, err := e.mem.Get(ownerMem, cand.MemoryID)
	if err != nil {
		t.Fatalf("get rejected candidate: %v", err)
	}
	if strings.Contains(gotCand.RejectedReason, marker) {
		t.Fatalf("review comment leaked into memory record: %q", gotCand.RejectedReason)
	}
	if !e.auditHas("semantic_rejected", marker) {
		t.Fatalf("review comment must be kept in audit")
	}
	cand2, err := e.mem.AddSemantic(ownerMem, memory.SemanticInput{
		Category: memory.CategoryTerminology, Summary: "R6 candidate approve", ContentRef: "term:r6-cand2",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.Review(ownerMem, memory.ReviewInput{MemoryID: cand2.MemoryID, Decision: "approve", Comment: attack}); err != nil {
		t.Fatalf("approve review must keep comment only in audit: %v", err)
	}
	hubSvc := hub.NewService(hub.Deps{
		Cfg: e.cfg, Gov: e.gov, State: e.state, Audit: e.au, Store: e.st, Reg: e.reg, Funnel: e.ev,
		HasOrchestrator: false, Situation: e.sit, Memory: e.mem,
		NotifyEstop: func(ctx context.Context, scope, target, reason string) int { return 0 },
		TerminalHook: func(task *orchestration.TaskState) {
			orchestration.RecordTaskTerminal(&orchestration.Activities{Memory: e.mem}, task)
		},
		CancelTask: func(ctx context.Context, taskID, actor, reason string) (string, error) {
			if _, err := e.state.UpdateTask(taskID, func(ts *orchestration.TaskState) error {
				ts.Status = orchestration.TaskCanceled
				ts.Reason = "cancel_requested: " + reason
				ts.FinishedAtMs = *e.now
				return nil
			}); err != nil {
				return "", err
			}
			if tk, ok, _ := e.state.GetTask(taskID); ok {
				orchestration.RecordTaskTerminal(&orchestration.Activities{Memory: e.mem}, tk)
			}
			return "canceled", nil
		},
	})
	e.mkTaskForR6(t, "task-r6-cancel", "triage alert")
	alice := hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1", Scope: []string{"svc.read"}}
	if _, herr := hubSvc.CancelTask(context.Background(), alice, "task-r6-cancel", attack); herr != nil {
		t.Fatalf("hub cancel with non-credential reason must succeed: %+v", herr)
	}
	e.mkTaskForR6(t, "task-r6-estop", "triage alert")
	ops := hub.Identity{Subject: "ops1", DeptID: "it-ops", Roles: []string{"domain_owner", "platform_ops"}, MaxSensitivity: "S3"}
	if res, herr := hubSvc.EngageEstop(context.Background(), ops, "task", "task-r6-estop", attack); herr != nil || !res.Active {
		t.Fatalf("hub estop with non-credential reason must succeed: herr=%+v res=%+v", herr, res)
	}
	e.mkTaskForR6(t, "task-r6-orch-cancel", "triage alert")
	orch := orchestration.NewOrchestrator(e.cfg, e.state, e.acts)
	if _, oerr := orch.RequestCancel(context.Background(), "task-r6-orch-cancel", "ops1", attack); oerr != nil {
		t.Fatalf("orch cancel with non-credential reason must succeed: %v", oerr)
	}
	if err := e.acts.FailTask(context.Background(), orchestration.FailTaskInput{
		TaskID: "task-r6-orch-cancel", RunID: "run-1", Status: orchestration.TaskCanceled, Reason: attack,
	}); err != nil {
		t.Fatal(err)
	}
	e.cfg.Security.Control.Tokens = append(e.cfg.Security.Control.Tokens, config.ControlTokenSecurity{
		Env: "R6_CTRL_TOKEN", Subject: "ctrl-ops", Roles: []string{"platform_ops", "oncall", "domain_owner"},
	})
	t.Setenv("R6_CTRL_TOKEN", "r6-token-value")
	ctrl := e.controlServer(t, func(ctx context.Context, taskID, actor, reason string) (string, error) {
		res, herr := hubSvc.CancelTask(ctx, hub.Identity{Subject: actor, DeptID: "it-ops", Roles: []string{"platform_ops"}, MaxSensitivity: "S3"}, taskID, reason)
		if herr != nil {
			return "", fmt.Errorf("hub cancel: %s", herr.Message)
		}
		return res.Status, nil
	}, nil)
	e.mkTaskForR6(t, "task-r6-http-cancel", "triage alert")
	httpCancel := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/admin/tasks/task-r6-http-cancel/cancel", strings.NewReader(`{"reason":"`+attack+`"}`))
	httpCancel.RemoteAddr = "127.0.0.1:23456"
	httpCancel.Header.Set("X-Admin-Token", "r6-token-value")
	rrCancel := httptest.NewRecorder()
	ctrl.Handler().ServeHTTP(rrCancel, httpCancel)
	if rrCancel.Code != http.StatusOK {
		t.Fatalf("control cancel with non-credential reason must pass: status=%d body=%s", rrCancel.Code, rrCancel.Body.String())
	}
	e.mkTaskForR6(t, "task-r6-http-estop", "triage alert")
	httpEstop := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/admin/estop", strings.NewReader(`{"scope":"task","target":"task-r6-http-estop","reason":"`+attack+`"}`))
	httpEstop.RemoteAddr = "127.0.0.1:23456"
	httpEstop.Header.Set("X-Admin-Token", "r6-token-value")
	rrEstop := httptest.NewRecorder()
	ctrl.Handler().ServeHTTP(rrEstop, httpEstop)
	if rrEstop.Code != http.StatusOK {
		t.Fatalf("control estop with non-credential reason must pass: status=%d body=%s", rrEstop.Code, rrEstop.Body.String())
	}
	starter := &r5Starter{state: e.state}
	tpl := "处理告警 {{payload.alert_id}}: {{payload.title}}（工单 {{payload.ticket_id}}）"
	trig := funnel.NewTriggerEngine([]config.TriggerConfig{{
		TriggerID: "t-r6-marker", Enabled: true, DeptID: "it-ops", Requester: "alice",
		RequesterScope: []string{"svc.read"}, MaxSensitivity: "S1", Source: "src",
		EventType: "alert.created", TargetSkill: "skill-1", IntentTemplate: tpl,
	}}, e.gov, e.au, e.ev, starter)
	ev := reworkEventAt("evt-r6-title", "alert.created", "ent-r6-title", "S1", *e.now, map[string]any{
		"alert_id": "A6", "title": attack, "ticket_id": "T6",
	})
	ok, funnelTask, _, ferr := trig.OnCandidate(context.Background(), ev, map[string]any{"alert_id": "A6", "title": attack, "ticket_id": "T6"})
	if !ok || ferr != nil || funnelTask == "" {
		t.Fatalf("funnel template with marker title must create task: ok=%v task=%q err=%v", ok, funnelTask, ferr)
	}
	if err := e.acts.FailTask(context.Background(), orchestration.FailTaskInput{
		TaskID: funnelTask, RunID: "run-1", Status: orchestration.TaskFailed, Reason: attack,
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"task-r6-intent", "task-r6-fields", "task-r6-cancel", "task-r6-estop", "task-r6-orch-cancel", "task-r6-http-cancel", funnelTask} {
		got, err := e.mem.Retrieve(ownerMem, memory.Query{Keyword: id})
		if err != nil || len(got) == 0 {
			t.Fatalf("episodic for %s missing: err=%v len=%d", id, err, len(got))
		}
	}
	if len(allMemoryRecords(t, e)) == 0 {
		t.Fatalf("memory records unexpectedly empty")
	}
	assertMemoryNoMarker(t, e, marker)
}

func TestMS08R6NormalTextsAndEntries(t *testing.T) {
	normal := []string{
		"处理事件 alert.created (evt-1)",
		"处理事件 k8s.pod_failed (evt-1)",
		"处理事件 alert.ticket_updated (evt-1)",
		"处理告警 A1: Node disk pressure（工单 T1）",
		"处理告警 A1: P1、P2 告警：磁盘使用率 95%（工单 T1）",
		"Node disk pressure on worker-1",
		"node status",
		"确认 node 状态",
		"docker container exited with code 137",
		"helm release failed in prod",
		"systemctl restart nginx failed on node-1",
		"P1、P2 告警批量确认",
		"排查服务调用失败",
		"先确认告警再处理",
		"next step triage alert",
		"步骤 3 已完成",
		"查看步骤 3 结果",
		"triage P1 alert",
		"release 1.0.0 deployed to prod",
		"upgrade service to v2.3.4",
		"flow-r3@1.0.0#sha256:" + strings.Repeat("ab", 32),
		"operator cleanup",
		"emergency halt",
		"routine check",
		"manual correction",
		"更正 health 为 degraded",
		"告警: 节点磁盘使用率达到 95%",
		"检查 TLS 证书到期时间",
		"处理告警：工单已确认",
		"run diagnostics on alert",
		"execute order 42",
		"restart service and then verify",
		"按 5 步骤复盘事故",
		"P1 incident means highest priority",
		"P1 means priority one",
		"normal task",
		"normal work",
		"normal work updated",
		"normal work corrected",
		"P4 means priority four",
		"alert flow reference",
		"alert flow reference updated",
		"owner reviewed",
		"确认订单流程状态",
		"payload 字段缺失，人工补充",
		"update owner of sys-order to alice",
		"rollback to 1.2.3",
		"S1 目标健康状态核对",
		"investigate payment workflow failure",
		"reduce token budget for dept",
		"handle alert",
		"checkout flow for order 123",
		"诊断并处理告警 P1",
		"更新系统目录名称",
		"retry failed payment for order 42",
		"alice's task triage",
		"https://example.com/docs/alerting",
	}
	for i, text := range normal {
		if err := config.ValidateCredential(text); err != nil {
			t.Fatalf("normal text %d must pass credential policy: %q err=%v", i, text, err)
		}
		if err := memory.ValidateContentField(text); err != nil {
			t.Fatalf("normal text %d must pass memory scope policy: %q err=%v", i, text, err)
		}
		if err := config.ValidateIntentTemplate(text); err != nil {
			t.Fatalf("normal text %d must pass funnel template policy: %q err=%v", i, text, err)
		}
	}
	e := newR5Env(t)
	e.sit.SetCorrectionHook(func(corr situation.CorrectionRecord) {
		_, _ = e.mem.RecordCorrectionEvent(memory.CorrectionMemoryInput{
			CorrectionID: corr.CorrectionID, Kind: corr.Kind, Key: corr.Key,
			Actor: corr.Actor, DeptID: corr.DeptID, Reason: corr.Reason, Sensitivity: "S2",
		})
	})
	ownerMem := memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	for i, text := range normal {
		id := "task-r6-normal-" + strings.Repeat("x", i+1)
		if err := e.state.CreateTask(&orchestration.TaskState{
			TaskID: id, RunID: "run-1", WorkflowID: "wf-" + id, Status: orchestration.TaskReceived,
			TriggerID: "northbound", PolicyVersion: "northbound-v1", DeptID: "it-ops", Requester: "alice",
			MaxSensitivity: "S1", IntentSummary: text, CreatedAtMs: *e.now, UpdatedAtMs: *e.now,
			Steps: []*orchestration.StepState{}, ApprovalIDs: []string{}, ReceiptIDs: []string{},
		}); err != nil {
			t.Fatalf("CreateTask must accept normal text %q: %v", text, err)
		}
		orch := orchestration.NewOrchestrator(e.cfg, e.state, e.acts)
		if _, err := orch.StartTask(context.Background(), funnel.TaskStartRequest{
			TriggerID: "northbound", DeptID: "it-ops", Requester: "alice", MaxSensitivity: "S1", IntentSummary: text,
		}); err != nil && strings.Contains(err.Error(), "content policy") {
			t.Fatalf("StartTask must not reject normal text %q: %v", text, err)
		}
		if err := e.acts.FailTask(context.Background(), orchestration.FailTaskInput{
			TaskID: id, RunID: "run-1", Status: orchestration.TaskFailed, Reason: text,
		}); err != nil {
			t.Fatalf("FailTask normal task %q: %v", text, err)
		}
		got, err := e.mem.Retrieve(ownerMem, memory.Query{Keyword: id})
		if err != nil || len(got) != 1 {
			t.Fatalf("normal terminal episodic missing for %q: err=%v len=%d", text, err, len(got))
		}
	}
	applyReworkEvents(t, e.sit, reworkEventAt("evt-r6-normal-sys", "system.registered", "sys-r6-normal", "S1", *e.now, map[string]any{
		"system_id": "sys-r6-normal", "name": "Normal", "dept_id": "it-ops", "health": "healthy",
	}))
	owner := situation.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	for _, text := range normal[:16] {
		if _, err := e.sit.Correct(owner, situation.CorrectionInput{
			Kind: "system", SystemID: "sys-r6-normal", Changes: map[string]any{"health": "degraded"}, Reason: text,
		}); err != nil {
			t.Fatalf("situation.Correct must accept normal reason %q: %v", text, err)
		}
	}
	hubSvc := hub.NewService(hub.Deps{
		Cfg: e.cfg, Gov: e.gov, State: e.state, Audit: e.au, Store: e.st, Reg: e.reg, Funnel: e.ev,
		HasOrchestrator: false, Situation: e.sit, Memory: e.mem,
		NotifyEstop: func(ctx context.Context, scope, target, reason string) int { return 0 },
		TerminalHook: func(task *orchestration.TaskState) {
			orchestration.RecordTaskTerminal(&orchestration.Activities{Memory: e.mem}, task)
		},
		CancelTask: func(ctx context.Context, taskID, actor, reason string) (string, error) {
			return "canceling", nil
		},
	})
	alice := hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1", Scope: []string{"svc.read"}}
	ops := hub.Identity{Subject: "ops1", DeptID: "it-ops", Roles: []string{"domain_owner", "platform_ops"}, MaxSensitivity: "S3"}
	for i, text := range normal[:16] {
		id := "task-r6-entry-" + strings.Repeat("y", i+1)
		if err := e.state.CreateTask(&orchestration.TaskState{
			TaskID: id, RunID: "run-1", WorkflowID: "wf-" + id, Status: orchestration.TaskReceived,
			TriggerID: "northbound", PolicyVersion: "northbound-v1", DeptID: "it-ops", Requester: "alice",
			MaxSensitivity: "S1", IntentSummary: "triage alert", CreatedAtMs: *e.now, UpdatedAtMs: *e.now,
		}); err != nil {
			t.Fatal(err)
		}
		if _, herr := hubSvc.CancelTask(context.Background(), alice, id, text); herr != nil {
			t.Fatalf("hub.CancelTask must accept normal reason %q: %+v", text, herr)
		}
	}
	for i, text := range normal[16:32] {
		id := "task-r6-estop-" + strings.Repeat("z", i+1)
		if err := e.state.CreateTask(&orchestration.TaskState{
			TaskID: id, RunID: "run-1", WorkflowID: "wf-" + id, Status: orchestration.TaskReceived,
			TriggerID: "northbound", PolicyVersion: "northbound-v1", DeptID: "it-ops", Requester: "alice",
			MaxSensitivity: "S1", IntentSummary: "triage alert", CreatedAtMs: *e.now, UpdatedAtMs: *e.now,
		}); err != nil {
			t.Fatal(err)
		}
		if res, herr := hubSvc.EngageEstop(context.Background(), ops, "task", id, text); herr != nil || !res.Active {
			t.Fatalf("hub.EngageEstop must accept normal reason %q: herr=%+v res=%+v", text, herr, res)
		}
	}
	e.cfg.Security.Control.Tokens = append(e.cfg.Security.Control.Tokens, config.ControlTokenSecurity{
		Env: "R6_NORMAL_TOKEN", Subject: "ctrl-ops", Roles: []string{"platform_ops", "oncall", "domain_owner"},
	})
	t.Setenv("R6_NORMAL_TOKEN", "r6-normal-token")
	ctrl := e.controlServer(t, func(ctx context.Context, taskID, actor, reason string) (string, error) {
		res, herr := hubSvc.CancelTask(ctx, alice, taskID, reason)
		if herr != nil {
			return "", fmt.Errorf("hub cancel: %s", herr.Message)
		}
		return res.Status, nil
	}, nil)
	for i, text := range normal[:6] {
		id := "task-r6-http-cancel-" + strings.Repeat("a", i+1)
		e.mkTaskForR6(t, id, "triage alert")
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/admin/tasks/"+id+"/cancel", strings.NewReader(`{"reason":"`+text+`"}`))
		req.RemoteAddr = "127.0.0.1:23456"
		req.Header.Set("X-Admin-Token", "r6-normal-token")
		rr := httptest.NewRecorder()
		ctrl.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("control cancel must accept normal reason %q: status=%d body=%s", text, rr.Code, rr.Body.String())
		}
		id2 := "task-r6-http-estop-" + strings.Repeat("b", i+1)
		e.mkTaskForR6(t, id2, "triage alert")
		req2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/admin/estop", strings.NewReader(`{"scope":"task","target":"`+id2+`","reason":"`+text+`"}`))
		req2.RemoteAddr = "127.0.0.1:23456"
		req2.Header.Set("X-Admin-Token", "r6-normal-token")
		rr2 := httptest.NewRecorder()
		ctrl.Handler().ServeHTTP(rr2, req2)
		if rr2.Code != http.StatusOK {
			t.Fatalf("control estop must accept normal reason %q: status=%d body=%s", text, rr2.Code, rr2.Body.String())
		}
		if rerr := e.gov.ReleaseEstop("task", id2, "ctrl-ops"); rerr != nil {
			t.Fatalf("release normal estop %s: %v", id2, rerr)
		}
	}
	starter := &r5Starter{state: e.state}
	trig := funnel.NewTriggerEngine([]config.TriggerConfig{{
		TriggerID: "t-r6-normal", Enabled: true, DeptID: "it-ops", Requester: "alice",
		RequesterScope: []string{"svc.read"}, MaxSensitivity: "S1", Source: "src",
		EventType: "alert.created", TargetSkill: "skill-1",
		IntentTemplate: "处理告警 {{payload.alert_id}}: {{payload.title}}（工单 {{payload.ticket_id}}）",
	}}, e.gov, e.au, e.ev, starter)
	for i, title := range []string{"Node disk pressure", "CPU 使用率过高"} {
		ev := reworkEventAt("evt-r6-demo-"+strings.Repeat("d", i+1), "alert.created", "ent-r6-demo", "S1", *e.now, map[string]any{
			"alert_id": "A" + strings.Repeat("1", i+1), "title": title, "ticket_id": "T" + strings.Repeat("1", i+1),
		})
		ok, taskID, _, err := trig.OnCandidate(context.Background(), ev, map[string]any{
			"alert_id": "A" + strings.Repeat("1", i+1), "title": title, "ticket_id": "T" + strings.Repeat("1", i+1),
		})
		if !ok || err != nil || taskID == "" {
			t.Fatalf("demo template with alert title %q must create task: ok=%v task=%q err=%v", title, ok, taskID, err)
		}
		if err := e.acts.FailTask(context.Background(), orchestration.FailTaskInput{
			TaskID: taskID, RunID: "run-1", Status: orchestration.TaskSucceeded, Reason: title,
		}); err != nil {
			t.Fatal(err)
		}
		got, err := e.mem.Retrieve(ownerMem, memory.Query{Keyword: taskID})
		if err != nil || len(got) != 1 {
			t.Fatalf("demo task episodic missing: %v %d", err, len(got))
		}
	}
	trigK8s := funnel.NewTriggerEngine([]config.TriggerConfig{{
		TriggerID: "t-r6-k8s", Enabled: true, DeptID: "it-ops", Requester: "alice",
		RequesterScope: []string{"svc.read"}, MaxSensitivity: "S1", Source: "src",
		EventType: "k8s.pod_failed", TargetSkill: "skill-1", IntentTemplate: "",
	}}, e.gov, e.au, e.ev, starter)
	evK8s := reworkEventAt("evt-r6-k8s", "k8s.pod_failed", "ent-r6-k8s", "S1", *e.now, map[string]any{"alert_id": "A9"})
	if ok, taskID, _, err := trigK8s.OnCandidate(context.Background(), evK8s, map[string]any{"alert_id": "A9"}); !ok || err != nil || taskID == "" {
		t.Fatalf("underscore event default template must create task: ok=%v task=%q err=%v", ok, taskID, err)
	}
	cfg := baseCoreConfig(t)
	cfg.Triggers = []config.TriggerConfig{{
		TriggerID: "cfg-r6-normal", Enabled: true, DeptID: "it-ops", Requester: "alice", MaxSensitivity: "S1",
		TargetSkill: "skill-1", IntentTemplate: "处理告警 {{payload.alert_id}}: {{payload.title}}（工单 {{payload.ticket_id}}）",
	}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config validate must accept normal ops template: %v", err)
	}
	if err := funnel.ValidateTriggerConfig(config.TriggerConfig{TriggerID: "r6-normal-tpl", IntentTemplate: "处理告警 {{payload.alert_id}}: {{payload.title}}（工单 {{payload.ticket_id}}）"}); err != nil {
		t.Fatalf("funnel validate must accept normal ops template: %v", err)
	}
	for i, text := range normal[:10] {
		id := "task-r6-reqcancel-" + strings.Repeat("q", i+1)
		e.mkTaskForR6(t, id, "triage alert")
		orch := orchestration.NewOrchestrator(e.cfg, e.state, e.acts)
		if _, err := orch.RequestCancel(context.Background(), id, "ops1", text); err != nil {
			t.Fatalf("Orchestrator.RequestCancel must accept normal reason %q: %v", text, err)
		}
	}
	a, signToken, _ := startMS07App(t, nil)
	trigKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	ms07RegisterTouchpoint(t, a, "tp-r6-normal", trigKP)
	base := "http://" + a.NorthboundAddr()
	tok := signToken("alice", "it-ops", []string{"requester"}, []string{"svc.read", "svc.write"}, "S1", "jti-r6-normal")
	for i, text := range normal[:8] {
		body, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/intents", tok, map[string]any{
			"text": text, "idempotency_key": fmt.Sprintf("r6-normal-intent-%d", i),
		})
		if status != 200 {
			t.Fatalf("hub.SubmitIntent must accept normal text %q: status=%d body=%v", text, status, body)
		}
	}
}

func TestMS08R6EpisodicCorrectionNoFreeText(t *testing.T) {
	e := newR5Env(t)
	marker := "R6CORRMARK_5a1e"
	owner := memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	epi, err := e.mem.RecordTaskTerminal(memory.EpisodicInput{
		TaskID: "task-r6-corr", DeptID: "it-ops", Status: "succeeded", IntentSummary: "triage alert", Sensitivity: "S1",
	})
	if err != nil {
		t.Fatal(err)
	}
	corrected, err := e.mem.Correct(owner, memory.CorrectInput{
		MemoryID: epi.MemoryID, Summary: marker + " benign summary", Reason: marker + " routine review",
		SourceTaskID: "task-r6-corr-src",
	})
	if err != nil {
		t.Fatalf("episodic correction must succeed: %v", err)
	}
	if corrected.Kind != memory.KindEpisodic || corrected.Summary != "" && strings.Contains(corrected.Summary, marker) {
		t.Fatalf("episodic correction stored free text: %+v", corrected)
	}
	episodes, err := e.mem.Retrieve(owner, memory.Query{Kinds: []string{memory.KindEpisodic}, Keyword: "correction"})
	if err != nil || len(episodes) == 0 {
		t.Fatalf("correction episodic missing: err=%v len=%d", err, len(episodes))
	}
	assertMemoryNoMarker(t, e, marker)
}
