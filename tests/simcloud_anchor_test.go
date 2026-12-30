package tests

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/simcloud"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

var simcloudIDPattern = regexp.MustCompile(`^simcloud-i-[0-9a-f]{4}$`)

func simcloudMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func TestSimcloudAnchorCreateListChainAndManifest(t *testing.T) {
	env := startSimcloudEnv(t)
	info := env.touchpointInfo(t)
	if !info.Connected || info.OwnerDept != "it-ops" || len(info.Tools) != 3 || len(info.Skills) != 3 {
		t.Fatalf("simcloud touchpoint registration unexpected: connected=%v dept=%s tools=%d skills=%d", info.Connected, info.OwnerDept, len(info.Tools), len(info.Skills))
	}
	createTool := info.Tools["simcloud.instance_create"]
	listTool := info.Tools["simcloud.instance_list"]
	termTool := info.Tools["simcloud.instance_terminate"]
	if createTool == nil || listTool == nil || termTool == nil {
		t.Fatalf("simcloud tools missing: %v", info.Tools)
	}
	if createTool.Sensitivity != "S1" || createTool.SideEffect != pb.ToolContract_REVERSIBLE_WRITE || strings.Join(createTool.Permissions, ",") != "simcloud.instance.create" {
		t.Fatalf("create tool contract unexpected: %+v", createTool)
	}
	if listTool.Sensitivity != "S0" || listTool.SideEffect != pb.ToolContract_READ_ONLY || strings.Join(listTool.Permissions, ",") != "simcloud.instance.read" {
		t.Fatalf("list tool contract unexpected: %+v", listTool)
	}
	if termTool.Sensitivity != "S2" || termTool.SideEffect != pb.ToolContract_IRREVERSIBLE_WRITE || strings.Join(termTool.Permissions, ",") != "simcloud.instance.terminate" {
		t.Fatalf("terminate tool contract unexpected: %+v", termTool)
	}
	if !strings.Contains(createTool.InputSchema, "memory_gb") || !strings.Contains(createTool.InputSchema, "environment") || !strings.Contains(termTool.InputSchema, `"const":true`) {
		t.Fatalf("simcloud tool schemas unexpected: create=%s terminate=%s", createTool.InputSchema, termTool.InputSchema)
	}
	skills := map[string]*pb.SkillIndex{}
	for _, sk := range info.Skills {
		skills[sk.SkillId] = sk
	}
	wantBindings := map[string]string{
		"instance.create": "simcloud.instance_create", "instance.list": "simcloud.instance_list", "instance.terminate": "simcloud.instance_terminate",
	}
	for skillID, toolName := range wantBindings {
		sk := skills[skillID]
		if sk == nil || sk.Version != "1.0.0" || sk.Digest == "" || len(sk.BoundTools) != 1 || sk.BoundTools[0] != toolName {
			t.Fatalf("skill %s binding unexpected: %+v", skillID, sk)
		}
	}

	alice := simcloudIdent("alice", "S1", "simcloud.instance.create", "simcloud.instance.read")
	res := env.submit(t, alice, "simcloud-create-1", "instance.create", map[string]any{
		"cpu": 2, "memory_gb": 4, "purpose": "api staging", "environment": "prod",
	})
	ap := r19PendingApproval(t, env.a, res.TaskID)
	if ap.ToolName != "simcloud.instance_create" || ap.RequiredApprovals != 1 || ap.Risk != "reversible_write" || ap.TouchpointID != env.tpID {
		t.Fatalf("create approval requirement unexpected: %+v", ap)
	}
	if dec := env.approveAs(t, "approver-a", ap, "approved simulated instance"); !dec.Final || dec.Status != "approved" {
		t.Fatalf("create approval not final: %+v", dec)
	}
	final := r19WaitTaskTerminal(t, env.a, res.TaskID, 25*time.Second)
	if final.Status != orchestration.TaskSucceeded {
		t.Fatalf("create task final=%s reason=%s steps=%+v", final.Status, final.Reason, final.Steps)
	}
	if len(final.Steps) != 1 || final.Steps[0].ToolName != "simcloud.instance_create" || final.Steps[0].Outcome != "succeeded" {
		t.Fatalf("create step unexpected: %+v", final.Steps)
	}
	rcpt, result := env.receipt(t, final)
	if rcpt.TouchpointId != env.tpID || rcpt.ToolName != "simcloud.instance_create" || rcpt.Decision != "allowed" || rcpt.Outcome != "succeeded" || !rcpt.SideEffect {
		t.Fatalf("create receipt unexpected: %+v", rcpt)
	}
	if result["simulated"] != true || result["operation"] != "instance.create" || result["backend"] != simcloud.BackendStateFile {
		t.Fatalf("create result evidence unexpected: %v", result)
	}
	inst := simcloudMap(result["instance"])
	id, _ := inst["id"].(string)
	if !simcloudIDPattern.MatchString(id) || inst["status"] != simcloud.StatusRunning || inst["cpu"] != float64(2) || inst["memory_gb"] != float64(4) ||
		inst["purpose"] != "api staging" || inst["environment"] != "prod" || inst["created_by"] != "alice" || inst["created_at_ms"] == float64(0) {
		t.Fatalf("created instance unexpected: %v", inst)
	}
	ev := simcloudMap(result["evidence"])
	spec := simcloudMap(ev["spec"])
	if ev["operation"] != "instance.create" || ev["instance_id"] != id || ev["status"] != simcloud.StatusRunning || ev["simulated"] != true ||
		spec["cpu"] != float64(2) || spec["memory_gb"] != float64(4) || spec["purpose"] != "api staging" || spec["environment"] != "prod" {
		t.Fatalf("create evidence unexpected: %v", ev)
	}
	state := env.stateInstances(t)
	if len(state) != 1 || state[0].ID != id || state[0].Status != simcloud.StatusRunning {
		t.Fatalf("simcloud state file unexpected: %+v", state)
	}

	viewer := simcloudIdent("viewer", "S0", "simcloud.instance.read")
	listRes := env.submit(t, viewer, "simcloud-list-1", "instance.list", map[string]any{})
	listFinal := r19WaitTaskTerminal(t, env.a, listRes.TaskID, 25*time.Second)
	if listFinal.Status != orchestration.TaskSucceeded {
		t.Fatalf("list task final=%s reason=%s steps=%+v", listFinal.Status, listFinal.Reason, listFinal.Steps)
	}
	if n := env.approvalCountForTask(listRes.TaskID); n != 0 {
		t.Fatalf("read-only list must not create approvals: %d", n)
	}
	listReceipt, listResult := env.receipt(t, listFinal)
	if listReceipt.ToolName != "simcloud.instance_list" || listReceipt.Decision != "allowed" || listReceipt.Outcome != "succeeded" || listReceipt.SideEffect {
		t.Fatalf("list receipt unexpected: %+v", listReceipt)
	}
	if listResult["count"] != float64(1) || listResult["operation"] != "instance.list" || listResult["simulated"] != true {
		t.Fatalf("list result unexpected: %v", listResult)
	}
	if items, _ := listResult["instances"].([]any); len(items) != 1 || simcloudMap(items[0])["id"] != id || simcloudMap(items[0])["status"] != simcloud.StatusRunning {
		t.Fatalf("list result instances unexpected: %v", listResult["instances"])
	}
	if v, err := env.a.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("simcloud core audit chain invalid: %+v err=%v", v, err)
	}
}

func TestSimcloudAnchorTerminateStrongConfirmAndSensitivity(t *testing.T) {
	env := startSimcloudEnv(t)
	seed, err := env.cloud.Create(simcloud.Spec{CPU: 2, MemoryGB: 4, Purpose: "terminate target", Environment: "staging"}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	bob := simcloudIdent("bob", "S2", "simcloud.instance.terminate", "simcloud.instance.read")
	badRes := env.submit(t, bob, "simcloud-term-bad", "instance.terminate", map[string]any{
		"instance_id": seed.ID, "confirm": false, "reason": "strong confirm drill",
	})
	badAp := r19PendingApproval(t, env.a, badRes.TaskID)
	if badAp.ToolName != "simcloud.instance_terminate" || badAp.RequiredApprovals != 2 || badAp.Risk != "irreversible_write" || badAp.TouchpointID != env.tpID {
		t.Fatalf("terminate approval requirement unexpected: %+v", badAp)
	}
	first := env.approveAs(t, "approver-a", badAp, "first approval")
	if first.Final || first.Status != "pending" {
		t.Fatalf("first of two approvals must be partial: %+v", first)
	}
	if cur, gerr := env.cloud.Get(seed.ID); gerr != nil || cur.Status != simcloud.StatusRunning {
		t.Fatalf("instance must still run after one approval: %+v err=%v", cur, gerr)
	}
	second := env.approveAs(t, "approver-b", badAp, "second approval")
	if !second.Final || second.Status != "approved" {
		t.Fatalf("second approval must be final: %+v", second)
	}
	badFinal := r19WaitTaskTerminal(t, env.a, badRes.TaskID, 25*time.Second)
	if badFinal.Status != orchestration.TaskFailed {
		t.Fatalf("confirm=false terminate should fail: %+v", badFinal)
	}
	if len(badFinal.Steps) != 1 || badFinal.Steps[0].Outcome != "failed" || !strings.Contains(badFinal.Steps[0].Reason, "strong_confirmation_required") {
		t.Fatalf("strong confirmation rejection unexpected: %+v", badFinal.Steps)
	}
	if cur, gerr := env.cloud.Get(seed.ID); gerr != nil || cur.Status != simcloud.StatusRunning {
		t.Fatalf("rejected terminate must not change instance state: %+v err=%v", cur, gerr)
	}
	if state := env.stateInstances(t); len(state) != 1 || state[0].Status != simcloud.StatusRunning {
		t.Fatalf("state file must stay running after rejected terminate: %+v", state)
	}

	okRes := env.submit(t, bob, "simcloud-term-ok", "instance.terminate", map[string]any{
		"instance_id": seed.ID, "confirm": true, "reason": "cleanup drill",
	})
	okAp := r19PendingApproval(t, env.a, okRes.TaskID)
	if okAp.RequiredApprovals != 2 {
		t.Fatalf("terminate still requires two approvals: %+v", okAp)
	}
	if dec := env.approveAs(t, "approver-a", okAp, "first ok"); dec.Final || dec.Status != "pending" {
		t.Fatalf("first ok approval must be partial: %+v", dec)
	}
	if dec := env.approveAs(t, "approver-b", okAp, "second ok"); !dec.Final || dec.Status != "approved" {
		t.Fatalf("second ok approval must be final: %+v", dec)
	}
	okFinal := r19WaitTaskTerminal(t, env.a, okRes.TaskID, 25*time.Second)
	if okFinal.Status != orchestration.TaskSucceeded {
		t.Fatalf("terminate task final=%s reason=%s steps=%+v", okFinal.Status, okFinal.Reason, okFinal.Steps)
	}
	termReceipt, termResult := env.receipt(t, okFinal)
	if termReceipt.ToolName != "simcloud.instance_terminate" || termReceipt.Outcome != "succeeded" || !termReceipt.SideEffect {
		t.Fatalf("terminate receipt unexpected: %+v", termReceipt)
	}
	if termResult["terminated"] != true || termResult["simulated"] != true || termResult["operation"] != "instance.terminate" {
		t.Fatalf("terminate result unexpected: %v", termResult)
	}
	termInst := simcloudMap(termResult["instance"])
	if termInst["status"] != simcloud.StatusTerminated || termInst["terminated_by"] != "bob" || termInst["terminate_reason"] != "cleanup drill" || termInst["terminated_at_ms"] == float64(0) {
		t.Fatalf("terminated instance unexpected: %v", termInst)
	}
	termEv := simcloudMap(termResult["evidence"])
	if termEv["status_before"] != simcloud.StatusRunning || termEv["status_after"] != simcloud.StatusTerminated || termEv["confirmed"] != true || termEv["operation"] != "instance.terminate" || termEv["simulated"] != true {
		t.Fatalf("terminate evidence unexpected: %v", termEv)
	}
	if cur, gerr := env.cloud.Get(seed.ID); gerr != nil || cur.Status != simcloud.StatusTerminated {
		t.Fatalf("instance not terminated after success: %+v err=%v", cur, gerr)
	}
	if state := env.stateInstances(t); len(state) != 1 || state[0].Status != simcloud.StatusTerminated {
		t.Fatalf("state file not terminated after success: %+v", state)
	}

	target, err := env.cloud.Create(simcloud.Spec{CPU: 1, MemoryGB: 1, Purpose: "guard target", Environment: "dev"}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	aliceS1 := simcloudIdent("alice", "S1", "simcloud.instance.terminate", "simcloud.instance.read")
	sensRes, sensErr := env.a.Hub.SubmitIntent(context.Background(), aliceS1, hub.IntentRequest{
		Text: "simcloud instance.terminate", IdempotencyKey: "simcloud-term-sens",
		TaskHint: &hub.TaskHint{SkillID: "instance.terminate", SkillVersion: "1.0.0", TouchpointID: env.tpID, Context: map[string]any{
			"instance_id": target.ID, "confirm": true, "reason": "sensitivity drill",
		}},
	})
	if sensErr == nil || sensErr.Code != hub.CodeForbidden || !strings.Contains(sensErr.Message, "sensitivity exceeds requester ceiling") || sensRes.TaskID != "" {
		t.Fatalf("S1 requester terminate should be rejected at intent admission: res=%+v err=%+v", sensRes, sensErr)
	}
	if cur, gerr := env.cloud.Get(target.ID); gerr != nil || cur.Status != simcloud.StatusRunning {
		t.Fatalf("sensitivity-denied terminate must not change instance: %+v err=%v", cur, gerr)
	}
	charlie := simcloudIdent("charlie", "S2", "simcloud.instance.read")
	permRes, permErr := env.a.Hub.SubmitIntent(context.Background(), charlie, hub.IntentRequest{
		Text: "simcloud instance.terminate", IdempotencyKey: "simcloud-term-perm",
		TaskHint: &hub.TaskHint{SkillID: "instance.terminate", SkillVersion: "1.0.0", TouchpointID: env.tpID, Context: map[string]any{
			"instance_id": target.ID, "confirm": true, "reason": "permission drill",
		}},
	})
	if permErr == nil || permErr.Code != hub.CodeForbidden || !strings.Contains(permErr.Message, "lacks permission for skill") || permRes.TaskID != "" {
		t.Fatalf("missing terminate scope should be rejected at intent admission: res=%+v err=%+v", permRes, permErr)
	}
	if cur, gerr := env.cloud.Get(target.ID); gerr != nil || cur.Status != simcloud.StatusRunning {
		t.Fatalf("permission-denied terminate must not change instance: %+v err=%v", cur, gerr)
	}
	if state := env.stateInstances(t); len(state) != 2 || state[0].Status != simcloud.StatusTerminated || state[1].Status != simcloud.StatusRunning {
		t.Fatalf("state file changed after denied terminate intents: %+v", state)
	}
	if recs, lerr := env.a.Gov.ListApprovals(""); lerr != nil || len(recs) != 2 {
		t.Fatalf("denied intents must not create approvals: count=%d err=%v", len(recs), lerr)
	}
	if v, err := env.a.Audit.Verify(); err != nil || !v.Valid {
		t.Fatalf("simcloud core audit chain invalid: %+v err=%v", v, err)
	}
}
