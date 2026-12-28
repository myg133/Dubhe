package tests

import (
	"encoding/json"
	"testing"
	"time"

	"agentos/core/governance"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func consoleV2SeedUI(t *testing.T, env *ms07Env) map[string]string {
	t.Helper()
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	env.App.Registry.Register(&registry.TouchpointInfo{
		TouchpointID: "tp-v2-ui", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: kp.Public, Connected: true, ManifestVersion: "v1",
		Tools: map[string]*pb.ToolContract{
			"svc.write": {
				Name: "svc.write", Description: "sensitive reversible write",
				SideEffect: pb.ToolContract_REVERSIBLE_WRITE, Sensitivity: "S2",
				Permissions: []string{"svc.write"}, Rollback: "revert",
			},
		},
	})
	now := time.Now().UnixMilli()
	taskID := "task-v2-approval-ui"
	task := &orchestration.TaskState{
		TaskID: taskID, RunID: "run-1", WorkflowID: "wf-" + taskID, Status: orchestration.TaskWaitingApproval,
		TriggerID: "northbound", PolicyVersion: "northbound-v1", DeptID: "it-ops", Requester: "alice",
		RequesterScope: []string{"alerting.read", "alerting.ticket.ack", "alerting.ticket.close"}, MaxSensitivity: "S2",
		IntentSummary: "V2 sensitive approval fixture", SourceTouchpoint: "tp-v2-ui",
		Steps: []*orchestration.StepState{{
			StepID: "step-1", Index: 1, ToolName: "svc.write", Status: orchestration.StepWaitingApproval,
			TouchpointID: "tp-v2-ui", SideEffect: "REVERSIBLE_WRITE",
			Params:         json.RawMessage(`{"ticket_id":"T-V2-UI","secret":"V2_SECRET_PARAM"}`),
			PlanReason:     "V2_SECRET_PLAN",
			ExpectedImpact: "V2_SECRET_IMPACT",
		}},
		ApprovalIDs: []string{}, ReceiptIDs: []string{},
		CreatedAtMs: now, UpdatedAtMs: now,
		Manifest: &orchestration.Manifest{
			ManifestID: "man-v2-ui", ManifestHash: "sha256:man-v2-ui", TaskID: taskID, RunID: "run-1",
			DeptID: "it-ops", Requester: "alice", CreatedAtMs: now, TriggerSource: "fixture",
			IntentSummary: "V2 sensitive approval fixture", ActiveSkillRef: "tp-v2-ui/svc-write@1.0.0",
			ModelProfile: "mock-deterministic-v1", ModelTier: "mock", PolicyDecision: "allow",
			PolicyVersion: "northbound-v1", StepIDs: []string{"step-1"},
		},
	}
	if err := env.App.State.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	rec, err := env.App.Gov.CreateApproval(taskID, "run-1", "step-1", "tp-v2-ui", "alice", "it-ops", "northbound-v1", "trace-v2-ui", &governance.ApprovalRequirement{
		ToolName: "svc.write", ArgsDigest: "sha256:v2-ui-digest", IdempotencyKey: "idem-v2-ui",
		SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write",
		Summary: "V2_SECRET_SUMMARY", Rollback: "V2_SECRET_ROLLBACK",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = env.App.State.UpdateTask(taskID, func(ts *orchestration.TaskState) error {
		ts.ApprovalIDs = append(ts.ApprovalIDs, rec.ApprovalID)
		if st := ts.FindStep("step-1"); st != nil {
			st.ApprovalID = rec.ApprovalID
			st.ArgsDigest = rec.ArgsDigest
			st.IdempotencyKey = rec.IdempotencyKey
		}
		return nil
	})
	return map[string]string{
		"CONSOLE_V2_S2_APPROVAL":  rec.ApprovalID,
		"CONSOLE_V2_S2_TASK":      taskID,
		"CONSOLE_V2_SECRET_PARAM": "V2_SECRET_PARAM",
		"CONSOLE_V2_SECRET_SUM":   "V2_SECRET_SUMMARY",
		"CONSOLE_V2_SECRET_PLAN":  "V2_SECRET_PLAN",
		"CONSOLE_V2_SECRET_IMP":   "V2_SECRET_IMPACT",
		"CONSOLE_V2_SECRET_DIG":   "sha256:v2-ui-digest",
	}
}
