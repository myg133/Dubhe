package orchestration

import (
	"context"
	"fmt"

	"agentos/core/audit"
	"agentos/core/config"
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
		CorrelationID:   TaskCorrelation(task),
		OriginTaskRef:   TaskOriginRef(task),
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
		CorrelationID:   TaskCorrelation(task),
		OriginTaskRef:   TaskOriginRef(task),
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
		CorrelationID:   TaskCorrelation(task),
		OriginTaskRef:   TaskOriginRef(task),
		Detail:          in.Reason,
	})
	return nil
}
