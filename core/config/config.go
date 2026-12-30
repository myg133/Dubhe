package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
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
	ModelPrices           ModelPricesConf      `json:"model_prices,omitempty"`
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
	Evidence              EvidenceConfig       `json:"evidence"`
}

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
		c.Inference.TimeoutMs = 30000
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
	c.ModelPrices.ApplyDefaults()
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
	c.applyCallbackPushDefaults()
	c.applyEvidenceDefaults()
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
	if err := c.validateStartupExtras(); err != nil {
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

func (c *Config) validateStartupExtras() error {
	if err := c.validateBridge(); err != nil {
		return err
	}
	return c.validateCallbackPush()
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
