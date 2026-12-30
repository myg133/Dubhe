package orchestration

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/shared/anchorloop"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type Orchestrator struct {
	cfg   *config.Config
	state *StateStore
	acts  *Activities
	c     client.Client
	w     worker.Worker
	now   func() time.Time
}

func NewOrchestrator(cfg *config.Config, state *StateStore, acts *Activities) *Orchestrator {
	return &Orchestrator{cfg: cfg, state: state, acts: acts, now: time.Now}
}

func (o *Orchestrator) SetClock(fn func() time.Time) { o.now = fn }

func planActivityTimeoutMs(cfg *config.Config) int64 {
	if cfg != nil && int64(cfg.Inference.TimeoutMs)+5000 > 30000 {
		return int64(cfg.Inference.TimeoutMs) + 5000
	}
	return 30000
}

func loopCommandTimeoutMs(cfg *config.Config) int64 {
	base := int64(0)
	if cfg != nil {
		base = cfg.Command.TimeoutMs
	}
	if base+anchorloop.HardMaxTimeBudgetMs+10000 > 30000 {
		return base + anchorloop.HardMaxTimeBudgetMs + 10000
	}
	return 30000
}

func (o *Orchestrator) Start(ctx context.Context) error {
	deadline := time.Now().Add(20 * time.Second)
	var lastErr error
	for {
		c, err := client.Dial(client.Options{HostPort: o.cfg.Temporal.Address, Namespace: o.cfg.Temporal.Namespace})
		if err == nil {
			o.c = c
			break
		}
		lastErr = err
		if time.Now().After(deadline) {
			return fmt.Errorf("temporal dial %s: %w", o.cfg.Temporal.Address, lastErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	workerOpts := worker.Options{}
	version := strings.TrimSpace(o.cfg.Temporal.WorkerVersion)
	if version != "" {
		deployment := strings.TrimSpace(o.cfg.Temporal.DeploymentName)
		if deployment == "" {
			deployment = "agent-os-core"
		}
		fullVersion := deployment + "." + version
		workerOpts.DeploymentOptions = worker.DeploymentOptions{
			UseVersioning:             true,
			Version:                   fullVersion,
			DefaultVersioningBehavior: workflow.VersioningBehaviorPinned,
		}
	}
	w := worker.New(o.c, o.cfg.Temporal.TaskQueue, workerOpts)
	w.RegisterWorkflow(TaskWorkflow)
	w.RegisterActivity(o.acts)
	if err := w.Start(); err != nil {
		return fmt.Errorf("temporal worker start: %w", err)
	}
	o.w = w
	log.Printf("[orchestration] temporal worker started (task queue=%s, address=%s)", o.cfg.Temporal.TaskQueue, o.cfg.Temporal.Address)
	return nil
}

func (o *Orchestrator) Stop() {
	if o.w != nil {
		o.w.Stop()
	}
	if o.c != nil {
		o.c.Close()
	}
}

func (o *Orchestrator) StartTask(ctx context.Context, req funnel.TaskStartRequest) (string, error) {
	if err := config.ValidateCredential(req.IntentSummary); err != nil {
		return "", fmt.Errorf("intent summary rejected by content policy: %w", err)
	}
	if o.c == nil {
		return "", errors.New("orchestrator not started")
	}
	healthCtx, healthCancel := context.WithTimeout(ctx, 2*time.Second)
	if _, healthErr := o.c.WorkflowService().GetSystemInfo(healthCtx, &workflowservice.GetSystemInfoRequest{}); healthErr != nil {
		healthCancel()
		return "", fmt.Errorf("temporal unavailable: %w", healthErr)
	}
	if _, healthErr := o.c.WorkflowService().DescribeNamespace(healthCtx, &workflowservice.DescribeNamespaceRequest{Namespace: o.cfg.Temporal.Namespace}); healthErr != nil {
		healthCancel()
		return "", fmt.Errorf("temporal namespace %s unavailable: %w", o.cfg.Temporal.Namespace, healthErr)
	}
	healthCancel()
	taskID := "task-" + uuid.NewString()[:12]
	runID := "run-1"
	wfID := "wf-" + taskID
	nowMs := o.now().UnixMilli()
	task := &TaskState{
		TaskID: taskID, RunID: runID, WorkflowID: wfID, Status: TaskReceived,
		TriggerID: req.TriggerID, PolicyVersion: req.PolicyVersion,
		DeptID: req.DeptID, GoalID: req.GoalID, Requester: req.Requester,
		RequesterScope: append([]string(nil), req.RequesterScope...),
		MaxSensitivity: req.MaxSensitivity,
		IntentSummary:  req.IntentSummary,
		ConversationID: req.ConversationID,
		Source:         req.Source, SourceTouchpoint: req.SourceTouchpoint,
		EventID: req.EventID, EventType: req.EventType, EventCursor: req.EventCursor,
		DedupKey: req.DedupKey, TraceID: req.TraceID,
		ModelTier:   req.ModelTier,
		Budget:      req.Budget,
		Steps:       []*StepState{},
		ApprovalIDs: []string{},
		ReceiptIDs:  []string{},
		CreatedAtMs: nowMs, UpdatedAtMs: nowMs,
		Federation: req.Federation,
	}
	if err := o.state.CreateTask(task); err != nil {
		return "", err
	}
	in := TaskWorkflowInput{
		TaskID: taskID,
		RunID:  runID,
		Trigger: TriggerInput{
			TriggerID: req.TriggerID, PolicyVersion: req.PolicyVersion,
			DeptID: req.DeptID, Requester: req.Requester,
			RequesterScope:   append([]string(nil), req.RequesterScope...),
			MaxSensitivity:   req.MaxSensitivity,
			SourceTouchpoint: req.SourceTouchpoint, Source: req.Source,
			EventID: req.EventID, EventType: req.EventType, EventCursor: req.EventCursor,
			DedupKey: req.DedupKey, TraceID: req.TraceID,
			IntentSummary: req.IntentSummary, TargetSkill: req.TargetSkill, SkillVersion: req.SkillVersion,
			ModelTier: req.ModelTier, Budget: req.Budget, EventContext: req.EventContext,
			OccurredAtMs: req.OccurredAtMs,
		},
		Opts: WorkflowOpts{
			CommandTimeoutMs:     o.cfg.Command.TimeoutMs,
			CommandMaxAttempts:   o.cfg.Command.MaxAttempts,
			ReconcileTimeoutMs:   o.cfg.Command.TimeoutMs,
			ReconcileMaxAttempts: o.cfg.Command.ReconcileAttempts,
			ApprovalTimeoutMs:    o.cfg.ApprovalSLA(),
			PlanTimeoutMs:        planActivityTimeoutMs(o.cfg),
			LoopCommandTimeoutMs: loopCommandTimeoutMs(o.cfg),
			BudgetMode:           o.cfg.Budgets.OnExceeded,
			BudgetTimeoutMs:      o.cfg.Budgets.ExtensionTimeoutMs,
		},
	}
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := o.c.ExecuteWorkflow(wctx, client.StartWorkflowOptions{
		ID:        wfID,
		TaskQueue: o.cfg.Temporal.TaskQueue,
	}, TaskWorkflow, in)
	if err != nil {
		_, _ = o.state.UpdateTask(taskID, func(t *TaskState) error {
			t.Status = TaskFailed
			t.Reason = "workflow_start_failed: " + err.Error()
			t.FinishedAtMs = o.now().UnixMilli()
			return nil
		})
		return "", fmt.Errorf("start workflow: %w", err)
	}
	return taskID, nil
}

func (o *Orchestrator) SignalApproval(ctx context.Context, taskID string, sig ApprovalSignal) error {
	if o.c == nil {
		return errors.New("orchestrator not started")
	}
	task, ok, err := o.state.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task %s not found", taskID)
	}
	return o.c.SignalWorkflow(ctx, task.WorkflowID, "", SignalApproval, sig)
}

func (o *Orchestrator) SignalEstop(ctx context.Context, taskID string, sig EstopSignal) error {
	if o.c == nil {
		return errors.New("orchestrator not started")
	}
	task, ok, err := o.state.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task %s not found", taskID)
	}
	return o.c.SignalWorkflow(ctx, task.WorkflowID, "", SignalEstop, sig)
}

func (o *Orchestrator) SignalBudget(ctx context.Context, taskID string, sig BudgetSignal) error {
	if o.c == nil {
		return errors.New("orchestrator not started")
	}
	task, ok, err := o.state.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task %s not found", taskID)
	}
	return o.c.SignalWorkflow(ctx, task.WorkflowID, "", SignalBudget, sig)
}

func (o *Orchestrator) SignalInput(ctx context.Context, taskID, text, actor string) error {
	if o.c == nil {
		return errors.New("orchestrator not started")
	}
	task, ok, err := o.state.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task %s not found", taskID)
	}
	return o.c.SignalWorkflow(ctx, task.WorkflowID, "", SignalInput, InputSignal{Text: text, Actor: actor})
}

func (o *Orchestrator) SignalTakeover(ctx context.Context, taskID string, sig TakeoverSignal) error {
	if o.c == nil {
		return errors.New("orchestrator not started")
	}
	task, ok, err := o.state.GetTask(taskID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("task %s not found", taskID)
	}
	if task.WorkflowID == "" || task.IsTerminal() {
		return nil
	}
	return o.c.SignalWorkflow(ctx, task.WorkflowID, "", SignalTakeover, sig)
}

func (o *Orchestrator) HandleApprovalRequest(tpID string, req *pb.ApprovalRequest) {
	if req == nil {
		return
	}
	task, ok, err := o.state.GetTask(req.TaskId)
	if err != nil || !ok {
		log.Printf("[orchestration] approval request for unknown task %s", req.TaskId)
		return
	}
	rec, err := o.acts.Gov.CreateApprovalFromPEPForTrigger(tpID, req, task.Requester, task.DeptID, task.PolicyVersion, task.TraceID, task.TriggerID)
	if err != nil {
		log.Printf("[orchestration] create approval from pep request failed: %v", err)
		return
	}
	_ = o.acts.Gov.AttachApprovalFederation(rec.ApprovalID, TaskCorrelation(task), TaskOriginRef(task))
	_, err = o.state.UpdateTask(task.TaskID, func(t *TaskState) error {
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
	if err != nil {
		log.Printf("[orchestration] attach pep approval to task failed: %v", err)
	}
}

func (o *Orchestrator) RequestCancel(ctx context.Context, taskID, actor, reason string) (string, error) {
	if actor == "" {
		actor = "operator"
	}
	if reason == "" {
		reason = "cancel_requested"
	}
	if err := config.ValidateCredential(reason); err != nil {
		return "", fmt.Errorf("cancel reason rejected by content policy: %w", err)
	}
	task, ok, err := o.state.GetTask(taskID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("task %s not found", taskID)
	}
	if task.IsTerminal() {
		return task.Status, nil
	}
	task, err = o.state.UpdateTask(taskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		t.Status = TaskCanceling
		t.Reason = "cancel_requested: " + reason
		return nil
	})
	if err != nil {
		return "", err
	}
	_, _ = o.acts.Gov.CancelOpenApprovalsForTask(taskID, "task cancel: "+reason)
	_, _ = o.acts.Audit.Append(audit.Record{
		EventType: audit.TypeAdmin, DeptID: task.DeptID, RequesterID: actor, Principal: &audit.Principal{UserID: actor, AgentID: "star-core"},
		TaskID: task.TaskID, RunID: task.RunID, TraceID: task.TraceID,
		CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
		Decision: "task_canceling", Detail: "reason=" + reason,
	})
	if o.c != nil && task.WorkflowID != "" {
		if err := o.c.SignalWorkflow(ctx, task.WorkflowID, "", SignalCancel, CancelSignal{Reason: reason, Actor: actor}); err != nil {
			return task.Status, err
		}
	}
	return task.Status, nil
}

func (o *Orchestrator) CancelTask(ctx context.Context, taskID, actor, reason string) (string, error) {
	return o.RequestCancel(ctx, taskID, actor, reason)
}

func (o *Orchestrator) NotifyEstop(ctx context.Context, scope, target, reason string) int {
	if err := config.ValidateCredential(reason); err != nil {
		return 0
	}
	if o.c == nil {
		return 0
	}
	tasks, err := o.state.ListTasks()
	if err != nil {
		return 0
	}
	sent := 0
	for _, t := range tasks {
		if t.IsTerminal() || t.WorkflowID == "" {
			continue
		}
		match := false
		switch scope {
		case "global":
			match = true
		case "dept":
			match = t.DeptID == target
		case "task":
			match = t.TaskID == target
		case "touchpoint":
			if t.SourceTouchpoint == target {
				match = true
			}
			for _, st := range t.Steps {
				if st.TouchpointID == target {
					match = true
				}
			}
		}
		if !match {
			continue
		}
		if err := o.c.SignalWorkflow(ctx, t.WorkflowID, "", SignalEstop, EstopSignal{Scope: scope, Target: target, Reason: reason}); err != nil {
			log.Printf("[orchestration] signal estop to %s: %v", t.TaskID, err)
			continue
		}
		sent++
	}
	return sent
}
