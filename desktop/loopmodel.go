package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
)

type LoopObservation struct {
	FrameRef         string   `json:"frame_ref"`
	FrameDigest      string   `json:"frame_digest"`
	Width            int      `json:"width"`
	Height           int      `json:"height"`
	MaskedRegions    [][4]int `json:"masked_regions"`
	VisibleWindowIDs []string `json:"visible_window_ids"`
}

type LoopWindow struct {
	WindowID   string `json:"window_id"`
	ClientRect [4]int `json:"client_rect"`
}

type LoopFunctionGoal struct {
	Expect     string `json:"expect"`
	TextLen    int    `json:"text_len"`
	TextDigest string `json:"text_digest"`
}

type LoopState struct {
	Step             int   `json:"step"`
	StepsRemaining   int   `json:"steps_remaining"`
	ActionsRemaining int   `json:"actions_remaining"`
	RetriesRemaining int   `json:"retries_remaining"`
	ElapsedMs        int64 `json:"elapsed_ms"`
	TimeRemainingMs  int64 `json:"time_remaining_ms"`
}

type LoopStepRequest struct {
	RequestID      string           `json:"request_id"`
	GrantID        string           `json:"grant_id"`
	FunctionTool   string           `json:"function_tool"`
	TargetProcess  string           `json:"target_process"`
	Window         LoopWindow       `json:"window"`
	FunctionGoal   LoopFunctionGoal `json:"function_goal"`
	AllowedActions []string         `json:"allowed_actions"`
	LoopState      LoopState        `json:"loop_state"`
	Observation    LoopObservation  `json:"observation"`
	ModelRef       string           `json:"model_ref"`
	StepTimeoutMs  int64            `json:"step_timeout_ms"`
}

type LoopControl struct {
	Role        string  `json:"role,omitempty"`
	BBox        [4]int  `json:"bbox"`
	Confidence  float64 `json:"confidence"`
	LabelDigest string  `json:"label_digest,omitempty"`
}

type LoopUIUnderstanding struct {
	Known      bool          `json:"known"`
	Controls   []LoopControl `json:"controls,omitempty"`
	Confidence float64       `json:"confidence"`
}

type LoopProposalTarget struct {
	WindowID string `json:"window_id"`
	BBox     [4]int `json:"bbox"`
}

type LoopProposalAction struct {
	Action     string             `json:"action"`
	Target     LoopProposalTarget `json:"target"`
	Text       string             `json:"text,omitempty"`
	TextDigest string             `json:"text_digest,omitempty"`
	ReasonCode string             `json:"reason_code,omitempty"`
	Confidence float64            `json:"confidence"`
}

type LoopModelReply struct {
	RequestID       string              `json:"request_id"`
	Kind            string              `json:"kind"`
	UIUnderstanding LoopUIUnderstanding `json:"ui_understanding"`
	Proposal        *LoopProposalAction `json:"proposal,omitempty"`
	ModelID         string              `json:"model_id"`
	ModelVersion    string              `json:"model_version"`
	ModelDigest     string              `json:"model_digest"`
	LatencyMs       int64               `json:"latency_ms"`
}

type LoopModel interface {
	Propose(ctx context.Context, req LoopStepRequest) (*LoopModelReply, error)
}

type UnavailableLoopModel struct{}

func (UnavailableLoopModel) Propose(ctx context.Context, req LoopStepRequest) (*LoopModelReply, error) {
	return nil, errors.New("execution_loop model runtime unavailable")
}

func ParseLoopReply(raw []byte) (*LoopModelReply, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var reply LoopModelReply
	if err := dec.Decode(&reply); err != nil {
		return nil, err
	}
	if reply.Kind != "proposal" && reply.Kind != "unknown_ui" && reply.Kind != "error" {
		return nil, errors.New("invalid loop reply kind")
	}
	if reply.Kind == "proposal" && reply.Proposal == nil {
		return nil, errors.New("proposal reply missing proposal")
	}
	if reply.Proposal != nil && !validLoopActionName(reply.Proposal.Action) {
		return nil, errors.New("invalid proposal action")
	}
	return &reply, nil
}

func validLoopActionName(a string) bool {
	switch a {
	case "click", "type_text", "key_press", "scroll", "wait", "noop", "done":
		return true
	}
	return false
}
