package bridge

import (
	"encoding/json"

	"agentos/core/hub"
	"agentos/shared/federation"
)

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
	ErrAuth               = "ERR_BRIDGE_AUTH"
	ErrPeerUnknown        = "ERR_BRIDGE_PEER_UNKNOWN"
	ErrQuarantined        = "ERR_BRIDGE_QUARANTINED"
	ErrDelegationDenied   = "ERR_BRIDGE_DELEGATION_DENIED"
	ErrBadRequest         = "ERR_BRIDGE_BAD_REQUEST"
	ErrConflict           = "ERR_BRIDGE_CONFLICT"
	ErrInternal           = "ERR_BRIDGE_INTERNAL"
	ErrInviteInvalid      = "ERR_BRIDGE_INVITE_INVALID"
	ErrInviteExpired      = "ERR_BRIDGE_INVITE_EXPIRED"
	ErrRateLimited        = "ERR_BRIDGE_RATE_LIMITED"
	ErrJoinNotFound       = "ERR_BRIDGE_JOIN_NOT_FOUND"
	ErrCapabilityDenied   = "ERR_BRIDGE_CAPABILITY_DENIED"
	ErrCapabilityRequired = "ERR_BRIDGE_CAPABILITY_REQUIRED"
	ErrCapabilityMismatch = "ERR_BRIDGE_CAPABILITY_MISMATCH"
	ErrHopLimit           = "ERR_BRIDGE_HOP_LIMIT"
	ErrEnvelopeSignature  = "ERR_BRIDGE_ENVELOPE_SIGNATURE"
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

type HelloRequest struct {
	ProtocolVersion string   `json:"protocol_version"`
	CoreID          string   `json:"core_id"`
	BridgeID        string   `json:"bridge_id"`
	Catalog         Catalog  `json:"catalog"`
	Capabilities    []string `json:"capabilities,omitempty"`
	CardVersion     int64    `json:"card_version,omitempty"`
	CardDigest      string   `json:"card_digest,omitempty"`
}

type HelloResponse struct {
	Accepted        bool     `json:"accepted"`
	ProtocolVersion string   `json:"protocol_version"`
	BridgeID        string   `json:"bridge_id"`
	CoreID          string   `json:"core_id"`
	ServerTimeMs    int64    `json:"server_time_ms"`
	Catalog         Catalog  `json:"catalog"`
	Capabilities    []string `json:"capabilities,omitempty"`
	CardVersion     int64    `json:"card_version,omitempty"`
	CardDigest      string   `json:"card_digest,omitempty"`
	RejectReason    string   `json:"reject_reason,omitempty"`
}

type HeartbeatResponse struct {
	OK             bool   `json:"ok"`
	ServerTimeMs   int64  `json:"server_time_ms"`
	CatalogVersion string `json:"catalog_version"`
	Quarantined    bool   `json:"quarantined"`
	CardVersion    int64  `json:"card_version,omitempty"`
	CardDigest     string `json:"card_digest,omitempty"`
}

type DelegationRequest struct {
	DelegationID       string                        `json:"delegation_id"`
	OriginCoreID       string                        `json:"origin_core_id"`
	OriginBridgeID     string                        `json:"origin_bridge_id"`
	TargetSkill        string                        `json:"target_skill"`
	TargetVersion      string                        `json:"target_version,omitempty"`
	Intent             string                        `json:"intent"`
	Context            map[string]any                `json:"context,omitempty"`
	RequesterSubject   string                        `json:"requester_subject"`
	RequesterDept      string                        `json:"requester_dept"`
	MaxSensitivity     string                        `json:"max_sensitivity,omitempty"`
	TraceID            string                        `json:"trace_id,omitempty"`
	DeadlineMs         int64                         `json:"deadline_ms,omitempty"`
	Schema             string                        `json:"schema,omitempty"`
	CorrelationID      string                        `json:"correlation_id,omitempty"`
	FederatedSubject   string                        `json:"federated_subject,omitempty"`
	OriginTaskRef      *federation.OriginTaskRef     `json:"origin_task_ref,omitempty"`
	CapabilityRef      *federation.CapabilityRef     `json:"capability_ref,omitempty"`
	Budget             *federation.Budget            `json:"budget,omitempty"`
	Hop                *federation.HopChain          `json:"hop,omitempty"`
	OriginSignature    *federation.EnvelopeSignature `json:"origin_signature,omitempty"`
	InboundDeclaration []hub.CapabilityGrant         `json:"inbound_declaration,omitempty"`
}

type DelegationPrincipal struct {
	Subject        string   `json:"subject"`
	Roles          []string `json:"roles"`
	DeptID         string   `json:"dept_id"`
	MaxSensitivity string   `json:"max_sensitivity"`
}

type DelegationResponse struct {
	Accepted      bool                      `json:"accepted"`
	DelegationID  string                    `json:"delegation_id"`
	TaskID        string                    `json:"task_id"`
	Status        string                    `json:"status"`
	AcceptedAtMs  int64                     `json:"accepted_at_ms"`
	CorrelationID string                    `json:"correlation_id,omitempty"`
	Principal     *DelegationPrincipal      `json:"principal,omitempty"`
	CapabilityRef *federation.CapabilityRef `json:"capability_ref,omitempty"`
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
	DelegationID  string                    `json:"delegation_id"`
	TaskID        string                    `json:"task_id"`
	Status        string                    `json:"status"`
	Terminal      bool                      `json:"terminal"`
	Outcome       string                    `json:"outcome"`
	Reason        string                    `json:"reason,omitempty"`
	Summary       string                    `json:"summary,omitempty"`
	Approvals     []DelegationApproval      `json:"approvals"`
	Receipts      []DelegationReceipt       `json:"receipts"`
	CorrelationID string                    `json:"correlation_id,omitempty"`
	HopIndex      int                       `json:"hop_index,omitempty"`
	RootCoreID    string                    `json:"root_core_id,omitempty"`
	CapabilityRef *federation.CapabilityRef `json:"capability_ref,omitempty"`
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
