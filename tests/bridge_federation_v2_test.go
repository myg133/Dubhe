package tests

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/bridge"
	"agentos/core/config"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/core/store"
	sys "agentos/demo/system"
	"agentos/shared/federation"
	"agentos/shared/sign"
)

func r24String(v any) string {
	s, _ := v.(string)
	return s
}

func r24SwitchGrantsMode(t *testing.T, addr, peerID, token string) {
	t.Helper()
	code, resp := r20Control(t, http.MethodPost, addr, "/api/admin/bridge/peers/"+peerID+"/federation-mode", token, map[string]any{"confirm": true, "mode": "grants"})
	if code != http.StatusOK {
		t.Fatalf("switch peer %s to grants failed: %d %v", peerID, code, resp)
	}
}

func r24CreateAndApproveGrant(t *testing.T, addr, opsToken, approverToken, peerID string, item map[string]any) string {
	t.Helper()
	base := "/api/admin/bridge/peers/" + peerID + "/capability-grants"
	code, resp := r20Control(t, http.MethodPost, addr, base, opsToken, map[string]any{"confirm": true, "items": []any{item}})
	if code != http.StatusCreated {
		t.Fatalf("create grant failed: %d %v", code, resp)
	}
	grants := r23AnyToMaps(resp["grants"])
	if len(grants) != 1 {
		t.Fatalf("created grants unexpected: %v", resp)
	}
	id, _ := grants[0]["grant_id"].(string)
	code, appr := r20Control(t, http.MethodPost, addr, base+"/"+id+"/approve", approverToken, map[string]any{"confirm": true})
	if code != http.StatusOK {
		t.Fatalf("approve grant failed: %d %v", code, appr)
	}
	if g, _ := appr["grant"].(map[string]any); g["state"] != "active" {
		t.Fatalf("grant not active after approval: %v", appr)
	}
	return id
}

func r24GrantAction(t *testing.T, addr, opsToken, peerID, grantID, action, reason string) {
	t.Helper()
	body := map[string]any{"confirm": true}
	if reason != "" {
		body["reason"] = reason
	}
	code, resp := r20Control(t, http.MethodPost, addr, "/api/admin/bridge/peers/"+peerID+"/capability-grants/"+grantID+"/"+action, opsToken, body)
	if code != http.StatusOK {
		t.Fatalf("grant action %s failed: %d %v", action, code, resp)
	}
}

func r24KvJSON(t *testing.T, a *app.App, key string) (map[string]any, bool) {
	t.Helper()
	out := map[string]any{}
	found := false
	err := a.Store.View(func(tx *store.Tx) error {
		bk := tx.Bucket([]byte(store.BKv))
		if bk == nil {
			return nil
		}
		if v := bk.Get([]byte(key)); v != nil {
			found = true
			return json.Unmarshal(v, &out)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("read kv %s: %v", key, err)
	}
	return out, found
}

func r24OutRecord(t *testing.T, a *app.App, idemKey string) map[string]any {
	t.Helper()
	rec, ok := r24KvJSON(t, a, "bridge:deleg_out:"+idemKey)
	if !ok {
		t.Fatalf("delegate out record missing for idem=%s", idemKey)
	}
	return rec
}

func r24TaskCount(t *testing.T, a *app.App) int {
	t.Helper()
	tasks, err := a.State.ListTasks()
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	return len(tasks)
}

func r24OutRecordByCorrelation(t *testing.T, a *app.App, correlationID, peerID string) map[string]any {
	t.Helper()
	found := map[string]any{}
	err := a.Store.View(func(tx *store.Tx) error {
		bk := tx.Bucket([]byte(store.BKv))
		if bk == nil {
			return nil
		}
		prefix := []byte("bridge:deleg_out:")
		return bk.ForEach(func(k, v []byte) error {
			if !strings.HasPrefix(string(k), string(prefix)) {
				return nil
			}
			rec := map[string]any{}
			if json.Unmarshal(v, &rec) != nil {
				return nil
			}
			if rec["correlation_id"] == correlationID && rec["peer_id"] == peerID {
				found = rec
			}
			return nil
		})
	})
	if err != nil {
		t.Fatalf("scan deleg_out: %v", err)
	}
	if len(found) == 0 {
		t.Fatalf("deleg_out record not found for correlation=%s peer=%s", correlationID, peerID)
	}
	return found
}

func r24AuditRecords(a *app.App) []map[string]any {
	recs, err := a.Audit.List(0)
	if err != nil {
		return nil
	}
	raw, _ := json.Marshal(recs)
	out := []map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}

func r24AuditForCorrelation(a *app.App, correlationID string, taskID string) []map[string]any {
	out := []map[string]any{}
	for _, r := range r24AuditRecords(a) {
		if r["correlation_id"] == correlationID || (taskID != "" && r["task_id"] == taskID) {
			out = append(out, r)
		}
	}
	return out
}

func r24FindAudit(recs []map[string]any, decision string) map[string]any {
	for _, r := range recs {
		if r["decision"] == decision {
			return r
		}
	}
	return nil
}

func r24WaitAuditForCorrelation(t *testing.T, a *app.App, correlationID string, taskID string, timeout time.Duration, wants ...string) []map[string]any {
	t.Helper()
	var out []map[string]any
	waitUntil(t, timeout, "correlation audit "+correlationID+" decisions recorded", func() bool {
		out = r24AuditForCorrelation(a, correlationID, taskID)
		for _, want := range wants {
			if r24FindAudit(out, want) == nil {
				return false
			}
		}
		return true
	})
	return out
}

func r24PeerToken(t *testing.T, kp *sign.KeyPair, issuer, subject, audience string) string {
	t.Helper()
	tok, err := bridge.IssueToken(kp, bridge.NewTokenClaims(issuer, subject, audience, time.Now().UnixMilli()))
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func r24SignEnvelope(t *testing.T, kp *sign.KeyPair, bridgeID string, req *bridge.DelegationRequest) *bridge.DelegationRequest {
	t.Helper()
	req.OriginSignature = nil
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := sign.DigestJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	sig := kp.Sign([]byte(digest))
	req.OriginSignature = &federation.EnvelopeSignature{Alg: "ed25519", KeyID: bridgeID, Value: base64.StdEncoding.EncodeToString(sig)}
	return req
}

func r24BaseEnvelope(correlationID, delegationID, targetSkill, domain string) *bridge.DelegationRequest {
	return &bridge.DelegationRequest{
		DelegationID: delegationID, OriginCoreID: "hub-a", OriginBridgeID: "hub-a",
		TargetSkill: targetSkill, TargetVersion: "1.0.0", Intent: "federation v2 sample intent",
		Context:          map[string]any{"alert_id": "ALT-R24", "ticket_id": "TKT-R24"},
		RequesterSubject: "alice",
		RequesterDept:    "it-ops",
		MaxSensitivity:   "S1",
		TraceID:          "trace-r24",
		Schema:           federation.SchemaDelegationV2,
		CorrelationID:    correlationID,
		FederatedSubject: "bridge-peer/hub-a",
		OriginTaskRef:    &federation.OriginTaskRef{CoreID: "hub-a", TaskID: "task-r24-origin", RunID: "run-1", StepID: "step-1", IdempotencyKey: "idem-r24-origin"},
		CapabilityRef:    &federation.CapabilityRef{Domain: domain, SkillID: targetSkill, Version: "1.0.0"},
		Budget:           &federation.Budget{Owner: "target_core", MaxSteps: 3},
		Hop:              &federation.HopChain{HopIndex: 1, MaxHops: 1, Path: []federation.HopEntry{{CoreID: "hub-a", BridgeID: "hub-a"}}},
	}
}

func r24PostEnvelope(t *testing.T, base string, tok string, req *bridge.DelegationRequest) (int, map[string]any) {
	t.Helper()
	return r20DoJSON(t, http.MethodPost, base+"/hub/v1/bridge/delegations", map[string]string{"Authorization": "Bearer " + tok}, req)
}

func r24WaitTerminalFailed(t *testing.T, a *app.App, taskID string) *orchestration.TaskState {
	t.Helper()
	task := r19WaitTaskTerminal(t, a, taskID, 25*time.Second)
	if task.Status != orchestration.TaskFailed {
		t.Fatalf("task %s status=%s want failed reason=%s steps=%+v", taskID, task.Status, task.Reason, task.Steps)
	}
	return task
}

func r24AssertNoDelegIn(t *testing.T, b *app.App, peerID, delegationID string) {
	t.Helper()
	if _, ok := r24KvJSON(t, b, "bridge:deleg_in:"+peerID+":"+delegationID); ok {
		t.Fatalf("unexpected deleg_in record for %s/%s", peerID, delegationID)
	}
}

func r24QueryCorrelationAudit(t *testing.T, base, token, correlationID string) []map[string]any {
	t.Helper()
	code, resp := r20Hub(t, http.MethodGet, base, "/hub/v1/audit?limit=200&correlation_id="+correlationID, token, nil)
	if code != http.StatusOK {
		t.Fatalf("correlation audit query failed: %d %v", code, resp)
	}
	return r23AnyToMaps(resp["records"])
}

func r24SetupDualCoreGrants(t *testing.T, env *r20Env) (string, string) {
	t.Helper()
	opsToken := "test-admin-token"
	r24SwitchGrantsMode(t, env.a.ControlAddr(), "hub-b", opsToken)
	r24SwitchGrantsMode(t, env.b.ControlAddr(), "hub-a", opsToken)
	aIn := r24CreateAndApproveGrant(t, env.a.ControlAddr(), opsToken, "approver-token-a", "hub-b", map[string]any{
		"direction": "inbound_use", "domain": "alerting", "skill_id": "alert-triage",
		"version_constraint": "=1.0.0", "max_sensitivity": "S1",
	})
	bOut := r24CreateAndApproveGrant(t, env.b.ControlAddr(), opsToken, "approver-token-b", "hub-a", map[string]any{
		"direction": "outbound_expose", "domain": "alerting", "skill_id": "alert-triage",
		"version_constraint": "=1.0.0", "max_sensitivity": "S1",
	})
	return aIn, bOut
}

func TestR24FederationV2DelegationAndCorrelationAudit(t *testing.T) {
	env := r23StartEnv(t)
	aIn, bOut := r24SetupDualCoreGrants(t, env)
	alert, ticket := env.demo.CreateAlert("R24 联邦委托告警", 2, "checkout-api")
	alice := hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, Scope: []string{"bridge.delegate"}, MaxSensitivity: "S1"}
	res := r19SubmitDelegationIntent(t, env.a, alice, "r24-deleg-1", "hub-b", "alert-triage",
		"请确认告警 "+alert.ID+" 对应的工单（联邦委托 v2）",
		map[string]any{"alert_id": alert.ID, "ticket_id": ticket.ID})
	apA := r19PendingApproval(t, env.a, res.TaskID)
	r19Approve(t, env.a, "approver-a", apA, "发起核 v2 审批通过")
	taskB := r19FindTaskByRequester(t, env.b, "bridge:hub-a")
	if taskB.Federation == nil || taskB.Federation.OriginTaskRef == nil {
		t.Fatalf("hub-b task missing federation context: %+v", taskB)
	}
	corr := taskB.Federation.CorrelationID
	if !federation.ValidCorrelationID(corr) || !strings.HasPrefix(corr, "fcor-") || len(corr) != 29 {
		t.Fatalf("correlation id format unexpected: %q", corr)
	}
	if taskB.Federation.FederatedSubject != "bridge-peer/hub-a" || taskB.Federation.RootCoreID != "hub-a" ||
		taskB.Federation.HopIndex != 1 || taskB.Federation.MaxHops != 1 || taskB.Federation.AllowSubdelegation || !taskB.Federation.Inbound {
		t.Fatalf("hub-b federation context unexpected: %+v", taskB.Federation)
	}
	if taskB.Federation.OriginTaskRef.TaskID != res.TaskID || taskB.Federation.OriginTaskRef.CoreID != "hub-a" {
		t.Fatalf("origin_task_ref unexpected: %+v", taskB.Federation.OriginTaskRef)
	}
	if taskB.Requester != "bridge:hub-a" || taskB.DeptID != "it-ops" || taskB.MaxSensitivity != "S1" || taskB.Status == "" {
		t.Fatalf("hub-b principal mapping unexpected: requester=%s dept=%s sens=%s", taskB.Requester, taskB.DeptID, taskB.MaxSensitivity)
	}
	if len(taskB.RequesterScope) != 2 || taskB.RequesterScope[0] != "alerting.read" || taskB.RequesterScope[1] != "alerting.ticket.ack" {
		t.Fatalf("hub-b scope unexpected: %+v", taskB.RequesterScope)
	}
	apB := r19PendingApproval(t, env.b, taskB.TaskID)
	if apB.ToolName != "alerting.ack_ticket" || apB.Requester != "bridge:hub-a" || apB.CorrelationID != corr || apB.OriginTaskRef == nil || apB.OriginTaskRef.TaskID != res.TaskID {
		t.Fatalf("hub-b approval federation fields unexpected: %+v", apB)
	}
	r19Approve(t, env.b, "approver-b", apB, "目标核 v2 审批通过")
	finalA := r19WaitTaskTerminal(t, env.a, res.TaskID, 25*time.Second)
	if finalA.Status != orchestration.TaskSucceeded {
		t.Fatalf("hub-a task final=%s reason=%s steps=%+v", finalA.Status, finalA.Reason, finalA.Steps)
	}
	finalB := r19WaitTaskTerminal(t, env.b, taskB.TaskID, 25*time.Second)
	if finalB.Status != orchestration.TaskSucceeded {
		t.Fatalf("hub-b task final=%s reason=%s steps=%+v", finalB.Status, finalB.Reason, finalB.Steps)
	}
	if finalA.Federation == nil || finalA.Federation.Inbound || finalA.Federation.CorrelationID != corr || finalA.Federation.OriginTaskRef == nil || finalA.Federation.OriginTaskRef.TaskID != res.TaskID {
		t.Fatalf("hub-a task federation context unexpected: %+v", finalA.Federation)
	}
	if len(finalA.Steps) != 1 || finalA.Steps[0].Outcome != "succeeded" {
		t.Fatalf("hub-a step unexpected: %+v", finalA.Steps)
	}
	outA := r24OutRecord(t, env.a, finalA.Steps[0].IdempotencyKey)
	if outA["schema"] != federation.SchemaDelegationV2 || outA["correlation_id"] != corr || outA["root_core_id"] != "hub-a" || outA["hop_index"] != float64(1) || outA["state"] != "succeeded" {
		t.Fatalf("hub-a out record unexpected: %v", outA)
	}
	capRef, _ := outA["capability_ref"].(map[string]any)
	if capRef == nil || capRef["domain"] != "alerting" || capRef["skill_id"] != "alert-triage" || capRef["version"] != "1.0.0" {
		t.Fatalf("hub-a out capability_ref unexpected: %v", outA["capability_ref"])
	}
	if envRaw, _ := outA["envelope_json"].(map[string]any); envRaw == nil {
		t.Fatalf("hub-a out envelope_json missing: %v", outA)
	} else if sig, _ := envRaw["origin_signature"].(map[string]any); sig == nil || sig["key_id"] != "hub-a" || sig["alg"] != "ed25519" {
		t.Fatalf("hub-a envelope signature missing: %v", envRaw)
	} else if decls, _ := envRaw["inbound_declaration"].([]any); len(decls) != 1 {
		t.Fatalf("hub-a envelope inbound_declaration unexpected: %v", envRaw["inbound_declaration"])
	}
	principal, _ := outA["remote_principal"].(map[string]any)
	if principal == nil || principal["subject"] != "bridge:hub-a" || principal["dept_id"] != "it-ops" || principal["max_sensitivity"] != "S1" {
		t.Fatalf("hub-a remote principal unexpected: %v", outA["remote_principal"])
	}
	if roles, _ := principal["roles"].([]any); len(roles) != 1 || roles[0] != "guest-requester" {
		t.Fatalf("hub-a remote roles unexpected: %v", principal["roles"])
	}
	rcptA, found := env.a.Gateway.LookupStoredReceipt(finalA.Steps[0].IdempotencyKey)
	if !found || rcptA == nil {
		t.Fatal("hub-a bridge receipt missing")
	}
	result := r19DecodeResultJSON(rcptA.ResultJson)
	if result["outcome"] != "succeeded" || result["correlation_id"] != corr || result["hop_index"] != float64(1) || result["root_core_id"] != "hub-a" {
		t.Fatalf("hub-a receipt result_json unexpected: %s", rcptA.ResultJson)
	}
	if rp, _ := result["remote_principal"].(map[string]any); rp == nil || rp["subject"] != "bridge:hub-a" {
		t.Fatalf("hub-a receipt remote_principal unexpected: %s", rcptA.ResultJson)
	}
	bIn, ok := r24KvJSON(t, env.b, "bridge:deleg_in:hub-a:"+r24String(outA["delegation_id"]))
	if !ok || bIn["schema"] != federation.SchemaDelegationV2 || bIn["correlation_id"] != corr || bIn["root_core_id"] != "hub-a" || bIn["hop_index"] != float64(1) || bIn["task_id"] != taskB.TaskID {
		t.Fatalf("hub-b deleg_in record unexpected: %v", bIn)
	}
	tokAOnB := r24PeerToken(t, env.kpA, "hub-a", "hub-a", "hub-b")
	code, st := r20DoJSON(t, http.MethodGet, env.baseB+"/hub/v1/bridge/delegations/"+r24String(outA["delegation_id"]), map[string]string{"Authorization": "Bearer " + tokAOnB}, nil)
	if code != http.StatusOK || st["terminal"] != true || st["outcome"] != "succeeded" || st["correlation_id"] != corr || st["hop_index"] != float64(1) || st["root_core_id"] != "hub-a" {
		t.Fatalf("hub-b delegation status unexpected: %d %v", code, st)
	}
	if cr, _ := st["capability_ref"].(map[string]any); cr == nil || cr["skill_id"] != "alert-triage" || cr["version"] != "1.0.0" {
		t.Fatalf("hub-b status capability_ref unexpected: %v", st["capability_ref"])
	}
	auditA := r24WaitAuditForCorrelation(t, env.a, corr, res.TaskID, 5*time.Second, "bridge_delegation_sent", "bridge_delegation_routed", "bridge_delegation_completed", "matched", "task_reconciled")
	for _, want := range []string{"bridge_delegation_sent", "bridge_delegation_routed", "bridge_delegation_completed", "matched", "task_reconciled"} {
		if r24FindAudit(auditA, want) == nil {
			t.Fatalf("hub-a correlation audit missing %s (records=%d)", want, len(auditA))
		}
	}
	if sent := r24FindAudit(auditA, "bridge_delegation_sent"); sent == nil || sent["correlation_id"] != corr {
		t.Fatalf("hub-a bridge_delegation_sent missing correlation_id: %v", sent)
	}
	if matched := r24FindAudit(auditA, "matched"); matched == nil || matched["correlation_id"] != corr {
		t.Fatalf("hub-a matched audit missing correlation_id: %v", matched)
	}
	auditB := r24WaitAuditForCorrelation(t, env.b, corr, taskB.TaskID, 5*time.Second, "bridge_delegation_accepted", "task_created", "requested", "approved", "matched", "task_reconciled")
	for _, want := range []string{"bridge_delegation_accepted", "task_created", "requested", "approved", "matched", "task_reconciled"} {
		if r24FindAudit(auditB, want) == nil {
			t.Fatalf("hub-b correlation audit missing %s (records=%d)", want, len(auditB))
		}
	}
	createdB := r24FindAudit(auditB, "task_created")
	if createdB == nil || createdB["correlation_id"] != corr {
		t.Fatalf("hub-b task_created audit missing correlation_id: %v", createdB)
	}
	if chain, _ := createdB["act_chain"].([]any); len(chain) != 4 || chain[0] != "alice" || chain[1] != "bridge-peer/hub-a" || chain[2] != "bridge:hub-a" || chain[3] != "agentos-core" {
		t.Fatalf("hub-b act_chain extension unexpected: %v", createdB["act_chain"])
	}
	if ref, _ := createdB["origin_task_ref"].(map[string]any); ref == nil || ref["task_id"] != res.TaskID || ref["core_id"] != "hub-a" {
		t.Fatalf("hub-b task_created audit missing origin_task_ref: %v", createdB)
	}
	if reqAudit := r24FindAudit(auditB, "requested"); reqAudit == nil || reqAudit["correlation_id"] != corr {
		t.Fatalf("hub-b approval requested audit missing correlation_id: %v", reqAudit)
	}
	if apprAudit := r24FindAudit(auditB, "approved"); apprAudit == nil || apprAudit["correlation_id"] != corr {
		t.Fatalf("hub-b approval approved audit missing correlation_id: %v", apprAudit)
	}
	opsA := env.mint("a", "user/it-ops", []string{"platform_ops", "oncall"}, []string{"*"}, "S3")
	opsB := env.mint("b", "user/it-ops", []string{"platform_ops", "oncall"}, []string{"*"}, "S3")
	queryA := r24QueryCorrelationAudit(t, env.baseA, opsA, corr)
	if r24FindAudit(queryA, "bridge_delegation_sent") == nil || r24FindAudit(queryA, "matched") == nil {
		t.Fatalf("hub-a audit?correlation_id query missing records (%d)", len(queryA))
	}
	code, ctlAudit := r20Control(t, http.MethodGet, env.a.ControlAddr(), "/api/audit?limit=200&correlation_id="+corr, "test-admin-token", nil)
	if code != http.StatusOK || ctlAudit["correlation_id"] != corr {
		t.Fatalf("hub-a control audit correlation query failed: %d %v", code, ctlAudit)
	}
	if r24FindAudit(r23AnyToMaps(ctlAudit["records"]), "bridge_delegation_sent") == nil {
		t.Fatalf("hub-a control audit correlation query missing bridge_delegation_sent")
	}
	if r24FindAudit(r23AnyToMaps(ctlAudit["records"]), "task_created") == nil {
		t.Fatalf("hub-a control audit correlation query missing task-scoped task_created record")
	}
	ctlTasks := r23AnyToMaps(ctlAudit["tasks"])
	if len(ctlTasks) != 1 || ctlTasks[0]["task_id"] != res.TaskID || ctlTasks[0]["correlation_id"] != corr {
		t.Fatalf("hub-a control audit correlation tasks summary unexpected: %v", ctlAudit["tasks"])
	}
	queryB := r24QueryCorrelationAudit(t, env.baseB, opsB, corr)
	if r24FindAudit(queryB, "bridge_delegation_accepted") == nil || r24FindAudit(queryB, "task_reconciled") == nil {
		t.Fatalf("hub-b audit?correlation_id query missing records (%d)", len(queryB))
	}
	if v, err := env.a.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-a audit chain invalid: %+v err=%v", v, err)
	}
	if v, err := env.b.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-b audit chain invalid: %+v err=%v", v, err)
	}
	_ = alert
	_ = aIn
	_ = bOut
}

func r24CountAudit(recs []map[string]any, decision string) int {
	n := 0
	for _, r := range recs {
		if r["decision"] == decision {
			n++
		}
	}
	return n
}

func r24HasCorrelationAudit(recs []map[string]any, correlationID string) bool {
	for _, r := range recs {
		if r["correlation_id"] == correlationID {
			return true
		}
	}
	return false
}

func TestR24FederationV2FailuresAndRejections(t *testing.T) {
	env := r23StartEnv(t)
	opsToken := "test-admin-token"
	aIn, bOut := r24SetupDualCoreGrants(t, env)
	alice := hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, Scope: []string{"bridge.delegate"}, MaxSensitivity: "S1"}

	alert2, ticket2 := env.demo.CreateAlert("R24 联邦审批拒绝告警", 2, "checkout-api")
	res2 := r19SubmitDelegationIntent(t, env.a, alice, "r24-deleg-rej", "hub-b", "alert-triage",
		"请确认告警 "+alert2.ID+" 对应的工单（审批拒绝）",
		map[string]any{"alert_id": alert2.ID, "ticket_id": ticket2.ID})
	apA2 := r19PendingApproval(t, env.a, res2.TaskID)
	r19Approve(t, env.a, "approver-a", apA2, "approved")
	taskB2 := r19FindTaskByRequester(t, env.b, "bridge:hub-a")
	corr2 := taskB2.Federation.CorrelationID
	apB2 := r19PendingApproval(t, env.b, taskB2.TaskID)
	if apB2.CorrelationID != corr2 || apB2.OriginTaskRef == nil || apB2.OriginTaskRef.TaskID != res2.TaskID {
		t.Fatalf("hub-b approval federation fields unexpected: %+v", apB2)
	}
	dec, herr := env.b.Hub.DecideApproval(context.Background(), hub.Identity{
		Subject: "approver-b", DeptID: "it-ops", Roles: []string{"approver"}, Scope: []string{"*"}, MaxSensitivity: "S1",
	}, hub.ApprovalDecisionRequest{ApprovalID: apB2.ApprovalID, ArgsDigest: apB2.ArgsDigest, Decision: "rejected", Comment: "internal policy threshold detail"})
	if herr != nil || !dec.Final || dec.Status != "rejected" {
		t.Fatalf("reject hub-b approval failed: dec=%+v herr=%v", dec, herr)
	}
	finalA2 := r24WaitTerminalFailed(t, env.a, res2.TaskID)
	finalB2 := r19WaitTaskTerminal(t, env.b, taskB2.TaskID, 15*time.Second)
	if finalB2.Status != orchestration.TaskFailed {
		t.Fatalf("hub-b rejected task should fail: %+v", finalB2)
	}
	outA2 := r24OutRecord(t, env.a, finalA2.Steps[0].IdempotencyKey)
	if outA2["state"] != "failed" || outA2["remote_outcome"] != "failed" || outA2["remote_reason"] != "approval_rejected" {
		t.Fatalf("hub-a rejected delegation out record unexpected: %v", outA2)
	}
	if outA2["correlation_id"] != corr2 {
		t.Fatalf("hub-a rejected delegation correlation unexpected: %v", outA2["correlation_id"])
	}
	tokAOnB := r24PeerToken(t, env.kpA, "hub-a", "hub-a", "hub-b")
	code, st := r20DoJSON(t, http.MethodGet, env.baseB+"/hub/v1/bridge/delegations/"+r24String(outA2["delegation_id"]), map[string]string{"Authorization": "Bearer " + tokAOnB}, nil)
	if code != http.StatusOK || st["terminal"] != true || st["outcome"] != "failed" || st["reason"] != "approval_rejected" || st["correlation_id"] != corr2 {
		t.Fatalf("hub-b rejected status unexpected: %d %v", code, st)
	}
	rawSt, _ := json.Marshal(st)
	if strings.Contains(string(rawSt), "internal policy threshold detail") {
		t.Fatalf("hub-b status leaked internal approval detail: %s", rawSt)
	}
	auditA2 := r24WaitAuditForCorrelation(t, env.a, corr2, res2.TaskID, 5*time.Second, "bridge_delegation_sent", "bridge_delegation_completed")
	if n := r24CountAudit(auditA2, "bridge_delegation_sent"); n != 1 {
		t.Fatalf("hub-a must not auto-retry rejected delegation: sent=%d", n)
	}
	if n := r24CountAudit(auditA2, "bridge_delegation_completed"); n != 1 {
		t.Fatalf("hub-a rejected delegation completion audit count=%d", n)
	}
	if rej := r24FindAudit(auditA2, "bridge_delegation_completed"); rej == nil || rej["correlation_id"] != corr2 {
		t.Fatalf("hub-a rejected completion audit missing correlation: %v", rej)
	}
	auditB2 := r24WaitAuditForCorrelation(t, env.b, corr2, taskB2.TaskID, 5*time.Second, "rejected")
	if r24FindAudit(auditB2, "rejected") == nil {
		t.Fatalf("hub-b rejection audit missing for correlation %s", corr2)
	}
	if rej := r24FindAudit(auditB2, "rejected"); rej == nil || rej["correlation_id"] != corr2 {
		t.Fatalf("hub-b rejection audit missing correlation: %v", rej)
	}
	if ref, _ := r24FindAudit(auditB2, "rejected")["origin_task_ref"].(map[string]any); ref == nil || ref["task_id"] != res2.TaskID {
		t.Fatalf("hub-b rejection audit missing origin_task_ref: %v", r24FindAudit(auditB2, "rejected"))
	}

	r24GrantAction(t, env.b.ControlAddr(), opsToken, "hub-a", bOut, "suspend", "drill")
	beforeB := r24TaskCount(t, env.b)
	alert3, ticket3 := env.demo.CreateAlert("R24 联邦能力拒绝告警", 2, "checkout-api")
	res3 := r19SubmitDelegationIntent(t, env.a, alice, "r24-deleg-pre", "hub-b", "alert-triage",
		"请确认告警 "+alert3.ID+" 对应的工单（能力拒绝）",
		map[string]any{"alert_id": alert3.ID, "ticket_id": ticket3.ID})
	apA3 := r19PendingApproval(t, env.a, res3.TaskID)
	r19Approve(t, env.a, "approver-a", apA3, "approved")
	finalA3 := r24WaitTerminalFailed(t, env.a, res3.TaskID)
	outA3 := r24OutRecord(t, env.a, finalA3.Steps[0].IdempotencyKey)
	if outA3["state"] != "failed" || outA3["reason"] != "remote_capability_suspended" {
		t.Fatalf("hub-a pre-acceptance rejection out record unexpected: %v", outA3)
	}
	corr3 := r24String(outA3["correlation_id"])
	delegID3 := r24String(outA3["delegation_id"])
	if !federation.ValidCorrelationID(corr3) {
		t.Fatalf("hub-a pre-acceptance rejection correlation missing: %v", outA3)
	}
	r24AssertNoDelegIn(t, env.b, "hub-a", delegID3)
	if r24TaskCount(t, env.b) != beforeB {
		t.Fatalf("hub-b must not create task on pre-acceptance rejection")
	}
	rejB3 := r24FindAudit(r24WaitAuditForCorrelation(t, env.b, corr3, "", 5*time.Second, "bridge_delegation_rejected"), "bridge_delegation_rejected")
	if rejB3 == nil || rejB3["correlation_id"] != corr3 || !strings.Contains(r24String(rejB3["detail"]), "reason=capability_suspended") {
		t.Fatalf("hub-b pre-acceptance rejection audit unexpected: %v", rejB3)
	}
	if strings.Contains(r24String(rejB3["detail"]), "cg-") || strings.Contains(r24String(rejB3["detail"]), "grant") {
		t.Fatalf("hub-b rejection audit leaked grant internals: %v", rejB3)
	}
	rejA3 := r24FindAudit(r24WaitAuditForCorrelation(t, env.a, corr3, res3.TaskID, 5*time.Second, "bridge_delegation_rejected"), "bridge_delegation_rejected")
	if rejA3 == nil || rejA3["correlation_id"] != corr3 || !strings.Contains(r24String(rejA3["detail"]), "reason=remote_capability_suspended") {
		t.Fatalf("hub-a pre-acceptance rejection audit unexpected: %v", rejA3)
	}
	corrS := federation.DeriveCorrelationID("hub-a", "task-direct-susp", "run-1", "step-1", "idem-direct-susp")
	envSusp := r24BaseEnvelope(corrS, "dlg-r24-direct-susp", "alert-triage", "alerting")
	code, body := r24PostEnvelope(t, env.baseB, r24PeerToken(t, env.kpA, "hub-a", "hub-a", "hub-b"), r24SignEnvelope(t, env.kpA, "hub-a", envSusp))
	if code != http.StatusForbidden || body["code"] != bridge.ErrCapabilityDenied || body["reason"] != "capability_suspended" || body["message"] != "capability_suspended" {
		t.Fatalf("suspended egress grant should reject with fixed reason: %d %v", code, body)
	}
	r24AssertNoDelegIn(t, env.b, "hub-a", "dlg-r24-direct-susp")
	if r24TaskCount(t, env.b) != beforeB {
		t.Fatalf("hub-b must not create task on suspended egress grant")
	}
	r24GrantAction(t, env.b.ControlAddr(), opsToken, "hub-a", bOut, "resume", "")

	r24GrantAction(t, env.a.ControlAddr(), opsToken, "hub-b", aIn, "suspend", "drill")
	beforeB = r24TaskCount(t, env.b)
	alert4, ticket4 := env.demo.CreateAlert("R24 本地入站拒绝告警", 2, "checkout-api")
	res4 := r19SubmitDelegationIntent(t, env.a, alice, "r24-deleg-local", "hub-b", "alert-triage",
		"请确认告警 "+alert4.ID+" 对应的工单（本地入站拒绝）",
		map[string]any{"alert_id": alert4.ID, "ticket_id": ticket4.ID})
	apA4 := r19PendingApproval(t, env.a, res4.TaskID)
	r19Approve(t, env.a, "approver-a", apA4, "approved")
	finalA4 := r24WaitTerminalFailed(t, env.a, res4.TaskID)
	outA4 := r24OutRecord(t, env.a, finalA4.Steps[0].IdempotencyKey)
	if outA4["state"] != "failed" || outA4["reason"] != "capability_suspended" {
		t.Fatalf("hub-a local inbound deny out record unexpected: %v", outA4)
	}
	corr4 := r24String(outA4["correlation_id"])
	if !federation.ValidCorrelationID(corr4) {
		t.Fatalf("hub-a local inbound deny correlation missing: %v", outA4)
	}
	failedA4 := r24FindAudit(r24WaitAuditForCorrelation(t, env.a, corr4, res4.TaskID, 5*time.Second, "bridge_delegation_failed"), "bridge_delegation_failed")
	if failedA4 == nil || failedA4["correlation_id"] != corr4 || !strings.Contains(r24String(failedA4["detail"]), "reason=capability_suspended") {
		t.Fatalf("hub-a local inbound deny audit unexpected: %v", failedA4)
	}
	if r24HasCorrelationAudit(r24AuditRecords(env.b), corr4) {
		t.Fatalf("hub-b must not see local inbound deny correlation %s", corr4)
	}
	if r24TaskCount(t, env.b) != beforeB {
		t.Fatalf("hub-b must not create task on local inbound deny")
	}
	r24GrantAction(t, env.a.ControlAddr(), opsToken, "hub-b", aIn, "resume", "")

	corrT := federation.DeriveCorrelationID("hub-a", "task-tamper", "run-1", "step-1", "idem-tamper")
	reqT := r24SignEnvelope(t, env.kpA, "hub-a", r24BaseEnvelope(corrT, "dlg-r24-tamper", "alert-triage", "alerting"))
	reqT.Intent = reqT.Intent + " tampered"
	code, body = r24PostEnvelope(t, env.baseB, r24PeerToken(t, env.kpA, "hub-a", "hub-a", "hub-b"), reqT)
	if code != http.StatusForbidden || body["code"] != bridge.ErrEnvelopeSignature || body["reason"] != "signature_invalid" {
		t.Fatalf("tampered envelope should fail signature verification: %d %v", code, body)
	}
	r24AssertNoDelegIn(t, env.b, "hub-a", "dlg-r24-tamper")
	if r24TaskCount(t, env.b) != beforeB {
		t.Fatalf("hub-b must not create task on tampered envelope")
	}
	rejT := r24FindAudit(r24WaitAuditForCorrelation(t, env.b, corrT, "", 5*time.Second, "bridge_delegation_rejected"), "bridge_delegation_rejected")
	if rejT == nil || rejT["correlation_id"] != corrT || !strings.Contains(r24String(rejT["detail"]), "reason=signature_invalid") {
		t.Fatalf("hub-b tamper rejection audit unexpected: %v", rejT)
	}

	corrH := federation.DeriveCorrelationID("hub-a", "task-hop-deny", "run-1", "step-1", "idem-hop-deny")
	reqH := r24BaseEnvelope(corrH, "dlg-r24-hop-deny", "alert-triage", "alerting")
	reqH.Hop = &federation.HopChain{HopIndex: 1, MaxHops: 2, AllowSubdelegation: true, Path: []federation.HopEntry{{CoreID: "hub-a", BridgeID: "hub-a"}}}
	code, body = r24PostEnvelope(t, env.baseB, r24PeerToken(t, env.kpA, "hub-a", "hub-a", "hub-b"), r24SignEnvelope(t, env.kpA, "hub-a", reqH))
	if code != http.StatusForbidden || body["code"] != bridge.ErrHopLimit || body["reason"] != "hop_limit_exceeded" {
		t.Fatalf("default multi-hop must be denied: %d %v", code, body)
	}
	r24AssertNoDelegIn(t, env.b, "hub-a", "dlg-r24-hop-deny")
	if r24TaskCount(t, env.b) != beforeB {
		t.Fatalf("hub-b must not create task on default multi-hop deny")
	}
	rejH := r24FindAudit(r24WaitAuditForCorrelation(t, env.b, corrH, "", 5*time.Second, "bridge_delegation_rejected"), "bridge_delegation_rejected")
	if rejH == nil || rejH["correlation_id"] != corrH || !strings.Contains(r24String(rejH["detail"]), "reason=hop_limit_exceeded") {
		t.Fatalf("hub-b hop deny audit unexpected: %v", rejH)
	}

	corrM := federation.DeriveCorrelationID("hub-a", "task-decl-missing", "run-1", "step-1", "idem-decl-missing")
	reqM := r24BaseEnvelope(corrM, "dlg-r24-decl-missing", "alert-triage", "alerting")
	code, body = r24PostEnvelope(t, env.baseB, r24PeerToken(t, env.kpA, "hub-a", "hub-a", "hub-b"), r24SignEnvelope(t, env.kpA, "hub-a", reqM))
	if code != http.StatusForbidden || body["code"] != bridge.ErrCapabilityDenied || body["reason"] != "declaration_missing" {
		t.Fatalf("missing peer declaration must fail AND: %d %v", code, body)
	}
	r24AssertNoDelegIn(t, env.b, "hub-a", "dlg-r24-decl-missing")

	corrD := federation.DeriveCorrelationID("hub-a", "task-decl-susp", "run-1", "step-1", "idem-decl-susp")
	reqD := r24BaseEnvelope(corrD, "dlg-r24-decl-susp", "alert-triage", "alerting")
	reqD.InboundDeclaration = []hub.CapabilityGrant{{
		GrantID: "decl-r24-susp", PeerID: "hub-a", Direction: bridge.GrantDirectionInbound, Domain: "alerting",
		SkillID: "alert-triage", VersionConstraint: "=1.0.0", MaxSensitivity: "S1", State: bridge.GrantStateSuspended,
	}}
	code, body = r24PostEnvelope(t, env.baseB, r24PeerToken(t, env.kpA, "hub-a", "hub-a", "hub-b"), r24SignEnvelope(t, env.kpA, "hub-a", reqD))
	if code != http.StatusForbidden || body["code"] != bridge.ErrCapabilityDenied || body["reason"] != "capability_suspended" {
		t.Fatalf("suspended peer declaration must fail AND: %d %v", code, body)
	}
	r24AssertNoDelegIn(t, env.b, "hub-a", "dlg-r24-decl-susp")
	rejD := r24FindAudit(r24WaitAuditForCorrelation(t, env.b, corrD, "", 5*time.Second, "bridge_delegation_rejected"), "bridge_delegation_rejected")
	if rejD == nil || rejD["correlation_id"] != corrD || !strings.Contains(r24String(rejD["detail"]), "reason=capability_suspended") {
		t.Fatalf("hub-b suspended declaration audit unexpected: %v", rejD)
	}
	if v, err := env.a.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-a audit chain invalid: %+v err=%v", v, err)
	}
	if v, err := env.b.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-b audit chain invalid: %+v err=%v", v, err)
	}
}

type r24MultiEnv struct {
	temporalAddr           string
	a, b, c                *app.App
	demo                   *sys.System
	northA, northB, northC string
	baseA, baseB, baseC    string
	kpA, kpB, kpC          *sign.KeyPair
}

func r24StartMultiHopEnv(t *testing.T) *r24MultiEnv {
	t.Helper()
	temporalAddr := startTestTemporal(t)
	dirA, dirB, dirC := t.TempDir(), t.TempDir(), t.TempDir()
	northA, northB, northC := freeAddr(t), freeAddr(t), freeAddr(t)
	grpcA, grpcB, grpcC := freeAddr(t), freeAddr(t), freeAddr(t)
	kpA, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := kpA.Save(filepath.Join(dirA, "bridge.key")); err != nil {
		t.Fatal(err)
	}
	kpB, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := kpB.Save(filepath.Join(dirB, "bridge.key")); err != nil {
		t.Fatal(err)
	}
	kpC, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := kpC.Save(filepath.Join(dirC, "bridge.key")); err != nil {
		t.Fatal(err)
	}
	tpBKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpBPath := filepath.Join(dirB, "tp-b.key")
	if err := tpBKeys.Save(tpBPath); err != nil {
		t.Fatal(err)
	}
	tpCKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpCPath := filepath.Join(dirC, "tp-c.key")
	if err := tpCKeys.Save(tpCPath); err != nil {
		t.Fatal(err)
	}
	cfgA := r19BridgeBase(t, "hub-a", "r24-hub-a", temporalAddr, grpcA, northA, dirA)
	cfgA.NorthboundBaseURL = "http://" + northA
	cfgA.ConsoleDir = filepath.Join("..", "web", "console")
	cfgA.Security.Control.Tokens = []config.ControlTokenSecurity{{Env: "AGENTOS_TEST_APPROVER_A_TOKEN", Subject: "approver-a", Roles: []string{"approver"}}}
	bridgeA := r20BridgeCfg("hub-a", filepath.Join(dirA, "bridge.key"), false)
	bridgeA.Federation = config.BridgeFederationConfig{Enabled: true, DefaultMaxHops: 3}
	bridgeA.Peers = []config.BridgePeerConfig{{
		PeerID: "hub-b", CoreID: "hub-b", Endpoint: "http://" + northB,
		PublicKey: base64.StdEncoding.EncodeToString(kpB.Public), AllowedDepts: []string{"it-ops"}, MaxSensitivity: "S1",
	}}
	cfgA.Bridge = bridgeA
	cfgB := r19BridgeBase(t, "hub-b", "r24-hub-b", temporalAddr, grpcB, northB, dirB)
	cfgB.NorthboundBaseURL = "http://" + northB
	cfgB.ConsoleDir = filepath.Join("..", "web", "console")
	cfgB.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-b", OwnerDept: "it-ops", Scope: "dept-private", PublicKey: sign.EncodePublicKey(tpBKeys.Public),
	}}
	cfgB.Security.Control.Tokens = []config.ControlTokenSecurity{{Env: "AGENTOS_TEST_APPROVER_B_TOKEN", Subject: "approver-b", Roles: []string{"approver"}}}
	bridgeB := r20BridgeCfg("hub-b", filepath.Join(dirB, "bridge.key"), true)
	bridgeB.DelegateAllowedSkills = nil
	bridgeB.DelegateDept = "it-ops"
	bridgeB.DelegateScope = []string{"bridge.delegate", "alerting.read", "alerting.ticket.ack"}
	bridgeB.Federation = config.BridgeFederationConfig{Enabled: true, DefaultMaxHops: 3, AllowSubdelegation: true}
	bridgeB.Peers = []config.BridgePeerConfig{
		{PeerID: "hub-a", CoreID: "hub-a", Endpoint: "http://" + northA, PublicKey: base64.StdEncoding.EncodeToString(kpA.Public), AllowedDepts: []string{"it-ops"}, MaxSensitivity: "S1"},
		{PeerID: "hub-c", CoreID: "hub-c", Endpoint: "http://" + northC, PublicKey: base64.StdEncoding.EncodeToString(kpC.Public), AllowedDepts: []string{"it-ops"}, MaxSensitivity: "S1"},
	}
	cfgB.Bridge = bridgeB
	cfgC := r19BridgeBase(t, "hub-c", "r24-hub-c", temporalAddr, grpcC, northC, dirC)
	cfgC.NorthboundBaseURL = "http://" + northC
	cfgC.ConsoleDir = filepath.Join("..", "web", "console")
	cfgC.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-c", OwnerDept: "it-ops", Scope: "dept-private", PublicKey: sign.EncodePublicKey(tpCKeys.Public),
	}}
	cfgC.Security.Control.Tokens = []config.ControlTokenSecurity{{Env: "AGENTOS_TEST_APPROVER_C_TOKEN", Subject: "approver-b", Roles: []string{"approver"}}}
	bridgeC := r20BridgeCfg("hub-c", filepath.Join(dirC, "bridge.key"), true)
	bridgeC.DelegateAllowedSkills = nil
	bridgeC.DelegateDept = "it-ops"
	bridgeC.DelegateScope = []string{"bridge.delegate", "alerting.read", "alerting.ticket.ack"}
	bridgeC.Federation = config.BridgeFederationConfig{Enabled: true, DefaultMaxHops: 3, AllowSubdelegation: true}
	bridgeC.Peers = []config.BridgePeerConfig{{
		PeerID: "hub-b", CoreID: "hub-b", Endpoint: "http://" + northB,
		PublicKey: base64.StdEncoding.EncodeToString(kpB.Public), AllowedDepts: []string{"it-ops"}, MaxSensitivity: "S1",
	}}
	cfgC.Bridge = bridgeC
	cfgA.ApplyDefaults()
	cfgB.ApplyDefaults()
	cfgC.ApplyDefaults()
	if err := cfgA.Validate(); err != nil {
		t.Fatalf("config A validate: %v", err)
	}
	if err := cfgB.Validate(); err != nil {
		t.Fatalf("config B validate: %v", err)
	}
	if err := cfgC.Validate(); err != nil {
		t.Fatalf("config C validate: %v", err)
	}
	t.Setenv("AGENTOS_TEST_APPROVER_A_TOKEN", "approver-token-a")
	t.Setenv("AGENTOS_TEST_APPROVER_B_TOKEN", "approver-token-b")
	t.Setenv("AGENTOS_TEST_APPROVER_C_TOKEN", "approver-token-c")
	bApp, err := app.New(cfgB, app.Options{TemporalDisabled: false, ControlDisabled: false})
	if err != nil {
		t.Fatalf("start hub-b: %v", err)
	}
	t.Cleanup(bApp.Stop)
	cApp, err := app.New(cfgC, app.Options{TemporalDisabled: false, ControlDisabled: false})
	if err != nil {
		t.Fatalf("start hub-c: %v", err)
	}
	t.Cleanup(cApp.Stop)
	demoURL, mcpURL, demoSystem := startDemoEnv(t)
	startRealTouchpoint(t, "tp-b", bApp.GRPCAddr(), demoURL, mcpURL, tpBPath, nil)
	waitTouchpointActive(t, bApp, "tp-b")
	startRealTouchpoint(t, "tp-c", cApp.GRPCAddr(), demoURL, mcpURL, tpCPath, nil)
	waitTouchpointActive(t, cApp, "tp-c")
	aApp, err := app.New(cfgA, app.Options{TemporalDisabled: false, ControlDisabled: false})
	if err != nil {
		t.Fatalf("start hub-a: %v", err)
	}
	t.Cleanup(aApp.Stop)
	waitUntil(t, 15*time.Second, "r24 three-core bridge peers connected", func() bool {
		return r19ConnectedPeers(aApp) == 1 && r19ConnectedPeers(bApp) == 2 && r19ConnectedPeers(cApp) == 1
	})
	return &r24MultiEnv{
		temporalAddr: temporalAddr, a: aApp, b: bApp, c: cApp, demo: demoSystem,
		northA: northA, northB: northB, northC: northC,
		baseA: "http://" + northA, baseB: "http://" + northB, baseC: "http://" + northC,
		kpA: kpA, kpB: kpB, kpC: kpC,
	}
}

func TestR24MultiHopExplicitSubdelegationLoopAndLimits(t *testing.T) {
	env := r24StartMultiHopEnv(t)
	opsToken := "test-admin-token"
	r24SwitchGrantsMode(t, env.b.ControlAddr(), "hub-a", opsToken)
	r24SwitchGrantsMode(t, env.b.ControlAddr(), "hub-c", opsToken)
	r24SwitchGrantsMode(t, env.c.ControlAddr(), "hub-b", opsToken)
	r24CreateAndApproveGrant(t, env.b.ControlAddr(), opsToken, "approver-token-b", "hub-a", map[string]any{
		"direction": "outbound_expose", "domain": "agent-os-bridge", "skill_id": "bridge-delegate",
		"version_constraint": "=1.0.0", "max_sensitivity": "S1",
	})
	r24CreateAndApproveGrant(t, env.b.ControlAddr(), opsToken, "approver-token-b", "hub-c", map[string]any{
		"direction": "inbound_use", "domain": "alerting", "skill_id": "alert-triage",
		"version_constraint": "=1.0.0", "max_sensitivity": "S1",
	})
	r24CreateAndApproveGrant(t, env.c.ControlAddr(), opsToken, "approver-token-c", "hub-b", map[string]any{
		"direction": "outbound_expose", "domain": "alerting", "skill_id": "alert-triage",
		"version_constraint": "=1.0.0", "max_sensitivity": "S1",
	})
	r24CreateAndApproveGrant(t, env.c.ControlAddr(), opsToken, "approver-token-c", "hub-b", map[string]any{
		"direction": "outbound_expose", "domain": "agent-os-bridge", "skill_id": "bridge-delegate",
		"version_constraint": "=1.0.0", "max_sensitivity": "S1",
	})
	r24CreateAndApproveGrant(t, env.c.ControlAddr(), opsToken, "approver-token-c", "hub-b", map[string]any{
		"direction": "inbound_use", "domain": "alerting", "skill_id": "alert-triage",
		"version_constraint": "=1.0.0", "max_sensitivity": "S1",
	})
	alert, ticket := env.demo.CreateAlert("R24 多跳告警", 2, "checkout-api")
	corr := federation.DeriveCorrelationID("hub-a", "task-mh-1", "run-1", "step-1", "idem-mh-1")
	req := r24BaseEnvelope(corr, "dlg-r24-mh-0001", "bridge-delegate", "agent-os-bridge")
	req.Context = map[string]any{
		"peer_id": "hub-c", "target_skill": "alert-triage", "intent": "请确认告警 " + alert.ID + " 对应的工单（多跳）",
		"alert_id": alert.ID, "ticket_id": ticket.ID,
	}
	req.Budget = &federation.Budget{Owner: "target_core", MaxSteps: 5}
	req.Hop = &federation.HopChain{HopIndex: 1, MaxHops: 2, AllowSubdelegation: true, Path: []federation.HopEntry{{CoreID: "hub-a", BridgeID: "hub-a"}}}
	req.InboundDeclaration = []hub.CapabilityGrant{
		{
			GrantID: "decl-r24-a", PeerID: "hub-a", Direction: bridge.GrantDirectionInbound, Domain: "alerting",
			SkillID: "alert-triage", VersionConstraint: "=1.0.0", MaxSensitivity: "S1", State: bridge.GrantStateActive,
		},
		{
			GrantID: "decl-r24-a-delegate", PeerID: "hub-a", Direction: bridge.GrantDirectionInbound, Domain: "agent-os-bridge",
			SkillID: "bridge-delegate", VersionConstraint: "=1.0.0", MaxSensitivity: "S1", State: bridge.GrantStateActive,
		},
	}
	tokA := r24PeerToken(t, env.kpA, "hub-a", "hub-a", "hub-b")
	code, resp := r24PostEnvelope(t, env.baseB, tokA, r24SignEnvelope(t, env.kpA, "hub-a", req))
	if code != http.StatusOK || resp["accepted"] != true || resp["correlation_id"] != corr {
		t.Fatalf("multi-hop root envelope rejected: %d %v", code, resp)
	}
	taskBID := r24String(resp["task_id"])
	if taskBID == "" {
		t.Fatalf("multi-hop root envelope missing task_id: %v", resp)
	}
	if principal, _ := resp["principal"].(map[string]any); principal == nil || principal["subject"] != "bridge:hub-a" || principal["max_sensitivity"] != "S1" {
		t.Fatalf("multi-hop root principal unexpected: %v", resp["principal"])
	}
	taskB, ok, err := env.b.State.GetTask(taskBID)
	if err != nil || !ok || taskB.Federation == nil || !taskB.Federation.Inbound || taskB.Federation.CorrelationID != corr ||
		taskB.Federation.HopIndex != 1 || taskB.Federation.MaxHops != 2 || !taskB.Federation.AllowSubdelegation || len(taskB.Federation.Path) != 1 {
		t.Fatalf("hub-b inbound hop context unexpected: %+v err=%v", taskB.Federation, err)
	}
	apB := r19PendingApproval(t, env.b, taskBID)
	if apB.ToolName != "bridge.delegate" || apB.Requester != "bridge:hub-a" {
		t.Fatalf("hub-b subdelegation approval unexpected: %+v", apB)
	}
	r19Approve(t, env.b, "approver-b", apB, "B 子委派审批通过")
	taskC := r19FindTaskByRequester(t, env.c, "bridge:hub-b")
	if taskC.Federation == nil || taskC.Federation.OriginTaskRef == nil {
		t.Fatalf("hub-c task missing federation context: %+v", taskC)
	}
	if taskC.Federation.CorrelationID != corr || taskC.Federation.RootCoreID != "hub-a" || taskC.Federation.HopIndex != 2 ||
		taskC.Federation.MaxHops != 2 || taskC.Federation.AllowSubdelegation || !taskC.Federation.Inbound {
		t.Fatalf("hub-c federation context unexpected: %+v", taskC.Federation)
	}
	if len(taskC.Federation.Path) != 2 || taskC.Federation.Path[0].CoreID != "hub-a" || taskC.Federation.Path[1].CoreID != "hub-b" {
		t.Fatalf("hub-c hop path unexpected: %+v", taskC.Federation.Path)
	}
	if taskC.Federation.FederatedSubject != "bridge-peer/hub-b" || taskC.Federation.OriginTaskRef.CoreID != "hub-b" || taskC.Federation.OriginTaskRef.TaskID != taskBID {
		t.Fatalf("hub-c origin metadata unexpected: %+v", taskC.Federation)
	}
	if taskC.Requester != "bridge:hub-b" || taskC.DeptID != "it-ops" || taskC.MaxSensitivity != "S1" {
		t.Fatalf("hub-c principal mapping unexpected: %+v", taskC)
	}
	apC := r19PendingApproval(t, env.c, taskC.TaskID)
	if apC.ToolName != "alerting.ack_ticket" || apC.Requester != "bridge:hub-b" || apC.CorrelationID != corr || apC.OriginTaskRef == nil || apC.OriginTaskRef.TaskID != taskBID {
		t.Fatalf("hub-c approval federation fields unexpected: %+v", apC)
	}
	r19Approve(t, env.c, "approver-b", apC, "C 审批通过")
	finalC := r19WaitTaskTerminal(t, env.c, taskC.TaskID, 25*time.Second)
	if finalC.Status != orchestration.TaskSucceeded {
		t.Fatalf("hub-c task final=%s reason=%s steps=%+v", finalC.Status, finalC.Reason, finalC.Steps)
	}
	finalB := r19WaitTaskTerminal(t, env.b, taskBID, 25*time.Second)
	if finalB.Status != orchestration.TaskSucceeded {
		t.Fatalf("hub-b task final=%s reason=%s steps=%+v", finalB.Status, finalB.Reason, finalB.Steps)
	}
	bOut := r24OutRecordByCorrelation(t, env.b, corr, "hub-c")
	if bOut["schema"] != federation.SchemaDelegationV2 || bOut["root_core_id"] != "hub-a" || bOut["hop_index"] != float64(2) ||
		bOut["state"] != "succeeded" || bOut["remote_task_id"] != taskC.TaskID {
		t.Fatalf("hub-b outbound hop record unexpected: %v", bOut)
	}
	envB, _ := bOut["envelope_json"].(map[string]any)
	if envB == nil {
		t.Fatalf("hub-b envelope_json missing: %v", bOut)
	}
	if envB["correlation_id"] != corr || envB["origin_core_id"] != "hub-b" || envB["origin_bridge_id"] != "hub-b" ||
		envB["federated_subject"] != "bridge-peer/hub-b" || envB["target_skill"] != "alert-triage" {
		t.Fatalf("hub-b child envelope identity unexpected: %v", envB)
	}
	hopB, _ := envB["hop"].(map[string]any)
	if hopB == nil || hopB["hop_index"] != float64(2) || hopB["max_hops"] != float64(2) || hopB["allow_subdelegation"] != false {
		t.Fatalf("hub-b child envelope hop unexpected: %v", envB["hop"])
	}
	if pathB, _ := hopB["path"].([]any); len(pathB) != 2 {
		t.Fatalf("hub-b child envelope path unexpected: %v", hopB["path"])
	} else if p1, _ := pathB[1].(map[string]any); p1 == nil || p1["core_id"] != "hub-b" || p1["bridge_id"] != "hub-b" {
		t.Fatalf("hub-b child envelope path tail unexpected: %v", pathB)
	}
	if refB, _ := envB["origin_task_ref"].(map[string]any); refB == nil || refB["core_id"] != "hub-b" || refB["task_id"] != taskBID {
		t.Fatalf("hub-b child envelope origin_task_ref unexpected: %v", envB["origin_task_ref"])
	}
	if sigB, _ := envB["origin_signature"].(map[string]any); sigB == nil || sigB["key_id"] != "hub-b" {
		t.Fatalf("hub-b child envelope signature unexpected: %v", envB["origin_signature"])
	}
	if declB, _ := envB["inbound_declaration"].([]any); len(declB) != 1 {
		t.Fatalf("hub-b child envelope declaration unexpected: %v", envB["inbound_declaration"])
	} else if d0, _ := declB[0].(map[string]any); d0 == nil || d0["skill_id"] != "alert-triage" || d0["direction"] != bridge.GrantDirectionInbound {
		t.Fatalf("hub-b child declaration entry unexpected: %v", declB[0])
	}
	principalB, _ := bOut["remote_principal"].(map[string]any)
	if principalB == nil || principalB["subject"] != "bridge:hub-b" || principalB["dept_id"] != "it-ops" || principalB["max_sensitivity"] != "S1" {
		t.Fatalf("hub-b remote principal unexpected: %v", bOut["remote_principal"])
	}
	cIn, ok := r24KvJSON(t, env.c, "bridge:deleg_in:hub-b:"+r24String(bOut["delegation_id"]))
	if !ok || cIn["schema"] != federation.SchemaDelegationV2 || cIn["correlation_id"] != corr || cIn["root_core_id"] != "hub-a" || cIn["hop_index"] != float64(2) || cIn["task_id"] != taskC.TaskID {
		t.Fatalf("hub-c deleg_in record unexpected: %v", cIn)
	}
	if len(finalB.Steps) != 1 || finalB.Steps[0].Outcome != "succeeded" {
		t.Fatalf("hub-b step unexpected: %+v", finalB.Steps)
	}
	rcptB, found := env.b.Gateway.LookupStoredReceipt(finalB.Steps[0].IdempotencyKey)
	if !found || rcptB == nil {
		t.Fatal("hub-b bridge receipt missing")
	}
	resB := r19DecodeResultJSON(rcptB.ResultJson)
	if resB["outcome"] != "succeeded" || resB["correlation_id"] != corr || resB["hop_index"] != float64(2) || resB["root_core_id"] != "hub-a" || resB["remote_task_id"] != taskC.TaskID {
		t.Fatalf("hub-b receipt result_json unexpected: %s", rcptB.ResultJson)
	}
	if rp, _ := resB["remote_principal"].(map[string]any); rp == nil || rp["subject"] != "bridge:hub-b" {
		t.Fatalf("hub-b receipt remote_principal unexpected: %s", rcptB.ResultJson)
	}
	auditC := r24WaitAuditForCorrelation(t, env.c, corr, taskC.TaskID, 5*time.Second, "task_created", "bridge_delegation_accepted")
	createdC := r24FindAudit(auditC, "task_created")
	if createdC == nil || createdC["correlation_id"] != corr {
		t.Fatalf("hub-c task_created audit missing correlation: %v", createdC)
	}
	if chain, _ := createdC["act_chain"].([]any); len(chain) != 5 || chain[0] != "bridge:hub-a" || chain[1] != "bridge-peer/hub-a" || chain[2] != "bridge-peer/hub-b" || chain[3] != "bridge:hub-b" || chain[4] != "agentos-core" {
		t.Fatalf("hub-c act_chain extension unexpected: %v", createdC["act_chain"])
	}
	if ref, _ := createdC["origin_task_ref"].(map[string]any); ref == nil || ref["task_id"] != taskBID || ref["core_id"] != "hub-b" {
		t.Fatalf("hub-c task_created audit missing origin_task_ref: %v", createdC)
	}
	acceptedC := r24FindAudit(auditC, "bridge_delegation_accepted")
	if acceptedC == nil || acceptedC["correlation_id"] != corr || !strings.Contains(r24String(acceptedC["detail"]), "hop_index=2") {
		t.Fatalf("hub-c accepted audit unexpected: %v", acceptedC)
	}
	auditB := r24WaitAuditForCorrelation(t, env.b, corr, taskBID, 5*time.Second, "bridge_delegation_completed")
	if r24FindAudit(auditB, "bridge_delegation_completed") == nil {
		t.Fatalf("hub-b correlation audit missing completion")
	}
	for _, app := range []*app.App{env.a, env.b, env.c} {
		if v, verr := app.Audit.Verify(); verr != nil || !v.Valid {
			t.Fatalf("audit chain invalid: %+v err=%v", v, verr)
		}
	}
	bBefore := r24TaskCount(t, env.b)
	corrHard := federation.DeriveCorrelationID("hub-a", "task-hard-cap", "run-1", "step-1", "idem-hard-cap")
	reqHard := r24BaseEnvelope(corrHard, "dlg-r24-hard-cap", "alert-triage", "alerting")
	reqHard.Hop = &federation.HopChain{HopIndex: 1, MaxHops: 4, AllowSubdelegation: true, Path: []federation.HopEntry{{CoreID: "hub-a", BridgeID: "hub-a"}}}
	code, body := r24PostEnvelope(t, env.baseB, r24PeerToken(t, env.kpA, "hub-a", "hub-a", "hub-b"), r24SignEnvelope(t, env.kpA, "hub-a", reqHard))
	if code != http.StatusForbidden || body["code"] != bridge.ErrHopLimit || body["reason"] != "hop_limit_exceeded" {
		t.Fatalf("hard cap max_hops above 3 must reject: %d %v", code, body)
	}
	r24AssertNoDelegIn(t, env.b, "hub-a", "dlg-r24-hard-cap")
	if r24TaskCount(t, env.b) != bBefore {
		t.Fatalf("hub-b must not create task on hard cap rejection")
	}
	corrLoop := federation.DeriveCorrelationID("hub-b", "task-loop-b", "run-1", "step-1", "idem-loop-b")
	reqLoop := &bridge.DelegationRequest{
		DelegationID: "dlg-r24-loop-0001", OriginCoreID: "hub-b", OriginBridgeID: "hub-b",
		TargetSkill: "bridge-delegate", TargetVersion: "1.0.0", Intent: "loop attempt",
		Context: map[string]any{
			"peer_id": "hub-b", "target_skill": "alert-triage", "intent": "loop attempt alert",
			"alert_id": alert.ID, "ticket_id": ticket.ID,
		},
		RequesterSubject: "bridge:hub-a", RequesterDept: "it-ops", MaxSensitivity: "S1",
		TraceID: "trace-r24-loop", Schema: federation.SchemaDelegationV2, CorrelationID: corrLoop,
		FederatedSubject: "bridge-peer/hub-b",
		OriginTaskRef:    &federation.OriginTaskRef{CoreID: "hub-b", TaskID: "task-loop-b", RunID: "run-1", StepID: "step-1", IdempotencyKey: "idem-loop-b"},
		CapabilityRef:    &federation.CapabilityRef{Domain: "agent-os-bridge", SkillID: "bridge-delegate", Version: "1.0.0"},
		Budget:           &federation.Budget{Owner: "target_core", MaxSteps: 5},
		Hop: &federation.HopChain{
			HopIndex: 2, MaxHops: 3, AllowSubdelegation: true,
			Path: []federation.HopEntry{{CoreID: "hub-a", BridgeID: "hub-a"}, {CoreID: "hub-b", BridgeID: "hub-b"}},
		},
		InboundDeclaration: []hub.CapabilityGrant{{
			GrantID: "decl-r24-loop", PeerID: "hub-b", Direction: bridge.GrantDirectionInbound, Domain: "agent-os-bridge",
			SkillID: "bridge-delegate", VersionConstraint: "=1.0.0", MaxSensitivity: "S1", State: bridge.GrantStateActive,
		}},
	}
	code, resp = r24PostEnvelope(t, env.baseC, r24PeerToken(t, env.kpB, "hub-b", "hub-b", "hub-c"), r24SignEnvelope(t, env.kpB, "hub-b", reqLoop))
	if code != http.StatusOK || resp["accepted"] != true || resp["correlation_id"] != corrLoop {
		t.Fatalf("loop attempt envelope should be accepted first: %d %v", code, resp)
	}
	taskCLoop := r24String(resp["task_id"])
	taskCL, ok, err := env.c.State.GetTask(taskCLoop)
	if err != nil || !ok || taskCL.Federation == nil || taskCL.Federation.HopIndex != 2 || !taskCL.Federation.AllowSubdelegation || len(taskCL.Federation.Path) != 2 {
		t.Fatalf("hub-c loop task federation context unexpected: %+v err=%v", taskCL.Federation, err)
	}
	apCL := r19PendingApproval(t, env.c, taskCLoop)
	if apCL.ToolName != "bridge.delegate" {
		t.Fatalf("hub-c loop approval unexpected: %+v", apCL)
	}
	r19Approve(t, env.c, "approver-b", apCL, "loop approval")
	finalCL := r24WaitTerminalFailed(t, env.c, taskCLoop)
	if len(finalCL.Steps) != 1 || finalCL.Steps[0].Outcome != "failed" || !strings.Contains(finalCL.Steps[0].Reason, "path_loop") {
		t.Fatalf("hub-c loop step unexpected: %+v", finalCL.Steps)
	}
	cLoopOut := r24OutRecordByCorrelation(t, env.c, corrLoop, "hub-b")
	if cLoopOut["state"] != "failed" || cLoopOut["reason"] != "path_loop" || r24String(cLoopOut["remote_task_id"]) != "" {
		t.Fatalf("hub-c loop out record unexpected: %v", cLoopOut)
	}
	loopAudit := r24FindAudit(r24WaitAuditForCorrelation(t, env.c, corrLoop, taskCLoop, 5*time.Second, "bridge_delegation_failed"), "bridge_delegation_failed")
	if loopAudit == nil || loopAudit["correlation_id"] != corrLoop || !strings.Contains(r24String(loopAudit["detail"]), "reason=path_loop") {
		t.Fatalf("hub-c loop audit unexpected: %v", loopAudit)
	}
	if r24TaskCount(t, env.b) != bBefore {
		t.Fatalf("hub-b must not receive looped delegation")
	}
	if v, err := env.c.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("hub-c audit chain invalid after loop: %+v err=%v", v, err)
	}
}
