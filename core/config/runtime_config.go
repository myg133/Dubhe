package config

const (
	DefaultMaxPlanSteps      = 12
	DefaultMaxCandidateTools = 20
)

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
