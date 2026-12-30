package anchorloop

const (
	PolicyVersion               = "bounded-loop.v1"
	ExecutionModeBoundedLoop    = "bounded_loop"
	ExecutionModePerAction      = "per_action"
	ExecutionModeVerifyOnly     = "verify_only"
	ShadowVerifyOnly            = "verify_only"
	DefaultMaxSteps             = 12
	DefaultMaxActions           = 10
	DefaultMaxChars             = 2000
	DefaultMaxRetries           = 2
	DefaultTimeBudgetMs         = 20000
	DefaultStepTimeoutMs        = 1500
	DefaultTTLMs                = 120000
	DefaultFramesMax            = 12
	DefaultFrameTTLMs           = 5000
	DefaultLowConfidence        = 0.75
	HardMaxSteps                = 30
	HardMaxActions              = 24
	HardMaxTimeBudgetMs         = 60000
	HardMaxTTLMs                = 600000
	DefaultSamplingRateS2       = 0.15
	DefaultCircuitFailures      = 3
	DefaultEvidenceRetentionDay = 30
	EvidencePolicyDefault       = "masked_frames+action_log+selfcheck"
)

var DefaultAllowedActions = []string{"click", "type_text", "key_press", "scroll", "wait", "noop", "done"}

const (
	StopDone               = "done"
	StopMaxSteps           = "max_steps"
	StopMaxActions         = "max_actions"
	StopMaxChars           = "max_chars"
	StopMaxRetries         = "max_retries"
	StopTimeBudget         = "time_budget"
	StopTTLExpired         = "ttl_expired"
	StopLowConfidence      = "low_confidence"
	StopUnknownUI          = "unknown_ui"
	StopWindowChanged      = "window_changed"
	StopProcessNotAllowed  = "process_not_allowed"
	StopRegionViolation    = "region_violation"
	StopTargetNotAllowed   = "target_not_allowed"
	StopActionNotAllowed   = "action_not_allowed"
	StopTextForbidden      = "text_forbidden"
	StopSelfcheckFailed    = "selfcheck_failed"
	StopModelError         = "model_error"
	StopModelTimeout       = "model_timeout"
	StopInvalidProposal    = "invalid_proposal"
	StopLocalEstop         = "local_estop"
	StopEstopActive        = "estop_active"
	StopTakeoverActive     = "takeover_active"
	StopChannelLost        = "channel_lost"
	StopCancelled          = "cancelled"
	StopBudgetExhausted    = "budget_exhausted"
	ReasonToolNotExposed   = "tool_not_exposed"
	ReasonBoundedForbidden = "bounded_tool_forbidden"
	ReasonGrantInvalid     = "bounded_grant_invalid"
	ReasonGrantExpired     = "bounded_grant_expired"
	ReasonGrantConsumed    = "bounded_grant_consumed"
	ReasonGrantBusy        = "bounded_grant_busy"
	ReasonGrantBinding     = "bounded_grant_binding_mismatch"
)

type ActionTypes struct{}

func ValidAction(action string) bool {
	for _, a := range DefaultAllowedActions {
		if a == action {
			return true
		}
	}
	return false
}

func ValidStopReason(reason string) bool {
	switch reason {
	case StopDone, StopMaxSteps, StopMaxActions, StopMaxChars, StopMaxRetries, StopTimeBudget,
		StopTTLExpired, StopLowConfidence, StopUnknownUI, StopWindowChanged, StopProcessNotAllowed,
		StopRegionViolation, StopTargetNotAllowed, StopActionNotAllowed, StopTextForbidden,
		StopSelfcheckFailed, StopModelError, StopModelTimeout, StopInvalidProposal, StopLocalEstop,
		StopEstopActive, StopTakeoverActive, StopChannelLost, StopCancelled, StopBudgetExhausted:
		return true
	}
	return false
}
