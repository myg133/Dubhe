package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func callbackTestConfig() *Config {
	c := &Config{
		CoreID: "hub-a", GRPCListen: "127.0.0.1:0", ControlListen: "127.0.0.1:0",
		DataDir: "var/test-callback", Temporal: TemporalConfig{Address: "127.0.0.1:7233"},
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

func TestCallbackPushConfigDefaults(t *testing.T) {
	c := callbackTestConfig()
	cb := c.Security.CallbackPush
	if cb.Enabled || cb.AllowPrivate {
		t.Fatalf("callback push must default to disabled: %+v", cb)
	}
	if len(cb.AllowedPorts) != 1 || cb.AllowedPorts[0] != 443 {
		t.Fatalf("allowed_ports default=%v", cb.AllowedPorts)
	}
	if cb.SecretKeyFile != filepath.Join("var", "test-callback", "callback-push.key") {
		t.Fatalf("secret_key_file default=%q", cb.SecretKeyFile)
	}
	if cb.ChallengeTTLMs != 60000 || cb.SubscriptionTTLMs != 86400000 || cb.MaxAttempts != 8 {
		t.Fatalf("callback defaults unexpected: %+v", cb)
	}
	if cb.BackoffBaseMs != 1000 || cb.BackoffMaxMs != 300000 || cb.TimestampWindowMs != 300000 {
		t.Fatalf("callback backoff/window defaults unexpected: %+v", cb)
	}
	if cb.MaxQueueDepth != 512 || cb.MaxQueueAgeMs != 86400000 || cb.RateLimitPerMin != 60 || cb.GlobalRateLimitPerMin != 600 {
		t.Fatalf("callback queue/rate defaults unexpected: %+v", cb)
	}
	if cb.MaxInFlight != 1 || cb.MaxInFlightGlobal != 16 || cb.MaxSubscriptionsPerSubject != 4 || cb.ChallengeRateLimitPer10Min != 5 || cb.MaxBodyBytes != 262144 {
		t.Fatalf("callback concurrency/quota defaults unexpected: %+v", cb)
	}
}

func TestCallbackPushConfigValidation(t *testing.T) {
	valid := callbackTestConfig()
	valid.NorthboundListen = "127.0.0.1:7545"
	valid.Security.CallbackPush.Enabled = true
	valid.Security.CallbackPush.AllowedHosts = []string{"agent.example:8443"}
	valid.Security.CallbackPush.AllowedPrivateHosts = []string{"127.0.0.1:18443", "[::1]:18443"}
	valid.Security.CallbackPush.AllowPrivate = true
	valid.Security.CallbackPush.AllowedPorts = []int{443, 8443, 18443}
	if err := valid.validateCallbackPush(); err != nil {
		t.Fatalf("valid callback config rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"enabled without northbound", func(x *Config) { x.NorthboundListen = "" }, "northbound_listen"},
		{"ttl too small", func(x *Config) { x.Security.CallbackPush.ChallengeTTLMs = 4999 }, "challenge_ttl_ms"},
		{"ttl too large", func(x *Config) { x.Security.CallbackPush.ChallengeTTLMs = 600001 }, "challenge_ttl_ms"},
		{"request below connect", func(x *Config) {
			x.Security.CallbackPush.ConnectTimeoutMs = 5000
			x.Security.CallbackPush.RequestTimeoutMs = 4000
		}, "request_timeout_ms"},
		{"max attempts zero", func(x *Config) { x.Security.CallbackPush.MaxAttempts = -1 }, "max_attempts"},
		{"backoff max below base", func(x *Config) { x.Security.CallbackPush.BackoffMaxMs = 10 }, "backoff"},
		{"window zero", func(x *Config) { x.Security.CallbackPush.TimestampWindowMs = -1 }, "timestamp_window"},
		{"queue zero", func(x *Config) { x.Security.CallbackPush.MaxQueueDepth = -1 }, "queue"},
		{"rate zero", func(x *Config) { x.Security.CallbackPush.RateLimitPerMin = -1 }, "rate"},
		{"inflight too high", func(x *Config) { x.Security.CallbackPush.MaxInFlight = 5 }, "max_in_flight"},
		{"global inflight below sub", func(x *Config) { x.Security.CallbackPush.MaxInFlightGlobal = 0 }, "max_in_flight_global"},
		{"subscriptions zero", func(x *Config) { x.Security.CallbackPush.MaxSubscriptionsPerSubject = -1 }, "max_subscriptions_per_subject"},
		{"challenge rate zero", func(x *Config) { x.Security.CallbackPush.ChallengeRateLimitPer10Min = -1 }, "challenge_rate_limit"},
		{"body zero", func(x *Config) { x.Security.CallbackPush.MaxBodyBytes = -1 }, "max_body_bytes"},
		{"ports empty", func(x *Config) { x.Security.CallbackPush.AllowedPorts = []int{} }, "allowed_ports"},
		{"port invalid", func(x *Config) { x.Security.CallbackPush.AllowedPorts = []int{0} }, "allowed_ports"},
		{"port duplicate", func(x *Config) { x.Security.CallbackPush.AllowedPorts = []int{443, 443} }, "duplicate"},
		{"allow private without hosts", func(x *Config) { x.Security.CallbackPush.AllowedPrivateHosts = nil }, "allow_private"},
		{"host wildcard", func(x *Config) { x.Security.CallbackPush.AllowedHosts = []string{"*.example.com"} }, "allowed_hosts"},
		{"host scheme", func(x *Config) { x.Security.CallbackPush.AllowedHosts = []string{"https://a.example"} }, "allowed_hosts"},
		{"host path", func(x *Config) { x.Security.CallbackPush.AllowedHosts = []string{"a.example/x"} }, "allowed_hosts"},
		{"host bad port", func(x *Config) { x.Security.CallbackPush.AllowedHosts = []string{"a.example:99999"} }, "allowed_hosts"},
		{"host numeric shorthand", func(x *Config) { x.Security.CallbackPush.AllowedHosts = []string{"2130706433"} }, "allowed_hosts"},
		{"private host bad", func(x *Config) { x.Security.CallbackPush.AllowedPrivateHosts = []string{"http://127.0.0.1"} }, "allowed_private_hosts"},
		{"ca file missing", func(x *Config) { x.Security.CallbackPush.CAFile = "var/test-callback/missing-ca.pem" }, "ca_file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := callbackTestConfig()
			x.NorthboundListen = "127.0.0.1:7545"
			x.Security.CallbackPush = valid.Security.CallbackPush
			x.Security.CallbackPush.AllowedHosts = append([]string(nil), valid.Security.CallbackPush.AllowedHosts...)
			x.Security.CallbackPush.AllowedPrivateHosts = append([]string(nil), valid.Security.CallbackPush.AllowedPrivateHosts...)
			x.Security.CallbackPush.AllowedPorts = append([]int(nil), valid.Security.CallbackPush.AllowedPorts...)
			tc.mutate(x)
			err := x.validateCallbackPush()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validateCallbackPush error=%v want contains %q", err, tc.want)
			}
		})
	}
}
