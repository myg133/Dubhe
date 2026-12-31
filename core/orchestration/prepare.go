package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/contextasm"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/registry"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func inferenceProviderName(p inference.Provider) string {
	if p == nil {
		return "unknown"
	}
	if name := strings.TrimSpace(p.Name()); name != "" {
		return name
	}
	return "unknown"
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
			CorrelationID:   TaskCorrelation(task),
			OriginTaskRef:   TaskOriginRef(task),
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
			CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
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
			CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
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
		CorrelationID:   TaskCorrelation(task),
		OriginTaskRef:   TaskOriginRef(task),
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
			CorrelationID:   TaskCorrelation(task),
			OriginTaskRef:   TaskOriginRef(task),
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
		EventType:     audit.TypeAssembly,
		DeptID:        task.DeptID,
		RequesterID:   task.Requester,
		Principal:     &audit.Principal{UserID: task.Requester, AgentID: "star-core"},
		TaskID:        task.TaskID,
		RunID:         task.RunID,
		AssetRefs:     []string{in.SkillRef},
		TouchpointID:  tpID,
		TraceID:       task.TraceID,
		CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
		Decision: "skill_reloaded",
		Detail:   fmt.Sprintf("skill_ref=%s historical=%v digest=%s", in.SkillRef, doc.IsHistorical, doc.Digest),
	})
	out = ReloadSkillResult{SkillRef: in.SkillRef, Version: doc.Version, IsHistorical: doc.IsHistorical, Digest: doc.Digest}
	return out, nil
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

func (a *Activities) applyStepReferences(task *TaskState, step *StepState) (*StepState, error) {
	resolved, changed, err := resolveStepReferences(step.Params, task, step)
	if err != nil {
		return nil, fmt.Errorf("step_reference_invalid: %w", err)
	}
	if !changed {
		return step, nil
	}
	if _, err := a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
		if st := t.FindStep(step.StepID); st != nil {
			st.Params = resolved
		}
		return nil
	}); err != nil {
		return nil, err
	}
	cp := *step
	cp.Params = resolved
	return &cp, nil
}

func (a *Activities) loadTaskStepForPrepare(taskID, stepID string) (*TaskState, *StepState, error) {
	task, step, err := a.loadTaskStep(taskID, stepID)
	if err != nil {
		return nil, nil, err
	}
	step, err = a.applyStepReferences(task, step)
	if err != nil {
		return nil, nil, err
	}
	return task, step, nil
}

func (a *Activities) PrepareStep(ctx context.Context, in StepPrepareInput) (StepPrepareResult, error) {
	var out StepPrepareResult
	task, step, err := a.loadTaskStepForPrepare(in.TaskID, in.StepID)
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
				ExecutionMode: req.ExecutionMode, BoundedSummary: req.BoundedSummary,
				SamplingRate: req.SamplingRate, S3Excluded: req.S3Excluded,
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
	ToolName          string  `json:"tool_name"`
	ArgsDigest        string  `json:"args_digest"`
	IdempotencyKey    string  `json:"idempotency_key"`
	SideEffect        string  `json:"side_effect"`
	RequiredApprovals int     `json:"required_approvals"`
	Risk              string  `json:"risk"`
	Summary           string  `json:"summary"`
	Rollback          string  `json:"rollback"`
	ExecutionMode     string  `json:"execution_mode,omitempty"`
	BoundedSummary    string  `json:"bounded_summary,omitempty"`
	SamplingRate      float64 `json:"sampling_rate,omitempty"`
	S3Excluded        bool    `json:"s3_excluded,omitempty"`
}
