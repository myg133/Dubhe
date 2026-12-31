package orchestration

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"

	"agentos/core/audit"
	"agentos/core/governance"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type StepExecuteInput struct {
	TaskID       string `json:"task_id"`
	RunID        string `json:"run_id"`
	StepID       string `json:"step_id"`
	ApprovalJSON []byte `json:"approval_json,omitempty"`
	ApprovalID   string `json:"approval_id,omitempty"`
}

type stepRunMetrics struct {
	start      time.Time
	tool       string
	touchpoint string
	span       *obs.SpanHandle
	out        *StepExecResult
	retErr     *error
}

func (m *stepRunMetrics) finish() {
	outcome := m.out.Outcome
	if outcome == "" {
		outcome = "error"
	}
	labels := map[string]string{"tool": m.tool, "touchpoint": m.touchpoint, "outcome": outcome}
	rec := obs.Default()
	rec.Counter("agentos.steps.outcome", labels, 1)
	rec.Observe("agentos.step.duration_ms", map[string]string{"tool": m.tool, "outcome": outcome}, float64(time.Since(m.start).Microseconds())/1000.0)
	if outcome != "succeeded" && outcome != "needs_approval" && outcome != "takeover" {
		class := toolFailureClass(outcome, m.out.Decision, m.out.Reason, *m.retErr)
		rec.Counter("agentos.tool.failures", map[string]string{"touchpoint": m.touchpoint, "tool": m.tool, "reason_class": class}, 1)
	}
	if m.span != nil {
		m.span.SetAttr("outcome", outcome)
		status := "ok"
		if outcome != "succeeded" {
			status = "error"
		}
		m.span.End(status)
	}
}

func (a *Activities) ExecuteStep(ctx context.Context, in StepExecuteInput) (out StepExecResult, retErr error) {
	metrics := &stepRunMetrics{start: time.Now(), tool: "unknown", touchpoint: "unknown", out: &out, retErr: &retErr}
	defer metrics.finish()
	task, step, err := a.loadTaskStep(in.TaskID, in.StepID)
	if err != nil {
		return out, err
	}
	if step.ToolName != "" {
		metrics.tool = step.ToolName
	}
	if step.TouchpointID != "" {
		metrics.touchpoint = step.TouchpointID
	}
	stepCtx, stepSpanHandle := obs.StartSpan(obs.ContextWithTraceID(ctx, task.TraceID), "core.step.execute", "core.orchestration", map[string]string{
		"task_id": task.TaskID, "step_id": step.StepID, "tool_name": metrics.tool,
	})
	metrics.span = stepSpanHandle
	ctx = stepCtx
	if step.Status == StepSucceeded {
		return StepExecResult{
			Outcome: "succeeded", Decision: step.Decision, Reason: step.Reason,
			ReceiptID: step.ReceiptID, IdempotentReplay: step.IdempotentReplay,
		}, nil
	}
	if task.IsTerminal() {
		return StepExecResult{Outcome: "failed", Reason: "task_terminal"}, nil
	}
	approval, err := decodeApproval(in.ApprovalJSON)
	if err != nil {
		return out, fmt.Errorf("invalid approval credential: %w", err)
	}
	var token *pb.RequesterToken
	var cred *pb.ApprovalCredential
	var plan *governance.StepPlan
	if a.Cfg.Approval.Mode == "pep" && approval == nil {
		token, plan, err = a.Gov.AuthorizeForPep(a.stepInput(task, step, nil))
		cred = nil
	} else {
		token, cred, plan, err = a.Gov.AuthorizeCommand(a.stepInput(task, step, approval))
	}
	if err != nil {
		reason := err.Error()
		if _, ok := governance.IsGateCode(err, "takeover_active"); ok {
			return StepExecResult{Outcome: "takeover", Reason: reason}, nil
		}
		out = StepExecResult{Outcome: "denied", Reason: reason}
		_, _ = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
			if st := t.FindStep(in.StepID); st != nil {
				st.Status = StepFailed
				st.Outcome = "denied"
				st.Reason = reason
				st.FinishedAtMs = a.nowMs()
			}
			return nil
		})
		return out, nil
	}
	action := "read"
	if plan.Tool.SideEffect != pb.ToolContract_READ_ONLY {
		action = "write"
	}
	if plan.TouchpointID != "" {
		metrics.touchpoint = plan.TouchpointID
		if metrics.span != nil {
			metrics.span.SetAttr("touchpoint", plan.TouchpointID)
		}
	}
	if step.ToolName != "" {
		metrics.tool = step.ToolName
	}
	if res, blocked := a.skillCircuitBlocked(task, step, plan, in.StepID); blocked {
		return res, nil
	}
	breaker := a.circuitBreaker()
	breakerOn := breaker.Enabled()
	probeEligible := plan.Tool.SideEffect == pb.ToolContract_READ_ONLY && plan.Tool.Idempotent
	permit, permitErr := breaker.Allow(plan.TouchpointID, step.ToolName, probeEligible)
	if permitErr != nil {
		reason := "circuit_open: " + plan.TouchpointID + "/" + step.ToolName
		_, _ = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
			if st := t.FindStep(in.StepID); st != nil {
				st.Status = StepFailed
				st.Outcome = "failed"
				st.Reason = reason
				st.TouchpointID = plan.TouchpointID
				st.ArgsDigest = plan.ArgsDigest
				st.IdempotencyKey = plan.IdempotencyKey
				st.FinishedAtMs = a.nowMs()
			}
			return nil
		})
		_, _ = a.Audit.Append(audit.Record{
			EventType:       audit.TypeCommand,
			DeptID:          task.DeptID,
			RequesterID:     task.Requester,
			Principal:       &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
			TaskID:          task.TaskID,
			RunID:           task.RunID,
			StepID:          step.StepID,
			TouchpointID:    plan.TouchpointID,
			PolicyIDVersion: task.PolicyVersion,
			Decision:        "circuit_open",
			IdempotencyKey:  plan.IdempotencyKey,
			ArgsDigest:      plan.ArgsDigest,
			ModelProfile:    task.ModelProfile,
			TraceID:         task.TraceID,
			CorrelationID:   TaskCorrelation(task),
			OriginTaskRef:   TaskOriginRef(task),
			TokenUsage:      task.TokenUsage,
			CostUsd:         task.CostUsd,
			Detail:          "tool=" + step.ToolName + " touchpoint=" + plan.TouchpointID,
		})
		out = StepExecResult{Outcome: "failed", Reason: reason}
		return out, nil
	}
	defer permit.Release()
	cmdID := "cmd-" + uuid.NewString()[:12]
	nowMs := a.nowMs()
	grant, failRes, failed := a.issueGrantOrFailure(task, step, plan, in, nowMs)
	if failed {
		return failRes, nil
	}
	waitMs := commandWaitTimeoutMs(a.Cfg.Command.TimeoutMs, grant)

	_, err = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
		if st := t.FindStep(in.StepID); st != nil {
			st.Attempts++
			st.Status = StepDispatched
			st.ArgsDigest = plan.ArgsDigest
			st.IdempotencyKey = plan.IdempotencyKey
			st.TouchpointID = plan.TouchpointID
			if st.StartedAtMs == 0 {
				st.StartedAtMs = nowMs
			}
		}
		t.UsedToolCalls++
		return nil
	})
	if err != nil {
		return out, err
	}
	if _, err := a.Audit.Append(audit.Record{
		EventType:        audit.TypeCommand,
		DeptID:           task.DeptID,
		RequesterID:      task.Requester,
		Principal:        &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TokenID:          token.GetTokenId(),
		ActChain:         []string{task.Requester, "star-core"},
		TaskID:           task.TaskID,
		RunID:            task.RunID,
		StepID:           step.StepID,
		TouchpointID:     plan.TouchpointID,
		PolicyIDVersion:  task.PolicyVersion,
		Decision:         "dispatched",
		IdempotencyKey:   plan.IdempotencyKey,
		ArgsDigest:       plan.ArgsDigest,
		ApprovalTicketID: in.ApprovalID,
		ModelProfile:     task.ModelProfile,
		TraceID:          task.TraceID,
		CorrelationID:    TaskCorrelation(task),
		OriginTaskRef:    TaskOriginRef(task),
		TokenUsage:       task.TokenUsage,
		CostUsd:          task.CostUsd,
		Detail:           fmt.Sprintf("tool=%s action=%s command=%s attempt=%d", step.ToolName, action, cmdID, step.Attempts+1),
	}); err != nil {
		out = StepExecResult{Outcome: "denied", Reason: "audit_write_failed: " + err.Error()}
		return out, err
	}

	cmd := &pb.Command{
		CommandId:      cmdID,
		IntentId:       "task:" + task.TaskID,
		TaskId:         task.TaskID,
		RunId:          task.RunID,
		StepId:         step.StepID,
		Action:         action,
		Params:         []byte(step.Params),
		IdempotencyKey: plan.IdempotencyKey,
		Requester:      token,
		Approval:       cred,
		DeadlineMs:     nowMs + waitMs,
		TraceId:        task.TraceID,
		ToolName:       step.ToolName,
		SkillRef:       task.SkillRef,
		BoundedGrant:   grant,
	}
	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(waitMs)*time.Millisecond)
	defer cancel()
	markAcked := func() {
		_, _ = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
			if st := t.FindStep(in.StepID); st != nil && st.Status == StepDispatched {
				st.Status = StepAcked
			}
			return nil
		})
	}
	var receipt *pb.Receipt
	if aw, ok := a.GW.(interface {
		SendCommandAndWaitReceiptWithAck(ctx context.Context, cmd *pb.Command, onAck func()) (*pb.Receipt, error)
	}); ok {
		receipt, err = aw.SendCommandAndWaitReceiptWithAck(waitCtx, cmd, markAcked)
	} else {
		receipt, err = a.GW.SendCommandAndWaitReceipt(waitCtx, cmd)
	}
	if err != nil {
		permit.Failure()
		if errors.Is(err, context.DeadlineExceeded) || waitCtx.Err() == context.DeadlineExceeded {
			_, _ = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
				if st := t.FindStep(in.StepID); st != nil && (st.Status == StepDispatched || st.Status == StepAcked) {
					st.Status = StepTimedOut
					st.Reason = "receipt_timeout: " + err.Error()
					st.FinishedAtMs = a.nowMs()
				}
				return nil
			})
		}
		if breakerOn && !probeEligible {
			return out, temporal.NewNonRetryableApplicationError(err.Error(), "tool_call_failed", err)
		}
		return out, err
	}

	pub, err := a.Reg.PublicKey(plan.TouchpointID)
	if err != nil {
		return out, err
	}
	if err := sign.VerifyReceipt(pub, receipt); err != nil {
		return out, fmt.Errorf("receipt_invalid_signature: %w", err)
	}
	if err := validateCommandReceipt(receipt, task, step.StepID, plan.TouchpointID, plan.IdempotencyKey, plan.ArgsDigest); err != nil {
		return out, fmt.Errorf("receipt_binding_mismatch: %w", err)
	}
	if receipt.Outcome == "succeeded" {
		permit.Success()
	} else if receipt.Decision == "allowed" && receipt.Outcome == "failed" {
		permit.Failure()
	}
	if receipt.Decision == "needs_approval" {
		approvalID := ""
		if pending, err := a.Gov.ListApprovals(governance.ApprovalPending); err == nil {
			for _, rec := range pending {
				if rec.TaskID == task.TaskID && rec.RunID == task.RunID && rec.StepID == step.StepID && rec.IdempotencyKey == plan.IdempotencyKey {
					approvalID = rec.ApprovalID
					break
				}
			}
		}
		_, _ = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
			if st := t.FindStep(in.StepID); st != nil {
				st.Status = StepWaitingApproval
				st.Decision = receipt.Decision
				st.Outcome = "failed"
				st.Reason = receipt.Reason
				st.ArgsDigest = plan.ArgsDigest
				st.IdempotencyKey = plan.IdempotencyKey
				if approvalID != "" {
					st.ApprovalID = approvalID
				}
			}
			if !t.IsTerminal() {
				t.Status = TaskWaitingApproval
			}
			if approvalID != "" {
				t.ApprovalIDs = appendUnique(t.ApprovalIDs, approvalID)
			}
			return nil
		})
		return StepExecResult{Outcome: "needs_approval", Decision: receipt.Decision, Reason: receipt.Reason, ApprovalID: approvalID}, nil
	}
	if failRes, failed := a.ingestReceiptEvidence(ctx, plan, task, step, receipt, pub, in.StepID); failed {
		return failRes, nil
	}
	a.refreshTaskFederation(task)
	if _, err := a.Audit.Append(audit.Record{
		EventType:        audit.TypeReceipt,
		DeptID:           task.DeptID,
		RequesterID:      task.Requester,
		Principal:        &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID:           task.TaskID,
		RunID:            task.RunID,
		StepID:           step.StepID,
		TouchpointID:     plan.TouchpointID,
		PolicyIDVersion:  receipt.PolicyVersion,
		Decision:         receipt.Decision,
		IdempotencyKey:   plan.IdempotencyKey,
		ArgsDigest:       receipt.ArgsDigest,
		ResultDigest:     receipt.ResultDigest,
		ReceiptID:        receipt.ReceiptId,
		EvidenceID:       receipt.EvidenceId,
		EvidenceDigest:   receipt.EvidenceDigest,
		StopReason:       receipt.StopReason,
		ApprovalTicketID: in.ApprovalID,
		ModelProfile:     task.ModelProfile,
		TraceID:          task.TraceID,
		CorrelationID:    TaskCorrelation(task),
		OriginTaskRef:    TaskOriginRef(task),
		Detail:           fmt.Sprintf("outcome=%s side_effect=%v idempotent_replay=%v reason=%s", receipt.Outcome, receiptAuditSideEffect(receipt), receipt.IdempotentReplay, receipt.Reason),
	}); err != nil {
		return out, fmt.Errorf("audit_write_failed: %w", err)
	}
	if receipt.Outcome == "succeeded" {
		obs.Default().Counter("agentos.reconcile.outcomes", map[string]string{"status": "matched"}, 1)
		_, _ = a.Audit.Append(audit.Record{
			EventType:        audit.TypeReconcile,
			DeptID:           task.DeptID,
			RequesterID:      task.Requester,
			Principal:        &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
			TaskID:           task.TaskID,
			RunID:            task.RunID,
			StepID:           step.StepID,
			TouchpointID:     plan.TouchpointID,
			PolicyIDVersion:  task.PolicyVersion,
			Decision:         "matched",
			IdempotencyKey:   plan.IdempotencyKey,
			ArgsDigest:       plan.ArgsDigest,
			ResultDigest:     receipt.ResultDigest,
			ReceiptID:        receipt.ReceiptId,
			ApprovalTicketID: in.ApprovalID,
			ModelProfile:     task.ModelProfile,
			TraceID:          task.TraceID,
			CorrelationID:    TaskCorrelation(task),
			OriginTaskRef:    TaskOriginRef(task),
			Detail:           "receipt signature, args_digest, idempotency_key and task/run/step binding verified",
		})
	}

	_, err = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
		if st := t.FindStep(in.StepID); st != nil {
			st.ReceiptID = receipt.ReceiptId
			st.EvidenceID = receipt.EvidenceId
			st.Decision = receipt.Decision
			st.Outcome = receipt.Outcome
			st.Reason = receipt.Reason
			st.IdempotentReplay = receipt.IdempotentReplay
			st.ArgsDigest = receipt.ArgsDigest
			if receipt.Outcome == "succeeded" {
				st.Status = StepSucceeded
				st.ResultExcerpt = boundedResultExcerpt(receipt.ResultJson)
				st.FinishedAtMs = a.nowMs()
			} else if receipt.Outcome == "unknown" {
				st.Status = StepReconciling
			} else {
				st.Status = StepFailed
				st.FinishedAtMs = a.nowMs()
			}
		}
		t.ReceiptIDs = appendUnique(t.ReceiptIDs, receipt.ReceiptId)
		return nil
	})
	if err != nil {
		return out, err
	}
	out = StepExecResult{
		Outcome: receipt.Outcome, Decision: receipt.Decision, Reason: receipt.Reason,
		ReceiptID: receipt.ReceiptId, IdempotentReplay: receipt.IdempotentReplay,
	}
	return out, nil
}

func commandWaitTimeoutMs(cfgMs int64, grant *pb.BoundedExecutionGrant) int64 {
	if grant != nil && grant.TimeBudgetMs+5000 > cfgMs {
		return grant.TimeBudgetMs + 5000
	}
	return cfgMs
}

func (a *Activities) skillCircuitBlocked(task *TaskState, step *StepState, plan *governance.StepPlan, stepID string) (StepExecResult, bool) {
	if a.Evidence == nil || !a.Evidence.IsSkillCircuitOpen(plan.TouchpointID, skillIDFromRefOrchestration(task.SkillRef)) {
		return StepExecResult{}, false
	}
	reason := "skill_circuit_open"
	_, _ = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
		if st := t.FindStep(stepID); st != nil {
			st.Status = StepFailed
			st.Outcome = "denied"
			st.Reason = reason
			st.FinishedAtMs = a.nowMs()
		}
		return nil
	})
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeLoop, DeptID: task.DeptID, RequesterID: task.Requester,
		Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID:    task.TaskID, RunID: task.RunID, StepID: step.StepID, TouchpointID: plan.TouchpointID,
		PolicyIDVersion: task.PolicyVersion, Decision: "skill_circuit_open", TraceID: task.TraceID,
		CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
		Detail: "tool=" + step.ToolName + " skill=" + skillIDFromRefOrchestration(task.SkillRef),
	})
	return StepExecResult{Outcome: "denied", Reason: reason}, true
}

func (a *Activities) issueGrantOrFailure(task *TaskState, step *StepState, plan *governance.StepPlan, in StepExecuteInput, nowMs int64) (*pb.BoundedExecutionGrant, StepExecResult, bool) {
	grant, err := a.buildBoundedGrant(task, step, plan, in.ApprovalID, nowMs)
	if err == nil {
		return grant, StepExecResult{}, false
	}
	reason := err.Error()
	_, _ = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
		if st := t.FindStep(in.StepID); st != nil {
			st.Status = StepFailed
			st.Outcome = "denied"
			st.Reason = reason
			st.FinishedAtMs = a.nowMs()
		}
		return nil
	})
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeCommand, DeptID: task.DeptID, RequesterID: task.Requester,
		Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID:    task.TaskID, RunID: task.RunID, StepID: step.StepID, TouchpointID: plan.TouchpointID,
		PolicyIDVersion: task.PolicyVersion, Decision: "bounded_grant_denied", TraceID: task.TraceID,
		CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
		Detail: "tool=" + step.ToolName + " error=" + reason,
	})
	return nil, StepExecResult{Outcome: "denied", Reason: reason}, true
}

func (a *Activities) ingestReceiptEvidence(ctx context.Context, plan *governance.StepPlan, task *TaskState, step *StepState, receipt *pb.Receipt, pub ed25519.PublicKey, stepID string) (StepExecResult, bool) {
	if receipt.EvidenceId == "" && receipt.EvidenceJson == "" {
		return StepExecResult{}, false
	}
	if a.Evidence == nil {
		return StepExecResult{Outcome: "failed", Decision: receipt.Decision, Reason: "evidence_store_unavailable", ReceiptID: receipt.ReceiptId}, true
	}
	if _, err := a.Evidence.Ingest(ctx, pub, plan.TouchpointID, task.TaskID, task.RunID, step.StepID, receipt); err != nil {
		reason := err.Error()
		_, _ = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
			if st := t.FindStep(stepID); st != nil {
				st.Status = StepFailed
				st.Outcome = "failed"
				st.Reason = reason
				st.ReceiptID = receipt.ReceiptId
				st.EvidenceID = receipt.EvidenceId
				st.FinishedAtMs = a.nowMs()
			}
			return nil
		})
		return StepExecResult{Outcome: "failed", Decision: receipt.Decision, Reason: reason, ReceiptID: receipt.ReceiptId}, true
	}
	return StepExecResult{}, false
}

func receiptAuditSideEffect(receipt *pb.Receipt) bool {
	reason := strings.TrimSpace(receipt.Reason)
	if idx := strings.IndexByte(reason, ':'); idx >= 0 {
		reason = reason[:idx]
	}
	switch reason {
	case "local_audit_failed":
		return false
	case "local_audit_failed_after_exec":
		return true
	default:
		return receipt.SideEffect
	}
}

func toolFailureClass(outcome, decision, reason string, err error) string {
	if outcome == "denied" || strings.EqualFold(strings.TrimSpace(decision), "denied") {
		return "governance_denied"
	}
	r := strings.ToLower(strings.TrimSpace(reason))
	if r == "" && err != nil {
		r = strings.ToLower(err.Error())
	}
	switch {
	case strings.HasPrefix(r, "circuit_open"):
		return "circuit_open"
	case strings.Contains(r, "receipt_invalid") || strings.Contains(r, "receipt_binding"):
		return "receipt_invalid"
	case strings.Contains(r, "receipt_timeout") || strings.Contains(r, "deadline") || strings.Contains(r, "timeout"):
		return "timeout"
	case strings.Contains(r, "task_terminal"):
		return "task_terminal"
	case outcome == "unknown" || strings.Contains(r, "unknown"):
		return "unknown"
	case outcome == "failed":
		return "tool_failed"
	case err != nil:
		return "transport_error"
	}
	return "other"
}

type StepExecResult struct {
	Outcome          string `json:"outcome"`
	Decision         string `json:"decision,omitempty"`
	Reason           string `json:"reason,omitempty"`
	ReceiptID        string `json:"receipt_id,omitempty"`
	IdempotentReplay bool   `json:"idempotent_replay,omitempty"`
	ApprovalID       string `json:"approval_id,omitempty"`
}

func (r StepExecResult) ReasonOrOutcome() string {
	if r.Reason != "" {
		return r.Reason
	}
	if r.Outcome != "" {
		return r.Outcome
	}
	return "unknown"
}
