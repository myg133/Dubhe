package touchpoint

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"agentos/desktop"
	"agentos/shared/obs"
)

type Config struct {
	TouchpointID        string                        `json:"touchpoint_id"`
	OwnerDept           string                        `json:"owner_dept"`
	Scope               string                        `json:"scope"`
	CoreAddr            string                        `json:"core_addr"`
	DataDir             string                        `json:"data_dir"`
	KeyFile             string                        `json:"key_file"`
	MCPServerURL        string                        `json:"mcp_server_url"`
	MCPServerName       string                        `json:"mcp_server_name"`
	MCPTimeoutMs        int                           `json:"mcp_timeout_ms"`
	HeartbeatIntervalMs int64                         `json:"heartbeat_interval_ms"`
	PollIntervalMs      int64                         `json:"poll_interval_ms"`
	ReconnectMinMs      int64                         `json:"reconnect_min_ms"`
	ReconnectMaxMs      int64                         `json:"reconnect_max_ms"`
	MaxUnackedQueue     int                           `json:"max_unacked_queue"`
	PEPPolicyVersion    string                        `json:"pep_policy_version"`
	EventLogMaxEvents   int                           `json:"event_log_max_events"`
	CommandSeqWindow    int                           `json:"command_seq_window"`
	ApprovalTTLMs       int64                         `json:"approval_ttl_ms"`
	Sources             []SourceConfig                `json:"sources"`
	Skills              SkillConfig                   `json:"skills"`
	ToolContracts       map[string]ToolContractConfig `json:"tool_contracts"`
	Retention           RetentionConfig               `json:"retention"`
	Transport           TransportConfig               `json:"transport"`
	Observability       obs.Config                    `json:"observability"`
	Sandbox             SandboxConfig                 `json:"sandbox"`
	Health              HealthConfig                  `json:"health"`
	Resilience          ResilienceConfig              `json:"resilience"`
	Credentials         CredentialConfig              `json:"credentials"`
	Desktop             desktop.Config                `json:"desktop,omitempty"`
	Perception          PerceptionConfig              `json:"perception,omitempty"`
	BuiltinTools        BuiltinToolsConfig            `json:"builtin_tools,omitempty"`
	IRTools             IRToolsConfig                 `json:"ir_tools,omitempty"`
	MCPUpstreams        []MCPUpstreamConfig           `json:"mcp_upstreams,omitempty"`
}

type ShadowConfig struct {
	Stage string `json:"stage"`
}

type CredentialConfig struct {
	Provider  string `json:"provider,omitempty"`
	EnvFile   string `json:"env_file,omitempty"`
	KeyPrefix string `json:"key_prefix,omitempty"`
}

const (
	DefaultHealthListen                         = "127.0.0.1:18080"
	DefaultCircuitBreakerFailureThreshold       = 3
	DefaultCircuitBreakerOpenMs           int64 = 30000
)

type HealthConfig struct {
	Enabled          bool   `json:"enabled"`
	Listen           string `json:"listen"`
	AllowNonLoopback bool   `json:"allow_non_loopback,omitempty"`
}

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

type TransportConfig struct {
	Mode        string `json:"mode"`
	CAFile      string `json:"ca_file"`
	CertFile    string `json:"cert_file"`
	KeyFile     string `json:"key_file"`
	ServerName  string `json:"server_name"`
	TrustDomain string `json:"trust_domain"`
}

func isLoopbackAddr(addr string) bool {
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

type RetentionConfig struct {
	IdempotencyRetentionDays  int64 `json:"idempotency_retention_days"`
	ReceiptRetentionDays      int64 `json:"receipt_retention_days"`
	EventRetentionDays        int64 `json:"event_retention_days"`
	SkillHistoryRetentionDays int64 `json:"skill_history_retention_days"`
	CleanupIntervalMs         int64 `json:"cleanup_interval_ms"`
}

type SourceConfig struct {
	Source          string   `json:"source"`
	Kind            string   `json:"kind"`
	URL             string   `json:"url"`
	SchemaID        string   `json:"schema_id"`
	SchemaVersion   string   `json:"schema_version"`
	PriorityDefault string   `json:"priority_default"`
	Sensitivity     string   `json:"sensitivity_default"`
	QuotaPerMin     int      `json:"quota_per_min"`
	IntervalMs      int64    `json:"interval_ms,omitempty"`
	Units           []string `json:"units,omitempty"`
	WarnPct         int      `json:"warn_pct,omitempty"`
	CriticalPct     int      `json:"critical_pct,omitempty"`
}

type SkillConfig struct {
	SourceDir       string                  `json:"source_dir"`
	StoreDir        string                  `json:"store_dir"`
	Current         map[string]string       `json:"current"`
	WatchIntervalMs int64                   `json:"watch_interval_ms"`
	Shadow          map[string]ShadowConfig `json:"shadow,omitempty"`
}

type ToolContractConfig struct {
	Permissions      []string `json:"permissions"`
	Sensitivity      string   `json:"sensitivity"`
	Rollback         string   `json:"rollback"`
	SideEffect       string   `json:"side_effect,omitempty"`
	Idempotent       *bool    `json:"idempotent,omitempty"`
	CompensationTool string   `json:"compensation_tool,omitempty"`
	ToolVersion      string   `json:"tool_version,omitempty"`
	Tags             []string `json:"tags,omitempty"`
}

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse touchpoint config %s: %w", path, err)
	}
	c.ApplyDefaults()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if err := c.finalizeRuntimeConfig(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) finalizeRuntimeConfig() error {
	if c.Desktop.Enabled {
		norm, err := c.Desktop.Normalize()
		if err != nil {
			return err
		}
		c.Desktop = norm
	}
	if c.Perception.ExecutionLoop.Enabled && !c.Desktop.Enabled {
		return errors.New("touchpoint: perception.execution_loop requires desktop.enabled")
	}
	if err := c.Perception.ExecutionLoop.validate(); err != nil {
		return err
	}
	return validateShadowConfig(c.Skills.Shadow)
}

func validateShadowConfig(shadow map[string]ShadowConfig) error {
	for skillID, sc := range shadow {
		if strings.TrimSpace(skillID) == "" {
			return errors.New("touchpoint: skills.shadow skill id is empty")
		}
		switch sc.Stage {
		case desktop.ShadowStageShadowRead, desktop.ShadowStageApprovalGated, desktop.ShadowStageActive:
		default:
			return fmt.Errorf("touchpoint: skills.shadow[%s].stage %q is invalid", skillID, sc.Stage)
		}
	}
	return nil
}

func noConfiguredSources(c *Config) bool {
	return len(c.Sources) == 0 && !c.Desktop.Enabled
}

func (c *Config) ApplyDefaults() {
	if c.KeyFile == "" && c.DataDir != "" {
		c.KeyFile = c.DataDir + string(os.PathSeparator) + "touchpoint.key"
	}
	if c.MCPServerName == "" {
		c.MCPServerName = "mcp"
	}
	if c.MCPTimeoutMs == 0 {
		c.MCPTimeoutMs = 5000
	}
	if c.HeartbeatIntervalMs == 0 {
		c.HeartbeatIntervalMs = 1000
	}
	if c.PollIntervalMs == 0 {
		c.PollIntervalMs = 300
	}
	if c.ReconnectMinMs == 0 {
		c.ReconnectMinMs = 200
	}
	if c.ReconnectMaxMs == 0 {
		c.ReconnectMaxMs = 2000
	}
	if c.MaxUnackedQueue == 0 {
		c.MaxUnackedQueue = 256
	}
	if c.PEPPolicyVersion == "" {
		c.PEPPolicyVersion = "pep.v1"
	}
	if c.EventLogMaxEvents == 0 {
		c.EventLogMaxEvents = 1000
	}
	if c.CommandSeqWindow == 0 {
		c.CommandSeqWindow = 16
	}
	if c.ApprovalTTLMs == 0 {
		c.ApprovalTTLMs = 600_000
	}
	if c.Skills.WatchIntervalMs == 0 {
		c.Skills.WatchIntervalMs = 500
	}
	if c.Skills.StoreDir == "" && c.DataDir != "" {
		c.Skills.StoreDir = c.DataDir + string(os.PathSeparator) + "skills"
	}
	if c.Skills.Current == nil {
		c.Skills.Current = map[string]string{}
	}
	if c.Retention.IdempotencyRetentionDays == 0 {
		c.Retention.IdempotencyRetentionDays = 30
	}
	if c.Retention.ReceiptRetentionDays == 0 {
		c.Retention.ReceiptRetentionDays = 30
	}
	if c.Retention.EventRetentionDays == 0 {
		c.Retention.EventRetentionDays = 30
	}
	if c.Retention.SkillHistoryRetentionDays == 0 {
		c.Retention.SkillHistoryRetentionDays = 180
	}
	if c.Transport.Mode == "" {
		c.Transport.Mode = "mtls"
	}
	if c.Transport.ServerName == "" {
		c.Transport.ServerName = "localhost"
	}
	if c.Transport.TrustDomain == "" {
		c.Transport.TrustDomain = "agentos.local"
	}
	if c.Observability.ServiceName == "" {
		c.Observability.ServiceName = "agentos-touchpoint"
	}
	if c.Observability.LogFile == "" && c.DataDir != "" {
		c.Observability.LogFile = c.DataDir + string(os.PathSeparator) + "observability.log.jsonl"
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
	c.Sandbox = defaultSandboxConfig(c.Sandbox)
	if c.Health.Listen == "" {
		c.Health.Listen = DefaultHealthListen
	}
	if c.Resilience.CircuitBreaker.FailureThreshold == 0 {
		c.Resilience.CircuitBreaker.FailureThreshold = DefaultCircuitBreakerFailureThreshold
	}
	if c.Resilience.CircuitBreaker.OpenMs == 0 {
		c.Resilience.CircuitBreaker.OpenMs = DefaultCircuitBreakerOpenMs
	}
	if c.Credentials.Provider == "" {
		c.Credentials.Provider = "env"
	}
	if c.Credentials.KeyPrefix == "" {
		c.Credentials.KeyPrefix = DefaultCredentialKeyPrefix
	}
	if c.Credentials.EnvFile == "" {
		c.Credentials.EnvFile = DefaultCredentialEnvFile
	}
	c.Perception.ExecutionLoop.applyDefaults()
	for i := range c.Sources {
		s := &c.Sources[i]
		if s.Kind == "" {
			s.Kind = "alert-poll"
		}
		if s.SchemaID == "" {
			s.SchemaID = s.Source
		}
		if s.SchemaVersion == "" {
			s.SchemaVersion = "1"
		}
		if s.PriorityDefault == "" {
			s.PriorityDefault = "NORMAL"
		}
		if s.Sensitivity == "" {
			s.Sensitivity = "S3"
		}
		if (s.Kind == SourceKindSystemdFailed || s.Kind == SourceKindJournalUnit) && s.IntervalMs == 0 {
			s.IntervalMs = DefaultOSPollIntervalMs
		}
		applyHostMemoryDefaults(s)
		applyDesktopSourceDefaults(s)
		applyArmSourceDefaults(s)
		applySimcloudSourceDefaults(s)
	}
}

func (c *Config) Validate() error {
	if c.TouchpointID == "" {
		return errors.New("touchpoint: touchpoint_id is required")
	}
	if c.OwnerDept == "" {
		return errors.New("touchpoint: owner_dept is required (no owner-less touchpoint)")
	}
	if c.CoreAddr == "" {
		return errors.New("touchpoint: core_addr is required")
	}
	if c.DataDir == "" {
		return errors.New("touchpoint: data_dir is required")
	}
	if c.MCPTimeoutMs < 0 || c.MCPTimeoutMs > maxToolTimeoutMs {
		return fmt.Errorf("touchpoint: mcp_timeout_ms must be within 0..%d", maxToolTimeoutMs)
	}
	if noConfiguredSources(c) {
		return errors.New("touchpoint: at least one source is required")
	}
	if err := c.validateToolSources(); err != nil {
		return err
	}
	for name, tc := range c.ToolContracts {
		if err := validateToolMetadata(tc.ToolVersion, tc.Tags); err != nil {
			return fmt.Errorf("touchpoint: tool_contracts.%s: %w", name, err)
		}
	}
	if err := validateSourceConfigs(c.Sources); err != nil {
		return err
	}
	if err := c.validateSimcloudSourceRequirement(); err != nil {
		return err
	}
	if c.CommandSeqWindow <= 0 {
		return errors.New("touchpoint: command_seq_window must be > 0")
	}
	if c.Retention.IdempotencyRetentionDays < -1 || c.Retention.ReceiptRetentionDays < -1 ||
		c.Retention.EventRetentionDays < -1 || c.Retention.SkillHistoryRetentionDays < -1 ||
		c.Retention.CleanupIntervalMs < 0 {
		return errors.New("touchpoint: retention settings invalid")
	}
	if c.Observability.OTLPEndpoint != "" {
		ep := c.Observability.OTLPEndpoint
		if !strings.HasPrefix(ep, "http://") && !strings.HasPrefix(ep, "https://") {
			return errors.New("touchpoint: observability.otlp_endpoint must be an http(s) URL")
		}
	}
	if c.Health.Enabled && !isLoopbackAddr(c.Health.Listen) && !c.Health.AllowNonLoopback {
		return errors.New("touchpoint: health.listen must be loopback unless health.allow_non_loopback is true")
	}
	if c.Resilience.CircuitBreaker.FailureThreshold < 0 || c.Resilience.CircuitBreaker.OpenMs < 0 {
		return errors.New("touchpoint: resilience.circuit_breaker failure_threshold/open_ms must be >= 0")
	}
	switch strings.ToLower(strings.TrimSpace(c.Credentials.Provider)) {
	case "", "env":
	case "vault", "kms":
		return fmt.Errorf("touchpoint: credentials.provider %q is not implemented; use \"env\" or inject a CredentialProvider", c.Credentials.Provider)
	default:
		return fmt.Errorf("touchpoint: credentials.provider %q is not implemented; use \"env\" or inject a CredentialProvider", c.Credentials.Provider)
	}
	mode := c.Transport.Mode
	if mode == "" {
		mode = "mtls"
	}
	switch mode {
	case "mtls":
		if c.Transport.CAFile == "" || c.Transport.CertFile == "" || c.Transport.KeyFile == "" {
			return errors.New("touchpoint: mtls transport requires ca_file, cert_file and key_file")
		}
	case "dev_plaintext":
		if !isLoopbackAddr(c.CoreAddr) {
			return errors.New("touchpoint: dev_plaintext transport is only allowed to loopback core_addr")
		}
	default:
		return fmt.Errorf("touchpoint: unknown transport mode %q", mode)
	}
	return nil
}
