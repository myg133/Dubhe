package orchestration

import (
	"context"

	"agentos/core/audit"
)

func (a *Activities) SetWaitingInput(ctx context.Context, in WaitingInputActivityInput) error {
	task, err := a.State.UpdateTask(in.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		t.Status = TaskWaitingInput
		t.WaitingPrompt = in.Prompt
		return nil
	})
	if err != nil {
		return err
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeIntent, DeptID: task.DeptID, RequesterID: task.Requester, Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID: task.TaskID, RunID: task.RunID, TraceID: task.TraceID,
		CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
		Decision: "waiting_input", Detail: "prompt=" + in.Prompt,
	})
	return nil
}

func (a *Activities) RecordUserInput(ctx context.Context, in UserInputActivityInput) error {
	task, err := a.State.UpdateTask(in.TaskID, func(t *TaskState) error {
		t.UserInputs = append(t.UserInputs, in.Text)
		t.WaitingPrompt = ""
		return nil
	})
	if err != nil {
		return err
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeIntent, DeptID: task.DeptID, RequesterID: task.Requester, Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID: task.TaskID, RunID: task.RunID, TraceID: task.TraceID,
		CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
		Decision: "user_input", Detail: "actor=" + in.Actor + " input=" + in.Text,
	})
	return nil
}

type WaitingInputActivityInput struct {
	TaskID string `json:"task_id"`
	RunID  string `json:"run_id"`
	Prompt string `json:"prompt"`
}

type UserInputActivityInput struct {
	TaskID string `json:"task_id"`
	RunID  string `json:"run_id"`
	Text   string `json:"text"`
	Actor  string `json:"actor"`
}
