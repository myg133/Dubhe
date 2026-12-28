package bridge

import "encoding/json"

const (
	ProtocolVersion      = "bridge.v1"
	DefaultTouchpointID  = "bridge"
	ToolDelegate         = "bridge.delegate"
	SkillDelegateID      = "bridge-delegate"
	SkillDelegateVersion = "1.0.0"
	EventSourcePeer      = "bridge-peer"
	CoreActor            = "agentos-core"
)

const (
	ErrAuth             = "ERR_BRIDGE_AUTH"
	ErrPeerUnknown      = "ERR_BRIDGE_PEER_UNKNOWN"
	ErrQuarantined      = "ERR_BRIDGE_QUARANTINED"
	ErrDelegationDenied = "ERR_BRIDGE_DELEGATION_DENIED"
	ErrBadRequest       = "ERR_BRIDGE_BAD_REQUEST"
	ErrConflict         = "ERR_BRIDGE_CONFLICT"
	ErrInternal         = "ERR_BRIDGE_INTERNAL"
	ErrInviteInvalid    = "ERR_BRIDGE_INVITE_INVALID"
	ErrInviteExpired    = "ERR_BRIDGE_INVITE_EXPIRED"
	ErrRateLimited      = "ERR_BRIDGE_RATE_LIMITED"
	ErrJoinNotFound     = "ERR_BRIDGE_JOIN_NOT_FOUND"
)

const (
	InviteCodePrefix    = "sbinv1."
	InviteStateIssued   = "issued"
	InviteStatePending  = "pending"
	InviteStateUsed     = "used"
	InviteStateRejected = "rejected"
	InviteStateRevoked  = "revoked"
	InviteStateExpired  = "expired"
)

const (
	JoinStatePending  = "pending"
	JoinStateApproved = "approved"
	JoinStateRejected = "rejected"
)

const (
	PeerStateDisconnected = "disconnected"
	PeerStateConnected    = "connected"
	PeerStateQuarantined  = "quarantined"
)

const (
	DelegStatePending   = "pending"
	DelegStateAccepted  = "accepted"
	DelegStateSucceeded = "succeeded"
	DelegStateFailed    = "failed"
)

type CatalogSkill struct {
	SkillID     string `json:"skill_id"`
	Version     string `json:"version"`
	Purpose     string `json:"purpose,omitempty"`
	System      string `json:"system,omitempty"`
	Sensitivity string `json:"sensitivity,omitempty"`
}

type Catalog struct {
	CoreID                string         `json:"core_id"`
	BridgeID              string         `json:"bridge_id"`
	GeneratedAtMs         int64          `json:"generated_at_ms"`
	CatalogVersion        string         `json:"catalog_version"`
	DelegateAllowedSkills []string       `json:"delegate_allowed_skills"`
	Skills                []CatalogSkill `json:"skills"`
}

type HelloRequest struct {
	ProtocolVersion string  `json:"protocol_version"`
	CoreID          string  `json:"core_id"`
	BridgeID        string  `json:"bridge_id"`
	Catalog         Catalog `json:"catalog"`
}

type HelloResponse struct {
	Accepted        bool    `json:"accepted"`
	ProtocolVersion string  `json:"protocol_version"`
	BridgeID        string  `json:"bridge_id"`
	CoreID          string  `json:"core_id"`
	ServerTimeMs    int64   `json:"server_time_ms"`
	Catalog         Catalog `json:"catalog"`
	RejectReason    string  `json:"reject_reason,omitempty"`
}

type HeartbeatResponse struct {
	OK             bool   `json:"ok"`
	ServerTimeMs   int64  `json:"server_time_ms"`
	CatalogVersion string `json:"catalog_version"`
	Quarantined    bool   `json:"quarantined"`
}

type DelegationRequest struct {
	DelegationID     string         `json:"delegation_id"`
	OriginCoreID     string         `json:"origin_core_id"`
	OriginBridgeID   string         `json:"origin_bridge_id"`
	TargetSkill      string         `json:"target_skill"`
	TargetVersion    string         `json:"target_version,omitempty"`
	Intent           string         `json:"intent"`
	Context          map[string]any `json:"context,omitempty"`
	RequesterSubject string         `json:"requester_subject"`
	RequesterDept    string         `json:"requester_dept"`
	MaxSensitivity   string         `json:"max_sensitivity,omitempty"`
	TraceID          string         `json:"trace_id,omitempty"`
	DeadlineMs       int64          `json:"deadline_ms,omitempty"`
}

type DelegationResponse struct {
	Accepted     bool   `json:"accepted"`
	DelegationID string `json:"delegation_id"`
	TaskID       string `json:"task_id"`
	Status       string `json:"status"`
	AcceptedAtMs int64  `json:"accepted_at_ms"`
}

type DelegationApproval struct {
	ApprovalID  string `json:"approval_id"`
	Status      string `json:"status"`
	ToolName    string `json:"tool_name,omitempty"`
	DecidedAtMs int64  `json:"decided_at_ms,omitempty"`
}

type DelegationReceipt struct {
	ReceiptID    string `json:"receipt_id"`
	ToolName     string `json:"tool_name,omitempty"`
	Decision     string `json:"decision,omitempty"`
	Outcome      string `json:"outcome,omitempty"`
	ResultDigest string `json:"result_digest,omitempty"`
}

type DelegationStatus struct {
	DelegationID string               `json:"delegation_id"`
	TaskID       string               `json:"task_id"`
	Status       string               `json:"status"`
	Terminal     bool                 `json:"terminal"`
	Outcome      string               `json:"outcome"`
	Reason       string               `json:"reason,omitempty"`
	Summary      string               `json:"summary,omitempty"`
	Approvals    []DelegationApproval `json:"approvals"`
	Receipts     []DelegationReceipt  `json:"receipts"`
}

type CrossEvent struct {
	Seq           uint64          `json:"seq"`
	EventID       string          `json:"event_id,omitempty"`
	TouchpointID  string          `json:"touchpoint_id,omitempty"`
	Source        string          `json:"source,omitempty"`
	SchemaID      string          `json:"schema_id,omitempty"`
	SchemaVersion string          `json:"schema_version,omitempty"`
	EventType     string          `json:"event_type,omitempty"`
	Priority      string          `json:"priority,omitempty"`
	Sensitivity   string          `json:"sensitivity,omitempty"`
	OccurredAtMs  int64           `json:"occurred_at_ms,omitempty"`
	EntityID      string          `json:"entity_id,omitempty"`
	TraceID       string          `json:"trace_id,omitempty"`
	DeptID        string          `json:"dept_id,omitempty"`
	Payload       json.RawMessage `json:"payload,omitempty"`
}

type CrossBatchRequest struct {
	OriginCoreID string       `json:"origin_core_id"`
	FromSeq      uint64       `json:"from_seq"`
	ToSeq        uint64       `json:"to_seq"`
	Events       []CrossEvent `json:"events"`
}

type CrossBatchResponse struct {
	AckSeq             uint64 `json:"ack_seq"`
	Accepted           int    `json:"accepted"`
	Duplicates         int    `json:"duplicates"`
	BlockedSensitivity int    `json:"blocked_sensitivity"`
	BlockedDept        int    `json:"blocked_dept"`
}

type SituationSummary struct {
	CoreID              string            `json:"core_id"`
	GeneratedAtMs       int64             `json:"generated_at_ms"`
	ReadOnly            bool              `json:"read_only"`
	Revision            uint64            `json:"revision"`
	Depts               []string          `json:"depts"`
	MaxSensitivity      string            `json:"max_sensitivity"`
	Counts              SituationCounts   `json:"counts"`
	Systems             []SituationSystem `json:"systems"`
	AnomaliesBySeverity map[string]int    `json:"anomalies_by_severity"`
}

type SituationCounts struct {
	Systems         int `json:"systems"`
	Entities        int `json:"entities"`
	Anomalies       int `json:"anomalies"`
	ActiveAnomalies int `json:"active_anomalies"`
}

type SituationSystem struct {
	SystemID     string `json:"system_id"`
	Name         string `json:"name,omitempty"`
	DeptID       string `json:"dept_id,omitempty"`
	Health       string `json:"health,omitempty"`
	AnomalyCount int    `json:"anomaly_count"`
	Sensitivity  string `json:"sensitivity,omitempty"`
}

type BridgeError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type delegInRecord struct {
	DelegationID string `json:"delegation_id"`
	PeerID       string `json:"peer_id"`
	TaskID       string `json:"task_id"`
	Digest       string `json:"digest"`
	Skill        string `json:"skill"`
	Intent       string `json:"intent"`
	Requester    string `json:"requester"`
	CreatedAtMs  int64  `json:"created_at_ms"`
}

type delegOutRecord struct {
	DelegationID    string               `json:"delegation_id"`
	PeerID          string               `json:"peer_id"`
	TargetSkill     string               `json:"target_skill"`
	TargetVersion   string               `json:"target_version,omitempty"`
	Intent          string               `json:"intent"`
	Context         map[string]any       `json:"context,omitempty"`
	Requester       string               `json:"requester"`
	DeptID          string               `json:"dept_id"`
	MaxSensitivity  string               `json:"max_sensitivity"`
	TraceID         string               `json:"trace_id,omitempty"`
	IdempotencyKey  string               `json:"idempotency_key"`
	ArgsDigest      string               `json:"args_digest"`
	TaskID          string               `json:"task_id"`
	RunID           string               `json:"run_id"`
	StepID          string               `json:"step_id"`
	State           string               `json:"state"`
	RemoteTaskID    string               `json:"remote_task_id,omitempty"`
	RemoteStatus    string               `json:"remote_status,omitempty"`
	RemoteOutcome   string               `json:"remote_outcome,omitempty"`
	RemoteReason    string               `json:"remote_reason,omitempty"`
	RemoteSummary   string               `json:"remote_summary,omitempty"`
	RemoteApprovals []DelegationApproval `json:"remote_approvals,omitempty"`
	RemoteReceipts  []DelegationReceipt  `json:"remote_receipts,omitempty"`
	CreatedAtMs     int64                `json:"created_at_ms"`
	FinishedAtMs    int64                `json:"finished_at_ms,omitempty"`
	ReceiptID       string               `json:"receipt_id,omitempty"`
	ReceiptJSON     json.RawMessage      `json:"receipt_json,omitempty"`
	Reason          string               `json:"reason,omitempty"`
}

type bridgeIdemRecord struct {
	IdempotencyKey string          `json:"idempotency_key"`
	ArgsDigest     string          `json:"args_digest"`
	CommandID      string          `json:"command_id"`
	TaskID         string          `json:"task_id"`
	RunID          string          `json:"run_id"`
	StepID         string          `json:"step_id"`
	ToolName       string          `json:"tool_name"`
	State          string          `json:"state"`
	RequestedAtMs  int64           `json:"requested_at_ms"`
	FinishedAtMs   int64           `json:"finished_at_ms,omitempty"`
	ReceiptID      string          `json:"receipt_id,omitempty"`
	ReceiptJSON    json.RawMessage `json:"receipt_json,omitempty"`
	Reason         string          `json:"reason,omitempty"`
	TraceID        string          `json:"trace_id,omitempty"`
	Outcome        string          `json:"outcome,omitempty"`
}

type quarantineRecord struct {
	PeerID string `json:"peer_id"`
	Reason string `json:"reason,omitempty"`
	Actor  string `json:"actor,omitempty"`
	AtMs   int64  `json:"at_ms"`
}

type crossStats struct {
	EventsSent          int64  `json:"events_sent"`
	EventsAcked         int64  `json:"events_acked"`
	EventsDuplicates    int64  `json:"events_duplicates"`
	EventsBlockedSens   int64  `json:"events_blocked_sensitivity"`
	EventsBlockedDept   int64  `json:"events_blocked_dept"`
	InboxAccepted       int64  `json:"inbox_accepted"`
	InboxDuplicates     int64  `json:"inbox_duplicates"`
	InboxBlockedSens    int64  `json:"inbox_blocked_sensitivity"`
	InboxBlockedDept    int64  `json:"inbox_blocked_dept"`
	DelegationsIn       int64  `json:"delegations_in"`
	DelegationsOut      int64  `json:"delegations_out"`
	DelegationsRejected int64  `json:"delegations_rejected"`
	LastCrossAtMs       int64  `json:"last_cross_at_ms,omitempty"`
	LastCrossError      string `json:"last_cross_error,omitempty"`
	LastSituationPullMs int64  `json:"last_situation_pull_ms,omitempty"`
	LastSituationError  string `json:"last_situation_error,omitempty"`
	LastRejectedInbound int64  `json:"last_rejected_inbound_ms,omitempty"`
}
