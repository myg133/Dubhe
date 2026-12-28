package config

import (
	"encoding/base64"
	"strings"
	"testing"
)

func bridgeTestConfig() *Config {
	c := &Config{
		CoreID: "hub-a", GRPCListen: "127.0.0.1:0", ControlListen: "127.0.0.1:0",
		DataDir: "var/test-bridge", Temporal: TemporalConfig{Address: "127.0.0.1:7233"},
		Credit:        CreditConfig{Window: 12, LowWatermark: 3, HighWatermark: 6, RetryAfterMs: 20},
		Budgets:       BudgetsConfig{Default: BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxWakeups: 100}, WakeupQuotaPerMin: 100},
		Approvers:     ApproversConfig{Allowed: []string{"a"}, CredentialTTLMs: 1000, ApprovalTTLMs: 1000},
		Inference:     InferenceConfig{Provider: "mock", ModelProfile: "mock-deterministic-v1"},
		AdminTokenEnv: "AGENTOS_TEST_ADMIN_TOKEN",
		Security:      SecurityConfig{Transport: TransportSecurity{Mode: "dev_plaintext"}},
	}
	c.ApplyDefaults()
	return c
}

func TestBridgeConfigDefaultsAndValidation(t *testing.T) {
	pub := base64.StdEncoding.EncodeToString(make([]byte, 32))
	c := bridgeTestConfig()
	c.Bridge.Enabled = true
	c.Bridge.BridgeID = "hub-a"
	c.Bridge.Peers = []BridgePeerConfig{{
		PeerID: "hub-b", CoreID: "hub-b", Endpoint: "http://127.0.0.1:9000",
		PublicKey: pub, AllowedDepts: []string{"it-ops"},
	}}
	c.Bridge.DelegateAllowedSkills = []string{"sample-skill"}
	c.Bridge.DelegateDept = "it-ops"
	c.Bridge.DelegateScope = []string{"sample.read"}
	c.NorthboundListen = "127.0.0.1:7545"
	c.ApplyDefaults()
	if err := c.validateBridge(); err != nil {
		t.Fatalf("valid bridge config rejected: %v", err)
	}
	if c.Bridge.KeyFile != "var/test-bridge/bridge.key" {
		t.Fatalf("key_file default=%q", c.Bridge.KeyFile)
	}
	if c.Bridge.Peers[0].MaxSensitivity != "S1" || c.Bridge.DelegateMaxSensitivity != "S1" {
		t.Fatalf("sensitivity defaults unexpected: %+v", c.Bridge)
	}

	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"no northbound", func(x *Config) { x.NorthboundListen = "" }, "northbound_listen"},
		{"bad bridge id", func(x *Config) { x.Bridge.BridgeID = "bad id" }, "bridge_id"},
		{"peer equals self", func(x *Config) { x.Bridge.Peers[0].PeerID = "hub-a" }, "equals local bridge_id"},
		{"peer core equals self", func(x *Config) { x.Bridge.Peers[0].CoreID = "hub-a" }, "equals local core_id"},
		{"duplicate peer", func(x *Config) {
			x.Bridge.Peers = append(x.Bridge.Peers, x.Bridge.Peers[0])
		}, "duplicate peer_id"},
		{"bad pubkey", func(x *Config) { x.Bridge.Peers[0].PublicKey = "not-a-key" }, "public_key"},
		{"missing ca file", func(x *Config) { x.Bridge.Peers[0].CAFile = "var/test-bridge/does-not-exist-ca.pem" }, "ca_file"},
		{"empty allowed depts", func(x *Config) { x.Bridge.Peers[0].AllowedDepts = nil }, "allowed_depts"},
		{"bad peer sensitivity", func(x *Config) { x.Bridge.Peers[0].MaxSensitivity = "S9" }, "max_sensitivity"},
		{"delegate without dept", func(x *Config) { x.Bridge.DelegateDept = "" }, "delegate_dept"},
		{"delegate without scope", func(x *Config) { x.Bridge.DelegateScope = nil }, "delegate_scope"},
		{"bad endpoint scheme", func(x *Config) { x.Bridge.Peers[0].Endpoint = "ftp://127.0.0.1:9" }, "http(s)"},
		{"production http", func(x *Config) {
			x.DeploymentMode = "production"
			x.Inference.Provider = "anspire"
			x.Inference.Anspire.BaseURLEnv = "A"
			x.Inference.Anspire.APIKeyEnv = "B"
			x.Inference.Anspire.ModelEnv = "C"
			x.Inference.Anspire.AllowedHosts = []string{"inference.anspire.allowed_hosts"}
			x.Security.Transport.Mode = "mtls"
			x.NorthboundTLSCertFile = "a.crt"
			x.NorthboundTLSKeyFile = "a.key"
		}, "https in production"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := bridgeTestConfig()
			x.NorthboundListen = "127.0.0.1:7545"
			x.Bridge = c.Bridge
			x.Bridge.Peers = append([]BridgePeerConfig(nil), c.Bridge.Peers...)
			x.Bridge.DelegateAllowedSkills = append([]string(nil), c.Bridge.DelegateAllowedSkills...)
			x.Bridge.DelegateScope = append([]string(nil), c.Bridge.DelegateScope...)
			tc.mutate(x)
			x.ApplyDefaults()
			err := x.validateBridge()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validateBridge error=%v want contains %q", err, tc.want)
			}
		})
	}
}
