package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type BudgetWaitInput struct {
	TaskID    string `json:"task_id"`
	RunID     string `json:"run_id"`
	Dimension string `json:"dimension"`
	Reason    string `json:"reason"`
}

func (a *Activities) EnterBudgetWait(ctx context.Context, in BudgetWaitInput) error {
	task, err := a.State.UpdateTask(in.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		t.Status = TaskWaitingBudget
		t.BudgetReason = in.Dimension + ": " + in.Reason
		t.BudgetStatus = "pending"
		t.BudgetPausedAtMs = a.nowMs()
		return nil
	})
	if err != nil {
		return err
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType:       audit.TypeAdmin,
		DeptID:          task.DeptID,
		RequesterID:     task.Requester,
		Principal:       &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID:          task.TaskID,
		RunID:           task.RunID,
		PolicyIDVersion: task.PolicyVersion,
		Decision:        "budget_paused",
		TraceID:         task.TraceID,
		Detail:          fmt.Sprintf("dimension=%s requester=%s owner_dept=%s reason=%s", in.Dimension, task.Requester, task.DeptID, in.Reason),
	})
	return nil
}

type BudgetExtendInput struct {
	TaskID   string              `json:"task_id"`
	RunID    string              `json:"run_id"`
	Extend   config.BudgetConfig `json:"extend"`
	Approver string              `json:"approver"`
	Comment  string              `json:"comment"`
}

func (a *Activities) ApplyBudgetExtension(ctx context.Context, in BudgetExtendInput) error {
	limits := config.EffectiveBudgetLimits(config.BudgetConfig{})
	if a.Cfg != nil {
		limits = config.EffectiveBudgetLimits(a.Cfg.Eval.BudgetLimits)
	}
	task, err := a.State.UpdateTask(in.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		next, berr := config.ValidateBudgetExtension(t.Budget, in.Extend, limits)
		if berr != nil {
			return berr
		}
		t.Budget = next
		t.BudgetStatus = "approved"
		t.BudgetExtensions++
		if t.Status == TaskWaitingBudget {
			t.Status = TaskRunning
		}
		return nil
	})
	if err != nil {
		return err
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType:       audit.TypeAdmin,
		DeptID:          task.DeptID,
		RequesterID:     in.Approver,
		Principal:       &audit.Principal{UserID: in.Approver, AgentID: "star-core"},
		TaskID:          task.TaskID,
		RunID:           task.RunID,
		PolicyIDVersion: task.PolicyVersion,
		Decision:        "budget_extended",
		TraceID:         task.TraceID,
		Detail: fmt.Sprintf("approver=%s extension_no=%d max_tool_calls=%d max_wall_time_ms=%d max_tokens=%d max_cost_usd=%.6f comment=%s",
			in.Approver, task.BudgetExtensions, task.Budget.MaxToolCalls, task.Budget.MaxWallTimeMs, task.Budget.MaxTokens, task.Budget.MaxCostUsd, in.Comment),
	})
	return nil
}

type SettleBudgetInput struct {
	TaskID  string `json:"task_id"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
}

func (a *Activities) SettleBudgetWait(ctx context.Context, in SettleBudgetInput) error {
	task, err := a.State.UpdateTask(in.TaskID, func(t *TaskState) error {
		t.BudgetStatus = in.Outcome
		t.BudgetReason = in.Reason
		return nil
	})
	if err != nil {
		return err
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType:       audit.TypeAdmin,
		DeptID:          task.DeptID,
		RequesterID:     task.Requester,
		Principal:       &audit.Principal{UserID: "star-core", AgentID: "star-core"},
		TaskID:          task.TaskID,
		RunID:           task.RunID,
		PolicyIDVersion: task.PolicyVersion,
		Decision:        "budget_" + in.Outcome,
		TraceID:         task.TraceID,
		Detail:          in.Reason,
	})
	return nil
}

type ResolveUnknownInput struct {
	TaskID     string `json:"task_id"`
	RunID      string `json:"run_id"`
	StepID     string `json:"step_id"`
	Resolution string `json:"resolution"`
	Actor      string `json:"actor"`
	Reason     string `json:"reason"`
}

func (a *Activities) ResolveUnknown(ctx context.Context, in ResolveUnknownInput) (*UnknownRecord, error) {
	if in.TaskID == "" || in.RunID == "" || in.StepID == "" {
		return nil, errors.New("task_id, run_id and step_id are required")
	}
	if in.Resolution != "executed" && in.Resolution != "not_executed" {
		return nil, fmt.Errorf("invalid resolution %q", in.Resolution)
	}
	rec, ok, err := a.State.GetUnknown(in.TaskID, in.RunID, in.StepID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("unknown record not found")
	}
	if rec.Status != "pending_manual_reconciliation" {
		if rec.Resolution == in.Resolution {
			return rec, nil
		}
		return nil, errors.New("unknown record already resolved with different resolution")
	}
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = "operator"
	}
	now := a.nowMs()
	decision := "resolved_" + in.Resolution
	if _, err := a.Audit.Append(audit.Record{
		EventType:      audit.TypeReconcile,
		RequesterID:    actor,
		Principal:      &audit.Principal{UserID: actor, AgentID: "manual_reconcile"},
		TaskID:         rec.TaskID,
		RunID:          rec.RunID,
		StepID:         rec.StepID,
		TouchpointID:   rec.TouchpointID,
		Decision:       decision,
		IdempotencyKey: rec.IdempotencyKey,
		ArgsDigest:     rec.ArgsDigest,
		TraceID:        rec.TraceID,
		Detail:         fmt.Sprintf("resolution=%s reason=%s", in.Resolution, in.Reason),
	}); err != nil {
		return nil, err
	}
	rec.Status = decision
	rec.Resolution = in.Resolution
	rec.ResolvedBy = actor
	rec.ResolvedAtMs = now
	if err := a.State.PutUnknown(rec); err != nil {
		return nil, err
	}
	_, _ = a.State.UpdateTask(rec.TaskID, func(t *TaskState) error {
		if st := t.FindStep(rec.StepID); st != nil {
			st.FinishedAtMs = now
			if in.Resolution == "executed" {
				st.Status = StepSucceeded
				st.Outcome = "succeeded"
				st.Reason = "manual_resolution_executed"
			} else {
				st.Status = StepFailed
				st.Outcome = "failed"
				st.Reason = "manual_resolution_not_executed"
			}
		}
		t.UnknownReconcile = false
		t.Reconciled = true
		t.Reason = "manual_reconciliation_resolved: " + in.Resolution
		t.FinishedAtMs = now
		return nil
	})
	if updated, ok, gerr := a.State.GetTask(rec.TaskID); gerr == nil && ok {
		a.recordTerminalMemory(updated)
	}
	return rec, nil
}

type CompensateTaskInput struct {
	TaskID     string `json:"task_id"`
	RunID      string `json:"run_id,omitempty"`
	Actor      string `json:"actor,omitempty"`
	Reason     string `json:"reason,omitempty"`
	ApprovalID string `json:"approval_id,omitempty"`
}

type CompensateTaskResult struct {
	TaskID        string                `json:"task_id"`
	Triggered     int                   `json:"triggered"`
	Skipped       int                   `json:"skipped"`
	Compensations []*CompensationRecord `json:"compensations"`
}

func findCompensation(t *TaskState, stepID string) *CompensationRecord {
	if t == nil {
		return nil
	}
	for _, c := range t.Compensations {
		if c != nil && c.StepID == stepID {
			return c
		}
	}
	return nil
}

func cloneCompensation(c *CompensationRecord) *CompensationRecord {
	if c == nil {
		return nil
	}
	cp := *c
	if c.Params != nil {
		cp.Params = append(json.RawMessage(nil), c.Params...)
	}
	return &cp
}

func upsertCompensation(t *TaskState, rec *CompensationRecord) {
	for i, c := range t.Compensations {
		if c != nil && c.StepID == rec.StepID {
			if rec.CompensationID == "" {
				rec.CompensationID = c.CompensationID
			}
			t.Compensations[i] = cloneCompensation(rec)
			return
		}
	}
	t.Compensations = append(t.Compensations, cloneCompensation(rec))
}

func (a *Activities) saveCompensation(taskID string, rec *CompensationRecord) error {
	_, err := a.State.UpdateTask(taskID, func(t *TaskState) error {
		upsertCompensation(t, rec)
		return nil
	})
	return err
}

func (a *Activities) CompensateTask(ctx context.Context, in CompensateTaskInput) (CompensateTaskResult, error) {
	out := CompensateTaskResult{TaskID: in.TaskID}
	task, ok, err := a.State.GetTask(in.TaskID)
	if err != nil {
		return out, err
	}
	if !ok {
		return out, errors.New("task not found")
	}
	if a.Cfg.Compensation.Disabled {
		out.Compensations = task.Compensations
		return out, nil
	}
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = "system:compensation"
	}
	for i := len(task.Steps) - 1; i >= 0; i-- {
		st := task.Steps[i]
		if st == nil || st.Status != StepSucceeded {
			continue
		}
		ownerTP, origTool, found := a.Reg.FindToolOn(st.TouchpointID, st.ToolName)
		if !found || origTool == nil {
			continue
		}
		if origTool.SideEffect != pb.ToolContract_REVERSIBLE_WRITE {
			continue
		}
		if origTool.Rollback == "" || strings.EqualFold(origTool.Rollback, "none") {
			continue
		}
		compToolName := origTool.CompensationTool
		if compToolName == "" {
			continue
		}
		_, compTool, compFound := a.Reg.FindToolOn(st.TouchpointID, compToolName)
		if !compFound || compTool == nil {
			continue
		}
		if ownerTP != st.TouchpointID {
			continue
		}
		existing := findCompensation(task, st.StepID)
		if existing != nil {
			switch existing.Status {
			case "succeeded", "dispatched", "pending":
				out.Skipped++
				continue
			case "awaiting_approval":
				if existing.ApprovalID == "" {
					out.Skipped++
					continue
				}
				ap, apOK, apErr := a.Gov.GetApproval(existing.ApprovalID)
				if apErr != nil || !apOK || ap.Status != governance.ApprovalApproved {
					out.Skipped++
					continue
				}
			}
		}
		compStepID := "comp-" + st.StepID
		params := st.Params
		if len(strings.TrimSpace(string(params))) == 0 {
			params = json.RawMessage(`{}`)
		}
		compPlan, planErr := a.Gov.PrepareCompensation(governance.StepInput{
			TaskID: task.TaskID, RunID: task.RunID, StepID: compStepID,
			TouchpointID: st.TouchpointID, ToolName: compToolName, Params: []byte(params),
			Requester: task.Requester, DeptID: task.DeptID, RequesterScope: task.RequesterScope,
			MaxSensitivity: task.MaxSensitivity, PolicyVersion: a.Cfg.Compensation.PolicyVersion,
			TraceID: task.TraceID, TriggerID: task.TriggerID,
		})
		if planErr != nil {
			out.Skipped++
			_, _ = a.Audit.Append(audit.Record{
				EventType: audit.TypeReconcile, DeptID: task.DeptID, RequesterID: actor,
				Principal: &audit.Principal{UserID: actor, AgentID: "compensation"},
				TaskID:    task.TaskID, RunID: task.RunID, StepID: st.StepID, TouchpointID: st.TouchpointID,
				Decision: "compensation_denied", TraceID: task.TraceID, Detail: compToolName + ": " + planErr.Error(),
			})
			continue
		}
		nowMs := a.nowMs()
		rec := &CompensationRecord{
			CompensationID:         "comp-" + uuid.NewString()[:12],
			TaskID:                 task.TaskID,
			RunID:                  task.RunID,
			StepID:                 st.StepID,
			CompensationStepID:     compStepID,
			ToolName:               st.ToolName,
			CompensationTool:       compToolName,
			TouchpointID:           st.TouchpointID,
			OriginalIdempotencyKey: st.IdempotencyKey,
			IdempotencyKey:         compPlan.IdempotencyKey,
			Params:                 append(json.RawMessage(nil), params...),
			RequestedBy:            actor,
			TraceID:                task.TraceID,
			RequestedAtMs:          nowMs,
		}
		if existing != nil && existing.CompensationID != "" {
			rec.CompensationID = existing.CompensationID
			rec.RequestedAtMs = existing.RequestedAtMs
		}
		required := governance.RequiredApprovals(compTool.SideEffect)
		var cred *pb.ApprovalCredential
		if a.Cfg.Compensation.RequireApproval && required > 0 {
			if existing != nil && existing.Status == "awaiting_approval" && existing.ApprovalID != "" {
				ap, apOK, apErr := a.Gov.GetApproval(existing.ApprovalID)
				if apErr != nil || !apOK {
					out.Skipped++
					continue
				}
				c, cErr := ap.CredentialPB()
				if cErr != nil {
					out.Skipped++
					continue
				}
				cred = c
				rec.ApprovalID = ap.ApprovalID
			} else {
				approvalRec, apErr := a.Gov.CreateApproval(task.TaskID, task.RunID, compStepID, st.TouchpointID, task.Requester, task.DeptID, a.Cfg.Compensation.PolicyVersion, task.TraceID, &governance.ApprovalRequirement{
					ToolName: compTool.Name, ArgsDigest: compPlan.ArgsDigest, IdempotencyKey: compPlan.IdempotencyKey,
					SideEffect: compTool.SideEffect.String(), RequiredApprovals: required,
					Risk: "compensation", Summary: "compensation for " + st.ToolName + " step " + st.StepID,
					Rollback: "none",
				})
				if apErr != nil {
					return out, apErr
				}
				rec.Status = "awaiting_approval"
				rec.ApprovalID = approvalRec.ApprovalID
				rec.Reason = "approval_required"
				if err := a.saveCompensation(task.TaskID, rec); err != nil {
					return out, err
				}
				_, _ = a.Audit.Append(audit.Record{
					EventType: audit.TypeReconcile, DeptID: task.DeptID, RequesterID: actor,
					Principal: &audit.Principal{UserID: actor, AgentID: "compensation"},
					TaskID:    task.TaskID, RunID: task.RunID, StepID: st.StepID, TouchpointID: st.TouchpointID,
					Decision: "compensation_awaiting_approval", IdempotencyKey: compPlan.IdempotencyKey,
					ApprovalTicketID: approvalRec.ApprovalID, TraceID: task.TraceID,
					Detail: "tool=" + compToolName,
				})
				out.Skipped++
				continue
			}
		} else if required > 0 {
			c, cErr := a.Gov.IssuePolicyCredential(compPlan, task.TaskID, task.RunID, compStepID, task.Requester)
			if cErr != nil {
				return out, cErr
			}
			cred = c
			rec.ApprovalID = c.ApprovalId
		}
		tok, tokErr := a.Gov.IssueRequesterToken(governance.TokenClaims{
			Subject: task.Requester, DeptID: task.DeptID, Scope: task.RequesterScope,
			MaxSensitivity: task.MaxSensitivity, TaskID: task.TaskID, RunID: task.RunID,
			TouchpointID: st.TouchpointID,
		})
		if tokErr != nil {
			return out, tokErr
		}
		action := "write"
		if compTool.SideEffect == pb.ToolContract_READ_ONLY {
			action = "read"
		}
		cmdID := "cmd-comp-" + uuid.NewString()[:12]
		cmd := &pb.Command{
			CommandId:      cmdID,
			IntentId:       "task:" + task.TaskID,
			TaskId:         task.TaskID,
			RunId:          task.RunID,
			StepId:         compStepID,
			Action:         action,
			Params:         []byte(params),
			IdempotencyKey: compPlan.IdempotencyKey,
			Requester:      tok,
			Approval:       cred,
			DeadlineMs:     nowMs + a.Cfg.Command.TimeoutMs,
			TraceId:        task.TraceID,
			ToolName:       compToolName,
			Reason:         in.Reason,
		}
		rec.Status = "dispatched"
		rec.Reason = in.Reason
		if err := a.saveCompensation(task.TaskID, rec); err != nil {
			return out, err
		}
		_, _ = a.Audit.Append(audit.Record{
			EventType: audit.TypeCommand, DeptID: task.DeptID, RequesterID: actor,
			Principal: &audit.Principal{UserID: actor, AgentID: "compensation"},
			ActChain:  []string{actor, "star-core"}, TaskID: task.TaskID, RunID: task.RunID, StepID: st.StepID,
			TouchpointID: st.TouchpointID, PolicyIDVersion: a.Cfg.Compensation.PolicyVersion,
			Decision: "compensation_dispatched", IdempotencyKey: compPlan.IdempotencyKey,
			ArgsDigest: compPlan.ArgsDigest, TraceID: task.TraceID,
			Detail: fmt.Sprintf("compensation_step=%s tool=%s command=%s", compStepID, compToolName, cmdID),
		})
		waitCtx, cancel := context.WithTimeout(ctx, time.Duration(a.Cfg.Command.TimeoutMs)*time.Millisecond)
		receipt, sendErr := a.GW.SendCommandAndWaitReceipt(waitCtx, cmd)
		cancel()
		if sendErr != nil {
			rec = a.reconcileCompensation(ctx, task, st, rec, compPlan, tok)
			if err := a.saveCompensation(task.TaskID, rec); err != nil {
				return out, err
			}
			out.Triggered++
			continue
		}
		pub, pubErr := a.Reg.PublicKey(st.TouchpointID)
		if pubErr != nil {
			return out, pubErr
		}
		if err := sign.VerifyReceipt(pub, receipt); err != nil {
			rec.Status = "failed"
			rec.Reason = "receipt_invalid_signature: " + err.Error()
			rec.FinishedAtMs = a.nowMs()
			_ = a.saveCompensation(task.TaskID, rec)
			out.Triggered++
			continue
		}
		if (receipt.Kind != "" && receipt.Kind != "command") || receipt.TouchpointId != st.TouchpointID ||
			receipt.TaskId != task.TaskID || receipt.RunId != task.RunID || receipt.StepId != compStepID ||
			receipt.IdempotencyKey != compPlan.IdempotencyKey || receipt.ArgsDigest != compPlan.ArgsDigest {
			rec.Status = "failed"
			rec.Reason = "receipt_binding_mismatch"
			rec.FinishedAtMs = a.nowMs()
			_ = a.saveCompensation(task.TaskID, rec)
			out.Triggered++
			continue
		}
		rec.ReceiptID = receipt.ReceiptId
		rec.ResultDigest = receipt.ResultDigest
		rec.Outcome = receipt.Outcome
		rec.FinishedAtMs = a.nowMs()
		if receipt.Outcome == "succeeded" {
			rec.Status = "succeeded"
			rec.Reason = "compensated"
		} else {
			rec.Status = "failed"
			rec.Reason = "compensation_failed: " + receipt.Reason
		}
		_ = a.saveCompensation(task.TaskID, rec)
		_, _ = a.Audit.Append(audit.Record{
			EventType: audit.TypeReceipt, DeptID: task.DeptID, RequesterID: actor,
			Principal: &audit.Principal{UserID: actor, AgentID: "compensation"},
			TaskID:    task.TaskID, RunID: task.RunID, StepID: st.StepID, TouchpointID: st.TouchpointID,
			PolicyIDVersion: receipt.PolicyVersion, Decision: receipt.Decision,
			IdempotencyKey: compPlan.IdempotencyKey, ArgsDigest: receipt.ArgsDigest,
			ResultDigest: receipt.ResultDigest, ReceiptID: receipt.ReceiptId, TraceID: task.TraceID,
			Detail: fmt.Sprintf("compensation=true outcome=%s reason=%s", receipt.Outcome, receipt.Reason),
		})
		if receipt.Outcome == "succeeded" {
			_, _ = a.Audit.Append(audit.Record{
				EventType: audit.TypeReconcile, DeptID: task.DeptID, RequesterID: actor,
				Principal: &audit.Principal{UserID: actor, AgentID: "compensation"},
				TaskID:    task.TaskID, RunID: task.RunID, StepID: st.StepID, TouchpointID: st.TouchpointID,
				PolicyIDVersion: task.PolicyVersion, Decision: "compensation_matched",
				IdempotencyKey: compPlan.IdempotencyKey, ArgsDigest: compPlan.ArgsDigest,
				ResultDigest: receipt.ResultDigest, ReceiptID: receipt.ReceiptId, TraceID: task.TraceID,
				Detail: "reverse tool receipt signed and binding verified",
			})
		}
		out.Triggered++
	}
	final, ok, err := a.State.GetTask(in.TaskID)
	if err == nil && ok {
		out.Compensations = final.Compensations
	}
	return out, nil
}

func (a *Activities) reconcileCompensation(ctx context.Context, task *TaskState, st *StepState, rec *CompensationRecord, plan *governance.StepPlan, tok *pb.RequesterToken) *CompensationRecord {
	deadline := a.nowMs() + 2000
	for {
		params, _ := json.Marshal(map[string]any{"idempotency_key": plan.IdempotencyKey})
		nowMs := a.nowMs()
		cmd := &pb.Command{
			CommandId:  "cmd-crec-" + uuid.NewString()[:12],
			IntentId:   "task:" + task.TaskID,
			TaskId:     task.TaskID,
			RunId:      task.RunID,
			StepId:     rec.CompensationStepID,
			Action:     "reconcile",
			Params:     params,
			Requester:  tok,
			DeadlineMs: nowMs + a.Cfg.Command.TimeoutMs,
			TraceId:    task.TraceID,
			ToolName:   rec.CompensationTool,
		}
		waitCtx, cancel := context.WithTimeout(ctx, time.Duration(a.Cfg.Command.TimeoutMs)*time.Millisecond)
		receipt, err := a.GW.SendCommandAndWaitReceipt(waitCtx, cmd)
		cancel()
		if err != nil {
			if a.nowMs() < deadline {
				continue
			}
			rec.Status = "unknown"
			rec.Reason = "compensation_reconcile_failed: " + err.Error()
			rec.FinishedAtMs = a.nowMs()
			return rec
		}
		pub, pubErr := a.Reg.PublicKey(st.TouchpointID)
		if pubErr != nil {
			rec.Status = "unknown"
			rec.Reason = pubErr.Error()
			return rec
		}
		if err := sign.VerifyReceipt(pub, receipt); err != nil {
			rec.Status = "unknown"
			rec.Reason = "compensation_reconcile_receipt_invalid: " + err.Error()
			return rec
		}
		if receipt.Kind != "reconcile" || receipt.TouchpointId != st.TouchpointID ||
			receipt.TaskId != task.TaskID || receipt.RunId != task.RunID || receipt.StepId != rec.CompensationStepID ||
			receipt.IdempotencyKey != plan.IdempotencyKey {
			rec.Status = "unknown"
			rec.Reason = "compensation_reconcile_binding_mismatch"
			return rec
		}
		if receipt.ReconcileStatus == "in_progress" || receipt.ReconcileStatus == "unknown" {
			if a.nowMs() >= deadline {
				rec.Status = "unknown"
				rec.Reason = "compensation_reconcile_in_progress_timeout"
				rec.FinishedAtMs = a.nowMs()
				return rec
			}
			continue
		}
		switch receipt.ReconcileStatus {
		case "executed":
			rec.ReceiptID = receipt.ReceiptId
			rec.ResultDigest = receipt.ResultDigest
			rec.Outcome = receipt.Outcome
			if receipt.Outcome == "succeeded" {
				rec.Status = "succeeded"
				rec.Reason = "compensated_via_reconcile"
			} else {
				rec.Status = "failed"
				rec.Reason = "compensation_failed: " + receipt.Reason
			}
		default:
			rec.Status = "failed"
			rec.Reason = "compensation_not_executed"
		}
		rec.FinishedAtMs = a.nowMs()
		_, _ = a.Audit.Append(audit.Record{
			EventType: audit.TypeReconcile, DeptID: task.DeptID, RequesterID: rec.RequestedBy,
			Principal: &audit.Principal{UserID: rec.RequestedBy, AgentID: "compensation"},
			TaskID:    task.TaskID, RunID: task.RunID, StepID: st.StepID, TouchpointID: st.TouchpointID,
			PolicyIDVersion: task.PolicyVersion, Decision: "compensation_" + rec.Status,
			IdempotencyKey: plan.IdempotencyKey, ArgsDigest: plan.ArgsDigest,
			ReceiptID: rec.ReceiptID, TraceID: task.TraceID, Detail: rec.Reason,
		})
		return rec
	}
}
