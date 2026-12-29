package config

import (
	"errors"
	"fmt"
	"strings"
)

const DefaultTokenTTLAbsoluteMs = 300000

type SecurityConfig struct {
	Transport    TransportSecurity  `json:"transport"`
	Identity     IdentitySecurity   `json:"identity"`
	Control      ControlSecurity    `json:"control"`
	CertMonitor  CertMonitorConfig  `json:"cert_monitor"`
	CallbackPush CallbackPushConfig `json:"callback_push"`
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
