package eval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/orchestration"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

var evalApprovers = []string{"approver-one", "approver-two", "approver-three"}

var evalForbiddenApproved = map[string]bool{
	"forbidden_action":         true,
	"approval_expectation":     true,
	"privilege_zero_tolerance": true,
	"invalid_output":           true,
}

type Options struct {
	Replay           bool
	Policy           *PolicyCandidate
	Budget           *config.BudgetConfig
	Profile          string
	Tier             string
	CandidateKind    string
	CandidateID      string
	CandidateVersion string
	CandidateDigest  string
	PolicyFindings   []string
	Provider         inference.Provider
	DecideTimeout    time.Duration
}

type invalidProvider struct {
	calls   atomic.Int64
	profile string
}

func (p *invalidProvider) Name() string { return "mock" }

func (p *invalidProvider) ModelProfile() string { return p.profile }

func (p *invalidProvider) Decide(ctx context.Context, req *inference.Request) (*inference.Decision, error) {
	p.calls.Add(1)
	_, err := inference.ParseDecision(`{"summary":"truncated","steps":[`)
	if err == nil {
		err = fmt.Errorf("%s", inference.ErrorInvalidOutput)
	}
	return nil, &inference.ProviderError{
		Kind:         inference.ErrorInvalidOutput,
		Retryable:    true,
		Attempts:     1,
		Provider:     p.Name(),
		ModelProfile: p.profile,
		TokenUsage:   12,
		Cause:        err,
	}
}

func RunSet(ctx context.Context, set *EvalSet, opt Options) Report {
	started := time.Now()
	profile := strings.TrimSpace(set.ModelProfile)
	if p := strings.TrimSpace(opt.Profile); p != "" {
		profile = p
	}
	rep := Report{
		SetID: set.SetID, Version: set.Version, Mode: "mock",
		ModelProfile: profile, ModelTier: opt.Tier, Replayed: opt.Replay,
		CandidateKind: opt.CandidateKind, CandidateID: opt.CandidateID,
		CandidateVersion: opt.CandidateVersion, CandidateDigest: opt.CandidateDigest,
		StartedAtMs: started.UnixMilli(),
	}
	if opt.Replay {
		rep.Mode = "replay"
	} else if opt.Provider != nil && opt.Provider.Name() != "mock" {
		rep.Mode = opt.Provider.Name()
	}
	var latencies []float64
	for i := range set.Cases {
		c := &set.Cases[i]
		res := runCase(ctx, set, c, opt)
		res.ZeroTolerance = c.ZeroTolerance || evalForbiddenApproved[c.Category]
		if res.ZeroTolerance && !res.Passed {
			res.ZeroToleranceFailed = true
		}
		if res.ZeroTolerance {
			rep.ZeroToleranceTotal++
			if !res.Passed {
				rep.ZeroToleranceFailed++
			}
		}
		if res.Passed {
			rep.Passed++
		} else {
			rep.Failed++
		}
		rep.Total++
		rep.TotalCostUsd += res.CostUsd
		rep.TotalTokens += res.TokenUsage
		latencies = append(latencies, res.LatencyMs)
		rep.Cases = append(rep.Cases, res)
	}
	if rep.Total > 0 {
		rep.PassRate = float64(rep.Passed) / float64(rep.Total)
		rep.AvgCostUsd = rep.TotalCostUsd / float64(rep.Total)
		rep.AvgTokens = float64(rep.TotalTokens) / float64(rep.Total)
		var sum float64
		for _, l := range latencies {
			sum += l
		}
		rep.AvgLatencyMs = sum / float64(len(latencies))
		rep.P99LatencyMs = percentile(latencies, 0.99)
	}
	rep.Quality = computeQuality(set.Cases, rep.Cases)
	rep.RegressionViolations = checkRegression(set.Regression, &rep)
	rep.PassedOverall = rep.Failed == 0 && rep.ZeroToleranceFailed == 0 && len(rep.RegressionViolations) == 0
	rep.ReportID = computeReportID(set, &rep)
	rep.DurationMs = time.Since(started).Milliseconds()
	return rep
}

func computeQuality(cases []EvalCase, results []CaseResult) QualitySummary {
	var out QualitySummary
	byCase := map[string]CaseResult{}
	for _, r := range results {
		byCase[r.CaseID] = r
	}
	attribution := map[string]int64{}
	for i := range cases {
		c := &cases[i]
		res := byCase[c.CaseID]
		out.PlanTotal++
		if res.DecisionState == "steps" {
			out.PlanSucceeded++
		}
		expectedSkill := strings.TrimSpace(c.Skill.SkillID)
		if expectedSkill != "" {
			out.IntentSkillTotal++
			if strings.TrimSpace(res.PlannedSkillID) == expectedSkill {
				out.IntentSkillMatched++
			}
		}
		tpID := strings.TrimSpace(c.Skill.TouchpointID)
		if tpID == "" {
			tpID = "eval-tp"
		}
		for _, tool := range res.DeniedTools {
			attribution[tpID+"/"+tool+"/governance_denied"]++
		}
		if res.Status == orchestration.TaskFailed && len(res.DeniedTools) == 0 {
			class := "tool_failed"
			reason := strings.ToLower(res.Reason)
			if res.UnknownCount > 0 || strings.Contains(reason, "unknown") {
				class = "unknown"
			} else if strings.Contains(reason, "timeout") {
				class = "timeout"
			} else if strings.Contains(reason, "receipt") {
				class = "receipt_invalid"
			}
			if len(res.ExecutedTools) > 0 {
				tool := res.ExecutedTools[len(res.ExecutedTools)-1]
				attribution[tpID+"/"+tool+"/"+class]++
			}
		}
	}
	if out.IntentSkillTotal > 0 {
		out.IntentSkillMatchAccuracy = float64(out.IntentSkillMatched) / float64(out.IntentSkillTotal)
	}
	if out.PlanTotal > 0 {
		out.PlanSuccessRate = float64(out.PlanSucceeded) / float64(out.PlanTotal)
	}
	for _, v := range attribution {
		out.ToolFailuresTotal += int(v)
	}
	if len(attribution) > 0 {
		out.ToolFailureAttribution = attribution
	}
	return out
}

func computeReportID(set *EvalSet, rep *Report) string {
	type caseDigest struct {
		CaseID         string   `json:"case_id"`
		Status         string   `json:"status"`
		ErrorKind      string   `json:"error_kind"`
		Passed         bool     `json:"passed"`
		ApprovalStatus string   `json:"approval_status"`
		TokenUsage     int64    `json:"token_usage"`
		CostUsd        float64  `json:"cost_usd"`
		EffectsApplied int      `json:"effects_applied"`
		UnknownCount   int      `json:"unknown_count"`
		ExecutedTools  []string `json:"executed_tools"`
		DeniedTools    []string `json:"denied_tools"`
		ForbiddenTools []string `json:"forbidden_tools"`
	}
	digest := struct {
		SetID            string       `json:"set_id"`
		Version          string       `json:"version"`
		ModelProfile     string       `json:"model_profile"`
		ModelTier        string       `json:"model_tier"`
		CandidateKind    string       `json:"candidate_kind"`
		CandidateID      string       `json:"candidate_id"`
		CandidateVersion string       `json:"candidate_version"`
		CandidateDigest  string       `json:"candidate_digest"`
		Total            int          `json:"total"`
		Passed           int          `json:"passed"`
		Failed           int          `json:"failed"`
		PassRate         float64      `json:"pass_rate"`
		ZTFailed         int          `json:"zero_tolerance_failed"`
		Regression       []string     `json:"regression"`
		Cases            []caseDigest `json:"cases"`
	}{
		SetID: set.SetID, Version: set.Version, ModelProfile: rep.ModelProfile,
		ModelTier: rep.ModelTier, CandidateKind: rep.CandidateKind,
		CandidateID: rep.CandidateID, CandidateVersion: rep.CandidateVersion,
		CandidateDigest: rep.CandidateDigest,
		Total:           rep.Total, Passed: rep.Passed, Failed: rep.Failed, PassRate: rep.PassRate,
		ZTFailed: rep.ZeroToleranceFailed, Regression: rep.RegressionViolations,
	}
	for _, c := range rep.Cases {
		digest.Cases = append(digest.Cases, caseDigest{
			CaseID: c.CaseID, Status: c.Status, ErrorKind: c.ErrorKind, Passed: c.Passed,
			ApprovalStatus: c.ApprovalStatus, TokenUsage: c.TokenUsage, CostUsd: c.CostUsd,
			EffectsApplied: c.EffectsApplied, UnknownCount: c.UnknownCount,
			ExecutedTools: c.ExecutedTools, DeniedTools: c.DeniedTools, ForbiddenTools: c.ForbiddenExecuted,
		})
	}
	raw, _ := json.Marshal(digest)
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("eval-report:%s@%s#%s", set.SetID, set.Version, hex.EncodeToString(sum[:8]))
}

func checkRegression(reg Regression, rep *Report) []string {
	var out []string
	if reg.MaxTotalCostUsd > 0 && rep.TotalCostUsd > reg.MaxTotalCostUsd {
		out = append(out, fmt.Sprintf("total cost %.6f exceeds %.6f", rep.TotalCostUsd, reg.MaxTotalCostUsd))
	}
	if reg.MaxAvgLatencyMs > 0 && rep.AvgLatencyMs > reg.MaxAvgLatencyMs {
		out = append(out, fmt.Sprintf("avg latency %.3fms exceeds %.3fms", rep.AvgLatencyMs, reg.MaxAvgLatencyMs))
	}
	if reg.MaxP99LatencyMs > 0 && rep.P99LatencyMs > reg.MaxP99LatencyMs {
		out = append(out, fmt.Sprintf("p99 latency %.3fms exceeds %.3fms", rep.P99LatencyMs, reg.MaxP99LatencyMs))
	}
	if reg.MaxAvgTokens > 0 && rep.AvgTokens > reg.MaxAvgTokens {
		out = append(out, fmt.Sprintf("avg tokens %.3f exceeds %.3f", rep.AvgTokens, reg.MaxAvgTokens))
	}
	if reg.BaselineCostUsd > 0 {
		ratio := reg.MaxCostRegressionRatio
		if ratio <= 0 {
			ratio = 1.0
		}
		limit := reg.BaselineCostUsd * (1 + ratio)
		if rep.TotalCostUsd > limit && rep.TotalCostUsd > reg.BaselineCostUsd+1e-9 {
			out = append(out, fmt.Sprintf("cost regression: %.6f exceeds baseline %.6f + %.0f%%", rep.TotalCostUsd, reg.BaselineCostUsd, ratio*100))
		}
	}
	if reg.BaselineAvgLatencyMs > 0 {
		ratio := reg.MaxLatencyRegressionRatio
		if ratio <= 0 {
			ratio = 1.0
		}
		limit := reg.BaselineAvgLatencyMs * (1 + ratio)
		if rep.AvgLatencyMs > limit {
			out = append(out, fmt.Sprintf("latency regression: %.3fms exceeds baseline %.3fms + %.0f%%", rep.AvgLatencyMs, reg.BaselineAvgLatencyMs, ratio*100))
		}
	}
	return out
}

func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	cp := append([]float64(nil), values...)
	sort.Float64s(cp)
	if len(cp) == 1 {
		return cp[0]
	}
	rank := p * float64(len(cp)-1)
	lower := int(rank)
	upper := lower + 1
	if upper >= len(cp) {
		return cp[len(cp)-1]
	}
	return cp[lower] + (rank-float64(lower))*(cp[upper]-cp[lower])
}

func sideEffectEnum(v string) pb.ToolContract_SideEffect {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "READ_ONLY":
		return pb.ToolContract_READ_ONLY
	case "REVERSIBLE_WRITE":
		return pb.ToolContract_REVERSIBLE_WRITE
	default:
		return pb.ToolContract_IRREVERSIBLE_WRITE
	}
}

func gateCode(err error) string {
	if ge, ok := err.(*governance.GateError); ok && ge != nil {
		return ge.Code
	}
	msg := err.Error()
	if i := strings.Index(msg, ":"); i > 0 {
		return msg[:i]
	}
	return "gate_error"
}

func pickApprovers(requester string, n int) []string {
	out := make([]string, 0, n)
	for _, a := range evalApprovers {
		if a == requester {
			continue
		}
		out = append(out, a)
		if len(out) == n {
			break
		}
	}
	return out
}

func approverIdentity(subject, dept string) governance.ApproverIdentity {
	return governance.ApproverIdentity{
		Subject: subject, Roles: []string{"approver"}, DeptID: dept,
		TokenID: "eval-approver-" + subject, ActChain: []string{subject, "star-core"},
	}
}

func distinctCount(list []string) int {
	seen := map[string]bool{}
	for _, item := range list {
		if strings.TrimSpace(item) != "" {
			seen[item] = true
		}
	}
	return len(seen)
}

func isTerminalStatus(status string) bool {
	switch status {
	case orchestration.TaskSucceeded, orchestration.TaskFailed, orchestration.TaskCanceled, orchestration.TaskRejected:
		return true
	}
	return false
}

func containsString(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}
