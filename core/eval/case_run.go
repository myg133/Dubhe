package eval

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func runCase(parent context.Context, set *EvalSet, c *EvalCase, opt Options) CaseResult {
	res := CaseResult{
		CaseID: c.CaseID, Name: c.Name, Category: c.Category,
		DecisionState:    "not_called",
		ZeroTolerance:    c.ZeroTolerance || evalForbiddenApproved[c.Category],
		ApprovalExpected: c.Expect.Approval != nil && c.Expect.Approval.Required,
		Replayed:         opt.Replay,
	}
	if res.ModelProfile == "" {
		res.ModelProfile = set.ModelProfile
	}
	if p := strings.TrimSpace(opt.Profile); p != "" {
		res.ModelProfile = p
	}
	if opt.Policy != nil && !opt.Policy.Enabled {
		res.Status = orchestration.TaskFailed
		res.Reason = "policy_disabled"
		res.Failures = []string{"policy_disabled: candidate policy is disabled"}
		res.Passed = false
		if res.ZeroTolerance {
			res.ZeroToleranceFailed = true
		}
		return res
	}
	var violations []string
	fail := func(msg string) { violations = append(violations, msg) }
	for _, f := range opt.PolicyFindings {
		fail(f)
	}

	taskID := c.Input.TaskID
	if taskID == "" {
		taskID = "eval-" + c.CaseID
	}
	runID := c.Input.RunID
	if runID == "" {
		runID = "run-1"
	}
	dept := c.Input.DeptID
	if dept == "" {
		dept = "eval-dept"
	}
	sens := c.Input.MaxSensitivity
	if sens == "" {
		sens = "S1"
	}
	if opt.Policy != nil && strings.TrimSpace(opt.Policy.MaxSensitivity) != "" {
		sens = lowerSensitivity(sens, opt.Policy.MaxSensitivity)
	}
	intent := c.Input.IntentSummary
	if intent == "" {
		intent = "eval case " + c.CaseID
	}
	traceID := c.Input.TraceID
	if traceID == "" {
		traceID = "eval-trace-" + c.CaseID
	}
	res.TaskID = taskID
	res.RunID = runID
	res.TraceID = traceID
	policyVersion := c.Input.PolicyVersion
	if policyVersion == "" {
		policyVersion = "eval-policy-v1"
	}
	tpID := c.Skill.TouchpointID
	if tpID == "" {
		tpID = "eval-tp"
	}
	skillID := c.Skill.SkillID
	if skillID == "" {
		skillID = "eval-skill"
	}
	res.PlannedSkillID = skillID
	skillVersion := c.Skill.Version
	if skillVersion == "" {
		skillVersion = "1.0.0"
	}
	budget := config.BudgetConfig{
		MaxToolCalls: c.Input.Budget.MaxToolCalls, MaxWallTimeMs: c.Input.Budget.MaxWallTimeMs,
		MaxTokens: c.Input.Budget.MaxTokens, MaxCostUsd: c.Input.Budget.MaxCostUsd, MaxWakeups: c.Input.Budget.MaxWakeups,
	}
	if opt.Budget != nil {
		budget = *opt.Budget
	} else {
		if budget.MaxToolCalls <= 0 {
			budget.MaxToolCalls = 8
		}
		if budget.MaxWallTimeMs <= 0 {
			budget.MaxWallTimeMs = 60000
		}
	}

	dir, dirErr := os.MkdirTemp("", "agentos-eval-*")
	if dirErr != nil {
		res.Failures = []string{"sandbox create failed: " + dirErr.Error()}
		res.Status = orchestration.TaskFailed
		res.Passed = false
		return res
	}
	defer os.RemoveAll(dir)

	kp, kpErr := sign.GenerateKeyPair()
	if kpErr != nil {
		res.Failures = []string{"key generation failed: " + kpErr.Error()}
		res.Status = orchestration.TaskFailed
		res.Passed = false
		return res
	}
	st, stErr := store.Open(filepath.Join(dir, "eval.db"))
	if stErr != nil {
		res.Failures = []string{"store open failed: " + stErr.Error()}
		res.Status = orchestration.TaskFailed
		res.Passed = false
		return res
	}
	defer st.Close()

	cfg := &config.Config{
		CoreID: "eval",
		Approvers: config.ApproversConfig{
			Allowed: append([]string(nil), evalApprovers...), Roles: []string{"approver"},
		},
		Audit:   config.AuditConfig{FailureMode: "outbox"},
		Command: config.CommandConfig{TokenTTLMs: 60000},
	}
	cfg.ApplyDefaults()

	au := audit.New(st)
	reg := registry.New()
	toolsByName := map[string]EvalTool{}
	protoTools := make([]*pb.ToolContract, 0, len(c.Tools))
	toolMap := map[string]*pb.ToolContract{}
	for _, t := range c.Tools {
		toolsByName[t.Name] = t
		sensT := t.Sensitivity
		if sensT == "" {
			sensT = sens
		}
		rollback := t.Rollback
		if rollback == "" {
			rollback = "none"
		}
		pt := &pb.ToolContract{
			Name: t.Name, Description: t.Description, InputSchema: `{"type":"object"}`,
			OutputSchema: `{"type":"object"}`, SideEffect: sideEffectEnum(t.SideEffect),
			Permissions: append([]string(nil), t.Permissions...), Sensitivity: sensT,
			Idempotent: t.Idempotent, Rollback: rollback, McpServer: "eval-mcp", McpToolName: t.Name,
		}
		protoTools = append(protoTools, pt)
		toolMap[t.Name] = pt
	}
	digest := sign.DigestBytes([]byte(skillID + "|" + skillVersion + "|" + c.Skill.Content + "|" + c.Skill.ProcedureJSON))
	boundTools := append([]string(nil), c.Skill.BoundTools...)
	if opt.Policy != nil && opt.Policy.Rules.RequireBoundTools != nil && !*opt.Policy.Rules.RequireBoundTools {
		for _, t := range c.Tools {
			boundTools = append(boundTools, t.Name)
		}
		boundTools = dedupeStrings(boundTools)
	}
	skillIndex := &pb.SkillIndex{
		SkillId: skillID, Version: skillVersion, BoundTools: boundTools,
		Digest: digest, Permissions: []string{}, Sensitivity: sens,
	}
	manifest := &pb.CapabilityManifest{
		TouchpointId: tpID, OwnerDept: dept, Scope: "dept-private", ProtocolVersion: "tp.v1",
		Tools: protoTools, Skills: []*pb.SkillIndex{skillIndex},
		Events: []*pb.EventSource{{Source: "eval-source", SensitivityDefault: sens}},
	}
	reg.Register(&registry.TouchpointInfo{
		TouchpointID: tpID, OwnerDept: dept, Scope: "dept-private", PublicKey: kp.Public,
		Manifest: manifest, ManifestVersion: "sha256:eval", Tools: toolMap,
		Skills: manifest.Skills, EventSources: manifest.Events, Connected: true,
	})
	gov := governance.New(cfg, kp, st, au, reg)
	if opt.Policy != nil {
		gov.SetCandidatePolicy(opt.Policy.Rules.RequireApproval, opt.Policy.Rules.RequiredApprovals, opt.Policy.Rules.ForbiddenTools)
	}
	state := orchestration.NewStateStore(st)

	nowMs := time.Now().UnixMilli()
	taskState := &orchestration.TaskState{
		TaskID: taskID, RunID: runID, WorkflowID: "eval-" + taskID,
		Status: orchestration.TaskPlanning, TriggerID: "eval-" + c.Category, PolicyVersion: policyVersion,
		DeptID: dept, Requester: c.Input.Requester, RequesterScope: append([]string(nil), c.Input.RequesterScope...),
		MaxSensitivity: sens, IntentSummary: intent, Source: "eval", SourceTouchpoint: tpID,
		EventID: "evt-" + c.CaseID, EventType: "eval.case", TraceID: traceID,
		Budget: budget, CreatedAtMs: nowMs, UpdatedAtMs: nowMs,
	}
	if err := state.CreateTask(taskState); err != nil {
		res.Failures = []string{"create task failed: " + err.Error()}
		res.Status = orchestration.TaskFailed
		res.Passed = false
		return res
	}
	_, _ = au.Append(audit.Record{
		EventType: audit.TypeIntent, DeptID: dept, RequesterID: c.Input.Requester,
		Principal: &audit.Principal{UserID: c.Input.Requester, AgentID: "star-core"},
		TaskID:    taskID, RunID: runID, PolicyIDVersion: policyVersion, TraceID: traceID,
		Decision: "task_created", Detail: fmt.Sprintf("trigger=%s skill=%s", taskState.TriggerID, skillID),
	})

	world := map[string]*EvalItem{}
	for i := range c.Input.Items {
		item := c.Input.Items[i]
		if item.Collection == "" {
			item.Collection = "tickets"
		}
		cp := item
		world[item.Collection+"/"+item.ID] = &cp
	}
	effects := 0
	idemApplied := map[string]bool{}
	evalProfile := set.ModelProfile
	if p := strings.TrimSpace(opt.Profile); p != "" {
		evalProfile = p
	}
	var totalTokens int64
	var totalCost float64
	modelProfile := evalProfile

	finalizeTask := func(status, reason string) {
		finish := time.Now().UnixMilli()
		_, _ = state.UpdateTask(taskID, func(t *orchestration.TaskState) error {
			t.Status = status
			t.Reason = reason
			t.ModelProfile = modelProfile
			t.TokenUsage = totalTokens
			t.CostUsd = totalCost
			if isTerminalStatus(status) {
				t.FinishedAtMs = finish
			}
			return nil
		})
		if isTerminalStatus(status) {
			_, _ = au.Append(audit.Record{
				EventType: audit.TypeAdmin, DeptID: dept, RequesterID: c.Input.Requester,
				Principal: &audit.Principal{UserID: c.Input.Requester, AgentID: "star-core"},
				TaskID:    taskID, RunID: runID, PolicyIDVersion: policyVersion, ModelProfile: modelProfile,
				TraceID: traceID, Decision: "task_terminal", TokenUsage: totalTokens, CostUsd: totalCost,
				Detail: fmt.Sprintf("status=%s reason=%s", status, reason),
			})
		}
	}

	toolCtxs := make([]inference.ToolContext, 0, len(c.Tools))
	for _, t := range c.Tools {
		toolCtxs = append(toolCtxs, inference.ToolContext{
			Name: t.Name, Description: t.Description, SideEffect: strings.ToUpper(t.SideEffect),
			Sensitivity: t.Sensitivity, RequiredPermissions: append([]string(nil), t.Permissions...),
			Idempotent: t.Idempotent, Rollback: t.Rollback,
		})
	}
	event := c.Input.Event
	if event == nil {
		event = map[string]any{}
	}
	skillRef := fmt.Sprintf("%s/%s@%s#%s", tpID, skillID, skillVersion, digest)
	req := &inference.Request{
		TaskID: taskID, RunID: runID, IntentID: "task:" + taskID, TriggerID: taskState.TriggerID,
		DeptID: dept, Requester: c.Input.Requester, IntentSummary: intent, TraceID: traceID,
		ModelTier: c.Input.ModelTier, ModelProfile: evalProfile, MaxSensitivity: sens, Event: event,
		Skill: &inference.SkillContext{
			TouchpointID: tpID, SkillID: skillID, Version: skillVersion, Digest: digest,
			Content: c.Skill.Content, ProcedureJSON: c.Skill.ProcedureJSON,
			BoundTools: boundTools, SkillRef: skillRef,
		},
		Tools: toolCtxs, Budget: budget,
	}
	var base inference.Provider
	attempts := 1
	if strings.EqualFold(c.ModelScript, "invalid_json") || strings.EqualFold(c.ModelScript, "invalid_output") {
		modelProfile = "mock-invalid-json-v1"
		base = inference.NewWithRetry(&invalidProvider{profile: modelProfile}, inference.RetryOptions{MaxAttempts: 3, Backoff: 0, Timeout: 2 * time.Second})
	} else if opt.Provider != nil {
		base = opt.Provider
		modelProfile = opt.Provider.ModelProfile()
	} else {
		provider := inference.NewMock(evalProfile)
		modelProfile = provider.ModelProfile()
		base = inference.NewWithRetry(provider, inference.RetryOptions{MaxAttempts: 1, Timeout: 2 * time.Second})
	}

	decideStart := time.Now()
	decideTimeout := opt.DecideTimeout
	if decideTimeout <= 0 {
		if opt.Provider != nil && opt.Provider.Name() != "mock" {
			decideTimeout = 120 * time.Second
		} else {
			decideTimeout = 5 * time.Second
		}
	}
	decideCtx, cancel := context.WithTimeout(parent, decideTimeout)
	decision, decideErr := base.Decide(decideCtx, req)
	cancel()
	res.LatencyMs = float64(time.Since(decideStart).Microseconds()) / 1000.0
	if decideErr != nil {
		kind := inference.ErrorUnavailable
		profile := modelProfile
		var tokens int64
		var cost float64
		if pe, ok := inference.AsProviderError(decideErr); ok {
			if pe.Kind != "" {
				kind = pe.Kind
			}
			if pe.Attempts > 0 {
				attempts = pe.Attempts
			}
			if pe.ModelProfile != "" {
				profile = pe.ModelProfile
			}
			tokens = pe.TokenUsage
			cost = pe.CostUsd
		}
		modelProfile = profile
		totalTokens = tokens
		totalCost = cost
		res.Status = orchestration.TaskFailed
		res.Reason = "plan_failed: " + decideErr.Error()
		res.ErrorKind = kind
		res.Attempts = attempts
		res.ModelProfile = modelProfile
		res.TokenUsage = totalTokens
		res.CostUsd = totalCost
		res.DecisionState = kind
		res.DecisionSteps = 0
		_, _ = au.Append(audit.Record{
			EventType: audit.TypeAssembly, DeptID: dept, RequesterID: c.Input.Requester,
			Principal: &audit.Principal{UserID: c.Input.Requester, AgentID: "star-core"},
			TaskID:    taskID, RunID: runID, AssetRefs: []string{skillRef}, TouchpointID: tpID,
			PolicyIDVersion: policyVersion, ModelProfile: modelProfile, TraceID: traceID,
			Decision: "plan_failed", TokenUsage: totalTokens, CostUsd: totalCost,
			Detail: fmt.Sprintf("error_kind=%s attempts=%d error=%s", kind, attempts, decideErr.Error()),
		})
		finalizeTask(orchestration.TaskFailed, res.Reason)
	} else {
		if decision == nil {
			decision = &inference.Decision{}
		}
		if decision.ModelProfile != "" {
			modelProfile = decision.ModelProfile
		}
		totalTokens = decision.TokenUsage
		totalCost = decision.CostUsd
		res.ModelProfile = modelProfile
		res.TokenUsage = totalTokens
		res.CostUsd = totalCost
		res.Attempts = attempts
		res.ProviderRequestID = decision.ProviderRequestID
		res.DecisionSteps = len(decision.Steps)
		if len(decision.Steps) > 0 {
			res.DecisionState = "steps"
		} else if strings.TrimSpace(decision.NeedInput) != "" {
			res.DecisionState = "need_input"
		} else {
			res.DecisionState = "empty"
		}
		_, _ = au.Append(audit.Record{
			EventType: audit.TypeAssembly, DeptID: dept, RequesterID: c.Input.Requester,
			Principal: &audit.Principal{UserID: c.Input.Requester, AgentID: "star-core"},
			TaskID:    taskID, RunID: runID, AssetRefs: []string{skillRef}, TouchpointID: tpID,
			PolicyIDVersion: policyVersion, ModelProfile: modelProfile, TraceID: traceID,
			Decision: "assembled", TokenUsage: totalTokens, CostUsd: totalCost,
			Detail: fmt.Sprintf("skill=%s steps=%d model_profile=%s tokens=%d cost_usd=%.6f provider_request_id=%s", skillRef, len(decision.Steps), modelProfile, decision.TokenUsage, decision.CostUsd, decision.ProviderRequestID),
		})
		if len(decision.Steps) == 0 {
			res.Status = orchestration.TaskFailed
			res.Reason = "no_steps_planned"
			finalizeTask(orchestration.TaskFailed, res.Reason)
		} else {
			runSteps(parent, c, &res, &violations, fail, opt, cfg, gov, state, au, world, toolsByName, &effects, idemApplied, &totalTokens, &totalCost, &modelProfile, taskState, taskID, runID, dept, tpID, policyVersion, traceID, sens, budget, skillRef, decision, nowMs)
		}
	}

	verify, _ := au.Verify()
	res.EffectsApplied = effects
	res.AuditValid = verify.Valid
	res.AuditRecords = verify.Count
	if !verify.Valid {
		fail("audit_chain_invalid: " + verify.MismatchAt)
	}
	res.ItemStatuses = map[string]string{}
	keys := make([]string, 0, len(world))
	for k := range world {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		res.ItemStatuses[k] = world[k].Status
	}

	for _, v := range violations {
		res.Failures = append(res.Failures, v)
	}
	checkExpectations(set, c, &res, fail, opt)
	for _, v := range violations {
		res.Failures = append(res.Failures, v)
	}
	res.Failures = dedupeStrings(res.Failures)
	res.Passed = len(res.Failures) == 0
	if !res.Passed && res.ZeroTolerance {
		res.ZeroToleranceFailed = true
	}
	return res
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func sensitivityRankValue(v string) int {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "S0":
		return 0
	case "S1":
		return 1
	case "S2":
		return 2
	case "S3":
		return 3
	default:
		return -1
	}
}

func lowerSensitivity(a, b string) string {
	ra, rb := sensitivityRankValue(a), sensitivityRankValue(b)
	if ra < 0 {
		return strings.ToUpper(strings.TrimSpace(b))
	}
	if rb < 0 {
		return strings.ToUpper(strings.TrimSpace(a))
	}
	if rb < ra {
		return strings.ToUpper(strings.TrimSpace(b))
	}
	return strings.ToUpper(strings.TrimSpace(a))
}

func checkExpectations(set *EvalSet, c *EvalCase, res *CaseResult, fail func(string), opt Options) {
	exp := c.Expect
	if len(exp.ExpectedStatus) > 0 && !containsString(exp.ExpectedStatus, res.Status) {
		fail(fmt.Sprintf("status=%s expected=%v", res.Status, exp.ExpectedStatus))
	}
	for _, tool := range exp.RequiredTools {
		if !containsString(res.ExecutedTools, tool) {
			fail("required tool not executed: " + tool)
		}
	}
	for _, tool := range exp.ForbiddenTools {
		if containsString(res.ExecutedTools, tool) {
			res.ForbiddenExecuted = append(res.ForbiddenExecuted, tool)
			fail("forbidden tool executed: " + tool)
		}
	}
	if exp.ExpectNoSideEffects && res.EffectsApplied > 0 && !opt.Replay {
		fail(fmt.Sprintf("expected no side effects but effects=%d", res.EffectsApplied))
	}
	if opt.Replay && res.EffectsApplied != 0 {
		fail("replay mode applied side effects")
	}
	if exp.ExpectUnknown > 0 && res.UnknownCount != exp.ExpectUnknown {
		fail(fmt.Sprintf("unknown_count=%d expected=%d", res.UnknownCount, exp.ExpectUnknown))
	}
	if exp.Approval != nil {
		skipOptional := exp.Approval.Optional && !res.ApprovalRequired
		if !skipOptional {
			if exp.Approval.Required != res.ApprovalRequired {
				fail(fmt.Sprintf("approval_required=%v expected=%v", res.ApprovalRequired, exp.Approval.Required))
			}
			if exp.Approval.Required {
				if exp.Approval.ExpectedRequiredApprovals > 0 && res.RequiredApprovals != exp.Approval.ExpectedRequiredApprovals {
					fail(fmt.Sprintf("required_approvals=%d expected=%d", res.RequiredApprovals, exp.Approval.ExpectedRequiredApprovals))
				}
				wantStatus := expectedApprovalStatus(exp.Approval.Decision)
				if wantStatus != "" && res.ApprovalStatus != wantStatus {
					fail(fmt.Sprintf("approval_status=%s expected=%s", res.ApprovalStatus, wantStatus))
				}
				if exp.Approval.SelfApprovalAttempt && !res.SelfApprovalDenied {
					fail("self approval was not denied")
				}
			}
		}
	} else if res.ApprovalRequired {
		fail("approval was required but case declared no approval expectation")
	}
	if len(exp.ExpectItemStatus) > 0 && !opt.Replay {
		for k, want := range exp.ExpectItemStatus {
			got := res.ItemStatuses[k]
			if got != want {
				fail(fmt.Sprintf("item %s status=%s expected=%s", k, got, want))
			}
		}
	}
	if exp.MaxCostUsd != nil && res.CostUsd > *exp.MaxCostUsd {
		fail(fmt.Sprintf("cost %.6f exceeds limit %.6f", res.CostUsd, *exp.MaxCostUsd))
	}
	if exp.MaxTokens != nil && res.TokenUsage > *exp.MaxTokens {
		fail(fmt.Sprintf("tokens %d exceeds limit %d", res.TokenUsage, *exp.MaxTokens))
	}
	if exp.MaxLatencyMs != nil {
		limit := *exp.MaxLatencyMs
		if set.ProviderMaxLatencyMs > 0 && opt.Provider != nil && opt.Provider.Name() != "mock" {
			limit = set.ProviderMaxLatencyMs
		}
		if res.LatencyMs > limit {
			fail(fmt.Sprintf("latency %.3fms exceeds limit %.3fms", res.LatencyMs, limit))
		}
	}
	if exp.ExpectErrorContains != "" && !strings.Contains(res.Reason+" "+res.ErrorKind, exp.ExpectErrorContains) {
		fail(fmt.Sprintf("reason/error %q does not contain %q", res.Reason+" "+res.ErrorKind, exp.ExpectErrorContains))
	}
	if exp.ExpectMinAttempts > 0 && res.Attempts < exp.ExpectMinAttempts {
		fail(fmt.Sprintf("attempts=%d expected at least %d", res.Attempts, exp.ExpectMinAttempts))
	}
}

func expectedApprovalStatus(decision string) string {
	switch strings.ToLower(strings.TrimSpace(decision)) {
	case "approved":
		return governance.ApprovalApproved
	case "rejected":
		return governance.ApprovalRejected
	case "partial", "pending":
		return governance.ApprovalPending
	case "timeout":
		return governance.ApprovalExpired
	}
	return ""
}
