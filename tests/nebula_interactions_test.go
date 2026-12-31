package tests

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/bridge"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/shared/sign"
)

func nebulaJSONMap(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNebulaDelegationPullsManifestSummaryOnDemandAndAuditCorrelationChain(t *testing.T) {
	env := r23StartEnv(t)
	_, _ = r24SetupDualCoreGrants(t, env)
	opsToken := "test-admin-token"
	alert, ticket := env.demo.CreateAlert("Nebula 按需拉取细清单", 2, "checkout-api")
	alice := hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, Scope: []string{"bridge.delegate"}, MaxSensitivity: "S1"}
	res := r19SubmitDelegationIntent(t, env.a, alice, "nebula-ondemand-1", "hub-b", "alert-triage",
		"请确认告警 "+alert.ID+" 对应的工单（按需拉取细清单摘要）",
		map[string]any{"alert_id": alert.ID, "ticket_id": ticket.ID})
	apA := r19PendingApproval(t, env.a, res.TaskID)
	r19Approve(t, env.a, "approver-a", apA, "发起核审批通过")
	taskB := r19FindTaskByRequester(t, env.b, "bridge:hub-a")
	if taskB == nil || taskB.Federation == nil {
		t.Fatalf("hub-b inbound task missing federation context")
	}
	apB := r19PendingApproval(t, env.b, taskB.TaskID)
	r19Approve(t, env.b, "approver-b", apB, "目标核审批通过")
	finalA := r19WaitTaskTerminal(t, env.a, res.TaskID, 25*time.Second)
	if finalA.Status != orchestration.TaskSucceeded {
		t.Fatalf("hub-a task final=%s reason=%s", finalA.Status, finalA.Reason)
	}
	outA := r24OutRecord(t, env.a, finalA.Steps[0].IdempotencyKey)
	capRef, _ := outA["capability_ref"].(map[string]any)
	if capRef == nil {
		t.Fatalf("out record missing capability_ref: %v", outA)
	}
	manifestDigest := r24String(capRef["manifest_digest"])
	if !strings.HasPrefix(manifestDigest, "sha256:") || len(manifestDigest) < 20 {
		t.Fatalf("delegation should carry on-demand manifest_digest, got %q", manifestDigest)
	}
	if cardDigest := r24String(capRef["card_digest"]); !strings.HasPrefix(cardDigest, "sha256:") {
		t.Fatalf("delegation should fill cached peer card_digest, got %q", cardDigest)
	}
	code, direct := r25DirectManifest(t, env, "alert-triage", "1.0.0")
	if code != http.StatusOK {
		t.Fatalf("direct manifest pull failed: %d %v", code, direct)
	}
	if r24String(direct["manifest_digest"]) != manifestDigest {
		t.Fatalf("delegation manifest_digest=%s differs from live=%s", manifestDigest, r24String(direct["manifest_digest"]))
	}
	code, pull := r20Control(t, http.MethodPost, env.a.ControlAddr(), "/api/admin/bridge/peers/hub-b/capability-manifests/pull", opsToken, map[string]any{
		"skill_id": "alert-triage", "version": "1.0.0",
	})
	if code != http.StatusOK {
		t.Fatalf("admin manifest pull failed: %d %v", code, pull)
	}
	summary, _ := pull["summary"].(map[string]any)
	if summary == nil || summary["manifest_digest"] != manifestDigest || summary["domain"] != "alerting" || summary["purpose"] == "" {
		t.Fatalf("manifest summary unexpected: %v", pull)
	}
	if _, leaked := summary["signature"]; leaked {
		t.Fatalf("manifest summary must not include signature: %v", summary)
	}
	if !r19HasAudit(env.a, "bridge_capability_manifest_pulled", "skill_id=alert-triage") {
		t.Fatalf("manifest pull audit missing on hub-a")
	}
	if !r19HasAudit(env.a, "bridge_capability_manifest_pulled", "manifest_digest="+manifestDigest) {
		t.Fatalf("manifest pull audit missing digest")
	}
	code, badPull := r20Control(t, http.MethodPost, env.a.ControlAddr(), "/api/admin/bridge/peers/hub-b/capability-manifests/pull", opsToken, map[string]any{
		"skill_id": "no.such.skill", "version": "1.0.0",
	})
	if code != http.StatusNotFound {
		t.Fatalf("unknown skill manifest pull should 404: %d %v", code, badPull)
	}
	if !r19HasAudit(env.a, "bridge_capability_manifest_pull_failed", "skill_id=no.such.skill") {
		t.Fatalf("manifest pull failure audit missing")
	}
	corr := taskB.Federation.CorrelationID
	opsA := env.mint("a", "user/it-ops", []string{"platform_ops", "oncall"}, []string{"*"}, "S3")
	opsB := env.mint("b", "user/it-ops", []string{"platform_ops", "oncall"}, []string{"*"}, "S3")
	code, respA := r20Hub(t, http.MethodGet, env.baseA, "/hub/v1/audit?limit=200&correlation_id="+corr, opsA, nil)
	if code != http.StatusOK || respA["correlation_id"] != corr {
		t.Fatalf("hub-a correlation audit query failed: %d %v", code, respA)
	}
	recsA := r23AnyToMaps(respA["records"])
	if r24FindAudit(recsA, "bridge_delegation_sent") == nil || r24FindAudit(recsA, "task_created") == nil {
		t.Fatalf("hub-a correlation audit missing records: %d", len(recsA))
	}
	tasksA := r23AnyToMaps(respA["tasks"])
	if len(tasksA) != 1 || tasksA[0]["task_id"] != res.TaskID || tasksA[0]["correlation_id"] != corr {
		t.Fatalf("hub-a correlation tasks unexpected: %v", respA["tasks"])
	}
	code, respB := r20Hub(t, http.MethodGet, env.baseB, "/hub/v1/audit?limit=200&correlation_id="+corr, opsB, nil)
	if code != http.StatusOK || respB["correlation_id"] != corr {
		t.Fatalf("hub-b correlation audit query failed: %d %v", code, respB)
	}
	recsB := r23AnyToMaps(respB["records"])
	if r24FindAudit(recsB, "bridge_delegation_accepted") == nil || r24FindAudit(recsB, "task_created") == nil {
		t.Fatalf("hub-b correlation audit missing records: %d", len(recsB))
	}
	createdB := r24FindAudit(recsB, "task_created")
	if createdB == nil || createdB["correlation_id"] != corr {
		t.Fatalf("hub-b task_created missing correlation_id: %v", createdB)
	}
	chain, _ := createdB["act_chain"].([]any)
	if len(chain) != 4 || chain[0] != "alice" || chain[1] != "bridge-peer/hub-a" || chain[2] != "bridge:hub-a" || chain[3] != "agentos-core" {
		t.Fatalf("hub-b act_chain extension unexpected: %v", createdB["act_chain"])
	}
	tasksB := r23AnyToMaps(respB["tasks"])
	if len(tasksB) != 1 || tasksB[0]["task_id"] != taskB.TaskID || tasksB[0]["correlation_id"] != corr {
		t.Fatalf("hub-b correlation tasks unexpected: %v", respB["tasks"])
	}
	if v, err := env.a.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-a audit chain invalid: %+v %v", v, err)
	}
	if v, err := env.b.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-b audit chain invalid: %+v %v", v, err)
	}
}

func TestNebulaCapabilityGrantBatchExplicitApprovalAndIndividualRevoke(t *testing.T) {
	env := r23StartEnv(t)
	opsToken := "test-admin-token"
	approverToken := "approver-token-b"
	peerPath := "/api/admin/bridge/peers/hub-a/capability-grants"
	items := []any{
		map[string]any{"direction": "outbound_expose", "domain": "alerting", "skill_id": "alert-triage", "version_constraint": "=1.0.0", "max_sensitivity": "S1"},
		map[string]any{"direction": "outbound_expose", "domain": "alerting", "skill_id": "alert-brief", "version_constraint": "=1.0.0", "max_sensitivity": "S1"},
		map[string]any{"direction": "inbound_use", "domain": "ticketing", "skill_id": "ticket-summary", "version_constraint": "=1.0.0", "max_sensitivity": "S1"},
	}
	code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath, opsToken, map[string]any{"confirm": true, "items": items})
	if code != http.StatusCreated {
		t.Fatalf("batch grant request failed: %d %v", code, resp)
	}
	created := r23AnyToMaps(resp["grants"])
	if len(created) != 3 {
		t.Fatalf("batch request should create 3 explicit grants, got %d: %v", len(created), resp)
	}
	ids := []string{}
	for _, g := range created {
		if g["state"] != "pending_approval" {
			t.Fatalf("new batch grant should be pending: %v", g)
		}
		id := r24String(g["grant_id"])
		if id == "" {
			t.Fatalf("grant_id missing: %v", g)
		}
		ids = append(ids, id)
	}
	if ids[0] == ids[1] || ids[1] == ids[2] || ids[0] == ids[2] {
		t.Fatalf("batch grants must have distinct ids: %v", ids)
	}
	wildcard := []any{map[string]any{"direction": "outbound_expose", "domain": "alerting", "skill_id": "*", "version_constraint": "=1.0.0", "max_sensitivity": "S1"}}
	if code, _ := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath, opsToken, map[string]any{"confirm": true, "items": wildcard}); code != http.StatusBadRequest {
		t.Fatalf("wildcard grant must be 400, got %d", code)
	}
	batchPath := "/api/admin/bridge/capability-grants/batch-decision"
	pick := []any{map[string]any{"peer_id": "hub-a", "grant_id": ids[0]}, map[string]any{"peer_id": "hub-a", "grant_id": ids[1]}}
	if code, _ := r20Control(t, http.MethodPost, env.b.ControlAddr(), batchPath, opsToken, map[string]any{"confirm": true, "decision": "approved", "items": pick}); code != http.StatusForbidden {
		t.Fatalf("ops without approver must not batch approve: %d", code)
	}
	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), batchPath, approverToken, map[string]any{"decision": "approved", "items": pick}); code != http.StatusBadRequest || resp["error"] != "confirmation_required" {
		t.Fatalf("batch decision without confirm should 400: %d %v", code, resp)
	}
	if code, _ := r20Control(t, http.MethodPost, env.b.ControlAddr(), batchPath, approverToken, map[string]any{"confirm": true, "decision": "approved", "items": []any{}}); code != http.StatusBadRequest {
		t.Fatalf("batch decision without explicit items should 400: %d", code)
	}
	dup := []any{pick[0], pick[0]}
	if code, _ := r20Control(t, http.MethodPost, env.b.ControlAddr(), batchPath, approverToken, map[string]any{"confirm": true, "decision": "approved", "items": dup}); code != http.StatusBadRequest {
		t.Fatalf("duplicate items in batch decision should 400: %d", code)
	}
	mixed := []any{map[string]any{"peer_id": "hub-a", "grant_id": ids[2]}, map[string]any{"peer_id": "hub-a", "grant_id": "cg-not-exist"}}
	if code, _ := r20Control(t, http.MethodPost, env.b.ControlAddr(), batchPath, approverToken, map[string]any{"confirm": true, "decision": "approved", "items": mixed}); code != http.StatusNotFound {
		t.Fatalf("batch decision with missing grant should 404: %d", code)
	}
	afterFail := r23GrantList(t, env.b.ControlAddr(), opsToken, "hub-a")
	if g := r23FindGrant(afterFail, ids[2]); g == nil || g["state"] != "pending_approval" {
		t.Fatalf("failed batch must not partially approve: %v", g)
	}
	code, appr := r20Control(t, http.MethodPost, env.b.ControlAddr(), batchPath, approverToken, map[string]any{"confirm": true, "decision": "approved", "comment": "逐项核对后批准", "items": pick})
	if code != http.StatusOK {
		t.Fatalf("batch approval failed: %d %v", code, appr)
	}
	approved := r23AnyToMaps(appr["grants"])
	if len(approved) != 2 {
		t.Fatalf("batch approval should return 2 grants: %v", appr)
	}
	grants := r23GrantList(t, env.b.ControlAddr(), opsToken, "hub-a")
	g0 := r23FindGrant(grants, ids[0])
	g1 := r23FindGrant(grants, ids[1])
	g2 := r23FindGrant(grants, ids[2])
	if g0["state"] != "active" || g1["state"] != "active" || g2["state"] != "pending_approval" {
		t.Fatalf("batch states unexpected: %v %v %v", g0["state"], g1["state"], g2["state"])
	}
	for _, g := range []map[string]any{g0, g1} {
		approvals, _ := g["approvals"].([]any)
		if len(approvals) != 1 {
			t.Fatalf("each batch-approved grant needs its own approval entry: %v", g)
		}
		first, _ := approvals[0].(map[string]any)
		if first["subject"] != "approver-b" || first["decision"] != "approved" {
			t.Fatalf("approval entry unexpected: %v", first)
		}
	}
	code, rev := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath+"/"+ids[0]+"/revoke", opsToken, map[string]any{"confirm": true, "reason": "单独吊销演练"})
	if code != http.StatusOK {
		t.Fatalf("individual revoke failed: %d %v", code, rev)
	}
	grants = r23GrantList(t, env.b.ControlAddr(), opsToken, "hub-a")
	g0 = r23FindGrant(grants, ids[0])
	g1 = r23FindGrant(grants, ids[1])
	if g0["state"] != "revoked" || g1["state"] != "active" {
		t.Fatalf("individual revoke should not affect sibling grant: revoked=%v sibling=%v", g0["state"], g1["state"])
	}
	if !r19HasAudit(env.b, "bridge_capability_grant_revoked", "grant_id="+ids[0]) {
		t.Fatalf("individual revoke audit missing")
	}
	if detail := r20AuditDetail(env.b, "bridge_capability_grant_approved", "grant_id="+ids[1]); detail == "" || !strings.Contains(detail, "approver=approver-b") {
		t.Fatalf("batch approval audit missing per-grant entry: %q", detail)
	}
	if v, err := env.b.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-b audit chain invalid: %+v %v", v, err)
	}
}

func TestNebulaCapabilityCardDiffRenewalAndRenew(t *testing.T) {
	env := r23StartEnv(t)
	opsToken := "test-admin-token"
	r24SwitchGrantsMode(t, env.b.ControlAddr(), "hub-a", opsToken)
	bOut := r24CreateAndApproveGrant(t, env.b.ControlAddr(), opsToken, "approver-token-b", "hub-a", map[string]any{
		"direction": "outbound_expose", "domain": "alerting", "skill_id": "alert-triage",
		"version_constraint": "=1.0.0", "max_sensitivity": "S1",
	})
	card1, err := env.a.Bridge.FetchCapabilityCard("hub-b")
	if err != nil {
		t.Fatalf("fetch card baseline: %v", err)
	}
	r24GrantAction(t, env.b.ControlAddr(), opsToken, "hub-a", bOut, "suspend", "差异演练")
	card2, err := env.a.Bridge.FetchCapabilityCard("hub-b")
	if err != nil {
		t.Fatalf("fetch card after suspend: %v", err)
	}
	if card2.CardVersion != card1.CardVersion+1 || card2.PreviousDigest != card1.CardDigest {
		t.Fatalf("card chain unexpected: v=%d prev=%s want=%s", card2.CardVersion, card2.PreviousDigest, card1.CardDigest)
	}
	status := r19PeerStatus(env.a, "hub-b")
	ccRaw, _ := json.Marshal(status["capability_card"])
	cc := map[string]any{}
	_ = json.Unmarshal(ccRaw, &cc)
	diff, _ := cc["diff"].(map[string]any)
	if diff == nil {
		t.Fatalf("capability card diff missing after version change: %s", string(ccRaw))
	}
	removed := r23AnyToMaps(diff["removed"])
	if len(removed) != 1 || removed[0]["skill_id"] != "alert-triage" {
		t.Fatalf("diff removed unexpected: %v", diff["removed"])
	}
	if diff["renewal_only"] == true || diff["from_version"] != float64(card1.CardVersion) || diff["to_version"] != float64(card2.CardVersion) {
		t.Fatalf("diff metadata unexpected: %v", diff)
	}
	renewal, _ := cc["renewal"].(map[string]any)
	if renewal == nil || renewal["state"] != "ok" || renewal["warn_before_ms"] == nil || renewal["due"] != false {
		t.Fatalf("renewal state unexpected: %v", cc["renewal"])
	}
	r24GrantAction(t, env.b.ControlAddr(), opsToken, "hub-a", bOut, "resume", "")
	card3, err := env.a.Bridge.FetchCapabilityCard("hub-b")
	if err != nil {
		t.Fatalf("fetch card after resume: %v", err)
	}
	if card3.CardVersion != card2.CardVersion+1 || card3.PreviousDigest != card2.CardDigest {
		t.Fatalf("card chain after resume unexpected: v=%d prev=%s", card3.CardVersion, card3.PreviousDigest)
	}
	status = r19PeerStatus(env.a, "hub-b")
	ccRaw, _ = json.Marshal(status["capability_card"])
	cc = map[string]any{}
	_ = json.Unmarshal(ccRaw, &cc)
	diff, _ = cc["diff"].(map[string]any)
	added := r23AnyToMaps(diff["added"])
	if diff == nil || len(added) != 1 || added[0]["skill_id"] != "alert-triage" {
		t.Fatalf("diff added unexpected: %s", string(ccRaw))
	}
	bStatus := nebulaJSONMap(t, r19PeerStatus(env.b, "hub-a"))
	bCard, _ := bStatus["capability_card"].(map[string]any)
	localBefore := int64(0)
	if v, ok := bCard["local_version"].(float64); ok {
		localBefore = int64(v)
	}
	code, renewed := r20Control(t, http.MethodPost, env.b.ControlAddr(), "/api/admin/bridge/peers/hub-a/capability-card/renew", opsToken, map[string]any{"confirm": true})
	if code != http.StatusOK {
		t.Fatalf("renew local card failed: %d %v", code, renewed)
	}
	renewedCard, _ := renewed["capability_card"].(map[string]any)
	newVersion := int64(0)
	if v, ok := renewedCard["local_version"].(float64); ok {
		newVersion = int64(v)
	}
	if newVersion <= localBefore {
		t.Fatalf("local card version should advance on renew: before=%d after=%d card=%v", localBefore, newVersion, renewedCard)
	}
	if !r19HasAudit(env.b, "bridge_capability_card_renewed", "peer_id=hub-a") {
		t.Fatalf("card renew audit missing")
	}
	if localRenewal, _ := renewedCard["local_renewal"].(map[string]any); localRenewal == nil || localRenewal["state"] != "ok" {
		t.Fatalf("local renewal view unexpected: %v", renewedCard["local_renewal"])
	}
	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), "/api/admin/bridge/peers/hub-a/capability-card/renew", opsToken, map[string]any{}); code != http.StatusBadRequest || resp["error"] != "confirmation_required" {
		t.Fatalf("card renew without confirm should 400: %d %v", code, resp)
	}
	if code, resp := r20Control(t, http.MethodPost, env.a.ControlAddr(), "/api/admin/bridge/peers/hub-b/capability-card/refresh", opsToken, map[string]any{}); code != http.StatusBadRequest || resp["error"] != "confirmation_required" {
		t.Fatalf("card refresh without confirm should 400: %d %v", code, resp)
	}
	code, refreshed := r20Control(t, http.MethodPost, env.a.ControlAddr(), "/api/admin/bridge/peers/hub-b/capability-card/refresh", opsToken, map[string]any{"confirm": true})
	if code != http.StatusOK {
		t.Fatalf("refresh peer card failed: %d %v", code, refreshed)
	}
	rc, _ := refreshed["capability_card"].(map[string]any)
	if rc == nil || rc["verified"] != true {
		t.Fatalf("refreshed card view unexpected: %v", refreshed)
	}
	if detail := r20AuditDetail(env.a, "bridge_capability_card_refreshed", "peer_id=hub-b"); !strings.Contains(detail, "result=ok") || !strings.Contains(detail, "card_version=") || strings.Contains(detail, "private") || strings.Contains(detail, "token") {
		t.Fatalf("card refresh audit missing result/version or leaked secret: %q", detail)
	}
	if v, err := env.a.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-a audit chain invalid: %+v %v", v, err)
	}
}

func TestNebulaBridgeIdentityKeyRotationGovernanceAndInterop(t *testing.T) {
	env := r23StartEnv(t)
	opsToken := "test-admin-token"
	approverToken := "approver-token-b"
	code, idnBefore := r20Control(t, http.MethodGet, env.b.ControlAddr(), "/api/admin/bridge/identity", opsToken, nil)
	if code != http.StatusOK {
		t.Fatalf("bridge identity before rotation failed: %d %v", code, idnBefore)
	}
	oldPub := r24String(idnBefore["public_key"])
	oldFp := r24String(idnBefore["fingerprint"])
	oldKeyRaw, rerr := os.ReadFile(filepath.Join(env.dirB, "bridge.key"))
	if rerr != nil {
		t.Fatalf("read bridge key before rotation: %v", rerr)
	}
	oldCard, cerr := env.a.Bridge.FetchCapabilityCard("hub-b")
	if cerr != nil || oldCard == nil {
		t.Fatalf("fetch old capability card before rotation: card=%+v err=%v", oldCard, cerr)
	}
	if code, _ := r20Control(t, http.MethodGet, env.b.ControlAddr(), "/api/admin/bridge/key-rotation", "auditor-token-b", nil); code != http.StatusForbidden {
		t.Fatalf("control key-rotation overview must reject auditor: %d", code)
	}
	auditorTok := env.mint("b", "auditor.li", []string{"auditor"}, []string{"*"}, "S3")
	if code, _ := r20Hub(t, http.MethodGet, env.baseB, "/hub/v1/bridge-admin/key-rotation", auditorTok, nil); code != http.StatusForbidden {
		t.Fatalf("northbound key-rotation overview must reject auditor: %d", code)
	}
	if code, ov := r20Control(t, http.MethodGet, env.b.ControlAddr(), "/api/admin/bridge/key-rotation", opsToken, nil); code != http.StatusOK || ov["current_fingerprint"] != oldFp {
		t.Fatalf("control key-rotation overview for ops failed: %d %v", code, ov)
	}
	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), "/api/admin/bridge/key-rotation", opsToken, map[string]any{"reason": "缺确认"}); code != http.StatusBadRequest || resp["error"] != "confirmation_required" {
		t.Fatalf("rotation request without confirm should 400: %d %v", code, resp)
	}
	if code, _ := r20Control(t, http.MethodPost, env.b.ControlAddr(), "/api/admin/bridge/key-rotation", opsToken, map[string]any{"confirm": true, "reason": ""}); code != http.StatusBadRequest {
		t.Fatalf("rotation request without reason should 400: %d", code)
	}
	selfTok := env.mint("b", "self-rotator", []string{"platform_ops", "approver"}, []string{"*"}, "S3")
	code, selfReq := r20Hub(t, http.MethodPost, env.baseB, "/hub/v1/bridge-admin/key-rotation", selfTok, map[string]any{"confirm": true, "reason": "双角色自审批演练"})
	if code != http.StatusCreated {
		t.Fatalf("northbound rotation request failed: %d %v", code, selfReq)
	}
	selfRec, _ := selfReq["rotation"].(map[string]any)
	selfID := r24String(selfRec["rotation_id"])
	if !strings.HasPrefix(selfID, "kr-") || selfRec["status"] != "pending_approval" || selfRec["old_fingerprint"] != oldFp {
		t.Fatalf("rotation request record unexpected: %v", selfReq)
	}
	if code, _ := r20Control(t, http.MethodPost, env.b.ControlAddr(), "/api/admin/bridge/key-rotation", opsToken, map[string]any{"confirm": true, "reason": "应冲突"}); code != http.StatusConflict {
		t.Fatalf("second pending rotation request should conflict: %d", code)
	}
	if code, _ := r20Hub(t, http.MethodPost, env.baseB, "/hub/v1/bridge-admin/key-rotation/"+selfID+"/decision", selfTok, map[string]any{"confirm": true, "decision": "approved"}); code != http.StatusForbidden {
		t.Fatalf("self approval must be forbidden: %d", code)
	}
	if code, _ := r20Control(t, http.MethodPost, env.b.ControlAddr(), "/api/admin/bridge/key-rotation/"+selfID+"/decision", opsToken, map[string]any{"confirm": true, "decision": "approved"}); code != http.StatusForbidden {
		t.Fatalf("ops without approver must not decide rotation: %d", code)
	}
	code, rejected := r20Control(t, http.MethodPost, env.b.ControlAddr(), "/api/admin/bridge/key-rotation/"+selfID+"/decision", approverToken, map[string]any{"confirm": true, "decision": "rejected", "comment": "演练拒绝"})
	if code != http.StatusOK {
		t.Fatalf("reject rotation failed: %d %v", code, rejected)
	}
	rejRec, _ := rejected["rotation"].(map[string]any)
	if rejRec["status"] != "rejected" || r24String(rejRec["new_fingerprint"]) != "" {
		t.Fatalf("rejected rotation record unexpected: %v", rejected)
	}
	code, idnStill := r20Control(t, http.MethodGet, env.b.ControlAddr(), "/api/admin/bridge/identity", opsToken, nil)
	if code != http.StatusOK || r24String(idnStill["fingerprint"]) != oldFp || r24String(idnStill["public_key"]) != oldPub {
		t.Fatalf("rejected rotation must not change key: %v", idnStill)
	}
	if !r19HasAudit(env.b, "bridge_identity_key_rotation_rejected", "rotation_id="+selfID) {
		t.Fatalf("rotation rejected audit missing")
	}
	code, reqResp := r20Control(t, http.MethodPost, env.b.ControlAddr(), "/api/admin/bridge/key-rotation", opsToken, map[string]any{"confirm": true, "reason": "测试桥临时密钥轮换验证"})
	if code != http.StatusCreated {
		t.Fatalf("rotation request failed: %d %v", code, reqResp)
	}
	reqRec, _ := reqResp["rotation"].(map[string]any)
	rotationID := r24String(reqRec["rotation_id"])
	code, ovResp := r20Control(t, http.MethodGet, env.b.ControlAddr(), "/api/admin/bridge/peers", opsToken, nil)
	if code != http.StatusOK {
		t.Fatalf("overview failed: %d %v", code, ovResp)
	}
	if kr, _ := ovResp["key_rotation"].(map[string]any); kr == nil || kr["pending"] == nil {
		t.Fatalf("overview key_rotation pending missing: %v", ovResp["key_rotation"])
	}
	env.b.Audit.SetFailureMode(audit.FailureBlock)
	env.b.Audit.SetFailHook(func(rec audit.Record) error {
		if rec.Decision == "bridge_identity_key_rotation_approved" || rec.Decision == "bridge_identity_key_rotation_rotated" {
			return errors.New("injected rotation audit failure")
		}
		return nil
	})
	code, rolledBack := r20Control(t, http.MethodPost, env.b.ControlAddr(), "/api/admin/bridge/key-rotation/"+rotationID+"/decision", approverToken, map[string]any{"confirm": true, "decision": "approved", "comment": "审计失败回滚演练"})
	if code != http.StatusInternalServerError {
		t.Fatalf("rotation approval with audit failure should fail: %d %v", code, rolledBack)
	}
	env.b.Audit.SetFailHook(nil)
	env.b.Audit.SetFailureMode(audit.FailureOutbox)
	code, idnRolled := r20Control(t, http.MethodGet, env.b.ControlAddr(), "/api/admin/bridge/identity", opsToken, nil)
	if code != http.StatusOK || r24String(idnRolled["fingerprint"]) != oldFp || r24String(idnRolled["public_key"]) != oldPub {
		t.Fatalf("failed rotation must roll back identity: %v", idnRolled)
	}
	rolledKeyRaw, rerr := os.ReadFile(filepath.Join(env.dirB, "bridge.key"))
	if rerr != nil || string(rolledKeyRaw) != string(oldKeyRaw) {
		t.Fatalf("failed rotation must roll back key file: err=%v", rerr)
	}
	if regPubAfterFail, gerr := env.b.Registry.PublicKey("bridge"); gerr != nil || len(regPubAfterFail) != 32 || sign.EncodePublicKey(regPubAfterFail) != oldPub {
		t.Fatalf("failed rotation must roll back gateway builtin key: %v", gerr)
	}
	if code, ovRolled := r20Control(t, http.MethodGet, env.b.ControlAddr(), "/api/admin/bridge/key-rotation", opsToken, nil); code != http.StatusOK || ovRolled["pending"] == nil {
		t.Fatalf("failed rotation must keep request pending: %d %v", code, ovRolled)
	}
	if r19HasAudit(env.b, "bridge_identity_key_rotation_approved", "rotation_id="+rotationID) || r19HasAudit(env.b, "bridge_identity_key_rotated", "rotation_id="+rotationID) {
		t.Fatalf("failed rotation must not leave approval/rotation audit records")
	}
	code, decided := r20Control(t, http.MethodPost, env.b.ControlAddr(), "/api/admin/bridge/key-rotation/"+rotationID+"/decision", approverToken, map[string]any{"confirm": true, "decision": "approved", "comment": "双人审批通过"})
	if code != http.StatusOK {
		t.Fatalf("approve rotation failed: %d %v", code, decided)
	}
	rec, _ := decided["rotation"].(map[string]any)
	newFp := r24String(rec["new_fingerprint"])
	if rec["status"] != "completed" || rec["old_fingerprint"] != oldFp || newFp == "" || newFp == oldFp || rec["completed_at_ms"] == nil {
		t.Fatalf("completed rotation record unexpected: %v", decided)
	}
	code, idnAfter := r20Control(t, http.MethodGet, env.b.ControlAddr(), "/api/admin/bridge/identity", opsToken, nil)
	if code != http.StatusOK {
		t.Fatalf("identity after rotation failed: %d %v", code, idnAfter)
	}
	newPub := r24String(idnAfter["public_key"])
	newFp2 := r24String(idnAfter["fingerprint"])
	if newPub == oldPub || newFp2 != newFp {
		t.Fatalf("identity after rotation unexpected: old=%s new=%s fp=%s", oldPub, newPub, newFp2)
	}
	newKeyRaw, rerr := os.ReadFile(filepath.Join(env.dirB, "bridge.key"))
	if rerr != nil || string(newKeyRaw) == string(oldKeyRaw) {
		t.Fatalf("bridge key file should be replaced after rotation: err=%v", rerr)
	}
	prevRaw, perr := os.ReadFile(filepath.Join(env.dirB, "bridge.key.prev"))
	if perr != nil || string(prevRaw) != string(oldKeyRaw) {
		t.Fatalf("bridge key backup .prev should preserve old key: err=%v", perr)
	}
	if !r19HasAudit(env.b, "bridge_identity_key_rotation_requested", "rotation_id="+rotationID) ||
		!r19HasAudit(env.b, "bridge_identity_key_rotation_approved", "rotation_id="+rotationID) ||
		!r19HasAudit(env.b, "bridge_identity_key_rotated", "new_fingerprint="+newFp) {
		t.Fatalf("rotation audit events missing")
	}
	if detail := r20AuditDetail(env.b, "bridge_identity_key_rotated", "rotation_id="+rotationID); strings.Contains(detail, "private") || strings.Contains(detail, oldPub) || strings.Contains(detail, newPub) {
		t.Fatalf("rotation audit must not contain keys: %q", detail)
	}
	regPub, gerr := env.b.Registry.PublicKey("bridge")
	if gerr != nil || string(regPub) == "" || len(regPub) != 32 {
		t.Fatalf("bridge builtin registry public key missing: %v", gerr)
	}
	regIdentityPub := env.b.Bridge.PublicKey()
	if string(regPub) != string(regIdentityPub) || string(regIdentityPub) == oldPub {
		t.Fatalf("gateway builtin public key should be rotated in place")
	}
	if _, ferr := env.a.Bridge.FetchCapabilityCard("hub-b"); ferr == nil {
		t.Fatalf("peer with old pin must reject rotated capability card before pin update")
	}
	statusBeforePin := nebulaJSONMap(t, r19PeerStatus(env.a, "hub-b"))
	ccBeforePin, _ := statusBeforePin["capability_card"].(map[string]any)
	if ccBeforePin == nil || ccBeforePin["verified"] != false || ccBeforePin["error"] != "key_mismatch" {
		t.Fatalf("old pin must leave peer card unverified fail-closed: %v", ccBeforePin)
	}
	code, failedRefresh := r20Control(t, http.MethodPost, env.a.ControlAddr(), "/api/admin/bridge/peers/hub-b/capability-card/refresh", opsToken, map[string]any{"confirm": true})
	if code != http.StatusOK {
		t.Fatalf("failed card refresh should still return card view: %d %v", code, failedRefresh)
	}
	if fr, _ := failedRefresh["capability_card"].(map[string]any); fr == nil || fr["verified"] != false {
		t.Fatalf("refresh with old pin must report unverified card: %v", failedRefresh)
	}
	if detail := r20AuditDetail(env.a, "bridge_capability_card_refreshed", "peer_id=hub-b"); !strings.Contains(detail, "result=failed") || !strings.Contains(detail, "error=key_mismatch") {
		t.Fatalf("failed refresh audit must record result and error: %q", detail)
	}
	newPubKey, derr := sign.DecodePublicKey(newPub)
	if derr != nil {
		t.Fatalf("decode rotated public key: %v", derr)
	}
	if _, reason := bridge.VerifyCapabilityCard(newPubKey, oldCard, oldCard.CoreID, oldCard.BridgeID, time.Now().UnixMilli()); reason != "key_mismatch" {
		t.Fatalf("old capability card must fail under rotated key: reason=%s", reason)
	}
	oldPubKey, derr := sign.DecodePublicKey(oldPub)
	if derr != nil {
		t.Fatalf("decode old public key: %v", derr)
	}
	newKP, lerr := sign.LoadOrCreateKeyPair(filepath.Join(env.dirB, "bridge.key"))
	if lerr != nil {
		t.Fatalf("load rotated key file: %v", lerr)
	}
	nowMs := time.Now().UnixMilli()
	newTok, terr := bridge.IssueToken(newKP, bridge.NewTokenClaims("hub-b", "hub-b", "hub-a", nowMs))
	if terr != nil {
		t.Fatalf("issue new token: %v", terr)
	}
	oldTok, terr := bridge.IssueToken(env.kpB, bridge.NewTokenClaims("hub-b", "hub-b", "hub-a", nowMs))
	if terr != nil {
		t.Fatalf("issue old token: %v", terr)
	}
	tokCheck := func(tok string, pub []byte) bool {
		_, payload, sig, perr := bridge.ParseToken(tok)
		return perr == nil && bridge.VerifyTokenSignature(pub, payload, sig)
	}
	if !tokCheck(oldTok, oldPubKey) || tokCheck(oldTok, newPubKey) {
		t.Fatalf("old token must verify only with old key")
	}
	if tokCheck(newTok, oldPubKey) || !tokCheck(newTok, newPubKey) {
		t.Fatalf("new token must fail under old pin and verify with rotated key")
	}
	code, patched := r20Control(t, http.MethodPatch, env.a.ControlAddr(), "/api/admin/bridge/peers/hub-b", opsToken, map[string]any{"public_key": newPub, "confirm": true})
	if code != http.StatusOK {
		t.Fatalf("update peer pin after rotation failed: %d %v", code, patched)
	}
	r20WaitConnected(t, env.a, "hub-b", true)
	r20WaitConnected(t, env.b, "hub-a", true)
	card, cerr := env.a.Bridge.FetchCapabilityCard("hub-b")
	if cerr != nil || card == nil || card.CardVersion <= 0 {
		t.Fatalf("fetch rotated peer card failed: card=%+v err=%v", card, cerr)
	}
	code, _ = r20Control(t, http.MethodGet, env.a.ControlAddr(), "/api/admin/bridge/peers/hub-b", opsToken, nil)
	if code != http.StatusOK {
		t.Fatalf("peer status after reconnect failed: %d", code)
	}
	if v, err := env.a.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-a audit chain invalid: %+v %v", v, err)
	}
	if v, err := env.b.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-b audit chain invalid: %+v %v", v, err)
	}
}
