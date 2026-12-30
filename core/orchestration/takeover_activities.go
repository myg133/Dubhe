package orchestration

import (
	"context"
	"fmt"

	"agentos/core/audit"
)

func (a *Activities) CheckTakeover(ctx context.Context, in TakeoverCheckInput) (TakeoverCheckResult, error) {
	var out TakeoverCheckResult
	task, ok, err := a.State.GetTask(in.TaskID)
	if err != nil {
		return out, err
	}
	if !ok {
		return out, fmt.Errorf("task %s not found", in.TaskID)
	}
	if task.TakenOver {
		out.Active = true
		out.Reason = "task_takeover: " + task.TaskID
		return out, nil
	}
	if blocked, why := a.Gov.TakeoverBlocking(task.SourceTouchpoint, task.TaskID); blocked {
		out.Active = true
		out.Reason = why
		return out, nil
	}
	for _, st := range task.Steps {
		if st.TouchpointID == "" {
			continue
		}
		if blocked, why := a.Gov.TakeoverBlocking(st.TouchpointID, task.TaskID); blocked {
			out.Active = true
			out.Reason = why
			return out, nil
		}
	}
	return out, nil
}

func (a *Activities) EnterTakeoverPause(ctx context.Context, in TakeoverPauseInput) error {
	task, err := a.State.UpdateTask(in.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		t.TakeoverPaused = true
		return nil
	})
	if err != nil {
		return err
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeTakeover, DeptID: task.DeptID, RequesterID: task.Requester, Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID: task.TaskID, RunID: task.RunID, TraceID: task.TraceID,
		CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
		Decision: "workflow_paused", Detail: "manual takeover: automatic execution paused; information, suggestions and operation sheet only",
	})
	return nil
}

func (a *Activities) ExitTakeoverPause(ctx context.Context, in TakeoverPauseInput) error {
	task, err := a.State.UpdateTask(in.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		t.TakeoverPaused = false
		return nil
	})
	if err != nil {
		return err
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeTakeover, DeptID: task.DeptID, RequesterID: task.Requester, Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID: task.TaskID, RunID: task.RunID, TraceID: task.TraceID,
		CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
		Decision: "workflow_resumed", Detail: "takeover released: automatic execution resumed",
	})
	return nil
}

type TakeoverPauseInput struct {
	TaskID string `json:"task_id"`
	RunID  string `json:"run_id"`
	Actor  string `json:"actor,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type TakeoverCheckInput struct {
	TaskID string `json:"task_id"`
}

type TakeoverCheckResult struct {
	Active bool   `json:"active"`
	Reason string `json:"reason,omitempty"`
}
