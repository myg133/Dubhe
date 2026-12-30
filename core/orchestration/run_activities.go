package orchestration

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/governance"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (a *Activities) BeginNewRun(ctx context.Context, in NewRunInput) (NewRunResult, error) {
	var out NewRunResult
	var oldRunID string
	task, err := a.State.UpdateTask(in.TaskID, func(t *TaskState) error {
		if len(t.Runs) > 8 {
			return fmt.Errorf("too many runs for task %s", t.TaskID)
		}
		newRunID := fmt.Sprintf("run-%d", len(t.Runs)+2)
		var closedTokens int64
		var closedCost float64
		for _, r := range t.Runs {
			if r == nil {
				continue
			}
			closedTokens += r.TokenUsage
			closedCost += r.CostUsd
		}
		activeTokens := t.TokenUsage - closedTokens
		if activeTokens < 0 {
			activeTokens = 0
		}
		activeCost := t.CostUsd - closedCost
		if activeCost < 0 {
			activeCost = 0
		}
		old := &TaskRunState{
			RunID: t.RunID, Status: "replanned", Reason: in.Reason,
			SkillRef: t.SkillRef, ModelProfile: t.ModelProfile, ModelSummary: t.ModelSummary,
			Steps: cloneSteps(t.Steps), ApprovalIDs: append([]string(nil), t.ApprovalIDs...),
			ReceiptIDs: append([]string(nil), t.ReceiptIDs...),
			TokenUsage: activeTokens, CostUsd: activeCost,
			CreatedAtMs: t.CreatedAtMs, FinishedAtMs: a.nowMs(),
		}
		if t.Manifest != nil {
			old.ManifestID = t.Manifest.ManifestID
		}
		oldRunID = t.RunID
		t.Runs = append(t.Runs, old)
		t.RunID = newRunID
		t.Status = TaskPlanning
		t.Steps = []*StepState{}
		t.Manifest = nil
		t.SkillRef = ""
		t.ModelProfile = ""
		t.ModelSummary = ""
		t.ApprovalIDs = []string{}
		t.ReceiptIDs = []string{}
		t.Reconciled = false
		t.FinishedAtMs = 0
		t.WaitingPrompt = ""
		out.RunID = newRunID
		return nil
	})
	if err != nil {
		return out, err
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeIntent, DeptID: task.DeptID, RequesterID: task.Requester, Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID: task.TaskID, RunID: out.RunID, TraceID: task.TraceID,
		CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
		Decision: "run_started", Detail: fmt.Sprintf("old_run=%s new_run=%s reason=%s", oldRunID, out.RunID, in.Reason),
	})
	return out, nil
}

func (a *Activities) CancelExecution(ctx context.Context, in CancelInput) (CancelResult, error) {
	var out CancelResult
	task, ok, err := a.State.GetTask(in.TaskID)
	if err != nil {
		return out, err
	}
	if !ok {
		return out, fmt.Errorf("task %s not found", in.TaskID)
	}
	if task.IsTerminal() {
		return out, nil
	}
	reason := in.Reason
	if reason == "" {
		reason = "cancel_requested"
	}
	actor := in.Actor
	if actor == "" {
		actor = "operator"
	}
	task, err = a.State.UpdateTask(in.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		t.Status = TaskCanceling
		t.Reason = "cancel_requested: " + reason
		return nil
	})
	if err != nil {
		return out, err
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeAdmin, DeptID: task.DeptID, RequesterID: actor, Principal: &audit.Principal{UserID: actor, AgentID: "star-core"},
		TaskID: task.TaskID, RunID: task.RunID, TraceID: task.TraceID,
		CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
		Decision: "task_canceling", Detail: "reason=" + reason,
	})
	canceledApprovals, _ := a.Gov.CancelOpenApprovalsForTask(task.TaskID, "task cancel: "+reason)
	if canceledApprovals > 0 {
		_, _ = a.Audit.Append(audit.Record{
			EventType: audit.TypeAdmin, DeptID: task.DeptID, RequesterID: actor, Principal: &audit.Principal{UserID: actor, AgentID: "star-core"},
			TaskID: task.TaskID, RunID: task.RunID, TraceID: task.TraceID,
			CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
			Decision: "approvals_canceled", Detail: fmt.Sprintf("count=%d", canceledApprovals),
		})
	}
	var targetStep *StepState
	if in.StepID != "" {
		targetStep = task.FindStep(in.StepID)
	}
	if targetStep == nil {
		for _, st := range task.Steps {
			if st.TouchpointID != "" && (st.IdempotencyKey != "" || st.Status == StepDispatched || st.Status == StepAcked || st.Status == StepReconciling || st.Status == StepWaitingApproval) {
				targetStep = st
				break
			}
		}
	}
	tpID := ""
	stepID := ""
	idemKey := ""
	if targetStep != nil {
		tpID = targetStep.TouchpointID
		stepID = targetStep.StepID
		idemKey = targetStep.IdempotencyKey
	}
	if tpID == "" && task.SkillRef != "" {
		if idx := strings.Index(task.SkillRef, "/"); idx > 0 {
			tpID = task.SkillRef[:idx]
		}
	}
	if tpID == "" {
		tpID = task.SourceTouchpoint
	}
	if tpID == "" {
		out.RemoteError = "no_touchpoint_target"
		return out, nil
	}
	tok, err := a.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: task.Requester, DeptID: task.DeptID, Scope: task.RequesterScope,
		MaxSensitivity: task.MaxSensitivity, TaskID: task.TaskID, RunID: task.RunID, TouchpointID: tpID,
	})
	if err != nil {
		out.RemoteError = err.Error()
		return out, nil
	}
	params, _ := json.Marshal(map[string]any{
		"target_task_id":         task.TaskID,
		"target_run_id":          task.RunID,
		"target_step_id":         stepID,
		"target_idempotency_key": idemKey,
		"reason":                 reason,
	})
	nowMs := a.nowMs()
	cmd := &pb.Command{
		CommandId:  "cmd-cancel-" + uuid.NewString()[:12],
		IntentId:   "task:" + task.TaskID,
		TaskId:     task.TaskID,
		RunId:      task.RunID,
		StepId:     stepID,
		Action:     "cancel",
		Params:     params,
		Requester:  tok,
		DeadlineMs: nowMs + a.Cfg.Command.TimeoutMs,
		TraceId:    task.TraceID,
		ToolName: func() string {
			if targetStep != nil {
				return targetStep.ToolName
			}
			return ""
		}(),
		Reason: reason,
	}
	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(a.Cfg.Command.TimeoutMs)*time.Millisecond)
	defer cancel()
	receipt, err := a.GW.SendCommandAndWaitReceipt(waitCtx, cmd)
	if err != nil {
		out.RemoteError = err.Error()
		_, _ = a.Audit.Append(audit.Record{
			EventType: audit.TypeAdmin, Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"}, TaskID: task.TaskID, RunID: task.RunID, StepID: stepID,
			TouchpointID: tpID, TraceID: task.TraceID, Decision: "cancel_remote_failed", Detail: err.Error(),
			CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
		})
		return out, nil
	}
	pub, err := a.Reg.PublicKey(tpID)
	if err != nil {
		out.RemoteError = err.Error()
		return out, nil
	}
	if err := sign.VerifyReceipt(pub, receipt); err != nil {
		out.RemoteError = "cancel_receipt_invalid_signature: " + err.Error()
		return out, nil
	}
	if receipt.Kind != "cancel" || receipt.Decision != "allowed" || receipt.Outcome != "succeeded" ||
		receipt.TaskId != task.TaskID || receipt.RunId != task.RunID || receipt.TouchpointId != tpID {
		out.RemoteError = "cancel_receipt_invalid_binding"
		_, _ = a.Audit.Append(audit.Record{
			EventType: audit.TypeAdmin, Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"}, TaskID: task.TaskID, RunID: task.RunID, StepID: stepID,
			TouchpointID: tpID, ReceiptID: receipt.ReceiptId, TraceID: task.TraceID,
			CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
			Decision: "cancel_remote_invalid", Detail: fmt.Sprintf("kind=%s decision=%s outcome=%s reason=%s", receipt.Kind, receipt.Decision, receipt.Outcome, receipt.Reason),
		})
		return out, nil
	}
	out.ReceiptID = receipt.ReceiptId
	out.RemoteReason = receipt.Reason
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeAdmin, Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"}, TaskID: task.TaskID, RunID: task.RunID, StepID: stepID,
		TouchpointID: tpID, ReceiptID: receipt.ReceiptId, TraceID: task.TraceID,
		CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
		Decision: "cancel_receipt_delivered", Detail: "reason=" + receipt.Reason,
	})
	return out, nil
}

type CancelResult struct {
	ReceiptID    string `json:"receipt_id,omitempty"`
	RemoteReason string `json:"remote_reason,omitempty"`
	RemoteError  string `json:"remote_error,omitempty"`
}

type NewRunInput struct {
	TaskID   string `json:"task_id"`
	OldRunID string `json:"old_run_id"`
	Reason   string `json:"reason"`
}

type NewRunResult struct {
	RunID string `json:"run_id"`
}

type CancelInput struct {
	TaskID string `json:"task_id"`
	RunID  string `json:"run_id"`
	StepID string `json:"step_id,omitempty"`
	Actor  string `json:"actor,omitempty"`
	Reason string `json:"reason,omitempty"`
}
