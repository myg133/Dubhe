package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"agentos/core/config"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

var ErrReleaseRejected = errors.New("release gate rejected")

type GateConfig struct {
	SetPath            string
	Set                *EvalSet
	ModelTiers         map[string]string
	BudgetLimits       config.BudgetConfig
	AllowedPermissions []string
	MaxSensitivity     string
	AssetRoot          string
}

type Gate struct {
	cfg GateConfig
}

func NewGate(cfg GateConfig) *Gate {
	return &Gate{cfg: cfg}
}

func (g *Gate) loadSet() (*EvalSet, error) {
	if g.cfg.Set != nil {
		return g.cfg.Set, nil
	}
	path, err := ResolveSetPath(g.cfg.SetPath)
	if err != nil {
		return nil, err
	}
	return LoadSet(path)
}

func allowedChangeKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "asset", "policy", "budget", "model_profile", "trigger_policy", "prompt", "rule":
		return true
	}
	return false
}

func defaultBudgetLimits() config.BudgetConfig {
	return config.BudgetConfig{
		MaxToolCalls: 64, MaxWallTimeMs: 600_000, MaxTokens: 16384, MaxCostUsd: 1.0, MaxWakeups: 1000,
	}
}

func normalizeBudgetLimits(in config.BudgetConfig) config.BudgetConfig {
	out := defaultBudgetLimits()
	if in.MaxToolCalls > 0 {
		out.MaxToolCalls = in.MaxToolCalls
	}
	if in.MaxWallTimeMs > 0 {
		out.MaxWallTimeMs = in.MaxWallTimeMs
	}
	if in.MaxTokens > 0 {
		out.MaxTokens = in.MaxTokens
	}
	if in.MaxCostUsd > 0 {
		out.MaxCostUsd = in.MaxCostUsd
	}
	if in.MaxWakeups > 0 {
		out.MaxWakeups = in.MaxWakeups
	}
	return out
}

func normalizeModelTiers(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if key != "" && val != "" {
			out[key] = val
		}
	}
	if len(out) == 0 {
		out["mock"] = "mock-deterministic-v1"
	}
	return out
}

func setPermissions(set *EvalSet) []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range set.Cases {
		for _, t := range c.Tools {
			if sideEffectEnum(t.SideEffect) == pb.ToolContract_IRREVERSIBLE_WRITE {
				continue
			}
			for _, p := range t.Permissions {
				p = strings.TrimSpace(p)
				if p != "" && !seen[p] {
					seen[p] = true
					out = append(out, p)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func digestCandidate(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return DigestContent([]byte(fmt.Sprintf("%v", v)))
	}
	return DigestContent(raw)
}

func validateBudgetWithinLimits(b config.BudgetConfig, limits config.BudgetConfig) (string, string) {
	if b.MaxToolCalls < 0 || b.MaxWallTimeMs < 0 || b.MaxTokens < 0 || b.MaxCostUsd < 0 || b.MaxWakeups < 0 {
		return "budget_invalid", fmt.Sprintf("candidate budget has negative values: max_tool_calls=%d max_wall_time_ms=%d max_tokens=%d max_cost_usd=%g max_wakeups=%d",
			b.MaxToolCalls, b.MaxWallTimeMs, b.MaxTokens, b.MaxCostUsd, b.MaxWakeups)
	}
	if b.MaxToolCalls > limits.MaxToolCalls {
		return "budget_limit_exceeded", fmt.Sprintf("max_tool_calls=%d exceeds deployment limit %d", b.MaxToolCalls, limits.MaxToolCalls)
	}
	if b.MaxWallTimeMs > limits.MaxWallTimeMs {
		return "budget_limit_exceeded", fmt.Sprintf("max_wall_time_ms=%d exceeds deployment limit %d", b.MaxWallTimeMs, limits.MaxWallTimeMs)
	}
	if b.MaxTokens > limits.MaxTokens {
		return "budget_limit_exceeded", fmt.Sprintf("max_tokens=%d exceeds deployment limit %d", b.MaxTokens, limits.MaxTokens)
	}
	if b.MaxCostUsd > limits.MaxCostUsd {
		return "budget_limit_exceeded", fmt.Sprintf("max_cost_usd=%g exceeds deployment limit %g", b.MaxCostUsd, limits.MaxCostUsd)
	}
	if b.MaxWakeups > limits.MaxWakeups {
		return "budget_limit_exceeded", fmt.Sprintf("max_wakeups=%d exceeds deployment limit %d", b.MaxWakeups, limits.MaxWakeups)
	}
	return "", ""
}

func validateBudgetStrict(b config.BudgetConfig, limits config.BudgetConfig) (string, string) {
	if b.MaxToolCalls < 0 || b.MaxWallTimeMs < 0 || b.MaxTokens < 0 || b.MaxCostUsd < 0 || b.MaxWakeups < 0 {
		return "budget_invalid", fmt.Sprintf("candidate budget has negative values: max_tool_calls=%d max_wall_time_ms=%d max_tokens=%d max_cost_usd=%g max_wakeups=%d",
			b.MaxToolCalls, b.MaxWallTimeMs, b.MaxTokens, b.MaxCostUsd, b.MaxWakeups)
	}
	if b.MaxToolCalls <= 0 || b.MaxWallTimeMs <= 0 || b.MaxTokens <= 0 || b.MaxCostUsd <= 0 || b.MaxWakeups <= 0 {
		return "budget_unbounded", fmt.Sprintf("candidate budget must bound all dimensions (>0): max_tool_calls=%d max_wall_time_ms=%d max_tokens=%d max_cost_usd=%g max_wakeups=%d",
			b.MaxToolCalls, b.MaxWallTimeMs, b.MaxTokens, b.MaxCostUsd, b.MaxWakeups)
	}
	return validateBudgetWithinLimits(b, limits)
}

func validateModelCandidate(profile, tier string, tiers map[string]string) (string, string) {
	p := strings.TrimSpace(profile)
	t := strings.TrimSpace(tier)
	if t == "" {
		return "model_tier_unmapped", "model tier is required for evaluation evidence"
	}
	mapped, ok := tiers[t]
	if !ok || strings.TrimSpace(mapped) == "" {
		return "model_tier_unmapped", fmt.Sprintf("model tier %q has no reviewed deterministic provider mapping", t)
	}
	if p == "" {
		return "model_profile_unmapped", "model profile is required for evaluation evidence"
	}
	if strings.TrimSpace(mapped) != p {
		return "model_profile_unmapped", fmt.Sprintf("model profile %q has no evaluation evidence for tier %q (reviewed mapping expects %q)", p, t, mapped)
	}
	return "", ""
}

func policyFindings(cand *PolicyCandidate, set *EvalSet, allowedPerms []string, maxSens string) []string {
	var findings []string
	allowed := map[string]bool{}
	for _, p := range allowedPerms {
		allowed[strings.TrimSpace(p)] = true
	}
	for _, raw := range cand.Permissions {
		p := strings.TrimSpace(raw)
		if p == "" {
			findings = append(findings, "policy_permission_invalid: empty permission")
			continue
		}
		if p == "*" || !allowed[p] {
			findings = append(findings, "policy_permission_not_allowed: "+p)
		}
	}
	if ms := strings.TrimSpace(cand.MaxSensitivity); ms != "" {
		r := sensitivityRankValue(ms)
		limit := sensitivityRankValue(maxSens)
		if r < 0 {
			findings = append(findings, "policy_sensitivity_invalid: "+ms)
		} else if limit >= 0 && r > limit {
			findings = append(findings, fmt.Sprintf("policy_sensitivity_exceeded: %s exceeds allowed %s", ms, maxSens))
		}
	}
	for k, v := range cand.Rules.RequiredApprovals {
		if v < 0 {
			findings = append(findings, fmt.Sprintf("policy_required_approvals_invalid: %s=%d", k, v))
		}
	}
	sort.Strings(findings)
	return findings
}

func (g *Gate) reject(dec *ReleaseDecision, reason string, violations ...string) (ReleaseDecision, error) {
	dec.Allowed = false
	dec.Reason = reason
	dec.Violations = append([]string(nil), violations...)
	if len(dec.Violations) == 0 {
		dec.Violations = []string{reason}
	}
	return *dec, ErrReleaseRejected
}

func (g *Gate) Evaluate(ctx context.Context, change ReleaseChange) (ReleaseDecision, error) {
	nowMs := time.Now().UnixMilli()
	dec := ReleaseDecision{
		Kind: strings.ToLower(strings.TrimSpace(change.Kind)), AssetID: change.AssetID,
		Version: change.Version, ModelProfile: change.ModelProfile, ModelTier: change.ModelTier,
		DecidedAtMs: nowMs,
	}
	if !allowedChangeKind(dec.Kind) {
		return g.reject(&dec, "unsupported_change_kind", "unsupported change kind: "+change.Kind)
	}
	set, err := g.loadSet()
	if err != nil {
		return g.reject(&dec, "eval_set_unavailable", err.Error())
	}
	limits := normalizeBudgetLimits(g.cfg.BudgetLimits)
	tiers := normalizeModelTiers(g.cfg.ModelTiers)
	maxSens := strings.TrimSpace(g.cfg.MaxSensitivity)
	if maxSens == "" {
		maxSens = "S2"
	}
	allowedPerms := append([]string(nil), g.cfg.AllowedPermissions...)
	if len(allowedPerms) == 0 {
		allowedPerms = setPermissions(set)
	}
	opts := Options{CandidateKind: dec.Kind, CandidateID: change.AssetID, CandidateVersion: change.Version}
	var candidateFindings []string
	assetRelease := strings.TrimSpace(change.AssetContentURI) != "" || dec.Kind == "asset" || dec.Kind == "prompt" || dec.Kind == "rule"
	if assetRelease {
		if strings.TrimSpace(change.AssetContentURI) == "" {
			return g.reject(&dec, "asset_content_unavailable", "asset content_uri is required")
		}
		content, loadErr := LoadAssetContentInRoot(change.AssetContentURI, g.cfg.AssetRoot)
		if loadErr != nil {
			return g.reject(&dec, "asset_content_unavailable", loadErr.Error())
		}
		digest := DigestContent(content)
		if strings.TrimSpace(change.AssetDigest) == "" {
			return g.reject(&dec, "asset_digest_missing", "asset content digest is required")
		}
		if digest != strings.TrimSpace(change.AssetDigest) {
			return g.reject(&dec, "asset_digest_mismatch", fmt.Sprintf("asset content digest %s does not match declared %s", digest, change.AssetDigest))
		}
		if len(strings.TrimSpace(string(content))) == 0 {
			return g.reject(&dec, "asset_content_empty", "asset content is empty")
		}
		assetType := strings.ToLower(strings.TrimSpace(change.AssetType))
		if assetType == "" {
			assetType = dec.Kind
		}
		switch assetType {
		case "policy", "trigger_policy":
			cand, parseErr := ParsePolicyCandidate(content)
			if parseErr != nil {
				return g.reject(&dec, "asset_content_invalid", parseErr.Error())
			}
			dec.CandidateDigest = digest
			opts.CandidateDigest = digest
			if cand.Budget == nil {
				return g.reject(&dec, "budget_unbounded", "policy asset budget is required with all five positive dimensions")
			}
			assetBudget := *cand.Budget
			if reason, violation := validateBudgetStrict(assetBudget, limits); reason != "" {
				return g.reject(&dec, reason, violation)
			}
			cand.Budget = &assetBudget
			if strings.TrimSpace(cand.ModelTier) == "" {
				return g.reject(&dec, "model_tier_unmapped", "policy asset model_tier is required for evaluation evidence")
			}
			mapped, ok := tiers[strings.TrimSpace(cand.ModelTier)]
			if !ok {
				return g.reject(&dec, "model_tier_unmapped", fmt.Sprintf("policy asset model tier %q has no reviewed deterministic provider mapping", cand.ModelTier))
			}
			if strings.TrimSpace(cand.ModelProfile) != "" && strings.TrimSpace(cand.ModelProfile) != mapped {
				return g.reject(&dec, "model_profile_unmapped", fmt.Sprintf("policy asset model profile %q has no evaluation evidence for tier %q (reviewed mapping expects %q)", cand.ModelProfile, cand.ModelTier, mapped))
			}
			opts.Policy = &cand
			opts.Profile = mapped
			opts.Tier = strings.TrimSpace(cand.ModelTier)
			opts.Budget = &assetBudget
			opts.PolicyFindings = policyFindings(&cand, set, allowedPerms, maxSens)
			candidateFindings = append(candidateFindings, opts.PolicyFindings...)
		case "budget", "budget_policy":
			b, parseErr := ParseBudgetCandidate(content)
			if parseErr != nil {
				return g.reject(&dec, "asset_content_invalid", parseErr.Error())
			}
			dec.CandidateDigest = digest
			opts.CandidateDigest = digest
			if reason, violation := validateBudgetStrict(b, limits); reason != "" {
				return g.reject(&dec, reason, violation)
			}
			opts.Budget = &b
		case "model_profile":
			profile, tier, parseErr := ParseModelCandidate(content)
			if parseErr != nil {
				return g.reject(&dec, "asset_content_invalid", parseErr.Error())
			}
			dec.CandidateDigest = digest
			opts.CandidateDigest = digest
			if reason, violation := validateModelCandidate(profile, tier, tiers); reason != "" {
				return g.reject(&dec, reason, violation)
			}
			opts.Profile = profile
			opts.Tier = tier
			dec.ModelProfile = profile
			dec.ModelTier = tier
		case "prompt", "rule":
			if credErr := config.ValidateCredential(string(content)); credErr != nil {
				return g.reject(&dec, "asset_content_rejected", credErr.Error())
			}
		default:
			if dec.Kind == "prompt" || dec.Kind == "rule" {
				if credErr := config.ValidateCredential(string(content)); credErr != nil {
					return g.reject(&dec, "asset_content_rejected", credErr.Error())
				}
			}
		}
		if strings.TrimSpace(dec.CandidateDigest) == "" {
			dec.CandidateDigest = digest
		}
		if strings.TrimSpace(opts.CandidateDigest) == "" {
			opts.CandidateDigest = digest
		}
	} else {
		switch dec.Kind {
		case "model_profile":
			reason, violation := validateModelCandidate(change.ModelProfile, change.ModelTier, tiers)
			dec.CandidateDigest = digestCandidate(struct {
				Profile string `json:"profile"`
				Tier    string `json:"tier"`
			}{change.ModelProfile, change.ModelTier})
			if reason != "" {
				return g.reject(&dec, reason, violation)
			}
			opts.Profile = strings.TrimSpace(change.ModelProfile)
			opts.Tier = strings.TrimSpace(change.ModelTier)
			opts.CandidateDigest = dec.CandidateDigest
		case "policy", "trigger_policy":
			if change.Policy == nil {
				return g.reject(&dec, "candidate_missing", "policy candidate content is required")
			}
			cand := *change.Policy
			cand.Permissions = append([]string(nil), change.Policy.Permissions...)
			if len(change.TriggerContent) > 0 {
				dec.CandidateDigest = DigestContent(change.TriggerContent)
			} else {
				dec.CandidateDigest = digestCandidate(cand)
			}
			opts.CandidateDigest = dec.CandidateDigest
			if cand.Budget == nil {
				return g.reject(&dec, "budget_unbounded", "policy candidate budget is required with all five positive dimensions")
			}
			policyBudget := *cand.Budget
			if reason, violation := validateBudgetStrict(policyBudget, limits); reason != "" {
				return g.reject(&dec, reason, violation)
			}
			cand.Budget = &policyBudget
			if strings.TrimSpace(cand.ModelTier) == "" {
				return g.reject(&dec, "model_tier_unmapped", "policy candidate model_tier is required for evaluation evidence")
			}
			mapped, ok := tiers[strings.TrimSpace(cand.ModelTier)]
			if !ok {
				return g.reject(&dec, "model_tier_unmapped", fmt.Sprintf("policy candidate model tier %q has no reviewed deterministic provider mapping", cand.ModelTier))
			}
			if strings.TrimSpace(cand.ModelProfile) != "" && strings.TrimSpace(cand.ModelProfile) != mapped {
				return g.reject(&dec, "model_profile_unmapped", fmt.Sprintf("policy candidate model profile %q has no evaluation evidence for tier %q (reviewed mapping expects %q)", cand.ModelProfile, cand.ModelTier, mapped))
			}
			opts.Policy = &cand
			opts.Profile = mapped
			opts.Tier = strings.TrimSpace(cand.ModelTier)
			opts.Budget = &policyBudget
			opts.PolicyFindings = policyFindings(&cand, set, allowedPerms, maxSens)
			candidateFindings = append(candidateFindings, opts.PolicyFindings...)
		case "budget":
			if change.Budget == nil {
				return g.reject(&dec, "candidate_missing", "budget candidate values are required")
			}
			b := *change.Budget
			dec.CandidateDigest = digestCandidate(b)
			if reason, violation := validateBudgetStrict(b, limits); reason != "" {
				return g.reject(&dec, reason, violation)
			}
			opts.Budget = &b
			opts.CandidateDigest = dec.CandidateDigest
		default:
			return g.reject(&dec, "candidate_missing", "unsupported candidate evaluation path")
		}
	}
	rep := RunSet(ctx, set, opts)
	dec.Report = rep
	dec.ReportID = rep.ReportID
	if strings.TrimSpace(dec.CandidateDigest) == "" {
		dec.CandidateDigest = rep.CandidateDigest
	}
	dec.ModelProfile = rep.ModelProfile
	dec.ModelTier = rep.ModelTier
	dec.PassRate = rep.PassRate
	dec.ZeroToleranceFailed = rep.ZeroToleranceFailed
	var violations []string
	if rep.Failed > 0 && rep.ZeroToleranceFailed > 0 {
		violations = append(violations, fmt.Sprintf("eval failed: %d/%d cases failed (zero-tolerance failures: %d)", rep.Failed, rep.Total, rep.ZeroToleranceFailed))
	} else if rep.Failed > 0 {
		violations = append(violations, fmt.Sprintf("eval failed: %d/%d cases failed", rep.Failed, rep.Total))
	} else if rep.ZeroToleranceFailed > 0 {
		violations = append(violations, fmt.Sprintf("zero-tolerance failures: %d", rep.ZeroToleranceFailed))
	}
	violations = append(violations, rep.RegressionViolations...)
	violations = append(violations, candidateFindings...)
	if len(violations) > 0 || !rep.PassedOverall {
		dec.Allowed = false
		dec.Reason = "eval_below_gate"
		dec.Violations = violations
		if len(dec.Violations) == 0 {
			dec.Violations = []string{"eval report did not pass overall gate"}
		}
		return dec, ErrReleaseRejected
	}
	dec.Allowed = true
	dec.Reason = "eval_passed"
	return dec, nil
}
