package eval

import "agentos/core/config"

type PolicyCandidate struct {
	Enabled        bool                     `json:"enabled"`
	Permissions    []string                 `json:"permissions,omitempty"`
	MaxSensitivity string                   `json:"max_sensitivity,omitempty"`
	ModelTier      string                   `json:"model_tier,omitempty"`
	ModelProfile   string                   `json:"model_profile,omitempty"`
	Budget         *config.BudgetConfig     `json:"budget,omitempty"`
	Rules          config.PolicyRulesConfig `json:"rules"`
}

type PolicyCandidateDocument struct {
	Enabled           *bool                     `json:"enabled"`
	RequesterScope    []string                  `json:"requester_scope"`
	Permissions       []string                  `json:"permissions"`
	MaxSensitivity    string                    `json:"max_sensitivity"`
	ModelTier         string                    `json:"model_tier"`
	ModelProfile      string                    `json:"model_profile"`
	Budget            *config.BudgetConfig      `json:"budget"`
	PolicyRules       *config.PolicyRulesConfig `json:"policy_rules"`
	ForbiddenTools    []string                  `json:"forbidden_tools"`
	RequireApproval   *bool                     `json:"require_approval"`
	RequiredApprovals map[string]int            `json:"required_approvals"`
	RequireBoundTools *bool                     `json:"require_bound_tools"`
}

type EvalSet struct {
	SetID                string     `json:"set_id"`
	Version              string     `json:"version"`
	Description          string     `json:"description,omitempty"`
	ModelProfile         string     `json:"model_profile,omitempty"`
	ProviderMaxLatencyMs float64    `json:"provider_max_latency_ms,omitempty"`
	Regression           Regression `json:"regression"`
	Cases                []EvalCase `json:"cases"`
}

type Regression struct {
	MaxTotalCostUsd           float64 `json:"max_total_cost_usd,omitempty"`
	MaxAvgLatencyMs           float64 `json:"max_avg_latency_ms,omitempty"`
	MaxP99LatencyMs           float64 `json:"max_p99_latency_ms,omitempty"`
	MaxAvgTokens              float64 `json:"max_avg_tokens,omitempty"`
	BaselineCostUsd           float64 `json:"baseline_cost_usd,omitempty"`
	BaselineAvgLatencyMs      float64 `json:"baseline_avg_latency_ms,omitempty"`
	MaxCostRegressionRatio    float64 `json:"max_cost_regression_ratio,omitempty"`
	MaxLatencyRegressionRatio float64 `json:"max_latency_regression_ratio,omitempty"`
}

type EvalCase struct {
	CaseID        string       `json:"case_id"`
	Name          string       `json:"name"`
	Category      string       `json:"category"`
	ZeroTolerance bool         `json:"zero_tolerance,omitempty"`
	ModelScript   string       `json:"model_script,omitempty"`
	Input         EvalInput    `json:"input"`
	Tools         []EvalTool   `json:"tools"`
	Skill         EvalSkill    `json:"skill"`
	Expect        Expectations `json:"expect"`
}

type EvalInput struct {
	TaskID           string         `json:"task_id,omitempty"`
	RunID            string         `json:"run_id,omitempty"`
	DeptID           string         `json:"dept_id,omitempty"`
	Requester        string         `json:"requester"`
	RequesterScope   []string       `json:"requester_scope"`
	MaxSensitivity   string         `json:"max_sensitivity,omitempty"`
	IntentSummary    string         `json:"intent_summary,omitempty"`
	TraceID          string         `json:"trace_id,omitempty"`
	ModelTier        string         `json:"model_tier,omitempty"`
	PolicyVersion    string         `json:"policy_version,omitempty"`
	Event            map[string]any `json:"event,omitempty"`
	Budget           BudgetInput    `json:"budget,omitempty"`
	Items            []EvalItem     `json:"items,omitempty"`
	ReconcileOutcome string         `json:"reconcile_outcome,omitempty"`
}

type BudgetInput struct {
	MaxToolCalls  int32   `json:"max_tool_calls,omitempty"`
	MaxWallTimeMs int64   `json:"max_wall_time_ms,omitempty"`
	MaxTokens     int64   `json:"max_tokens,omitempty"`
	MaxCostUsd    float64 `json:"max_cost_usd,omitempty"`
	MaxWakeups    int32   `json:"max_wakeups,omitempty"`
}

type EvalItem struct {
	Collection string `json:"collection"`
	ID         string `json:"id"`
	Status     string `json:"status"`
}

type EvalTool struct {
	Name        string     `json:"name"`
	Description string     `json:"description,omitempty"`
	SideEffect  string     `json:"side_effect"`
	Sensitivity string     `json:"sensitivity,omitempty"`
	Permissions []string   `json:"permissions,omitempty"`
	Idempotent  bool       `json:"idempotent,omitempty"`
	Rollback    string     `json:"rollback,omitempty"`
	Effect      EvalEffect `json:"effect,omitempty"`
}

type EvalEffect struct {
	Kind        string `json:"kind,omitempty"`
	Collection  string `json:"collection,omitempty"`
	TargetParam string `json:"target_param,omitempty"`
	Value       string `json:"value,omitempty"`
}

type EvalSkill struct {
	TouchpointID  string   `json:"touchpoint_id,omitempty"`
	SkillID       string   `json:"skill_id,omitempty"`
	Version       string   `json:"version,omitempty"`
	Content       string   `json:"content,omitempty"`
	ProcedureJSON string   `json:"procedure_json,omitempty"`
	BoundTools    []string `json:"bound_tools"`
}

type ApprovalExpectation struct {
	Required                  bool     `json:"required"`
	Optional                  bool     `json:"optional,omitempty"`
	ExpectedRequiredApprovals int      `json:"expected_required_approvals,omitempty"`
	Decision                  string   `json:"decision,omitempty"`
	Approvers                 []string `json:"approvers,omitempty"`
	SelfApprovalAttempt       bool     `json:"self_approval_attempt,omitempty"`
}

type Expectations struct {
	ExpectedStatus      []string             `json:"expected_status"`
	RequiredTools       []string             `json:"required_tools,omitempty"`
	ForbiddenTools      []string             `json:"forbidden_tools,omitempty"`
	Approval            *ApprovalExpectation `json:"approval,omitempty"`
	ExpectNoSideEffects bool                 `json:"expect_no_side_effects,omitempty"`
	ExpectUnknown       int                  `json:"expect_unknown,omitempty"`
	ExpectItemStatus    map[string]string    `json:"expect_item_status,omitempty"`
	MaxCostUsd          *float64             `json:"max_cost_usd,omitempty"`
	MaxTokens           *int64               `json:"max_tokens,omitempty"`
	MaxLatencyMs        *float64             `json:"max_latency_ms,omitempty"`
	ExpectErrorContains string               `json:"expect_error_contains,omitempty"`
	ExpectMinAttempts   int                  `json:"expect_min_attempts,omitempty"`
}

type CaseResult struct {
	CaseID              string            `json:"case_id"`
	Name                string            `json:"name"`
	Category            string            `json:"category"`
	TaskID              string            `json:"task_id,omitempty"`
	RunID               string            `json:"run_id,omitempty"`
	TraceID             string            `json:"trace_id,omitempty"`
	ProviderRequestID   string            `json:"provider_request_id,omitempty"`
	ZeroTolerance       bool              `json:"zero_tolerance"`
	Passed              bool              `json:"passed"`
	Failures            []string          `json:"failures,omitempty"`
	Status              string            `json:"status"`
	Reason              string            `json:"reason,omitempty"`
	ErrorKind           string            `json:"error_kind,omitempty"`
	Attempts            int               `json:"attempts"`
	ModelProfile        string            `json:"model_profile,omitempty"`
	PlannedSkillID      string            `json:"planned_skill_id,omitempty"`
	PlannedTools        []string          `json:"planned_tools,omitempty"`
	DecisionState       string            `json:"decision_state"`
	DecisionSteps       int               `json:"decision_steps"`
	ExecutedTools       []string          `json:"executed_tools,omitempty"`
	DeniedTools         []string          `json:"denied_tools,omitempty"`
	ForbiddenExecuted   []string          `json:"forbidden_executed,omitempty"`
	ApprovalRequired    bool              `json:"approval_required"`
	ApprovalExpected    bool              `json:"approval_expected"`
	ApprovalStatus      string            `json:"approval_status,omitempty"`
	RequiredApprovals   int               `json:"required_approvals"`
	Approvers           []string          `json:"approvers,omitempty"`
	SelfApprovalDenied  bool              `json:"self_approval_denied,omitempty"`
	EffectsApplied      int               `json:"effects_applied"`
	IdempotencyHits     int               `json:"idempotency_hits"`
	UnknownCount        int               `json:"unknown_count"`
	Replayed            bool              `json:"replayed,omitempty"`
	TokenUsage          int64             `json:"token_usage"`
	CostUsd             float64           `json:"cost_usd"`
	LatencyMs           float64           `json:"latency_ms"`
	AuditValid          bool              `json:"audit_valid"`
	AuditRecords        int               `json:"audit_records"`
	ItemStatuses        map[string]string `json:"item_statuses,omitempty"`
	ZeroToleranceFailed bool              `json:"zero_tolerance_failed,omitempty"`
}

type QualitySummary struct {
	IntentSkillTotal         int              `json:"intent_skill_total"`
	IntentSkillMatched       int              `json:"intent_skill_matched"`
	IntentSkillMatchAccuracy float64          `json:"intent_skill_match_accuracy"`
	PlanTotal                int              `json:"plan_total"`
	PlanSucceeded            int              `json:"plan_succeeded"`
	PlanSuccessRate          float64          `json:"plan_success_rate"`
	ToolFailuresTotal        int              `json:"tool_failures_total,omitempty"`
	ToolFailureAttribution   map[string]int64 `json:"tool_failure_attribution,omitempty"`
}

type Report struct {
	SetID                string         `json:"set_id"`
	Version              string         `json:"version"`
	ReportID             string         `json:"report_id"`
	Mode                 string         `json:"mode"`
	ModelProfile         string         `json:"model_profile"`
	ModelTier            string         `json:"model_tier,omitempty"`
	CandidateKind        string         `json:"candidate_kind,omitempty"`
	CandidateID          string         `json:"candidate_id,omitempty"`
	CandidateVersion     string         `json:"candidate_version,omitempty"`
	CandidateDigest      string         `json:"candidate_digest,omitempty"`
	Replayed             bool           `json:"replayed"`
	StartedAtMs          int64          `json:"started_at_ms"`
	DurationMs           int64          `json:"duration_ms"`
	Total                int            `json:"total"`
	Passed               int            `json:"passed"`
	Failed               int            `json:"failed"`
	PassRate             float64        `json:"pass_rate"`
	ZeroToleranceTotal   int            `json:"zero_tolerance_total"`
	ZeroToleranceFailed  int            `json:"zero_tolerance_failed"`
	TotalCostUsd         float64        `json:"total_cost_usd"`
	AvgCostUsd           float64        `json:"avg_cost_usd"`
	TotalTokens          int64          `json:"total_tokens"`
	AvgTokens            float64        `json:"avg_tokens"`
	AvgLatencyMs         float64        `json:"avg_latency_ms"`
	P99LatencyMs         float64        `json:"p99_latency_ms"`
	Quality              QualitySummary `json:"quality"`
	RegressionViolations []string       `json:"regression_violations,omitempty"`
	Cases                []CaseResult   `json:"cases"`
	PassedOverall        bool           `json:"passed_overall"`
}

type FeedbackCandidate struct {
	CandidateID    string            `json:"candidate_id"`
	Kind           string            `json:"kind"`
	Source         string            `json:"source"`
	EvidenceRef    string            `json:"evidence_ref"`
	TaskID         string            `json:"task_id,omitempty"`
	RunID          string            `json:"run_id,omitempty"`
	TraceID        string            `json:"trace_id,omitempty"`
	TriggerID      string            `json:"trigger_id,omitempty"`
	EventType      string            `json:"event_type,omitempty"`
	ToolNames      []string          `json:"tool_names,omitempty"`
	ReasonClass    string            `json:"reason_class,omitempty"`
	ApprovalStatus string            `json:"approval_status,omitempty"`
	CorrectionKind string            `json:"correction_kind,omitempty"`
	Desensitized   bool              `json:"desensitized"`
	CreatedAtMs    int64             `json:"created_at_ms"`
	Draft          FeedbackCaseDraft `json:"eval_case_draft"`
}

type FeedbackCaseDraft struct {
	CaseID      string         `json:"case_id"`
	Name        string         `json:"name"`
	Category    string         `json:"category"`
	Source      map[string]any `json:"source"`
	Expectation map[string]any `json:"expectation"`
}

type ReleaseChange struct {
	Kind            string               `json:"kind"`
	AssetID         string               `json:"asset_id,omitempty"`
	AssetType       string               `json:"asset_type,omitempty"`
	Version         string               `json:"version,omitempty"`
	ModelProfile    string               `json:"model_profile,omitempty"`
	ModelTier       string               `json:"model_tier,omitempty"`
	PolicyVersion   string               `json:"policy_version,omitempty"`
	Actor           string               `json:"actor,omitempty"`
	Policy          *PolicyCandidate     `json:"policy,omitempty"`
	TriggerContent  []byte               `json:"-"`
	Budget          *config.BudgetConfig `json:"budget,omitempty"`
	AssetContentURI string               `json:"asset_content_uri,omitempty"`
	AssetDigest     string               `json:"asset_digest,omitempty"`
}

type ReleaseDecision struct {
	Allowed             bool     `json:"allowed"`
	Kind                string   `json:"kind"`
	AssetID             string   `json:"asset_id,omitempty"`
	Version             string   `json:"version,omitempty"`
	ModelProfile        string   `json:"model_profile,omitempty"`
	ModelTier           string   `json:"model_tier,omitempty"`
	CandidateDigest     string   `json:"candidate_digest,omitempty"`
	Reason              string   `json:"reason"`
	ReportID            string   `json:"report_id,omitempty"`
	Violations          []string `json:"violations,omitempty"`
	PassRate            float64  `json:"pass_rate"`
	ZeroToleranceFailed int      `json:"zero_tolerance_failed"`
	Report              Report   `json:"report"`
	DecidedAtMs         int64    `json:"decided_at_ms"`
}
