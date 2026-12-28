package hub

import "context"

type Identity struct {
	Subject        string
	DeptID         string
	Roles          []string
	Scope          []string
	MaxSensitivity string
	JTI            string
	ActChain       []string
	ClientID       string
}

type Attachment struct {
	Ref    string `json:"ref"`
	Name   string `json:"name,omitempty"`
	Digest string `json:"digest,omitempty"`
}

type TaskHint struct {
	SkillID       string         `json:"skill_id,omitempty"`
	SkillVersion  string         `json:"skill_version,omitempty"`
	TouchpointID  string         `json:"touchpoint_id,omitempty"`
	ModelTier     string         `json:"model_tier,omitempty"`
	Context       map[string]any `json:"context,omitempty"`
	TaskID        string         `json:"task_id,omitempty"`
	GoalID        string         `json:"goal_id,omitempty"`
	MaxToolCalls  int32          `json:"max_tool_calls,omitempty"`
	MaxWallTimeMs int64          `json:"max_wall_time_ms,omitempty"`
}

type IntentRequest struct {
	Text           string         `json:"text"`
	Attachments    []Attachment   `json:"attachments,omitempty"`
	ContextRefs    []string       `json:"context_refs,omitempty"`
	IdempotencyKey string         `json:"idempotency_key"`
	ConversationID string         `json:"conversation_id,omitempty"`
	TaskHint       *TaskHint      `json:"task_hint,omitempty"`
	TraceID        string         `json:"-"`
	Raw            map[string]any `json:"-"`
}

type IntentResult struct {
	TaskID         string `json:"task_id"`
	Status         string `json:"status"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

type SensoryInputRequest struct {
	Ref  string `json:"ref"`
	Kind string `json:"kind"`
	Data any    `json:"data,omitempty"`
}

type SensoryInputResult struct {
	Ref    string `json:"ref"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
}

type ApprovalDecisionRequest struct {
	ApprovalID     string `json:"approval_id"`
	ArgsDigest     string `json:"args_digest"`
	Decision       string `json:"decision"`
	Comment        string `json:"comment"`
	IdempotencyKey string `json:"idempotency_key"`
	Ticket         string `json:"ticket,omitempty"`
	TraceID        string `json:"-"`
}

type ApprovalDecisionResult struct {
	ApprovalID        string   `json:"approval_id"`
	TaskID            string   `json:"task_id"`
	Status            string   `json:"status"`
	ArgsDigest        string   `json:"args_digest"`
	Final             bool     `json:"final"`
	Approvers         []string `json:"approvers"`
	RequiredApprovals int      `json:"required_approvals"`
	Signaled          bool     `json:"signaled"`
	SignalError       string   `json:"signal_error,omitempty"`
}

type ApprovalBatchItem struct {
	ApprovalID     string `json:"approval_id"`
	ArgsDigest     string `json:"args_digest"`
	Decision       string `json:"decision"`
	Comment        string `json:"comment"`
	IdempotencyKey string `json:"idempotency_key"`
	Ticket         string `json:"ticket,omitempty"`
}

type ApprovalBatchRequest struct {
	Items   []ApprovalBatchItem `json:"items"`
	TraceID string              `json:"-"`
}

type ApprovalBatchItemResult struct {
	Index             int                     `json:"index"`
	ApprovalID        string                  `json:"approval_id"`
	OK                bool                    `json:"ok"`
	Result            *ApprovalDecisionResult `json:"result,omitempty"`
	Error             *HubError               `json:"error,omitempty"`
	Risk              string                  `json:"risk,omitempty"`
	SideEffect        string                  `json:"side_effect,omitempty"`
	RequiredApprovals int                     `json:"required_approvals,omitempty"`
}

type ApprovalBatchRiskSummary struct {
	Total           int            `json:"total"`
	Succeeded       int            `json:"succeeded"`
	Failed          int            `json:"failed"`
	ApprovedFinal   int            `json:"approved_final"`
	Rejected        int            `json:"rejected"`
	PartialApproved int            `json:"partial_approved"`
	Irreversible    int            `json:"irreversible"`
	BySideEffect    map[string]int `json:"by_side_effect"`
	ByRisk          map[string]int `json:"by_risk"`
}

type ApprovalBatchResult struct {
	Total       int                       `json:"total"`
	Succeeded   int                       `json:"succeeded"`
	Failed      int                       `json:"failed"`
	Results     []ApprovalBatchItemResult `json:"results"`
	RiskSummary ApprovalBatchRiskSummary  `json:"risk_summary"`
	Note        string                    `json:"note"`
}

type ApprovalBatchBackend interface {
	DecideApprovalBatch(ctx context.Context, ident Identity, req ApprovalBatchRequest) (ApprovalBatchResult, *HubError)
}

type ApprovalView struct {
	ApprovalID        string           `json:"approval_id"`
	TaskID            string           `json:"task_id"`
	RunID             string           `json:"run_id"`
	StepID            string           `json:"step_id"`
	ToolName          string           `json:"tool_name"`
	TouchpointID      string           `json:"touchpoint_id"`
	RequestSummary    string           `json:"request_summary"`
	Risk              string           `json:"risk"`
	SideEffect        string           `json:"side_effect"`
	Rollback          string           `json:"rollback"`
	Requester         string           `json:"requester"`
	DeptID            string           `json:"dept_id"`
	Status            string           `json:"status"`
	ArgsDigest        string           `json:"args_digest"`
	IdempotencyKey    string           `json:"idempotency_key"`
	RequiredApprovals int              `json:"required_approvals"`
	Approvers         []string         `json:"approvers"`
	Actions           []map[string]any `json:"actions"`
	CreatedAtMs       int64            `json:"created_at_ms"`
	ExpiresAtMs       int64            `json:"expires_at_ms"`
	DecidedAtMs       int64            `json:"decided_at_ms,omitempty"`
	PolicyVersion     string           `json:"policy_version,omitempty"`
	Sensitivity       string           `json:"sensitivity"`
	Impact            string           `json:"impact"`
	Trimmed           bool             `json:"trimmed,omitempty"`
}

type CancelResult struct {
	TaskID string `json:"task_id"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type TakeoverRecord struct {
	Scope   string       `json:"scope"`
	Target  string       `json:"target"`
	Actor   string       `json:"actor"`
	Reason  string       `json:"reason,omitempty"`
	AtMs    int64        `json:"at_ms"`
	Handoff *HandoffView `json:"handoff,omitempty"`
}

type TakeoverResult struct {
	Scope   string       `json:"scope"`
	Target  string       `json:"target"`
	Actor   string       `json:"actor"`
	Reason  string       `json:"reason,omitempty"`
	Active  bool         `json:"active"`
	AtMs    int64        `json:"at_ms,omitempty"`
	Handoff *HandoffView `json:"handoff,omitempty"`
}

type EstopResult struct {
	Scope    string `json:"scope"`
	Target   string `json:"target,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Active   bool   `json:"active"`
	Signaled int    `json:"signaled_tasks"`
}

type TaskFilter struct {
	Status string
	Limit  int
	Offset int
}

type ResolveUnknownRequest struct {
	TaskID     string `json:"task_id"`
	RunID      string `json:"run_id"`
	StepID     string `json:"step_id"`
	Resolution string `json:"resolution"`
	Reason     string `json:"reason,omitempty"`
}

type Event struct {
	Seq         int64          `json:"seq"`
	Topic       string         `json:"topic"`
	Sensitivity string         `json:"sensitivity"`
	Requester   string         `json:"requester,omitempty"`
	DeptID      string         `json:"dept_id,omitempty"`
	TaskID      string         `json:"task_id,omitempty"`
	ApprovalID  string         `json:"approval_id,omitempty"`
	Data        map[string]any `json:"data"`
}

type DegradationRecord struct {
	Capability string `json:"capability"`
	From       string `json:"from"`
	To         string `json:"to"`
	Reason     string `json:"reason"`
	ClientID   string `json:"client_id,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	TraceID    string `json:"trace_id,omitempty"`
}

type AuthDeniedRecord struct {
	Principal     string `json:"principal"`
	DeptID        string `json:"dept_id"`
	Method        string `json:"method"`
	Path          string `json:"path"`
	Code          string `json:"code"`
	CorrelationID string `json:"correlation_id"`
}

type AuthDenialAuditor interface {
	RecordAuthDenied(ident Identity, rec AuthDeniedRecord)
}

type Backend interface {
	AuthenticateToken(raw string) (Identity, *HubError)
	SubmitIntent(ctx context.Context, ident Identity, req IntentRequest) (IntentResult, *HubError)
	SensoryInput(ctx context.Context, ident Identity, req SensoryInputRequest) (SensoryInputResult, *HubError)
	DecideApproval(ctx context.Context, ident Identity, req ApprovalDecisionRequest) (ApprovalDecisionResult, *HubError)
	GetApproval(ctx context.Context, ident Identity, approvalID string) (ApprovalView, *HubError)
	ListApprovals(ctx context.Context, ident Identity, status string) ([]ApprovalView, *HubError)
	CancelTask(ctx context.Context, ident Identity, taskID, reason string) (CancelResult, *HubError)
	RequestTakeover(ctx context.Context, ident Identity, scope, target, reason string) (TakeoverResult, *HubError)
	ReleaseTakeover(ctx context.Context, ident Identity, scope, target string) (TakeoverResult, *HubError)
	ListTakeovers(ctx context.Context, ident Identity) ([]TakeoverRecord, *HubError)
	EngageEstop(ctx context.Context, ident Identity, scope, target, reason string) (EstopResult, *HubError)
	ReleaseEstop(ctx context.Context, ident Identity, scope, target string) (EstopResult, *HubError)
	GetEstop(ctx context.Context, ident Identity) ([]map[string]any, *HubError)
	QueryTask(ctx context.Context, ident Identity, taskID string) (map[string]any, *HubError)
	ListTasks(ctx context.Context, ident Identity, filter TaskFilter) ([]map[string]any, *HubError)
	QuerySituation(ctx context.Context, ident Identity) (map[string]any, *HubError)
	QueryRegistry(ctx context.Context, ident Identity) (map[string]any, *HubError)
	QueryAudit(ctx context.Context, ident Identity, limit int) (map[string]any, *HubError)
	QueryUnknown(ctx context.Context, ident Identity) ([]map[string]any, *HubError)
	ResolveUnknown(ctx context.Context, ident Identity, req ResolveUnknownRequest) (map[string]any, *HubError)
	ApproverEligible(ident Identity) bool
	PollEvents(ctx context.Context, afterSeq int64) ([]Event, error)
	RecordDegradation(ctx context.Context, ident Identity, rec DegradationRecord) error
	SignTicket(approvalID, argsDigest string, expiresAtMs int64) (string, error)
	VerifyTicket(ticket, approvalID, argsDigest string) (bool, string)
}

type CapabilityFilter struct {
	Query string
	Type  string
}

type CapabilityBackend interface {
	QueryCapabilities(ctx context.Context, ident Identity, filter CapabilityFilter) (map[string]any, *HubError)
}

type CostFilter struct {
	GoalID string
	TaskID string
	DeptID string
	RunID  string
}

type CostBucket struct {
	GoalID     string  `json:"goal_id,omitempty"`
	TaskID     string  `json:"task_id,omitempty"`
	RunID      string  `json:"run_id,omitempty"`
	DeptID     string  `json:"dept_id,omitempty"`
	Status     string  `json:"status,omitempty"`
	TokenUsage int64   `json:"token_usage"`
	CostUsd    float64 `json:"cost_usd"`
	Tasks      int     `json:"tasks,omitempty"`
	Runs       int     `json:"runs,omitempty"`
}

type CostSummary struct {
	ByGoal    []CostBucket `json:"by_goal"`
	ByRun     []CostBucket `json:"by_run"`
	Totals    CostBucket   `json:"totals"`
	GoalCount int          `json:"goal_count"`
	TaskCount int          `json:"task_count"`
	RunCount  int          `json:"run_count"`
}

type CostBackend interface {
	QueryCosts(ctx context.Context, ident Identity, filter CostFilter) (CostSummary, *HubError)
}
