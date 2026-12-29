package orchestration

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"agentos/core/audit"
)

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
