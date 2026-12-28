package orchestration

import (
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"agentos/core/config"
)

const (
	SignalApproval = "approval_decision"
	SignalEstop    = "estop"
	SignalCancel   = "cancel"
	SignalInput    = "user_input"
	SignalBudget   = "budget_decision"
	SignalTakeover = "takeover"
)

type TakeoverSignal struct {
	Active bool   `json:"active"`
	Scope  string `json:"scope,omitempty"`
	Target string `json:"target,omitempty"`
	Actor  string `json:"actor,omitempty"`
	Reason string `json:"reason,omitempty"`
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

type WorkflowOpts struct {
	CommandTimeoutMs     int64  `json:"command_timeout_ms"`
	CommandMaxAttempts   int32  `json:"command_max_attempts"`
	ReconcileTimeoutMs   int64  `json:"reconcile_timeout_ms"`
	ReconcileMaxAttempts int32  `json:"reconcile_max_attempts"`
	ApprovalTimeoutMs    int64  `json:"approval_timeout_ms"`
	BudgetMode           string `json:"budget_mode,omitempty"`
	BudgetTimeoutMs      int64  `json:"budget_timeout_ms,omitempty"`
}

type BudgetSignal struct {
	Decision string              `json:"decision"`
	Extend   config.BudgetConfig `json:"extend,omitempty"`
	Approver string              `json:"approver,omitempty"`
	Comment  string              `json:"comment,omitempty"`
}

type TriggerInput struct {
	TriggerID        string              `json:"trigger_id"`
	PolicyVersion    string              `json:"policy_version"`
	DeptID           string              `json:"dept_id"`
	Requester        string              `json:"requester"`
	RequesterScope   []string            `json:"requester_scope"`
	MaxSensitivity   string              `json:"max_sensitivity"`
	SourceTouchpoint string              `json:"source_touchpoint"`
	Source           string              `json:"source"`
	EventID          string              `json:"event_id"`
	EventType        string              `json:"event_type"`
	EventCursor      int64               `json:"event_cursor"`
	DedupKey         string              `json:"dedup_key"`
	TraceID          string              `json:"trace_id"`
	IntentSummary    string              `json:"intent_summary"`
	TargetSkill      string              `json:"target_skill"`
	SkillVersion     string              `json:"skill_version"`
	ModelTier        string              `json:"model_tier"`
	Budget           config.BudgetConfig `json:"budget"`
	EventContext     map[string]any      `json:"event_context"`
	OccurredAtMs     int64               `json:"occurred_at_ms"`
}

type TaskWorkflowInput struct {
	TaskID  string       `json:"task_id"`
	RunID   string       `json:"run_id"`
	Trigger TriggerInput `json:"trigger"`
	Opts    WorkflowOpts `json:"opts"`
}

type TaskWorkflowResult struct {
	TaskID string `json:"task_id"`
	RunID  string `json:"run_id"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type ApprovalSignal struct {
	ApprovalID     string   `json:"approval_id"`
	Decision       string   `json:"decision"`
	Approvers      []string `json:"approvers,omitempty"`
	CredentialJSON []byte   `json:"credential_json,omitempty"`
	ArgsDigest     string   `json:"args_digest,omitempty"`
}

type EstopSignal struct {
	Scope  string `json:"scope"`
	Target string `json:"target,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type CancelSignal struct {
	Reason string `json:"reason,omitempty"`
	Actor  string `json:"actor,omitempty"`
}

type InputSignal struct {
	Text  string `json:"text"`
	Actor string `json:"actor,omitempty"`
}

type PlanStep struct {
	StepID         string `json:"step_id"`
	ToolName       string `json:"tool_name"`
	ParamsJSON     []byte `json:"params_json"`
	Reason         string `json:"reason"`
	ExpectedImpact string `json:"expected_impact"`
}

type PlanResult struct {
	SkillRef     string     `json:"skill_ref"`
	ModelProfile string     `json:"model_profile"`
	Summary      string     `json:"summary"`
	Steps        []PlanStep `json:"steps"`
	NeedInput    string     `json:"need_input,omitempty"`
}

type StepPrepareResult struct {
	NeedsApproval  bool                       `json:"needs_approval"`
	Requirement    *ApprovalRequirementOutput `json:"requirement,omitempty"`
	ArgsDigest     string                     `json:"args_digest"`
	IdempotencyKey string                     `json:"idempotency_key"`
	TouchpointID   string                     `json:"touchpoint_id"`
}

type ApprovalRequirementOutput struct {
	ToolName          string `json:"tool_name"`
	ArgsDigest        string `json:"args_digest"`
	IdempotencyKey    string `json:"idempotency_key"`
	SideEffect        string `json:"side_effect"`
	RequiredApprovals int    `json:"required_approvals"`
	Risk              string `json:"risk"`
	Summary           string `json:"summary"`
	Rollback          string `json:"rollback"`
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

type ReconcileResult struct {
	Executed    bool   `json:"executed"`
	NotExecuted bool   `json:"not_executed,omitempty"`
	Takeover    bool   `json:"takeover,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

type CancelResult struct {
	ReceiptID    string `json:"receipt_id,omitempty"`
	RemoteReason string `json:"remote_reason,omitempty"`
	RemoteError  string `json:"remote_error,omitempty"`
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

type DeliverApprovalInput struct {
	TaskID         string   `json:"task_id"`
	RunID          string   `json:"run_id"`
	StepID         string   `json:"step_id"`
	TouchpointID   string   `json:"touchpoint_id"`
	ApprovalID     string   `json:"approval_id"`
	Decision       string   `json:"decision"`
	Approvers      []string `json:"approvers,omitempty"`
	CredentialJSON []byte   `json:"credential_json,omitempty"`
	ArgsDigest     string   `json:"args_digest,omitempty"`
	DecidedAtMs    int64    `json:"decided_at_ms,omitempty"`
	TraceID        string   `json:"trace_id,omitempty"`
}

type approvalWaitOutcome struct {
	Credit    []byte
	Decision  string
	Code      string
	Detail    string
	ReloadErr bool
}

func TaskWorkflow(ctx workflow.Context, in TaskWorkflowInput) (TaskWorkflowResult, error) {
	_ = workflow.GetVersion(ctx, "task-workflow-versioned-v1", workflow.DefaultVersion, 1)
	log := workflow.GetLogger(ctx)
	res := TaskWorkflowResult{TaskID: in.TaskID, RunID: in.RunID}
	var a *Activities

	quickCtx := func() workflow.Context {
		return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 10 * time.Second,
			RetryPolicy: &temporal.RetryPolicy{
				InitialInterval:    100 * time.Millisecond,
				BackoffCoefficient: 2,
				MaximumInterval:    2 * time.Second,
				MaximumAttempts:    4,
			},
		})
	}
	fail := func(status, reason string) (TaskWorkflowResult, error) {
		persisted := status
		if strings.Contains(strings.ToLower(reason), "estop") {
			persisted = TaskCanceled
			status = TaskCanceled
		}
		_ = workflow.ExecuteActivity(quickCtx(), a.FailTask, FailTaskInput{
			TaskID: in.TaskID, RunID: in.RunID, Status: persisted, Reason: reason,
		}).Get(ctx, nil)
		if persisted == TaskFailed {
			compCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
				StartToCloseTimeout: 30 * time.Second,
				RetryPolicy: &temporal.RetryPolicy{
					InitialInterval:    200 * time.Millisecond,
					BackoffCoefficient: 2,
					MaximumInterval:    2 * time.Second,
					MaximumAttempts:    2,
				},
			})
			_ = workflow.ExecuteActivity(compCtx, a.CompensateTask, CompensateTaskInput{
				TaskID: in.TaskID, RunID: in.RunID, Actor: "system:failure_policy", Reason: reason,
			}).Get(ctx, nil)
		}
		res.Status = status
		res.Reason = reason
		return res, nil
	}

	approvalCh := workflow.GetSignalChannel(ctx, SignalApproval)
	estopCh := workflow.GetSignalChannel(ctx, SignalEstop)
	cancelCh := workflow.GetSignalChannel(ctx, SignalCancel)
	inputCh := workflow.GetSignalChannel(ctx, SignalInput)
	budgetCh := workflow.GetSignalChannel(ctx, SignalBudget)
	takeoverCh := workflow.GetSignalChannel(ctx, SignalTakeover)

	cancelWorkflow := func(reason, actor string) (TaskWorkflowResult, error) {
		if strings.TrimSpace(reason) == "" {
			reason = "cancel_requested"
		}
		cancelCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 15 * time.Second,
			RetryPolicy: &temporal.RetryPolicy{
				InitialInterval:    150 * time.Millisecond,
				BackoffCoefficient: 2,
				MaximumAttempts:    3,
			},
		})
		var cr CancelResult
		if err := workflow.ExecuteActivity(cancelCtx, a.CancelExecution, CancelInput{
			TaskID: in.TaskID, RunID: in.RunID, Actor: actor, Reason: reason,
		}).Get(ctx, &cr); err != nil {
			log.Info("cancel execution error", "task", in.TaskID, "error", err.Error())
		}
		return fail(TaskCanceled, "canceled: "+reason)
	}

	pauseForTakeover := func() (string, string, string) {
		_ = workflow.ExecuteActivity(quickCtx(), a.EnterTakeoverPause, TakeoverPauseInput{TaskID: in.TaskID, RunID: in.RunID}).Get(ctx, nil)
		for {
			var sig TakeoverSignal
			var cs CancelSignal
			var es EstopSignal
			got := ""
			sel := workflow.NewSelector(ctx)
			sel.AddReceive(takeoverCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &sig)
				got = "takeover"
			})
			sel.AddReceive(cancelCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &cs)
				got = "cancel"
			})
			sel.AddReceive(estopCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &es)
				got = "estop"
			})
			sel.Select(ctx)
			switch got {
			case "takeover":
				if sig.Active {
					continue
				}
				_ = workflow.ExecuteActivity(quickCtx(), a.ExitTakeoverPause, TakeoverPauseInput{TaskID: in.TaskID, RunID: in.RunID}).Get(ctx, nil)
				return "released", "", ""
			case "cancel":
				return "cancel", cs.Reason, cs.Actor
			case "estop":
				return "estop", es.Reason, ""
			}
		}
	}

	budgetPauses := func() bool { return strings.TrimSpace(in.Opts.BudgetMode) != "fail" }
	waitBudget := func(dimension, reason string) (string, string) {
		_ = workflow.ExecuteActivity(quickCtx(), a.EnterBudgetWait, BudgetWaitInput{
			TaskID: in.TaskID, RunID: in.RunID, Dimension: dimension, Reason: reason,
		}).Get(ctx, nil)
		for {
			var sig BudgetSignal
			var cs CancelSignal
			var es EstopSignal
			var ts TakeoverSignal
			got := ""
			sel := workflow.NewSelector(ctx)
			sel.AddReceive(budgetCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &sig)
				got = "budget"
			})
			sel.AddReceive(estopCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &es)
				got = "estop"
			})
			sel.AddReceive(cancelCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &cs)
				got = "cancel"
			})
			sel.AddReceive(takeoverCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &ts)
				got = "takeover"
			})
			if in.Opts.BudgetTimeoutMs > 0 {
				timer := workflow.NewTimer(ctx, time.Duration(in.Opts.BudgetTimeoutMs)*time.Millisecond)
				sel.AddFuture(timer, func(f workflow.Future) { got = "timeout" })
			}
			sel.Select(ctx)
			switch got {
			case "budget":
				if sig.Decision == "approved" {
					if err := workflow.ExecuteActivity(quickCtx(), a.ApplyBudgetExtension, BudgetExtendInput{
						TaskID: in.TaskID, RunID: in.RunID, Extend: sig.Extend, Approver: sig.Approver, Comment: sig.Comment,
					}).Get(ctx, nil); err != nil {
						return "error", err.Error()
					}
					return "approved", ""
				}
				if sig.Decision == "rejected" {
					_ = workflow.ExecuteActivity(quickCtx(), a.SettleBudgetWait, SettleBudgetInput{
						TaskID: in.TaskID, Outcome: "rejected", Reason: "budget_extension_rejected",
					}).Get(ctx, nil)
					return "rejected", "budget_extension_rejected"
				}
				continue
			case "timeout":
				_ = workflow.ExecuteActivity(quickCtx(), a.SettleBudgetWait, SettleBudgetInput{
					TaskID: in.TaskID, Outcome: "timeout", Reason: "budget_extension_timeout",
				}).Get(ctx, nil)
				return "timeout", "budget_extension_timeout"
			case "estop":
				return "estop", "estop: " + es.Reason
			case "cancel":
				return "cancel", cs.Reason + "|" + cs.Actor
			case "takeover":
				if !ts.Active {
					continue
				}
				outcome, reason, actor := pauseForTakeover()
				switch outcome {
				case "released":
					continue
				case "cancel":
					return "cancel", reason + "|" + actor
				case "estop":
					return "estop", "estop: " + reason
				}
			}
		}
	}
	budgetDimension := func(msg string) string {
		for _, d := range []string{"max_tool_calls", "max_wall_time", "max_tokens", "max_cost"} {
			if strings.Contains(msg, d) {
				return d
			}
		}
		return "budget"
	}

	if err := workflow.ExecuteActivity(quickCtx(), a.SetTaskStatus, SetStatusInput{TaskID: in.TaskID, Status: TaskPlanning}).Get(ctx, nil); err != nil {
		return res, err
	}

	var plan PlanResult
	for {
		planCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 25 * time.Second,
			RetryPolicy: &temporal.RetryPolicy{
				InitialInterval:    200 * time.Millisecond,
				BackoffCoefficient: 2,
				MaximumInterval:    2 * time.Second,
				MaximumAttempts:    3,
			},
		})
		plan = PlanResult{}
		if err := workflow.ExecuteActivity(planCtx, a.PreparePlan, in).Get(ctx, &plan); err != nil {
			if strings.Contains(err.Error(), "budget_exceeded") && budgetPauses() {
				outcome, detail := waitBudget(budgetDimension(err.Error()), err.Error())
				switch outcome {
				case "approved":
					continue
				case "cancel":
					reason, actor := splitCancelDetail(detail)
					return cancelWorkflow(reason, actor)
				case "estop":
					return fail(TaskCanceled, detail)
				default:
					return fail(TaskFailed, detail)
				}
			}
			log.Info("plan failed", "task", in.TaskID, "error", err.Error())
			return fail(TaskFailed, "plan_failed: "+err.Error())
		}
		if plan.NeedInput == "" {
			break
		}
		_ = workflow.ExecuteActivity(quickCtx(), a.SetWaitingInput, WaitingInputActivityInput{
			TaskID: in.TaskID, RunID: in.RunID, Prompt: plan.NeedInput,
		}).Get(ctx, nil)
		gotInput := false
		for !gotInput {
			var inputSig InputSignal
			var cs CancelSignal
			var es EstopSignal
			var ts TakeoverSignal
			got := ""
			sel := workflow.NewSelector(ctx)
			sel.AddReceive(inputCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &inputSig)
				got = "input"
			})
			sel.AddReceive(cancelCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &cs)
				got = "cancel"
			})
			sel.AddReceive(estopCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &es)
				got = "estop"
			})
			sel.AddReceive(takeoverCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &ts)
				got = "takeover"
			})
			sel.Select(ctx)
			switch got {
			case "estop":
				return fail(TaskCanceled, "estop: "+es.Reason)
			case "cancel":
				return cancelWorkflow(cs.Reason, cs.Actor)
			case "takeover":
				if !ts.Active {
					continue
				}
				outcome, reason, actor := pauseForTakeover()
				switch outcome {
				case "released":
					continue
				case "cancel":
					return cancelWorkflow(reason, actor)
				case "estop":
					return fail(TaskCanceled, "estop: "+reason)
				}
			case "input":
				if strings.TrimSpace(inputSig.Text) == "" {
					continue
				}
				_ = workflow.ExecuteActivity(quickCtx(), a.RecordUserInput, UserInputActivityInput{
					TaskID: in.TaskID, RunID: in.RunID, Text: inputSig.Text, Actor: inputSig.Actor,
				}).Get(ctx, nil)
				var nr NewRunResult
				if err := workflow.ExecuteActivity(quickCtx(), a.BeginNewRun, NewRunInput{
					TaskID: in.TaskID, OldRunID: in.RunID, Reason: "user_input",
				}).Get(ctx, &nr); err != nil {
					return fail(TaskFailed, "replan_failed: "+err.Error())
				}
				in.RunID = nr.RunID
				res.RunID = nr.RunID
				_ = workflow.ExecuteActivity(quickCtx(), a.SetTaskStatus, SetStatusInput{TaskID: in.TaskID, Status: TaskPlanning}).Get(ctx, nil)
				gotInput = true
			}
		}
	}
	if len(plan.Steps) == 0 {
		return fail(TaskFailed, "no_steps_planned")
	}

	skillRef := plan.SkillRef

	waitApproval := func(approvalID, stepID string) approvalWaitOutcome {
		for {
			var sig ApprovalSignal
			var es EstopSignal
			var cs CancelSignal
			var ts TakeoverSignal
			got := ""
			sel := workflow.NewSelector(ctx)
			sel.AddReceive(approvalCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &sig)
				got = "approval"
			})
			sel.AddReceive(estopCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &es)
				got = "estop"
			})
			sel.AddReceive(cancelCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &cs)
				got = "cancel"
			})
			sel.AddReceive(takeoverCh, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, &ts)
				got = "takeover"
			})
			if in.Opts.ApprovalTimeoutMs > 0 {
				timer := workflow.NewTimer(ctx, time.Duration(in.Opts.ApprovalTimeoutMs)*time.Millisecond)
				sel.AddFuture(timer, func(f workflow.Future) { got = "timeout" })
			}
			sel.Select(ctx)
			switch got {
			case "takeover":
				if !ts.Active {
					continue
				}
				outcome, reason, actor := pauseForTakeover()
				switch outcome {
				case "released":
					continue
				case "cancel":
					return approvalWaitOutcome{Decision: "cancel", Code: "cancel", Detail: reason + "|" + actor}
				case "estop":
					return approvalWaitOutcome{Decision: "estop", Code: "estop", Detail: "estop: " + reason}
				}
			case "estop":
				return approvalWaitOutcome{Decision: "estop", Code: "estop", Detail: "estop: " + es.Reason}
			case "cancel":
				return approvalWaitOutcome{Decision: "cancel", Code: "cancel", Detail: cs.Reason + "|" + cs.Actor}
			case "timeout":
				return approvalWaitOutcome{Decision: "timeout", Code: "approval_timeout", Detail: "approval_timeout"}
			case "approval":
				if sig.ApprovalID != approvalID {
					continue
				}
				if sig.Decision == "rejected" {
					return approvalWaitOutcome{Decision: "rejected", Code: "approval_rejected", Detail: "approval_rejected"}
				}
				if sig.Decision != "approved" {
					return approvalWaitOutcome{Decision: "invalid", Code: "approval_invalid_decision", Detail: sig.Decision}
				}
				dep := DeliverApprovalInput{
					TaskID: in.TaskID, RunID: in.RunID, StepID: stepID,
					ApprovalID: approvalID, Decision: "approved", Approvers: sig.Approvers,
					CredentialJSON: sig.CredentialJSON, ArgsDigest: sig.ArgsDigest, TraceID: in.Trigger.TraceID,
				}
				var tpID string
				if err := workflow.ExecuteActivity(quickCtx(), a.ResolveApprovalTouchpoint, dep).Get(ctx, &tpID); err == nil && tpID != "" {
					dep.TouchpointID = tpID
					_ = workflow.ExecuteActivity(quickCtx(), a.DeliverApprovalDecision, dep).Get(ctx, nil)
				}
				var rs ReloadSkillResult
				if err := workflow.ExecuteActivity(quickCtx(), a.ReloadSkill, ReloadSkillInput{
					TaskID: in.TaskID, RunID: in.RunID, SkillRef: skillRef,
				}).Get(ctx, &rs); err != nil {
					return approvalWaitOutcome{Decision: "reload_failed", Code: "skill_reload_failed", Detail: "skill_reload_failed: " + err.Error(), ReloadErr: true}
				}
				return approvalWaitOutcome{Credit: sig.CredentialJSON, Decision: "approved", Code: "approved"}
			}
		}
	}

	for i := range plan.Steps {
		stepID := plan.Steps[i].StepID
		var approvalJSON []byte
		approvalID := ""
		stepDone := false
		for !stepDone {
			var prep StepPrepareResult
			err := workflow.ExecuteActivity(quickCtx(), a.PrepareStep, StepPrepareInput{
				TaskID: in.TaskID, RunID: in.RunID, StepID: stepID,
				ApprovalJSON: approvalJSON, ApprovalID: approvalID,
			}).Get(ctx, &prep)
			if err != nil {
				if strings.Contains(err.Error(), "takeover_active") {
					outcome, reason, actor := pauseForTakeover()
					switch outcome {
					case "released":
						continue
					case "cancel":
						return cancelWorkflow(reason, actor)
					case "estop":
						return fail(TaskCanceled, "estop: "+reason)
					}
				}
				if strings.Contains(err.Error(), "budget_exceeded") && budgetPauses() {
					outcome, detail := waitBudget(budgetDimension(err.Error()), err.Error())
					switch outcome {
					case "approved":
						continue
					case "cancel":
						reason, actor := splitCancelDetail(detail)
						return cancelWorkflow(reason, actor)
					case "estop":
						return fail(TaskCanceled, detail)
					default:
						return fail(TaskFailed, detail)
					}
				}
				if strings.Contains(err.Error(), "estop_active") {
					return fail(TaskCanceled, "estop_active: "+err.Error())
				}
				return fail(TaskFailed, "gate_rejected: "+err.Error())
			}
			if prep.NeedsApproval {
				if approvalID == "" {
					var created CreateApprovalResult
					if err := workflow.ExecuteActivity(quickCtx(), a.CreateApproval, CreateApprovalInput{
						TaskID: in.TaskID, RunID: in.RunID, StepID: stepID, Requirement: *prep.Requirement,
					}).Get(ctx, &created); err != nil {
						return fail(TaskFailed, "approval_create_failed: "+err.Error())
					}
					approvalID = created.ApprovalID
				}
				out := waitApproval(approvalID, stepID)
				switch out.Decision {
				case "approved":
					approvalJSON = out.Credit
				case "cancel":
					reason, actor := splitCancelDetail(out.Detail)
					return cancelWorkflow(reason, actor)
				case "estop":
					return fail(TaskCanceled, out.Detail)
				case "timeout", "rejected", "invalid":
					return fail(TaskFailed, out.Code)
				case "reload_failed":
					return fail(TaskFailed, out.Detail)
				default:
					return fail(TaskFailed, out.Code+": "+out.Detail)
				}
			}

			execCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
				StartToCloseTimeout: time.Duration(in.Opts.CommandTimeoutMs+8000) * time.Millisecond,
				RetryPolicy: &temporal.RetryPolicy{
					InitialInterval:    200 * time.Millisecond,
					BackoffCoefficient: 2,
					MaximumInterval:    2 * time.Second,
					MaximumAttempts:    in.Opts.CommandMaxAttempts,
				},
			})
			var execRes StepExecResult
			execFuture := workflow.ExecuteActivity(execCtx, a.ExecuteStep, StepExecuteInput{
				TaskID: in.TaskID, RunID: in.RunID, StepID: stepID,
				ApprovalJSON: approvalJSON, ApprovalID: approvalID,
			})
			var execErr error
			execDone := false
			for !execDone {
				var cs CancelSignal
				var es EstopSignal
				got := ""
				sel := workflow.NewSelector(ctx)
				sel.AddFuture(execFuture, func(f workflow.Future) {
					execErr = f.Get(ctx, &execRes)
					got = "future"
				})
				sel.AddReceive(estopCh, func(c workflow.ReceiveChannel, more bool) {
					c.Receive(ctx, &es)
					got = "estop"
				})
				sel.AddReceive(cancelCh, func(c workflow.ReceiveChannel, more bool) {
					c.Receive(ctx, &cs)
					got = "cancel"
				})
				sel.Select(ctx)
				switch got {
				case "estop":
					return fail(TaskCanceled, "estop: "+es.Reason)
				case "cancel":
					return cancelWorkflow(cs.Reason, cs.Actor)
				case "future":
					execDone = true
				}
			}

			if execErr == nil && execRes.Outcome == "takeover" {
				outcome, reason, actor := pauseForTakeover()
				switch outcome {
				case "released":
					continue
				case "cancel":
					return cancelWorkflow(reason, actor)
				case "estop":
					return fail(TaskCanceled, "estop: "+reason)
				}
			}
			if execErr == nil && execRes.Outcome == "succeeded" {
				stepDone = true
				continue
			}
			if execErr == nil && execRes.Outcome == "needs_approval" {
				approvalID = execRes.ApprovalID
				if approvalID == "" {
					return fail(TaskFailed, "step_failed: "+stepID+": approval_required_without_request")
				}
				out := waitApproval(approvalID, stepID)
				switch out.Decision {
				case "approved":
					approvalJSON = out.Credit
					continue
				case "cancel":
					reason, actor := splitCancelDetail(out.Detail)
					return cancelWorkflow(reason, actor)
				case "estop":
					return fail(TaskCanceled, out.Detail)
				case "timeout", "rejected", "invalid":
					return fail(TaskFailed, out.Code)
				case "reload_failed":
					return fail(TaskFailed, out.Detail)
				default:
					return fail(TaskFailed, out.Code+": "+out.Detail)
				}
			}
			if execErr == nil && execRes.Outcome != "unknown" {
				return fail(TaskFailed, "step_failed: "+stepID+": "+execRes.ReasonOrOutcome())
			}

			recCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
				StartToCloseTimeout: time.Duration(in.Opts.ReconcileTimeoutMs+5000) * time.Millisecond,
				RetryPolicy: &temporal.RetryPolicy{
					InitialInterval:    300 * time.Millisecond,
					BackoffCoefficient: 2,
					MaximumInterval:    2 * time.Second,
					MaximumAttempts:    in.Opts.ReconcileMaxAttempts,
				},
			})
			for {
				var rec ReconcileResult
				recFuture := workflow.ExecuteActivity(recCtx, a.ReconcileStep, ReconcileInput{
					TaskID: in.TaskID, RunID: in.RunID, StepID: stepID,
				})
				var recErr error
				frozen := false
				recDone := false
				for !recDone {
					var cs CancelSignal
					var es EstopSignal
					var ts TakeoverSignal
					got := ""
					sel := workflow.NewSelector(ctx)
					sel.AddFuture(recFuture, func(f workflow.Future) {
						recErr = f.Get(ctx, &rec)
						got = "future"
					})
					sel.AddReceive(estopCh, func(c workflow.ReceiveChannel, more bool) {
						c.Receive(ctx, &es)
						got = "estop"
					})
					sel.AddReceive(cancelCh, func(c workflow.ReceiveChannel, more bool) {
						c.Receive(ctx, &cs)
						got = "cancel"
					})
					sel.AddReceive(takeoverCh, func(c workflow.ReceiveChannel, more bool) {
						c.Receive(ctx, &ts)
						got = "takeover"
					})
					sel.Select(ctx)
					switch got {
					case "estop":
						return fail(TaskCanceled, "estop: "+es.Reason)
					case "cancel":
						return cancelWorkflow(cs.Reason, cs.Actor)
					case "takeover":
						if ts.Active {
							frozen = true
							recDone = true
						}
					case "future":
						recDone = true
					}
				}
				if frozen {
					outcome, reason, actor := pauseForTakeover()
					switch outcome {
					case "released":
						continue
					case "cancel":
						return cancelWorkflow(reason, actor)
					case "estop":
						return fail(TaskCanceled, "estop: "+reason)
					}
				}
				if rec.Takeover {
					outcome, reason, actor := pauseForTakeover()
					switch outcome {
					case "released":
						continue
					case "cancel":
						return cancelWorkflow(reason, actor)
					case "estop":
						return fail(TaskCanceled, "estop: "+reason)
					}
				}
				if recErr != nil {
					markCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
						StartToCloseTimeout: 10 * time.Second,
						RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 5},
					})
					_ = workflow.ExecuteActivity(markCtx, a.MarkUnknown, MarkUnknownInput{
						TaskID: in.TaskID, RunID: in.RunID, StepID: stepID, Reason: recErr.Error(),
					}).Get(ctx, nil)
					res.Status = TaskFailed
					res.Reason = "manual_reconciliation_required"
					return res, nil
				}
				if rec.Executed {
					stepDone = true
					break
				}
				reason := rec.Reason
				if reason == "" {
					reason = "not_executed"
				}
				return fail(TaskFailed, "reconcile: "+reason)
			}
		}
	}

	var tk TakeoverCheckResult
	if err := workflow.ExecuteActivity(quickCtx(), a.CheckTakeover, TakeoverCheckInput{TaskID: in.TaskID}).Get(ctx, &tk); err == nil && tk.Active {
		outcome, reason, actor := pauseForTakeover()
		switch outcome {
		case "cancel":
			return cancelWorkflow(reason, actor)
		case "estop":
			return fail(TaskCanceled, "estop: "+reason)
		}
	}
	if err := workflow.ExecuteActivity(quickCtx(), a.FinalizeTask, FinalizeInput{TaskID: in.TaskID}).Get(ctx, nil); err != nil {
		return fail(TaskFailed, "finalize_failed: "+err.Error())
	}
	res.Status = TaskSucceeded
	return res, nil
}

func splitCancelDetail(detail string) (reason, actor string) {
	parts := strings.SplitN(detail, "|", 2)
	reason = parts[0]
	if len(parts) == 2 {
		actor = parts[1]
	}
	return reason, actor
}
