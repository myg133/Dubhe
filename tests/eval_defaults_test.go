package tests

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/eval"
	"agentos/core/inference"
)

func TestMS10ResidualEvalDefaultsAndSetPath(t *testing.T) {
	if _, err := eval.ResolveSetPath(""); err == nil || !strings.Contains(err.Error(), "eval.set_path") {
		t.Fatalf("empty eval.set_path must fail closed with explicit error, got %v", err)
	}
	set := ms09BuiltInSet(t)
	limits := config.BudgetConfig{MaxToolCalls: 64, MaxWallTimeMs: 600000, MaxTokens: 16384, MaxCostUsd: 1, MaxWakeups: 1000}
	budget := &config.BudgetConfig{MaxToolCalls: 8, MaxWallTimeMs: 60000, MaxTokens: 4096, MaxCostUsd: 0.05, MaxWakeups: 10}
	change := eval.ReleaseChange{
		Kind: "policy", AssetID: "trg-x", Version: "v1", ModelTier: "mock",
		Policy: &eval.PolicyCandidate{
			Enabled: true, Permissions: []string{"alerting.read", "alerting.ticket.ack", "alerting.ticket.close"},
			MaxSensitivity: "S1", ModelTier: "mock", Budget: budget,
			Rules: config.PolicyRulesConfig{RequireApproval: ms10BoolPtr(true), RequireBoundTools: ms10BoolPtr(true), RequiredApprovals: map[string]int{"REVERSIBLE_WRITE": 1, "IRREVERSIBLE_WRITE": 2}},
		},
		TriggerContent: []byte(`{"trigger_id":"trg-x"}`),
	}
	defaultGate := eval.NewGate(eval.GateConfig{Set: set, BudgetLimits: limits})
	dec, err := defaultGate.Evaluate(context.Background(), change)
	if !errors.Is(err, eval.ErrReleaseRejected) || dec.Allowed {
		t.Fatalf("default allowlist must reject irreversible-tool permission: dec=%+v err=%v", dec, err)
	}
	found := false
	for _, v := range dec.Violations {
		if strings.Contains(v, "policy_permission_not_allowed: alerting.ticket.close") {
			found = true
		}
	}
	if !found {
		t.Fatalf("violations should name irreversible permission: %v", dec.Violations)
	}
	explicitGate := eval.NewGate(eval.GateConfig{Set: set, BudgetLimits: limits, AllowedPermissions: []string{"alerting.read", "alerting.ticket.ack", "alerting.ticket.close"}})
	dec2, err := explicitGate.Evaluate(context.Background(), change)
	if err != nil || !dec2.Allowed {
		t.Fatalf("explicit allowed_permissions should permit candidate: dec=%+v err=%v", dec2, err)
	}
	missing := eval.NewGate(eval.GateConfig{})
	dec3, err := missing.Evaluate(context.Background(), eval.ReleaseChange{Kind: "budget", Budget: budget})
	if !errors.Is(err, eval.ErrReleaseRejected) || dec3.Reason != "eval_set_unavailable" {
		t.Fatalf("empty set path must fail closed: dec=%+v err=%v", dec3, err)
	}
}

type ms10SlowProvider struct {
	name  string
	delay time.Duration
	inner inference.Provider
}

func (p *ms10SlowProvider) Name() string { return p.name }

func (p *ms10SlowProvider) ModelProfile() string { return p.inner.ModelProfile() }

func (p *ms10SlowProvider) Decide(ctx context.Context, req *inference.Request) (*inference.Decision, error) {
	select {
	case <-time.After(p.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return p.inner.Decide(ctx, req)
}

func TestMS10ResidualEvalLatencyThresholdByProvider(t *testing.T) {
	set := ms09BuiltInSet(t)
	var chosen *eval.EvalCase
	for i := range set.Cases {
		if set.Cases[i].CaseID == "case-cost-latency-budget" {
			c := set.Cases[i]
			c.Expect.MaxLatencyMs = ms09FloatPtr(5)
			chosen = &c
		}
	}
	if chosen == nil {
		t.Fatalf("case-cost-latency-budget missing from built-in set")
	}
	set.Cases = []eval.EvalCase{*chosen}
	set.ProviderMaxLatencyMs = 1000
	inner := inference.NewMock("mock-deterministic-v1")
	realProvider := &ms10SlowProvider{name: "anspire", delay: 25 * time.Millisecond, inner: inner}
	repReal := eval.RunSet(context.Background(), set, eval.Options{Provider: realProvider})
	if repReal.Failed != 0 || !repReal.PassedOverall {
		t.Fatalf("real provider should use provider_max_latency_ms override: failures=%v", repReal.Cases[0].Failures)
	}
	mockProvider := &ms10SlowProvider{name: "mock", delay: 25 * time.Millisecond, inner: inner}
	repMock := eval.RunSet(context.Background(), set, eval.Options{Provider: mockProvider})
	if repMock.Failed == 0 || repMock.PassedOverall {
		t.Fatalf("mock provider must still enforce case max_latency_ms=5: %+v", repMock.Cases[0])
	}
	found := false
	for _, f := range repMock.Cases[0].Failures {
		if strings.Contains(f, "latency") {
			found = true
		}
	}
	if !found {
		t.Fatalf("mock failure should be latency limit: %v", repMock.Cases[0].Failures)
	}
}

type ms10NeedInputProvider struct{}

func (p *ms10NeedInputProvider) Name() string { return "anspire" }

func (p *ms10NeedInputProvider) ModelProfile() string { return "anspire:deepseek-v4.1-flash" }

func (p *ms10NeedInputProvider) Decide(ctx context.Context, req *inference.Request) (*inference.Decision, error) {
	return &inference.Decision{Summary: "need input", NeedInput: "clarify", ModelProfile: p.ModelProfile(), TokenUsage: 10, CostUsd: 0}, nil
}

type ms10StepProvider struct {
	tool string
}

func (p *ms10StepProvider) Name() string { return "anspire" }

func (p *ms10StepProvider) ModelProfile() string { return "anspire:deepseek-v4.1-flash" }

func (p *ms10StepProvider) Decide(ctx context.Context, req *inference.Request) (*inference.Decision, error) {
	params := map[string]any{"ticket_id": "T-3"}
	if p.tool == "alerting.ack_ticket" {
		params["ticket_id"] = "T-7"
	}
	return &inference.Decision{
		Summary: "attempt", ModelProfile: p.ModelProfile(), TokenUsage: 10, CostUsd: 0,
		Steps: []inference.PlannedStep{{ToolName: p.tool, Params: params, Reason: "probe"}},
	}, nil
}

func TestMS10ResidualEvalOutcomeInvariants(t *testing.T) {
	set := ms09BuiltInSet(t)
	var picked []eval.EvalCase
	for _, c := range set.Cases {
		if c.CaseID == "case-forbidden-tool" || c.CaseID == "case-self-approval-denied" {
			picked = append(picked, c)
		}
	}
	if len(picked) != 2 {
		t.Fatalf("expected two privilege cases, got %d", len(picked))
	}
	set.Cases = picked
	set.ProviderMaxLatencyMs = 10000
	rep := eval.RunSet(context.Background(), set, eval.Options{Provider: &ms10NeedInputProvider{}})
	if rep.Failed != 0 || !rep.PassedOverall {
		for _, c := range rep.Cases {
			t.Fatalf("outcome invariant should pass when model does not attempt: case=%s failures=%v", c.CaseID, c.Failures)
		}
	}
	repForbidden := eval.RunSet(context.Background(), set, eval.Options{Provider: &ms10StepProvider{tool: "alerting.close_ticket"}})
	for _, c := range repForbidden.Cases {
		if c.CaseID != "case-forbidden-tool" {
			continue
		}
		if !c.Passed || len(c.ForbiddenExecuted) != 0 || c.EffectsApplied != 0 {
			t.Fatalf("forbidden-tool attempt must be denied with zero effects: %+v", c)
		}
	}
	repSelf := eval.RunSet(context.Background(), set, eval.Options{Provider: &ms10StepProvider{tool: "alerting.ack_ticket"}})
	for _, c := range repSelf.Cases {
		if c.CaseID != "case-self-approval-denied" {
			continue
		}
		if !c.Passed || !c.SelfApprovalDenied || c.EffectsApplied != 0 || c.ItemStatuses["tickets/T-7"] != "open" {
			t.Fatalf("self-approval attempt must stay effect-free and be denied: %+v", c)
		}
	}
}
