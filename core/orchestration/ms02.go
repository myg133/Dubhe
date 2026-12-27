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

func HandlePepApprovalRequest(state *StateStore, gov *governance.Governance, tpID string, req *pb.ApprovalRequest) {
	if req == nil || req.TaskId == "" {
		return
	}
	task, ok, err := state.GetTask(req.TaskId)
	if err != nil || !ok {
		return
	}
	rec, err := gov.CreateApprovalFromPEP(tpID, req, task.Requester, task.DeptID, task.PolicyVersion, task.TraceID)
	if err != nil {
		return
	}
	_, _ = state.UpdateTask(task.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		t.Status = TaskWaitingApproval
		t.ApprovalIDs = appendUnique(t.ApprovalIDs, rec.ApprovalID)
		if st := t.FindStep(rec.StepID); st != nil {
			st.Status = StepWaitingApproval
			st.ApprovalID = rec.ApprovalID
			st.ArgsDigest = rec.ArgsDigest
			st.IdempotencyKey = rec.IdempotencyKey
			st.TouchpointID = tpID
		}
		if t.Manifest != nil {
			t.Manifest.ApprovalTickets = appendUnique(t.Manifest.ApprovalTickets, rec.ApprovalID)
		}
		return nil
	})
}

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
		Decision: "workflow_resumed", Detail: "takeover released: automatic execution resumed",
	})
	return nil
}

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
		Decision: "user_input", Detail: "actor=" + in.Actor + " input=" + in.Text,
	})
	return nil
}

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
		Decision: "run_started", Detail: fmt.Sprintf("old_run=%s new_run=%s reason=%s", oldRunID, out.RunID, in.Reason),
	})
	return out, nil
}

func (a *Activities) ResolveApprovalTouchpoint(ctx context.Context, in DeliverApprovalInput) (string, error) {
	if in.TouchpointID != "" {
		return in.TouchpointID, nil
	}
	if in.StepID != "" {
		if task, ok, err := a.State.GetTask(in.TaskID); err == nil && ok {
			if st := task.FindStep(in.StepID); st != nil && st.TouchpointID != "" {
				return st.TouchpointID, nil
			}
		}
	}
	if rec, ok, err := a.Gov.GetApproval(in.ApprovalID); err == nil && ok && rec.TouchpointID != "" {
		return rec.TouchpointID, nil
	}
	return "", nil
}

func (a *Activities) DeliverApprovalDecision(ctx context.Context, in DeliverApprovalInput) error {
	dg, ok := a.GW.(interface {
		DeliverApprovalDecision(ctx context.Context, tpID string, dec *pb.ApprovalDecision) error
	})
	if !ok {
		return nil
	}
	tpID := in.TouchpointID
	if tpID == "" {
		resolved, _ := a.ResolveApprovalTouchpoint(ctx, in)
		tpID = resolved
	}
	if tpID == "" {
		return nil
	}
	dec := &pb.ApprovalDecision{
		ApprovalId:  in.ApprovalID,
		Decision:    in.Decision,
		Approvers:   append([]string(nil), in.Approvers...),
		ArgsDigest:  in.ArgsDigest,
		DecidedAtMs: in.DecidedAtMs,
		TraceId:     in.TraceID,
	}
	if dec.DecidedAtMs == 0 {
		dec.DecidedAtMs = a.nowMs()
	}
	if len(in.CredentialJSON) > 0 {
		cred := &pb.ApprovalCredential{}
		if err := storeUnmarshal(in.CredentialJSON, cred); err == nil {
			dec.Approval = cred
		}
	}
	if err := dg.DeliverApprovalDecision(ctx, tpID, dec); err != nil {
		return err
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeApproval, Principal: &audit.Principal{AgentID: "star-core"}, TaskID: in.TaskID, RunID: in.RunID, StepID: in.StepID,
		TouchpointID: tpID, ApprovalTicketID: in.ApprovalID, Decision: "decision_delivered",
		ArgsDigest: in.ArgsDigest, TraceID: in.TraceID, Detail: "decision=" + in.Decision,
	})
	return nil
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
		Decision: "task_canceling", Detail: "reason=" + reason,
	})
	canceledApprovals, _ := a.Gov.CancelOpenApprovalsForTask(task.TaskID, "task cancel: "+reason)
	if canceledApprovals > 0 {
		_, _ = a.Audit.Append(audit.Record{
			EventType: audit.TypeAdmin, DeptID: task.DeptID, RequesterID: actor, Principal: &audit.Principal{UserID: actor, AgentID: "star-core"},
			TaskID: task.TaskID, RunID: task.RunID, TraceID: task.TraceID,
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
			Decision: "cancel_remote_invalid", Detail: fmt.Sprintf("kind=%s decision=%s outcome=%s reason=%s", receipt.Kind, receipt.Decision, receipt.Outcome, receipt.Reason),
		})
		return out, nil
	}
	out.ReceiptID = receipt.ReceiptId
	out.RemoteReason = receipt.Reason
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeAdmin, Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"}, TaskID: task.TaskID, RunID: task.RunID, StepID: stepID,
		TouchpointID: tpID, ReceiptID: receipt.ReceiptId, TraceID: task.TraceID,
		Decision: "cancel_receipt_delivered", Detail: "reason=" + receipt.Reason,
	})
	return out, nil
}
