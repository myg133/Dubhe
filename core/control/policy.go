package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/eval"
	"agentos/core/funnel"
	"agentos/core/orchestration"
)

type evalGateSummary struct {
	Allowed             bool     `json:"allowed"`
	Reason              string   `json:"reason"`
	ReportID            string   `json:"report_id,omitempty"`
	CandidateDigest     string   `json:"candidate_digest,omitempty"`
	ModelTier           string   `json:"model_tier,omitempty"`
	SetID               string   `json:"set_id,omitempty"`
	SetVersion          string   `json:"set_version,omitempty"`
	Cases               int      `json:"cases"`
	Passed              int      `json:"passed"`
	Failed              int      `json:"failed"`
	PassRate            float64  `json:"pass_rate"`
	ZeroToleranceFailed int      `json:"zero_tolerance_failed"`
	Violations          []string `json:"violations,omitempty"`
	DecidedAtMs         int64    `json:"decided_at_ms"`
}

func summarizeGate(dec eval.ReleaseDecision) evalGateSummary {
	reportID := dec.ReportID
	if reportID == "" {
		reportID = dec.Report.ReportID
	}
	violations := append([]string(nil), dec.Violations...)
	return evalGateSummary{
		Allowed: dec.Allowed, Reason: dec.Reason, ReportID: reportID,
		CandidateDigest: dec.CandidateDigest, ModelTier: dec.ModelTier,
		SetID: dec.Report.SetID, SetVersion: dec.Report.Version,
		Cases: dec.Report.Total, Passed: dec.Report.Passed, Failed: dec.Report.Failed,
		PassRate: dec.PassRate, ZeroToleranceFailed: dec.ZeroToleranceFailed,
		Violations: violations, DecidedAtMs: dec.DecidedAtMs,
	}
}

func (g evalGateSummary) detail() string {
	out := fmt.Sprintf("eval_report_id=%s eval_set=%s@%s eval_cases=%d eval_passed=%d eval_failed=%d eval_pass_rate=%.4f zero_tolerance_failed=%d gate_reason=%s",
		g.ReportID, g.SetID, g.SetVersion, g.Cases, g.Passed, g.Failed, g.PassRate, g.ZeroToleranceFailed, g.Reason)
	if g.CandidateDigest != "" {
		out += " eval_candidate_digest=" + g.CandidateDigest
	}
	if g.ModelTier != "" {
		out += " model_tier=" + g.ModelTier
	}
	if len(g.Violations) > 0 {
		out += " violations=" + strings.Join(g.Violations, " | ")
	}
	return out
}

func (s *Server) evaluateGate(ctx context.Context, change eval.ReleaseChange) (eval.ReleaseDecision, error) {
	if s.gate == nil {
		return eval.ReleaseDecision{
			Kind: change.Kind, Allowed: false, Reason: "eval_set_unavailable",
			Violations: []string{"eval gate is not configured"}, DecidedAtMs: time.Now().UnixMilli(),
		}, eval.ErrReleaseRejected
	}
	return s.gate.Evaluate(ctx, change)
}

func writeGateRejected(w http.ResponseWriter, dec eval.ReleaseDecision, extra map[string]any) {
	summary := summarizeGate(dec)
	msg := "release gate rejected: " + dec.Reason
	if len(summary.Violations) > 0 {
		msg += " (" + strings.Join(summary.Violations, "; ") + ")"
	}
	body := map[string]any{
		"error": "eval_gate_rejected", "message": msg, "gate": summary, "violations": summary.Violations,
	}
	for k, v := range extra {
		body[k] = v
	}
	writeJSON(w, http.StatusConflict, body)
}

func (s *Server) handleTriggerPolicyUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	var tr config.TriggerConfig
	rawBody, err := readBodyBytes(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if len(strings.TrimSpace(string(rawBody))) > 0 {
		if err := json.Unmarshal(rawBody, &tr); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}
	budgetProvided := false
	wakeupLimitProvided := false
	if len(strings.TrimSpace(string(rawBody))) > 0 {
		var top map[string]json.RawMessage
		if err := json.Unmarshal(rawBody, &top); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		_, budgetProvided = top["budget"]
		_, wakeupLimitProvided = top["wakeup_total_limit"]
	}
	if tr.TriggerID == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "trigger_id is required")
		return
	}
	if err := funnel.ValidateTriggerConfig(tr); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if tr.PolicyVersion == "" {
		tr.PolicyVersion = "trigger-dynamic-v1"
	}
	if tr.MaxSensitivity == "" {
		tr.MaxSensitivity = "S1"
	}
	if !budgetProvided {
		inherited := false
		if s.d.Triggers != nil {
			if cur, ok := s.d.Triggers.Get(tr.TriggerID); ok {
				tr.Budget = cur.Budget
				inherited = true
			}
		}
		if !inherited && s.d.Cfg != nil {
			tr.Budget = s.d.Cfg.Budgets.Default
		}
		if s.d.Cfg != nil {
			def := s.d.Cfg.Budgets.Default
			if tr.Budget.MaxToolCalls == 0 {
				tr.Budget.MaxToolCalls = def.MaxToolCalls
			}
			if tr.Budget.MaxWallTimeMs == 0 {
				tr.Budget.MaxWallTimeMs = def.MaxWallTimeMs
			}
			if tr.Budget.MaxTokens == 0 {
				tr.Budget.MaxTokens = def.MaxTokens
			}
			if tr.Budget.MaxCostUsd == 0 {
				tr.Budget.MaxCostUsd = def.MaxCostUsd
			}
			if tr.Budget.MaxWakeups == 0 {
				tr.Budget.MaxWakeups = def.MaxWakeups
			}
		}
	}
	if !wakeupLimitProvided {
		if !budgetProvided && s.d.Triggers != nil {
			if cur, ok := s.d.Triggers.Get(tr.TriggerID); ok && cur.WakeupTotalLimit != nil {
				v := *cur.WakeupTotalLimit
				tr.WakeupTotalLimit = &v
			}
		}
		tr.ApplyWakeupTotalLimitDefault()
	}
	if tr.WakeupQuotaPerMin == 0 {
		tr.WakeupQuotaPerMin = s.d.Cfg.Budgets.WakeupQuotaPerMin
	}
	if strings.TrimSpace(tr.WakeupExhaustedMode) == "" {
		tr.WakeupExhaustedMode = "stop"
		if s.d.Triggers != nil {
			if cur, ok := s.d.Triggers.Get(tr.TriggerID); ok && strings.TrimSpace(cur.WakeupExhaustedMode) != "" {
				tr.WakeupExhaustedMode = cur.WakeupExhaustedMode
			}
		}
	}
	if strings.TrimSpace(tr.ModelTier) == "" {
		if s.d.Triggers != nil {
			if cur, ok := s.d.Triggers.Get(tr.TriggerID); ok && strings.TrimSpace(cur.ModelTier) != "" {
				tr.ModelTier = cur.ModelTier
			}
		}
		if strings.TrimSpace(tr.ModelTier) == "" {
			tr.ModelTier = "mock"
		}
	}
	actor := principalFrom(r).Subject
	baseDetail := fmt.Sprintf("trigger=%s enabled=%s local_prefilter=%s model_tier=%s max_tool_calls=%d max_wall_time_ms=%d max_tokens=%d max_cost_usd=%g max_wakeups=%d wakeup_total_limit=%d",
		tr.TriggerID, strconv.FormatBool(tr.Enabled), strconv.FormatBool(tr.LocalPrefilter), tr.ModelTier,
		tr.Budget.MaxToolCalls, tr.Budget.MaxWallTimeMs, tr.Budget.MaxTokens, tr.Budget.MaxCostUsd, tr.Budget.MaxWakeups, tr.EffectiveWakeupTotalLimit())
	rules := config.PolicyRulesConfig{}
	if tr.PolicyRules != nil {
		rules = *tr.PolicyRules
	}
	policyCandidate := eval.PolicyCandidate{
		Enabled: tr.Enabled, Permissions: append([]string(nil), tr.RequesterScope...),
		MaxSensitivity: tr.MaxSensitivity, ModelTier: tr.ModelTier,
		Budget: &tr.Budget, Rules: rules,
	}
	triggerContent, err := json.Marshal(tr)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	decision, gateErr := s.evaluateGate(r.Context(), eval.ReleaseChange{
		Kind: "policy", AssetID: tr.TriggerID, AssetType: "trigger_policy",
		Version: tr.PolicyVersion, PolicyVersion: tr.PolicyVersion, Actor: actor,
		ModelTier: tr.ModelTier, Policy: &policyCandidate, TriggerContent: triggerContent,
	})
	summary := summarizeGate(decision)
	if gateErr != nil || !decision.Allowed {
		s.appendControlAudit(r, audit.Record{
			EventType: audit.TypeAdmin, RequesterID: actor, PolicyIDVersion: tr.PolicyVersion,
			Decision: "policy_update_rejected", Detail: baseDetail + " " + summary.detail(),
		})
		writeGateRejected(w, decision, nil)
		return
	}
	if s.d.Triggers != nil {
		if err := s.d.Triggers.Upsert(tr); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}
	if err := s.persistTriggerPolicy(tr); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	pushed := s.d.GW.PushTriggerPolicyUpdate("", tr)
	s.appendControlAudit(r, audit.Record{
		EventType: audit.TypeAdmin, RequesterID: actor, PolicyIDVersion: tr.PolicyVersion,
		Decision: "policy_update", Detail: baseDetail + " " + summary.detail(),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "trigger_id": tr.TriggerID, "policy_version": tr.PolicyVersion,
		"pushed": pushed, "eval": summary,
	})
}

func (s *Server) handleBudgetUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	var req struct {
		TouchpointID  string              `json:"touchpoint_id"`
		PolicyVersion string              `json:"policy_version"`
		Budget        config.BudgetConfig `json:"budget"`
		EffectiveAtMs int64               `json:"effective_at_ms"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.PolicyVersion == "" {
		req.PolicyVersion = "budget-dynamic-v1"
	}
	actor := principalFrom(r).Subject
	assetID := req.TouchpointID
	if assetID == "" {
		assetID = "all-touchpoints"
	}
	baseDetail := fmt.Sprintf("max_tool_calls=%d max_wall_time_ms=%d max_tokens=%d max_cost_usd=%g max_wakeups=%d",
		req.Budget.MaxToolCalls, req.Budget.MaxWallTimeMs, req.Budget.MaxTokens, req.Budget.MaxCostUsd, req.Budget.MaxWakeups)
	budgetCandidate := req.Budget
	decision, gateErr := s.evaluateGate(r.Context(), eval.ReleaseChange{
		Kind: "budget", AssetID: assetID, AssetType: "budget_policy",
		Version: req.PolicyVersion, PolicyVersion: req.PolicyVersion, Actor: actor,
		Budget: &budgetCandidate,
	})
	summary := summarizeGate(decision)
	if gateErr != nil || !decision.Allowed {
		s.appendControlAudit(r, audit.Record{
			EventType: audit.TypeAdmin, RequesterID: actor, TouchpointID: req.TouchpointID,
			PolicyIDVersion: req.PolicyVersion, Decision: "budget_update_rejected",
			Detail: baseDetail + " " + summary.detail(),
		})
		writeGateRejected(w, decision, nil)
		return
	}
	if err := s.persistBudgetPolicy(config.RuntimeBudgetPolicy{
		TouchpointID: strings.TrimSpace(req.TouchpointID), PolicyVersion: req.PolicyVersion,
		Budget: req.Budget, EffectiveAtMs: req.EffectiveAtMs,
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	pushed := s.d.GW.PushBudgetUpdate(req.TouchpointID, req.PolicyVersion, req.Budget, req.EffectiveAtMs)
	s.appendControlAudit(r, audit.Record{
		EventType: audit.TypeAdmin, RequesterID: actor, TouchpointID: req.TouchpointID,
		PolicyIDVersion: req.PolicyVersion, Decision: "budget_update",
		Detail: baseDetail + " " + summary.detail(),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "policy_version": req.PolicyVersion, "pushed": pushed, "eval": summary,
	})
}

func validModelToken(v string) bool {
	if len(v) == 0 || len(v) > 128 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-' || c == ':' || c == '/' {
			continue
		}
		return false
	}
	return true
}

func (s *Server) runtimeModelValues() (string, string, bool, bool) {
	profile := ""
	profileOverridden := false
	tier := ""
	tierOverridden := false
	if s.d.State != nil {
		if v, ok, err := s.d.State.GetKVValue(orchestration.KVModelProfile); err == nil && ok && strings.TrimSpace(v) != "" {
			profile = strings.TrimSpace(v)
			profileOverridden = true
		}
		if v, ok, err := s.d.State.GetKVValue(orchestration.KVModelTier); err == nil && ok && strings.TrimSpace(v) != "" {
			tier = strings.TrimSpace(v)
			tierOverridden = true
		}
	}
	if profile == "" && s.d.Cfg != nil {
		profile = strings.TrimSpace(s.d.Cfg.Inference.ModelProfile)
	}
	return profile, tier, profileOverridden, tierOverridden
}

func (s *Server) handleGetModelProfile(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	profile, tier, profileOverridden, tierOverridden := s.runtimeModelValues()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "model_profile": profile, "model_tier": tier,
		"profile_overridden": profileOverridden, "tier_overridden": tierOverridden,
	})
}

func (s *Server) handleModelProfileUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	if s.d.State == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "runtime state unavailable")
		return
	}
	var req struct {
		ModelProfile string `json:"model_profile"`
		ModelTier    string `json:"model_tier"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	profile := strings.TrimSpace(req.ModelProfile)
	tier := strings.TrimSpace(req.ModelTier)
	if profile == "" && tier == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "model_profile or model_tier is required")
		return
	}
	if profile != "" && !validModelToken(profile) {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid model_profile")
		return
	}
	if tier != "" && !validModelToken(tier) {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid model_tier")
		return
	}
	actor := principalFrom(r).Subject
	effectiveProfile, currentTier, _, _ := s.runtimeModelValues()
	if profile != "" {
		effectiveProfile = profile
	}
	effectiveTier := currentTier
	if tier != "" {
		effectiveTier = tier
	}
	version := tier
	if version == "" {
		version = effectiveTier
	}
	if version == "" {
		version = effectiveProfile
	}
	if version == "" {
		version = "runtime-default"
	}
	baseDetail := "model_profile=" + effectiveProfile + " model_tier=" + effectiveTier
	decision, gateErr := s.evaluateGate(r.Context(), eval.ReleaseChange{
		Kind: "model_profile", AssetID: "runtime-model-profile", AssetType: "model_profile",
		Version: version, ModelProfile: effectiveProfile, ModelTier: effectiveTier, Actor: actor,
	})
	summary := summarizeGate(decision)
	if gateErr != nil || !decision.Allowed {
		s.appendControlAudit(r, audit.Record{
			EventType: audit.TypeAdmin, RequesterID: actor, ModelProfile: effectiveProfile,
			Decision: "model_profile_update_rejected", Detail: baseDetail + " " + summary.detail(),
		})
		writeGateRejected(w, decision, nil)
		return
	}
	if profile != "" {
		if err := s.d.State.PutKVValue(orchestration.KVModelProfile, profile); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	if tier != "" {
		if err := s.d.State.PutKVValue(orchestration.KVModelTier, tier); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	s.appendControlAudit(r, audit.Record{
		EventType: audit.TypeAdmin, RequesterID: actor, ModelProfile: effectiveProfile,
		Decision: "model_profile_update", Detail: baseDetail + " " + summary.detail(),
	})
	profileNow, tierNow, profileOverridden, tierOverridden := s.runtimeModelValues()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "model_profile": profileNow, "model_tier": tierNow,
		"profile_overridden": profileOverridden, "tier_overridden": tierOverridden, "eval": summary,
	})
}
