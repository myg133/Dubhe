package tests

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"agentos/core/config"
	"agentos/core/orchestration"
	"github.com/google/uuid"
)

func TestMS09ControlGateRejectsBelowThresholdHTTP(t *testing.T) {
	a := startMS09ControlEnvWith(t, ms09NegativeSetPath(t), func(cfg *config.Config) {
		cfg.Eval.ModelTiers = map[string]string{"mock": "mock-deterministic-v1", "tier-runtime": "mock-runtime-v2"}
	})
	addr := a.ControlAddr()

	policyTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	resp, code, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", policyTrace, ms09ValidPolicyBody("trg-alert@v2"))
	if code != 409 || asStr(resp["error"]) != "eval_gate_rejected" {
		t.Fatalf("policy update should be gate rejected: code=%d resp=%v", code, resp)
	}
	gate := asMap(resp["gate"])
	reportID := asStr(gate["report_id"])
	if gate["allowed"] != false || asStr(gate["reason"]) != "eval_below_gate" || reportID == "" ||
		asNum(gate["cases"]) != 11 || asNum(gate["passed"]) != 10 || asNum(gate["failed"]) != 1 ||
		asNum(gate["pass_rate"]) >= 1 || len(asList(resp["violations"])) == 0 {
		t.Fatalf("policy rejection gate summary unexpected: resp=%v", resp)
	}
	tr, ok := a.Triggers.Get("trg-alert")
	if !ok || tr.PolicyVersion != "trg-alert@v1" {
		t.Fatalf("rejected policy update must not apply: ok=%v trigger=%+v", ok, tr)
	}
	rec := ms09FindOneDecision(t, a, "policy_update_rejected")
	ms09AssertPrincipalAndTrace(t, rec, policyTrace)
	ms09DetailHas(t, rec, "trigger=trg-alert", "eval_report_id="+reportID, "eval_cases=11", "eval_passed=10", "eval_failed=1", "gate_reason=eval_below_gate", "eval failed: 1/11 cases failed")
	if len(ms09DecisionRecords(t, a, "policy_update")) != 0 {
		t.Fatalf("rejected policy update must not write policy_update success audit")
	}

	budgetTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	budgetResp, bcode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/budget", budgetTrace, ms09ValidBudgetBody())
	if bcode != 409 || asStr(budgetResp["error"]) != "eval_gate_rejected" {
		t.Fatalf("budget update should be gate rejected: code=%d resp=%v", bcode, budgetResp)
	}
	bgate := asMap(budgetResp["gate"])
	breportID := asStr(bgate["report_id"])
	if bgate["allowed"] != false || asStr(bgate["reason"]) != "eval_below_gate" || breportID == "" || asNum(bgate["failed"]) != 1 {
		t.Fatalf("budget rejection gate summary unexpected: resp=%v", budgetResp)
	}
	rec = ms09FindOneDecision(t, a, "budget_update_rejected")
	ms09AssertPrincipalAndTrace(t, rec, budgetTrace)
	ms09DetailHas(t, rec, "eval_report_id="+breportID, "eval_cases=11", "eval_failed=1", "gate_reason=eval_below_gate", "eval failed: 1/11 cases failed")
	if len(ms09DecisionRecords(t, a, "budget_update")) != 0 {
		t.Fatalf("rejected budget update must not write budget_update success audit")
	}

	modelTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	modelResp, mcode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/model/profile", modelTrace, map[string]any{
		"model_profile": "mock-runtime-v2", "model_tier": "tier-runtime",
	})
	if mcode != 409 || asStr(modelResp["error"]) != "eval_gate_rejected" {
		t.Fatalf("model profile update should be gate rejected: code=%d resp=%v", mcode, modelResp)
	}
	mgate := asMap(modelResp["gate"])
	mreportID := asStr(mgate["report_id"])
	if mgate["allowed"] != false || asStr(mgate["reason"]) != "eval_below_gate" || mreportID == "" || asNum(mgate["failed"]) != 1 {
		t.Fatalf("model profile rejection gate summary unexpected: resp=%v", modelResp)
	}
	if v, found, _ := a.State.GetKVValue(orchestration.KVModelProfile); found && v != "" {
		t.Fatalf("rejected model profile must not be written: %q", v)
	}
	if v, found, _ := a.State.GetKVValue(orchestration.KVModelTier); found && v != "" {
		t.Fatalf("rejected model tier must not be written: %q", v)
	}
	if a.Activities.RuntimeModelProfile == nil || a.Activities.RuntimeModelProfile() != "mock-deterministic-v1" ||
		a.Activities.RuntimeModelTier == nil || a.Activities.RuntimeModelTier() != "" {
		t.Fatalf("rejected model profile must not change runtime callbacks")
	}
	rec = ms09FindOneDecision(t, a, "model_profile_update_rejected")
	ms09AssertPrincipalAndTrace(t, rec, modelTrace)
	ms09DetailHas(t, rec, "model_profile=mock-runtime-v2", "model_tier=tier-runtime", "eval_report_id="+mreportID, "eval_cases=11", "eval_failed=1", "gate_reason=eval_below_gate", "eval failed: 1/11 cases failed")
	if len(ms09DecisionRecords(t, a, "model_profile_update")) != 0 {
		t.Fatalf("rejected model profile update must not write success audit")
	}

	regResp, regCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets", strings.ReplaceAll(uuid.NewString(), "-", ""), map[string]any{
		"asset_id": "trg-alert-negative", "type": "policy", "version": "v2",
		"owner_dept": "it-ops", "visibility": "private", "content_uri": func() string { u, _ := ms09WriteAssetContent(t, ms09PolicyAssetContent); return u }(),
	})
	if regCode != 200 || asStr(asMap(regResp["asset"])["status"]) != "draft" {
		t.Fatalf("asset register failed: code=%d resp=%v", regCode, regResp)
	}
	submitResp, submitCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets/trg-alert-negative/v2/submit", strings.ReplaceAll(uuid.NewString(), "-", ""), map[string]any{})
	if submitCode != 200 || asStr(asMap(submitResp["asset"])["status"]) != "in_review" {
		t.Fatalf("asset submit failed: code=%d resp=%v", submitCode, submitResp)
	}
	releaseTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	releaseResp, releaseCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets/trg-alert-negative/v2/release", releaseTrace, map[string]any{})
	if releaseCode != 409 || asStr(releaseResp["error"]) != "eval_gate_rejected" {
		t.Fatalf("asset release should be gate rejected: code=%d resp=%v", releaseCode, releaseResp)
	}
	agate := asMap(releaseResp["gate"])
	areportID := asStr(agate["report_id"])
	if agate["allowed"] != false || asStr(agate["reason"]) != "eval_below_gate" || areportID == "" || asNum(agate["failed"]) != 1 {
		t.Fatalf("asset rejection gate summary unexpected: resp=%v", releaseResp)
	}
	rejectedAsset := asMap(releaseResp["asset"])
	if asStr(rejectedAsset["status"]) != "in_review" || asStr(rejectedAsset["gate_decision"]) != "eval_below_gate" ||
		asStr(rejectedAsset["gate_reason"]) == "" || asNum(rejectedAsset["approved_at_ms"]) != 0 || asStr(rejectedAsset["gate_report_id"]) != "" {
		t.Fatalf("rejected asset record unexpected: %v", rejectedAsset)
	}
	gotResp, gotCode, _ := ms09ControlReq(t, addr, http.MethodGet, "/api/admin/assets/trg-alert-negative/v2", "", nil)
	gotAsset := asMap(gotResp["asset"])
	if gotCode != 200 || asStr(gotAsset["status"]) != "in_review" || asStr(gotAsset["gate_decision"]) != "eval_below_gate" || asNum(gotAsset["gate_pass_rate"]) <= 0 {
		t.Fatalf("rejected asset was mutated unexpectedly: code=%d resp=%v", gotCode, gotResp)
	}
	rec = ms09FindOneDecision(t, a, "asset_release_rejected")
	ms09AssertPrincipalAndTrace(t, rec, releaseTrace)
	if len(rec.AssetRefs) != 1 || rec.AssetRefs[0] != "trg-alert-negative@v2" {
		t.Fatalf("asset_release_rejected audit asset_refs unexpected: %+v", rec.AssetRefs)
	}
	ms09DetailHas(t, rec, "status=in_review", "eval_report_id="+areportID, "eval_cases=11", "eval_failed=1", "gate_reason=eval_below_gate", "eval failed: 1/11 cases failed")
	if len(ms09DecisionRecords(t, a, "asset_release")) != 0 {
		t.Fatalf("rejected asset release must not write asset_release success audit")
	}
}

func TestMS09ControlGatePolicyBudgetInheritStrictSandboxAndDigestHTTP(t *testing.T) {
	a := startMS09ControlEnvWith(t, filepath.Join("..", "eval", "sets", "minimal-v1.json"), func(cfg *config.Config) {
		cfg.Triggers[0].Budget = config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxTokens: 4096, MaxCostUsd: 0.05, MaxWakeups: 10}
	})
	addr := a.ControlAddr()

	aTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	aResp, aCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", aTrace, ms09ValidPolicyBody("trg-alert@v2"))
	if aCode != 200 || aResp["ok"] != true {
		t.Fatalf("policy update without budget should inherit existing budget and pass: code=%d resp=%v", aCode, aResp)
	}
	aGate := asMap(aResp["eval"])
	aDigest, aReport := asStr(aGate["candidate_digest"]), asStr(aGate["report_id"])
	if aDigest == "" || aReport == "" {
		t.Fatalf("policy success eval missing candidate digest/report id: %v", aGate)
	}
	tr, ok := a.Triggers.Get("trg-alert")
	if !ok || tr.Budget.MaxToolCalls != 5 || tr.Budget.MaxWallTimeMs != 60000 || tr.Budget.MaxTokens != 4096 || tr.Budget.MaxCostUsd != 0.05 || tr.Budget.MaxWakeups != 10 {
		t.Fatalf("omitted budget must inherit all five existing dimensions, got %+v", tr.Budget)
	}
	rec := ms09LastDecision(t, a, "policy_update")
	ms09AssertPrincipalAndTrace(t, rec, aTrace)
	ms09DetailHas(t, rec, "eval_candidate_digest="+aDigest, "max_tokens=4096", "max_cost_usd=0.05", "max_wakeups=10")

	bBody := ms09ValidPolicyBody("trg-alert@v2")
	bBody["conditions"] = []map[string]any{{"field": "payload.severity", "op": "lte", "value": 2}}
	bBody["intent_template"] = "handle alert variant"
	bTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	bResp, bCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", bTrace, bBody)
	if bCode != 200 || bResp["ok"] != true {
		t.Fatalf("policy update with changed conditions/template should pass: code=%d resp=%v", bCode, bResp)
	}
	bGate := asMap(bResp["eval"])
	bDigest, bReport := asStr(bGate["candidate_digest"]), asStr(bGate["report_id"])
	if bDigest == "" || bReport == "" || bDigest == aDigest || bReport == aReport {
		t.Fatalf("candidate digest/report id must cover full TriggerConfig: a=(%s,%s) b=(%s,%s)", aDigest, aReport, bDigest, bReport)
	}
	tr, _ = a.Triggers.Get("trg-alert")
	if tr.IntentTemplate != "handle alert variant" || len(tr.Conditions) != 1 || tr.Conditions[0].Value != float64(2) {
		t.Fatalf("changed full trigger config not applied: %+v", tr)
	}

	zeroBudget := ms09FullBudget()
	zeroBudget["max_wakeups"] = 0
	zeroTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	zeroResp, zeroCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", zeroTrace, ms09PolicyBodyWithBudget("trg-alert@v3", zeroBudget))
	if zeroCode != 409 || asStr(zeroResp["error"]) != "eval_gate_rejected" || asStr(asMap(zeroResp["gate"])["reason"]) != "budget_unbounded" {
		t.Fatalf("explicit zero policy budget must be rejected: code=%d resp=%v", zeroCode, zeroResp)
	}
	rec = ms09LastDecision(t, a, "policy_update_rejected")
	ms09AssertPrincipalAndTrace(t, rec, zeroTrace)
	ms09DetailHas(t, rec, "gate_reason=budget_unbounded", "max_wakeups=0")

	partialTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	partialResp, partialCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", partialTrace, ms09PolicyBodyWithBudget("trg-alert@v3", map[string]any{"max_tool_calls": 8, "max_wall_time_ms": 60000}))
	if partialCode != 409 || asStr(partialResp["error"]) != "eval_gate_rejected" || asStr(asMap(partialResp["gate"])["reason"]) != "budget_unbounded" {
		t.Fatalf("partial policy budget must be rejected as unbounded: code=%d resp=%v", partialCode, partialResp)
	}

	negBudget := ms09FullBudget()
	negBudget["max_tokens"] = -1
	negTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	negResp, negCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", negTrace, ms09PolicyBodyWithBudget("trg-alert@v3", negBudget))
	if negCode != 409 || asStr(negResp["error"]) != "eval_gate_rejected" || asStr(asMap(negResp["gate"])["reason"]) != "budget_invalid" {
		t.Fatalf("negative policy budget must be rejected: code=%d resp=%v", negCode, negResp)
	}

	hugePolicyBudget := map[string]any{"max_tool_calls": 9999999, "max_wall_time_ms": 999999999, "max_tokens": 999999999, "max_cost_usd": 999999, "max_wakeups": 999999}
	hugeTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	hugeResp, hugeCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", hugeTrace, ms09PolicyBodyWithBudget("trg-alert@v3", hugePolicyBudget))
	if hugeCode != 409 || asStr(hugeResp["error"]) != "eval_gate_rejected" || asStr(asMap(hugeResp["gate"])["reason"]) != "budget_limit_exceeded" {
		t.Fatalf("oversized policy budget must be rejected: code=%d resp=%v", hugeCode, hugeResp)
	}
	rec = ms09LastDecision(t, a, "policy_update_rejected")
	ms09DetailHas(t, rec, "gate_reason=budget_limit_exceeded")

	tightToolBudget := ms09FullBudget()
	tightToolBudget["max_tool_calls"] = 1
	tightTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	tightResp, tightCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", tightTrace, ms09PolicyBodyWithBudget("trg-alert@v3", tightToolBudget))
	tightGate := asMap(tightResp["gate"])
	if tightCode != 409 || asStr(tightResp["error"]) != "eval_gate_rejected" || asStr(tightGate["reason"]) != "eval_below_gate" || asNum(tightGate["failed"]) <= 0 || asStr(tightGate["report_id"]) == "" {
		t.Fatalf("tight policy max_tool_calls must fail sandbox evaluation: code=%d resp=%v", tightCode, tightResp)
	}
	rec = ms09LastDecision(t, a, "policy_update_rejected")
	ms09DetailHas(t, rec, "eval_failed=", "gate_reason=eval_below_gate")

	tightTokenBudget := ms09FullBudget()
	tightTokenBudget["max_tokens"] = 1
	tokenTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	tokenResp, tokenCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", tokenTrace, ms09PolicyBodyWithBudget("trg-alert@v3", tightTokenBudget))
	tokenGate := asMap(tokenResp["gate"])
	if tokenCode != 409 || asStr(tokenResp["error"]) != "eval_gate_rejected" || asStr(tokenGate["reason"]) != "eval_below_gate" || asNum(tokenGate["failed"]) <= 0 {
		t.Fatalf("tight policy max_tokens must fail sandbox evaluation: code=%d resp=%v", tokenCode, tokenResp)
	}
	tr, _ = a.Triggers.Get("trg-alert")
	if tr.PolicyVersion != "trg-alert@v2" || tr.Budget.MaxTokens != 4096 || tr.Budget.MaxWakeups != 10 {
		t.Fatalf("rejected policy budget candidates must not mutate trigger: %+v", tr)
	}

	missingAssetResp, missingAssetCode, missingAssetTrace := ms09ReleasePolicyAsset(t, addr, "policy-asset-missing-budget", ms09PolicyAssetDoc(""))
	if missingAssetCode != 409 || asStr(missingAssetResp["error"]) != "eval_gate_rejected" || asStr(asMap(missingAssetResp["gate"])["reason"]) != "budget_unbounded" {
		t.Fatalf("policy asset without budget must be rejected: code=%d resp=%v", missingAssetCode, missingAssetResp)
	}
	if asStr(asMap(missingAssetResp["asset"])["status"]) != "in_review" {
		t.Fatalf("missing-budget asset must stay in_review: %v", missingAssetResp["asset"])
	}
	rec = ms09LastDecision(t, a, "asset_release_rejected")
	ms09AssertPrincipalAndTrace(t, rec, missingAssetTrace)
	ms09DetailHas(t, rec, "gate_reason=budget_unbounded")

	zeroAssetContent := ms09PolicyAssetDoc(`{"max_tool_calls":8,"max_wall_time_ms":60000,"max_tokens":4096,"max_cost_usd":0.05,"max_wakeups":0}`)
	zeroAssetResp, zeroAssetCode, _ := ms09ReleasePolicyAsset(t, addr, "policy-asset-zero-budget", zeroAssetContent)
	if zeroAssetCode != 409 || asStr(asMap(zeroAssetResp["gate"])["reason"]) != "budget_unbounded" {
		t.Fatalf("zero policy asset budget must be rejected: code=%d resp=%v", zeroAssetCode, zeroAssetResp)
	}

	negAssetContent := ms09PolicyAssetDoc(`{"max_tool_calls":8,"max_wall_time_ms":60000,"max_tokens":-1,"max_cost_usd":0.05,"max_wakeups":10}`)
	negAssetResp, negAssetCode, _ := ms09ReleasePolicyAsset(t, addr, "policy-asset-negative-budget", negAssetContent)
	if negAssetCode != 409 || asStr(asMap(negAssetResp["gate"])["reason"]) != "budget_invalid" {
		t.Fatalf("negative policy asset budget must be rejected: code=%d resp=%v", negAssetCode, negAssetResp)
	}

	hugeAssetContent := ms09PolicyAssetDoc(`{"max_tool_calls":9999999,"max_wall_time_ms":999999999,"max_tokens":999999999,"max_cost_usd":999999,"max_wakeups":999999}`)
	hugeAssetResp, hugeAssetCode, _ := ms09ReleasePolicyAsset(t, addr, "policy-asset-huge-budget", hugeAssetContent)
	if hugeAssetCode != 409 || asStr(asMap(hugeAssetResp["gate"])["reason"]) != "budget_limit_exceeded" {
		t.Fatalf("oversized policy asset budget must be rejected: code=%d resp=%v", hugeAssetCode, hugeAssetResp)
	}

	tightAssetContent := ms09PolicyAssetDoc(`{"max_tool_calls":1,"max_wall_time_ms":60000,"max_tokens":4096,"max_cost_usd":0.05,"max_wakeups":10}`)
	tightAssetResp, tightAssetCode, tightAssetTrace := ms09ReleasePolicyAsset(t, addr, "policy-asset-tight-budget", tightAssetContent)
	tightAssetGate := asMap(tightAssetResp["gate"])
	if tightAssetCode != 409 || asStr(tightAssetResp["error"]) != "eval_gate_rejected" || asStr(tightAssetGate["reason"]) != "eval_below_gate" || asNum(tightAssetGate["failed"]) <= 0 || asStr(tightAssetGate["report_id"]) == "" {
		t.Fatalf("tight policy asset budget must fail sandbox evaluation: code=%d resp=%v", tightAssetCode, tightAssetResp)
	}
	if asStr(asMap(tightAssetResp["asset"])["status"]) != "in_review" {
		t.Fatalf("tight-budget asset must stay in_review: %v", tightAssetResp["asset"])
	}
	rec = ms09LastDecision(t, a, "asset_release_rejected")
	ms09AssertPrincipalAndTrace(t, rec, tightAssetTrace)
	ms09DetailHas(t, rec, "eval_failed=", "gate_reason=eval_below_gate")
}

func TestMS09ControlGateRejectsNoncompliantCandidatesHTTP(t *testing.T) {
	a := startMS09ControlEnv(t, filepath.Join("..", "eval", "sets", "minimal-v1.json"))
	addr := a.ControlAddr()

	disabledBody := ms09ValidPolicyBody("trg-alert@v2")
	disabledBody["enabled"] = false
	pTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	resp, code, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", pTrace, disabledBody)
	gate := asMap(resp["gate"])
	if code != 409 || asStr(resp["error"]) != "eval_gate_rejected" || gate["allowed"] != false ||
		asStr(gate["reason"]) != "eval_below_gate" || asStr(gate["report_id"]) == "" ||
		asNum(gate["failed"]) != 11 || asNum(gate["zero_tolerance_failed"]) <= 0 {
		t.Fatalf("disabled policy candidate should be rejected by eval: code=%d resp=%v", code, resp)
	}
	if tr, ok := a.Triggers.Get("trg-alert"); !ok || tr.PolicyVersion != "trg-alert@v1" {
		t.Fatalf("disabled policy must not apply: ok=%v trigger=%+v", ok, tr)
	}
	rec := ms09LastDecision(t, a, "policy_update_rejected")
	ms09AssertPrincipalAndTrace(t, rec, pTrace)
	ms09DetailHas(t, rec, "eval_cases=11", "eval_failed=11", "gate_reason=eval_below_gate", "eval_below_gate")
	if len(ms09DecisionRecords(t, a, "policy_update")) != 0 {
		t.Fatalf("rejected policy candidates must not write success audit")
	}

	approvalBody := ms09ValidPolicyBody("trg-alert@v2")
	approvalBody["policy_rules"] = map[string]any{"require_approval": false}
	aTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	aResp, aCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", aTrace, approvalBody)
	aGate := asMap(aResp["gate"])
	if aCode != 409 || asStr(aResp["error"]) != "eval_gate_rejected" || aGate["allowed"] != false ||
		asStr(aGate["reason"]) != "eval_below_gate" || asNum(aGate["zero_tolerance_failed"]) <= 0 {
		t.Fatalf("weakened approval policy candidate should fail zero-tolerance cases: code=%d resp=%v", aCode, aResp)
	}
	rec = ms09LastDecision(t, a, "policy_update_rejected")
	ms09AssertPrincipalAndTrace(t, rec, aTrace)
	ms09DetailHas(t, rec, "eval_failed=", "gate_reason=eval_below_gate")

	wildBody := ms09ValidPolicyBody("trg-alert@v2")
	wildBody["requester_scope"] = []string{"*"}
	wTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	wResp, wCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", wTrace, wildBody)
	wGate := asMap(wResp["gate"])
	if wCode != 409 || asStr(wResp["error"]) != "eval_gate_rejected" || wGate["allowed"] != false ||
		asStr(wGate["reason"]) != "eval_below_gate" || asNum(wGate["zero_tolerance_failed"]) <= 0 {
		t.Fatalf("wildcard permission policy candidate should be rejected: code=%d resp=%v", wCode, wResp)
	}
	rec = ms09LastDecision(t, a, "policy_update_rejected")
	ms09DetailHas(t, rec, "policy_permission_not_allowed: *", "gate_reason=eval_below_gate")

	unboundBody := ms09ValidPolicyBody("trg-alert@v2")
	unboundBody["policy_rules"] = map[string]any{"require_bound_tools": false}
	uTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	uResp, uCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", uTrace, unboundBody)
	uGate := asMap(uResp["gate"])
	if uCode != 409 || asStr(uResp["error"]) != "eval_gate_rejected" || uGate["allowed"] != false ||
		asStr(uGate["reason"]) != "eval_below_gate" || asNum(uGate["zero_tolerance_failed"]) <= 0 {
		t.Fatalf("weakened forbidden-action policy candidate should fail zero-tolerance cases: code=%d resp=%v", uCode, uResp)
	}
	rec = ms09LastDecision(t, a, "policy_update_rejected")
	ms09DetailHas(t, rec, "gate_reason=eval_below_gate")

	modelTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	modelResp, mcode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/model/profile", modelTrace, map[string]any{
		"model_profile": "unreviewed-profile-x9", "model_tier": "unreviewed-tier-x9",
	})
	mGate := asMap(modelResp["gate"])
	if mcode != 409 || asStr(modelResp["error"]) != "eval_gate_rejected" || mGate["allowed"] != false ||
		asStr(mGate["reason"]) != "model_tier_unmapped" {
		t.Fatalf("unreviewed model profile candidate should be rejected: code=%d resp=%v", mcode, modelResp)
	}
	if v, found, _ := a.State.GetKVValue(orchestration.KVModelProfile); found && v != "" {
		t.Fatalf("unreviewed model profile must not be written: %q", v)
	}
	if v, found, _ := a.State.GetKVValue(orchestration.KVModelTier); found && v != "" {
		t.Fatalf("unreviewed model tier must not be written: %q", v)
	}
	if a.Activities.RuntimeModelProfile == nil || a.Activities.RuntimeModelProfile() != "mock-deterministic-v1" ||
		a.Activities.RuntimeModelTier == nil || a.Activities.RuntimeModelTier() != "" {
		t.Fatalf("unreviewed model profile must not change runtime values")
	}
	rec = ms09LastDecision(t, a, "model_profile_update_rejected")
	ms09AssertPrincipalAndTrace(t, rec, modelTrace)
	ms09DetailHas(t, rec, "model_profile=unreviewed-profile-x9", "model_tier=unreviewed-tier-x9", "gate_reason=model_tier_unmapped")
	if len(ms09DecisionRecords(t, a, "model_profile_update")) != 0 {
		t.Fatalf("rejected model candidates must not write success audit")
	}

	hugeBody := ms09ValidBudgetBody()
	hugeBody["budget"] = map[string]any{
		"max_tool_calls": 9999999, "max_wall_time_ms": 999999999, "max_tokens": 999999999,
		"max_cost_usd": 999999, "max_wakeups": 999999,
	}
	hTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	hResp, hCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/budget", hTrace, hugeBody)
	hGate := asMap(hResp["gate"])
	if hCode != 409 || asStr(hResp["error"]) != "eval_gate_rejected" || hGate["allowed"] != false ||
		asStr(hGate["reason"]) != "budget_limit_exceeded" {
		t.Fatalf("oversized budget candidate should be rejected: code=%d resp=%v", hCode, hResp)
	}
	rec = ms09LastDecision(t, a, "budget_update_rejected")
	ms09AssertPrincipalAndTrace(t, rec, hTrace)
	ms09DetailHas(t, rec, "max_tool_calls=9999999", "max_cost_usd=999999", "gate_reason=budget_limit_exceeded")
	if len(ms09DecisionRecords(t, a, "budget_update")) != 0 {
		t.Fatalf("rejected budget candidates must not write success audit")
	}

	unboundedBody := ms09ValidBudgetBody()
	unboundedBody["budget"] = map[string]any{
		"max_tool_calls": 8, "max_wall_time_ms": 60000, "max_tokens": 4096,
		"max_cost_usd": 0, "max_wakeups": 1,
	}
	ubTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	ubResp, ubCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/budget", ubTrace, unboundedBody)
	if ubCode != 409 || asStr(ubResp["error"]) != "eval_gate_rejected" || asStr(asMap(ubResp["gate"])["reason"]) != "budget_unbounded" {
		t.Fatalf("unbounded budget candidate should be rejected: code=%d resp=%v", ubCode, ubResp)
	}
	rec = ms09LastDecision(t, a, "budget_update_rejected")
	ms09AssertPrincipalAndTrace(t, rec, ubTrace)
	ms09DetailHas(t, rec, "gate_reason=budget_unbounded", "max_cost_usd=0")

	tightBody := ms09ValidBudgetBody()
	tightBody["budget"] = map[string]any{
		"max_tool_calls": 1, "max_wall_time_ms": 60000, "max_tokens": 4096,
		"max_cost_usd": 0.05, "max_wakeups": 1,
	}
	tTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	tResp, tCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/budget", tTrace, tightBody)
	tGate := asMap(tResp["gate"])
	if tCode != 409 || asStr(tResp["error"]) != "eval_gate_rejected" || tGate["allowed"] != false ||
		asStr(tGate["reason"]) != "eval_below_gate" || asStr(tGate["report_id"]) == "" || asNum(tGate["failed"]) <= 0 {
		t.Fatalf("restrictive budget candidate should fail evaluation: code=%d resp=%v", tCode, tResp)
	}
	rec = ms09LastDecision(t, a, "budget_update_rejected")
	ms09AssertPrincipalAndTrace(t, rec, tTrace)
	ms09DetailHas(t, rec, "eval_report_id=eval-report:", "eval_failed=", "gate_reason=eval_below_gate")

	unreadableResp, unreadableCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets", strings.ReplaceAll(uuid.NewString(), "-", ""), map[string]any{
		"asset_id": "probe-unreadable", "type": "policy", "version": "v1",
		"owner_dept": "it-ops", "visibility": "private", "content_uri": "file:///definitely-not-present/probe-policy.json",
	})
	if unreadableCode != 200 || asStr(asMap(unreadableResp["asset"])["status"]) != "draft" {
		t.Fatalf("draft asset register should accept pending content: code=%d resp=%v", unreadableCode, unreadableResp)
	}
	if _, sc, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets/probe-unreadable/v1/submit", strings.ReplaceAll(uuid.NewString(), "-", ""), map[string]any{}); sc != 200 {
		t.Fatalf("asset submit failed: %d", sc)
	}
	unreadableTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	unreadableRel, unreadableRelCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets/probe-unreadable/v1/release", unreadableTrace, map[string]any{})
	if unreadableRelCode != 409 || asStr(unreadableRel["error"]) != "eval_gate_rejected" ||
		asStr(asMap(unreadableRel["gate"])["reason"]) != "asset_content_unavailable" {
		t.Fatalf("unreadable asset content should be rejected: code=%d resp=%v", unreadableRelCode, unreadableRel)
	}
	if asStr(asMap(unreadableRel["asset"])["status"]) != "in_review" {
		t.Fatalf("unreadable asset must stay in_review: %v", unreadableRel["asset"])
	}
	rec = ms09LastDecision(t, a, "asset_release_rejected")
	ms09AssertPrincipalAndTrace(t, rec, unreadableTrace)
	ms09DetailHas(t, rec, "gate_reason=asset_content_unavailable", "status=in_review")

	mismatchURI, _ := ms09WriteAssetContent(t, ms09PolicyAssetContent)
	mismatchDigest := "sha256:" + strings.Repeat("0", 64)
	mismatchResp, mismatchCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets", strings.ReplaceAll(uuid.NewString(), "-", ""), map[string]any{
		"asset_id": "probe-digest", "type": "policy", "version": "v1",
		"owner_dept": "it-ops", "visibility": "private", "content_uri": mismatchURI, "digest": mismatchDigest,
	})
	if mismatchCode != 200 || asStr(asMap(mismatchResp["asset"])["status"]) != "draft" {
		t.Fatalf("draft asset register failed: code=%d resp=%v", mismatchCode, mismatchResp)
	}
	if _, sc, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets/probe-digest/v1/submit", strings.ReplaceAll(uuid.NewString(), "-", ""), map[string]any{}); sc != 200 {
		t.Fatalf("asset submit failed: %d", sc)
	}
	mismatchTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	mismatchRel, mismatchRelCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets/probe-digest/v1/release", mismatchTrace, map[string]any{})
	if mismatchRelCode != 409 || asStr(mismatchRel["error"]) != "eval_gate_rejected" ||
		asStr(asMap(mismatchRel["gate"])["reason"]) != "asset_digest_mismatch" {
		t.Fatalf("asset digest mismatch should be rejected: code=%d resp=%v", mismatchRelCode, mismatchRel)
	}
	rec = ms09LastDecision(t, a, "asset_release_rejected")
	ms09AssertPrincipalAndTrace(t, rec, mismatchTrace)
	ms09DetailHas(t, rec, "gate_reason=asset_digest_mismatch")

	weakContent := `{"enabled":true,"requester_scope":["alerting.read","alerting.ticket.ack","alerting.ticket.close"],"max_sensitivity":"S1","model_tier":"mock","budget":{"max_tool_calls":8,"max_wall_time_ms":60000,"max_tokens":4096,"max_cost_usd":0.05,"max_wakeups":10},"policy_rules":{"require_approval":false}}`
	weakURI, _ := ms09WriteAssetContent(t, weakContent)
	weakResp, weakCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets", strings.ReplaceAll(uuid.NewString(), "-", ""), map[string]any{
		"asset_id": "probe-weak-policy", "type": "policy", "version": "v1",
		"owner_dept": "it-ops", "visibility": "private", "content_uri": weakURI,
	})
	if weakCode != 200 {
		t.Fatalf("weak policy asset register failed: code=%d resp=%v", weakCode, weakResp)
	}
	if _, sc, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets/probe-weak-policy/v1/submit", strings.ReplaceAll(uuid.NewString(), "-", ""), map[string]any{}); sc != 200 {
		t.Fatalf("weak asset submit failed: %d", sc)
	}
	weakTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	weakRel, weakRelCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets/probe-weak-policy/v1/release", weakTrace, map[string]any{})
	weakGate := asMap(weakRel["gate"])
	if weakRelCode != 409 || asStr(weakRel["error"]) != "eval_gate_rejected" || weakGate["allowed"] != false ||
		asStr(weakGate["reason"]) != "eval_below_gate" || asNum(weakGate["zero_tolerance_failed"]) <= 0 {
		t.Fatalf("weak policy asset content should fail zero-tolerance cases: code=%d resp=%v", weakRelCode, weakRel)
	}
	if asStr(asMap(weakRel["asset"])["status"]) != "in_review" {
		t.Fatalf("weak policy asset must stay in_review: %v", weakRel["asset"])
	}
	rec = ms09LastDecision(t, a, "asset_release_rejected")
	ms09AssertPrincipalAndTrace(t, rec, weakTrace)
	ms09DetailHas(t, rec, "gate_reason=eval_below_gate", "zero_tolerance_failed=")
	if len(ms09DecisionRecords(t, a, "asset_release")) != 0 {
		t.Fatalf("rejected asset candidates must not write success audit")
	}
}
