package touchpoint

import (
	"testing"
	"time"
)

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
