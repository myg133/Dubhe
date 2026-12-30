package touchpoint

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"agentos/shared/anchorloop"
)

type PerceptionConfig struct {
	ExecutionLoop ExecutionLoopConfig `json:"execution_loop"`
}

type EvidenceLoopConfig struct {
	FramesMax  int    `json:"frames_max"`
	FrameTTLMs int64  `json:"frame_ttl_ms"`
	MaskPolicy string `json:"mask_policy"`
}

type ExecutionLoopConfig struct {
	Enabled                bool               `json:"enabled"`
	Mode                   string             `json:"mode"`
	ModelRef               string             `json:"model_ref,omitempty"`
	StepTimeoutMs          int64              `json:"step_timeout_ms"`
	TimeBudgetMs           int64              `json:"time_budget_ms"`
	MaxSteps               int                `json:"max_steps"`
	MaxActions             int                `json:"max_actions"`
	MaxChars               int                `json:"max_chars"`
	MaxRetries             int                `json:"max_retries"`
	LowConfidenceThreshold float64            `json:"low_confidence_threshold"`
	MaxConcurrent          int                `json:"max_concurrent"`
	Evidence               EvidenceLoopConfig `json:"evidence"`
	AllowedActions         []string           `json:"allowed_actions"`
	MemoryLimitMB          int                `json:"memory_limit_mb"`
}

var modelRefPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+@[0-9]+\.[0-9]+\.[0-9]+#sha256:[0-9a-f]{64}$`)

func (c *ExecutionLoopConfig) applyDefaults() {
	if c.Mode == "" {
		c.Mode = anchorloop.ExecutionModeVerifyOnly
	}
	if c.StepTimeoutMs == 0 {
		c.StepTimeoutMs = anchorloop.DefaultStepTimeoutMs
	}
	if c.TimeBudgetMs == 0 {
		c.TimeBudgetMs = anchorloop.DefaultTimeBudgetMs
	}
	if c.MaxSteps == 0 {
		c.MaxSteps = anchorloop.DefaultMaxSteps
	}
	if c.MaxActions == 0 {
		c.MaxActions = anchorloop.DefaultMaxActions
	}
	if c.MaxChars == 0 {
		c.MaxChars = anchorloop.DefaultMaxChars
	}
	if c.MaxRetries == 0 {
		c.MaxRetries = anchorloop.DefaultMaxRetries
	}
	if c.LowConfidenceThreshold == 0 {
		c.LowConfidenceThreshold = anchorloop.DefaultLowConfidence
	}
	if c.MaxConcurrent == 0 {
		c.MaxConcurrent = 1
	}
	if c.Evidence.FramesMax == 0 {
		c.Evidence.FramesMax = anchorloop.DefaultFramesMax
	}
	if c.Evidence.FrameTTLMs == 0 {
		c.Evidence.FrameTTLMs = anchorloop.DefaultFrameTTLMs
	}
	if c.Evidence.MaskPolicy == "" {
		c.Evidence.MaskPolicy = "inherit_desktop"
	}
	if len(c.AllowedActions) == 0 {
		c.AllowedActions = append([]string(nil), anchorloop.DefaultAllowedActions...)
	}
	if c.MemoryLimitMB == 0 {
		c.MemoryLimitMB = 512
	}
}

func (c ExecutionLoopConfig) bounds() anchorloop.Bounds {
	return anchorloop.Bounds{
		MaxSteps: c.MaxSteps, MaxActions: c.MaxActions, MaxChars: c.MaxChars,
		MaxRetries: c.MaxRetries, TimeBudgetMs: c.TimeBudgetMs,
		StepTimeoutMs: c.StepTimeoutMs, TTLMs: anchorloop.DefaultTTLMs,
	}
}

func validateLoopActions(actions []string) error {
	if len(actions) > len(anchorloop.DefaultAllowedActions) {
		return errors.New("execution_loop.allowed_actions has too many entries")
	}
	for _, a := range actions {
		if !anchorloop.ValidAction(a) {
			return fmt.Errorf("execution_loop.allowed_actions contains invalid action %q", a)
		}
	}
	return nil
}

func (c ExecutionLoopConfig) validateMode() error {
	switch c.Mode {
	case anchorloop.ExecutionModeVerifyOnly, anchorloop.ExecutionModeBoundedLoop:
	default:
		return fmt.Errorf("execution_loop.mode %q must be verify_only or bounded_loop", c.Mode)
	}
	if c.ModelRef != "" && !modelRefPattern.MatchString(c.ModelRef) {
		return errors.New("execution_loop.model_ref must be name@semver#sha256:<64 hex>")
	}
	if strings.TrimSpace(c.ModelRef) == "" && c.Mode == anchorloop.ExecutionModeBoundedLoop {
		return errors.New("execution_loop.model_ref is required in bounded_loop mode")
	}
	return nil
}

func (c ExecutionLoopConfig) validateLimits() error {
	if err := c.bounds().ValidateWithinHard(); err != nil {
		return fmt.Errorf("execution_loop: %w", err)
	}
	if c.LowConfidenceThreshold <= 0 || c.LowConfidenceThreshold > 1 {
		return errors.New("execution_loop.low_confidence_threshold must be within (0,1]")
	}
	if c.MaxConcurrent != 1 {
		return errors.New("execution_loop.max_concurrent must be 1")
	}
	if c.MemoryLimitMB < 64 || c.MemoryLimitMB > 4096 {
		return errors.New("execution_loop.memory_limit_mb must be 64..4096")
	}
	return validateLoopActions(c.AllowedActions)
}

func (c ExecutionLoopConfig) validateEvidenceConfig() error {
	if c.Evidence.FramesMax < 1 || c.Evidence.FramesMax > anchorloop.DefaultFramesMax {
		return fmt.Errorf("execution_loop.evidence.frames_max must be 1..%d", anchorloop.DefaultFramesMax)
	}
	if c.Evidence.FrameTTLMs < 1 || c.Evidence.FrameTTLMs > 60000 {
		return errors.New("execution_loop.evidence.frame_ttl_ms must be 1..60000")
	}
	if c.Evidence.MaskPolicy != "inherit_desktop" && c.Evidence.MaskPolicy != "crop" && c.Evidence.MaskPolicy != "mosaic" {
		return errors.New("execution_loop.evidence.mask_policy must be inherit_desktop, mosaic or crop")
	}
	return nil
}

func (c ExecutionLoopConfig) validate() error {
	if !c.Enabled {
		return nil
	}
	if err := c.validateMode(); err != nil {
		return err
	}
	if err := c.validateLimits(); err != nil {
		return err
	}
	return c.validateEvidenceConfig()
}
