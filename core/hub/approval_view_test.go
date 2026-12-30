package hub

import (
	"encoding/json"
	"strings"
	"testing"

	"agentos/core/governance"
	"agentos/shared/federation"
)

func TestApprovalViewFederationSourceFields(t *testing.T) {
	origin := &federation.OriginTaskRef{
		CoreID: "core-cabin1", TaskID: "task-origin-1", RunID: "run-1", StepID: "step-1",
		IdempotencyKey: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	federated := &governance.ApprovalRecord{
		ApprovalID: "apr-fed-1", TaskID: "task-fed-1", RunID: "run-1", StepID: "step-1",
		ToolName: "simcloud.instance_create", Requester: "bridge:bridge-core-cabin1", DeptID: "it-ops",
		Status: governance.ApprovalPending, RequiredApprovals: 1,
		CorrelationID: "fcor-0123456789abcdef01234567", OriginTaskRef: origin,
	}
	view := approvalToView(federated, "S1", 1)
	if view.CorrelationID != "fcor-0123456789abcdef01234567" || view.OriginTaskRef == nil {
		t.Fatalf("federated approval view missing source fields: %+v", view)
	}
	if view.OriginTaskRef.CoreID != origin.CoreID || view.OriginTaskRef.TaskID != origin.TaskID || view.OriginTaskRef.RunID != origin.RunID ||
		view.OriginTaskRef.StepID != origin.StepID || view.OriginTaskRef.IdempotencyKey != origin.IdempotencyKey {
		t.Fatalf("origin task ref unexpected: %+v", view.OriginTaskRef)
	}
	if view.OriginTaskRef == origin {
		t.Fatalf("approval view must copy origin task ref")
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	decoded := map[string]any{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["correlation_id"] != "fcor-0123456789abcdef01234567" {
		t.Fatalf("federated view json correlation_id unexpected: %s", raw)
	}
	ref, _ := decoded["origin_task_ref"].(map[string]any)
	if ref == nil || ref["core_id"] != "core-cabin1" || ref["task_id"] != "task-origin-1" {
		t.Fatalf("federated view json origin_task_ref unexpected: %s", raw)
	}

	local := &governance.ApprovalRecord{
		ApprovalID: "apr-local-1", TaskID: "task-local-1", RunID: "run-1", StepID: "step-1",
		ToolName: "osops.unit_status", Requester: "user/alice", DeptID: "it-ops",
		Status: governance.ApprovalPending, RequiredApprovals: 1,
	}
	localView := approvalToView(local, "S1", 1)
	if localView.CorrelationID != "" || localView.OriginTaskRef != nil {
		t.Fatalf("local approval view must not carry federation source fields: %+v", localView)
	}
	localRaw, err := json.Marshal(localView)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(localRaw), "correlation_id") || strings.Contains(string(localRaw), "origin_task_ref") {
		t.Fatalf("local approval view json must omit federation source fields: %s", localRaw)
	}
}
