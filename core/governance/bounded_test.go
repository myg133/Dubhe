package governance

import (
	"strings"
	"testing"

	"agentos/core/registry"
	"agentos/shared/anchorloop"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func registerBoundedTools(t *testing.T, g *Governance) {
	t.Helper()
	modelRef := "ui-navigator@1.0.0#sha256:" + strings.Repeat("a", 64)
	info := &registry.TouchpointInfo{
		TouchpointID: "tp-1", OwnerDept: "it-ops", Scope: "shared", Connected: true,
		Tools: map[string]*pb.ToolContract{
			"svc.read": {
				Name: "svc.read", Description: "read", InputSchema: `{}`,
				SideEffect: pb.ToolContract_READ_ONLY, Permissions: []string{"svc.read"}, Sensitivity: "S1", Idempotent: true,
			},
			"svc.write": {
				Name: "svc.write", Description: "write", InputSchema: `{}`,
				SideEffect: pb.ToolContract_REVERSIBLE_WRITE, Permissions: []string{"svc.write"}, Sensitivity: "S2", Idempotent: true, Rollback: "revert",
			},
			"ui.input_text": {
				Name: "ui.input_text", Description: "input text", InputSchema: `{"type":"object"}`,
				SideEffect: pb.ToolContract_REVERSIBLE_WRITE, Permissions: []string{"svc.write"}, Sensitivity: "S2",
				Rollback: "manual",
				ExecutionPolicy: &pb.ExecutionPolicy{
					ExecutionMode:  anchorloop.ExecutionModeBoundedLoop,
					EvidenceTypes:  []string{"masked_screenshot_sequence", "action_log", "selfcheck"},
					Postconditions: []string{"field_value_equals_text_digest"},
					AllowedActions: []string{"click", "type_text", "done"},
					ModelRef:       modelRef, Bounds: anchorloop.BoundsToProto(anchorloop.DefaultBounds()),
					SamplingRate: anchorloop.DefaultSamplingRateS2, S3Excluded: true,
				},
			},
			"ui.delete_all": {
				Name: "ui.delete_all", Description: "irreversible", InputSchema: `{"type":"object"}`,
				SideEffect: pb.ToolContract_IRREVERSIBLE_WRITE, Permissions: []string{"svc.write"}, Sensitivity: "S3",
				ExecutionPolicy: &pb.ExecutionPolicy{
					ExecutionMode: anchorloop.ExecutionModeBoundedLoop,
					EvidenceTypes: []string{"action_log"}, Postconditions: []string{"window_present"},
					ModelRef: modelRef, Bounds: anchorloop.BoundsToProto(anchorloop.DefaultBounds()), S3Excluded: true,
				},
			},
		},
	}
	if err := g.reg.Register(info); err != nil {
		t.Fatal(err)
	}
}

func TestBoundedApprovalSummaryMasksTextAndShowsBounds(t *testing.T) {
	g, _, _ := newTestGovernance(t)
	registerBoundedTools(t, g)
	secret := "TopSecret-Input-9988!"
	in := baseStepInput("ui.input_text", map[string]any{"target_process": "notepad", "window_id": "win-0000000000001234", "text": secret})
	in.RequesterScope = []string{"svc.read", "svc.write"}
	in.MaxSensitivity = "S2"
	plan, err := g.PrepareStep(in)
	if err != nil {
		t.Fatal(err)
	}
	req := plan.ApprovalRequirement
	if req == nil || !plan.NeedsApproval {
		t.Fatalf("bounded S2 must need approval: %+v", plan)
	}
	if req.ExecutionMode != anchorloop.ExecutionModeBoundedLoop || req.SamplingRate != anchorloop.DefaultSamplingRateS2 || !req.S3Excluded {
		t.Fatalf("bounded requirement metadata unexpected: %+v", req)
	}
	for _, text := range []string{req.Summary, req.BoundedSummary} {
		if strings.Contains(text, secret) {
			t.Fatalf("approval summary leaked plaintext: %s", text)
		}
	}
	if !strings.Contains(req.BoundedSummary, "max_steps") && !strings.Contains(req.BoundedSummary, "预算") {
		t.Fatalf("bounded summary missing budget: %s", req.BoundedSummary)
	}
	if !strings.Contains(req.Summary, anchorloop.HiddenNotice) || !strings.Contains(req.Summary, "bounded_tool_forbidden") {
		t.Fatalf("approval summary missing redaction/bounded notice: %s", req.Summary)
	}
	rec, err := g.CreateApproval("task-1", "run-1", "step-1", "tp-1", "requester", "it-ops", "p@v1", "trace-1", req)
	if err != nil {
		t.Fatal(err)
	}
	if rec.ExecutionMode != anchorloop.ExecutionModeBoundedLoop || rec.BoundedSummary == "" || !rec.S3Excluded || strings.Contains(rec.RequestSummary, secret) {
		t.Fatalf("approval record unexpected: %+v", rec)
	}
	plain := baseStepInput("svc.write", map[string]any{"id": 1, "text": secret})
	plain.RequesterScope = []string{"svc.read", "svc.write"}
	plain.MaxSensitivity = "S2"
	plainPlan, err := g.PrepareStep(plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plainPlan.ApprovalRequirement.Summary, secret) || !strings.Contains(plainPlan.ApprovalRequirement.Summary, anchorloop.HiddenNotice) {
		t.Fatalf("non-bounded summary must also mask text: %s", plainPlan.ApprovalRequirement.Summary)
	}
}

func TestBoundedS3ForbiddenAndTimeoutAlignment(t *testing.T) {
	g, cfg, _ := newTestGovernance(t)
	registerBoundedTools(t, g)
	in := baseStepInput("ui.delete_all", map[string]any{"target_process": "notepad", "text": "x"})
	in.RequesterScope = []string{"svc.read", "svc.write"}
	in.MaxSensitivity = "S3"
	if _, err := g.PrepareStep(in); err == nil || !strings.HasPrefix(err.Error(), anchorloop.ReasonBoundedForbidden) {
		t.Fatalf("S3 bounded must be forbidden: %v", err)
	}
	in2 := baseStepInput("ui.input_text", map[string]any{"target_process": "notepad", "text": "x"})
	in2.RequesterScope = []string{"svc.read", "svc.write"}
	in2.MaxSensitivity = "S2"
	cfg.Inference.TimeoutMs = 25000
	if _, err := g.PrepareStep(in2); err == nil || !strings.HasPrefix(err.Error(), "timeout_alignment_invalid") {
		t.Fatalf("core inference timeout below 30s must be rejected: %v", err)
	}
	cfg.Inference.TimeoutMs = 30000
	in2.Budget.MaxWallTimeMs = 1000
	if _, err := g.PrepareStep(in2); err == nil || !strings.HasPrefix(err.Error(), "timeout_alignment_invalid") {
		t.Fatalf("task wall time below anchor budget must be rejected: %v", err)
	}
}
