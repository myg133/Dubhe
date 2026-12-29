package touchpoint

import (
	"strings"
	"testing"
)

func r07TouchpointConfig(t *testing.T) *Config {
	t.Helper()
	cfg := &Config{
		TouchpointID: "tp-r07", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: "127.0.0.1:7443", DataDir: t.TempDir(), MCPServerURL: "http://127.0.0.1:9000/mcp",
		Sources:   []SourceConfig{{Source: "alerting", Kind: "none"}},
		Transport: TransportConfig{Mode: "dev_plaintext"},
	}
	cfg.ApplyDefaults()
	return cfg
}

func TestR07TouchpointConfigDefaultsAndValidation(t *testing.T) {
	cfg := r07TouchpointConfig(t)
	if cfg.Health.Enabled {
		t.Fatal("touchpoint health probe must be disabled by default")
	}
	if cfg.Health.Listen != DefaultHealthListen || !isLoopbackAddr(cfg.Health.Listen) {
		t.Fatalf("default health listen must be loopback, got %q", cfg.Health.Listen)
	}
	if cfg.Health.AllowNonLoopback {
		t.Fatal("health non-loopback must be opt-in")
	}
	cb := cfg.Resilience.CircuitBreaker
	if cb.Enabled || cb.FailureThreshold != DefaultCircuitBreakerFailureThreshold || cb.OpenMs != DefaultCircuitBreakerOpenMs {
		t.Fatalf("touchpoint circuit breaker defaults mismatch: %+v", cb)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default touchpoint config should validate: %v", err)
	}
	cfg.Health.Enabled = true
	cfg.Health.Listen = "0.0.0.0:18080"
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "health.listen must be loopback") {
		t.Fatalf("non-loopback health listen must be rejected: %v", err)
	}
	cfg.Health.AllowNonLoopback = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("explicit allow_non_loopback should validate: %v", err)
	}
	cfg.Health.AllowNonLoopback = false
	cfg.Health.Enabled = false
	cfg.Resilience.CircuitBreaker.FailureThreshold = -1
	err = cfg.Validate()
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
