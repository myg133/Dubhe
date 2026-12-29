package tests

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/governance"
	"agentos/core/orchestration"
)

func ms07WaitTaskForAlert(t *testing.T, env *ms07Env, alertID string, pred func(*orchestration.TaskState) bool) *orchestration.TaskState {
	t.Helper()
	var found *orchestration.TaskState
	waitUntil(t, 25*time.Second, "task for alert "+alertID, func() bool {
		tasks, err := env.App.State.ListTasks()
		if err != nil {
			return false
		}
		for _, task := range tasks {
			if strings.Contains(task.IntentSummary, alertID) && (pred == nil || pred(task)) {
				found = task
				return true
			}
		}
		return false
	})
	return found
}

func ms07WaitTaskStatus(t *testing.T, env *ms07Env, taskID, status string) *orchestration.TaskState {
	t.Helper()
	var found *orchestration.TaskState
	waitUntil(t, 25*time.Second, "task "+taskID+" status="+status, func() bool {
		task, ok, err := env.App.State.GetTask(taskID)
		if err != nil || !ok {
			return false
		}
		if task.Status == status {
			found = task
			return true
		}
		return false
	})
	return found
}

func ms07PendingApprovalForTask(t *testing.T, env *ms07Env, taskID string) *governance.ApprovalRecord {
	t.Helper()
	var found *governance.ApprovalRecord
	waitUntil(t, 15*time.Second, "pending approval for task "+taskID, func() bool {
		recs, err := env.App.Gov.ListApprovals(governance.ApprovalPending)
		if err != nil {
			return false
		}
		for _, rec := range recs {
			if rec.TaskID == taskID {
				found = rec
				return true
			}
		}
		return false
	})
	return found
}

func TestMS07RealTakeoverPauseAndAudit(t *testing.T) {
	env := startMS07RealEnv(t)
	alert, ticket := env.Demo.CreateAlert("UI handoff ticket", 1, "checkout-api")
	task := ms07WaitTaskForAlert(t, env, alert.ID, func(ts *orchestration.TaskState) bool {
		return ts.Status == orchestration.TaskWaitingApproval
	})
	rec := ms07PendingApprovalForTask(t, env, task.TaskID)
	if rec.ToolName != "alerting.ack_ticket" || rec.RequiredApprovals != 1 {
		t.Fatalf("unexpected approval record: %+v", rec)
	}
	handoffBefore, status := restCall(t, env.Base, nil, http.MethodPost, "/hub/v1/takeover", env.Tokens["owner"], map[string]any{
		"scope": "task", "target": task.TaskID, "reason": "manual handoff drill",
	})
	if status != 200 || handoffBefore["active"] != true {
		t.Fatalf("takeover request failed: %d %v", status, handoffBefore)
	}
	ho := asMap(handoffBefore["handoff"])
	if len(asList(ho["unclosed_steps"])) == 0 || len(asList(ho["pending_approvals"])) == 0 || len(asList(ho["operation_sheet"])) == 0 {
		t.Fatalf("handoff missing unclosed steps or pending approvals: %v", ho)
	}
	if asMap(ho["situation"])["situation"] == nil {
		t.Fatalf("handoff missing situation: %v", ho)
	}
	waitUntil(t, 10*time.Second, "workflow enters takeover pause", func() bool {
		ts, ok, err := env.App.State.GetTask(task.TaskID)
		return err == nil && ok && ts.TakeoverPaused
	})
	dec, status := restCall(t, env.Base, nil, http.MethodPost, "/hub/v1/approvals/"+rec.ApprovalID+"/decision", env.Tokens["bob"], map[string]any{
		"args_digest": rec.ArgsDigest, "decision": "approved", "comment": "approved during takeover",
	})
	if status != 200 || dec["status"] != "approved" {
		t.Fatalf("approval during takeover should record decision: %d %v", status, dec)
	}
	time.Sleep(1200 * time.Millisecond)
	tk, ok := env.Demo.GetTicket(ticket.ID)
	if !ok || tk.Status != "open" || len(tk.Actions) != 0 {
		t.Fatalf("taken-over task must not auto execute approved step: %+v", tk)
	}
	cur, _, _ := env.App.State.GetTask(task.TaskID)
	if cur.Status == orchestration.TaskSucceeded {
		t.Fatalf("task must stay paused while taken over: %+v", cur)
	}
	rel, status := restCall(t, env.Base, nil, http.MethodPost, "/hub/v1/takeover/release", env.Tokens["owner"], map[string]any{
		"scope": "task", "target": task.TaskID,
	})
	if status != 200 || rel["active"] != false {
		t.Fatalf("release takeover failed: %d %v", status, rel)
	}
	if asMap(rel["handoff"])["scope"] != "task" {
		t.Fatalf("release handoff missing: %v", rel)
	}
	ms07WaitTaskStatus(t, env, task.TaskID, orchestration.TaskSucceeded)
	waitUntil(t, 8*time.Second, "ticket acknowledged after takeover release", func() bool {
		tk2, ok := env.Demo.GetTicket(ticket.ID)
		return ok && tk2.Status == "acknowledged" && len(tk2.Actions) == 1
	})
	recs, _ := env.App.Audit.List(500)
	if findAudit(recs, func(r audit.Record) bool {
		return r.EventType == audit.TypeTakeover && r.Decision == "taken_over" && r.TaskID == task.TaskID && strings.Contains(r.Detail, "unclosed_steps=")
	}) == nil {
		t.Fatalf("takeover engaged audit missing handoff summary")
	}
	if findAudit(recs, func(r audit.Record) bool {
		return r.EventType == audit.TypeTakeover && r.Decision == "released" && r.TaskID == task.TaskID && strings.Contains(r.Detail, "unclosed_steps=")
	}) == nil {
		t.Fatalf("takeover release audit missing handoff summary")
	}
	if findAudit(recs, func(r audit.Record) bool {
		return r.EventType == audit.TypeTakeover && r.Decision == "workflow_paused" && r.TaskID == task.TaskID
	}) == nil {
		t.Fatalf("workflow paused audit missing")
	}
}

func TestMS07RealEstopAndTouchpointTakeoverBlocking(t *testing.T) {
	env := startMS07RealEnv(t)
	alert1, _ := env.Demo.CreateAlert("estop in-flight ticket", 1, "checkout-api")
	task1 := ms07WaitTaskForAlert(t, env, alert1.ID, func(ts *orchestration.TaskState) bool {
		return ts.Status == orchestration.TaskWaitingApproval
	})
	rec1 := ms07PendingApprovalForTask(t, env, task1.TaskID)
	es, status := restCall(t, env.Base, nil, http.MethodPost, "/hub/v1/estop", env.Tokens["owner"], map[string]any{"scope": "global", "reason": "drill global"})
	if status != 200 || es["active"] != true {
		t.Fatalf("global estop failed: %d %v", status, es)
	}
	ms07WaitTaskStatus(t, env, task1.TaskID, orchestration.TaskCanceled)
	waitUntil(t, 8*time.Second, "in-flight approval canceled by estop", func() bool {
		rec, ok, err := env.App.Gov.GetApproval(rec1.ApprovalID)
		return err == nil && ok && rec.Status == governance.ApprovalCanceled
	})
	before, _ := env.App.State.ListTasks()
	alert2, _ := env.Demo.CreateAlert("blocked by estop", 1, "checkout-api")
	waitUntil(t, 8*time.Second, "estop blocked counter", func() bool {
		return env.App.Funnel.Snapshot()["estop_blocked"] >= 1
	})
	time.Sleep(400 * time.Millisecond)
	afterBlocked, _ := env.App.State.ListTasks()
	if len(afterBlocked) != len(before) {
		t.Fatalf("global estop must block new tasks from alert %s: before=%d after=%d", alert2.ID, len(before), len(afterBlocked))
	}
	rel, status := restCall(t, env.Base, nil, http.MethodPost, "/hub/v1/estop/release", env.Tokens["owner"], map[string]any{"scope": "global"})
	if status != 200 || rel["active"] != false {
		t.Fatalf("global estop release failed: %d %v", status, rel)
	}
	alert3, _ := env.Demo.CreateAlert("resumed after estop", 1, "checkout-api")
	ms07WaitTaskForAlert(t, env, alert3.ID, func(ts *orchestration.TaskState) bool {
		return ts.Status == orchestration.TaskWaitingApproval
	})

	beforeTP, _ := env.App.State.ListTasks()
	tpResp, status := restCall(t, env.Base, nil, http.MethodPost, "/hub/v1/takeover", env.Tokens["owner"], map[string]any{"scope": "touchpoint", "target": env.TPID, "reason": "touchpoint drill"})
	if status != 200 || tpResp["active"] != true {
		t.Fatalf("touchpoint takeover failed: %d %v", status, tpResp)
	}
	alert4, _ := env.Demo.CreateAlert("blocked by touchpoint takeover", 1, "checkout-api")
	waitUntil(t, 8*time.Second, "takeover blocked counter", func() bool {
		return env.App.Funnel.Snapshot()["takeover_blocked"] >= 1
	})
	time.Sleep(400 * time.Millisecond)
	afterBlockedTP, _ := env.App.State.ListTasks()
	if len(afterBlockedTP) != len(beforeTP) {
		t.Fatalf("touchpoint takeover must block proactive triggers: before=%d after=%d alert=%s", len(beforeTP), len(afterBlockedTP), alert4.ID)
	}
	if _, status := restCall(t, env.Base, nil, http.MethodPost, "/hub/v1/takeover/release", env.Tokens["owner"], map[string]any{"scope": "touchpoint", "target": env.TPID}); status != 200 {
		t.Fatalf("touchpoint takeover release failed: %d", status)
	}
	alert5, _ := env.Demo.CreateAlert("resumed after touchpoint takeover", 1, "checkout-api")
	ms07WaitTaskForAlert(t, env, alert5.ID, func(ts *orchestration.TaskState) bool {
		return ts.Status == orchestration.TaskWaitingApproval
	})
	estops, status := restCall(t, env.Base, nil, http.MethodGet, "/hub/v1/estop", env.Tokens["owner"], nil)
	if status != 200 || len(asList(estops["estop"])) != 0 {
		t.Fatalf("estop list should be empty after release: %d %v", status, estops)
	}
}

func TestMS07RealIrreversibleAndReject(t *testing.T) {
	env := startMS07RealEnv(t)
	alert, ticket := env.Demo.CreateAlert("UI irreversible ticket", 1, "search-api")
	_ = alert
	res, herr := restCallNoT(t, env.Base, env.Tokens["alice"], http.MethodPost, "/hub/v1/intents", map[string]any{
		"text":            "关闭工单 " + ticket.ID,
		"idempotency_key": "ms07-close-1",
		"task_hint": map[string]any{
			"skill_id": "ticket-close", "skill_version": "1.0.0", "touchpoint_id": env.TPID,
			"context": map[string]any{"alert_id": alert.ID, "ticket_id": ticket.ID},
		},
	})
	if herr != nil || asStr(res["task_id"]) == "" {
		t.Fatalf("submit irreversible intent failed: %v %v", res, herr)
	}
	taskID := asStr(res["task_id"])
	ms07WaitTaskStatus(t, env, taskID, orchestration.TaskWaitingApproval)
	rec := ms07PendingApprovalForTask(t, env, taskID)
	if rec.RequiredApprovals != 2 || rec.ToolName != "alerting.close_ticket" || rec.Risk != "irreversible_write" {
		t.Fatalf("irreversible approval requirements unexpected: %+v", rec)
	}
	dec1, status := restCall(t, env.Base, nil, http.MethodPost, "/hub/v1/approvals/"+rec.ApprovalID+"/decision", env.Tokens["bob"], map[string]any{
		"args_digest": rec.ArgsDigest, "decision": "approved",
	})
	if status != 200 || dec1["final"] != false {
		t.Fatalf("first of two approvals must be non-final: %d %v", status, dec1)
	}
	tk, _ := env.Demo.GetTicket(ticket.ID)
	if tk.Status == "closed" {
		t.Fatalf("ticket must not close after single approval")
	}
	dec2, status := restCall(t, env.Base, nil, http.MethodPost, "/hub/v1/approvals/"+rec.ApprovalID+"/decision", env.Tokens["dave"], map[string]any{
		"args_digest": rec.ArgsDigest, "decision": "approved",
	})
	if status != 200 || dec2["final"] != true {
		t.Fatalf("second distinct approval failed: %d %v", status, dec2)
	}
	ms07WaitTaskStatus(t, env, taskID, orchestration.TaskSucceeded)
	waitUntil(t, 8*time.Second, "ticket closed once", func() bool {
		tk2, ok := env.Demo.GetTicket(ticket.ID)
		return ok && tk2.Status == "closed" && len(tk2.Actions) == 1
	})

	alert2, ticket2 := env.Demo.CreateAlert("UI reject ticket", 1, "billing-api")
	task2 := ms07WaitTaskForAlert(t, env, alert2.ID, func(ts *orchestration.TaskState) bool {
		return ts.Status == orchestration.TaskWaitingApproval
	})
	rec2 := ms07PendingApprovalForTask(t, env, task2.TaskID)
	rej, status := restCall(t, env.Base, nil, http.MethodPost, "/hub/v1/approvals/"+rec2.ApprovalID+"/decision", env.Tokens["bob"], map[string]any{
		"args_digest": rec2.ArgsDigest, "decision": "rejected", "comment": "not safe yet",
	})
	if status != 200 || rej["status"] != "rejected" {
		t.Fatalf("reject failed: %d %v", status, rej)
	}
	failed := ms07WaitTaskStatus(t, env, task2.TaskID, orchestration.TaskFailed)
	if failed.Reason != "approval_rejected" {
		t.Fatalf("rejected task reason=%q", failed.Reason)
	}
	tk2, _ := env.Demo.GetTicket(ticket2.ID)
	if tk2.Status != "open" || len(tk2.Actions) != 0 {
		t.Fatalf("rejected task must not touch ticket: %+v", tk2)
	}
	recs, _ := env.App.Audit.List(500)
	receipts := 0
	for _, r := range recs {
		if r.EventType == audit.TypeReceipt && r.TaskID == taskID {
			receipts++
		}
	}
	if receipts == 0 {
		t.Fatalf("successful irreversible task must produce receipt audit records")
	}
}

func restCallNoT(t *testing.T, base, token, method, path string, body any) (map[string]any, error) {
	t.Helper()
	resp, status := restCall(t, base, nil, method, path, token, body)
	if status < 200 || status >= 300 {
		return resp, &httpStatusErr{status: status, body: resp}
	}
	return resp, nil
}

type httpStatusErr struct {
	status int
	body   map[string]any
}

func (e *httpStatusErr) Error() string {
	return fmt.Sprintf("http %d: %v", e.status, e.body)
}
