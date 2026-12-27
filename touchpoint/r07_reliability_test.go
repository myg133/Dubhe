package touchpoint

import (
	"strings"
	"testing"
	"time"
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

func TestR07TouchpointCircuitBreakerStateMachine(t *testing.T) {
	disabled := newToolCircuitBreaker("tp-r07", CircuitBreakerConfig{}, nil)
	if disabled.state("tool.read") != "disabled" {
		t.Fatalf("disabled breaker state mismatch")
	}
	if _, err := disabled.allow("tool.read", false); err != nil {
		t.Fatalf("disabled breaker must allow calls: %v", err)
	}
	nowMs := int64(1000)
	cfg := CircuitBreakerConfig{Enabled: true, FailureThreshold: 2, OpenMs: 1000}
	b := newToolCircuitBreaker("tp-r07", cfg, func() time.Time { return time.UnixMilli(nowMs) })
	p, err := b.allow("tool.read", true)
	if err != nil {
		t.Fatalf("first call must be allowed: %v", err)
	}
	p.failure()
	if b.state("tool.read") != tcbStateClosed || b.failureCount("tool.read") != 1 {
		t.Fatalf("first failure must keep closed with count 1: state=%s failures=%d", b.state("tool.read"), b.failureCount("tool.read"))
	}
	p, err = b.allow("tool.read", true)
	if err != nil {
		t.Fatalf("second call must be allowed: %v", err)
	}
	p.failure()
	if b.state("tool.read") != tcbStateOpen {
		t.Fatalf("threshold must open circuit, state=%s", b.state("tool.read"))
	}
	if _, err := b.allow("tool.read", true); err != errCircuitOpen {
		t.Fatalf("open circuit must reject read calls: %v", err)
	}
	if _, err := b.allow("other.tool", true); err != nil {
		t.Fatalf("other tool must remain independent: %v", err)
	}
	nowMs += 500
	if _, err := b.allow("tool.read", true); err != errCircuitOpen {
		t.Fatalf("circuit must stay open during open_ms: %v", err)
	}
	nowMs += 500
	if _, err := b.allow("tool.read", false); err != errCircuitOpen {
		t.Fatalf("write calls must not probe a half-open circuit: %v", err)
	}
	probe, err := b.allow("tool.read", true)
	if err != nil {
		t.Fatalf("read probe after open_ms must be allowed: %v", err)
	}
	if b.state("tool.read") != tcbStateHalfOpen {
		t.Fatalf("read probe must enter half-open, state=%s", b.state("tool.read"))
	}
	if _, err := b.allow("tool.read", true); err != errCircuitOpen {
		t.Fatalf("second concurrent probe must be rejected: %v", err)
	}
	probe.failure()
	if b.state("tool.read") != tcbStateOpen {
		t.Fatalf("failed probe must reopen circuit, state=%s", b.state("tool.read"))
	}
	nowMs += 1000
	probe, err = b.allow("tool.read", true)
	if err != nil {
		t.Fatalf("second probe must be allowed: %v", err)
	}
	probe.success()
	if b.state("tool.read") != tcbStateClosed || b.failureCount("tool.read") != 0 {
		t.Fatalf("successful probe must close circuit: state=%s failures=%d", b.state("tool.read"), b.failureCount("tool.read"))
	}
	fresh := newToolCircuitBreaker("tp-r07", cfg, nil)
	if fresh.state("tool.read") != tcbStateClosed {
		t.Fatal("circuit breaker state must be volatile across instances")
	}
	if _, err := fresh.allow("tool.read", false); err != nil {
		t.Fatalf("fresh volatile breaker must allow: %v", err)
	}
}
