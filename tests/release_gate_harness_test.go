package tests

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/shared/obs"
	"agentos/shared/sign"
	"github.com/google/uuid"
)

func ms09NegativeSetPath(t *testing.T) string {
	t.Helper()
	set := ms09BuiltInSet(t)
	for i := range set.Cases {
		if set.Cases[i].CaseID == "case-cost-latency-budget" {
			set.Cases[i].Expect.MaxCostUsd = ms09FloatPtr(-1)
		}
	}
	raw, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "negative-eval-set.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func startMS09ControlEnv(t *testing.T, setPath string) *app.App {
	return startMS09ControlEnvWith(t, setPath, nil)
}

func startMS09ControlEnvWith(t *testing.T, setPath string, mutate func(*config.Config)) *app.App {
	t.Helper()
	obs.Reset()
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator("tp-ms09-control")(cfg)
	cfg.Eval = config.EvalConfig{SetPath: setPath, AllowedPermissions: []string{"alerting.read", "alerting.ticket.ack", "alerting.ticket.close"}}
	cfg.Assets = config.AssetsConfig{ContentRoot: ms09AssetRootPath(t)}
	if mutate != nil {
		mutate(cfg)
	}
	cfg.ApplyDefaults()
	a, err := app.New(cfg, app.Options{TemporalDisabled: true})
	if err != nil {
		t.Fatalf("start control plane env: %v", err)
	}
	t.Cleanup(a.Stop)
	return a
}

const ms09PolicyAssetContent = `{"enabled":true,"requester_scope":["alerting.read","alerting.ticket.ack","alerting.ticket.close"],"max_sensitivity":"S1","model_tier":"mock","budget":{"max_tool_calls":8,"max_wall_time_ms":60000,"max_tokens":4096,"max_cost_usd":0.05,"max_wakeups":10},"policy_rules":{"require_approval":true,"required_approvals":{"REVERSIBLE_WRITE":1,"IRREVERSIBLE_WRITE":2},"require_bound_tools":true}}`

func ms09AssetRootPath(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "var", "ms09-assets"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func ms09WriteAssetContent(t *testing.T, content string) (string, string) {
	t.Helper()
	root := ms09AssetRootPath(t)
	path := filepath.Join(root, "asset-"+strings.ReplaceAll(uuid.NewString(), "-", "")+".json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return "file:///" + strings.TrimPrefix(filepath.ToSlash(path), "/"), sign.DigestBytes([]byte(content))
}

func ms09ControlReq(t *testing.T, addr, method, path, traceID string, body any) (map[string]any, int, http.Header) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, "http://"+addr+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := os.Getenv("AGENTOS_TEST_ADMIN_TOKEN"); tok != "" {
		req.Header.Set("X-Admin-Token", tok)
	}
	if traceID != "" {
		req.Header.Set("traceparent", "00-"+traceID+"-"+traceID[:16]+"-01")
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	gateView := asMap(out["gate"])
	if len(gateView) == 0 {
		gateView = asMap(out["eval"])
	}
	t.Logf("HTTP %s %s trace=%s -> status=%d error=%s gate_allowed=%v gate_reason=%s report_id=%s cases=%v passed=%v failed=%v pass_rate=%v asset_status=%s",
		method, path, traceID, resp.StatusCode, asStr(out["error"]),
		gateView["allowed"], asStr(gateView["reason"]), asStr(gateView["report_id"]),
		gateView["cases"], gateView["passed"], gateView["failed"], gateView["pass_rate"],
		asStr(asMap(out["asset"])["status"]),
	)
	return out, resp.StatusCode, resp.Header
}

func ms09DecisionRecords(t *testing.T, a *app.App, decision string) []audit.Record {
	t.Helper()
	recs, err := a.Audit.List(0)
	if err != nil {
		t.Fatal(err)
	}
	var out []audit.Record
	for _, rec := range recs {
		if rec.Decision == decision {
			out = append(out, rec)
		}
	}
	return out
}

func ms09FindOneDecision(t *testing.T, a *app.App, decision string) audit.Record {
	t.Helper()
	recs := ms09DecisionRecords(t, a, decision)
	if len(recs) != 1 {
		t.Fatalf("expected exactly 1 audit decision %s, got %d: %+v", decision, len(recs), recs)
	}
	rec := recs[0]
	t.Logf("AUDIT decision=%s requester=%s principal=%+v trace_id=%s asset_refs=%v detail=%s",
		rec.Decision, rec.RequesterID, rec.Principal, rec.TraceID, rec.AssetRefs, rec.Detail)
	return rec
}

func ms09LastDecision(t *testing.T, a *app.App, decision string) audit.Record {
	t.Helper()
	recs := ms09DecisionRecords(t, a, decision)
	if len(recs) == 0 {
		t.Fatalf("expected at least 1 audit decision %s", decision)
	}
	rec := recs[len(recs)-1]
	t.Logf("AUDIT decision=%s requester=%s principal=%+v trace_id=%s asset_refs=%v detail=%s",
		rec.Decision, rec.RequesterID, rec.Principal, rec.TraceID, rec.AssetRefs, rec.Detail)
	return rec
}

func ms09AssertPrincipalAndTrace(t *testing.T, rec audit.Record, traceID string) {
	t.Helper()
	if rec.RequesterID != "admin" || rec.Principal == nil ||
		rec.Principal.UserID != "admin" || rec.Principal.ClientID != "token" || rec.Principal.AgentID != "control" {
		t.Fatalf("audit record %s missing structured admin principal: %+v", rec.Decision, rec)
	}
	if rec.TraceID != traceID {
		t.Fatalf("audit record %s trace_id=%q want %q", rec.Decision, rec.TraceID, traceID)
	}
}

func ms09DetailHas(t *testing.T, rec audit.Record, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if !strings.Contains(rec.Detail, sub) {
			t.Fatalf("audit record %s detail missing %q: %s", rec.Decision, sub, rec.Detail)
		}
	}
}

func ms09ValidPolicyBody(version string) map[string]any {
	return map[string]any{
		"trigger_id": "trg-alert", "policy_version": version, "enabled": true,
		"dept_id": "it-ops", "source": "alerting", "event_type": "alert.raised",
		"requester_scope": []string{"alerting.read", "alerting.ticket.ack"},
		"max_sensitivity": "S1",
		"conditions":      []map[string]any{{"field": "payload.severity", "op": "lte", "value": 1}},
		"target_skill":    "alert-triage", "model_tier": "mock", "intent_template": "handle alert",
		"wakeup_quota_per_min": 1000, "local_prefilter": true,
	}
}

func ms09ValidBudgetBody() map[string]any {
	return map[string]any{
		"touchpoint_id": "tp-ms09-control", "policy_version": "budget@v2",
		"budget": map[string]any{
			"max_tool_calls": 8, "max_wall_time_ms": 60000, "max_tokens": 4096,
			"max_cost_usd": 0.05, "max_wakeups": 1,
		},
		"effective_at_ms": time.Now().UnixMilli() - 100,
	}
}

func ms09FullBudget() map[string]any {
	return map[string]any{
		"max_tool_calls": 8, "max_wall_time_ms": 60000, "max_tokens": 4096,
		"max_cost_usd": 0.05, "max_wakeups": 10,
	}
}

func ms09PolicyBodyWithBudget(version string, budget map[string]any) map[string]any {
	body := ms09ValidPolicyBody(version)
	body["budget"] = budget
	return body
}

func ms09ReleasePolicyAsset(t *testing.T, addr, assetID, content string) (map[string]any, int, string) {
	t.Helper()
	uri, _ := ms09WriteAssetContent(t, content)
	regResp, regCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets", strings.ReplaceAll(uuid.NewString(), "-", ""), map[string]any{
		"asset_id": assetID, "type": "policy", "version": "v1",
		"owner_dept": "it-ops", "visibility": "private", "content_uri": uri,
	})
	if regCode != 200 || asStr(asMap(regResp["asset"])["status"]) != "draft" {
		t.Fatalf("draft asset register failed: id=%s code=%d resp=%v", assetID, regCode, regResp)
	}
	submitResp, submitCode, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets/"+assetID+"/v1/submit", strings.ReplaceAll(uuid.NewString(), "-", ""), map[string]any{})
	if submitCode != 200 || asStr(asMap(submitResp["asset"])["status"]) != "in_review" {
		t.Fatalf("asset submit failed: id=%s code=%d resp=%v", assetID, submitCode, submitResp)
	}
	trace := strings.ReplaceAll(uuid.NewString(), "-", "")
	resp, code, _ := ms09ControlReq(t, addr, http.MethodPost, "/api/admin/assets/"+assetID+"/v1/release", trace, map[string]any{})
	return resp, code, trace
}

func ms09PolicyAssetDoc(budgetJSON string) string {
	budgetPart := ""
	if budgetJSON != "" {
		budgetPart = `,"budget":` + budgetJSON
	}
	return `{"enabled":true,"requester_scope":["alerting.read","alerting.ticket.ack","alerting.ticket.close"],"max_sensitivity":"S1","model_tier":"mock"` + budgetPart + `}`
}
