package orchestration

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/contextasm"
	"agentos/core/evidence"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/memory"
	"agentos/core/objectstore"
	"agentos/core/registry"
	"agentos/core/situation"
	"agentos/core/store"
	"agentos/shared/obs"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func storeUnmarshal(raw []byte, m proto.Message) error { return store.UnmarshalProto(raw, m) }

type GatewayPort interface {
	DescribeSkill(ctx context.Context, tpID, skillID, version, traceID string) (*pb.SkillSummary, error)
	FetchSkill(ctx context.Context, tpID, skillID, version, expectedDigest, traceID string) (*pb.SkillDocument, error)
	SendCommandAndWaitReceipt(ctx context.Context, cmd *pb.Command) (*pb.Receipt, error)
}

type Activities struct {
	Cfg                 *config.Config
	State               *StateStore
	Reg                 *registry.Registry
	GW                  GatewayPort
	Gov                 *governance.Governance
	Inf                 inference.Provider
	Audit               *audit.Logger
	Now                 func() time.Time
	Situation           *situation.Service
	Memory              *memory.Service
	Assembler           *contextasm.Assembler
	Objects             objectstore.Store
	Evidence            *evidence.Service
	RuntimeModelProfile func() string
	RuntimeModelTier    func() string
	StreamDisplay       func(taskID, delta string)

	breakerOnce sync.Once
	breaker     *CircuitBreaker
}

func (a *Activities) circuitBreaker() *CircuitBreaker {
	a.breakerOnce.Do(func() {
		var cfg config.CircuitBreakerConfig
		if a.Cfg != nil {
			cfg = a.Cfg.Resilience.CircuitBreaker
		}
		a.breaker = NewCircuitBreaker(cfg)
	})
	return a.breaker
}

func (a *Activities) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Activities) nowMs() int64 { return a.now().UnixMilli() }

type SetStatusInput struct {
	TaskID string `json:"task_id"`
	Status string `json:"status"`
}

type FailTaskInput struct {
	TaskID string `json:"task_id"`
	RunID  string `json:"run_id"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

type FinalizeInput struct {
	TaskID string `json:"task_id"`
}

func (a *Activities) SetTaskStatus(ctx context.Context, in SetStatusInput) error {
	_, err := a.State.UpdateTask(in.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		t.Status = in.Status
		return nil
	})
	return err
}

func (a *Activities) FailTask(ctx context.Context, in FailTaskInput) error {
	status := in.Status
	if status == "" {
		status = TaskFailed
	}
	if strings.Contains(strings.ToLower(in.Reason), "estop") {
		status = TaskCanceled
	}
	var task *TaskState
	var err error
	var changed bool
	task, err = a.State.UpdateTask(in.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		changed = true
		t.Status = status
		t.Reason = in.Reason
		t.FinishedAtMs = a.nowMs()
		return nil
	})
	if err != nil {
		return err
	}
	if changed && task != nil {
		nowMs := a.nowMs()
		rec := obs.Default()
		rec.Counter("agentos.tasks.terminal", map[string]string{"status": status}, 1)
		if task.CreatedAtMs > 0 && nowMs >= task.CreatedAtMs {
			rec.Observe("agentos.task.duration_ms", map[string]string{"status": status}, float64(nowMs-task.CreatedAtMs))
		}
		rec.Log("info", "core.orchestration", "task_terminal", map[string]any{
			"trace_id": task.TraceID, "task_id": task.TaskID, "status": status, "event_type": "admin",
		})
	}
	_, _ = a.Gov.CancelOpenApprovalsForTask(in.TaskID, "task terminal: "+in.Reason)
	var assetRefs []string
	if task.SkillRef != "" {
		assetRefs = []string{task.SkillRef}
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType:       audit.TypeAdmin,
		DeptID:          task.DeptID,
		RequesterID:     task.Requester,
		Principal:       &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID:          task.TaskID,
		RunID:           task.RunID,
		AssetRefs:       assetRefs,
		PolicyIDVersion: task.PolicyVersion,
		ModelProfile:    task.ModelProfile,
		TraceID:         task.TraceID,
		CorrelationID:   TaskCorrelation(task),
		OriginTaskRef:   TaskOriginRef(task),
		Decision:        "task_terminal",
		TokenUsage:      task.TokenUsage,
		CostUsd:         task.CostUsd,
		Detail:          fmt.Sprintf("status=%s reason=%s", status, in.Reason),
	})
	a.recordTerminalMemory(task)
	return nil
}

func (a *Activities) FinalizeTask(ctx context.Context, in FinalizeInput) error {
	var task *TaskState
	var err error
	var changed bool
	task, err = a.State.UpdateTask(in.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		for _, st := range t.Steps {
			if st.Status != StepSucceeded {
				return fmt.Errorf("step %s not succeeded (status=%s)", st.StepID, st.Status)
			}
		}
		changed = true
		t.Status = TaskSucceeded
		t.Reason = ""
		t.Reconciled = true
		t.FinishedAtMs = a.nowMs()
		return nil
	})
	if err != nil {
		return err
	}
	if changed && task != nil {
		nowMs := a.nowMs()
		rec := obs.Default()
		rec.Counter("agentos.tasks.terminal", map[string]string{"status": TaskSucceeded}, 1)
		if task.CreatedAtMs > 0 && nowMs >= task.CreatedAtMs {
			rec.Observe("agentos.task.duration_ms", map[string]string{"status": TaskSucceeded}, float64(nowMs-task.CreatedAtMs))
		}
		rec.Log("info", "core.orchestration", "task_terminal", map[string]any{
			"trace_id": task.TraceID, "task_id": task.TaskID, "status": TaskSucceeded, "event_type": "reconcile",
		})
	}
	var assetRefs []string
	if task.SkillRef != "" {
		assetRefs = []string{task.SkillRef}
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType:       audit.TypeReconcile,
		DeptID:          task.DeptID,
		RequesterID:     task.Requester,
		Principal:       &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID:          task.TaskID,
		RunID:           task.RunID,
		AssetRefs:       assetRefs,
		PolicyIDVersion: task.PolicyVersion,
		ModelProfile:    task.ModelProfile,
		TraceID:         task.TraceID,
		CorrelationID:   TaskCorrelation(task),
		OriginTaskRef:   TaskOriginRef(task),
		Decision:        "task_reconciled",
		TokenUsage:      task.TokenUsage,
		CostUsd:         task.CostUsd,
		Detail:          fmt.Sprintf("steps=%d receipts=%d manifest=%s", len(task.Steps), len(task.ReceiptIDs), manifestID(task)),
	})
	a.recordTerminalMemory(task)
	return nil
}

func RecordTaskTerminal(a *Activities, task *TaskState) {
	if a != nil {
		a.recordTerminalMemory(task)
	}
}

func (a *Activities) recordTerminalMemory(task *TaskState) {
	if a == nil || a.Memory == nil || task == nil || !task.IsTerminal() {
		return
	}
	steps := make([]memory.EpisodicStep, 0, len(task.Steps))
	for _, st := range task.Steps {
		if st == nil {
			continue
		}
		steps = append(steps, memory.EpisodicStep{
			StepID: st.StepID, ToolName: st.ToolName, Status: st.Status,
			Outcome: st.Outcome, ApprovalID: st.ApprovalID, ReceiptID: st.ReceiptID,
		})
	}
	in := memory.EpisodicInput{
		TaskID: task.TaskID, RunID: task.RunID, DeptID: task.DeptID, Requester: task.Requester,
		Status: task.Status, Reason: task.Reason, IntentSummary: task.IntentSummary,
		SkillRef: task.SkillRef, ModelSummary: task.ModelSummary, TriggerID: task.TriggerID,
		PolicyVersion: task.PolicyVersion, TraceID: task.TraceID,
		ApprovalIDs: append([]string(nil), task.ApprovalIDs...),
		ReceiptIDs:  append([]string(nil), task.ReceiptIDs...),
		Steps:       steps, Sensitivity: task.MaxSensitivity,
		CreatedAtMs: task.CreatedAtMs, FinishedAtMs: task.FinishedAtMs,
	}
	if task.Manifest != nil {
		in.ManifestID = task.Manifest.ManifestID
		in.ManifestHash = task.Manifest.ManifestHash
	}
	_, _ = a.Memory.RecordTaskTerminal(in)
}

func (a *Activities) loadTaskStep(taskID, stepID string) (*TaskState, *StepState, error) {
	task, ok, err := a.State.GetTask(taskID)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, fmt.Errorf("task %s not found", taskID)
	}
	step := task.FindStep(stepID)
	if step == nil {
		return nil, nil, fmt.Errorf("step %s not found in task %s", stepID, taskID)
	}
	return task, step, nil
}
