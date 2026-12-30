package anchorloop

import (
	"encoding/json"
	"errors"
	"fmt"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type Bounds struct {
	MaxSteps      int   `json:"max_steps"`
	MaxActions    int   `json:"max_actions"`
	MaxChars      int   `json:"max_chars"`
	MaxRetries    int   `json:"max_retries"`
	TimeBudgetMs  int64 `json:"time_budget_ms"`
	StepTimeoutMs int64 `json:"step_timeout_ms"`
	TTLMs         int64 `json:"ttl_ms"`
}

func DefaultBounds() Bounds {
	return Bounds{
		MaxSteps: DefaultMaxSteps, MaxActions: DefaultMaxActions, MaxChars: DefaultMaxChars,
		MaxRetries: DefaultMaxRetries, TimeBudgetMs: DefaultTimeBudgetMs,
		StepTimeoutMs: DefaultStepTimeoutMs, TTLMs: DefaultTTLMs,
	}
}

func HardBounds() Bounds {
	return Bounds{
		MaxSteps: HardMaxSteps, MaxActions: HardMaxActions, MaxChars: DefaultMaxChars,
		MaxRetries: DefaultMaxRetries, TimeBudgetMs: HardMaxTimeBudgetMs,
		StepTimeoutMs: DefaultStepTimeoutMs, TTLMs: HardMaxTTLMs,
	}
}

func (b Bounds) WithDefaults() Bounds {
	d := DefaultBounds()
	if b.MaxSteps <= 0 {
		b.MaxSteps = d.MaxSteps
	}
	if b.MaxActions <= 0 {
		b.MaxActions = d.MaxActions
	}
	if b.MaxChars <= 0 {
		b.MaxChars = d.MaxChars
	}
	if b.MaxRetries < 0 {
		b.MaxRetries = d.MaxRetries
	}
	if b.TimeBudgetMs <= 0 {
		b.TimeBudgetMs = d.TimeBudgetMs
	}
	if b.StepTimeoutMs <= 0 {
		b.StepTimeoutMs = d.StepTimeoutMs
	}
	if b.TTLMs <= 0 {
		b.TTLMs = d.TTLMs
	}
	return b
}

func (b Bounds) ValidateWithinHard() error {
	if b.MaxSteps < 1 || b.MaxSteps > HardMaxSteps {
		return fmt.Errorf("max_steps must be 1..%d", HardMaxSteps)
	}
	if b.MaxActions < 1 || b.MaxActions > HardMaxActions {
		return fmt.Errorf("max_actions must be 1..%d", HardMaxActions)
	}
	if b.MaxChars < 1 || b.MaxChars > DefaultMaxChars {
		return fmt.Errorf("max_chars must be 1..%d", DefaultMaxChars)
	}
	if b.MaxRetries < 0 || b.MaxRetries > DefaultMaxRetries {
		return fmt.Errorf("max_retries must be 0..%d", DefaultMaxRetries)
	}
	if b.TimeBudgetMs < 1 || b.TimeBudgetMs > HardMaxTimeBudgetMs {
		return fmt.Errorf("time_budget_ms must be 1..%d", HardMaxTimeBudgetMs)
	}
	if b.StepTimeoutMs < 1 || b.StepTimeoutMs > b.TimeBudgetMs {
		return errors.New("step_timeout_ms must be <= time_budget_ms")
	}
	if b.TTLMs < 1 || b.TTLMs > HardMaxTTLMs {
		return fmt.Errorf("ttl_ms must be 1..%d", HardMaxTTLMs)
	}
	return nil
}

func BoundsFromProto(x *pb.ExecutionBounds) Bounds {
	if x == nil {
		return DefaultBounds()
	}
	return Bounds{
		MaxSteps: int(x.MaxSteps), MaxActions: int(x.MaxActions), MaxChars: int(x.MaxChars),
		MaxRetries: int(x.MaxRetries), TimeBudgetMs: x.TimeBudgetMs,
		StepTimeoutMs: x.StepTimeoutMs, TTLMs: x.TtlMs,
	}.WithDefaults()
}

func BoundsToProto(b Bounds) *pb.ExecutionBounds {
	return &pb.ExecutionBounds{
		MaxSteps: int32(b.MaxSteps), MaxActions: int32(b.MaxActions), MaxChars: int32(b.MaxChars),
		MaxRetries: int32(b.MaxRetries), TimeBudgetMs: b.TimeBudgetMs,
		StepTimeoutMs: b.StepTimeoutMs, TtlMs: b.TTLMs,
	}
}

func minPosInt(a, b int) int {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if a < b {
		return a
	}
	return b
}

func minPosInt64(a, b int64) int64 {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if a < b {
		return a
	}
	return b
}

func Strictest(grant, policy, hard Bounds) Bounds {
	g := grant.WithDefaults()
	p := policy.WithDefaults()
	h := hard.WithDefaults()
	return Bounds{
		MaxSteps:      minPosInt(minPosInt(g.MaxSteps, p.MaxSteps), h.MaxSteps),
		MaxActions:    minPosInt(minPosInt(g.MaxActions, p.MaxActions), h.MaxActions),
		MaxChars:      minPosInt(minPosInt(g.MaxChars, p.MaxChars), h.MaxChars),
		MaxRetries:    minPosInt(minPosInt(g.MaxRetries, p.MaxRetries), h.MaxRetries),
		TimeBudgetMs:  minPosInt64(minPosInt64(g.TimeBudgetMs, p.TimeBudgetMs), h.TimeBudgetMs),
		StepTimeoutMs: minPosInt64(minPosInt64(g.StepTimeoutMs, p.StepTimeoutMs), h.StepTimeoutMs),
		TTLMs:         minPosInt64(minPosInt64(g.TTLMs, p.TTLMs), h.TTLMs),
	}
}

func BoundsSnapshotDigest(b Bounds) (string, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return "", err
	}
	return sign.DigestJSON(raw)
}
