package orchestration

import (
	"errors"
	"sync"
	"time"

	"agentos/core/config"
	"agentos/shared/obs"
)

var ErrCircuitOpen = errors.New("circuit_open")

const (
	CircuitStateDisabled = "disabled"
	CircuitStateClosed   = "closed"
	CircuitStateOpen     = "open"
	CircuitStateHalfOpen = "half_open"
)

type breakerKey struct {
	touchpointID string
	tool         string
}

type breakerEntry struct {
	failures      int
	state         string
	openUntilMs   int64
	probeInFlight bool
}

type CircuitBreaker struct {
	enabled   bool
	threshold int
	openMs    int64
	now       func() time.Time
	mu        sync.Mutex
	entries   map[breakerKey]*breakerEntry
}

func NewCircuitBreaker(cfg config.CircuitBreakerConfig) *CircuitBreaker {
	return &CircuitBreaker{
		enabled:   cfg.Enabled,
		threshold: cfg.EffectiveFailureThreshold(),
		openMs:    cfg.EffectiveOpenMs(),
		now:       time.Now,
		entries:   map[breakerKey]*breakerEntry{},
	}
}

func (b *CircuitBreaker) SetClock(fn func() time.Time) {
	b.mu.Lock()
	if fn != nil {
		b.now = fn
	}
	b.mu.Unlock()
}

func (b *CircuitBreaker) Enabled() bool { return b != nil && b.enabled }

type BreakerPermit struct {
	b       *CircuitBreaker
	key     breakerKey
	tracked bool
	probe   bool
	done    bool
}

func (p *BreakerPermit) Success() {
	if p == nil || !p.tracked || p.done {
		return
	}
	p.done = true
	p.b.recordSuccess(p.key)
}

func (p *BreakerPermit) Failure() {
	if p == nil || !p.tracked || p.done {
		return
	}
	p.done = true
	p.b.recordFailure(p.key, p.probe)
}

func (p *BreakerPermit) Release() {
	if p == nil || !p.tracked || p.done {
		return
	}
	p.done = true
	if p.probe {
		p.b.releaseProbe(p.key)
	}
}

func (b *CircuitBreaker) Allow(touchpointID, tool string, probeEligible bool) (*BreakerPermit, error) {
	if !b.Enabled() {
		return &BreakerPermit{}, nil
	}
	key := breakerKey{touchpointID: touchpointID, tool: tool}
	b.mu.Lock()
	defer b.mu.Unlock()
	nowMs := b.now().UnixMilli()
	e := b.entries[key]
	if e == nil {
		e = &breakerEntry{state: CircuitStateClosed}
		b.entries[key] = e
	}
	switch e.state {
	case CircuitStateClosed:
		return &BreakerPermit{b: b, key: key, tracked: true}, nil
	case CircuitStateOpen:
		if nowMs < e.openUntilMs || !probeEligible {
			obs.Default().Counter("agentos.circuit_breaker.rejected", map[string]string{"touchpoint": touchpointID, "tool": tool}, 1)
			return nil, ErrCircuitOpen
		}
		e.state = CircuitStateHalfOpen
		e.probeInFlight = true
		return &BreakerPermit{b: b, key: key, tracked: true, probe: true}, nil
	case CircuitStateHalfOpen:
		if !probeEligible || e.probeInFlight {
			obs.Default().Counter("agentos.circuit_breaker.rejected", map[string]string{"touchpoint": touchpointID, "tool": tool}, 1)
			return nil, ErrCircuitOpen
		}
		e.probeInFlight = true
		return &BreakerPermit{b: b, key: key, tracked: true, probe: true}, nil
	default:
		e.state = CircuitStateClosed
		return &BreakerPermit{b: b, key: key, tracked: true}, nil
	}
}

func (b *CircuitBreaker) recordSuccess(key breakerKey) {
	b.mu.Lock()
	wasProbe := false
	if e := b.entries[key]; e != nil && e.state == CircuitStateHalfOpen {
		wasProbe = true
	}
	delete(b.entries, key)
	b.mu.Unlock()
	if wasProbe {
		obs.Default().Counter("agentos.circuit_breaker.probes", map[string]string{"touchpoint": key.touchpointID, "tool": key.tool, "outcome": "success"}, 1)
	}
}

func (b *CircuitBreaker) recordFailure(key breakerKey, probe bool) {
	b.mu.Lock()
	e := b.entries[key]
	if e == nil {
		e = &breakerEntry{state: CircuitStateClosed}
		b.entries[key] = e
	}
	nowMs := b.now().UnixMilli()
	opened := false
	if probe || e.state == CircuitStateHalfOpen {
		e.state = CircuitStateOpen
		e.openUntilMs = nowMs + b.openMs
		e.probeInFlight = false
		opened = true
	} else {
		e.failures++
		if e.failures >= b.threshold {
			e.state = CircuitStateOpen
			e.openUntilMs = nowMs + b.openMs
			e.probeInFlight = false
			opened = true
		}
	}
	b.mu.Unlock()
	if opened {
		obs.Default().Counter("agentos.circuit_breaker.opened", map[string]string{"touchpoint": key.touchpointID, "tool": key.tool}, 1)
	}
	if probe {
		outcome := "failure"
		if !opened {
			outcome = "neutral"
		}
		obs.Default().Counter("agentos.circuit_breaker.probes", map[string]string{"touchpoint": key.touchpointID, "tool": key.tool, "outcome": outcome}, 1)
	}
}

func (b *CircuitBreaker) releaseProbe(key breakerKey) {
	b.mu.Lock()
	if e := b.entries[key]; e != nil && e.state == CircuitStateHalfOpen {
		e.probeInFlight = false
	}
	b.mu.Unlock()
}

func (b *CircuitBreaker) State(touchpointID, tool string) string {
	if !b.Enabled() {
		return CircuitStateDisabled
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entries[breakerKey{touchpointID: touchpointID, tool: tool}]
	if e == nil || e.state == "" {
		return CircuitStateClosed
	}
	return e.state
}

func (b *CircuitBreaker) FailureCount(touchpointID, tool string) int {
	if !b.Enabled() {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entries[breakerKey{touchpointID: touchpointID, tool: tool}]
	if e == nil {
		return 0
	}
	return e.failures
}
