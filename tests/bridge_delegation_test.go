package tests

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/bridge"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/shared/sign"
)

func TestR19BridgeDualCoreDelegationDualApprovalE2E(t *testing.T) {
	env := r19StartEnv(t)
	alert, ticket := env.demo.CreateAlert("R19 跨核委托告警（双审批）", 2, "checkout-api")
	alice := hub.Identity{
		Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"},
		Scope: []string{"bridge.delegate"}, MaxSensitivity: "S1",
	}
	res := r19SubmitDelegationIntent(t, env.a, alice, "r19-deleg-1", "hub-b", "alert-triage",
		"请确认告警 "+alert.ID+" 对应的工单（跨核委托）",
		map[string]any{"alert_id": alert.ID, "ticket_id": ticket.ID})
	if res.TaskID == "" {
		t.Fatalf("no task created on hub-a: %+v", res)
	}
	apA := r19PendingApproval(t, env.a, res.TaskID)
	if apA.ToolName != "bridge.delegate" || apA.TouchpointID != "bridge" || apA.RequiredApprovals != 1 {
		t.Fatalf("hub-a approval unexpected: %+v", apA)
	}
	taskA, ok, err := env.a.State.GetTask(res.TaskID)
	if err != nil || !ok || taskA.Status != orchestration.TaskWaitingApproval {
		t.Fatalf("hub-a task not waiting_approval before approval: status=%v", taskA)
	}
	if tk, found := env.demo.GetTicket(ticket.ID); !found || tk.Status != "open" {
		t.Fatalf("ticket must stay open before approvals: %+v", tk)
	}
	r19Approve(t, env.a, "approver-a", apA, "发起核审批通过（R-19）")

	taskB := r19FindTaskByRequester(t, env.b, "bridge:hub-a")
	if taskB.DeptID != "it-ops" || taskB.IntentSummary == "" {
		t.Fatalf("hub-b delegated task unexpected: %+v", taskB)
	}
	apB := r19PendingApproval(t, env.b, taskB.TaskID)
	if apB.ToolName != "alerting.ack_ticket" || apB.Requester != "bridge:hub-a" {
		t.Fatalf("hub-b approval unexpected: %+v", apB)
	}
	if tk, found := env.demo.GetTicket(ticket.ID); !found || tk.Status != "open" {
		t.Fatalf("ticket must stay open before target approval: %+v", tk)
	}
	r19Approve(t, env.b, "approver-b", apB, "目标核审批通过（R-19）")

	finalA := r19WaitTaskTerminal(t, env.a, res.TaskID, 25*time.Second)
	if finalA.Status != orchestration.TaskSucceeded {
		t.Fatalf("hub-a task final=%s reason=%s steps=%+v", finalA.Status, finalA.Reason, finalA.Steps)
	}
	finalB := r19WaitTaskTerminal(t, env.b, taskB.TaskID, 25*time.Second)
	if finalB.Status != orchestration.TaskSucceeded {
		t.Fatalf("hub-b task final=%s reason=%s steps=%+v", finalB.Status, finalB.Reason, finalB.Steps)
	}
	waitUntil(t, 5*time.Second, "ticket acknowledged once", func() bool {
		tk, found := env.demo.GetTicket(ticket.ID)
		return found && tk.Status == "acknowledged" && len(tk.Actions) == 1
	})

	if len(finalA.Steps) != 1 || finalA.Steps[0].ToolName != "bridge.delegate" || finalA.Steps[0].TouchpointID != "bridge" || finalA.Steps[0].Outcome != "succeeded" {
		t.Fatalf("hub-a step unexpected: %+v", finalA.Steps)
	}
	if len(finalB.Steps) != 3 {
		t.Fatalf("hub-b steps=%d want 3", len(finalB.Steps))
	}
	for _, st := range finalB.Steps {
		if st.Outcome != "succeeded" || st.ReceiptID == "" {
			t.Fatalf("hub-b step not succeeded with receipt: %+v", st)
		}
	}
	rcptA, found := env.a.Gateway.LookupStoredReceipt(finalA.Steps[0].IdempotencyKey)
	if !found || rcptA == nil {
		t.Fatal("hub-a bridge receipt missing")
	}
	if err := sign.VerifyReceipt(env.a.Bridge.PublicKey(), rcptA); err != nil {
		t.Fatalf("hub-a bridge receipt signature invalid: %v", err)
	}
	if rcptA.TouchpointId != "bridge" || rcptA.Decision != "allowed" || rcptA.Outcome != "succeeded" || rcptA.ToolName != "bridge.delegate" {
		t.Fatalf("hub-a bridge receipt fields unexpected: %+v", rcptA)
	}
	rcptResult := r19DecodeResultJSON(rcptA.ResultJson)
	if rcptResult["remote_task_id"] != taskB.TaskID || rcptResult["remote_core_id"] != "hub-b" || rcptResult["remote_outcome"] != "succeeded" {
		t.Fatalf("hub-a bridge receipt result_json unexpected: %s", rcptA.ResultJson)
	}
	if rcptResult["outcome"] != "succeeded" {
		t.Fatalf("hub-a bridge receipt result_json outcome=%v", rcptResult["outcome"])
	}
	rawResult, _ := json.Marshal(rcptResult)
	if !strings.Contains(string(rawResult), taskB.TaskID) {
		t.Fatalf("receipt result does not reference remote task: %s", string(rawResult))
	}

	approvalsA, _ := env.a.Gov.ListApprovals("")
	foundA := false
	for _, ap := range approvalsA {
		if ap.ApprovalID == apA.ApprovalID && ap.Status == governance.ApprovalApproved && len(ap.Approvers) == 1 && ap.Approvers[0] == "approver-a" {
			foundA = true
		}
	}
	if !foundA {
		t.Fatal("hub-a approval not recorded as approved by approver-a")
	}
	approvalsB, _ := env.b.Gov.ListApprovals("")
	foundB := false
	for _, ap := range approvalsB {
		if ap.ApprovalID == apB.ApprovalID && ap.Status == governance.ApprovalApproved && len(ap.Approvers) == 1 && ap.Approvers[0] == "approver-b" {
			foundB = true
		}
	}
	if !foundB {
		t.Fatal("hub-b approval not recorded as approved by approver-b")
	}

	if v, err := env.a.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-a audit chain invalid: %+v err=%v", v, err)
	}
	if v, err := env.b.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-b audit chain invalid: %+v err=%v", v, err)
	}
	var decA, decB map[string]int
	waitUntil(t, 5*time.Second, "bridge delegation reconcile audits recorded", func() bool {
		decA = r19AuditDecisions(env.a)
		decB = r19AuditDecisions(env.b)
		for _, want := range []string{"bridge_delegation_sent", "bridge_delegation_completed", "bridge_peer_connected", "matched", "task_reconciled"} {
			if decA[want] < 1 {
				return false
			}
		}
		for _, want := range []string{"bridge_delegation_accepted", "bridge_peer_connected", "matched", "task_reconciled"} {
			if decB[want] < 1 {
				return false
			}
		}
		return true
	})
	if r19HasAudit(env.a, "approved", "") && decA["approved"] == 0 {
		t.Fatal("hub-a approval audit missing")
	}

	peerBOnA := r19PeerStatus(env.a, "hub-b")
	if peerBOnA == nil {
		t.Fatal("hub-a bridge peer status missing")
	}
	if cat, ok := peerBOnA["catalog"].(*bridge.Catalog); !ok || cat == nil {
		t.Fatalf("hub-a peer catalog missing: %v", peerBOnA)
	} else {
		foundSkill := false
		for _, sk := range cat.Skills {
			if sk.SkillID == "alert-triage" {
				foundSkill = true
			}
		}
		if !foundSkill {
			t.Fatalf("hub-a peer catalog missing alert-triage: %+v", cat)
		}
	}
	if st, ok := peerBOnA["connected"].(bool); !ok || !st {
		t.Fatalf("hub-a peer hub-b not connected: %v", peerBOnA)
	}
	peerAOnB := r19PeerStatus(env.b, "hub-a")
	if peerAOnB == nil || peerAOnB["delegations_in"] == int64(0) {
		t.Fatalf("hub-b peer hub-a delegation stats missing: %v", peerAOnB)
	}

	identAlice := alice
	identAlice.MaxSensitivity = "S2"
	if _, herr := env.a.Hub.QueryTask(context.Background(), identAlice, res.TaskID); herr != nil {
		t.Fatalf("hub-a task query failed: %v", herr)
	}
	pipe, herr := env.a.Hub.QueryPipeline(context.Background(), hub.Identity{
		Subject: "admin", DeptID: "it-ops", Roles: []string{"platform_ops"},
		Scope: []string{"*"}, MaxSensitivity: "S2",
	})
	if herr != nil || pipe == nil {
		t.Fatalf("hub-a pipeline query failed: %v", herr)
	}
	bridgeView, ok := pipe["bridge"].(map[string]any)
	if !ok || bridgeView["bridge_id"] != "hub-a" {
		t.Fatalf("pipeline bridge view missing: %v", pipe["bridge"])
	}
}

func TestR19BridgeConsolePresentation(t *testing.T) {
	var b strings.Builder
	root := filepath.Join("..", "web", "console")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || filepath.Ext(path) != ".js" || strings.Contains(filepath.ToSlash(path), "/vendor/") {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		b.Write(raw)
		b.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatalf("read console modules: %v", err)
	}
	text := b.String()
	for _, want := range []string{"星桥连接", "星桥", "bridgePeerStateText", "未配置对端", "r.kind === \"bridge\"", "星桥对端已隔离"} {
		if !strings.Contains(text, want) {
			t.Fatalf("console modules missing bridge presentation token %q", want)
		}
	}
}
