package tests

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/orchestration"
)

func TestR20BridgeInviteApprovalRebuildAndDelegation(t *testing.T) {
	env := r20StartEnv(t)
	opsA := r20OpsToken(env, "a")
	opsB := r20OpsToken(env, "b")
	apprB := r20ApproverToken(env, "b")
	viewerB := r20ViewerToken(env, "b")
	viewerA := r20ViewerToken(env, "a")

	code, inv := r20Hub(t, http.MethodPost, env.baseB, "/hub/v1/bridge-admin/invitations", opsB, map[string]any{"confirm": true})
	if code != http.StatusCreated {
		t.Fatalf("create invitation failed: %d %v", code, inv)
	}
	inviteCode, _ := inv["code"].(string)
	inviteID, _ := inv["invite_id"].(string)
	if !strings.HasPrefix(inviteCode, "sbinv1.") || inviteID == "" {
		t.Fatalf("invitation response unexpected: %v", inv)
	}
	if code, _ := r20Hub(t, http.MethodPost, env.baseB, "/hub/v1/bridge-admin/invitations", opsB, map[string]any{}); code != http.StatusBadRequest {
		t.Fatalf("invitation without confirm should be 400, got %d", code)
	}
	if code, _ := r20Hub(t, http.MethodPost, env.baseB, "/hub/v1/bridge-admin/invitations", viewerB, map[string]any{"confirm": true}); code != http.StatusForbidden {
		t.Fatalf("invitation by viewer should be 403, got %d", code)
	}

	joinReq := map[string]any{
		"endpoint": env.baseB, "invite_code": inviteCode,
		"allowed_depts": []string{"it-ops"}, "max_sensitivity": "S1", "note": "R-20 invite bridge", "confirm": true,
	}
	if code, _ := r20Hub(t, http.MethodPost, env.baseA, "/hub/v1/bridge-admin/join", viewerA, joinReq); code != http.StatusForbidden {
		t.Fatalf("join by non-ops should be 403, got %d", code)
	}
	code, started := r20Hub(t, http.MethodPost, env.baseA, "/hub/v1/bridge-admin/join", opsA, joinReq)
	if code != http.StatusAccepted {
		t.Fatalf("start join failed: %d %v", code, started)
	}
	requestID, _ := started["request_id"].(string)
	if requestID == "" || started["status"] != "pending" {
		t.Fatalf("start join response unexpected: %v", started)
	}

	code, ov := r20Hub(t, http.MethodGet, env.baseB, "/hub/v1/bridge-admin/overview", opsB, nil)
	if code != http.StatusOK || ov["can_ops"] != true || ov["can_approve"] != false {
		t.Fatalf("hub-b overview unexpected: %d %v", code, ov)
	}
	reqs, _ := ov["requests"].([]any)
	if len(reqs) != 1 {
		t.Fatalf("hub-b should show one pending join request: %v", ov["requests"])
	}
	req0, _ := reqs[0].(map[string]any)
	if req0["status"] != "pending" || req0["origin_core_id"] != "hub-a" || req0["origin_bridge_id"] != "hub-a" {
		t.Fatalf("join request view unexpected: %v", req0)
	}
	if fp, _ := req0["origin_fingerprint"].(string); !strings.HasPrefix(fp, "SHA256:") {
		t.Fatalf("join request fingerprint missing: %v", req0)
	}
	if _, hasKey := req0["origin_public_key"]; hasKey {
		t.Fatalf("join request view must not expose raw public key: %v", req0)
	}
	code, ovV := r20Hub(t, http.MethodGet, env.baseB, "/hub/v1/bridge-admin/overview", viewerB, nil)
	if code != http.StatusOK || ovV["can_ops"] != false || ovV["can_approve"] != false {
		t.Fatalf("viewer overview unexpected: %d %v", code, ovV)
	}
	if ids := r20PeerIDs(env.b); len(ids) != 0 {
		t.Fatalf("hub-b must not have peer before approval: %v", ids)
	}
	if ids := r20PeerIDs(env.a); len(ids) != 0 {
		t.Fatalf("hub-a must not have peer before approval: %v", ids)
	}

	decisionPath := "/hub/v1/bridge-admin/requests/" + requestID + "/decision"
	if code, _ := r20Hub(t, http.MethodPost, env.baseB, decisionPath, opsB, map[string]any{"decision": "approved", "comment": "ops cannot approve"}); code != http.StatusForbidden {
		t.Fatalf("decision by ops-only should be 403, got %d", code)
	}
	if code, _ := r20Hub(t, http.MethodPost, env.baseB, decisionPath, viewerB, map[string]any{"decision": "approved"}); code != http.StatusForbidden {
		t.Fatalf("decision by viewer should be 403, got %d", code)
	}
	code, dec := r20Hub(t, http.MethodPost, env.baseB, decisionPath, apprB, map[string]any{"decision": "approved", "comment": "同意建立星桥"})
	if code != http.StatusOK || dec["status"] != "approved" || dec["peer_id"] != "hub-a" {
		t.Fatalf("approve join request failed: %d %v", code, dec)
	}
	if code, _ := r20Hub(t, http.MethodPost, env.baseB, decisionPath, apprB, map[string]any{"decision": "rejected", "comment": "again"}); code != http.StatusConflict {
		t.Fatalf("second decision should be 409, got %d", code)
	}

	r20WaitConnected(t, env.b, "hub-a", true)
	r20WaitConnected(t, env.a, "hub-b", true)
	pa := r19PeerStatus(env.a, "hub-b")
	if pa == nil || pa["origin"] != "invite" || pa["max_sensitivity"] != "S1" || pa["note"] != "R-20 invite bridge" {
		t.Fatalf("hub-a auto-pinned peer unexpected: %v", pa)
	}
	if fp, _ := pa["public_key_fingerprint"].(string); fp != env.b.Bridge.Identity()["fingerprint"] {
		t.Fatalf("hub-a pinned fingerprint mismatch: %v vs %v", fp, env.b.Bridge.Identity()["fingerprint"])
	}
	pb := r19PeerStatus(env.b, "hub-a")
	if pb == nil || pb["origin"] != "invite" || pb["connected"] != true {
		t.Fatalf("hub-b auto-pinned peer unexpected: %v", pb)
	}
	if fp, _ := pb["public_key_fingerprint"].(string); fp != env.a.Bridge.Identity()["fingerprint"] {
		t.Fatalf("hub-b pinned fingerprint mismatch: %v vs %v", fp, env.a.Bridge.Identity()["fingerprint"])
	}
	if env.a.Bridge.Identity()["bridge_id"] != "hub-a" || env.b.Bridge.Identity()["bridge_id"] != "hub-b" {
		t.Fatalf("bridge identities unexpected: %v / %v", env.a.Bridge.Identity(), env.b.Bridge.Identity())
	}
	if detail := r20AuditDetail(env.a, "bridge_peer_added", "peer_id=hub-b"); detail == "" || !strings.Contains(detail, "origin=invite") || !strings.Contains(detail, "request_id="+requestID) {
		t.Fatalf("hub-a auto config audit missing: %q", detail)
	}
	if detail := r20AuditDetail(env.b, "bridge_peer_added", "peer_id=hub-a"); detail == "" || !strings.Contains(detail, "origin=invite") || !strings.Contains(detail, "join_request_id="+requestID) {
		t.Fatalf("hub-b auto config audit missing: %q", detail)
	}
	for _, dec := range []string{"bridge_invitation_created", "bridge_invite_used", "bridge_join_requested", "bridge_join_approved"} {
		if !r19HasAudit(env.b, dec, "") {
			t.Fatalf("hub-b audit missing %s", dec)
		}
	}
	for _, dec := range []string{"bridge_join_started", "bridge_join_completed"} {
		if !r19HasAudit(env.a, dec, "") {
			t.Fatalf("hub-a audit missing %s", dec)
		}
	}
	code, ovA := r20Hub(t, http.MethodGet, env.baseA, "/hub/v1/bridge-admin/overview", opsA, nil)
	if code != http.StatusOK {
		t.Fatalf("hub-a overview failed: %d", code)
	}
	joins, _ := ovA["joins"].([]any)
	if len(joins) != 1 {
		t.Fatalf("hub-a joins unexpected: %v", ovA["joins"])
	}
	if j0, _ := joins[0].(map[string]any); j0["status"] != "approved" || j0["peer_id"] != "hub-b" {
		t.Fatalf("hub-a join record unexpected: %v", j0)
	}
	if _, hasPoll := joins[0].(map[string]any)["poll_token"]; hasPoll {
		t.Fatal("join view must not expose poll token")
	}

	alert, ticket := env.demo.CreateAlert("R20 邀请建桥后跨核委托（双审批）", 2, "checkout-api")
	alice := hub.Identity{
		Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"},
		Scope: []string{"bridge.delegate"}, MaxSensitivity: "S1",
	}
	res := r19SubmitDelegationIntent(t, env.a, alice, "r20-deleg-1", "hub-b", "alert-triage",
		"请确认告警 "+alert.ID+" 对应的工单（R-20 界面重建后）",
		map[string]any{"alert_id": alert.ID, "ticket_id": ticket.ID})
	apA := r19PendingApproval(t, env.a, res.TaskID)
	if apA.ToolName != "bridge.delegate" || apA.TouchpointID != "bridge" {
		t.Fatalf("hub-a approval unexpected: %+v", apA)
	}
	r19Approve(t, env.a, "approver-a", apA, "发起核审批通过（R-20）")
	taskB := r19FindTaskByRequester(t, env.b, "bridge:hub-a")
	apB := r19PendingApproval(t, env.b, taskB.TaskID)
	if apB.ToolName != "alerting.ack_ticket" || apB.Requester != "bridge:hub-a" {
		t.Fatalf("hub-b approval unexpected: %+v", apB)
	}
	r19Approve(t, env.b, "approver-b", apB, "目标核审批通过（R-20）")
	finalA := r19WaitTaskTerminal(t, env.a, res.TaskID, 25*time.Second)
	if finalA.Status != orchestration.TaskSucceeded {
		t.Fatalf("hub-a task final=%s reason=%s", finalA.Status, finalA.Reason)
	}
	finalB := r19WaitTaskTerminal(t, env.b, taskB.TaskID, 25*time.Second)
	if finalB.Status != orchestration.TaskSucceeded {
		t.Fatalf("hub-b task final=%s reason=%s", finalB.Status, finalB.Reason)
	}
	waitUntil(t, 5*time.Second, "ticket acknowledged once", func() bool {
		tk, found := env.demo.GetTicket(ticket.ID)
		return found && tk.Status == "acknowledged" && len(tk.Actions) == 1
	})
	rcptA, found := env.a.Gateway.LookupStoredReceipt(finalA.Steps[0].IdempotencyKey)
	if !found || rcptA == nil || rcptA.Outcome != "succeeded" {
		t.Fatalf("hub-a bridge receipt missing: %v", rcptA)
	}
	approvalsB, _ := env.b.Gov.ListApprovals("")
	okB := false
	for _, ap := range approvalsB {
		if ap.ApprovalID == apB.ApprovalID && ap.Status == governance.ApprovalApproved && len(ap.Approvers) == 1 && ap.Approvers[0] == "approver-b" {
			okB = true
		}
	}
	if !okB {
		t.Fatal("hub-b approval not recorded as approved by approver-b")
	}
	if v, err := env.a.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-a audit invalid: %+v err=%v", v, err)
	}
	if v, err := env.b.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-b audit invalid: %+v err=%v", v, err)
	}
	for _, dec := range []string{"bridge_delegation_sent", "bridge_delegation_completed", "matched"} {
		if !r19HasAudit(env.a, dec, "") {
			t.Fatalf("hub-a delegation audit missing %s", dec)
		}
	}
	if !r19HasAudit(env.b, "bridge_delegation_accepted", "") || !r19HasAudit(env.b, "matched", "") {
		t.Fatal("hub-b delegation audit missing")
	}
}

func TestR20BridgeInviteRejectionExpiryAndErrors(t *testing.T) {
	env := r20StartEnv(t)
	opsA := r20OpsToken(env, "a")
	opsB := r20OpsToken(env, "b")
	apprB := r20ApproverToken(env, "b")

	code, inv := r20Hub(t, http.MethodPost, env.baseB, "/hub/v1/bridge-admin/invitations", opsB, map[string]any{"confirm": true})
	if code != http.StatusCreated {
		t.Fatalf("create invitation failed: %d %v", code, inv)
	}
	inviteCode := inv["code"].(string)
	code, started := r20Hub(t, http.MethodPost, env.baseA, "/hub/v1/bridge-admin/join", opsA, map[string]any{
		"endpoint": env.baseB, "invite_code": inviteCode, "allowed_depts": []string{"it-ops"}, "max_sensitivity": "S1", "confirm": true,
	})
	if code != http.StatusAccepted {
		t.Fatalf("start join failed: %d %v", code, started)
	}
	requestID := started["request_id"].(string)
	decisionPath := "/hub/v1/bridge-admin/requests/" + requestID + "/decision"
	if code, _ := r20Hub(t, http.MethodPost, env.baseB, decisionPath, apprB, map[string]any{"decision": "rejected"}); code != http.StatusBadRequest {
		t.Fatalf("reject without reason should be 400, got %d", code)
	}
	code, dec := r20Hub(t, http.MethodPost, env.baseB, decisionPath, apprB, map[string]any{"decision": "rejected", "comment": "未通过安全评估"})
	if code != http.StatusOK || dec["status"] != "rejected" {
		t.Fatalf("reject failed: %d %v", code, dec)
	}
	waitUntil(t, 8*time.Second, "hub-a observes rejection", func() bool {
		c, ov := r20Hub(t, http.MethodGet, env.baseA, "/hub/v1/bridge-admin/overview", opsA, nil)
		if c != http.StatusOK {
			return false
		}
		joins, _ := ov["joins"].([]any)
		if len(joins) != 1 {
			return false
		}
		j, _ := joins[0].(map[string]any)
		reason, _ := j["reason"].(string)
		return j["status"] == "rejected" && strings.Contains(reason, "未通过安全评估")
	})
	if len(r20PeerIDs(env.a)) != 0 || len(r20PeerIDs(env.b)) != 0 {
		t.Fatalf("rejected join must not configure peers: %v / %v", r20PeerIDs(env.a), r20PeerIDs(env.b))
	}
	waitUntil(t, 5*time.Second, "rejection audit recorded on both sides", func() bool {
		return r19HasAudit(env.b, "bridge_join_rejected", "未通过安全评估") && r19HasAudit(env.a, "bridge_join_rejected", "")
	})
	code, ovB := r20Hub(t, http.MethodGet, env.baseB, "/hub/v1/bridge-admin/overview", opsB, nil)
	if code != http.StatusOK {
		t.Fatalf("hub-b overview failed: %d", code)
	}
	invs, _ := ovB["invitations"].([]any)
	if len(invs) != 1 || invs[0].(map[string]any)["status"] != "rejected" {
		t.Fatalf("rejected invite status unexpected: %v", ovB["invitations"])
	}
	if _, hasCode := invs[0].(map[string]any)["code"]; hasCode {
		t.Fatal("invitation list must not expose invite code")
	}
	if code, _ := r20Hub(t, http.MethodPost, env.baseA, "/hub/v1/bridge-admin/join", opsA, map[string]any{
		"endpoint": env.baseB, "invite_code": inviteCode, "allowed_depts": []string{"it-ops"}, "max_sensitivity": "S1", "confirm": true,
	}); code != http.StatusBadRequest {
		t.Fatalf("reusing rejected invite should be rejected (400), got %d", code)
	}

	code, invExp := r20Hub(t, http.MethodPost, env.baseB, "/hub/v1/bridge-admin/invitations", opsB, map[string]any{"ttl_ms": 120, "confirm": true})
	if code != http.StatusCreated {
		t.Fatalf("create short ttl invitation failed: %d %v", code, invExp)
	}
	time.Sleep(220 * time.Millisecond)
	code, expResp := r20Hub(t, http.MethodPost, env.baseA, "/hub/v1/bridge-admin/join", opsA, map[string]any{
		"endpoint": env.baseB, "invite_code": invExp["code"].(string), "allowed_depts": []string{"it-ops"}, "max_sensitivity": "S1", "confirm": true,
	})
	if code != http.StatusBadRequest || !strings.Contains(expResp["message"].(string), "expired") {
		t.Fatalf("expired invite should be rejected with expired message: %d %v", code, expResp)
	}
	if code, bad := r20Hub(t, http.MethodPost, env.baseA, "/hub/v1/bridge-admin/join", opsA, map[string]any{
		"endpoint": env.baseB, "invite_code": "sbinv1.broken", "allowed_depts": []string{"it-ops"}, "max_sensitivity": "S1", "confirm": true,
	}); code != http.StatusBadRequest || !strings.Contains(bad["message"].(string), "malformed") {
		t.Fatalf("malformed invite code should be 400: %d %v", code, bad)
	}
	if code, _ := r20Hub(t, http.MethodPost, env.baseA, "/hub/v1/bridge-admin/join", opsA, map[string]any{
		"endpoint": env.baseB, "invite_code": inviteCode, "allowed_depts": []string{"it-ops"}, "max_sensitivity": "S1",
	}); code != http.StatusBadRequest {
		t.Fatalf("join without confirm should be 400, got %d", code)
	}
	if v, err := env.a.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-a audit invalid: %+v err=%v", v, err)
	}
	if v, err := env.b.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-b audit invalid: %+v err=%v", v, err)
	}
}
