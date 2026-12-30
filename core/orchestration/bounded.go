package orchestration

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"

	"agentos/core/governance"
	"agentos/shared/anchorloop"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func skillIDFromRefOrchestration(ref string) string {
	s := strings.TrimSpace(ref)
	if s == "" {
		return ""
	}
	if i := strings.Index(s, "#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.Index(s, "@"); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndex(s, "/"); i >= 0 {
		s = s[i+1:]
	}
	return s
}

func parseStringParam(raw json.RawMessage, key string) string {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func (a *Activities) effectiveBoundedBounds(tool *pb.ToolContract) (anchorloop.Bounds, error) {
	bounds := anchorloop.BoundsFromProto(tool.ExecutionPolicy.Bounds).WithDefaults()
	if err := bounds.ValidateWithinHard(); err != nil {
		return anchorloop.Bounds{}, err
	}
	if a.Cfg == nil || a.Cfg.Inference.TimeoutMs < 30000 {
		return anchorloop.Bounds{}, errors.New("timeout_alignment_invalid: core inference timeout must be >= 30000ms")
	}
	return bounds, nil
}

func boundedGrantAllowedActions(policy *pb.ExecutionPolicy) []string {
	if policy != nil && len(policy.AllowedActions) > 0 {
		return append([]string(nil), policy.AllowedActions...)
	}
	return append([]string(nil), anchorloop.DefaultAllowedActions...)
}

func boundedGrantSamplingRate(policy *pb.ExecutionPolicy, cfgDefault float64) float64 {
	if policy != nil && policy.SamplingRate > 0 {
		return policy.SamplingRate
	}
	if cfgDefault > 0 {
		return cfgDefault
	}
	return anchorloop.DefaultSamplingRateS2
}

func (a *Activities) buildBoundedGrant(task *TaskState, step *StepState, plan *governance.StepPlan, approvalID string, nowMs int64) (*pb.BoundedExecutionGrant, error) {
	tool := plan.Tool
	policy := tool.ExecutionPolicy
	if !governance.ToolIsBoundedLoop(tool) {
		return nil, nil
	}
	if tool.SideEffect == pb.ToolContract_IRREVERSIBLE_WRITE {
		return nil, errors.New(anchorloop.ReasonBoundedForbidden)
	}
	bounds, err := a.effectiveBoundedBounds(tool)
	if err != nil {
		return nil, err
	}
	if task.Budget.MaxWallTimeMs > 0 && task.Budget.MaxWallTimeMs < bounds.TimeBudgetMs {
		return nil, errors.New("timeout_alignment_invalid: task max_wall_time_ms below anchor time_budget_ms")
	}
	snapshot, err := anchorloop.BoundsSnapshotDigest(bounds)
	if err != nil {
		return nil, err
	}
	target := parseStringParam(step.Params, "target_process")
	windowID := parseStringParam(step.Params, "window_id")
	grant := &pb.BoundedExecutionGrant{
		GrantId: "bge-" + uuid.NewString()[:12], TaskId: task.TaskID, RunId: task.RunID, StepId: step.StepID,
		ApprovalId: approvalID, SkillRef: task.SkillRef, FunctionTool: step.ToolName,
		ParamsDigest: plan.ArgsDigest, IdempotencyKey: plan.IdempotencyKey,
		AllowedActions: boundedGrantAllowedActions(policy),
		MaxSteps:       int32(bounds.MaxSteps), MaxActions: int32(bounds.MaxActions), MaxChars: int32(bounds.MaxChars),
		MaxRetries: int32(bounds.MaxRetries), TimeBudgetMs: bounds.TimeBudgetMs,
		StepTimeoutMs: bounds.StepTimeoutMs, TtlMs: bounds.TTLMs, IssuedAtMs: nowMs, ExpiresAtMs: nowMs + bounds.TTLMs,
		EvidencePolicy:       anchorloop.EvidencePolicyDefault,
		SamplingRate:         boundedGrantSamplingRate(policy, a.Cfg.Evidence.SamplingRateS2),
		BoundsSnapshotDigest: snapshot, Nonce: "ns-" + uuid.NewString()[:12],
		PolicyVersion: anchorloop.PolicyVersion, ExecutionMode: anchorloop.ExecutionModeBoundedLoop,
	}
	if target != "" {
		grant.AllowedProcesses = append(grant.AllowedProcesses, &pb.BoundedProcess{Id: target})
	}
	if windowID != "" {
		grant.WindowScope = append(grant.WindowScope, &pb.BoundedWindow{WindowId: windowID})
	}
	if err := anchorloop.SignGrant(a.Gov.KeyPair(), grant); err != nil {
		return nil, err
	}
	return grant, nil
}
