package bridge

import (
	"encoding/json"

	"agentos/shared/federation"
)

type delegInRecord struct {
	DelegationID  string                    `json:"delegation_id"`
	PeerID        string                    `json:"peer_id"`
	TaskID        string                    `json:"task_id"`
	Digest        string                    `json:"digest"`
	Skill         string                    `json:"skill"`
	Intent        string                    `json:"intent"`
	Requester     string                    `json:"requester"`
	CreatedAtMs   int64                     `json:"created_at_ms"`
	Schema        string                    `json:"schema,omitempty"`
	CorrelationID string                    `json:"correlation_id,omitempty"`
	RootCoreID    string                    `json:"root_core_id,omitempty"`
	HopIndex      int                       `json:"hop_index,omitempty"`
	CapabilityRef *federation.CapabilityRef `json:"capability_ref,omitempty"`
}

type delegOutRecord struct {
	DelegationID    string                    `json:"delegation_id"`
	PeerID          string                    `json:"peer_id"`
	TargetSkill     string                    `json:"target_skill"`
	TargetVersion   string                    `json:"target_version,omitempty"`
	Intent          string                    `json:"intent"`
	Context         map[string]any            `json:"context,omitempty"`
	Requester       string                    `json:"requester"`
	DeptID          string                    `json:"dept_id"`
	MaxSensitivity  string                    `json:"max_sensitivity"`
	TraceID         string                    `json:"trace_id,omitempty"`
	IdempotencyKey  string                    `json:"idempotency_key"`
	ArgsDigest      string                    `json:"args_digest"`
	TaskID          string                    `json:"task_id"`
	RunID           string                    `json:"run_id"`
	StepID          string                    `json:"step_id"`
	State           string                    `json:"state"`
	RemoteTaskID    string                    `json:"remote_task_id,omitempty"`
	RemoteStatus    string                    `json:"remote_status,omitempty"`
	RemoteOutcome   string                    `json:"remote_outcome,omitempty"`
	RemoteReason    string                    `json:"remote_reason,omitempty"`
	RemoteSummary   string                    `json:"remote_summary,omitempty"`
	RemoteApprovals []DelegationApproval      `json:"remote_approvals,omitempty"`
	RemoteReceipts  []DelegationReceipt       `json:"remote_receipts,omitempty"`
	CreatedAtMs     int64                     `json:"created_at_ms"`
	FinishedAtMs    int64                     `json:"finished_at_ms,omitempty"`
	ReceiptID       string                    `json:"receipt_id,omitempty"`
	ReceiptJSON     json.RawMessage           `json:"receipt_json,omitempty"`
	Reason          string                    `json:"reason,omitempty"`
	Schema          string                    `json:"schema,omitempty"`
	CorrelationID   string                    `json:"correlation_id,omitempty"`
	EnvelopeJSON    json.RawMessage           `json:"envelope_json,omitempty"`
	RootCoreID      string                    `json:"root_core_id,omitempty"`
	HopIndex        int                       `json:"hop_index,omitempty"`
	CapabilityRef   *federation.CapabilityRef `json:"capability_ref,omitempty"`
	RemotePrincipal *DelegationPrincipal      `json:"remote_principal,omitempty"`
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
