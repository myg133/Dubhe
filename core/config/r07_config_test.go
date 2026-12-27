package config

import (
	"strings"
	"testing"
)

func TestR07CircuitBreakerConfigDefaultsAndValidation(t *testing.T) {
	cfg := &Config{
		GRPCListen:    "127.0.0.1:17777",
		ControlListen: "127.0.0.1:17778",
		DataDir:       t.TempDir(),
		Temporal:      TemporalConfig{Address: "127.0.0.1:1"},
		Credit:        CreditConfig{Window: 10, LowWatermark: 2, HighWatermark: 5, RetryAfterMs: 10},
		Approval:      ApprovalConfig{Mode: "precheck"},
		Inference:     InferenceConfig{Provider: "mock"},
		Security:      SecurityConfig{Transport: TransportSecurity{Mode: "dev_plaintext"}},
		AdminTokenEnv: "AGENTOS_TEST_ADMIN_TOKEN",
	}
	cfg.ApplyDefaults()
	cb := cfg.Resilience.CircuitBreaker
	if cb.Enabled {
		t.Fatal("circuit breaker must be disabled by default")
	}
	if cb.FailureThreshold != DefaultCircuitBreakerFailureThreshold || cb.OpenMs != DefaultCircuitBreakerOpenMs {
		t.Fatalf("circuit breaker defaults mismatch: %+v", cb)
	}
	if cb.EffectiveFailureThreshold() != 3 || cb.EffectiveOpenMs() != 30000 {
		t.Fatalf("effective circuit breaker defaults mismatch: %+v", cb)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config should validate: %v", err)
	}
	cfg.Resilience.CircuitBreaker.FailureThreshold = -1
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "resilience.circuit_breaker failure_threshold/open_ms must be >= 0") {
		t.Fatalf("negative failure_threshold must be rejected: %v", err)
	}
	cfg.Resilience.CircuitBreaker.FailureThreshold = 3
	cfg.Resilience.CircuitBreaker.OpenMs = -1
	err = cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "resilience.circuit_breaker failure_threshold/open_ms must be >= 0") {
		t.Fatalf("negative open_ms must be rejected: %v", err)
	}
}
