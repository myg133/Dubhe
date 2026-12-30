package inference

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"agentos/core/config"
)

const (
	ErrorInvalidOutput       = "invalid_output"
	ErrorInvalidRequest      = "invalid_request"
	ErrorTimeout             = "timeout"
	ErrorRateLimited         = "rate_limited"
	ErrorUnavailable         = "unavailable"
	ErrorCanceled            = "canceled"
	ErrorNotConfigured       = "not_configured"
	ErrorNotImplemented      = "not_implemented"
	ErrorSensitivityExceeded = "sensitivity_exceeded"
	ErrorDLPBlocked          = "dlp_blocked"
)

type EvidenceImageRef struct {
	EvidenceID string `json:"evidence_id"`
	FrameRef   string `json:"frame_ref"`
	Digest     string `json:"digest"`
	MediaType  string `json:"media_type,omitempty"`
}

type ImageInputProvider interface {
	SupportsImageInput() bool
}

func SupportsImageInput(p Provider) bool {
	if p == nil {
		return false
	}
	if ip, ok := p.(ImageInputProvider); ok {
		return ip.SupportsImageInput()
	}
	return false
}

type SkillContext struct {
	TouchpointID  string
	SkillID       string
	Version       string
	Digest        string
	Content       string
	ProcedureJSON string
	BoundTools    []string
	SkillRef      string
	IsHistorical  bool
}

type ToolContext struct {
	Name                string
	Description         string
	SideEffect          string
	Sensitivity         string
	RequiredPermissions []string
	Idempotent          bool
	Rollback            string
}

type StepSummary struct {
	StepID    string
	ToolName  string
	Outcome   string
	ReceiptID string
}

type Request struct {
	TaskID             string
	RunID              string
	IntentID           string
	TriggerID          string
	DeptID             string
	Requester          string
	IntentSummary      string
	TraceID            string
	ModelTier          string
	ModelProfile       string
	MaxSensitivity     string
	Event              map[string]any
	Skill              *SkillContext
	Tools              []ToolContext
	Budget             config.BudgetConfig
	History            []StepSummary
	UserInputs         []string
	EvidenceImages     []EvidenceImageRef
	ValidationFeedback string
	StreamDisplay      func(delta string)
	guarded            bool
	provenance         *Provenance
}

type PlannedStep struct {
	ToolName       string         `json:"tool_name"`
	Params         map[string]any `json:"params"`
	Reason         string         `json:"reason"`
	ExpectedImpact string         `json:"expected_impact"`
}

type Decision struct {
	Summary           string        `json:"summary"`
	Steps             []PlannedStep `json:"steps"`
	ModelProfile      string        `json:"model_profile"`
	TokenUsage        int64         `json:"token_usage"`
	CostUsd           float64       `json:"cost_usd"`
	LatencyMs         int64         `json:"latency_ms"`
	NeedInput         string        `json:"need_input"`
	ProviderRequestID string        `json:"provider_request_id,omitempty"`
}

type PlanProposal = Decision
type ActionProposal = Decision
type Answer = Decision

type Provider interface {
	Name() string
	ModelProfile() string
	Decide(ctx context.Context, req *Request) (*Decision, error)
}

type ProviderError struct {
	Kind               string
	Retryable          bool
	Attempts           int
	Provider           string
	ModelProfile       string
	TokenUsage         int64
	CostUsd            float64
	StatusCode         int
	ErrorCode          string
	RetryAfterMs       int64
	RequestID          string
	Quota              bool
	ValidationFeedback string
	Cause              error
}

func (e *ProviderError) Error() string {
	if e == nil {
		return ""
	}
	kind := e.Kind
	if kind == "" {
		kind = "provider_error"
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s", kind, e.Cause.Error())
	}
	return kind
}

func (e *ProviderError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func AsProviderError(err error) (*ProviderError, bool) {
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe, true
	}
	return nil, false
}

func ParseDecision(content string) (*Decision, error) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil, fmt.Errorf("%s: empty model output", ErrorInvalidOutput)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &top); err != nil {
		return nil, fmt.Errorf("%s: not a structured decision JSON: %w", ErrorInvalidOutput, err)
	}
	if top == nil {
		return nil, fmt.Errorf("%s: decision must be a JSON object", ErrorInvalidOutput)
	}
	for k := range top {
		switch k {
		case "summary", "steps", "need_input":
		default:
			return nil, fmt.Errorf("%s: unknown field %q", ErrorInvalidOutput, k)
		}
	}
	if _, ok := top["summary"]; !ok {
		return nil, fmt.Errorf("%s: missing required field \"summary\"", ErrorInvalidOutput)
	}
	if _, ok := top["steps"]; !ok {
		return nil, fmt.Errorf("%s: missing required field \"steps\"", ErrorInvalidOutput)
	}
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	var dec Decision
	if err := decoder.Decode(&dec); err != nil {
		return nil, fmt.Errorf("%s: not a structured decision JSON: %w", ErrorInvalidOutput, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("%s: trailing data after decision JSON", ErrorInvalidOutput)
	}
	if len(dec.Steps) == 0 && strings.TrimSpace(dec.NeedInput) == "" {
		return nil, fmt.Errorf("%s: decision has neither steps nor need_input", ErrorInvalidOutput)
	}
	for i, step := range dec.Steps {
		if strings.TrimSpace(step.ToolName) == "" {
			return nil, fmt.Errorf("%s: step %d missing tool_name", ErrorInvalidOutput, i+1)
		}
	}
	return &dec, nil
}

func New(cfg *config.Config) (Provider, error) {
	if strings.EqualFold(strings.TrimSpace(cfg.DeploymentMode), "production") {
		if cfg.Inference.Provider != "anspire" {
			return nil, fmt.Errorf("inference: deployment_mode=production requires provider \"anspire\", got %q", cfg.Inference.Provider)
		}
		if strings.TrimSpace(cfg.Inference.OpenAI.BaseURLEnv) != "" || strings.TrimSpace(cfg.Inference.OpenAI.APIKeyEnv) != "" || strings.TrimSpace(cfg.Inference.OpenAI.ModelEnv) != "" {
			return nil, fmt.Errorf("inference: direct openai-compatible endpoint configuration is forbidden in production")
		}
	}
	var base Provider
	switch cfg.Inference.Provider {
	case "mock":
		base = NewMock(cfg.Inference.ModelProfile)
	case "openai-compatible":
		base = NewOpenAICompat(cfg.Inference.OpenAI)
	case "anspire":
		ac := cfg.Inference.Anspire
		ac.ModelPrices = cfg.ModelPrices
		base = NewAnspire(ac)
	default:
		return nil, fmt.Errorf("inference: unknown provider %q", cfg.Inference.Provider)
	}
	attempts := cfg.Inference.MaxAttempts
	if attempts <= 0 || cfg.Inference.Provider == "mock" {
		attempts = 1
	}
	maxRetryAfter := time.Duration(cfg.Inference.Anspire.MaxRetryAfterMs) * time.Millisecond
	return NewWithRetry(base, RetryOptions{
		MaxAttempts:   attempts,
		Backoff:       time.Duration(cfg.Inference.BackoffMs) * time.Millisecond,
		Timeout:       time.Duration(cfg.Inference.TimeoutMs) * time.Millisecond,
		MaxRetryAfter: maxRetryAfter,
	}), nil
}

type RetryOptions struct {
	MaxAttempts   int
	Backoff       time.Duration
	Timeout       time.Duration
	MaxRetryAfter time.Duration
}

type retryProvider struct {
	base Provider
	opt  RetryOptions
}

func NewWithRetry(base Provider, opt RetryOptions) Provider {
	if opt.MaxAttempts <= 0 {
		opt.MaxAttempts = 1
	}
	return &retryProvider{base: base, opt: opt}
}

func (p *retryProvider) Name() string         { return p.base.Name() }
func (p *retryProvider) ModelProfile() string { return p.base.ModelProfile() }

func budgetBlocksRetry(b config.BudgetConfig, tokens int64, cost float64, elapsed time.Duration) bool {
	if b.MaxTokens > 0 && tokens >= b.MaxTokens {
		return true
	}
	if b.MaxCostUsd > 0 && cost >= b.MaxCostUsd {
		return true
	}
	if b.MaxWallTimeMs > 0 && elapsed >= time.Duration(b.MaxWallTimeMs)*time.Millisecond {
		return true
	}
	return false
}

func (p *retryProvider) Decide(ctx context.Context, req *Request) (*Decision, error) {
	var extraTokens int64
	var extraCost float64
	var lastErr *ProviderError
	start := time.Now()
	attempts := p.opt.MaxAttempts
	if attempts <= 0 {
		attempts = 1
	}
	validationRetries := 0
	attemptReq := req
	for i := 0; i < attempts; i++ {
		if err := ctx.Err(); err != nil {
			return nil, &ProviderError{Kind: ErrorCanceled, Retryable: false, Attempts: i, Provider: p.base.Name(), ModelProfile: p.base.ModelProfile(), TokenUsage: extraTokens, CostUsd: extraCost, Cause: err}
		}
		callCtx := ctx
		var cancel context.CancelFunc
		if p.opt.Timeout > 0 {
			callCtx, cancel = context.WithTimeout(ctx, p.opt.Timeout)
		}
		dec, err := p.base.Decide(callCtx, attemptReq)
		if cancel != nil {
			cancel()
		}
		if err == nil {
			if dec == nil {
				dec = &Decision{}
			}
			dec.ModelProfile = strings.TrimSpace(dec.ModelProfile)
			if dec.ModelProfile == "" {
				dec.ModelProfile = p.base.ModelProfile()
			}
			dec.TokenUsage += extraTokens
			dec.CostUsd += extraCost
			dec.LatencyMs = time.Since(start).Milliseconds()
			return dec, nil
		}
		pe := p.classify(err, i+1)
		extraTokens += pe.TokenUsage
		extraCost += pe.CostUsd
		pe.TokenUsage = extraTokens
		pe.CostUsd = extraCost
		if pe.ModelProfile == "" {
			pe.ModelProfile = p.base.ModelProfile()
		}
		lastErr = pe
		if pe.Kind == ErrorInvalidOutput && pe.ValidationFeedback != "" {
			pe.Attempts = i + 1
			if validationRetries >= 1 || i == attempts-1 || budgetBlocksRetry(reqBudget(attemptReq), extraTokens, extraCost, time.Since(start)) || ctx.Err() != nil {
				pe.Retryable = false
				return nil, pe
			}
			validationRetries++
			copied := *attemptReq
			copied.ValidationFeedback = pe.ValidationFeedback
			attemptReq = &copied
			continue
		}
		if validationRetries > 0 && pe.Kind == ErrorInvalidOutput {
			pe.Attempts = i + 1
			pe.Retryable = false
			return nil, pe
		}
		if !pe.Retryable || i == attempts-1 || budgetBlocksRetry(reqBudget(attemptReq), extraTokens, extraCost, time.Since(start)) {
			pe.Attempts = i + 1
			if budgetBlocksRetry(reqBudget(attemptReq), extraTokens, extraCost, time.Since(start)) {
				pe.Retryable = false
			}
			return nil, pe
		}
		delay := time.Duration(0)
		if p.opt.Backoff > 0 {
			delay = p.opt.Backoff << uint(i)
		}
		if pe.RetryAfterMs > 0 {
			ra := time.Duration(pe.RetryAfterMs) * time.Millisecond
			if ra > delay {
				delay = ra
			}
			maxRA := p.opt.MaxRetryAfter
			if maxRA <= 0 {
				maxRA = 30 * time.Second
			}
			if ra > maxRA {
				pe.Retryable = false
				pe.Attempts = i + 1
				return nil, pe
			}
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, &ProviderError{Kind: ErrorCanceled, Retryable: false, Attempts: i + 1, Provider: p.base.Name(), ModelProfile: p.base.ModelProfile(), TokenUsage: extraTokens, CostUsd: extraCost, Cause: ctx.Err()}
			case <-timer.C:
			}
		}
	}
	if lastErr == nil {
		lastErr = &ProviderError{Kind: ErrorUnavailable, Retryable: false, Attempts: attempts, Provider: p.base.Name(), ModelProfile: p.base.ModelProfile()}
	}
	return nil, lastErr
}

func reqBudget(req *Request) config.BudgetConfig {
	if req == nil {
		return config.BudgetConfig{}
	}
	return req.Budget
}

func (p *retryProvider) classify(err error, attempt int) *ProviderError {
	if pe, ok := AsProviderError(err); ok {
		cp := *pe
		if cp.Provider == "" {
			cp.Provider = p.base.Name()
		}
		if cp.Attempts == 0 {
			cp.Attempts = attempt
		}
		return &cp
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &ProviderError{Kind: ErrorTimeout, Retryable: true, Attempts: attempt, Provider: p.base.Name(), ModelProfile: p.base.ModelProfile(), Cause: err}
	}
	if errors.Is(err, context.Canceled) {
		return &ProviderError{Kind: ErrorCanceled, Retryable: false, Attempts: attempt, Provider: p.base.Name(), ModelProfile: p.base.ModelProfile(), Cause: err}
	}
	if p.base.Name() == "mock" {
		return &ProviderError{Kind: ErrorInvalidRequest, Retryable: false, Attempts: attempt, Provider: p.base.Name(), ModelProfile: p.base.ModelProfile(), Cause: err}
	}
	return &ProviderError{Kind: ErrorUnavailable, Retryable: true, Attempts: attempt, Provider: p.base.Name(), ModelProfile: p.base.ModelProfile(), Cause: err}
}

func EstimateTokens(s string) int64 {
	return int64(len(s)/4) + 1
}

func traceIDHex(traceID string) string {
	t := strings.ToLower(strings.TrimSpace(traceID))
	if len(t) == 32 {
		ok := true
		for i := 0; i < len(t); i++ {
			c := t[i]
			if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') {
				continue
			}
			ok = false
			break
		}
		if ok && t != strings.Repeat("0", 32) {
			return t
		}
	}
	sum := sha256.Sum256([]byte(traceID))
	return hex.EncodeToString(sum[:16])
}

func EventSummary(source, eventType, priority, sensitivity, eventID string, occurredAtMs int64, payload json.RawMessage) (map[string]any, error) {
	var p any
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, fmt.Errorf("event payload invalid json: %w", err)
		}
	}
	return map[string]any{
		"source":         source,
		"event_type":     eventType,
		"priority":       priority,
		"sensitivity":    sensitivity,
		"event_id":       eventID,
		"occurred_at_ms": occurredAtMs,
		"payload":        p,
	}, nil
}

type chatStreamUsage struct {
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	TotalTokens      int64 `json:"total_tokens"`
}

type chatStreamResult struct {
	Content string
	ID      string
	Model   string
	Usage   chatStreamUsage
}

type chatStreamChunk struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"delta"`
		Message struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"message"`
	} `json:"choices"`
	Usage *chatStreamUsage `json:"usage"`
}

func isEventStream(h http.Header) bool {
	if h == nil {
		return false
	}
	return strings.Contains(strings.ToLower(h.Get("Content-Type")), "text/event-stream")
}

func readChatStream(r io.Reader, display func(string)) (chatStreamResult, error) {
	var res chatStreamResult
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 2<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		var chunk chatStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return res, err
		}
		if chunk.ID != "" {
			res.ID = chunk.ID
		}
		if chunk.Model != "" {
			res.Model = chunk.Model
		}
		if chunk.Usage != nil {
			res.Usage = *chunk.Usage
		}
		for _, c := range chunk.Choices {
			if c.Delta.ReasoningContent != "" && display != nil {
				display(c.Delta.ReasoningContent)
			}
			if c.Delta.Content != "" {
				res.Content += c.Delta.Content
				if display != nil {
					display(c.Delta.Content)
				}
			}
			if c.Message.ReasoningContent != "" && display != nil {
				display(c.Message.ReasoningContent)
			}
			if c.Message.Content != "" {
				res.Content += c.Message.Content
				if display != nil {
					display(c.Message.Content)
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return res, err
	}
	return res, nil
}

func augmentWithValidationFeedback(content, feedback string) string {
	fb := strings.TrimSpace(feedback)
	if fb == "" {
		return content
	}
	return content + "\n\n上一次输出未通过严格 JSON Schema 校验：" + fb + "。请只输出符合 schema 的 JSON 对象（必须包含 summary 与 steps，可使用 need_input），不要输出未声明字段、Markdown 代码块或额外文本。"
}

func decisionValidationFeedback(err error) string {
	if err == nil {
		return ""
	}
	s := strings.TrimSpace(err.Error())
	if len(s) > 240 {
		s = s[:240]
	}
	return s
}
