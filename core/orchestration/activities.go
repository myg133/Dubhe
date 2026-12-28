package orchestration

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"google.golang.org/protobuf/proto"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/contextasm"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/memory"
	"agentos/core/objectstore"
	"agentos/core/registry"
	"agentos/core/situation"
	"agentos/core/store"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func storeUnmarshal(raw []byte, m proto.Message) error { return store.UnmarshalProto(raw, m) }

func inferenceProviderName(p inference.Provider) string {
	if p == nil {
		return "unknown"
	}
	if name := strings.TrimSpace(p.Name()); name != "" {
		return name
	}
	return "unknown"
}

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

type CreateApprovalInput struct {
	TaskID      string                    `json:"task_id"`
	RunID       string                    `json:"run_id"`
	StepID      string                    `json:"step_id"`
	Requirement ApprovalRequirementOutput `json:"requirement"`
}

type CreateApprovalResult struct {
	ApprovalID string `json:"approval_id"`
}

type StepPrepareInput struct {
	TaskID       string `json:"task_id"`
	RunID        string `json:"run_id"`
	StepID       string `json:"step_id"`
	ApprovalJSON []byte `json:"approval_json,omitempty"`
	ApprovalID   string `json:"approval_id,omitempty"`
}

type ReloadSkillInput struct {
	TaskID   string `json:"task_id"`
	RunID    string `json:"run_id"`
	SkillRef string `json:"skill_ref"`
}

type ReloadSkillResult struct {
	SkillRef     string `json:"skill_ref"`
	Version      string `json:"version"`
	IsHistorical bool   `json:"is_historical"`
	Digest       string `json:"digest"`
}

type StepExecuteInput struct {
	TaskID       string `json:"task_id"`
	RunID        string `json:"run_id"`
	StepID       string `json:"step_id"`
	ApprovalJSON []byte `json:"approval_json,omitempty"`
	ApprovalID   string `json:"approval_id,omitempty"`
}

type ReconcileInput struct {
	TaskID string `json:"task_id"`
	RunID  string `json:"run_id"`
	StepID string `json:"step_id"`
}

type MarkUnknownInput struct {
	TaskID string `json:"task_id"`
	RunID  string `json:"run_id"`
	StepID string `json:"step_id"`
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
		Decision:        "task_reconciled",
		TokenUsage:      task.TokenUsage,
		CostUsd:         task.CostUsd,
		Detail:          fmt.Sprintf("steps=%d receipts=%d manifest=%s", len(task.Steps), len(task.ReceiptIDs), manifestID(task)),
	})
	a.recordTerminalMemory(task)
	return nil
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
		Decision:        "unknown_manual_queue",
		TokenUsage:      task.TokenUsage,
		CostUsd:         task.CostUsd,
		Detail:          in.Reason,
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

func (a *Activities) PreparePlan(ctx context.Context, in TaskWorkflowInput) (out PlanResult, retErr error) {
	planMode := "unknown"
	planOutcome := "failed"
	planRecorded := false
	recordPlan := func() {
		if planRecorded {
			return
		}
		planRecorded = true
		obs.Default().Counter("agentos.plan.outcomes", map[string]string{"planning_mode": planMode, "outcome": planOutcome}, 1)
	}
	defer recordPlan()
	task, ok, err := a.State.GetTask(in.TaskID)
	if err != nil {
		return out, err
	}
	if !ok {
		return out, fmt.Errorf("task %s not found", in.TaskID)
	}
	tr := in.Trigger
	traceID := task.TraceID
	var contextBundle *contextasm.Bundle
	if a.Assembler != nil {
		bundle, berr := a.Assembler.Assemble(ctx, task.TaskID, contextasm.Caller{
			Subject: task.Requester, DeptID: task.DeptID, MaxSensitivity: task.MaxSensitivity,
			Roles: nil, Scope: task.RequesterScope,
		}, contextasm.Query{Text: task.IntentSummary})
		if berr != nil {
			return out, fmt.Errorf("context assembly: %w", berr)
		}
		contextBundle = &bundle
	}

	ownerTP, idx, found := a.Reg.FindSkill(tr.SourceTouchpoint, tr.TargetSkill)
	if !found {
		ownerTP, idx, found = a.Reg.FindSkill("", tr.TargetSkill)
	}
	if !found {
		obs.Default().Counter("agentos.quality.intent_skill_match", map[string]string{"channel": "trigger", "result": "mismatch"}, 1)
		return out, fmt.Errorf("skill_not_registered: %s", tr.TargetSkill)
	}
	if a.Reg.IsQuarantined(ownerTP) {
		return out, temporal.NewNonRetryableApplicationError("touchpoint_quarantined: "+ownerTP, "touchpoint_quarantined", nil)
	}
	pub, err := a.Reg.PublicKey(ownerTP)
	if err != nil {
		return out, err
	}
	version := tr.SkillVersion
	if version == "" {
		version = idx.Version
	}

	summary, err := a.GW.DescribeSkill(ctx, ownerTP, tr.TargetSkill, version, traceID)
	if err != nil {
		return out, fmt.Errorf("describe_skill: %w", err)
	}
	if err := sign.VerifySkillSummary(pub, summary); err != nil {
		return out, fmt.Errorf("describe_skill signature: %w", err)
	}
	if !summary.Found {
		obs.Default().Counter("agentos.quality.intent_skill_match", map[string]string{"channel": "trigger", "result": "mismatch"}, 1)
		return out, fmt.Errorf("skill not found on touchpoint: %s@%s (%s)", tr.TargetSkill, version, summary.Error)
	}
	if summary.SkillId != tr.TargetSkill || summary.Version != version {
		obs.Default().Counter("agentos.quality.intent_skill_match", map[string]string{"channel": "trigger", "result": "mismatch"}, 1)
		return out, fmt.Errorf("skill summary mismatch: got %s@%s want %s@%s", summary.SkillId, summary.Version, tr.TargetSkill, version)
	}
	if summary.Version == idx.Version && summary.Digest != idx.Digest {
		return out, fmt.Errorf("skill digest differs from runtime registry index: %s vs %s", summary.Digest, idx.Digest)
	}
	if tr.TargetSkill == "" {
		obs.Default().Counter("agentos.quality.intent_skill_match", map[string]string{"channel": "trigger", "result": "unresolved"}, 1)
	} else {
		obs.Default().Counter("agentos.quality.intent_skill_match", map[string]string{"channel": "trigger", "result": "matched"}, 1)
	}

	doc, err := a.GW.FetchSkill(ctx, ownerTP, tr.TargetSkill, summary.Version, summary.Digest, traceID)
	if err != nil {
		return out, fmt.Errorf("fetch_skill: %w", err)
	}
	if err := verifySkillDocument(pub, doc); err != nil {
		return out, fmt.Errorf("fetch_skill verify: %w", err)
	}
	if doc.SkillId != summary.SkillId || doc.Version != summary.Version || doc.Digest != summary.Digest {
		return out, fmt.Errorf("skill document does not match summary")
	}
	docTools := map[string]bool{}
	for _, t := range doc.Tools {
		docTools[t.Name] = true
	}
	sumTools := map[string]bool{}
	for _, t := range summary.BoundTools {
		sumTools[t] = true
	}
	if len(docTools) != len(sumTools) {
		return out, fmt.Errorf("skill document bound tools mismatch summary")
	}
	for t := range sumTools {
		if !docTools[t] {
			return out, fmt.Errorf("skill document missing bound tool %s", t)
		}
	}

	skillBoundSet := map[string]bool{}
	for _, t := range summary.BoundTools {
		skillBoundSet[t] = true
	}
	toolNames := make([]string, 0, len(summary.BoundTools))
	toolNames = append(toolNames, summary.BoundTools...)
	requireBound := true
	if a.Gov != nil {
		requireBound = a.Gov.RequireBoundToolsFor(tr.TriggerID)
	}
	if !requireBound {
		if info, ok := a.Reg.Get(ownerTP); ok && info != nil {
			for name := range info.Tools {
				toolNames = append(toolNames, name)
			}
		}
		toolNames = dedupeToolNames(toolNames)
	}
	sort.Strings(toolNames)
	candidateTotal := len(toolNames)
	maxCandidateTools := config.DefaultMaxCandidateTools
	if a.Cfg != nil {
		maxCandidateTools = a.Cfg.EffectiveMaxCandidateTools()
	}
	candidateLimit := maxCandidateTools
	candidateTrimmed := 0
	if maxCandidateTools > 0 {
		if requireBound && candidateTotal > maxCandidateTools {
			planMode = "skill"
			planOutcome = "guardrail"
			return out, a.planGuardrailError(task, traceID, fmt.Sprintf("plan_guardrail_exceeded: candidate_tools=%d max_candidate_tools=%d", candidateTotal, maxCandidateTools))
		}
		toolNames, candidateTrimmed = contextasm.SelectCandidateTools(toolNames, maxCandidateTools)
	} else {
		candidateLimit = 0
	}
	toolCtxs := make([]inference.ToolContext, 0, len(toolNames))
	toolDigests := map[string]string{}
	pinnedToolVersions := make([]contextasm.PinnedToolVersion, 0, len(toolNames))
	for _, tn := range toolNames {
		owner, tc, ok := a.Reg.FindToolOn(ownerTP, tn)
		if !ok {
			return out, fmt.Errorf("bound_tool_missing: %s", tn)
		}
		if owner != ownerTP {
			return out, fmt.Errorf("bound tool %s belongs to %s not %s (skill cannot escalate across touchpoints)", tn, owner, ownerTP)
		}
		d := registry.ToolSchemaDigest(tc)
		toolDigests[tn] = d
		pinnedToolVersions = append(pinnedToolVersions, contextasm.PinnedToolVersion{
			Name: tc.Name, ToolVersion: tc.ToolVersion, SchemaDigest: d,
		})
		toolCtxs = append(toolCtxs, inference.ToolContext{
			Name: tc.Name, Description: tc.Description, SideEffect: tc.SideEffect.String(),
			Sensitivity: tc.Sensitivity, RequiredPermissions: tc.Permissions,
			Idempotent: tc.Idempotent, Rollback: tc.Rollback,
		})
	}
	skillRef := fmt.Sprintf("%s/%s@%s#%s", ownerTP, summary.SkillId, summary.Version, summary.Digest)
	baseProfile := a.Inf.ModelProfile()
	runtimeProfile := baseProfile
	if a.RuntimeModelProfile != nil {
		if p := strings.TrimSpace(a.RuntimeModelProfile()); p != "" {
			runtimeProfile = p
		}
	}
	runtimeTier := tr.ModelTier
	if a.RuntimeModelTier != nil {
		if tier := strings.TrimSpace(a.RuntimeModelTier()); tier != "" {
			runtimeTier = tier
		}
	}

	req := &inference.Request{
		TaskID: task.TaskID, RunID: task.RunID, IntentID: "task:" + task.TaskID,
		TriggerID: tr.TriggerID, DeptID: task.DeptID, Requester: task.Requester,
		IntentSummary: task.IntentSummary, TraceID: traceID, ModelTier: runtimeTier,
		ModelProfile: runtimeProfile, MaxSensitivity: task.MaxSensitivity, Event: tr.EventContext,
		Skill: &inference.SkillContext{
			TouchpointID: ownerTP, SkillID: summary.SkillId, Version: summary.Version, Digest: summary.Digest,
			Content: doc.Content, ProcedureJSON: doc.ProcedureJson, BoundTools: append([]string(nil), toolNames...),
			SkillRef: skillRef, IsHistorical: doc.IsHistorical,
		},
		Tools:      toolCtxs,
		Budget:     task.Budget,
		UserInputs: append([]string(nil), task.UserInputs...),
	}
	if a.StreamDisplay != nil {
		taskID := task.TaskID
		req.StreamDisplay = func(delta string) { a.StreamDisplay(taskID, delta) }
	}
	guardedReq, contentGuard := inference.GuardedRequest(req)
	planReq := guardedReq
	if inferenceProviderName(a.Inf) == "mock" {
		planReq = req
	}
	planStart := time.Now()
	planCtx, planSpan := obs.StartSpan(obs.ContextWithTraceID(ctx, traceID), "core.plan.decide", "core.orchestration", map[string]string{
		"task_id": task.TaskID, "model_tier": runtimeTier, "provider": inferenceProviderName(a.Inf),
	})
	decision, err := a.Inf.Decide(planCtx, planReq)
	if err != nil {
		kind := inference.ErrorUnavailable
		attempts := 1
		var addTokens int64
		var addCost float64
		var statusCode int
		var errorCode string
		var retryAfterMs int64
		var providerRequestID string
		profile := runtimeProfile
		if pe, ok := inference.AsProviderError(err); ok {
			if pe.Kind != "" {
				kind = pe.Kind
			}
			if pe.Attempts > 0 {
				attempts = pe.Attempts
			}
			addTokens = pe.TokenUsage
			addCost = pe.CostUsd
			statusCode = pe.StatusCode
			errorCode = pe.ErrorCode
			retryAfterMs = pe.RetryAfterMs
			providerRequestID = pe.RequestID
			if pe.ModelProfile != "" && runtimeProfile == baseProfile {
				profile = pe.ModelProfile
			}
		}
		provider := inferenceProviderName(a.Inf)
		planSpan.SetAttr("outcome", "error")
		planSpan.SetAttr("error_kind", kind)
		planSpan.SetAttr("attempts", fmt.Sprint(attempts))
		planSpan.SetAttr("model_profile", profile)
		if statusCode != 0 {
			planSpan.SetAttr("status_code", fmt.Sprint(statusCode))
		}
		if errorCode != "" {
			planSpan.SetAttr("error_code", errorCode)
		}
		if providerRequestID != "" {
			planSpan.SetAttr("provider_request_id", providerRequestID)
		}
		planSpan.End("error")
		recorder := obs.Default()
		recorder.Counter("agentos.inference.decisions", map[string]string{"provider": provider, "model_profile": profile, "outcome": "error", "error_kind": kind}, 1)
		recorder.Observe("agentos.inference.latency_ms", map[string]string{"provider": provider, "outcome": "error"}, float64(time.Since(planStart).Microseconds())/1000.0)
		if addTokens > 0 {
			recorder.Counter("agentos.inference.tokens", map[string]string{"provider": provider}, addTokens)
		}
		if addCost > 0 {
			recorder.GaugeAdd("agentos.inference.cost_usd", map[string]string{"provider": provider}, addCost)
		}
		failedTokens := task.TokenUsage + addTokens
		failedCost := task.CostUsd + addCost
		_, _ = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
			t.ModelProfile = profile
			t.ModelTier = runtimeTier
			t.TokenUsage = failedTokens
			t.CostUsd = failedCost
			return nil
		})
		_, _ = a.Audit.Append(audit.Record{
			EventType:       audit.TypeAssembly,
			DeptID:          task.DeptID,
			RequesterID:     task.Requester,
			Principal:       &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
			TaskID:          task.TaskID,
			RunID:           task.RunID,
			AssetRefs:       []string{skillRef},
			TouchpointID:    ownerTP,
			PolicyIDVersion: task.PolicyVersion,
			ModelProfile:    profile,
			TraceID:         traceID,
			Decision:        "plan_failed",
			TokenUsage:      failedTokens,
			CostUsd:         failedCost,
			Detail: fmt.Sprintf("error_kind=%s attempts=%d provider=%s status=%d error_code=%s retry_after_ms=%d provider_request_id=%s error=%s",
				kind, attempts, provider, statusCode, errorCode, retryAfterMs, providerRequestID, err.Error()),
		})
		if kind == inference.ErrorInvalidOutput || kind == inference.ErrorInvalidRequest || kind == inference.ErrorNotConfigured || kind == inference.ErrorNotImplemented || kind == inference.ErrorSensitivityExceeded || kind == inference.ErrorDLPBlocked {
			return out, temporal.NewNonRetryableApplicationError(fmt.Sprintf("inference %s: %s", kind, err.Error()), "model_"+kind, err)
		}
		return out, fmt.Errorf("inference: %w", err)
	}
	provider := inferenceProviderName(a.Inf)
	decisionProfile := decision.ModelProfile
	if decisionProfile == "" {
		decisionProfile = runtimeProfile
	}
	planSpan.SetAttr("outcome", "ok")
	planSpan.SetAttr("model_profile", decisionProfile)
	planSpan.SetAttr("tokens", fmt.Sprint(decision.TokenUsage))
	planSpan.SetAttr("cost_usd", fmt.Sprintf("%.6f", decision.CostUsd))
	if decision.ProviderRequestID != "" {
		planSpan.SetAttr("provider_request_id", decision.ProviderRequestID)
	}
	planSpan.End("ok")
	recorder := obs.Default()
	recorder.Counter("agentos.inference.decisions", map[string]string{"provider": provider, "model_profile": decisionProfile, "outcome": "ok"}, 1)
	recorder.Observe("agentos.inference.latency_ms", map[string]string{"provider": provider, "outcome": "ok"}, float64(time.Since(planStart).Microseconds())/1000.0)
	if decision.TokenUsage > 0 {
		recorder.Counter("agentos.inference.tokens", map[string]string{"provider": provider}, decision.TokenUsage)
	}
	if decision.CostUsd > 0 {
		recorder.GaugeAdd("agentos.inference.cost_usd", map[string]string{"provider": provider}, decision.CostUsd)
	}
	usageTokens := task.TokenUsage + decision.TokenUsage
	usageCost := task.CostUsd + decision.CostUsd
	if err := a.Gov.CheckUsageBudget(task.Budget, usageTokens, usageCost); err != nil {
		_, uerr := a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
			t.ModelSummary = decision.Summary
			t.ModelProfile = decisionProfile
			t.ModelTier = runtimeTier
			t.TokenUsage = usageTokens
			t.CostUsd = usageCost
			return nil
		})
		if uerr != nil {
			return out, uerr
		}
		_, _ = a.Audit.Append(audit.Record{
			EventType: audit.TypeAssembly, DeptID: task.DeptID, RequesterID: task.Requester,
			Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
			TaskID:    task.TaskID, RunID: task.RunID, PolicyIDVersion: task.PolicyVersion,
			ModelProfile: decisionProfile, TraceID: traceID, Decision: "budget_exceeded",
			TokenUsage: usageTokens, CostUsd: usageCost, Detail: err.Error(),
		})
		return out, temporal.NewNonRetryableApplicationError(err.Error(), "budget_exceeded", err)
	}
	if decision.NeedInput != "" {
		_, err = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
			t.ModelSummary = decision.Summary
			t.ModelProfile = decisionProfile
			t.ModelTier = runtimeTier
			t.TokenUsage = usageTokens
			t.CostUsd = usageCost
			return nil
		})
		if err != nil {
			return out, err
		}
		_, _ = a.Audit.Append(audit.Record{
			EventType: audit.TypeAssembly, DeptID: task.DeptID, RequesterID: task.Requester,
			Principal: &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
			TaskID:    task.TaskID, RunID: task.RunID, PolicyIDVersion: task.PolicyVersion,
			ModelProfile: decisionProfile, TraceID: traceID, Decision: "need_input",
			TokenUsage: usageTokens, CostUsd: usageCost,
			Detail: "need_input=" + decision.NeedInput,
		})
		planOutcome = "need_input"
		out = PlanResult{ModelProfile: decisionProfile, Summary: decision.Summary, NeedInput: decision.NeedInput}
		return out, nil
	}
	if len(decision.Steps) == 0 {
		return out, errors.New("inference returned no steps")
	}
	boundSet := map[string]bool{}
	for _, t := range toolNames {
		boundSet[t] = true
	}
	planningMode := "skill"
	if !requireBound {
		planningMode = "adhoc"
	}
	for _, s := range decision.Steps {
		if !skillBoundSet[s.ToolName] {
			planningMode = "adhoc"
		}
	}
	planMode = planningMode
	maxSteps := config.DefaultMaxPlanSteps
	if a.Cfg != nil {
		maxSteps = a.Cfg.EffectiveMaxPlanSteps()
	}
	if maxSteps > 0 && len(decision.Steps) > maxSteps {
		planOutcome = "guardrail"
		return out, a.planGuardrailError(task, traceID, fmt.Sprintf("plan_guardrail_exceeded: steps=%d max_steps=%d planning_mode=%s", len(decision.Steps), maxSteps, planningMode))
	}
	planSteps := make([]PlanStep, 0, len(decision.Steps))
	stepStates := make([]*StepState, 0, len(decision.Steps))
	stepIDs := make([]string, 0, len(decision.Steps))
	for i, s := range decision.Steps {
		if !boundSet[s.ToolName] {
			if requireBound {
				return out, fmt.Errorf("decision step %d uses tool %s not bound to skill", i+1, s.ToolName)
			}
			return out, fmt.Errorf("decision step %d uses tool %s not available on touchpoint %s", i+1, s.ToolName, ownerTP)
		}
		owner, tc, ok := a.Reg.FindToolOn(ownerTP, s.ToolName)
		if !ok || owner != ownerTP {
			return out, fmt.Errorf("decision step %d tool %s not available on touchpoint %s", i+1, s.ToolName, ownerTP)
		}
		if s.Params == nil {
			s.Params = map[string]any{}
		}
		paramsJSON, err := json.Marshal(s.Params)
		if err != nil {
			return out, err
		}
		stepID := fmt.Sprintf("step-%d", i+1)
		stepIDs = append(stepIDs, stepID)
		planSteps = append(planSteps, PlanStep{
			StepID: stepID, ToolName: s.ToolName, ParamsJSON: paramsJSON, Reason: s.Reason, ExpectedImpact: s.ExpectedImpact,
		})
		stepStates = append(stepStates, &StepState{
			StepID: stepID, Index: i, ToolName: s.ToolName, Params: paramsJSON,
			PlanReason: s.Reason, ExpectedImpact: s.ExpectedImpact,
			TouchpointID: ownerTP, SideEffect: tc.SideEffect.String(), Status: StepPending,
		})
	}

	modelProfile := decision.ModelProfile
	if modelProfile == "" {
		modelProfile = runtimeProfile
	}
	pinnedVersions := &contextasm.PinnedVersions{
		SkillRef: skillRef, SkillID: summary.SkillId, SkillVersion: summary.Version, SkillDigest: summary.Digest,
		Tools: pinnedToolVersions, ModelTier: runtimeTier, ModelProfile: modelProfile, PolicyVersion: task.PolicyVersion,
	}
	if contextBundle != nil {
		contextBundle.PinnedVersions = pinnedVersions
		contextBundle.CandidateToolCount = candidateTotal
		contextBundle.CandidateToolLimit = candidateLimit
		contextBundle.CandidateToolsTrimmed = candidateTrimmed
	}
	manifest := &Manifest{
		ManifestID:     "man-" + uuid.NewString()[:12],
		TaskID:         task.TaskID,
		RunID:          task.RunID,
		DeptID:         task.DeptID,
		Requester:      task.Requester,
		CreatedAtMs:    a.nowMs(),
		TriggerSource:  fmt.Sprintf("trigger:%s@%s", tr.TriggerID, tr.PolicyVersion),
		IntentSummary:  task.IntentSummary,
		ActiveSkillRef: skillRef,
		Refs: []ManifestRef{{
			Type: "skill_package", SkillRef: skillRef, Version: summary.Version, Digest: summary.Digest,
			Source: "touchpoint_skill", Reason: "trigger target_skill", Signature: "verified",
		}},
		ToolSchemaDigests:     toolDigests,
		ModelProfile:          modelProfile,
		ModelTier:             runtimeTier,
		PolicyDecision:        "allowed",
		PolicyVersion:         task.PolicyVersion,
		ApprovalTickets:       []string{},
		Budget:                task.Budget,
		StepIDs:               stepIDs,
		Context:               contextBundle,
		PinnedVersions:        pinnedVersions,
		PlanningMode:          planningMode,
		CandidateToolCount:    candidateTotal,
		CandidateToolLimit:    candidateLimit,
		CandidateToolsTrimmed: candidateTrimmed,
		ContentGuard:          contentGuard,
	}
	manifest.ManifestHash = manifestHash(manifest)
	if a.Objects != nil {
		rawManifest, merr := json.Marshal(manifest)
		if merr != nil {
			return out, merr
		}
		if _, perr := a.Objects.Put(obs.ContextWithTraceID(ctx, traceID), rawManifest); perr != nil {
			return out, fmt.Errorf("manifest archive: %w", perr)
		}
	}

	_, err = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
		t.Status = TaskRunning
		t.SkillRef = skillRef
		t.ModelProfile = modelProfile
		t.ModelTier = runtimeTier
		t.ModelSummary = decision.Summary
		t.TokenUsage = usageTokens
		t.CostUsd = usageCost
		t.Steps = stepStates
		t.Manifest = manifest
		return nil
	})
	if err != nil {
		return out, err
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType:       audit.TypeAssembly,
		DeptID:          task.DeptID,
		RequesterID:     task.Requester,
		Principal:       &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID:          task.TaskID,
		RunID:           task.RunID,
		AssetRefs:       []string{skillRef},
		TouchpointID:    ownerTP,
		PolicyIDVersion: task.PolicyVersion,
		ModelProfile:    modelProfile,
		TraceID:         traceID,
		Decision:        "assembled",
		TokenUsage:      usageTokens,
		CostUsd:         usageCost,
		Detail: fmt.Sprintf("manifest=%s manifest_hash=%s skill=%s steps=%d tokens=%d cost_usd=%.6f model_profile=%s provider_request_id=%s decision=%s context_cache_key=%s memory_refs=%d planning_mode=%s candidate_tools=%d candidate_tool_limit=%d candidate_tools_trimmed=%d external_sources=%d",
			manifest.ManifestID, manifest.ManifestHash, skillRef, len(stepStates), decision.TokenUsage, decision.CostUsd, decisionProfile, decision.ProviderRequestID, decision.Summary, contextCacheKey(manifest), contextMemoryRefs(manifest), planningMode, candidateTotal, candidateLimit, candidateTrimmed, len(contentGuard.Sources)),
	})

	planOutcome = "ok"
	out = PlanResult{SkillRef: skillRef, ModelProfile: modelProfile, Summary: decision.Summary, Steps: planSteps}
	return out, nil
}

func (a *Activities) planGuardrailError(task *TaskState, traceID, detail string) error {
	if a != nil && a.Audit != nil && task != nil {
		_, _ = a.Audit.Append(audit.Record{
			EventType:       audit.TypeAssembly,
			DeptID:          task.DeptID,
			RequesterID:     task.Requester,
			Principal:       &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
			TaskID:          task.TaskID,
			RunID:           task.RunID,
			PolicyIDVersion: task.PolicyVersion,
			ModelProfile:    task.ModelProfile,
			TraceID:         traceID,
			Decision:        "plan_rejected",
			Detail:          detail,
		})
	}
	return temporal.NewNonRetryableApplicationError(detail, "plan_guardrail_exceeded", errors.New(detail))
}

func (a *Activities) ReloadSkill(ctx context.Context, in ReloadSkillInput) (ReloadSkillResult, error) {
	var out ReloadSkillResult
	task, ok, err := a.State.GetTask(in.TaskID)
	if err != nil {
		return out, err
	}
	if !ok {
		return out, fmt.Errorf("task %s not found", in.TaskID)
	}
	tpID, skillID, version, digest, err := parseSkillRef(in.SkillRef)
	if err != nil {
		return out, err
	}
	pub, err := a.Reg.PublicKey(tpID)
	if err != nil {
		return out, err
	}
	doc, err := a.GW.FetchSkill(ctx, tpID, skillID, version, digest, task.TraceID)
	if err != nil {
		return out, fmt.Errorf("fetch skill %s: %w", in.SkillRef, err)
	}
	if err := verifySkillDocument(pub, doc); err != nil {
		return out, fmt.Errorf("verify skill %s: %w", in.SkillRef, err)
	}
	if doc.SkillId != skillID || doc.Version != version || doc.Digest != digest {
		return out, fmt.Errorf("skill %s changed since approval (got %s@%s#%s); re-assembly required", in.SkillRef, doc.SkillId, doc.Version, doc.Digest)
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType:    audit.TypeAssembly,
		DeptID:       task.DeptID,
		RequesterID:  task.Requester,
		Principal:    &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID:       task.TaskID,
		RunID:        task.RunID,
		AssetRefs:    []string{in.SkillRef},
		TouchpointID: tpID,
		TraceID:      task.TraceID,
		Decision:     "skill_reloaded",
		Detail:       fmt.Sprintf("skill_ref=%s historical=%v digest=%s", in.SkillRef, doc.IsHistorical, doc.Digest),
	})
	out = ReloadSkillResult{SkillRef: in.SkillRef, Version: doc.Version, IsHistorical: doc.IsHistorical, Digest: doc.Digest}
	return out, nil
}

func decodeApproval(raw []byte) (*pb.ApprovalCredential, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	c := &pb.ApprovalCredential{}
	if err := storeUnmarshal(raw, c); err != nil {
		return nil, err
	}
	return c, nil
}

func dedupeToolNames(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, name := range in {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func (a *Activities) stepInput(task *TaskState, step *StepState, approval *pb.ApprovalCredential) governance.StepInput {
	return governance.StepInput{
		TriggerID: task.TriggerID,
		TaskID:    task.TaskID, RunID: task.RunID, StepID: step.StepID,
		TouchpointID: step.TouchpointID, ToolName: step.ToolName, Params: []byte(step.Params),
		Requester: task.Requester, DeptID: task.DeptID, RequesterScope: task.RequesterScope,
		MaxSensitivity: task.MaxSensitivity, Approval: approval,
		Budget: task.Budget, UsedToolCalls: task.UsedToolCalls, TaskStartedAtMs: task.CreatedAtMs,
		UsedTokens: task.TokenUsage, UsedCostUsd: task.CostUsd,
		PolicyVersion: task.PolicyVersion, TraceID: task.TraceID,
	}
}

func (a *Activities) PrepareStep(ctx context.Context, in StepPrepareInput) (StepPrepareResult, error) {
	var out StepPrepareResult
	task, step, err := a.loadTaskStep(in.TaskID, in.StepID)
	if err != nil {
		return out, err
	}
	approval, err := decodeApproval(in.ApprovalJSON)
	if err != nil {
		return out, fmt.Errorf("invalid approval credential: %w", err)
	}
	plan, err := a.Gov.PrepareStep(a.stepInput(task, step, approval))
	if err != nil {
		if _, ok := governance.IsGateCode(err, "budget_exceeded"); ok {
			return out, temporal.NewNonRetryableApplicationError(err.Error(), "budget_exceeded", err)
		}
		return out, err
	}
	if plan.NeedsApproval && a.Cfg.Approval.Mode == "pep" {
		plan.NeedsApproval = false
	}
	if plan.NeedsApproval {
		_, err = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
			if t.IsTerminal() {
				return nil
			}
			t.Status = TaskWaitingApproval
			if st := t.FindStep(in.StepID); st != nil {
				st.Status = StepWaitingApproval
				st.ArgsDigest = plan.ArgsDigest
				st.IdempotencyKey = plan.IdempotencyKey
				st.TouchpointID = plan.TouchpointID
				if in.ApprovalID != "" {
					st.ApprovalID = in.ApprovalID
				}
			}
			return nil
		})
		if err != nil {
			return out, err
		}
		req := plan.ApprovalRequirement
		out = StepPrepareResult{
			NeedsApproval: true,
			Requirement: &ApprovalRequirementOutput{
				ToolName: req.ToolName, ArgsDigest: req.ArgsDigest, IdempotencyKey: req.IdempotencyKey,
				SideEffect: req.SideEffect, RequiredApprovals: req.RequiredApprovals, Risk: req.Risk,
				Summary: req.Summary, Rollback: req.Rollback,
			},
			ArgsDigest: plan.ArgsDigest, IdempotencyKey: plan.IdempotencyKey, TouchpointID: plan.TouchpointID,
		}
		return out, nil
	}
	_, err = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		if t.Status == TaskWaitingApproval {
			t.Status = TaskRunning
		}
		if st := t.FindStep(in.StepID); st != nil {
			st.Status = StepPending
			st.ArgsDigest = plan.ArgsDigest
			st.IdempotencyKey = plan.IdempotencyKey
			st.TouchpointID = plan.TouchpointID
			if in.ApprovalID != "" {
				st.ApprovalID = in.ApprovalID
			}
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	out = StepPrepareResult{NeedsApproval: false, ArgsDigest: plan.ArgsDigest, IdempotencyKey: plan.IdempotencyKey, TouchpointID: plan.TouchpointID}
	return out, nil
}

func (a *Activities) CreateApproval(ctx context.Context, in CreateApprovalInput) (CreateApprovalResult, error) {
	var out CreateApprovalResult
	task, step, err := a.loadTaskStep(in.TaskID, in.StepID)
	if err != nil {
		return out, err
	}
	req := &governance.ApprovalRequirement{
		ToolName: in.Requirement.ToolName, ArgsDigest: in.Requirement.ArgsDigest, IdempotencyKey: in.Requirement.IdempotencyKey,
		SideEffect: in.Requirement.SideEffect, RequiredApprovals: in.Requirement.RequiredApprovals,
		Risk: in.Requirement.Risk, Summary: in.Requirement.Summary, Rollback: in.Requirement.Rollback,
	}
	rec, err := a.Gov.CreateApproval(task.TaskID, task.RunID, step.StepID, step.TouchpointID, task.Requester, task.DeptID, task.PolicyVersion, task.TraceID, req)
	if err != nil {
		return out, err
	}
	_, err = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		t.Status = TaskWaitingApproval
		t.ApprovalIDs = appendUnique(t.ApprovalIDs, rec.ApprovalID)
		if st := t.FindStep(in.StepID); st != nil {
			st.Status = StepWaitingApproval
			st.ApprovalID = rec.ApprovalID
		}
		if t.Manifest != nil {
			t.Manifest.ApprovalTickets = appendUnique(t.Manifest.ApprovalTickets, rec.ApprovalID)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	out.ApprovalID = rec.ApprovalID
	return out, nil
}

func (a *Activities) ExecuteStep(ctx context.Context, in StepExecuteInput) (out StepExecResult, retErr error) {
	stepStart := time.Now()
	metricTool := "unknown"
	metricTouchpoint := "unknown"
	var stepSpan *obs.SpanHandle
	defer func() {
		outcome := out.Outcome
		if outcome == "" {
			outcome = "error"
		}
		labels := map[string]string{"tool": metricTool, "touchpoint": metricTouchpoint, "outcome": outcome}
		rec := obs.Default()
		rec.Counter("agentos.steps.outcome", labels, 1)
		rec.Observe("agentos.step.duration_ms", map[string]string{"tool": metricTool, "outcome": outcome}, float64(time.Since(stepStart).Microseconds())/1000.0)
		if outcome != "succeeded" && outcome != "needs_approval" && outcome != "takeover" {
			class := toolFailureClass(outcome, out.Decision, out.Reason, retErr)
			rec.Counter("agentos.tool.failures", map[string]string{"touchpoint": metricTouchpoint, "tool": metricTool, "reason_class": class}, 1)
		}
		if stepSpan != nil {
			stepSpan.SetAttr("outcome", outcome)
			status := "ok"
			if outcome != "succeeded" {
				status = "error"
			}
			stepSpan.End(status)
		}
	}()
	task, step, err := a.loadTaskStep(in.TaskID, in.StepID)
	if err != nil {
		return out, err
	}
	if step.ToolName != "" {
		metricTool = step.ToolName
	}
	if step.TouchpointID != "" {
		metricTouchpoint = step.TouchpointID
	}
	stepCtx, stepSpanHandle := obs.StartSpan(obs.ContextWithTraceID(ctx, task.TraceID), "core.step.execute", "core.orchestration", map[string]string{
		"task_id": task.TaskID, "step_id": step.StepID, "tool_name": metricTool,
	})
	stepSpan = stepSpanHandle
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
		metricTouchpoint = plan.TouchpointID
		if stepSpan != nil {
			stepSpan.SetAttr("touchpoint", plan.TouchpointID)
		}
	}
	if step.ToolName != "" {
		metricTool = step.ToolName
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
		DeadlineMs:     nowMs + a.Cfg.Command.TimeoutMs,
		TraceId:        task.TraceID,
		ToolName:       step.ToolName,
		SkillRef:       task.SkillRef,
	}
	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(a.Cfg.Command.TimeoutMs)*time.Millisecond)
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
		ApprovalTicketID: in.ApprovalID,
		ModelProfile:     task.ModelProfile,
		TraceID:          task.TraceID,
		Detail:           fmt.Sprintf("outcome=%s side_effect=%v idempotent_replay=%v reason=%s", receipt.Outcome, receipt.SideEffect, receipt.IdempotentReplay, receipt.Reason),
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
			Detail:           "receipt signature, args_digest, idempotency_key and task/run/step binding verified",
		})
	}

	_, err = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
		if st := t.FindStep(in.StepID); st != nil {
			st.ReceiptID = receipt.ReceiptId
			st.Decision = receipt.Decision
			st.Outcome = receipt.Outcome
			st.Reason = receipt.Reason
			st.IdempotentReplay = receipt.IdempotentReplay
			st.ArgsDigest = receipt.ArgsDigest
			if receipt.Outcome == "succeeded" {
				st.Status = StepSucceeded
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
		})
		out = ReconcileResult{NotExecuted: true, Reason: "not_executed"}
		return out, nil
	default:
		return out, fmt.Errorf("reconcile: unknown reconcile_status %q", receipt.ReconcileStatus)
	}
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

func verifySkillDocument(pub ed25519.PublicKey, doc *pb.SkillDocument) error {
	if doc == nil {
		return errors.New("empty skill document")
	}
	if err := sign.VerifySkillDocument(pub, doc); err != nil {
		return err
	}
	if !doc.Found {
		return fmt.Errorf("skill document not found: %s", doc.Error)
	}

	computed := sign.PackageDigest(doc.FileDigests)
	if computed != doc.Digest {
		return fmt.Errorf("skill digest mismatch: computed %s got %s", computed, doc.Digest)
	}
	foundMain := false
	for _, f := range doc.FileDigests {
		if f.Path == "SKILL.md" {
			foundMain = true
			if got := sign.FileSHA256Hex([]byte(doc.Content)); got != f.Sha256 || int64(len([]byte(doc.Content))) != f.Size {
				return errors.New("SKILL.md content does not match file digest")
			}
		}
	}
	if !foundMain {
		return errors.New("skill package missing SKILL.md digest")
	}
	return nil
}

func parseSkillRef(ref string) (tpID, skillID, version, digest string, err error) {
	slash := strings.Index(ref, "/")
	at := strings.LastIndex(ref, "@")
	hash := strings.LastIndex(ref, "#")
	if slash <= 0 || at <= slash || hash <= at {
		return "", "", "", "", fmt.Errorf("invalid skill ref %q (want touchpoint/skill@version#digest)", ref)
	}
	return ref[:slash], ref[slash+1 : at], ref[at+1 : hash], ref[hash+1:], nil
}

func contextCacheKey(m *Manifest) string {
	if m == nil || m.Context == nil {
		return ""
	}
	return m.Context.CacheKey
}

func contextMemoryRefs(m *Manifest) int {
	if m == nil || m.Context == nil {
		return 0
	}
	return len(m.Context.MemoryRefs)
}

func manifestHash(m *Manifest) string {
	c := *m
	c.ManifestHash = ""
	d, _ := sign.DigestValue(&c)
	return d
}

func manifestID(t *TaskState) string {
	if t.Manifest == nil {
		return ""
	}
	return t.Manifest.ManifestID
}

func appendUnique(list []string, v string) []string {
	if v == "" {
		return list
	}
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}
