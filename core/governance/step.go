package governance

import (
	"errors"
	"fmt"
	"strings"

	"agentos/core/config"
	"agentos/shared/anchorloop"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type StepInput struct {
	TriggerID       string
	TaskID          string
	RunID           string
	StepID          string
	TouchpointID    string
	ToolName        string
	Params          []byte
	Requester       string
	DeptID          string
	RequesterScope  []string
	MaxSensitivity  string
	Approval        *pb.ApprovalCredential
	Budget          config.BudgetConfig
	UsedToolCalls   int32
	TaskStartedAtMs int64
	PolicyVersion   string
	TraceID         string
	UsedTokens      int64
	UsedCostUsd     float64
}

type StepPlan struct {
	Profiles            string
	Tool                *pb.ToolContract
	TouchpointID        string
	ArgsDigest          string
	IdempotencyKey      string
	NeedsApproval       bool
	ApprovalRequirement *ApprovalRequirement
	ApprovalValid       bool
	Approvers           []string
}

func RequiredApprovals(se pb.ToolContract_SideEffect) int {
	switch se {
	case pb.ToolContract_READ_ONLY:
		return 0
	case pb.ToolContract_IRREVERSIBLE_WRITE:
		return 2
	default:
		return 1
	}
}

func IdempotencyKey(taskID, runID, stepID string) string {
	return sign.DigestBytes([]byte("idem|" + taskID + "|" + runID + "|" + stepID))
}

func canonicalParams(raw []byte) []byte {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return []byte("{}")
	}
	return raw
}

func (g *Governance) PrepareStep(in StepInput) (*StepPlan, error) {
	return g.prepareStep(in, false, false)
}

func (g *Governance) PrepareCompensation(in StepInput) (*StepPlan, error) {
	return g.prepareStep(in, true, true)
}

func (g *Governance) checkStepBlocking(in StepInput) error {
	if blocked, why := g.EstopBlocking(in.TouchpointID, in.TaskID); blocked {
		return &GateError{Code: "estop_active", Message: why}
	}
	if blocked, why := g.EstopBlockingDept(in.DeptID); blocked {
		return &GateError{Code: "estop_active", Message: why}
	}
	if blocked, why := g.TakeoverBlocking(in.TouchpointID, in.TaskID); blocked {
		return &GateError{Code: "takeover_active", Message: why}
	}
	if g.reg != nil && g.reg.IsQuarantined(in.TouchpointID) {
		return &GateError{Code: "touchpoint_quarantined", Message: "touchpoint quarantined: " + in.TouchpointID}
	}
	return nil
}

func (g *Governance) buildApprovalRequirement(tool *pb.ToolContract, in StepInput, params []byte, argsDigest, idem string, need int) *ApprovalRequirement {
	summary := approvalSummary(tool, in.Requester, params)
	req := &ApprovalRequirement{
		ToolName:          tool.Name,
		ArgsDigest:        argsDigest,
		IdempotencyKey:    idem,
		SideEffect:        tool.SideEffect.String(),
		RequiredApprovals: need,
		Risk:              riskLabel(tool.SideEffect),
		Summary:           summary,
		Rollback:          tool.Rollback,
	}
	if ToolIsBoundedLoop(tool) {
		bounded, rate := boundedToolSummary(tool, params)
		req.ExecutionMode = anchorloop.ExecutionModeBoundedLoop
		req.BoundedSummary = bounded
		req.SamplingRate = rate
		req.S3Excluded = true
		req.Summary = summary + "；" + bounded
	}
	return req
}

func (g *Governance) prepareStep(in StepInput, skipApprovalRequirement bool, skipBudget bool) (*StepPlan, error) {
	if err := g.checkStepBlocking(in); err != nil {
		return nil, err
	}
	owner, tool, ok := g.reg.FindToolOn(in.TouchpointID, in.ToolName)
	if !ok {
		obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "unknown_tool"}, 1)
		return nil, &GateError{Code: "unknown_tool", Message: "tool not registered: " + in.ToolName}
	}
	if in.TouchpointID != "" && owner != in.TouchpointID {
		obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "tool_touchpoint_mismatch"}, 1)
		return nil, &GateError{Code: "tool_touchpoint_mismatch", Message: fmt.Sprintf("tool %s belongs to touchpoint %s, not %s", in.ToolName, owner, in.TouchpointID)}
	}
	if g.reg != nil && g.reg.IsQuarantined(owner) {
		return nil, &GateError{Code: "touchpoint_quarantined", Message: "touchpoint quarantined: " + owner}
	}
	if g.forbiddenByPolicyFor(in.TriggerID, tool.Name) {
		obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "policy_forbidden"}, 1)
		return nil, &GateError{Code: "policy_forbidden", Message: "tool forbidden by trigger policy: " + tool.Name}
	}
	if err := g.validateBoundedTool(in, tool); err != nil {
		obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "bounded_contract"}, 1)
		return nil, err
	}
	if !PermissionSatisfied(in.RequesterScope, tool.Permissions) {
		obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "permission_denied"}, 1)
		return nil, &GateError{Code: "permission_denied", Message: fmt.Sprintf("requester %s lacks permission for %s", in.Requester, in.ToolName)}
	}
	if !SensitivityAllowed(in.MaxSensitivity, tool.Sensitivity) {
		obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "sensitivity_exceeded"}, 1)
		return nil, &GateError{Code: "sensitivity_exceeded", Message: fmt.Sprintf("tool sensitivity %s exceeds requester ceiling %s", tool.Sensitivity, in.MaxSensitivity)}
	}
	if !skipBudget {
		if err := g.CheckBudget(in.Budget, in.UsedToolCalls, in.TaskStartedAtMs); err != nil {
			obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "budget_exceeded"}, 1)
			return nil, &GateError{Code: "budget_exceeded", Message: err.Error()}
		}
		if err := g.CheckUsageBudget(in.Budget, in.UsedTokens, in.UsedCostUsd); err != nil {
			obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "budget_exceeded"}, 1)
			return nil, &GateError{Code: "budget_exceeded", Message: err.Error()}
		}
	}
	params := canonicalParams(in.Params)
	argsDigest, err := sign.DigestJSON(params)
	if err != nil {
		return nil, &GateError{Code: "invalid_params", Message: err.Error()}
	}
	idem := IdempotencyKey(in.TaskID, in.RunID, in.StepID)
	plan := &StepPlan{
		Profiles:       in.ToolName,
		Tool:           tool,
		TouchpointID:   owner,
		ArgsDigest:     argsDigest,
		IdempotencyKey: idem,
	}
	need := g.approvalNeedFor(in.TriggerID, tool.SideEffect)
	if need == 0 || skipApprovalRequirement {
		return plan, nil
	}
	if in.Approval == nil {
		plan.NeedsApproval = true
		plan.ApprovalRequirement = g.buildApprovalRequirement(tool, in, params, argsDigest, idem, need)
		return plan, nil
	}
	if err := g.ValidateApprovalCredential(in.Approval, in.TaskID, in.RunID, in.StepID, tool.Name, argsDigest, idem, need); err != nil {
		obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "approval_invalid"}, 1)
		return nil, &GateError{Code: "approval_invalid", Message: err.Error()}
	}
	plan.ApprovalValid = true
	plan.Approvers = append([]string(nil), in.Approval.Approvers...)
	return plan, nil
}

func (g *Governance) AuthorizeForPep(in StepInput) (*pb.RequesterToken, *StepPlan, error) {
	plan, err := g.prepareStep(in, true, false)
	if err != nil {
		return nil, nil, err
	}
	if in.Approval != nil {
		need := g.approvalNeedFor(in.TriggerID, plan.Tool.SideEffect)
		if need > 0 {
			if err := g.ValidateApprovalCredential(in.Approval, in.TaskID, in.RunID, in.StepID, plan.Tool.Name, plan.ArgsDigest, plan.IdempotencyKey, need); err != nil {
				return nil, nil, &GateError{Code: "approval_invalid", Message: err.Error()}
			}
			plan.ApprovalValid = true
			plan.Approvers = append([]string(nil), in.Approval.Approvers...)
		}
	}
	tok, err := g.IssueRequesterToken(TokenClaims{
		Subject:        in.Requester,
		DeptID:         in.DeptID,
		Scope:          in.RequesterScope,
		MaxSensitivity: in.MaxSensitivity,
		TaskID:         in.TaskID,
		RunID:          in.RunID,
		TouchpointID:   plan.TouchpointID,
	})
	if err != nil {
		return nil, nil, err
	}
	return tok, plan, nil
}

func (g *Governance) AuthorizeCommand(in StepInput) (*pb.RequesterToken, *pb.ApprovalCredential, *StepPlan, error) {
	plan, err := g.PrepareStep(in)
	if err != nil {
		return nil, nil, nil, err
	}
	if plan.NeedsApproval {
		return nil, nil, nil, &GateError{Code: "approval_required", Message: "write operation requires approval credential before dispatch"}
	}
	tok, err := g.IssueRequesterToken(TokenClaims{
		Subject:        in.Requester,
		DeptID:         in.DeptID,
		Scope:          in.RequesterScope,
		MaxSensitivity: in.MaxSensitivity,
		TaskID:         in.TaskID,
		RunID:          in.RunID,
		TouchpointID:   plan.TouchpointID,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	var cred *pb.ApprovalCredential
	if plan.ApprovalValid {
		cred = in.Approval
	}
	return tok, cred, plan, nil
}

func (g *Governance) ValidateApprovalCredential(cred *pb.ApprovalCredential, taskID, runID, stepID, toolName, argsDigest, idemKey string, requiredApprovers int) error {
	if cred == nil {
		return errors.New("missing approval credential")
	}
	if err := sign.VerifyApprovalCredential(g.kp.Public, cred); err != nil {
		return errors.New("approval credential signature invalid")
	}
	if cred.ToolName != toolName || cred.ArgsDigest != argsDigest || cred.IdempotencyKey != idemKey ||
		cred.TaskId != taskID || cred.RunId != runID || cred.StepId != stepID {
		return errors.New("approval credential binding mismatch (tool/args/idempotency/task/run/step)")
	}
	if g.now().UnixMilli() >= cred.ExpiresAtMs {
		return errors.New("approval credential expired")
	}
	distinct := map[string]bool{}
	for _, a := range cred.Approvers {
		if strings.TrimSpace(a) != "" {
			distinct[a] = true
		}
	}
	if len(distinct) < requiredApprovers {
		return fmt.Errorf("approval requires %d distinct approvers, got %d", requiredApprovers, len(distinct))
	}
	return nil
}

func riskLabel(se pb.ToolContract_SideEffect) string {
	switch se {
	case pb.ToolContract_IRREVERSIBLE_WRITE:
		return "irreversible_write"
	case pb.ToolContract_REVERSIBLE_WRITE:
		return "reversible_write"
	default:
		return "read_only"
	}
}

func approvalSummary(tool *pb.ToolContract, requester string, params []byte) string {
	return fmt.Sprintf("请求人 %s 请求执行 %s（%s）；副作用类别 %s；回滚方式：%s；参数摘要（脱敏）：%s",
		requester, tool.Name, tool.Description, riskLabel(tool.SideEffect), tool.Rollback, anchorloop.RedactParamsJSON(params))
}

type GateError struct {
	Code    string
	Message string
}

func (e *GateError) Error() string { return e.Code + ": " + e.Message }

func IsGateCode(err error, code string) (*GateError, bool) {
	var ge *GateError
	if errors.As(err, &ge) && ge.Code == code {
		return ge, true
	}
	return nil, false
}
