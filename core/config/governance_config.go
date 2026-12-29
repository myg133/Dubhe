package config

import (
	"errors"
	"fmt"
	"strings"
)

type FunnelConfig struct {
	Rules []FunnelRule `json:"rules"`
	Storm StormConfig  `json:"storm"`
}

type FunnelRule struct {
	ID        string `json:"id"`
	Source    string `json:"source"`
	EventType string `json:"event_type"`
	Field     string `json:"field"`
	Op        string `json:"op"`
	Value     any    `json:"value"`
}

type StormConfig struct {
	WindowMs     int64 `json:"window_ms"`
	MaxPerWindow int   `json:"max_per_window"`
}

type TriggerConfig struct {
	TriggerID           string             `json:"trigger_id"`
	Enabled             bool               `json:"enabled"`
	DeptID              string             `json:"dept_id"`
	Requester           string             `json:"requester"`
	RequesterScope      []string           `json:"requester_scope"`
	MaxSensitivity      string             `json:"max_sensitivity"`
	SourceTouchpoint    string             `json:"source_touchpoint"`
	Source              string             `json:"source"`
	EventType           string             `json:"event_type"`
	Conditions          []Condition        `json:"conditions"`
	TargetSkill         string             `json:"target_skill"`
	SkillVersion        string             `json:"skill_version"`
	ModelTier           string             `json:"model_tier"`
	IntentTemplate      string             `json:"intent_template"`
	Budget              BudgetConfig       `json:"budget"`
	WakeupTotalLimit    *int32             `json:"wakeup_total_limit,omitempty"`
	WakeupQuotaPerMin   int                `json:"wakeup_quota_per_min"`
	WakeupExhaustedMode string             `json:"wakeup_exhausted_mode,omitempty"`
	PolicyVersion       string             `json:"policy_version"`
	LocalPrefilter      bool               `json:"local_prefilter"`
	PolicyRules         *PolicyRulesConfig `json:"policy_rules,omitempty"`
}

func (t TriggerConfig) EffectiveWakeupTotalLimit() int32 {
	if t.WakeupTotalLimit != nil {
		return *t.WakeupTotalLimit
	}
	return t.Budget.MaxWakeups
}

func (t *TriggerConfig) ApplyWakeupTotalLimitDefault() {
	if t.WakeupTotalLimit == nil && t.Budget.MaxWakeups > 0 {
		v := t.Budget.MaxWakeups
		t.WakeupTotalLimit = &v
	}
}

type Condition struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value any    `json:"value"`
}

type BudgetConfig struct {
	MaxToolCalls  int32   `json:"max_tool_calls"`
	MaxWallTimeMs int64   `json:"max_wall_time_ms"`
	MaxTokens     int64   `json:"max_tokens"`
	MaxCostUsd    float64 `json:"max_cost_usd"`
	MaxWakeups    int32   `json:"max_wakeups"`
}

func EffectiveBudgetLimits(in BudgetConfig) BudgetConfig {
	out := BudgetConfig{MaxToolCalls: 64, MaxWallTimeMs: 600_000, MaxTokens: 16384, MaxCostUsd: 1.0, MaxWakeups: 1000}
	if in.MaxToolCalls > 0 {
		out.MaxToolCalls = in.MaxToolCalls
	}
	if in.MaxWallTimeMs > 0 {
		out.MaxWallTimeMs = in.MaxWallTimeMs
	}
	if in.MaxTokens > 0 {
		out.MaxTokens = in.MaxTokens
	}
	if in.MaxCostUsd > 0 {
		out.MaxCostUsd = in.MaxCostUsd
	}
	if in.MaxWakeups > 0 {
		out.MaxWakeups = in.MaxWakeups
	}
	return out
}

func ValidateBudgetExtension(base, ext, limits BudgetConfig) (BudgetConfig, error) {
	if ext.MaxToolCalls < 0 || ext.MaxWallTimeMs < 0 || ext.MaxTokens < 0 || ext.MaxCostUsd < 0 || ext.MaxWakeups < 0 {
		return BudgetConfig{}, errors.New("budget extension values must be positive")
	}
	if ext.MaxToolCalls == 0 && ext.MaxWallTimeMs == 0 && ext.MaxTokens == 0 && ext.MaxCostUsd == 0 && ext.MaxWakeups == 0 {
		return BudgetConfig{}, errors.New("budget extension must add at least one positive dimension")
	}
	out := BudgetConfig{
		MaxToolCalls:  base.MaxToolCalls + ext.MaxToolCalls,
		MaxWallTimeMs: base.MaxWallTimeMs + ext.MaxWallTimeMs,
		MaxTokens:     base.MaxTokens + ext.MaxTokens,
		MaxCostUsd:    base.MaxCostUsd + ext.MaxCostUsd,
		MaxWakeups:    base.MaxWakeups + ext.MaxWakeups,
	}
	if out.MaxToolCalls < base.MaxToolCalls || out.MaxWallTimeMs < base.MaxWallTimeMs || out.MaxTokens < base.MaxTokens || out.MaxWakeups < base.MaxWakeups {
		return BudgetConfig{}, errors.New("budget extension overflows")
	}
	if out.MaxToolCalls > limits.MaxToolCalls {
		return BudgetConfig{}, fmt.Errorf("budget extension exceeds max_tool_calls limit %d", limits.MaxToolCalls)
	}
	if out.MaxWallTimeMs > limits.MaxWallTimeMs {
		return BudgetConfig{}, fmt.Errorf("budget extension exceeds max_wall_time_ms limit %d", limits.MaxWallTimeMs)
	}
	if out.MaxTokens > limits.MaxTokens {
		return BudgetConfig{}, fmt.Errorf("budget extension exceeds max_tokens limit %d", limits.MaxTokens)
	}
	if out.MaxCostUsd > limits.MaxCostUsd {
		return BudgetConfig{}, fmt.Errorf("budget extension exceeds max_cost_usd limit %g", limits.MaxCostUsd)
	}
	if out.MaxWakeups > limits.MaxWakeups {
		return BudgetConfig{}, fmt.Errorf("budget extension exceeds max_wakeups limit %d", limits.MaxWakeups)
	}
	return out, nil
}

type BudgetsConfig struct {
	Default            BudgetConfig `json:"default"`
	WakeupQuotaPerMin  int          `json:"wakeup_quota_per_min"`
	WakeupWarnPercent  int          `json:"wakeup_warn_percent,omitempty"`
	OnExceeded         string       `json:"on_exceeded"`
	ExtensionTimeoutMs int64        `json:"extension_timeout_ms"`
}

func (c *Config) EffectiveWakeupWarnPercent() int {
	if c == nil || c.Budgets.WakeupWarnPercent <= 0 {
		return 80
	}
	return c.Budgets.WakeupWarnPercent
}

type WindowQuota struct {
	PerMin  int `json:"per_min"`
	PerHour int `json:"per_hour"`
	PerDay  int `json:"per_day"`
}

type QuotaConfig struct {
	Dept    WindowQuota `json:"dept"`
	Source  WindowQuota `json:"source"`
	Trigger WindowQuota `json:"trigger"`
}

type ApproversConfig struct {
	Allowed         []string        `json:"allowed"`
	Roles           []string        `json:"roles"`
	CredentialTTLMs int64           `json:"credential_ttl_ms"`
	ApprovalTTLMs   int64           `json:"approval_ttl_ms"`
	Levels          []ApproverLevel `json:"levels,omitempty"`
}

type ApproverLevel struct {
	ID           string   `json:"id,omitempty"`
	DeptID       string   `json:"dept_id,omitempty"`
	TouchpointID string   `json:"touchpoint_id,omitempty"`
	Tool         string   `json:"tool,omitempty"`
	Risk         string   `json:"risk,omitempty"`
	Allowed      []string `json:"allowed,omitempty"`
	Roles        []string `json:"roles,omitempty"`
}

type ApprovalsConfig struct {
	Notify NotifyConfig `json:"notify"`
}

type NotifyConfig struct {
	Enabled            bool     `json:"enabled"`
	WebhookURL         string   `json:"webhook_url,omitempty"`
	WebhookSecretEnv   string   `json:"webhook_secret_env,omitempty"`
	IMTargets          []string `json:"im_targets,omitempty"`
	TimeoutMs          int64    `json:"timeout_ms,omitempty"`
	MaxAttempts        int      `json:"max_attempts,omitempty"`
	BackoffMs          int64    `json:"backoff_ms,omitempty"`
	ReminderIntervalMs int64    `json:"reminder_interval_ms,omitempty"`
}

type CommandConfig struct {
	TimeoutMs         int64 `json:"timeout_ms"`
	MaxAttempts       int32 `json:"max_attempts"`
	ReconcileAttempts int32 `json:"reconcile_attempts"`
	TokenTTLMs        int64 `json:"token_ttl_ms"`
}

type ReconcileConfig struct {
	Enabled             bool  `json:"enabled"`
	InProgressMaxWaitMs int64 `json:"in_progress_max_wait_ms"`
	PollIntervalMs      int64 `json:"poll_interval_ms"`
}

type HealthConfig struct {
	DegradedLagMs      int64   `json:"degraded_lag_ms"`
	DegradedQueueDepth int     `json:"degraded_queue_depth"`
	DegradedErrorRate  float64 `json:"degraded_error_rate"`
	DegradedMinEvents  int64   `json:"degraded_min_events"`
	RecoverLagMs       int64   `json:"recover_lag_ms"`
	RecoverQueueDepth  int     `json:"recover_queue_depth"`
}

type ApprovalConfig struct {
	Mode           string `json:"mode"`
	SLAMs          int64  `json:"sla_ms,omitempty"`
	RemindBeforeMs int64  `json:"remind_before_ms,omitempty"`
}

func (c *Config) ApprovalSLA() int64 {
	if c.Approval.SLAMs > 0 {
		return c.Approval.SLAMs
	}
	return c.Approvers.ApprovalTTLMs
}

func (c *Config) ValidateApprovals() error {
	if c.Approval.SLAMs < 0 || c.Approval.RemindBeforeMs < 0 {
		return errors.New("config: approval sla_ms/remind_before_ms must be >= 0")
	}
	for i, lvl := range c.Approvers.Levels {
		if len(lvl.Allowed) == 0 && len(lvl.Roles) == 0 {
			return fmt.Errorf("config: approvers.levels[%d] requires allowed or roles", i)
		}
	}
	n := c.Approvals.Notify
	if n.TimeoutMs < 0 || n.BackoffMs < 0 || n.MaxAttempts < 0 || n.ReminderIntervalMs < 0 {
		return errors.New("config: approvals.notify timings must be >= 0")
	}
	if !n.Enabled {
		return nil
	}
	webhookURL := strings.TrimSpace(n.WebhookURL)
	if webhookURL != "" && !strings.HasPrefix(webhookURL, "http://") && !strings.HasPrefix(webhookURL, "https://") {
		return errors.New("config: approvals.notify.webhook_url must be an http(s) URL")
	}
	if webhookURL == "" && len(n.IMTargets) == 0 {
		return errors.New("config: approvals.notify.enabled requires webhook_url or im_targets")
	}
	if webhookURL != "" && strings.TrimSpace(n.WebhookSecretEnv) == "" {
		return errors.New("config: approvals.notify.webhook_secret_env is required when webhook_url is set")
	}
	for _, t := range n.IMTargets {
		if strings.TrimSpace(t) == "" {
			return errors.New("config: approvals.notify.im_targets must not contain empty targets")
		}
	}
	return nil
}
