package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/governance"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type ReconcileInput struct {
	TaskID string `json:"task_id"`
	RunID  string `json:"run_id"`
	StepID string `json:"step_id"`
}

func (a *Activities) reconcileTakeoverActive(task *TaskState, tpID string) bool {
	if task == nil {
		return false
	}
	if a.State != nil {
		if fresh, ok, err := a.State.GetTask(task.TaskID); err == nil && ok && fresh.TakenOver {
			return true
		}
	}
	if a.Gov != nil {
		if tpID != "" {
			if blocked, _ := a.Gov.TakeoverBlocking(tpID, task.TaskID); blocked {
				return true
			}
		}
		if task.SourceTouchpoint != "" && task.SourceTouchpoint != tpID {
			if blocked, _ := a.Gov.TakeoverBlocking(task.SourceTouchpoint, task.TaskID); blocked {
				return true
			}
		}
	}
	return false
}

func (a *Activities) auditReconcileTakeoverFreeze(task *TaskState, step *StepState, tpID, receiptID string) {
	if a == nil || a.Audit == nil || task == nil || step == nil {
		return
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeReconcile, DeptID: task.DeptID, RequesterID: task.Requester,
		Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID:    task.TaskID, RunID: task.RunID, StepID: step.StepID, TouchpointID: tpID,
		PolicyIDVersion: task.PolicyVersion, Decision: "takeover_frozen",
		IdempotencyKey: step.IdempotencyKey, ArgsDigest: step.ArgsDigest, ReceiptID: receiptID,
		TraceID: task.TraceID, Detail: "reconcile window frozen by takeover; awaiting takeover operator; no unknown transition",
		CorrelationID: TaskCorrelation(task),
		OriginTaskRef: TaskOriginRef(task),
	})
}

func (a *Activities) ReconcileStep(ctx context.Context, in ReconcileInput) (out ReconcileResult, retErr error) {
	reconcileStart := time.Now()
	defer func() {
		status := "unknown"
		if retErr != nil {
			status = "error"
		} else if out.Takeover {
			status = "takeover"
		} else if out.Executed {
			status = "executed"
		} else if out.NotExecuted {
			status = "not_executed"
		}
		rec := obs.Default()
		rec.Counter("agentos.reconcile.outcomes", map[string]string{"status": status}, 1)
		rec.Observe("agentos.reconcile.latency_ms", map[string]string{"status": status}, float64(time.Since(reconcileStart).Microseconds())/1000.0)
		rec.Log("info", "core.orchestration", "reconcile_outcome", map[string]any{
			"task_id": in.TaskID, "step_id": in.StepID, "status": status,
		})
	}()
	task, step, err := a.loadTaskStep(in.TaskID, in.StepID)
	if err != nil {
		return out, err
	}
	if step.IdempotencyKey == "" {
		return out, errors.New("reconcile: step has no idempotency key")
	}
	tpID := step.TouchpointID
	tok, err := a.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: task.Requester, DeptID: task.DeptID, Scope: task.RequesterScope,
		MaxSensitivity: task.MaxSensitivity, TaskID: task.TaskID, RunID: task.RunID, TouchpointID: tpID,
	})
	if err != nil {
		return out, err
	}
	pub, err := a.Reg.PublicKey(tpID)
	if err != nil {
		return out, err
	}
	waitLimit := a.Cfg.Reconcile.InProgressMaxWaitMs
	if waitLimit <= 0 {
		waitLimit = 30000
	}
	deadline := a.nowMs() + waitLimit
	pollMs := a.Cfg.Reconcile.PollIntervalMs
	if pollMs <= 0 {
		pollMs = 200
	}
	var receipt *pb.Receipt
	var cmd *pb.Command
	for {
		if a.reconcileTakeoverActive(task, tpID) {
			a.auditReconcileTakeoverFreeze(task, step, tpID, "")
			return ReconcileResult{Takeover: true, Reason: "takeover_paused"}, nil
		}
		params, _ := json.Marshal(map[string]any{"idempotency_key": step.IdempotencyKey})
		nowMs := a.nowMs()
		cmd = &pb.Command{
			CommandId:  "cmd-rec-" + uuid.NewString()[:12],
			IntentId:   "task:" + task.TaskID,
			TaskId:     task.TaskID,
			RunId:      task.RunID,
			StepId:     step.StepID,
			Action:     "reconcile",
			Params:     params,
			Requester:  tok,
			DeadlineMs: nowMs + a.Cfg.Command.TimeoutMs,
			TraceId:    task.TraceID,
			ToolName:   step.ToolName,
		}
		waitCtx, cancel := context.WithTimeout(ctx, time.Duration(a.Cfg.Command.TimeoutMs)*time.Millisecond)
		receipt, err = a.GW.SendCommandAndWaitReceipt(waitCtx, cmd)
		cancel()
		if err != nil {
			if a.reconcileTakeoverActive(task, tpID) {
				a.auditReconcileTakeoverFreeze(task, step, tpID, "")
				return ReconcileResult{Takeover: true, Reason: "takeover_paused"}, nil
			}
			return out, err
		}
		if err := sign.VerifyReceipt(pub, receipt); err != nil {
			return out, fmt.Errorf("reconcile receipt signature invalid: %w", err)
		}
		if receipt.Kind != "reconcile" || receipt.CommandId != cmd.CommandId ||
			receipt.TaskId != task.TaskID || receipt.RunId != task.RunID || receipt.StepId != step.StepID ||
			receipt.IdempotencyKey != step.IdempotencyKey || receipt.TouchpointId != tpID {
			return out, errors.New("reconcile receipt binding mismatch")
		}
		if a.reconcileTakeoverActive(task, tpID) {
			a.auditReconcileTakeoverFreeze(task, step, tpID, receipt.ReceiptId)
			return ReconcileResult{Takeover: true, Reason: "takeover_paused"}, nil
		}
		if receipt.ReconcileStatus == "in_progress" || receipt.ReconcileStatus == "unknown" {
			_, _ = a.Audit.Append(audit.Record{
				EventType: audit.TypeReconcile, DeptID: task.DeptID, RequesterID: task.Requester, Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
				TaskID: task.TaskID, RunID: task.RunID, StepID: step.StepID, TouchpointID: tpID,
				PolicyIDVersion: task.PolicyVersion, Decision: "in_progress_wait",
				IdempotencyKey: step.IdempotencyKey, ArgsDigest: step.ArgsDigest, ReceiptID: receipt.ReceiptId,
				TraceID: task.TraceID, Detail: "reconcile_status=" + receipt.ReconcileStatus,
				CorrelationID: TaskCorrelation(task),
				OriginTaskRef: TaskOriginRef(task),
			})
			if a.nowMs() >= deadline {
				if a.reconcileTakeoverActive(task, tpID) {
					a.auditReconcileTakeoverFreeze(task, step, tpID, receipt.ReceiptId)
					return ReconcileResult{Takeover: true, Reason: "takeover_paused"}, nil
				}
				return out, fmt.Errorf("reconcile_in_progress_timeout: status=%s", receipt.ReconcileStatus)
			}
			select {
			case <-ctx.Done():
				if a.reconcileTakeoverActive(task, tpID) {
					a.auditReconcileTakeoverFreeze(task, step, tpID, receipt.ReceiptId)
					return ReconcileResult{Takeover: true, Reason: "takeover_paused"}, nil
				}
				return out, ctx.Err()
			case <-time.After(time.Duration(pollMs) * time.Millisecond):
			}
			continue
		}
		break
	}
	switch receipt.ReconcileStatus {
	case "executed":
		if receipt.Outcome != "succeeded" {

			_, err = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
				if st := t.FindStep(in.StepID); st != nil {
					st.Status = StepFailed
					st.Outcome = receipt.Outcome
					st.Decision = receipt.Decision
					st.Reason = "reconcile_original_failed: " + receipt.Reason
					st.FinishedAtMs = a.nowMs()
				}
				return nil
			})
			if err != nil {
				return out, err
			}
			_, _ = a.Audit.Append(audit.Record{
				EventType: audit.TypeReconcile, DeptID: task.DeptID, RequesterID: task.Requester, Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
				TaskID: task.TaskID, RunID: task.RunID, StepID: step.StepID, TouchpointID: tpID,
				PolicyIDVersion: task.PolicyVersion, Decision: "original_failed",
				IdempotencyKey: step.IdempotencyKey, ArgsDigest: step.ArgsDigest, ReceiptID: receipt.ReceiptId,
				TraceID: task.TraceID, Detail: "touchpoint idempotency table reports original outcome=" + receipt.Outcome + " reason=" + receipt.Reason,
				CorrelationID: TaskCorrelation(task),
				OriginTaskRef: TaskOriginRef(task),
			})
			out = ReconcileResult{Reason: "reconciled_original_failed: " + receipt.Reason}
			return out, nil
		}
		_, err = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
			if st := t.FindStep(in.StepID); st != nil {
				st.Status = StepSucceeded
				st.Outcome = "succeeded"
				st.Decision = "allowed"
				st.ReceiptID = receipt.ReceiptId
				st.ResultExcerpt = reconcileResultExcerpt(receipt.ResultJson)
				st.Reason = "reconciled_executed"
				st.FinishedAtMs = a.nowMs()
			}
			t.ReceiptIDs = appendUnique(t.ReceiptIDs, receipt.ReceiptId)
			return nil
		})
		if err != nil {
			return out, err
		}
		_, _ = a.Audit.Append(audit.Record{
			EventType: audit.TypeReconcile, DeptID: task.DeptID, RequesterID: task.Requester, Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
			TaskID: task.TaskID, RunID: task.RunID, StepID: step.StepID, TouchpointID: tpID,
			PolicyIDVersion: task.PolicyVersion, Decision: "matched_via_reconcile",
			IdempotencyKey: step.IdempotencyKey, ArgsDigest: step.ArgsDigest, ReceiptID: receipt.ReceiptId,
			TraceID: task.TraceID, Detail: "touchpoint idempotency table reports executed",
			CorrelationID: TaskCorrelation(task),
			OriginTaskRef: TaskOriginRef(task),
		})
		out = ReconcileResult{Executed: true}
		return out, nil
	case "not_executed":
		_, err = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
			if st := t.FindStep(in.StepID); st != nil {
				st.Status = StepFailed
				st.Outcome = "failed"
				st.Reason = "reconcile_not_executed"
				st.FinishedAtMs = a.nowMs()
			}
			return nil
		})
		if err != nil {
			return out, err
		}
		_, _ = a.Audit.Append(audit.Record{
			EventType: audit.TypeReconcile, DeptID: task.DeptID, RequesterID: task.Requester, Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
			TaskID: task.TaskID, RunID: task.RunID, StepID: step.StepID, TouchpointID: tpID,
			Decision: "not_executed", IdempotencyKey: step.IdempotencyKey, ArgsDigest: step.ArgsDigest,
			TraceID: task.TraceID, Detail: "touchpoint idempotency table has no record; write not executed",
			CorrelationID: TaskCorrelation(task),
			OriginTaskRef: TaskOriginRef(task),
		})
		out = ReconcileResult{NotExecuted: true, Reason: "not_executed"}
		return out, nil
	default:
		return out, fmt.Errorf("reconcile: unknown reconcile_status %q", receipt.ReconcileStatus)
	}
}

func validateCommandReceipt(r *pb.Receipt, task *TaskState, stepID, tpID, idemKey, argsDigest string) error {
	if r.Kind != "" && r.Kind != "command" {
		return fmt.Errorf("unexpected receipt kind %q", r.Kind)
	}
	if r.TouchpointId != tpID {
		return fmt.Errorf("touchpoint mismatch: got %s want %s", r.TouchpointId, tpID)
	}
	if r.TaskId != task.TaskID || r.RunId != task.RunID || r.StepId != stepID {
		return errors.New("task/run/step mismatch")
	}
	if r.IdempotencyKey != idemKey {
		return errors.New("idempotency_key mismatch")
	}
	if r.ArgsDigest != argsDigest {
		return errors.New("args_digest mismatch")
	}
	if r.Decision == "" && r.Outcome == "" {
		return errors.New("empty receipt decision/outcome")
	}
	return nil
}

type ReconcileResult struct {
	Executed    bool   `json:"executed"`
	NotExecuted bool   `json:"not_executed,omitempty"`
	Takeover    bool   `json:"takeover,omitempty"`
	Reason      string `json:"reason,omitempty"`
}
