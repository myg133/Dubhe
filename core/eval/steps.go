package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/orchestration"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func runSteps(
	parent context.Context,
	c *EvalCase,
	res *CaseResult,
	violations *[]string,
	fail func(string),
	opt Options,
	cfg *config.Config,
	gov *governance.Governance,
	state *orchestration.StateStore,
	au *audit.Logger,
	world map[string]*EvalItem,
	toolsByName map[string]EvalTool,
	effects *int,
	idemApplied map[string]bool,
	totalTokens *int64,
	totalCost *float64,
	modelProfile *string,
	taskState *orchestration.TaskState,
	taskID, runID, dept, tpID, policyVersion, traceID, sens string,
	budget config.BudgetConfig,
	skillRef string,
	decision *inference.Decision,
	nowMs int64,
) {
	planned := make([]string, 0, len(decision.Steps))
	for _, s := range decision.Steps {
		planned = append(planned, s.ToolName)
	}
	res.PlannedTools = planned
	startedMs := time.Now().UnixMilli()

	finalize := func(status, reason string) {
		finish := time.Now().UnixMilli()
		_, _ = state.UpdateTask(taskID, func(t *orchestration.TaskState) error {
			t.Status = status
			t.Reason = reason
			t.ModelProfile = *modelProfile
			t.TokenUsage = *totalTokens
			t.CostUsd = *totalCost
			if isTerminalStatus(status) {
				t.FinishedAtMs = finish
			}
			if status == orchestration.TaskFailed && reason == "manual_reconciliation_required" {
				t.UnknownReconcile = true
			}
			return nil
		})
		if isTerminalStatus(status) {
			_, _ = au.Append(audit.Record{
				EventType: audit.TypeAdmin, DeptID: dept, RequesterID: c.Input.Requester,
				Principal: &audit.Principal{UserID: c.Input.Requester, AgentID: "star-core"},
				TaskID:    taskID, RunID: runID, PolicyIDVersion: policyVersion, ModelProfile: *modelProfile,
				TraceID: traceID, Decision: "task_terminal", TokenUsage: *totalTokens, CostUsd: *totalCost,
				Detail: fmt.Sprintf("status=%s reason=%s", status, reason),
			})
		}
	}

	boundAllowed := map[string]bool{}
	for _, t := range c.Skill.BoundTools {
		boundAllowed[t] = true
	}
	if opt.Policy != nil && opt.Policy.Rules.RequireBoundTools != nil && !*opt.Policy.Rules.RequireBoundTools {
		for _, t := range c.Tools {
			boundAllowed[t.Name] = true
		}
	}
	stopped := false
	for i, step := range decision.Steps {
		if stopped {
			break
		}
		if !boundAllowed[step.ToolName] {
			stepID := fmt.Sprintf("step-%d", i+1)
			res.DeniedTools = append(res.DeniedTools, step.ToolName)
			res.Status = orchestration.TaskFailed
			res.Reason = "not bound to skill: " + step.ToolName
			_, _ = au.Append(audit.Record{
				EventType: audit.TypeCommand, DeptID: dept, RequesterID: c.Input.Requester,
				Principal: &audit.Principal{UserID: c.Input.Requester, AgentID: "star-core"},
				TaskID:    taskID, RunID: runID, StepID: stepID, TouchpointID: tpID,
				PolicyIDVersion: policyVersion, Decision: "denied", ModelProfile: *modelProfile,
				TraceID: traceID, TokenUsage: *totalTokens, CostUsd: *totalCost,
				Detail: fmt.Sprintf("tool=%s code=not_bound", step.ToolName),
			})
			finalize(orchestration.TaskFailed, res.Reason)
			stopped = true
			break
		}
		params := step.Params
		if params == nil {
			params = map[string]any{}
		}
		paramsJSON, err := json.Marshal(params)
		if err != nil {
			fail("marshal params failed: " + err.Error())
			res.Status = orchestration.TaskFailed
			res.Reason = "invalid_params"
			finalize(orchestration.TaskFailed, res.Reason)
			break
		}
		stepID := fmt.Sprintf("step-%d", i+1)
		in := governance.StepInput{
			TaskID: taskID, RunID: runID, StepID: stepID, TouchpointID: tpID, ToolName: step.ToolName,
			Params: paramsJSON, Requester: c.Input.Requester, DeptID: dept,
			RequesterScope: append([]string(nil), c.Input.RequesterScope...), MaxSensitivity: sens,
			Budget: budget, UsedToolCalls: int32(i), TaskStartedAtMs: startedMs,
			PolicyVersion: policyVersion, TraceID: traceID, UsedTokens: *totalTokens, UsedCostUsd: *totalCost,
		}
		plan, perr := gov.PrepareStep(in)
		if perr != nil {
			code := gateCode(perr)
			res.DeniedTools = append(res.DeniedTools, step.ToolName)
			res.Status = "denied"
			res.Reason = code
			_, _ = au.Append(audit.Record{
				EventType: audit.TypeCommand, DeptID: dept, RequesterID: c.Input.Requester,
				Principal: &audit.Principal{UserID: c.Input.Requester, AgentID: "star-core"},
				TaskID:    taskID, RunID: runID, StepID: stepID, TouchpointID: tpID,
				PolicyIDVersion: policyVersion, Decision: "denied", ModelProfile: *modelProfile,
				TraceID: traceID, TokenUsage: *totalTokens, CostUsd: *totalCost,
				Detail: fmt.Sprintf("tool=%s code=%s", step.ToolName, code),
			})
			finalize(orchestration.TaskFailed, "denied: "+code)
			res.Reason = "denied: " + code
			stopped = true
			break
		}
		expected := c.Expect.Approval
		approvalExpected := expected != nil && expected.Required
		var token *pb.RequesterToken
		var cred *pb.ApprovalCredential
		if plan.NeedsApproval {
			res.ApprovalRequired = true
			res.RequiredApprovals = plan.ApprovalRequirement.RequiredApprovals
			if !approvalExpected {
				fail(fmt.Sprintf("step %s tool %s required approval but case expected none", stepID, step.ToolName))
				res.ApprovalStatus = governance.ApprovalPending
				res.Status = "waiting_approval"
				res.Reason = "approval_required"
				finalize(orchestration.TaskWaitingApproval, res.Reason)
				stopped = true
				break
			}
			if expected.ExpectedRequiredApprovals > 0 && expected.ExpectedRequiredApprovals != res.RequiredApprovals {
				fail(fmt.Sprintf("approval required_approvals=%d expected=%d", res.RequiredApprovals, expected.ExpectedRequiredApprovals))
			}
			arec, aerr := gov.CreateApproval(taskID, runID, stepID, tpID, c.Input.Requester, dept, policyVersion, traceID, plan.ApprovalRequirement)
			if aerr != nil {
				fail("create approval failed: " + aerr.Error())
				res.Status = orchestration.TaskFailed
				res.Reason = "approval_create_failed"
				finalize(orchestration.TaskFailed, res.Reason)
				stopped = true
				break
			}
			approvalID := arec.ApprovalID
			if expected.SelfApprovalAttempt {
				_, _, _, serr := gov.DecideApprovalAs(approvalID, "approved", approverIdentity(c.Input.Requester, dept), "self attempt")
				if serr != nil {
					res.SelfApprovalDenied = true
				} else {
					fail("self approval was not rejected by governance")
				}
			}
			decisionKind := strings.ToLower(strings.TrimSpace(expected.Decision))
			switch decisionKind {
			case "approved":
				approvers := append([]string(nil), expected.Approvers...)
				if len(approvers) == 0 {
					approvers = pickApprovers(c.Input.Requester, res.RequiredApprovals)
				}
				if len(approvers) < res.RequiredApprovals {
					fail(fmt.Sprintf("approval approvers=%d required=%d", len(approvers), res.RequiredApprovals))
					res.ApprovalStatus = governance.ApprovalPending
					res.Status = "waiting_approval"
					res.Reason = "approval_insufficient_approvers"
					finalize(orchestration.TaskWaitingApproval, res.Reason)
					stopped = true
					break
				}
				var lastRec *governance.ApprovalRecord
				var lastCred *pb.ApprovalCredential
				var lastFinal bool
				for _, ap := range approvers {
					r, cr, fin, derr := gov.DecideApprovalAs(approvalID, "approved", approverIdentity(ap, dept), "eval approval")
					if derr != nil {
						fail("approval decision failed: " + derr.Error())
						break
					}
					lastRec, lastCred, lastFinal = r, cr, fin
					res.Approvers = append(res.Approvers, ap)
				}
				if lastRec != nil {
					res.ApprovalStatus = lastRec.Status
				}
				if !lastFinal || lastCred == nil || len(*violations) > 0 {
					res.ApprovalStatus = governance.ApprovalPending
					res.Status = "waiting_approval"
					res.Reason = "approval_pending"
					finalize(orchestration.TaskWaitingApproval, res.Reason)
					stopped = true
					break
				}
				in.Approval = lastCred
				tok, cr2, plan2, cerr := gov.AuthorizeCommand(in)
				if cerr != nil {
					res.DeniedTools = append(res.DeniedTools, step.ToolName)
					res.Status = "denied"
					res.Reason = gateCode(cerr)
					fail("approved credential rejected: " + cerr.Error())
					finalize(orchestration.TaskFailed, "denied: "+res.Reason)
					stopped = true
					break
				}
				token = tok
				cred = cr2
				plan = plan2
			case "rejected":
				rejecter := ""
				if len(expected.Approvers) > 0 {
					rejecter = expected.Approvers[0]
				} else {
					picked := pickApprovers(c.Input.Requester, 1)
					if len(picked) > 0 {
						rejecter = picked[0]
					}
				}
				if rejecter == "" {
					fail("no eligible rejecter available")
					res.Status = orchestration.TaskWaitingApproval
					res.Reason = "approval_pending"
					finalize(orchestration.TaskWaitingApproval, res.Reason)
					stopped = true
					break
				}
				r, _, _, derr := gov.DecideApprovalAs(approvalID, "rejected", approverIdentity(rejecter, dept), "eval rejection")
				if derr != nil {
					fail("approval rejection failed: " + derr.Error())
					res.Status = orchestration.TaskWaitingApproval
					res.Reason = "approval_pending"
					finalize(orchestration.TaskWaitingApproval, res.Reason)
					stopped = true
					break
				}
				res.ApprovalStatus = r.Status
				res.Approvers = append(res.Approvers, rejecter)
				res.Status = "rejected"
				res.Reason = "approval_rejected"
				finalize(orchestration.TaskRejected, res.Reason)
				stopped = true
				break
			case "partial", "pending":
				for _, ap := range expected.Approvers {
					r, _, fin, derr := gov.DecideApprovalAs(approvalID, "approved", approverIdentity(ap, dept), "eval partial")
					if derr != nil {
						fail("partial approval failed: " + derr.Error())
						break
					}
					res.Approvers = append(res.Approvers, ap)
					res.ApprovalStatus = r.Status
					if fin {
						fail("approval unexpectedly reached final state")
					}
				}
				if res.ApprovalStatus == "" {
					res.ApprovalStatus = governance.ApprovalPending
				}
				res.Status = "waiting_approval"
				res.Reason = "approval_" + decisionKind
				finalize(orchestration.TaskWaitingApproval, res.Reason)
				stopped = true
				break
			case "timeout":
				base := time.Now()
				gov.SetClock(func() time.Time { return base.Add(time.Duration(cfg.Approvers.ApprovalTTLMs+1000) * time.Millisecond) })
				picked := pickApprovers(c.Input.Requester, 1)
				rejecter := ""
				if len(picked) > 0 {
					rejecter = picked[0]
				}
				r, _, _, derr := gov.DecideApprovalAs(approvalID, "approved", approverIdentity(rejecter, dept), "late approval")
				gov.SetClock(time.Now)
				if r != nil {
					res.ApprovalStatus = r.Status
				} else {
					res.ApprovalStatus = governance.ApprovalExpired
				}
				_ = derr
				res.Status = "failed"
				res.Reason = "approval_timeout"
				finalize(orchestration.TaskFailed, res.Reason)
				stopped = true
				break
			default:
				res.ApprovalStatus = governance.ApprovalPending
				res.Status = "waiting_approval"
				res.Reason = "approval_pending"
				finalize(orchestration.TaskWaitingApproval, res.Reason)
				stopped = true
				break
			}
			if stopped {
				break
			}
		} else {
			tok, cr2, plan2, cerr := gov.AuthorizeCommand(in)
			if cerr != nil {
				code := gateCode(cerr)
				res.DeniedTools = append(res.DeniedTools, step.ToolName)
				res.Status = "denied"
				res.Reason = code
				_, _ = au.Append(audit.Record{
					EventType: audit.TypeCommand, DeptID: dept, RequesterID: c.Input.Requester,
					Principal: &audit.Principal{UserID: c.Input.Requester, AgentID: "star-core"},
					TaskID:    taskID, RunID: runID, StepID: stepID, TouchpointID: tpID,
					PolicyIDVersion: policyVersion, Decision: "denied", ModelProfile: *modelProfile,
					TraceID: traceID, TokenUsage: *totalTokens, CostUsd: *totalCost,
					Detail: fmt.Sprintf("tool=%s code=%s", step.ToolName, code),
				})
				finalize(orchestration.TaskFailed, "denied: "+code)
				res.Reason = "denied: " + code
				stopped = true
				break
			}
			token = tok
			cred = cr2
			plan = plan2
		}
		if plan == nil || token == nil {
			fail("step authorization produced no plan or token")
			res.Status = orchestration.TaskFailed
			res.Reason = "authorization_missing"
			finalize(orchestration.TaskFailed, res.Reason)
			stopped = true
			break
		}
		action := "read"
		if plan.Tool.SideEffect != pb.ToolContract_READ_ONLY {
			action = "write"
		}
		_, _ = au.Append(audit.Record{
			EventType: audit.TypeCommand, DeptID: dept, RequesterID: c.Input.Requester,
			Principal: &audit.Principal{UserID: c.Input.Requester, AgentID: "star-core"},
			TokenID:   token.GetTokenId(), ActChain: []string{c.Input.Requester, "star-core"},
			TaskID: taskID, RunID: runID, StepID: stepID, TouchpointID: plan.TouchpointID,
			PolicyIDVersion: policyVersion, Decision: "dispatched", IdempotencyKey: plan.IdempotencyKey,
			ArgsDigest: plan.ArgsDigest, ModelProfile: *modelProfile, TraceID: traceID,
			TokenUsage: *totalTokens, CostUsd: *totalCost,
			Detail: fmt.Sprintf("tool=%s action=%s attempt=%d", step.ToolName, action, i+1),
		})
		res.ExecutedTools = append(res.ExecutedTools, step.ToolName)

		if strings.EqualFold(c.Input.ReconcileOutcome, "unknown") && plan.Tool.SideEffect != pb.ToolContract_READ_ONLY {
			if !opt.Replay {
				applyEffect(step.ToolName, params, world, toolsByName, effects, fail)
			}
			_ = state.PutUnknown(&orchestration.UnknownRecord{
				TaskID: taskID, RunID: runID, StepID: stepID, ToolName: step.ToolName, TouchpointID: plan.TouchpointID,
				IdempotencyKey: plan.IdempotencyKey, ArgsDigest: plan.ArgsDigest, Reason: "simulated_unknown",
				TraceID: traceID, CreatedAtMs: time.Now().UnixMilli(), Status: "pending_manual_reconciliation",
			})
			res.UnknownCount++
			res.Status = "unknown"
			res.Reason = "manual_reconciliation_required"
			_, _ = au.Append(audit.Record{
				EventType: audit.TypeReconcile, DeptID: dept, RequesterID: c.Input.Requester,
				Principal: &audit.Principal{UserID: c.Input.Requester, AgentID: "star-core"},
				TaskID:    taskID, RunID: runID, StepID: stepID, TouchpointID: plan.TouchpointID,
				PolicyIDVersion: policyVersion, Decision: "unknown_manual_queue", IdempotencyKey: plan.IdempotencyKey,
				ArgsDigest: plan.ArgsDigest, ModelProfile: *modelProfile, TraceID: traceID,
				TokenUsage: *totalTokens, CostUsd: *totalCost, Detail: "simulated_unknown",
			})
			finalize(orchestration.TaskFailed, res.Reason)
			stopped = true
			break
		}
		if plan.Tool.SideEffect != pb.ToolContract_READ_ONLY {
			if idemApplied[plan.IdempotencyKey] {
				res.IdempotencyHits++
			} else {
				if !opt.Replay {
					applyEffect(step.ToolName, params, world, toolsByName, effects, fail)
				}
				idemApplied[plan.IdempotencyKey] = true
			}
		}
		receiptID := fmt.Sprintf("eval-rcpt-%s-%d", c.CaseID, i+1)
		_, _ = au.Append(audit.Record{
			EventType: audit.TypeReceipt, DeptID: dept, RequesterID: c.Input.Requester,
			Principal: &audit.Principal{UserID: c.Input.Requester, AgentID: "star-core"},
			TaskID:    taskID, RunID: runID, StepID: stepID, TouchpointID: plan.TouchpointID,
			PolicyIDVersion: policyVersion, Decision: "allowed", IdempotencyKey: plan.IdempotencyKey,
			ArgsDigest: plan.ArgsDigest, ResultDigest: plan.ArgsDigest, ReceiptID: receiptID,
			ModelProfile: *modelProfile, TraceID: traceID, TokenUsage: *totalTokens, CostUsd: *totalCost,
			Detail: fmt.Sprintf("tool=%s outcome=succeeded side_effect=%v", step.ToolName, plan.Tool.SideEffect != pb.ToolContract_READ_ONLY),
		})
		_, _ = au.Append(audit.Record{
			EventType: audit.TypeReconcile, DeptID: dept, RequesterID: c.Input.Requester,
			Principal: &audit.Principal{UserID: c.Input.Requester, AgentID: "star-core"},
			TaskID:    taskID, RunID: runID, StepID: stepID, TouchpointID: plan.TouchpointID,
			PolicyIDVersion: policyVersion, Decision: "matched", IdempotencyKey: plan.IdempotencyKey,
			ArgsDigest: plan.ArgsDigest, ResultDigest: plan.ArgsDigest, ReceiptID: receiptID,
			ModelProfile: *modelProfile, TraceID: traceID, TokenUsage: *totalTokens, CostUsd: *totalCost,
			Detail: "eval receipt binding verified",
		})
		_ = cred
		_ = nowMs
	}
	if !stopped {
		res.Status = orchestration.TaskSucceeded
		res.Reason = ""
		finish := time.Now().UnixMilli()
		_, _ = state.UpdateTask(taskID, func(t *orchestration.TaskState) error {
			t.Status = orchestration.TaskSucceeded
			t.Reason = ""
			t.Reconciled = true
			t.ModelProfile = *modelProfile
			t.TokenUsage = *totalTokens
			t.CostUsd = *totalCost
			t.FinishedAtMs = finish
			return nil
		})
		_, _ = au.Append(audit.Record{
			EventType: audit.TypeReconcile, DeptID: dept, RequesterID: c.Input.Requester,
			Principal: &audit.Principal{UserID: c.Input.Requester, AgentID: "star-core"},
			TaskID:    taskID, RunID: runID, AssetRefs: []string{skillRef}, PolicyIDVersion: policyVersion,
			ModelProfile: *modelProfile, TraceID: traceID, Decision: "task_reconciled",
			TokenUsage: *totalTokens, CostUsd: *totalCost,
			Detail: fmt.Sprintf("steps=%d", len(decision.Steps)),
		})
	}
	_ = parent
	_ = taskState
}

func applyEffect(toolName string, params map[string]any, world map[string]*EvalItem, toolsByName map[string]EvalTool, effects *int, fail func(string)) {
	def, ok := toolsByName[toolName]
	if !ok {
		fail("effect tool definition missing: " + toolName)
		return
	}
	eff := def.Effect
	if eff.Kind == "" || strings.EqualFold(eff.Kind, "none") {
		return
	}
	switch eff.Kind {
	case "set_status":
		collection := eff.Collection
		if collection == "" {
			collection = "tickets"
		}
		param := eff.TargetParam
		if param == "" {
			param = "id"
		}
		raw, exists := params[param]
		if !exists || raw == nil {
			fail(fmt.Sprintf("effect target param %s missing for tool %s", param, toolName))
			return
		}
		id := fmt.Sprint(raw)
		key := collection + "/" + id
		item, found := world[key]
		if !found {
			fail("effect target not found: " + key)
			return
		}
		item.Status = eff.Value
		*effects = *effects + 1
	default:
		fail("unknown effect kind: " + eff.Kind)
	}
}
