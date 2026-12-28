package tests

import (
	"strings"
	"testing"
	"time"

	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/orchestration"
)

func r19WaitTaskStatus(t *testing.T, env *r19Env, taskID, status string, timeout time.Duration) *orchestration.TaskState {
	t.Helper()
	var out *orchestration.TaskState
	waitUntil(t, timeout, "task "+taskID+" status "+status, func() bool {
		task, ok, err := env.a.State.GetTask(taskID)
		if err != nil || !ok || task == nil || task.Status != status {
			return false
		}
		cp := *task
		out = &cp
		return true
	})
	return out
}

func TestR19BridgeQuarantineConvergenceAndRecovery(t *testing.T) {
	env := r19StartEnv(t)
	alice := hub.Identity{
		Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"},
		Scope: []string{"bridge.delegate"}, MaxSensitivity: "S1",
	}
	alert1, ticket1 := env.demo.CreateAlert("R19 隔离在途", 2, "checkout-api")
	res1 := r19SubmitDelegationIntent(t, env.a, alice, "r19-q-1", "hub-b", "alert-triage",
		"在途委托（隔离前已获发起核审批）", map[string]any{"alert_id": alert1.ID, "ticket_id": ticket1.ID})
	apA1 := r19PendingApproval(t, env.a, res1.TaskID)
	r19Approve(t, env.a, "approver-a", apA1, "隔离前审批通过")
	taskB1 := r19FindTaskByRequester(t, env.b, "bridge:hub-a")
	apB1 := r19PendingApproval(t, env.b, taskB1.TaskID)
	waitUntil(t, 8*time.Second, "hub-a delegation step dispatched", func() bool {
		task, ok, err := env.a.State.GetTask(res1.TaskID)
		if err != nil || !ok || task == nil || task.IsTerminal() || len(task.Steps) != 1 {
			return false
		}
		st := task.Steps[0].Status
		return st == orchestration.StepDispatched || st == orchestration.StepAcked
	})

	alert2, ticket2 := env.demo.CreateAlert("R19 隔离待审批", 2, "search-api")
	res2 := r19SubmitDelegationIntent(t, env.a, alice, "r19-q-2", "hub-b", "alert-triage",
		"待审批委托（隔离时应取消）", map[string]any{"alert_id": alert2.ID, "ticket_id": ticket2.ID})
	apA2 := r19PendingApproval(t, env.a, res2.TaskID)

	status, qresp := r19ControlPost(t, env.a.ControlAddr(), "/api/admin/bridge/peers/hub-b/quarantine", `{"reason":"R19 drill peer compromised"}`)
	if status != 200 || qresp["quarantined"] != true {
		t.Fatalf("quarantine api failed: status=%d body=%v", status, qresp)
	}
	fin1 := r19WaitTaskTerminal(t, env.a, res1.TaskID, 8*time.Second)
	if fin1.Status != orchestration.TaskCanceled || !strings.Contains(fin1.Reason, "bridge_peer_quarantined") {
		t.Fatalf("in-flight delegation task not canceled safely: status=%s reason=%s", fin1.Status, fin1.Reason)
	}
	if len(fin1.Steps) != 1 || fin1.Steps[0].Status != orchestration.StepFailed || !strings.Contains(fin1.Steps[0].Reason, "quarantined") {
		t.Fatalf("in-flight delegation step not converged: %+v reason=%s outcome=%s", *fin1.Steps[0], fin1.Steps[0].Reason, fin1.Steps[0].Outcome)
	}
	fin2 := r19WaitTaskTerminal(t, env.a, res2.TaskID, 8*time.Second)
	if fin2.Status != orchestration.TaskCanceled || !strings.Contains(fin2.Reason, "bridge_peer_quarantined") {
		t.Fatalf("waiting-approval task not canceled on quarantine: status=%s reason=%s", fin2.Status, fin2.Reason)
	}
	ap2After, ok, err := env.a.Gov.GetApproval(apA2.ApprovalID)
	if err != nil || !ok || ap2After.Status != governance.ApprovalCanceled {
		t.Fatalf("waiting approval not canceled on quarantine: ok=%v err=%v ap=%+v", ok, err, ap2After)
	}
	stA := r19PeerStatus(env.a, "hub-b")
	if stA == nil || stA["quarantined"] != true || stA["connected"] != false || stA["state"] != "quarantined" {
		t.Fatalf("hub-a peer hub-b state not quarantined: %v", stA)
	}
	if !r19HasAudit(env.a, "bridge_peer_quarantined", "hub-b") {
		t.Fatal("hub-a quarantine audit missing")
	}

	alert3, ticket3 := env.demo.CreateAlert("R19 隔离拒绝新委托", 2, "billing-api")
	res3 := r19SubmitDelegationIntent(t, env.a, alice, "r19-q-3", "hub-b", "alert-triage",
		"隔离期新委托应被拒绝", map[string]any{"alert_id": alert3.ID, "ticket_id": ticket3.ID})
	apA3 := r19PendingApproval(t, env.a, res3.TaskID)
	r19Approve(t, env.a, "approver-a", apA3, "隔离期审批通过但星桥应拒绝")
	fin3 := r19WaitTaskTerminal(t, env.a, res3.TaskID, 8*time.Second)
	if fin3.Status != orchestration.TaskFailed || len(fin3.Steps) != 1 || fin3.Steps[0].Outcome != "failed" || !strings.Contains(fin3.Steps[0].Reason, "peer_quarantined") {
		t.Fatalf("new delegation not rejected under quarantine: status=%s reason=%s steps=%+v", fin3.Status, fin3.Reason, fin3.Steps)
	}
	if stB := r19PeerStatus(env.b, "hub-a"); stB == nil {
		t.Fatal("hub-b peer hub-a status missing")
	} else if n, _ := stB["delegations_in"].(int64); n != 1 {
		t.Fatalf("quarantined delegation must not reach hub-b: delegations_in=%v", stB["delegations_in"])
	}

	status, qrespB := r19ControlPost(t, env.b.ControlAddr(), "/api/admin/bridge/peers/hub-a/quarantine", `{"reason":"R19 drill peer A compromised"}`)
	if status != 200 || qrespB["quarantined"] != true {
		t.Fatalf("hub-b quarantine api failed: status=%d body=%v", status, qrespB)
	}
	bTask1 := r19WaitTaskTerminal(t, env.b, taskB1.TaskID, 8*time.Second)
	if bTask1.Status != orchestration.TaskCanceled || !strings.Contains(bTask1.Reason, "bridge_peer_quarantined") {
		t.Fatalf("hub-b inbound delegated task not canceled on peer quarantine: status=%s reason=%s", bTask1.Status, bTask1.Reason)
	}
	apB1After, ok, err := env.b.Gov.GetApproval(apB1.ApprovalID)
	if err != nil || !ok || apB1After.Status != governance.ApprovalCanceled {
		t.Fatalf("hub-b pending approval not canceled on peer quarantine: ok=%v err=%v ap=%+v", ok, err, apB1After)
	}
	if !r19HasAudit(env.b, "bridge_task_quarantined_canceled", "hub-a") {
		t.Fatal("hub-b quarantine task convergence audit missing")
	}

	status, urespA := r19ControlPost(t, env.a.ControlAddr(), "/api/admin/bridge/peers/hub-b/unquarantine", `{"reason":"drill release A"}`)
	if status != 200 || urespA["released"] != true {
		t.Fatalf("hub-a unquarantine failed: status=%d body=%v", status, urespA)
	}
	rejDeadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(rejDeadline) {
		st := r19PeerStatus(env.a, "hub-b")
		if r19HasAudit(env.b, "bridge_rejected_quarantined", "hub-a") && st != nil && st["connected"] == false {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !r19HasAudit(env.b, "bridge_rejected_quarantined", "hub-a") {
		st := r19PeerStatus(env.a, "hub-b")
		t.Fatalf("hub-b missing bridge_rejected_quarantined; bdec=%v adec=%v A-PEER-B=%v B-PEER-A=%v", r19AuditDecisions(env.b), r19AuditDecisions(env.a), st, r19PeerStatus(env.b, "hub-a"))
	}
	if st := r19PeerStatus(env.a, "hub-b"); st == nil || st["connected"] != false {
		t.Fatalf("hub-a peer hub-b should be disconnected while hub-b quarantines hub-a: %v", st)
	}
	status, urespB := r19ControlPost(t, env.b.ControlAddr(), "/api/admin/bridge/peers/hub-a/unquarantine", `{"reason":"drill release B"}`)
	if status != 200 || urespB["released"] != true {
		t.Fatalf("hub-b unquarantine failed: status=%d body=%v", status, urespB)
	}
	waitUntil(t, 10*time.Second, "bridge peers reconnected after unquarantine", func() bool {
		return r19ConnectedPeers(env.a) == 1 && r19ConnectedPeers(env.b) == 1
	})

	alert4, ticket4 := env.demo.CreateAlert("R19 隔离后恢复委托", 2, "orders-api")
	res4 := r19SubmitDelegationIntent(t, env.a, alice, "r19-q-4", "hub-b", "alert-triage",
		"隔离解除后的新委托", map[string]any{"alert_id": alert4.ID, "ticket_id": ticket4.ID})
	apA4 := r19PendingApproval(t, env.a, res4.TaskID)
	r19Approve(t, env.a, "approver-a", apA4, "恢复后发起核审批")
	taskB4 := r19FindTaskByRequesterExcept(t, env.b, "bridge:hub-a", taskB1.TaskID)
	apB4 := r19PendingApproval(t, env.b, taskB4.TaskID)
	r19Approve(t, env.b, "approver-b", apB4, "恢复后目标核审批")
	finA4 := r19WaitTaskTerminal(t, env.a, res4.TaskID, 25*time.Second)
	if finA4.Status != orchestration.TaskSucceeded {
		t.Fatalf("post-quarantine delegation failed: status=%s reason=%s steps=%+v", finA4.Status, finA4.Reason, finA4.Steps)
	}
	finB4 := r19WaitTaskTerminal(t, env.b, taskB4.TaskID, 25*time.Second)
	if finB4.Status != orchestration.TaskSucceeded {
		t.Fatalf("post-quarantine target task failed: status=%s reason=%s steps=%+v", finB4.Status, finB4.Reason, finB4.Steps)
	}
	waitUntil(t, 5*time.Second, "post-quarantine ticket acknowledged", func() bool {
		tk, found := env.demo.GetTicket(ticket4.ID)
		return found && tk.Status == "acknowledged"
	})
	if v, err := env.a.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-a audit chain invalid after quarantine drill: %+v err=%v", v, err)
	}
	if v, err := env.b.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-b audit chain invalid after quarantine drill: %+v err=%v", v, err)
	}
	if !r19HasAudit(env.a, "bridge_peer_unquarantined", "hub-b") || !r19HasAudit(env.b, "bridge_peer_unquarantined", "hub-a") {
		t.Fatal("unquarantine audit missing")
	}
	for _, dec := range []string{"bridge_delegation_sent", "bridge_delegation_completed", "bridge_task_quarantined_canceled"} {
		if !r19HasAudit(env.a, dec, "") {
			t.Fatalf("hub-a audit missing %s after drill", dec)
		}
	}
	for _, dec := range []string{"bridge_delegation_accepted", "bridge_rejected_quarantined", "bridge_task_quarantined_canceled"} {
		if !r19HasAudit(env.b, dec, "") {
			t.Fatalf("hub-b audit missing %s after drill", dec)
		}
	}
}
