package tests

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestConsoleV2AuditorReadOnlyAndGlobalEstopFallback(t *testing.T) {
	a, signToken, _ := startMS07App(t, nil)
	base := "http://" + a.NorthboundAddr()
	auditorTok := signToken("audit.li", "it-ops", []string{"auditor"}, []string{"*"}, "S3", "jti-v2-auditor")
	aliceTok := signToken("alice", "it-ops", []string{"requester"}, []string{"svc.read"}, "S1", "jti-v2-alice")
	ownerTok := signToken("owner", "it-ops", []string{"domain_owner", "oncall"}, []string{"*"}, "S3", "jti-v2-owner")
	bobTok := signToken("bob", "it-ops", []string{"approver"}, []string{"svc.read"}, "S1", "jti-v2-bob")

	ms07MkTask(t, a, "task-v2-local", orchestration.TaskWaitingApproval, "alice", "it-ops", "S1", "tp-x", []*orchestration.StepState{{
		StepID: "step-1", Index: 1, ToolName: "svc.write", Status: orchestration.StepWaitingApproval,
		TouchpointID: "tp-x", SideEffect: "REVERSIBLE_WRITE", ApprovalID: "apr-v2-pending",
	}})
	aprID := ms07MkApproval(t, a, "task-v2-local", "step-1", "svc.write", "alice", "it-ops", "sha256:v2-args", 1, "REVERSIBLE_WRITE")
	ms07MkTask(t, a, "task-v2-other", orchestration.TaskRunning, "carol", "other-dept", "S1", "tp-x", nil)
	if _, err := a.Audit.Append(audit.Record{EventType: audit.TypeAdmin, DeptID: "other-dept", RequesterID: "carol", Decision: "seed_v2"}); err != nil {
		t.Fatal(err)
	}

	auditorClient := mustDialClient(t, base, nil, auditorTok, fullCaps())
	if auditorClient.Welcome.Permissions == nil || !auditorClient.Welcome.Permissions.Auditor || !auditorClient.Welcome.Permissions.ReadOnly {
		t.Fatalf("auditor permissions must mark read-only: %+v", auditorClient.Welcome.Permissions)
	}
	p := auditorClient.Welcome.Permissions
	if p.EstopGlobal || p.EstopLocal || p.Takeover || p.Replay || p.Ops || p.Approver {
		t.Fatalf("auditor must not receive write permissions: %+v", p)
	}
	aliceClient := mustDialClient(t, base, nil, aliceTok, fullCaps())
	ap := aliceClient.Welcome.Permissions
	if ap == nil || !ap.EstopGlobal || ap.EstopLocal || ap.Takeover || ap.Ops || ap.Approver || ap.Auditor {
		t.Fatalf("non-role requester must receive only effective global estop fallback: %+v", ap)
	}
	bobClient := mustDialClient(t, base, nil, bobTok, fullCaps())
	if bobClient.Welcome.Permissions == nil || !bobClient.Welcome.Permissions.Approver || !bobClient.Welcome.Permissions.EstopGlobal || bobClient.Welcome.Permissions.Takeover {
		t.Fatalf("approver permissions unexpected: %+v", bobClient.Welcome.Permissions)
	}

	tasks, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/tasks", auditorTok, nil)
	if status != 200 {
		t.Fatalf("auditor list tasks failed: %d %v", status, tasks)
	}
	rawTasks, _ := json.Marshal(tasks)
	if !strings.Contains(string(rawTasks), "task-v2-other") || !strings.Contains(string(rawTasks), "task-v2-local") {
		t.Fatalf("auditor must read tasks across departments: %s", string(rawTasks))
	}
	beforeAudit, _ := a.Audit.List(0)
	audResp, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/audit?limit=200", auditorTok, nil)
	if status != 200 || asMap(audResp["chain"])["valid"] != true {
		t.Fatalf("auditor audit query failed: %d %v", status, audResp)
	}
	if asInt(audResp["count"]) != len(beforeAudit) {
		t.Fatalf("auditor must receive full audit chain: count=%v want=%d", audResp["count"], len(beforeAudit))
	}
	if _, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/registry", auditorTok, nil); status != 200 {
		t.Fatalf("auditor registry read failed: %d", status)
	}

	denied := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/hub/v1/intents", map[string]any{"text": "readonly write?", "idempotency_key": "v2-intent"}},
		{http.MethodPost, "/hub/v1/estop", map[string]any{"scope": "global", "reason": "auditor must not estop"}},
		{http.MethodPost, "/hub/v1/estop", map[string]any{"scope": "task", "target": "task-v2-local", "reason": "auditor must not estop"}},
		{http.MethodPost, "/hub/v1/estop/release", map[string]any{"scope": "global"}},
		{http.MethodPost, "/hub/v1/takeover", map[string]any{"scope": "task", "target": "task-v2-local", "reason": "auditor must not takeover"}},
		{http.MethodPost, "/hub/v1/takeover/release", map[string]any{"scope": "task", "target": "task-v2-local"}},
		{http.MethodPost, "/hub/v1/unknown/resolve", map[string]any{"task_id": "task-v2-local", "run_id": "run-1", "step_id": "step-1", "resolution": "executed"}},
		{http.MethodPost, "/hub/v1/approvals/" + aprID + "/decision", map[string]any{"args_digest": "sha256:v2-args", "decision": "approved"}},
		{http.MethodPost, "/hub/v1/approvals/" + aprID + "/break_glass", map[string]any{"reason": "auditor reveal"}},
		{http.MethodPost, "/hub/v1/situation/correct", map[string]any{"kind": "entity", "key": "v2", "reason": "auditor"}},
		{http.MethodPost, "/hub/v1/tasks/task-v2-local/readonly-check", map[string]any{}},
	}
	for _, d := range denied {
		resp, st := restCall(t, base, nil, d.method, d.path, auditorTok, d.body)
		if st != 403 {
			t.Fatalf("auditor write %s %s must be 403, got %d %v", d.method, d.path, st, resp)
		}
	}

	es, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/estop", aliceTok, map[string]any{"scope": "global", "reason": "safety first drill"})
	if status != 200 || es["active"] != true {
		t.Fatalf("non-role authenticated principal must be able to engage global estop: %d %v", status, es)
	}
	if _, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/estop", aliceTok, map[string]any{"scope": "task", "target": "task-v2-local", "reason": "local must stay gated"}); status != 403 {
		t.Fatalf("non-role caller local estop must remain 403, got %d", status)
	}
	if _, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/estop/release", aliceTok, map[string]any{"scope": "global"}); status != 403 {
		t.Fatalf("non-role caller must not release global estop, got %d", status)
	}
	recs, _ := a.Audit.List(0)
	if findAudit(recs, func(r audit.Record) bool {
		return r.EventType == audit.TypeEstop && r.Decision == "global_fallback" && r.RequesterID == "alice" && strings.Contains(r.Detail, "safety_first=true")
	}) == nil {
		t.Fatalf("global estop fallback must be audited explicitly")
	}
	if findAudit(recs, func(r audit.Record) bool {
		return r.EventType == audit.TypeEstop && r.Decision == "engaged" && r.RequesterID == "alice"
	}) == nil {
		t.Fatalf("global estop engage audit missing")
	}
	if _, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/estop/release", ownerTok, map[string]any{"scope": "global"}); status != 200 {
		t.Fatalf("owner global estop release failed: %d", status)
	}
}

func TestConsoleV2BreakGlassApprovalRevealAudited(t *testing.T) {
	a, signToken, _ := startMS07App(t, nil)
	base := "http://" + a.NorthboundAddr()
	bobTok := signToken("bob", "it-ops", []string{"approver"}, []string{"svc.read", "svc.write"}, "S1", "jti-v2-bg-bob")
	ownerTok := signToken("owner", "it-ops", []string{"domain_owner", "oncall"}, []string{"*"}, "S3", "jti-v2-bg-owner")
	auditorTok := signToken("audit.li", "it-ops", []string{"auditor"}, []string{"*"}, "S3", "jti-v2-bg-auditor")

	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	ms07RegisterTouchpoint(t, a, "tp-bg", kp)
	if _, _, ok := a.Registry.FindToolOn("tp-bg", "svc.write"); !ok {
		a.Registry.Register(&registry.TouchpointInfo{
			TouchpointID: "tp-bg", OwnerDept: "it-ops", Scope: "dept-private", PublicKey: kp.Public, Connected: true, ManifestVersion: "v1",
			Tools: map[string]*pb.ToolContract{
				"svc.write": {Name: "svc.write", SideEffect: pb.ToolContract_REVERSIBLE_WRITE, Sensitivity: "S2", Permissions: []string{"svc.write"}, Rollback: "revert"},
			},
		})
	}
	now := time.Now().UnixMilli()
	taskID := "task-v2-bg"
	ms07MkTask(t, a, taskID, orchestration.TaskWaitingApproval, "alice", "it-ops", "S2", "tp-bg", []*orchestration.StepState{{
		StepID: "step-bg", Index: 1, ToolName: "svc.write", Status: orchestration.StepWaitingApproval,
		TouchpointID: "tp-bg", SideEffect: "REVERSIBLE_WRITE",
		Params:         json.RawMessage(`{"ticket_id":"T-BG","secret":"BG_PARAM_SECRET"}`),
		PlanReason:     "BG_PLAN_SECRET",
		ExpectedImpact: "BG_IMPACT_SECRET",
	}})
	_, _ = a.State.UpdateTask(taskID, func(ts *orchestration.TaskState) error {
		ts.IntentSummary = "TOP_SECRET_INTENT"
		ts.Manifest = &orchestration.Manifest{
			ManifestID: "man-bg", ManifestHash: "sha256:man-bg", TaskID: taskID, RunID: "run-1",
			DeptID: "it-ops", Requester: "alice", CreatedAtMs: now, TriggerSource: "fixture",
			IntentSummary: "TOP_SECRET_INTENT", PolicyVersion: "northbound-v1", ModelProfile: "mock-deterministic-v1",
		}
		return nil
	})
	rec, err := a.Gov.CreateApproval(taskID, "run-1", "step-bg", "tp-bg", "alice", "it-ops", "northbound-v1", "trace-v2-bg", &governance.ApprovalRequirement{
		ToolName: "svc.write", ArgsDigest: "sha256:bg-digest", IdempotencyKey: "idem-bg",
		SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write",
		Summary: "BG_SUMMARY_SECRET", Rollback: "BG_ROLLBACK_SECRET",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = a.State.UpdateTask(taskID, func(ts *orchestration.TaskState) error {
		ts.ApprovalIDs = append(ts.ApprovalIDs, rec.ApprovalID)
		if st := ts.FindStep("step-bg"); st != nil {
			st.ApprovalID = rec.ApprovalID
			st.ArgsDigest = rec.ArgsDigest
			st.IdempotencyKey = rec.IdempotencyKey
		}
		return nil
	})

	list, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/approvals?status=pending", bobTok, nil)
	if status != 200 {
		t.Fatalf("bob list approvals failed: %d %v", status, list)
	}
	var got map[string]any
	for _, item := range asList(list["approvals"]) {
		m := asMap(item)
		if asStr(m["approval_id"]) == rec.ApprovalID {
			got = m
		}
	}
	if got == nil || got["trimmed"] != true {
		t.Fatalf("S2 approval must appear trimmed for S1 approver: %v", list)
	}
	rawList, _ := json.Marshal(list)
	for _, secret := range []string{"BG_SUMMARY_SECRET", "BG_ROLLBACK_SECRET", "sha256:bg-digest", "idem-bg"} {
		if strings.Contains(string(rawList), secret) {
			t.Fatalf("trimmed approval leaked %s: %s", secret, string(rawList))
		}
	}
	one, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/approvals/"+rec.ApprovalID, bobTok, nil)
	if status != 200 || one["trimmed"] != true || asStr(one["args_digest"]) != "" || asStr(one["request_summary"]) != "" {
		t.Fatalf("get approval must be trimmed for S1 approver: %d %v", status, one)
	}

	if resp, st := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+rec.ApprovalID+"/break_glass", ownerTok, map[string]any{"reason": "owner not approver"}); st != 403 || asStr(resp["code"]) != hub.CodeApprovalForbidden {
		t.Fatalf("non-approver break-glass must be 403 %s, got %d %v", hub.CodeApprovalForbidden, st, resp)
	}
	if resp, st := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+rec.ApprovalID+"/break_glass", bobTok, map[string]any{"reason": "   "}); st != 400 || asStr(resp["code"]) != hub.CodeUnsupportedType {
		t.Fatalf("empty break-glass reason must be 400, got %d %v", st, resp)
	}
	if resp, st := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+rec.ApprovalID+"/break_glass", auditorTok, map[string]any{"reason": "auditor wants reveal"}); st != 403 {
		t.Fatalf("auditor break-glass must be 403, got %d %v", st, resp)
	}
	reveal, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+rec.ApprovalID+"/break_glass", bobTok, map[string]any{"reason": "verify sensitive write"})
	if status != 200 {
		t.Fatalf("approver break-glass reveal failed: %d %v", status, reveal)
	}
	if asStr(reveal["args_digest"]) != "sha256:bg-digest" || asStr(reveal["request_summary"]) != "BG_SUMMARY_SECRET" ||
		asStr(reveal["manifest_id"]) != "man-bg" || asStr(reveal["manifest_hash"]) != "sha256:man-bg" ||
		asInt(reveal["expires_at_ms"]) <= asInt(reveal["granted_at_ms"]) || asStr(reveal["audit_id"]) == "" {
		t.Fatalf("break-glass reveal incomplete: %v", reveal)
	}
	rawReveal, _ := json.Marshal(reveal)
	for _, want := range []string{"BG_PARAM_SECRET", "BG_PLAN_SECRET", "BG_IMPACT_SECRET", "TOP_SECRET_INTENT"} {
		if !strings.Contains(string(rawReveal), want) {
			t.Fatalf("break-glass reveal missing %s: %s", want, string(rawReveal))
		}
	}
	audResp, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/audit?limit=200", ownerTok, nil)
	if status != 200 || asMap(audResp["chain"])["valid"] != true {
		t.Fatalf("audit query after break-glass failed: %d %v", status, audResp)
	}
	rawAud, _ := json.Marshal(audResp["records"])
	if !strings.Contains(string(rawAud), "break_glass_revealed") || !strings.Contains(string(rawAud), "verify sensitive write") || !strings.Contains(string(rawAud), "approval_id="+rec.ApprovalID) {
		t.Fatalf("break-glass audit record missing: %s", string(rawAud)[:minInt(len(string(rawAud)), 1000)])
	}
	dec, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+rec.ApprovalID+"/decision", bobTok, map[string]any{
		"args_digest": asStr(reveal["args_digest"]), "decision": "approved", "comment": "approved after break-glass review",
	})
	if status != 200 || dec["status"] != "approved" {
		t.Fatalf("approver decision after reveal failed: %d %v", status, dec)
	}
	if resp, st := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+rec.ApprovalID+"/break_glass", bobTok, map[string]any{"reason": "second reveal"}); st != 409 {
		t.Fatalf("break-glass on non-pending approval must be 409, got %d %v", st, resp)
	}
}

func TestConsoleV2UnknownTakeoverAndTouchpointAccess(t *testing.T) {
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	a, signToken, _ := startMS07App(t, func(cfg *config.Config) {
		cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
			TouchpointID: "tp-v2-list", OwnerDept: "it-ops", Scope: "dept-private",
			PublicKey: sign.EncodePublicKey(kp.Public),
		}}
	})
	base := "http://" + a.NorthboundAddr()
	ownerTok := signToken("owner", "it-ops", []string{"domain_owner", "oncall"}, []string{"*"}, "S3", "jti-v2-unk-owner")
	opsTok := signToken("platform", "it-ops", []string{"platform_ops"}, []string{"*"}, "S3", "jti-v2-unk-ops")
	secTok := signToken("sec", "it-ops", []string{"security_oncall"}, []string{"*"}, "S3", "jti-v2-sec")
	domTok := signToken("dom", "it-ops", []string{"domain_owner"}, []string{"*"}, "S3", "jti-v2-dom")

	a.Registry.Register(&registry.TouchpointInfo{
		TouchpointID: "tp-v2-list", OwnerDept: "it-ops", Scope: "dept-private", PublicKey: kp.Public,
		Connected: true, ManifestVersion: "v1", Tools: map[string]*pb.ToolContract{}, Skills: nil,
	})
	a.Registry.Register(&registry.TouchpointInfo{
		TouchpointID: "tp-v2-unlisted", OwnerDept: "other-dept", Scope: "dept-private", PublicKey: kp.Public,
		Connected: true, ManifestVersion: "v2",
	})
	_, _ = a.Audit.Append(audit.Record{EventType: audit.TypeAdmin, TouchpointID: "tp-v2-list", Decision: "hello_rejected", Detail: "public key does not match pinned key"})
	_, _ = a.Audit.Append(audit.Record{EventType: audit.TypeAdmin, TouchpointID: "tp-rogue", Decision: "register_rejected", Detail: "missing manifest"})
	regResp, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/registry", ownerTok, nil)
	if status != 200 {
		t.Fatalf("registry query failed: %d %v", status, regResp)
	}
	access := asMap(regResp["touchpoint_access"])
	if access == nil || asInt(access["rejected_total"]) < 2 {
		t.Fatalf("touchpoint_access missing rejections: %v", regResp)
	}
	entries := map[string]map[string]any{}
	for _, item := range asList(access["expected_touchpoints"]) {
		m := asMap(item)
		entries[asStr(m["touchpoint_id"])] = m
	}
	listEntry := entries["tp-v2-list"]
	if listEntry == nil || listEntry["whitelisted"] != true || listEntry["connected"] != true || asStr(listEntry["status"]) != "active" ||
		asStr(listEntry["last_reject_reason"]) != "public key does not match pinned key" {
		t.Fatalf("whitelisted touchpoint access entry unexpected: %v", listEntry)
	}
	unlisted := entries["tp-v2-unlisted"]
	if unlisted == nil || unlisted["whitelisted"] != false || asStr(unlisted["status"]) != "active" {
		t.Fatalf("unlisted registry touchpoint entry unexpected: %v", unlisted)
	}
	rogue := entries["tp-rogue"]
	if rogue == nil || asStr(rogue["status"]) != "rejected" || asStr(rogue["last_reject_reason"]) != "missing manifest" {
		t.Fatalf("rejected touchpoint entry unexpected: %v", rogue)
	}

	now := time.Now().UnixMilli()
	ms07MkTask(t, a, "task-v2-unk", orchestration.TaskFailed, "alice", "it-ops", "S1", "tp-v2-list", []*orchestration.StepState{{
		StepID: "step-1", Index: 1, ToolName: "alerting.ack_ticket", Status: orchestration.StepUnknown,
		Outcome: "unknown", TouchpointID: "tp-v2-list", SideEffect: "REVERSIBLE_WRITE",
		IdempotencyKey: "idem-v2-unk", ArgsDigest: "sha256:v2-unk",
	}})
	_, _ = a.State.UpdateTask("task-v2-unk", func(ts *orchestration.TaskState) error {
		ts.Reason = "manual_reconciliation_required"
		ts.UnknownReconcile = true
		return nil
	})
	if err := a.State.PutUnknown(&orchestration.UnknownRecord{
		TaskID: "task-v2-unk", RunID: "run-1", StepID: "step-1", ToolName: "alerting.ack_ticket",
		TouchpointID: "tp-v2-list", IdempotencyKey: "idem-v2-unk", ArgsDigest: "sha256:v2-unk",
		Reason: "receipt missing", Status: "pending_manual_reconciliation", CreatedAtMs: now,
	}); err != nil {
		t.Fatal(err)
	}
	ms07MkTask(t, a, "task-v2-term", orchestration.TaskFailed, "alice", "it-ops", "S1", "tp-v2-list", []*orchestration.StepState{{
		StepID: "step-1", Index: 1, ToolName: "alerting.ack_ticket", Status: orchestration.StepFailed,
	}})
	if resp, st := restCall(t, base, nil, http.MethodPost, "/hub/v1/takeover", ownerTok, map[string]any{"scope": "task", "target": "task-v2-term", "reason": "no unknown"}); st != 409 || asStr(resp["code"]) != hub.CodeConflict {
		t.Fatalf("terminal task without pending unknown must stay 409, got %d %v", st, resp)
	}
	if resp, st := restCall(t, base, nil, http.MethodPost, "/hub/v1/takeover", opsTok, map[string]any{"scope": "task", "target": "task-v2-unk", "reason": "ops lacks takeover"}); st != 403 || asStr(resp["code"]) != hub.CodeTakeoverForbidden {
		t.Fatalf("platform_ops-only principal without takeover role must be 403, got %d %v", st, resp)
	}
	tk, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/takeover", ownerTok, map[string]any{"scope": "task", "target": "task-v2-unk", "reason": "combined unknown drill"})
	if status != 200 || tk["active"] != true {
		t.Fatalf("takeover on terminal task with pending unknown must succeed: %d %v", status, tk)
	}
	list, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/takeover", ownerTok, nil)
	if status != 200 || len(asList(list["takeovers"])) == 0 {
		t.Fatalf("takeover list missing combined takeover: %d %v", status, list)
	}
	resolved, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/unknown/resolve", ownerTok, map[string]any{
		"task_id": "task-v2-unk", "run_id": "run-1", "step_id": "step-1", "resolution": "executed", "reason": "verified executed",
	})
	if status != 200 || asStr(resolved["status"]) != "resolved_executed" || asStr(resolved["resolution"]) != "executed" {
		t.Fatalf("unknown resolution in combined takeover failed: %d %v", status, resolved)
	}
	rel, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/takeover/release", ownerTok, map[string]any{"scope": "task", "target": "task-v2-unk"})
	if status != 200 || rel["active"] != false {
		t.Fatalf("combined takeover release failed: %d %v", status, rel)
	}
	recs, _ := a.Audit.List(0)
	wantAudits := []struct {
		EventType string
		Decision  string
	}{
		{EventType: audit.TypeTakeover, Decision: "taken_over"},
		{EventType: audit.TypeTakeover, Decision: "released"},
		{EventType: audit.TypeReconcile, Decision: "resolved_executed"},
	}
	for _, want := range wantAudits {
		if findAudit(recs, func(r audit.Record) bool {
			return r.EventType == want.EventType && r.Decision == want.Decision && r.TaskID == "task-v2-unk"
		}) == nil {
			t.Fatalf("combined takeover audit missing %s/%s", want.EventType, want.Decision)
		}
	}

	for name, tok := range map[string]string{"security_oncall": secTok, "domain_owner": domTok} {
		for _, path := range []string{"/hub/v1/registry", "/hub/v1/pipeline", "/hub/v1/audit?limit=50"} {
			if resp, st := restCall(t, base, nil, http.MethodGet, path, tok, nil); st != 200 {
				t.Fatalf("%s read-only L3 query %s failed: %d %v", name, path, st, resp)
			}
		}
	}
	secClient := mustDialClient(t, base, nil, secTok, fullCaps())
	if secClient.Welcome.Permissions == nil || secClient.Welcome.Permissions.Ops || secClient.Welcome.Permissions.Takeover || secClient.Welcome.Permissions.Approver {
		t.Fatalf("security_oncall must not receive ops/takeover/approver permissions: %+v", secClient.Welcome.Permissions)
	}
	domClient := mustDialClient(t, base, nil, domTok, fullCaps())
	if domClient.Welcome.Permissions == nil || domClient.Welcome.Permissions.Ops || !domClient.Welcome.Permissions.Takeover {
		t.Fatalf("domain_owner permissions unexpected: %+v", domClient.Welcome.Permissions)
	}
}

func TestConsoleV2ReadonlyCheckTicket(t *testing.T) {
	env := startMS07RealEnv(t)
	_, ticket := env.Demo.CreateAlert("readonly ticket check", 1, "checkout-api")
	base := env.Base
	steps := []*orchestration.StepState{{
		StepID: "step-1", Index: 1, ToolName: "alerting.ack_ticket", Status: orchestration.StepReconciling,
		TouchpointID: env.TPID, SideEffect: "REVERSIBLE_WRITE",
		Params: json.RawMessage(`{"ticket_id":"` + ticket.ID + `"}`), IdempotencyKey: "idem-ro-check", ArgsDigest: "sha256:ro-check",
	}}
	task := ms07MkFixtureTask(t, env, "task-v2-readonly", orchestration.TaskRunning, "alice", "S1", steps)
	before, _, _ := env.App.State.GetTask(task.TaskID)
	beforeSteps := len(before.Steps)
	beforeReceipts := len(before.ReceiptIDs)
	resp, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/"+task.TaskID+"/readonly-check", env.Tokens["owner"], map[string]any{})
	if status != 200 {
		t.Fatalf("readonly check failed: %d %v", status, resp)
	}
	if asStr(resp["tool_name"]) != "alerting.get_ticket" || asStr(resp["ticket_id"]) != ticket.ID ||
		asStr(resp["outcome"]) != "succeeded" || resp["read_only"] != true || resp["memory_written"] != false ||
		resp["signature_valid"] != true || asStr(resp["receipt_id"]) == "" || asStr(resp["audit_id"]) == "" {
		t.Fatalf("readonly check response unexpected: %v", resp)
	}
	rawResp, _ := json.Marshal(resp["result"])
	if !strings.Contains(string(rawResp), ticket.ID) || !strings.Contains(strings.ToLower(string(rawResp)), "open") {
		t.Fatalf("readonly check result must contain live ticket data: %s", string(rawResp))
	}
	tk, ok := env.Demo.GetTicket(ticket.ID)
	if !ok || tk.Status != "open" || len(tk.Actions) != 0 {
		t.Fatalf("readonly check must not modify ticket: %+v", tk)
	}
	after, _, _ := env.App.State.GetTask(task.TaskID)
	if after.Status != orchestration.TaskRunning || len(after.Steps) != beforeSteps || len(after.ReceiptIDs) != beforeReceipts {
		t.Fatalf("readonly check must not mutate task state: before_steps=%d after_steps=%d receipts=%v", beforeSteps, len(after.Steps), after.ReceiptIDs)
	}
	recs, _ := env.App.Audit.List(500)
	aud := findAudit(recs, func(r audit.Record) bool {
		return r.EventType == audit.TypeCommand && r.Decision == "readonly_check" && r.TaskID == task.TaskID &&
			r.Principal != nil && r.Principal.UserID == "owner" &&
			strings.Contains(r.Detail, "memory_written=false") && strings.Contains(r.Detail, "receipt_id="+asStr(resp["receipt_id"]))
	})
	if aud == nil {
		t.Fatalf("readonly check audit record missing or incomplete")
	}
	if resp, st := restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/"+task.TaskID+"/readonly-check", env.Tokens["alice"], map[string]any{}); st != 403 {
		t.Fatalf("non-operator readonly check must be 403, got %d %v", st, resp)
	}
	if resp, st := restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/"+task.TaskID+"/readonly-check", env.Tokens["owner"], map[string]any{"tool_name": "alerting.close_ticket"}); st != 400 || asStr(resp["code"]) != hub.CodeUnsupportedType {
		t.Fatalf("readonly check must reject non-whitelisted tools: %d %v", st, resp)
	}
	if verify, err := env.App.Audit.Verify(); err != nil || !verify.Valid {
		t.Fatalf("audit chain invalid after readonly check: %+v err=%v", verify, err)
	}
}
