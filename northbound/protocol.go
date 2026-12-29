package northbound

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/core/hub"
)

const ProtocolVersion = "hub.v1"

const (
	TypeClientHello      = "client.hello"
	TypeServerWelcome    = "server.welcome"
	TypeIntentSubmit     = "intent.submit"
	TypeTaskAccepted     = "task.accepted"
	TypeSensoryInput     = "sensory.input"
	TypeSensoryAccepted  = "sensory.accepted"
	TypeApprovalDecision = "approval.decision"
	TypeApprovalRequest  = "approval.request"
	TypeApprovalDecided  = "approval.decided"
	TypeTaskProgress     = "task.progress"
	TypeTaskTerminal     = "task.terminal"
	TypeNoticeProactive  = "notice.proactive"
	TypeSubscriptionSet  = "subscription.set"
	TypeSubscriptionUpd  = "subscription.updated"
	TypeSubscriptionPush = "subscription.push"
	TypeSubscriptionPull = "subscription.pull"
	TypeSubscriptionRes  = "subscription.pull.result"
	TypeTaskCancel       = "task.cancel"
	TypeTaskCancelAck    = "task.cancel.accepted"
	TypeTakeoverRequest  = "takeover.request"
	TypeTakeoverRelease  = "takeover.release"
	TypeTakeoverAccepted = "takeover.accepted"
	TypeEstopEngage      = "estop.engage"
	TypeEstopRelease     = "estop.release"
	TypeEstopAccepted    = "estop.accepted"
	TypeCallbackStatus   = "callback.status"
	TypeError            = "error"
)

var InboundTypes = map[string]bool{
	TypeClientHello:      true,
	TypeIntentSubmit:     true,
	TypeSensoryInput:     true,
	TypeApprovalDecision: true,
	TypeSubscriptionSet:  true,
	TypeSubscriptionPull: true,
	TypeTaskCancel:       true,
	TypeTakeoverRequest:  true,
	TypeTakeoverRelease:  true,
	TypeEstopEngage:      true,
	TypeEstopRelease:     true,
}

type Envelope struct {
	V             string          `json:"v"`
	ID            string          `json:"id"`
	Type          string          `json:"type"`
	TsMs          int64           `json:"ts_ms"`
	SessionID     string          `json:"session_id,omitempty"`
	TraceID       string          `json:"trace_id,omitempty"`
	CorrelationID string          `json:"correlation_id,omitempty"`
	ReplyTo       string          `json:"reply_to,omitempty"`
	Payload       json.RawMessage `json:"payload,omitempty"`
}

type HelloCapabilities struct {
	Streaming       *bool `json:"streaming,omitempty"`
	ApprovalUI      *bool `json:"approval_ui,omitempty"`
	RichMedia       *bool `json:"rich_media,omitempty"`
	Push            *bool `json:"push,omitempty"`
	Async           *bool `json:"async,omitempty"`
	MaxMessageBytes int   `json:"max_message_bytes,omitempty"`
}

type Capabilities struct {
	Streaming       bool `json:"streaming"`
	ApprovalUI      bool `json:"approval_ui"`
	RichMedia       bool `json:"rich_media"`
	Push            bool `json:"push"`
	Async           bool `json:"async"`
	MaxMessageBytes int  `json:"max_message_bytes"`
}

type HelloPayload struct {
	ClientID     string                   `json:"client_id"`
	ClientType   string                   `json:"client_type"`
	Capabilities *HelloCapabilities       `json:"capabilities,omitempty"`
	Locale       string                   `json:"locale,omitempty"`
	IdPToken     string                   `json:"idp_token,omitempty"`
	Callback     *hub.CallbackDeclaration `json:"callback,omitempty"`
}

type Limits struct {
	MaxMessageBytes     int `json:"max_message_bytes"`
	MaxSubscriptions    int `json:"max_subscriptions"`
	MaxPullEvents       int `json:"max_pull_events"`
	HeartbeatIntervalMs int `json:"heartbeat_interval_ms"`
	RateLimitPerMinute  int `json:"rate_limit_per_minute"`
}

type WelcomePayload struct {
	SessionID          string                 `json:"session_id"`
	ServerTimeMs       int64                  `json:"server_time_ms"`
	Capabilities       Capabilities           `json:"capabilities"`
	ServerCapabilities Capabilities           `json:"server_capabilities"`
	Limits             Limits                 `json:"limits"`
	Degradations       []Degradation          `json:"degradations"`
	Identity           IdentityView           `json:"identity"`
	Permissions        *hub.ActionPermissions `json:"permissions,omitempty"`
	Callback           *hub.CallbackWelcome   `json:"callback,omitempty"`
}

type IdentityView struct {
	Subject        string   `json:"subject"`
	DeptID         string   `json:"dept_id"`
	Roles          []string `json:"roles"`
	Scope          []string `json:"scope"`
	MaxSensitivity string   `json:"max_sensitivity"`
	JTI            string   `json:"jti,omitempty"`
}

type Degradation struct {
	Capability string `json:"capability"`
	From       string `json:"from"`
	To         string `json:"to"`
	Reason     string `json:"reason"`
}

const (
	clientTypeWeb     = "web"
	clientTypeDesktop = "desktop"
	clientTypeIM      = "im"
	clientTypeCLI     = "cli"
	clientTypeIDE     = "ide"
	clientTypeA2A     = "a2a"
	clientTypeOther   = "other"
)

func validClientType(t string) bool {
	switch t {
	case clientTypeWeb, clientTypeDesktop, clientTypeIM, clientTypeCLI, clientTypeIDE, clientTypeA2A, clientTypeOther:
		return true
	}
	return false
}

func boolOrNil(p *bool) bool {
	return p != nil && *p
}

func Negotiate(raw *HelloCapabilities, serverMax int) (Capabilities, []Degradation, int) {
	if serverMax <= 0 {
		serverMax = 1 << 20
	}
	streaming := false
	approvalUI := false
	rich := false
	push := false
	async := true
	limit := 65536
	if raw != nil {
		streaming = boolOrNil(raw.Streaming)
		approvalUI = boolOrNil(raw.ApprovalUI)
		rich = boolOrNil(raw.RichMedia)
		push = boolOrNil(raw.Push)
		if raw.Async != nil {
			async = *raw.Async
		}
		if raw.MaxMessageBytes > 0 {
			limit = raw.MaxMessageBytes
		}
	}
	if limit > serverMax {
		limit = serverMax
	}
	async = true
	caps := Capabilities{Streaming: streaming, ApprovalUI: approvalUI, RichMedia: rich, Push: push, Async: async, MaxMessageBytes: limit}
	var degs []Degradation
	if !streaming {
		degs = append(degs, Degradation{Capability: "streaming_mode", From: "stream", To: "segmented", Reason: "client_capability"})
	}
	if !approvalUI {
		degs = append(degs, Degradation{Capability: "approval_mode", From: "ui", To: "out_of_band_link", Reason: "client_capability"})
	}
	if !rich {
		degs = append(degs, Degradation{Capability: "media_mode", From: "rich", To: "link_summary", Reason: "client_capability"})
	}
	if !push {
		degs = append(degs, Degradation{Capability: "push_mode", From: "push", To: "pull", Reason: "client_capability"})
	}
	return caps, degs, limit
}

func NewEnvelope(typ, sessionID, traceID, replyTo string, payload any) (Envelope, error) {
	env := Envelope{
		V: ProtocolVersion, ID: "msg-" + uuid.NewString(), Type: typ, TsMs: time.Now().UnixMilli(),
		SessionID: sessionID, TraceID: traceID, CorrelationID: traceID, ReplyTo: replyTo,
	}
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return env, err
		}
		env.Payload = raw
	}
	return env, nil
}

func MarshalEnvelope(env Envelope) ([]byte, error) {
	if env.V == "" {
		env.V = ProtocolVersion
	}
	if env.ID == "" {
		env.ID = "msg-" + uuid.NewString()
	}
	if env.TsMs == 0 {
		env.TsMs = time.Now().UnixMilli()
	}
	return json.Marshal(env)
}

func DecodePayload(env Envelope, v any) error {
	if len(env.Payload) == 0 {
		return nil
	}
	if err := json.Unmarshal(env.Payload, v); err != nil {
		return fmt.Errorf("invalid payload for %s: %w", env.Type, err)
	}
	return nil
}

func EnvelopeError(env Envelope, herr *hub.HubError, sessionID, traceID string) Envelope {
	if herr == nil {
		herr = hub.NewError(hub.CodeInternal, "internal error")
	}
	if herr.Status == 0 {
		herr.Status = hub.ErrorStatus(herr.Code)
	}
	if herr.Retryable == false {
		herr.Retryable = hub.ErrorRetryable(herr.Code)
	}
	payload := *herr
	if traceID != "" && payload.CorrelationID == "" {
		payload.CorrelationID = traceID
	}
	out, err := NewEnvelope(TypeError, sessionID, traceID, env.ID, &payload)
	if err != nil {
		out = Envelope{V: ProtocolVersion, ID: "msg-" + uuid.NewString(), Type: TypeError, TsMs: time.Now().UnixMilli(), ReplyTo: env.ID}
	}
	return out
}

func ErrorForStatus(status int, code, message string) map[string]any {
	if code == "" {
		code = hub.CodeInternal
	}
	if status == 0 {
		status = hub.ErrorStatus(code)
	}
	return map[string]any{
		"error": code, "code": code, "message": message,
		"http_status": status, "retryable": hub.ErrorRetryable(code),
	}
}

func SplitTopics(topics []string) []string {
	out := make([]string, 0, len(topics))
	seen := map[string]bool{}
	for _, t := range topics {
		t = strings.ToLower(strings.TrimSpace(t))
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

func ValidTopic(topic string) bool {
	switch topic {
	case "funnel", "tasks", "approvals", "audit", "situation", "notices":
		return true
	}
	return false
}
