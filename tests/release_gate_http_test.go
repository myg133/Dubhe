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

func TestMS09ControlGatePolicyBudgetModelProfileHTTP(t *testing.T) {
	a := startMS09ControlEnvWith(t, filepath.Join("..", "eval", "sets", "minimal-v1.json"), func(cfg *config.Config) {
		cfg.Eval.ModelTiers = map[string]string{"mock": "mock-deterministic-v1", "tier-runtime": "mock-runtime-v2"}
		cfg.Triggers[0].Budget = config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxTokens: 4096, MaxCostUsd: 0.05, MaxWakeups: 10}
	})
	addr := a.ControlAddr()

	policyTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	resp, code, hdr := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", policyTrace, ms09ValidPolicyBody("trg-alert@v2"))
	if code != 200 || resp["ok"] != true {
		t.Fatalf("policy update failed: code=%d resp=%v", code, resp)
	}
	if hdr.Get("X-Trace-Id") != policyTrace || !strings.HasPrefix(hdr.Get("traceparent"), "00-"+policyTrace+"-") {
		t.Fatalf("control response trace headers unexpected: X-Trace-Id=%q traceparent=%q", hdr.Get("X-Trace-Id"), hdr.Get("traceparent"))
	}
	gate := asMap(resp["eval"])
	reportID := asStr(gate["report_id"])
	if gate["allowed"] != true || asStr(gate["reason"]) != "eval_passed" || reportID == "" ||
		asNum(gate["cases"]) != 11 || asNum(gate["passed"]) != 11 || asNum(gate["failed"]) != 0 ||
		asNum(gate["pass_rate"]) != 1 || asNum(gate["zero_tolerance_failed"]) != 0 {
		t.Fatalf("policy update eval summary unexpected: %v", gate)
	}
	tr, ok := a.Triggers.Get("trg-alert")
	if !ok || tr.PolicyVersion != "trg-alert@v2" {
		t.Fatalf("trigger policy not applied: ok=%v trigger=%+v", ok, tr)
	}
	if tr.Budget.MaxToolCalls != 5 || tr.Budget.MaxWallTimeMs != 60000 || tr.Budget.MaxTokens != 4096 || tr.Budget.MaxCostUsd != 0.05 || tr.Budget.MaxWakeups != 10 {
		t.Fatalf("omitted budget must inherit existing trigger budget dimensions, got %+v", tr.Budget)
	}
	rec := ms09FindOneDecision(t, a, "policy_update")
	ms09AssertPrincipalAndTrace(t, rec, policyTrace)
	ms09DetailHas(t, rec, "eval_report_id="+reportID, "eval_cases=11", "eval_passed=11", "eval_failed=0", "eval_pass_rate=1.0000", "gate_reason=eval_passed")

	budgetTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	budgetResp, bcode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/budget", budgetTrace, ms09ValidBudgetBody())
	if bcode != 200 || budgetResp["ok"] != true {
		t.Fatalf("budget update failed: code=%d resp=%v", bcode, budgetResp)
	}
	bgate := asMap(budgetResp["eval"])
	breportID := asStr(bgate["report_id"])
	if bgate["allowed"] != true || asStr(bgate["reason"]) != "eval_passed" || breportID == "" || asNum(bgate["cases"]) != 11 || asNum(bgate["pass_rate"]) != 1 {
		t.Fatalf("budget update eval summary unexpected: %v", bgate)
	}
	rec = ms09FindOneDecision(t, a, "budget_update")
	ms09AssertPrincipalAndTrace(t, rec, budgetTrace)
	ms09DetailHas(t, rec, "eval_report_id="+breportID, "eval_cases=11", "eval_passed=11", "eval_pass_rate=1.0000", "gate_reason=eval_passed")

	getResp, getCode, _ := ms09ControlReq(t, addr, http.MethodGet, "/api/admin/model/profile", "", nil)
	if getCode != 200 || asStr(getResp["model_profile"]) != "mock-deterministic-v1" ||
		asStr(getResp["model_tier"]) != "" || getResp["profile_overridden"] != false || getResp["tier_overridden"] != false {
		t.Fatalf("initial model profile unexpected: code=%d resp=%v", getCode, getResp)
	}
	modelTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	modelResp, modelCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/model/profile", modelTrace, map[string]any{
		"model_profile": "mock-runtime-v2", "model_tier": "tier-runtime",
	})
	if modelCode != 200 || modelResp["ok"] != true || asStr(modelResp["model_profile"]) != "mock-runtime-v2" ||
		asStr(modelResp["model_tier"]) != "tier-runtime" || modelResp["profile_overridden"] != true || modelResp["tier_overridden"] != true {
		t.Fatalf("model profile update failed: code=%d resp=%v", modelCode, modelResp)
	}
	mgate := asMap(modelResp["eval"])
	mreportID := asStr(mgate["report_id"])
	if mgate["allowed"] != true || asStr(mgate["reason"]) != "eval_passed" || mreportID == "" || asNum(mgate["cases"]) != 11 || asNum(mgate["pass_rate"]) != 1 {
		t.Fatalf("model profile eval summary unexpected: %v", mgate)
	}
	if v, found, err := a.State.GetKVValue(orchestration.KVModelProfile); err != nil || !found || v != "mock-runtime-v2" {
		t.Fatalf("runtime model profile kv not applied: v=%q found=%v err=%v", v, found, err)
	}
	if v, found, err := a.State.GetKVValue(orchestration.KVModelTier); err != nil || !found || v != "tier-runtime" {
		t.Fatalf("runtime model tier kv not applied: v=%q found=%v err=%v", v, found, err)
	}
	if a.Activities.RuntimeModelProfile == nil || a.Activities.RuntimeModelProfile() != "mock-runtime-v2" ||
		a.Activities.RuntimeModelTier == nil || a.Activities.RuntimeModelTier() != "tier-runtime" {
		t.Fatalf("runtime model callbacks did not expose updated values")
	}
	rec = ms09FindOneDecision(t, a, "model_profile_update")
	ms09AssertPrincipalAndTrace(t, rec, modelTrace)
	if rec.ModelProfile != "mock-runtime-v2" {
		t.Fatalf("model_profile_update audit model_profile=%q", rec.ModelProfile)
	}
	ms09DetailHas(t, rec, "model_tier=tier-runtime", "eval_report_id="+mreportID, "eval_cases=11", "eval_pass_rate=1.0000", "gate_reason=eval_passed")

	regTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	assetURI, _ := ms09WriteAssetContent(t, ms09PolicyAssetContent)
	regResp, regCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets", regTrace, map[string]any{
		"asset_id": "trg-alert-asset", "type": "policy", "version": "v2",
		"owner_dept": "it-ops", "visibility": "private", "content_uri": assetURI,
	})
	if regCode != 200 || regResp["ok"] != true {
		t.Fatalf("asset register failed: code=%d resp=%v", regCode, regResp)
	}
	asset := asMap(regResp["asset"])
	if asStr(asset["status"]) != "draft" || !strings.HasPrefix(asStr(asset["digest"]), "sha256:") {
		t.Fatalf("registered asset unexpected: %v", asset)
	}
	rec = ms09FindOneDecision(t, a, "asset_register")
	ms09AssertPrincipalAndTrace(t, rec, regTrace)
	if len(rec.AssetRefs) != 1 || rec.AssetRefs[0] != "trg-alert-asset@v2" {
		t.Fatalf("asset_register audit asset_refs unexpected: %+v", rec.AssetRefs)
	}

	submitTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	submitResp, submitCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets/trg-alert-asset/v2/submit", submitTrace, map[string]any{})
	if submitCode != 200 || asStr(asMap(submitResp["asset"])["status"]) != "in_review" {
		t.Fatalf("asset submit failed: code=%d resp=%v", submitCode, submitResp)
	}
	rec = ms09FindOneDecision(t, a, "asset_submit")
	ms09AssertPrincipalAndTrace(t, rec, submitTrace)

	releaseTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	releaseResp, releaseCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets/trg-alert-asset/v2/release", releaseTrace, map[string]any{})
	if releaseCode != 200 || releaseResp["ok"] != true {
		t.Fatalf("asset release failed: code=%d resp=%v", releaseCode, releaseResp)
	}
	approved := asMap(releaseResp["asset"])
	if asStr(approved["status"]) != "approved" || asStr(approved["gate_decision"]) != "eval_passed" ||
		asStr(approved["gate_report_id"]) == "" || asNum(approved["approved_at_ms"]) <= 0 {
		t.Fatalf("approved asset unexpected: %v", approved)
	}
	agate := asMap(releaseResp["eval"])
	areportID := asStr(agate["report_id"])
	if agate["allowed"] != true || asStr(agate["reason"]) != "eval_passed" || areportID == "" || asNum(agate["cases"]) != 11 || asNum(agate["pass_rate"]) != 1 {
		t.Fatalf("asset release eval summary unexpected: %v", agate)
	}
	rec = ms09FindOneDecision(t, a, "asset_release")
	ms09AssertPrincipalAndTrace(t, rec, releaseTrace)
	if len(rec.AssetRefs) != 1 || rec.AssetRefs[0] != "trg-alert-asset@v2" {
		t.Fatalf("asset_release audit asset_refs unexpected: %+v", rec.AssetRefs)
	}
	ms09DetailHas(t, rec, "status=approved", "eval_report_id="+areportID, "eval_cases=11", "eval_passed=11", "eval_pass_rate=1.0000", "gate_reason=eval_passed")

	badRegResp, badRegCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets", strings.ReplaceAll(uuid.NewString(), "-", ""), map[string]any{
		"asset_id": "asset-in-review", "type": "policy", "version": "v1", "status": "in_review", "content_uri": "file://x",
	})
	if badRegCode != 400 || asStr(badRegResp["error"]) != "bad_request" {
		t.Fatalf("asset register in_review should fail: code=%d resp=%v", badRegCode, badRegResp)
	}
	missingResp, missingCode, _ := ms09ControlReq(t, addr, http.MethodGet, "/api/admin/assets/asset-in-review/v1", "", nil)
	if missingCode != 404 || asStr(missingResp["error"]) != "not_found" {
		t.Fatalf("rejected in_review asset must not exist: code=%d resp=%v", missingCode, missingResp)
	}
	listResp, listCode, _ := ms09ControlReq(t, addr, http.MethodGet, "/api/admin/assets", "", nil)
	if listCode != 200 || len(asList(listResp["assets"])) != 1 {
		t.Fatalf("asset list unexpected: code=%d resp=%v", listCode, listResp)
	}
	gotResp, gotCode, _ := ms09ControlReq(t, addr, http.MethodGet, "/api/admin/assets/trg-alert-asset/v2", "", nil)
	if gotCode != 200 || asStr(asMap(gotResp["asset"])["status"]) != "approved" {
		t.Fatalf("asset get unexpected: code=%d resp=%v", gotCode, gotResp)
	}
}

func TestMS09ControlGateFailClosedMissingSet(t *testing.T) {
	a := startMS09ControlEnv(t, filepath.Join(t.TempDir(), "missing-eval-set.json"))
	addr := a.ControlAddr()

	policyTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	resp, code, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/trigger", policyTrace, ms09ValidPolicyBody("trg-alert@v2"))
	if code != 409 || asStr(resp["error"]) != "eval_gate_rejected" {
		t.Fatalf("policy update should fail closed: code=%d resp=%v", code, resp)
	}
	gate := asMap(resp["gate"])
	if gate["allowed"] != false || asStr(gate["reason"]) != "eval_set_unavailable" || len(asList(resp["violations"])) == 0 {
		t.Fatalf("missing set gate summary unexpected: resp=%v", resp)
	}
	tr, ok := a.Triggers.Get("trg-alert")
	if !ok || tr.PolicyVersion != "trg-alert@v1" {
		t.Fatalf("missing set policy update must not apply: ok=%v trigger=%+v", ok, tr)
	}
	rec := ms09FindOneDecision(t, a, "policy_update_rejected")
	ms09AssertPrincipalAndTrace(t, rec, policyTrace)
	ms09DetailHas(t, rec, "eval_report_id=", "gate_reason=eval_set_unavailable", "eval_set=@")
	if len(ms09DecisionRecords(t, a, "policy_update")) != 0 {
		t.Fatalf("missing set must not write policy_update success audit")
	}

	budgetTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	budgetResp, bcode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/policies/budget", budgetTrace, ms09ValidBudgetBody())
	if bcode != 409 || asStr(budgetResp["error"]) != "eval_gate_rejected" || asStr(asMap(budgetResp["gate"])["reason"]) != "eval_set_unavailable" {
		t.Fatalf("budget update should fail closed: code=%d resp=%v", bcode, budgetResp)
	}
	rec = ms09FindOneDecision(t, a, "budget_update_rejected")
	ms09AssertPrincipalAndTrace(t, rec, budgetTrace)
	ms09DetailHas(t, rec, "eval_report_id=", "gate_reason=eval_set_unavailable", "eval_set=@")
	if len(ms09DecisionRecords(t, a, "budget_update")) != 0 {
		t.Fatalf("missing set must not write budget_update success audit")
	}

	modelTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	modelResp, mcode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/model/profile", modelTrace, map[string]any{
		"model_profile": "mock-runtime-v2", "model_tier": "tier-runtime",
	})
	if mcode != 409 || asStr(modelResp["error"]) != "eval_gate_rejected" || asStr(asMap(modelResp["gate"])["reason"]) != "eval_set_unavailable" {
		t.Fatalf("model profile update should fail closed: code=%d resp=%v", mcode, modelResp)
	}
	if v, found, _ := a.State.GetKVValue(orchestration.KVModelProfile); found && v != "" {
		t.Fatalf("missing set model profile must not be written: %q", v)
	}
	rec = ms09FindOneDecision(t, a, "model_profile_update_rejected")
	ms09AssertPrincipalAndTrace(t, rec, modelTrace)
	ms09DetailHas(t, rec, "gate_reason=eval_set_unavailable")

	regTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	assetURI, _ := ms09WriteAssetContent(t, ms09PolicyAssetContent)
	regResp, regCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets", regTrace, map[string]any{
		"asset_id": "trg-alert-missing-set", "type": "policy", "version": "v2",
		"owner_dept": "it-ops", "visibility": "private", "content_uri": assetURI,
	})
	if regCode != 200 || asStr(asMap(regResp["asset"])["status"]) != "draft" {
		t.Fatalf("asset register failed: code=%d resp=%v", regCode, regResp)
	}
	submitResp, submitCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets/trg-alert-missing-set/v2/submit", strings.ReplaceAll(uuid.NewString(), "-", ""), map[string]any{})
	if submitCode != 200 || asStr(asMap(submitResp["asset"])["status"]) != "in_review" {
		t.Fatalf("asset submit failed: code=%d resp=%v", submitCode, submitResp)
	}
	releaseTrace := strings.ReplaceAll(uuid.NewString(), "-", "")
	releaseResp, releaseCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets/trg-alert-missing-set/v2/release", releaseTrace, map[string]any{})
	if releaseCode != 409 || asStr(releaseResp["error"]) != "eval_gate_rejected" || asStr(asMap(releaseResp["gate"])["reason"]) != "eval_set_unavailable" {
		t.Fatalf("asset release should fail closed: code=%d resp=%v", releaseCode, releaseResp)
	}
	if asStr(asMap(releaseResp["asset"])["status"]) != "in_review" {
		t.Fatalf("asset must remain in_review when eval set unavailable: %v", releaseResp["asset"])
	}
	rec = ms09FindOneDecision(t, a, "asset_release_rejected")
	ms09AssertPrincipalAndTrace(t, rec, releaseTrace)
	ms09DetailHas(t, rec, "gate_reason=eval_set_unavailable")
}
