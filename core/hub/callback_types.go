package hub

import (
	"context"
	"encoding/json"
)

const (
	CallbackStateChallengePending = "challenge_pending"
	CallbackStateActive           = "active"
	CallbackStateRejected         = "rejected"
	CallbackStateDegraded         = "degraded"
	CallbackStateExpired          = "expired"
	CallbackStateRevoked          = "revoked"

	CallbackTypeEvent           = "event"
	CallbackTypeTaskTerminal    = "task.terminal"
	CallbackTypeApprovalRequest = "approval.request"

	CallbackProfileNative = "native.callback.v1"
	CallbackProfileA2A    = "a2a.task.v1"

	CallbackSourceNative = "native"
	CallbackSourceA2A    = "a2a"
)

type CallbackCredential struct {
	HMACSecret  string `json:"hmac_secret"`
	BearerToken string `json:"bearer_token,omitempty"`
}

type CallbackNotify struct {
	Types   []string       `json:"types"`
	Topics  []string       `json:"topics"`
	Filters map[string]any `json:"filters,omitempty"`
}

type CallbackDeclaration struct {
	URL        string              `json:"url"`
	Credential *CallbackCredential `json:"credential"`
	Notify     *CallbackNotify     `json:"notify"`
}

type CallbackWelcome struct {
	CallbackID  string          `json:"callback_id,omitempty"`
	State       string          `json:"state"`
	Reason      string          `json:"reason,omitempty"`
	ChallengeID string          `json:"challenge_id,omitempty"`
	ExpiresAtMs int64           `json:"expires_at_ms,omitempty"`
	Notify      *CallbackNotify `json:"notify,omitempty"`
}

type CallbackRegisterRequest struct {
	ClientID       string
	Source         string
	WireProfile    string
	TaskID         string
	RequestedID    string
	CorrelationID  string
	GenerateSecret bool
	Declaration    CallbackDeclaration
}

type CallbackRegisterResult struct {
	Welcome       CallbackWelcome
	SigningSecret string
	Record        CallbackSubInfo
}

type CallbackSubInfo struct {
	CallbackID      string         `json:"callback_id"`
	Subject         string         `json:"-"`
	DeptID          string         `json:"-"`
	MaxSensitivity  string         `json:"-"`
	Roles           []string       `json:"-"`
	ClientID        string         `json:"-"`
	Source          string         `json:"source"`
	WireProfile     string         `json:"wire_profile"`
	TaskID          string         `json:"task_id,omitempty"`
	URL             string         `json:"-"`
	URLHost         string         `json:"url_host"`
	URLPathSHA256   string         `json:"url_path_sha256"`
	Notify          CallbackNotify `json:"notify"`
	State           string         `json:"state"`
	NextSeq         int64          `json:"next_seq"`
	DeliveredSeq    int64          `json:"delivered_seq"`
	QueueDepth      int            `json:"queue_depth"`
	DeadLetterCount int            `json:"dead_letter_count"`
	ExpiresAtMs     int64          `json:"expires_at_ms,omitempty"`
	ChallengeID     string         `json:"challenge_id,omitempty"`
	LastErrorClass  string         `json:"last_error_class,omitempty"`
	CreatedAtMs     int64          `json:"created_at_ms"`
	UpdatedAtMs     int64          `json:"updated_at_ms"`
}

type CallbackEnqueueInput struct {
	NotificationType string
	Topic            string
	Sensitivity      string
	TraceID          string
	PayloadJSON      []byte
	TaskID           string
	ContextID        string
}

type CallbackPullItem struct {
	Seq              int64           `json:"seq"`
	NotificationType string          `json:"notification_type"`
	Topic            string          `json:"topic"`
	TsMs             int64           `json:"ts_ms"`
	DeliveryID       string          `json:"delivery_id"`
	DeliveryState    string          `json:"delivery_state"`
	Payload          json.RawMessage `json:"payload"`
	Attempts         int             `json:"attempts"`
}

type CallbackPullPage struct {
	CallbackID string             `json:"callback_id"`
	Events     []CallbackPullItem `json:"events"`
	NextSeq    int64              `json:"next_seq"`
	LatestSeq  int64              `json:"latest_seq"`
}

type CallbackStatusEvent struct {
	Subject     string
	ClientID    string
	CallbackID  string
	State       string
	Reason      string
	ExpiresAtMs int64
}

type CallbackBackend interface {
	CallbackEnabled() bool
	CallbackRegister(ctx context.Context, ident Identity, req CallbackRegisterRequest) (CallbackRegisterResult, *HubError)
	CallbackList(ident Identity) []CallbackSubInfo
	CallbackRevoke(ident Identity, callbackID, traceID string) *HubError
	CallbackActiveSubscriptions() []CallbackSubInfo
	CallbackEnqueue(callbackID string, in CallbackEnqueueInput) (int64, *HubError)
	CallbackPull(ident Identity, callbackID string, sinceSeq int64, limit int) (CallbackPullPage, *HubError)
}

type CallbackStatusNotifier interface {
	SetCallbackStatusSink(fn func(CallbackStatusEvent))
}

type CallbackTaskBuilder interface {
	SetTaskBuilder(fn func(ctx context.Context, ident Identity, taskID, contextID string) (map[string]any, bool))
}
