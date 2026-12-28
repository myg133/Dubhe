package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	CoreID                string               `json:"core_id"`
	DeploymentMode        string               `json:"deployment_mode,omitempty"`
	GRPCListen            string               `json:"grpc_listen"`
	ControlListen         string               `json:"control_listen"`
	DataDir               string               `json:"data_dir"`
	KeyFile               string               `json:"key_file"`
	Temporal              TemporalConfig       `json:"temporal"`
	ColdStart             ColdStartConfig      `json:"cold_start"`
	ExpectedTouchpoints   []ExpectedTouchpoint `json:"expected_touchpoints"`
	Inference             InferenceConfig      `json:"inference"`
	Credit                CreditConfig         `json:"credit"`
	Heartbeat             HeartbeatConfig      `json:"heartbeat"`
	DedupWindowMs         int64                `json:"dedup_window_ms"`
	Funnel                FunnelConfig         `json:"funnel"`
	Triggers              []TriggerConfig      `json:"triggers"`
	Budgets               BudgetsConfig        `json:"budgets"`
	Approvers             ApproversConfig      `json:"approvers"`
	Approvals             ApprovalsConfig      `json:"approvals"`
	Command               CommandConfig        `json:"command"`
	Reconcile             ReconcileConfig      `json:"reconcile"`
	AdminTokenEnv         string               `json:"admin_token_env"`
	NorthboundListen      string               `json:"northbound_listen"`
	NorthboundBaseURL     string               `json:"northbound_base_url"`
	NorthboundTLSCertFile string               `json:"northbound_tls_cert_file"`
	NorthboundTLSKeyFile  string               `json:"northbound_tls_key_file"`
	ConsoleDir            string               `json:"console_dir"`
	OnboardingDir         string               `json:"onboarding_dir"`
	ProtocolVersion       string               `json:"protocol_version"`
	EventLogMaxEvents     int                  `json:"event_log_max_events"`
	Health                HealthConfig         `json:"health"`
	Approval              ApprovalConfig       `json:"approval"`
	Retention             RetentionConfig      `json:"retention"`
	Quota                 QuotaConfig          `json:"quota"`
	Compensation          CompensationConfig   `json:"compensation"`
	Audit                 AuditConfig          `json:"audit"`
	Security              SecurityConfig       `json:"security"`
	Situation             SituationConfig      `json:"situation"`
	Observability         ObservabilityConfig  `json:"observability"`
	Eval                  EvalConfig           `json:"eval"`
	Assets                AssetsConfig         `json:"assets"`
	Storage               StorageConfig        `json:"storage"`
	Registry              RegistryConfig       `json:"registry"`
	ObjectStore           ObjectStoreConfig    `json:"object_store"`
	Planning              PlanningConfig       `json:"planning"`
	Resilience            ResilienceConfig     `json:"resilience"`
	SelfAnchor            SelfAnchorConfig     `json:"self_anchor"`
	Bridge                BridgeConfig         `json:"bridge"`
}

const (
	DefaultMaxPlanSteps       = 12
	DefaultMaxCandidateTools  = 20
	DefaultTokenTTLAbsoluteMs = 300000
)

func (c *Config) EffectiveTokenTTLMaxMs() int64 {
	if c == nil || c.Security.Identity.TokenTTLMaxMs <= 0 {
		return 0
	}
	capMs := c.Security.Identity.TokenTTLMaxMs
	if capMs > DefaultTokenTTLAbsoluteMs {
		capMs = DefaultTokenTTLAbsoluteMs
	}
	return capMs
}

type PlanningConfig struct {
	Disabled          bool `json:"disabled,omitempty"`
	MaxSteps          int  `json:"max_steps,omitempty"`
	MaxCandidateTools int  `json:"max_candidate_tools,omitempty"`
}

const (
	DefaultCircuitBreakerFailureThreshold       = 3
	DefaultCircuitBreakerOpenMs           int64 = 30000
)

type ResilienceConfig struct {
	CircuitBreaker CircuitBreakerConfig `json:"circuit_breaker"`
}

type CircuitBreakerConfig struct {
	Enabled          bool  `json:"enabled"`
	FailureThreshold int   `json:"failure_threshold,omitempty"`
	OpenMs           int64 `json:"open_ms,omitempty"`
}

func (c CircuitBreakerConfig) EffectiveFailureThreshold() int {
	if c.FailureThreshold <= 0 {
		return DefaultCircuitBreakerFailureThreshold
	}
	return c.FailureThreshold
}

func (c CircuitBreakerConfig) EffectiveOpenMs() int64 {
	if c.OpenMs <= 0 {
		return DefaultCircuitBreakerOpenMs
	}
	return c.OpenMs
}

func (c *Config) EffectiveMaxPlanSteps() int {
	if c == nil || c.Planning.Disabled {
		return 0
	}
	if c.Planning.MaxSteps <= 0 {
		return DefaultMaxPlanSteps
	}
	return c.Planning.MaxSteps
}

func (c *Config) EffectiveMaxCandidateTools() int {
	if c == nil || c.Planning.Disabled {
		return 0
	}
	if c.Planning.MaxCandidateTools <= 0 {
		return DefaultMaxCandidateTools
	}
	return c.Planning.MaxCandidateTools
}

type AssetsConfig struct {
	ContentRoot string `json:"content_root,omitempty"`
}

type StorageConfig struct {
	Driver             string                `json:"driver,omitempty"`
	InstanceID         string                `json:"instance_id,omitempty"`
	ConsumerLeaseTTLMs int64                 `json:"consumer_lease_ttl_ms,omitempty"`
	Postgres           PostgresStorageConfig `json:"postgres"`
}

type PostgresStorageConfig struct {
	DSNEnv string `json:"dsn_env,omitempty"`
}

type RegistryConfig struct {
	Driver string              `json:"driver,omitempty"`
	Redis  RedisRegistryConfig `json:"redis"`
}

type RedisRegistryConfig struct {
	AddrEnv        string `json:"addr_env,omitempty"`
	PasswordEnv    string `json:"password_env,omitempty"`
	RelaySecretEnv string `json:"relay_secret_env,omitempty"`
	DB             int    `json:"db,omitempty"`
	Prefix         string `json:"prefix,omitempty"`
	LeaseTTLMs     int64  `json:"lease_ttl_ms,omitempty"`
}

type ObjectStoreConfig struct {
	Driver       string `json:"driver,omitempty"`
	Dir          string `json:"dir,omitempty"`
	Endpoint     string `json:"endpoint,omitempty"`
	Bucket       string `json:"bucket,omitempty"`
	AccessKeyEnv string `json:"access_key_env,omitempty"`
	SecretKeyEnv string `json:"secret_key_env,omitempty"`
	Region       string `json:"region,omitempty"`
	Prefix       string `json:"prefix,omitempty"`
	UseSSL       bool   `json:"use_ssl,omitempty"`
}

type EvalConfig struct {
	SetPath            string            `json:"set_path,omitempty"`
	ModelTiers         map[string]string `json:"model_tiers,omitempty"`
	BudgetLimits       BudgetConfig      `json:"budget_limits"`
	AllowedPermissions []string          `json:"allowed_permissions,omitempty"`
	MaxSensitivity     string            `json:"max_sensitivity,omitempty"`
}

type PolicyRulesConfig struct {
	ForbiddenTools    []string       `json:"forbidden_tools,omitempty"`
	RequireApproval   *bool          `json:"require_approval,omitempty"`
	RequiredApprovals map[string]int `json:"required_approvals,omitempty"`
	RequireBoundTools *bool          `json:"require_bound_tools,omitempty"`
}

type ObservabilityConfig struct {
	ServiceName      string  `json:"service_name,omitempty"`
	OTLPEndpoint     string  `json:"otlp_endpoint,omitempty"`
	ExportIntervalMs int64   `json:"export_interval_ms,omitempty"`
	ExportTimeoutMs  int64   `json:"export_timeout_ms,omitempty"`
	LogFile          string  `json:"log_file,omitempty"`
	TraceSampleRate  float64 `json:"trace_sample_rate,omitempty"`
	MaxSpans         int     `json:"max_spans,omitempty"`
	MaxLogs          int     `json:"max_logs,omitempty"`
	Disabled         bool    `json:"disabled,omitempty"`
}

type SituationConfig struct {
	DefaultTTLMs        int64                   `json:"default_ttl_ms"`
	ReconcileIntervalMs int64                   `json:"reconcile_interval_ms"`
	Sources             []SituationSourceConfig `json:"sources"`
}

type SituationSourceConfig struct {
	Source                string `json:"source"`
	TTLMs                 int64  `json:"ttl_ms"`
	ReconcileIntervalMs   int64  `json:"reconcile_interval_ms"`
	AuthoritativeEntities bool   `json:"authoritative_entities"`
	AuthoritativeSystems  bool   `json:"authoritative_systems"`
	AuthoritativeEdges    bool   `json:"authoritative_edges"`
}

type SecurityConfig struct {
	Transport   TransportSecurity `json:"transport"`
	Identity    IdentitySecurity  `json:"identity"`
	Control     ControlSecurity   `json:"control"`
	CertMonitor CertMonitorConfig `json:"cert_monitor"`
}

type CertMonitorConfig struct {
	Enabled         bool         `json:"enabled"`
	WarnDays        int          `json:"warn_days"`
	CheckIntervalMs int64        `json:"check_interval_ms"`
	Certs           []CertTarget `json:"certs,omitempty"`
}

type CertTarget struct {
	Name string `json:"name"`
	Role string `json:"role"`
	Path string `json:"path"`
}

func (c *Config) CertMonitorTargets() []CertTarget {
	if len(c.Security.CertMonitor.Certs) > 0 {
		out := make([]CertTarget, 0, len(c.Security.CertMonitor.Certs))
		for _, t := range c.Security.CertMonitor.Certs {
			if strings.TrimSpace(t.Path) == "" {
				continue
			}
			name := strings.TrimSpace(t.Name)
			if name == "" {
				name = strings.TrimSpace(t.Role)
			}
			role := strings.TrimSpace(t.Role)
			if role == "" {
				role = "certificate"
			}
			out = append(out, CertTarget{Name: name, Role: role, Path: strings.TrimSpace(t.Path)})
		}
		return out
	}
	out := []CertTarget{}
	seen := map[string]bool{}
	add := func(name, role, path string) {
		path = strings.TrimSpace(path)
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		out = append(out, CertTarget{Name: name, Role: role, Path: path})
	}
	add("ca", "ca", c.Security.Transport.ClientCAFile)
	add("ca", "ca", c.Security.Transport.CAFile)
	add("southbound", "southbound", c.Security.Transport.ServerCertFile)
	add("northbound", "northbound", c.NorthboundTLSCertFile)
	return out
}

type TransportSecurity struct {
	Mode           string `json:"mode"`
	CAFile         string `json:"ca_file"`
	ServerCertFile string `json:"server_cert_file"`
	ServerKeyFile  string `json:"server_key_file"`
	ClientCAFile   string `json:"client_ca_file"`
	RevocationFile string `json:"revocation_file"`
	CRLFile        string `json:"crl_file"`
}

type IdentitySecurity struct {
	Provider      string                `json:"provider"`
	TrustDomain   string                `json:"trust_domain"`
	IdP           IdPSecurity           `json:"idp"`
	TokenExchange TokenExchangeSecurity `json:"token_exchange"`
	TokenTTLMaxMs int64                 `json:"token_ttl_max_ms,omitempty"`
}

type IdPSecurity struct {
	Issuer          string   `json:"issuer"`
	Audience        []string `json:"audience"`
	ControlAudience string   `json:"control_audience"`
	JWKSURL         string   `json:"jwks_url"`
	JWKSFile        string   `json:"jwks_file"`
	LocalKeyFile    string   `json:"local_key_file"`
	LocalKeyID      string   `json:"local_key_id"`
}

type TokenExchangeSecurity struct {
	Mode             string   `json:"mode"`
	TokenURL         string   `json:"token_url"`
	ClientID         string   `json:"client_id"`
	ClientSecretEnv  string   `json:"client_secret_env"`
	AllowedAudiences []string `json:"allowed_audiences"`
	TTLMs            int64    `json:"ttl_ms"`
	MaxTTLMs         int64    `json:"max_ttl_ms"`
}

type ControlSecurity struct {
	Tokens        []ControlTokenSecurity `json:"tokens"`
	TokenSubject  string                 `json:"token_subject"`
	TokenRoles    []string               `json:"token_roles"`
	MTLS          ControlMTLSSecurity    `json:"mtls"`
	Roles         RolePolicySecurity     `json:"roles"`
	ReadonlyCheck ReadonlyCheckSecurity  `json:"readonly_check"`
}

type ReadonlyCheckSecurity struct {
	Enabled      bool     `json:"enabled"`
	ToolSuffixes []string `json:"tool_suffixes,omitempty"`
	ParamField   string   `json:"param_field,omitempty"`
}

type RuntimeBudgetPolicy struct {
	TouchpointID  string       `json:"touchpoint_id"`
	PolicyVersion string       `json:"policy_version"`
	Budget        BudgetConfig `json:"budget"`
	EffectiveAtMs int64        `json:"effective_at_ms,omitempty"`
}

type ControlTokenSecurity struct {
	Env     string   `json:"env"`
	Subject string   `json:"subject"`
	Roles   []string `json:"roles"`
}

type ControlMTLSSecurity struct {
	Enabled           bool                  `json:"enabled"`
	ServerCertFile    string                `json:"server_cert_file"`
	ServerKeyFile     string                `json:"server_key_file"`
	ClientCAFile      string                `json:"client_ca_file"`
	RequireClientCert bool                  `json:"require_client_cert"`
	RoleBindings      []RoleBindingSecurity `json:"role_bindings"`
	DefaultRoles      []string              `json:"default_roles"`
}

type RoleBindingSecurity struct {
	Subject string   `json:"subject"`
	Roles   []string `json:"roles"`
}

type RolePolicySecurity struct {
	EstopGlobal []string `json:"estop_global"`
	EstopLocal  []string `json:"estop_local"`
	Takeover    []string `json:"takeover"`
	Replay      []string `json:"replay"`
	Ops         []string `json:"ops"`
	Auditor     []string `json:"auditor,omitempty"`
}

func IsLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type TemporalConfig struct {
	Address        string `json:"address"`
	Namespace      string `json:"namespace"`
	TaskQueue      string `json:"task_queue"`
	DeploymentName string `json:"deployment_name,omitempty"`
	WorkerVersion  string `json:"worker_version,omitempty"`
}

type ColdStartConfig struct {
	ExpectedTouchpoints []string `json:"expected_touchpoints"`
	MaxWaitMs           int64    `json:"max_wait_ms"`
}

type ExpectedTouchpoint struct {
	TouchpointID string `json:"touchpoint_id"`
	OwnerDept    string `json:"owner_dept"`
	Scope        string `json:"scope"`
	PublicKey    string `json:"public_key"`
}

type InferenceConfig struct {
	Provider     string           `json:"provider"`
	ModelProfile string           `json:"model_profile"`
	TimeoutMs    int              `json:"timeout_ms"`
	MaxAttempts  int              `json:"max_attempts"`
	BackoffMs    int              `json:"backoff_ms"`
	OpenAI       OpenAICompatConf `json:"openai"`
	Anspire      AnspireConf      `json:"anspire"`
}

type OpenAICompatConf struct {
	BaseURLEnv         string  `json:"base_url_env"`
	APIKeyEnv          string  `json:"api_key_env"`
	ModelEnv           string  `json:"model_env"`
	TimeoutMs          int     `json:"timeout_ms"`
	CostPer1KInputUsd  float64 `json:"cost_per_1k_input_usd"`
	CostPer1KOutputUsd float64 `json:"cost_per_1k_output_usd"`
}

type AnspireConf struct {
	BaseURLEnv       string                    `json:"base_url_env"`
	APIKeyEnv        string                    `json:"api_key_env"`
	ModelEnv         string                    `json:"model_env"`
	TimeoutMs        int                       `json:"timeout_ms"`
	MaxAttempts      int                       `json:"max_attempts"`
	TierMap          map[string]string         `json:"tier_map"`
	ChatPath         string                    `json:"chat_path"`
	ResponseFormat   string                    `json:"response_format"`
	MaxSensitivity   string                    `json:"max_sensitivity"`
	Pricing          map[string]ModelPriceConf `json:"pricing"`
	MaxRetryAfterMs  int64                     `json:"max_retry_after_ms"`
	DLPGuardDisabled bool                      `json:"dlp_guard_disabled"`
	AllowedHosts     []string                  `json:"allowed_hosts,omitempty"`
}

type ModelPriceConf struct {
	InputPer1KUsd  float64 `json:"input_per_1k_usd"`
	OutputPer1KUsd float64 `json:"output_per_1k_usd"`
}

type CreditConfig struct {
	Window        int32 `json:"window"`
	LowWatermark  int32 `json:"low_watermark"`
	HighWatermark int32 `json:"high_watermark"`
	RetryAfterMs  int32 `json:"retry_after_ms"`
}

type HeartbeatConfig struct {
	IntervalMs int64 `json:"interval_ms"`
	TimeoutMs  int64 `json:"timeout_ms"`
}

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

type RetentionConfig struct {
	EventRetentionDays        int64 `json:"event_retention_days"`
	TaskRetentionDays         int64 `json:"task_retention_days"`
	ApprovalRetentionDays     int64 `json:"approval_retention_days"`
	ReceiptRetentionDays      int64 `json:"receipt_retention_days"`
	IdempotencyRetentionDays  int64 `json:"idempotency_retention_days"`
	UnknownRetentionDays      int64 `json:"unknown_retention_days"`
	AuditHotRetentionDays     int64 `json:"audit_hot_retention_days"`
	SkillHistoryRetentionDays int64 `json:"skill_history_retention_days"`
	MemoryEpisodicDays        int64 `json:"memory_episodic_days"`
	MemorySemanticReviewDays  int64 `json:"memory_semantic_review_days"`
	CleanupIntervalMs         int64 `json:"cleanup_interval_ms"`
}

type CompensationConfig struct {
	Disabled        bool   `json:"disabled"`
	RequireApproval bool   `json:"require_approval"`
	PolicyVersion   string `json:"policy_version"`
}

type AuditConfig struct {
	FailureMode string `json:"failure_mode"`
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

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	c.ApplyDefaults()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) ApplyDefaults() {
	if c.CoreID == "" {
		c.CoreID = "core-1"
	}
	if c.DeploymentMode == "" {
		c.DeploymentMode = "dev"
	}
	if c.ProtocolVersion == "" {
		c.ProtocolVersion = "tp.v1"
	}
	if c.Temporal.Namespace == "" {
		c.Temporal.Namespace = "default"
	}
	if c.Temporal.TaskQueue == "" {
		c.Temporal.TaskQueue = "agent-os-core"
	}
	if c.Temporal.DeploymentName == "" {
		c.Temporal.DeploymentName = "agent-os-core"
	}
	if c.Inference.Provider == "" {
		c.Inference.Provider = "mock"
	}
	if c.Inference.ModelProfile == "" {
		c.Inference.ModelProfile = "mock-deterministic-v1"
	}
	if c.Inference.OpenAI.TimeoutMs == 0 {
		c.Inference.OpenAI.TimeoutMs = 5000
	}
	if c.Inference.TimeoutMs == 0 {
		c.Inference.TimeoutMs = 25000
	}
	if c.Inference.MaxAttempts == 0 {
		c.Inference.MaxAttempts = 3
	}
	if c.Inference.BackoffMs == 0 {
		c.Inference.BackoffMs = 100
	}
	if c.Planning.MaxSteps == 0 {
		c.Planning.MaxSteps = DefaultMaxPlanSteps
	}
	if c.Planning.MaxCandidateTools == 0 {
		c.Planning.MaxCandidateTools = DefaultMaxCandidateTools
	}
	if c.Resilience.CircuitBreaker.FailureThreshold == 0 {
		c.Resilience.CircuitBreaker.FailureThreshold = DefaultCircuitBreakerFailureThreshold
	}
	if c.Resilience.CircuitBreaker.OpenMs == 0 {
		c.Resilience.CircuitBreaker.OpenMs = DefaultCircuitBreakerOpenMs
	}
	if len(c.Eval.ModelTiers) == 0 {
		c.Eval.ModelTiers = map[string]string{"mock": "mock-deterministic-v1"}
	}
	if c.Eval.BudgetLimits.MaxToolCalls == 0 {
		c.Eval.BudgetLimits.MaxToolCalls = 64
	}
	if c.Eval.BudgetLimits.MaxWallTimeMs == 0 {
		c.Eval.BudgetLimits.MaxWallTimeMs = 600_000
	}
	if c.Eval.BudgetLimits.MaxTokens == 0 {
		c.Eval.BudgetLimits.MaxTokens = 16384
	}
	if c.Eval.BudgetLimits.MaxCostUsd == 0 {
		c.Eval.BudgetLimits.MaxCostUsd = 1.0
	}
	if c.Eval.BudgetLimits.MaxWakeups == 0 {
		c.Eval.BudgetLimits.MaxWakeups = 1000
	}
	if c.Eval.MaxSensitivity == "" {
		c.Eval.MaxSensitivity = "S2"
	}
	if c.Storage.Driver == "" {
		c.Storage.Driver = "bbolt"
	}
	if c.Storage.Postgres.DSNEnv == "" {
		c.Storage.Postgres.DSNEnv = "AGENTOS_POSTGRES_DSN"
	}
	if c.Storage.ConsumerLeaseTTLMs == 0 {
		c.Storage.ConsumerLeaseTTLMs = 4000
	}
	if c.Registry.Driver == "" {
		c.Registry.Driver = "memory"
	}
	if c.Registry.Redis.AddrEnv == "" {
		c.Registry.Redis.AddrEnv = "AGENTOS_REDIS_ADDR"
	}
	if c.Registry.Redis.PasswordEnv == "" {
		c.Registry.Redis.PasswordEnv = "AGENTOS_REDIS_PASSWORD"
	}
	if c.Registry.Redis.RelaySecretEnv == "" {
		c.Registry.Redis.RelaySecretEnv = "AGENTOS_RELAY_SECRET"
	}
	if c.Registry.Redis.Prefix == "" {
		c.Registry.Redis.Prefix = ""
	}
	if c.Registry.Redis.LeaseTTLMs == 0 {
		c.Registry.Redis.LeaseTTLMs = 10000
	}
	if c.ObjectStore.Driver == "" {
		c.ObjectStore.Driver = "file"
	}
	if c.ObjectStore.AccessKeyEnv == "" {
		c.ObjectStore.AccessKeyEnv = "AGENTOS_S3_ACCESS_KEY"
	}
	if c.ObjectStore.SecretKeyEnv == "" {
		c.ObjectStore.SecretKeyEnv = "AGENTOS_S3_SECRET_KEY"
	}
	if c.ObjectStore.Region == "" {
		c.ObjectStore.Region = "us-east-1"
	}
	if c.ObjectStore.Dir == "" && c.DataDir != "" {
		c.ObjectStore.Dir = filepath.Join(c.DataDir, "objects")
	}
	if c.Inference.Anspire.BaseURLEnv == "" {
		c.Inference.Anspire.BaseURLEnv = "AGENTOS_ANSPIRE_BASE_URL"
	}
	if c.Inference.Anspire.APIKeyEnv == "" {
		c.Inference.Anspire.APIKeyEnv = "AGENTOS_ANSPIRE_API_KEY"
	}
	if c.Inference.Anspire.ModelEnv == "" {
		c.Inference.Anspire.ModelEnv = "AGENTOS_ANSPIRE_MODEL"
	}
	if c.Inference.Anspire.TimeoutMs == 0 {
		c.Inference.Anspire.TimeoutMs = 30000
	}
	if c.Inference.Anspire.MaxAttempts == 0 {
		c.Inference.Anspire.MaxAttempts = 3
	}
	if c.Inference.Anspire.ChatPath == "" {
		c.Inference.Anspire.ChatPath = "/chat/completions"
	}
	if c.Inference.Anspire.ResponseFormat == "" {
		c.Inference.Anspire.ResponseFormat = "json_object"
	}
	if c.Inference.Anspire.MaxSensitivity == "" {
		c.Inference.Anspire.MaxSensitivity = "S1"
	}
	if c.Inference.Anspire.MaxRetryAfterMs == 0 {
		c.Inference.Anspire.MaxRetryAfterMs = 30_000
	}
	if c.Inference.Anspire.Pricing == nil {
		c.Inference.Anspire.Pricing = map[string]ModelPriceConf{}
	}
	if c.Inference.Anspire.TierMap == nil {
		c.Inference.Anspire.TierMap = map[string]string{}
	}
	if c.Inference.Anspire.AllowedHosts == nil {
		c.Inference.Anspire.AllowedHosts = []string{"open-gateway.anspire.cn"}
	}
	if c.Observability.ExportIntervalMs == 0 {
		c.Observability.ExportIntervalMs = 500
	}
	if c.Observability.ExportTimeoutMs == 0 {
		c.Observability.ExportTimeoutMs = 3000
	}
	if c.Observability.TraceSampleRate == 0 {
		c.Observability.TraceSampleRate = 1
	}
	if c.Observability.ServiceName == "" {
		c.Observability.ServiceName = "agentos-core"
	}
	if c.Credit.Window == 0 {
		c.Credit.Window = 16
	}
	if c.Credit.LowWatermark == 0 {
		c.Credit.LowWatermark = 4
	}
	if c.Credit.HighWatermark == 0 {
		c.Credit.HighWatermark = 8
	}
	if c.Credit.RetryAfterMs == 0 {
		c.Credit.RetryAfterMs = 100
	}
	if c.Heartbeat.IntervalMs == 0 {
		c.Heartbeat.IntervalMs = 1000
	}
	if c.Heartbeat.TimeoutMs == 0 {
		c.Heartbeat.TimeoutMs = 5000
	}
	if c.DedupWindowMs == 0 {
		c.DedupWindowMs = 60_000
	}
	if c.ColdStart.MaxWaitMs == 0 {
		c.ColdStart.MaxWaitMs = 15_000
	}
	if c.Approval.Mode == "" {
		c.Approval.Mode = "precheck"
	}
	if c.Approvals.Notify.WebhookSecretEnv == "" {
		c.Approvals.Notify.WebhookSecretEnv = "AGENTOS_NOTIFY_WEBHOOK_SECRET"
	}
	if c.Approvals.Notify.TimeoutMs == 0 {
		c.Approvals.Notify.TimeoutMs = 3000
	}
	if c.Approvals.Notify.MaxAttempts == 0 {
		c.Approvals.Notify.MaxAttempts = 3
	}
	if c.Approvals.Notify.BackoffMs == 0 {
		c.Approvals.Notify.BackoffMs = 200
	}
	if c.Approvals.Notify.ReminderIntervalMs == 0 {
		c.Approvals.Notify.ReminderIntervalMs = 1000
	}
	if c.Reconcile.InProgressMaxWaitMs == 0 {
		c.Reconcile.InProgressMaxWaitMs = 30_000
	}
	if c.Reconcile.PollIntervalMs == 0 {
		c.Reconcile.PollIntervalMs = 200
	}
	if c.Health.DegradedLagMs == 0 {
		c.Health.DegradedLagMs = 5000
	}
	if c.Health.DegradedQueueDepth == 0 {
		c.Health.DegradedQueueDepth = 128
	}
	if c.Health.DegradedErrorRate == 0 {
		c.Health.DegradedErrorRate = 0.25
	}
	if c.Health.DegradedMinEvents == 0 {
		c.Health.DegradedMinEvents = 20
	}
	if c.Health.RecoverLagMs == 0 {
		c.Health.RecoverLagMs = 2000
	}
	if c.Health.RecoverQueueDepth == 0 {
		c.Health.RecoverQueueDepth = 64
	}
	if c.Command.TimeoutMs == 0 {
		c.Command.TimeoutMs = 8000
	}
	if c.Command.MaxAttempts == 0 {
		c.Command.MaxAttempts = 3
	}
	if c.Command.ReconcileAttempts == 0 {
		c.Command.ReconcileAttempts = 2
	}
	if c.Command.TokenTTLMs == 0 {
		c.Command.TokenTTLMs = 60_000
	}
	if len(c.Approvers.Roles) == 0 {
		c.Approvers.Roles = []string{"approver"}
	}
	if c.Approvers.CredentialTTLMs == 0 {
		c.Approvers.CredentialTTLMs = 300_000
	}
	if c.Approvers.ApprovalTTLMs == 0 {
		c.Approvers.ApprovalTTLMs = 600_000
	}
	if c.Budgets.Default.MaxToolCalls == 0 {
		c.Budgets.Default.MaxToolCalls = 8
	}
	if c.Budgets.Default.MaxWallTimeMs == 0 {
		c.Budgets.Default.MaxWallTimeMs = 60_000
	}
	if c.Budgets.WakeupQuotaPerMin == 0 {
		c.Budgets.WakeupQuotaPerMin = 30
	}
	if c.Budgets.WakeupWarnPercent == 0 {
		c.Budgets.WakeupWarnPercent = 80
	}
	if c.Budgets.OnExceeded == "" {
		c.Budgets.OnExceeded = "pause"
	}
	if c.Budgets.ExtensionTimeoutMs == 0 {
		c.Budgets.ExtensionTimeoutMs = 600_000
	}
	if c.Compensation.PolicyVersion == "" {
		c.Compensation.PolicyVersion = "compensation-v1"
	}
	c.applySelfAnchorDefaults()
	if c.Audit.FailureMode == "" {
		c.Audit.FailureMode = "outbox"
	}
	if c.Retention.EventRetentionDays == 0 {
		c.Retention.EventRetentionDays = 30
	}
	if c.Retention.TaskRetentionDays == 0 {
		c.Retention.TaskRetentionDays = 90
	}
	if c.Retention.ApprovalRetentionDays == 0 {
		c.Retention.ApprovalRetentionDays = 90
	}
	if c.Retention.ReceiptRetentionDays == 0 {
		c.Retention.ReceiptRetentionDays = 30
	}
	if c.Retention.IdempotencyRetentionDays == 0 {
		c.Retention.IdempotencyRetentionDays = 30
	}
	if c.Retention.UnknownRetentionDays == 0 {
		c.Retention.UnknownRetentionDays = 90
	}
	if c.Retention.AuditHotRetentionDays == 0 {
		c.Retention.AuditHotRetentionDays = 365
	}
	if c.Retention.SkillHistoryRetentionDays == 0 {
		c.Retention.SkillHistoryRetentionDays = 180
	}
	if c.Retention.MemoryEpisodicDays == 0 {
		c.Retention.MemoryEpisodicDays = 180
	}
	if c.Retention.MemorySemanticReviewDays == 0 {
		c.Retention.MemorySemanticReviewDays = 90
	}
	if c.Situation.DefaultTTLMs == 0 {
		c.Situation.DefaultTTLMs = 900_000
	}
	if c.Situation.ReconcileIntervalMs == 0 {
		c.Situation.ReconcileIntervalMs = 900_000
	}
	if c.Security.Transport.Mode == "" {
		c.Security.Transport.Mode = "mtls"
	}
	if c.Security.CertMonitor.WarnDays == 0 {
		c.Security.CertMonitor.WarnDays = 30
	}
	if c.Security.CertMonitor.CheckIntervalMs == 0 {
		c.Security.CertMonitor.CheckIntervalMs = 21_600_000
	}
	if c.Security.Identity.Provider == "" {
		c.Security.Identity.Provider = "local"
	}
	if c.Security.Identity.TrustDomain == "" {
		c.Security.Identity.TrustDomain = "agentos.local"
	}
	idpConfigured := c.Security.Identity.IdP.LocalKeyFile != "" || c.Security.Identity.IdP.JWKSURL != "" || c.Security.Identity.IdP.JWKSFile != "" || c.Security.Identity.IdP.Issuer != ""
	if idpConfigured {
		if c.Security.Identity.IdP.Issuer == "" {
			c.Security.Identity.IdP.Issuer = "agentos-local-idp"
		}
		if len(c.Security.Identity.IdP.Audience) == 0 {
			c.Security.Identity.IdP.Audience = []string{"agentos"}
		}
		if c.Security.Identity.IdP.ControlAudience == "" {
			c.Security.Identity.IdP.ControlAudience = "agentos-control"
		}
		if c.Security.Identity.IdP.LocalKeyID == "" {
			c.Security.Identity.IdP.LocalKeyID = "local-idp-1"
		}
	}
	if c.Security.Identity.TokenExchange.Mode == "" {
		c.Security.Identity.TokenExchange.Mode = "local"
	}
	if c.Security.Identity.TokenExchange.TTLMs == 0 {
		c.Security.Identity.TokenExchange.TTLMs = 60_000
	}
	if c.Security.Identity.TokenExchange.MaxTTLMs == 0 {
		c.Security.Identity.TokenExchange.MaxTTLMs = 300_000
	}
	if c.Security.Control.TokenSubject == "" {
		c.Security.Control.TokenSubject = "admin"
	}
	if len(c.Security.Control.TokenRoles) == 0 {
		c.Security.Control.TokenRoles = []string{"platform_ops", "security_oncall", "oncall", "domain_owner"}
	}
	if len(c.Security.Control.Roles.EstopGlobal) == 0 {
		c.Security.Control.Roles.EstopGlobal = []string{"oncall", "security_oncall", "platform_ops"}
	}
	if len(c.Security.Control.Roles.EstopLocal) == 0 {
		c.Security.Control.Roles.EstopLocal = []string{"domain_owner", "oncall", "security_oncall"}
	}
	if len(c.Security.Control.Roles.Takeover) == 0 {
		c.Security.Control.Roles.Takeover = []string{"domain_owner", "oncall"}
	}
	if len(c.Security.Control.Roles.Replay) == 0 {
		c.Security.Control.Roles.Replay = []string{"platform_ops", "oncall"}
	}
	if len(c.Security.Control.Roles.Ops) == 0 {
		c.Security.Control.Roles.Ops = []string{"platform_ops", "oncall"}
	}
	if len(c.Security.Control.Roles.Auditor) == 0 {
		c.Security.Control.Roles.Auditor = []string{"auditor"}
	}
	for i := range c.Triggers {
		t := &c.Triggers[i]
		if t.MaxSensitivity == "" {
			t.MaxSensitivity = "S1"
		}
		if t.PolicyVersion == "" {
			t.PolicyVersion = "trigger-config-v1"
		}
		if t.Budget.MaxToolCalls == 0 {
			t.Budget.MaxToolCalls = c.Budgets.Default.MaxToolCalls
		}
		if t.Budget.MaxWallTimeMs == 0 {
			t.Budget.MaxWallTimeMs = c.Budgets.Default.MaxWallTimeMs
		}
		if t.Budget.MaxTokens == 0 {
			t.Budget.MaxTokens = c.Budgets.Default.MaxTokens
		}
		if t.Budget.MaxCostUsd == 0 {
			t.Budget.MaxCostUsd = c.Budgets.Default.MaxCostUsd
		}
		if t.Budget.MaxWakeups == 0 {
			t.Budget.MaxWakeups = c.Budgets.Default.MaxWakeups
		}
		t.ApplyWakeupTotalLimitDefault()
		if t.WakeupQuotaPerMin == 0 {
			t.WakeupQuotaPerMin = c.Budgets.WakeupQuotaPerMin
		}
		if strings.TrimSpace(t.WakeupExhaustedMode) == "" {
			t.WakeupExhaustedMode = "stop"
		}
	}
	c.applyBridgeDefaults()
}

func (c *Config) Validate() error {
	if c.GRPCListen == "" {
		return errors.New("config: grpc_listen is required")
	}
	if c.ControlListen == "" {
		return errors.New("config: control_listen is required")
	}
	if c.DataDir == "" {
		return errors.New("config: data_dir is required")
	}
	if c.KeyFile == "" {
		c.KeyFile = c.DataDir + string(os.PathSeparator) + "core.key"
	}
	if c.Temporal.Address == "" {
		return errors.New("config: temporal.address is required")
	}
	if c.Credit.Window <= 0 || c.Credit.LowWatermark <= 0 || c.Credit.HighWatermark <= 0 {
		return errors.New("config: credit window/watermarks must be > 0")
	}
	if c.Credit.LowWatermark >= c.Credit.HighWatermark {
		return errors.New("config: credit low_watermark must be < high_watermark")
	}
	if ep := strings.TrimSpace(c.Observability.OTLPEndpoint); ep != "" && !strings.HasPrefix(ep, "http://") && !strings.HasPrefix(ep, "https://") {
		return errors.New("config: observability.otlp_endpoint must be an http(s) URL")
	}
	if c.Observability.ExportIntervalMs < 0 || c.Observability.ExportTimeoutMs < 0 {
		return errors.New("config: observability export timings must be >= 0")
	}
	if c.Observability.TraceSampleRate < 0 || c.Observability.TraceSampleRate > 1 {
		return errors.New("config: observability.trace_sample_rate must be within [0,1]")
	}
	if err := c.ValidateInference(); err != nil {
		return err
	}
	if c.Planning.MaxSteps < 0 || c.Planning.MaxCandidateTools < 0 {
		return errors.New("config: planning max_steps/max_candidate_tools must be >= 0")
	}
	if c.Resilience.CircuitBreaker.FailureThreshold < 0 || c.Resilience.CircuitBreaker.OpenMs < 0 {
		return errors.New("config: resilience.circuit_breaker failure_threshold/open_ms must be >= 0")
	}
	switch c.Approval.Mode {
	case "precheck", "pep":
	default:
		return fmt.Errorf("config: unknown approval mode %q", c.Approval.Mode)
	}
	if err := c.ValidateApprovals(); err != nil {
		return err
	}
	if c.Health.DegradedLagMs < 0 || c.Health.DegradedQueueDepth < 0 || c.Health.DegradedMinEvents < 0 ||
		c.Health.RecoverLagMs < 0 || c.Health.RecoverQueueDepth < 0 ||
		c.Health.DegradedErrorRate < 0 || c.Health.DegradedErrorRate > 1 {
		return errors.New("config: health thresholds invalid")
	}
	if c.Reconcile.InProgressMaxWaitMs < 0 || c.Reconcile.PollIntervalMs < 0 {
		return errors.New("config: reconcile wait settings invalid")
	}
	switch c.Budgets.OnExceeded {
	case "pause", "fail":
	default:
		return fmt.Errorf("config: unknown budget on_exceeded %q", c.Budgets.OnExceeded)
	}
	if c.Budgets.WakeupWarnPercent < 1 || c.Budgets.WakeupWarnPercent > 100 {
		return errors.New("config: budgets.wakeup_warn_percent must be in [1,100]")
	}
	switch c.Audit.FailureMode {
	case "outbox", "block":
	default:
		return fmt.Errorf("config: unknown audit failure_mode %q", c.Audit.FailureMode)
	}
	if c.Budgets.ExtensionTimeoutMs < 0 {
		return errors.New("config: budget extension_timeout_ms must be >= 0")
	}
	if c.Retention.EventRetentionDays < -1 || c.Retention.TaskRetentionDays < -1 ||
		c.Retention.ApprovalRetentionDays < -1 || c.Retention.ReceiptRetentionDays < -1 ||
		c.Retention.IdempotencyRetentionDays < -1 || c.Retention.UnknownRetentionDays < -1 ||
		c.Retention.AuditHotRetentionDays < -1 || c.Retention.SkillHistoryRetentionDays < -1 ||
		c.Retention.MemoryEpisodicDays < -1 || c.Retention.MemorySemanticReviewDays < -1 ||
		c.Retention.CleanupIntervalMs < 0 {
		return errors.New("config: retention days must be >= -1 and cleanup_interval_ms >= 0")
	}
	if c.Situation.DefaultTTLMs < 0 || c.Situation.ReconcileIntervalMs < 0 {
		return errors.New("config: situation ttl and reconcile interval must be >= 0")
	}
	for i := range c.Situation.Sources {
		s := &c.Situation.Sources[i]
		if strings.TrimSpace(s.Source) == "" {
			return fmt.Errorf("config: situation.sources[%d].source is required", i)
		}
		if s.TTLMs < 0 || s.ReconcileIntervalMs < 0 {
			return fmt.Errorf("config: situation.sources[%d] ttl/reconcile must be >= 0", i)
		}
	}
	if c.Quota.Dept.PerMin < 0 || c.Quota.Dept.PerHour < 0 || c.Quota.Dept.PerDay < 0 ||
		c.Quota.Source.PerMin < 0 || c.Quota.Source.PerHour < 0 || c.Quota.Source.PerDay < 0 ||
		c.Quota.Trigger.PerMin < 0 || c.Quota.Trigger.PerHour < 0 || c.Quota.Trigger.PerDay < 0 {
		return errors.New("config: quota windows must be >= 0")
	}
	for i := range c.Triggers {
		if err := ValidateIntentTemplate(c.Triggers[i].IntentTemplate); err != nil {
			return fmt.Errorf("config: triggers[%d].intent_template rejected by content policy: %w", i, err)
		}
		if c.Triggers[i].WakeupTotalLimit != nil && *c.Triggers[i].WakeupTotalLimit < 0 {
			return fmt.Errorf("config: triggers[%d].wakeup_total_limit must be >= 0", i)
		}
		switch c.Triggers[i].WakeupExhaustedMode {
		case "", "stop", "continue":
		default:
			return fmt.Errorf("config: triggers[%d].wakeup_exhausted_mode must be stop or continue", i)
		}
	}
	if err := c.ValidateSecurity(); err != nil {
		return err
	}
	if err := c.validateSelfAnchor(); err != nil {
		return err
	}
	if err := c.validateBridge(); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(c.Storage.Driver)) {
	case "bbolt", "postgres":
	default:
		return fmt.Errorf("config: unsupported storage.driver %q", c.Storage.Driver)
	}
	switch strings.ToLower(strings.TrimSpace(c.Registry.Driver)) {
	case "memory", "redis":
	default:
		return fmt.Errorf("config: unsupported registry.driver %q", c.Registry.Driver)
	}
	if strings.EqualFold(strings.TrimSpace(c.Registry.Driver), "redis") {
		secretEnv := strings.TrimSpace(c.Registry.Redis.RelaySecretEnv)
		if secretEnv == "" {
			return errors.New("config: registry.redis.relay_secret_env is required when registry.driver=redis")
		}
		if strings.TrimSpace(os.Getenv(secretEnv)) == "" {
			return fmt.Errorf("config: registry.redis requires relay credential env %s (no unauthenticated relay fallback)", secretEnv)
		}
	}
	switch strings.ToLower(strings.TrimSpace(c.ObjectStore.Driver)) {
	case "file", "s3":
	default:
		return fmt.Errorf("config: unsupported object_store.driver %q", c.ObjectStore.Driver)
	}
	if c.AdminTokenEnv == "" && len(c.Security.Control.Tokens) == 0 && !c.Security.Control.MTLS.Enabled {
		return errors.New("config: control plane requires admin token env or control mtls client certificate")
	}
	return nil
}

func validSensitivity(v string) bool {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "S0", "S1", "S2", "S3":
		return true
	}
	return false
}

func envPresence(names ...string) bool {
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || strings.TrimSpace(os.Getenv(name)) == "" {
			return false
		}
	}
	return true
}

func (c *Config) ValidateInference() error {
	mode := strings.ToLower(strings.TrimSpace(c.DeploymentMode))
	if mode == "" {
		mode = "dev"
	}
	switch mode {
	case "dev", "production":
	default:
		return fmt.Errorf("config: unknown deployment_mode %q", c.DeploymentMode)
	}
	switch c.Inference.Provider {
	case "mock", "openai-compatible", "anspire":
	default:
		return fmt.Errorf("config: unknown inference provider %q", c.Inference.Provider)
	}
	if c.Inference.TimeoutMs < 0 || c.Inference.MaxAttempts < 0 || c.Inference.BackoffMs < 0 {
		return errors.New("config: inference timeout/attempts/backoff must be >= 0")
	}
	if c.Inference.OpenAI.CostPer1KInputUsd < 0 || c.Inference.OpenAI.CostPer1KOutputUsd < 0 {
		return errors.New("config: inference.openai cost rates must be >= 0")
	}
	a := c.Inference.Anspire
	if a.TimeoutMs < 0 || a.MaxAttempts < 0 || a.MaxRetryAfterMs < 0 {
		return errors.New("config: inference.anspire timeout/attempts/retry settings must be >= 0")
	}
	switch strings.ToLower(strings.TrimSpace(a.ResponseFormat)) {
	case "", "json_object", "json_schema":
	default:
		return fmt.Errorf("config: unsupported inference.anspire.response_format %q", a.ResponseFormat)
	}
	if strings.TrimSpace(a.MaxSensitivity) != "" && !validSensitivity(a.MaxSensitivity) {
		return fmt.Errorf("config: invalid inference.anspire.max_sensitivity %q", a.MaxSensitivity)
	}
	if cp := strings.TrimSpace(a.ChatPath); cp != "" && !strings.HasPrefix(cp, "/") {
		return errors.New("config: inference.anspire.chat_path must start with /")
	}
	for model, price := range a.Pricing {
		if strings.TrimSpace(model) == "" {
			return errors.New("config: inference.anspire.pricing model key must be non-empty")
		}
		if price.InputPer1KUsd < 0 || price.OutputPer1KUsd < 0 {
			return fmt.Errorf("config: inference.anspire.pricing[%s] rates must be >= 0", model)
		}
	}
	for tier, model := range a.TierMap {
		if strings.TrimSpace(tier) == "" || strings.TrimSpace(model) == "" {
			return errors.New("config: inference.anspire.tier_map requires non-empty tier and model")
		}
	}
	for _, allowed := range a.AllowedHosts {
		h := strings.TrimSpace(allowed)
		if h == "" || strings.ContainsAny(h, "/:\\*") || strings.HasPrefix(h, ".") {
			return errors.New("config: inference.anspire.allowed_hosts entries must be non-empty hostnames")
		}
	}
	if mode == "production" {
		if c.Inference.Provider != "anspire" {
			if c.Inference.Provider == "openai-compatible" {
				configured := envPresence(a.BaseURLEnv, a.APIKeyEnv, a.ModelEnv)
				return fmt.Errorf("config: inference provider \"openai-compatible\" bypasses the anspire gateway and is forbidden in production (anspire_configured=%v); use inference.provider=\"anspire\"", configured)
			}
			return fmt.Errorf("config: deployment_mode=production requires inference.provider=\"anspire\", got %q", c.Inference.Provider)
		}
		if strings.TrimSpace(c.Inference.OpenAI.BaseURLEnv) != "" || strings.TrimSpace(c.Inference.OpenAI.APIKeyEnv) != "" || strings.TrimSpace(c.Inference.OpenAI.ModelEnv) != "" {
			return errors.New("config: direct openai-compatible endpoint configuration is forbidden in production (must use anspire gateway)")
		}
		if a.DLPGuardDisabled {
			return errors.New("config: inference.anspire.dlp_guard_disabled is forbidden in production")
		}
		if strings.TrimSpace(a.BaseURLEnv) == "" || strings.TrimSpace(a.APIKeyEnv) == "" || strings.TrimSpace(a.ModelEnv) == "" {
			return errors.New("config: production anspire requires base_url_env, api_key_env and model_env names")
		}
		if !envPresence(a.BaseURLEnv, a.APIKeyEnv, a.ModelEnv) {
			return fmt.Errorf("config: production anspire credentials missing: set env %s, %s and %s", a.BaseURLEnv, a.APIKeyEnv, a.ModelEnv)
		}
		baseURL := strings.TrimSpace(os.Getenv(a.BaseURLEnv))
		parsed, parseErr := url.Parse(baseURL)
		if parseErr != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Hostname() == "" {
			return fmt.Errorf("config: production %s must be a valid https:// URL", a.BaseURLEnv)
		}
		host := strings.ToLower(parsed.Hostname())
		if net.ParseIP(host) != nil {
			return fmt.Errorf("config: production %s host must be a gateway hostname, not an IP literal", a.BaseURLEnv)
		}
		if host == "localhost" || strings.HasSuffix(host, ".localhost") {
			return fmt.Errorf("config: production %s host must not be loopback", a.BaseURLEnv)
		}
		if len(a.AllowedHosts) == 0 {
			return errors.New("config: production inference.anspire.allowed_hosts must not be empty")
		}
		allowed := false
		for _, candidate := range a.AllowedHosts {
			if strings.EqualFold(strings.TrimSpace(candidate), host) {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("config: production %s host %q is not in inference.anspire.allowed_hosts", a.BaseURLEnv, host)
		}
	}
	return nil
}

func (c *Config) ValidateSecurity() error {
	if !IsLoopbackAddr(c.ControlListen) {
		return errors.New("config: control_listen must be loopback (127.0.0.1/::1/localhost)")
	}
	if c.NorthboundListen != "" {
		if (c.NorthboundTLSCertFile == "") != (c.NorthboundTLSKeyFile == "") {
			return errors.New("config: northbound tls requires both northbound_tls_cert_file and northbound_tls_key_file")
		}
		if c.NorthboundTLSCertFile == "" && !IsLoopbackAddr(c.NorthboundListen) {
			return errors.New("config: northbound plaintext is only allowed on loopback addresses")
		}
	}
	mode := c.Security.Transport.Mode
	if mode == "" {
		mode = "mtls"
	}
	switch mode {
	case "mtls":
		if c.Security.Transport.ServerCertFile == "" || c.Security.Transport.ServerKeyFile == "" {
			return errors.New("config: security.transport mtls requires server_cert_file and server_key_file")
		}
		if c.Security.Transport.CAFile == "" && c.Security.Transport.ClientCAFile == "" {
			return errors.New("config: security.transport mtls requires ca_file or client_ca_file")
		}
	case "dev_plaintext":
		if !IsLoopbackAddr(c.GRPCListen) {
			return errors.New("config: dev_plaintext transport is only allowed on loopback addresses")
		}
	default:
		return fmt.Errorf("config: unknown security transport mode %q", mode)
	}
	switch c.Security.Identity.Provider {
	case "", "local", "spiffe", "internal_ca", "internal-ca", "internalca":
	default:
		return fmt.Errorf("config: unknown workload identity provider %q", c.Security.Identity.Provider)
	}
	switch c.Security.Identity.TokenExchange.Mode {
	case "", "local", "idp":
	default:
		return fmt.Errorf("config: unknown token exchange mode %q", c.Security.Identity.TokenExchange.Mode)
	}
	if c.Security.Identity.TokenExchange.TTLMs < 0 || c.Security.Identity.TokenExchange.MaxTTLMs < 0 {
		return errors.New("config: token exchange ttl settings invalid")
	}
	if c.Security.Identity.TokenTTLMaxMs < 0 {
		return errors.New("config: security.identity.token_ttl_max_ms must be >= 0")
	}
	for i := range c.ExpectedTouchpoints {
		if c.ExpectedTouchpoints[i].TouchpointID == "" {
			return errors.New("config: expected_touchpoints[].touchpoint_id is required")
		}
		if strings.TrimSpace(c.ExpectedTouchpoints[i].OwnerDept) == "" {
			return errors.New("config: expected_touchpoints[].owner_dept is required (no owner-less touchpoint)")
		}
	}
	if c.Security.Control.MTLS.Enabled {
		if c.Security.Control.MTLS.ServerCertFile == "" || c.Security.Control.MTLS.ServerKeyFile == "" || c.Security.Control.MTLS.ClientCAFile == "" {
			return errors.New("config: control mtls requires server_cert_file, server_key_file and client_ca_file")
		}
	}
	if c.Security.CertMonitor.WarnDays < 0 {
		return errors.New("config: security.cert_monitor.warn_days must be >= 0")
	}
	if c.Security.CertMonitor.CheckIntervalMs < 0 {
		return errors.New("config: security.cert_monitor.check_interval_ms must be >= 0")
	}
	if c.Security.CertMonitor.Enabled && len(c.CertMonitorTargets()) == 0 {
		return errors.New("config: security.cert_monitor enabled requires certs or configured tls certificates")
	}
	if c.Security.Control.ReadonlyCheck.Enabled {
		if len(c.Security.Control.ReadonlyCheck.ToolSuffixes) == 0 || strings.TrimSpace(c.Security.Control.ReadonlyCheck.ParamField) == "" {
			return errors.New("config: security.control.readonly_check requires tool_suffixes and param_field")
		}
		for _, s := range c.Security.Control.ReadonlyCheck.ToolSuffixes {
			if strings.TrimSpace(s) == "" {
				return errors.New("config: security.control.readonly_check tool_suffixes must be non-empty")
			}
		}
	}
	return nil
}
