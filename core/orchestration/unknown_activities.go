package orchestration

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"agentos/core/audit"
	"agentos/shared/obs"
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
	if err := a.appendUnknownResolvedAudit(rec, decision, actor, in); err != nil {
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

func (a *Activities) appendUnknownResolvedAudit(rec *UnknownRecord, decision, actor string, in ResolveUnknownInput) error {
	var task *TaskState
	if t, ok, err := a.State.GetTask(rec.TaskID); err == nil && ok {
		task = t
	}
	_, err := a.Audit.Append(audit.Record{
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
		CorrelationID:  TaskCorrelation(task),
		OriginTaskRef:  TaskOriginRef(task),
		Detail:         fmt.Sprintf("resolution=%s reason=%s", in.Resolution, in.Reason),
	})
	return err
}

type MarkUnknownInput struct {
	TaskID string `json:"task_id"`
	RunID  string `json:"run_id"`
	StepID string `json:"step_id"`
	Reason string `json:"reason"`
}

func (a *Activities) MarkUnknown(ctx context.Context, in MarkUnknownInput) error {
	var rec *UnknownRecord
	var task *TaskState
	var err error
	var changed bool
	task, err = a.State.UpdateTask(in.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		changed = true
		st := t.FindStep(in.StepID)
		if st != nil {
			st.Status = StepUnknown
			st.Outcome = "unknown"
			st.Reason = in.Reason
		}
		t.Status = TaskFailed
		t.Reason = "manual_reconciliation_required"
		t.UnknownReconcile = true
		t.FinishedAtMs = a.nowMs()
		rec = &UnknownRecord{
			TaskID: in.TaskID, RunID: t.RunID, StepID: in.StepID,
			ToolName: "", TouchpointID: "", IdempotencyKey: "", ArgsDigest: "",
			Reason: in.Reason, TraceID: t.TraceID, CreatedAtMs: a.nowMs(),
			Status: "pending_manual_reconciliation",
		}
		if st != nil {
			rec.ToolName = st.ToolName
			rec.TouchpointID = st.TouchpointID
			rec.IdempotencyKey = st.IdempotencyKey
			rec.ArgsDigest = st.ArgsDigest
		}
		return nil
	})
	if err != nil {
		return err
	}
	if rec != nil {
		if err := a.State.PutUnknown(rec); err != nil {
			return err
		}
	}
	recorder := obs.Default()
	if changed {
		recorder.Counter("agentos.unknown.created", nil, 1)
		recorder.Counter("agentos.tasks.terminal", map[string]string{"status": TaskFailed}, 1)
		if task != nil && task.CreatedAtMs > 0 {
			if nowMs := a.nowMs(); nowMs >= task.CreatedAtMs {
				recorder.Observe("agentos.task.duration_ms", map[string]string{"status": TaskFailed}, float64(nowMs-task.CreatedAtMs))
			}
		}
	}
	recorder.Log("warn", "core.orchestration", "unknown_manual_queue", map[string]any{
		"trace_id": task.TraceID, "task_id": task.TaskID, "step_id": in.StepID,
	})
	_, _ = a.Audit.Append(audit.Record{
		EventType:       audit.TypeReconcile,
		DeptID:          task.DeptID,
		RequesterID:     task.Requester,
		Principal:       &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID:          task.TaskID,
		RunID:           task.RunID,
		StepID:          in.StepID,
		PolicyIDVersion: task.PolicyVersion,
		ModelProfile:    task.ModelProfile,
		TraceID:         task.TraceID,
		CorrelationID:   TaskCorrelation(task),
		OriginTaskRef:   TaskOriginRef(task),
		Decision:        "unknown_manual_queue",
		TokenUsage:      task.TokenUsage,
		CostUsd:         task.CostUsd,
		Detail:          in.Reason,
	})
	a.recordTerminalMemory(task)
	return nil
}
