package hub

import (
	"context"
)

type SituationBackend interface {
	QuerySituationFiltered(ctx context.Context, ident Identity, filter SituationFilter) (map[string]any, *HubError)
}

type ApprovalBatchBackend interface {
	DecideApprovalBatch(ctx context.Context, ident Identity, req ApprovalBatchRequest) (ApprovalBatchResult, *HubError)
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
	QueryAudit(ctx context.Context, ident Identity, limit int, correlationID string) (map[string]any, *HubError)
	QueryUnknown(ctx context.Context, ident Identity) ([]map[string]any, *HubError)
	ResolveUnknown(ctx context.Context, ident Identity, req ResolveUnknownRequest) (map[string]any, *HubError)
	ApproverEligible(ident Identity) bool
	PollEvents(ctx context.Context, afterSeq int64) ([]Event, error)
	RecordDegradation(ctx context.Context, ident Identity, rec DegradationRecord) error
	SignTicket(approvalID, argsDigest string, expiresAtMs int64) (string, error)
	VerifyTicket(ticket, approvalID, argsDigest string) (bool, string)
}

type CapabilityBackend interface {
	QueryCapabilities(ctx context.Context, ident Identity, filter CapabilityFilter) (map[string]any, *HubError)
}

type CostBackend interface {
	QueryCosts(ctx context.Context, ident Identity, filter CostFilter) (CostSummary, *HubError)
}
