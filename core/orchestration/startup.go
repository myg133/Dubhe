package orchestration

import (
	"context"
	"log"
	"time"

	"agentos/core/audit"
)

type UnclosedStep struct {
	TaskID string
	RunID  string
	StepID string
}

func FindUnclosedSteps(state *StateStore) ([]UnclosedStep, error) {
	tasks, err := state.ListTasks()
	if err != nil {
		return nil, err
	}
	var out []UnclosedStep
	for _, t := range tasks {
		if t.IsTerminal() {
			continue
		}
		for _, st := range t.Steps {
			switch st.Status {
			case StepDispatched, StepAcked, StepReconciling:
				out = append(out, UnclosedStep{TaskID: t.TaskID, RunID: t.RunID, StepID: st.StepID})
			}
		}
	}
	return out, nil
}

func (a *Activities) ReconcileStartupStep(ctx context.Context, u UnclosedStep) (string, error) {
	task, step, err := a.loadTaskStep(u.TaskID, u.StepID)
	if err != nil {
		return "", err
	}
	if step.Status != StepDispatched && step.Status != StepAcked && step.Status != StepReconciling {
		return "already_resolved", nil
	}
	res, err := a.ReconcileStep(ctx, ReconcileInput{TaskID: u.TaskID, RunID: task.RunID, StepID: u.StepID})
	if err != nil {
		return "", err
	}
	status := "not_executed"
	if res.Executed {
		status = "executed"
		task, ok, err := a.State.GetTask(u.TaskID)
		if err != nil || !ok {
			return "", err
		}
		allDone := true
		for _, st := range task.Steps {
			if st.Status != StepSucceeded {
				allDone = false
				break
			}
		}
		if allDone && !task.IsTerminal() {
			if err := a.FinalizeTask(ctx, FinalizeInput{TaskID: u.TaskID}); err != nil {
				return "", err
			}
		}
	} else {
		reason := res.Reason
		if reason == "" {
			reason = "not_executed"
		}
		_ = a.FailTask(ctx, FailTaskInput{TaskID: u.TaskID, RunID: task.RunID, Status: TaskFailed, Reason: "reconcile: " + reason})
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeReconcile, DeptID: task.DeptID, RequesterID: task.Requester, Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID: task.TaskID, RunID: task.RunID, StepID: u.StepID, TouchpointID: step.TouchpointID,
		Decision: "startup_reconcile", IdempotencyKey: step.IdempotencyKey, TraceID: task.TraceID,
		CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
		Detail: "result=" + status,
	})
	return status, nil
}

func (a *Activities) MarkStartupUnknown(ctx context.Context, u UnclosedStep, reason string) error {
	task, _, err := a.loadTaskStep(u.TaskID, u.StepID)
	if err != nil {
		return err
	}
	return a.MarkUnknown(ctx, MarkUnknownInput{TaskID: u.TaskID, RunID: task.RunID, StepID: u.StepID, Reason: reason})
}

func (a *Activities) RunStartupReconcile(ctx context.Context, steps []UnclosedStep) error {
	if len(steps) == 0 {
		return nil
	}
	pending := append([]UnclosedStep(nil), steps...)
	deadline := a.now().Add(15 * time.Second)
	for len(pending) > 0 {
		if ctx.Err() != nil {
			return nil
		}
		var next []UnclosedStep
		for _, u := range pending {
			status, err := a.ReconcileStartupStep(ctx, u)
			if err == nil {
				log.Printf("[startup-reconcile] task=%s step=%s result=%s", u.TaskID, u.StepID, status)
				continue
			}
			if a.now().After(deadline) {
				_ = a.MarkStartupUnknown(ctx, u, "startup_reconcile_failed: "+err.Error())
				log.Printf("[startup-reconcile] task=%s step=%s unknown: %v", u.TaskID, u.StepID, err)
				continue
			}
			next = append(next, u)
		}
		pending = next
		if len(pending) == 0 {
			return nil
		}
		stepCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		<-stepCtx.Done()
		cancel()
	}
	return nil
}
