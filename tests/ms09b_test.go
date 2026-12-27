package tests

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/config"
	"agentos/core/eval"
	"agentos/core/inference"
	"agentos/core/orchestration"
	"agentos/core/store"
	"agentos/shared/sign"
	"agentos/touchpoint"
)

func ms09bDecisionResponse(summary string, steps []map[string]any, promptTokens, completionTokens, totalTokens int64, model string) string {
	contentRaw, _ := json.Marshal(map[string]any{"summary": summary, "steps": steps})
	body, _ := json.Marshal(map[string]any{
		"id":      "gateway-body-id",
		"object":  "chat.completion",
		"model":   model,
		"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": string(contentRaw)}, "finish_reason": "stop"}},
		"usage": map[string]any{
			"prompt_tokens": promptTokens, "completion_tokens": completionTokens, "total_tokens": totalTokens,
			"completion_tokens_details": map[string]any{"reasoning_tokens": int64(0)},
		},
	})
	return string(body)
}

func ms09bSteps(tools ...string) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		out = append(out, map[string]any{"tool_name": tool, "params": map[string]any{"ticket_id": "T-1"}, "reason": "r", "expected_impact": "i"})
	}
	return out
}

func TestMS09BAnspireAdapterRequestsAndAccounting(t *testing.T) {
	var mu sync.Mutex
	var hits int
	var lastPath string
	var lastAuth string
	var lastHeaders http.Header
	var lastBody map[string]any
	var lastRaw string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		mu.Lock()
		hits++
		lastPath = r.URL.Path
		lastAuth = r.Header.Get("Authorization")
		lastHeaders = r.Header.Clone()
		lastRaw = string(raw)
		lastBody = map[string]any{}
		_ = json.Unmarshal(raw, &lastBody)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "req-anspire-123")
		_, _ = w.Write([]byte(ms09bDecisionResponse("ok", ms09bSteps("alerting.get_ticket"), 200, 100, 300, "model-a-2026")))
	}))
	defer srv.Close()
	t.Setenv("MS09B_BASE", srv.URL+"/v6")
	t.Setenv("MS09B_KEY", "fake-provider-key-not-real")
	t.Setenv("MS09B_MODEL", "model-default")
	cfg := config.AnspireConf{
		BaseURLEnv: "MS09B_BASE", APIKeyEnv: "MS09B_KEY", ModelEnv: "MS09B_MODEL",
		TimeoutMs: 2000, MaxSensitivity: "S1", MaxRetryAfterMs: 2000,
		TierMap: map[string]string{"tier-a": "model-a"},
		Pricing: map[string]config.ModelPriceConf{
			"model-a": {InputPer1KUsd: 1.0, OutputPer1KUsd: 2.0},
			"default": {InputPer1KUsd: 0.5, OutputPer1KUsd: 0.5},
		},
	}
	provider := inference.NewWithRetry(inference.NewAnspire(cfg), inference.RetryOptions{MaxAttempts: 2, Backoff: 0, Timeout: 3 * time.Second, MaxRetryAfter: 2 * time.Second})
	req := &inference.Request{
		TaskID: "task-1", RunID: "run-1", IntentID: "task:task-1", TriggerID: "trg-1",
		DeptID: "it-ops", Requester: "alice", IntentSummary: "triage", TraceID: "09b00000000000000000000000000002",
		ModelTier: "tier-a", ModelProfile: "anspire:model-a", MaxSensitivity: "S1",
		Budget: config.BudgetConfig{MaxToolCalls: 3, MaxTokens: 512, MaxCostUsd: 0.01},
		Event:  map[string]any{"payload": map[string]any{"ticket_id": "T-1"}},
		Skill:  &inference.SkillContext{SkillID: "s1", Version: "1.0.0", Content: "skill-md-content-marker", ProcedureJSON: "procedure-json-secret-marker", BoundTools: []string{"alerting.get_ticket"}},
		Tools:  []inference.ToolContext{{Name: "alerting.get_ticket", Description: "read ticket"}},
	}
	dec, err := provider.Decide(context.Background(), req)
	if err != nil {
		t.Fatalf("anspire decide failed: %v", err)
	}
	if dec.ModelProfile != "anspire:model-a" || dec.TokenUsage != 300 || dec.ProviderRequestID != "req-anspire-123" {
		t.Fatalf("decision unexpected: %+v", dec)
	}
	if dec.CostUsd < 0.399 || dec.CostUsd > 0.401 {
		t.Fatalf("cost unexpected: %f", dec.CostUsd)
	}
	if len(dec.Steps) != 1 || dec.Steps[0].ToolName != "alerting.get_ticket" {
		t.Fatalf("steps unexpected: %+v", dec.Steps)
	}
	mu.Lock()
	gotHits, path, auth, headers, body, raw := hits, lastPath, lastAuth, lastHeaders, lastBody, lastRaw
	mu.Unlock()
	if gotHits != 1 {
		t.Fatalf("expected 1 gateway hit, got %d", gotHits)
	}
	if path != "/v6/chat/completions" {
		t.Fatalf("chat path=%s", path)
	}
	if auth != "Bearer fake-provider-key-not-real" {
		t.Fatalf("authorization header unexpected: %q", auth)
	}
	if strings.Contains(raw, "fake-provider-key-not-real") {
		t.Fatalf("provider key leaked into request body")
	}
	if body["model"] != "model-a" || body["temperature"] != float64(0) {
		t.Fatalf("request model/temperature unexpected: %v", body)
	}
	if body["max_tokens"] != float64(512) {
		t.Fatalf("max_tokens passthrough missing: %v", body)
	}
	rf, _ := body["response_format"].(map[string]any)
	if rf == nil || rf["type"] != "json_object" {
		t.Fatalf("response_format unexpected: %v", body["response_format"])
	}
	if !strings.Contains(raw, "skill-md-content-marker") || strings.Contains(raw, "procedure-json-secret-marker") {
		t.Fatalf("SKILL.md driven packet unexpected: content=%v procedure=%v", strings.Contains(raw, "skill-md-content-marker"), strings.Contains(raw, "procedure-json-secret-marker"))
	}
	wantHeaders := map[string]string{
		"X-Agentos-Requester":             "alice",
		"X-Agentos-Dept-Id":               "it-ops",
		"X-Agentos-Task-Id":               "task-1",
		"X-Agentos-Run-Id":                "run-1",
		"X-Agentos-Model-Profile":         "anspire:model-a",
		"X-Agentos-Model-Tier":            "tier-a",
		"X-Agentos-Max-Sensitivity":       "S1",
		"X-Agentos-Budget-Max-Tool-Calls": "3",
		"X-Agentos-Budget-Max-Tokens":     "512",
		"X-Agentos-Trigger-Id":            "trg-1",
	}
	for k, want := range wantHeaders {
		if got := headers.Get(k); got != want {
			t.Fatalf("header %s=%q want %q", k, got, want)
		}
	}
	if !strings.HasPrefix(headers.Get("traceparent"), "00-") || headers.Get("X-Trace-Id") == "" {
		t.Fatalf("trace headers missing: %v", headers)
	}
	mu.Lock()
	hits = 0
	mu.Unlock()
	fallbackReq := *req
	fallbackReq.ModelTier = "unmapped-tier"
	fallbackReq.ModelProfile = ""
	dec2, err := provider.Decide(context.Background(), &fallbackReq)
	if err != nil {
		t.Fatalf("fallback tier decide failed: %v", err)
	}
	if dec2.ModelProfile != "anspire:model-default" || dec2.CostUsd < 0.149 || dec2.CostUsd > 0.151 {
		t.Fatalf("fallback tier profile/cost unexpected: %+v", dec2)
	}
	mu.Lock()
	if lastBody["model"] != "model-default" {
		t.Fatalf("fallback model unexpected: %v", lastBody["model"])
	}
	hits = 0
	mu.Unlock()
	schemaCfg := cfg
	schemaCfg.ResponseFormat = "json_schema"
	schemaCfg.Pricing = map[string]config.ModelPriceConf{}
	schemaProvider := inference.NewWithRetry(inference.NewAnspire(schemaCfg), inference.RetryOptions{MaxAttempts: 1, Timeout: 3 * time.Second})
	if _, err := schemaProvider.Decide(context.Background(), req); err != nil {
		t.Fatalf("json_schema decide failed: %v", err)
	}
	mu.Lock()
	rf2, _ := lastBody["response_format"].(map[string]any)
	schemaBody := lastBody
	mu.Unlock()
	if rf2 == nil || rf2["type"] != "json_schema" {
		t.Fatalf("json_schema response_format unexpected: %v", schemaBody["response_format"])
	}
}

func TestMS09BAnspireRetry429QuotaAndErrors(t *testing.T) {
	var attempts atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.Header().Set("Retry-After", "0.05")
			w.Header().Set("X-Request-ID", "req-rate-1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"code":"GW_RATE_LIMITED","detail":"slow down","request_id":"req-rate-1"}`))
			return
		}
		w.Header().Set("X-Request-ID", "req-rate-2")
		_, _ = w.Write([]byte(ms09bDecisionResponse("ok", ms09bSteps("alerting.get_ticket"), 10, 5, 15, "m")))
	}))
	defer srv.Close()
	t.Setenv("MS09B_BASE", srv.URL+"/v6")
	t.Setenv("MS09B_KEY", "fake-key")
	t.Setenv("MS09B_MODEL", "m")
	baseCfg := config.AnspireConf{BaseURLEnv: "MS09B_BASE", APIKeyEnv: "MS09B_KEY", ModelEnv: "MS09B_MODEL", TimeoutMs: 2000, MaxSensitivity: "S1", MaxRetryAfterMs: 1000}
	req := &inference.Request{TaskID: "t", RunID: "r", Requester: "alice", DeptID: "it-ops", MaxSensitivity: "S1", Skill: &inference.SkillContext{SkillID: "s", Content: "skill"}}
	p := inference.NewWithRetry(inference.NewAnspire(baseCfg), inference.RetryOptions{MaxAttempts: 3, Backoff: 0, Timeout: 3 * time.Second, MaxRetryAfter: time.Second})
	dec, err := p.Decide(context.Background(), req)
	if err != nil || dec == nil || dec.TokenUsage != 15 {
		t.Fatalf("429 retry with Retry-After failed: dec=%+v err=%v", dec, err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts, got %d", attempts.Load())
	}

	var quotaHits atomic.Int64
	quotaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		quotaHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "60")
		w.Header().Set("X-Request-ID", "req-quota-1")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"code":"GW_QUOTA_EXHAUSTED","detail":"monthly quota exhausted","request_id":"req-quota-1"}`))
	}))
	defer quotaSrv.Close()
	t.Setenv("MS09B_BASE", quotaSrv.URL+"/v6")
	qp := inference.NewWithRetry(inference.NewAnspire(baseCfg), inference.RetryOptions{MaxAttempts: 3, Backoff: 0, Timeout: 3 * time.Second, MaxRetryAfter: time.Second})
	_, qerr := qp.Decide(context.Background(), req)
	qpe, ok := inference.AsProviderError(qerr)
	if !ok || qpe.Kind != inference.ErrorRateLimited || qpe.Retryable || !qpe.Quota || qpe.ErrorCode != "GW_QUOTA_EXHAUSTED" || qpe.RetryAfterMs != 60000 || qpe.RequestID != "req-quota-1" || qpe.StatusCode != 429 || qpe.Attempts != 1 {
		t.Fatalf("quota 429 passthrough unexpected: %+v err=%v", qpe, qerr)
	}
	if quotaHits.Load() != 1 {
		t.Fatalf("quota 429 should not retry, hits=%d", quotaHits.Load())
	}

	var capHits atomic.Int64
	capSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"code":"GW_RATE_LIMITED","detail":"slow down","request_id":"req-cap"}`))
	}))
	defer capSrv.Close()
	t.Setenv("MS09B_BASE", capSrv.URL+"/v6")
	cp := inference.NewWithRetry(inference.NewAnspire(baseCfg), inference.RetryOptions{MaxAttempts: 3, Backoff: 0, Timeout: 3 * time.Second, MaxRetryAfter: 100 * time.Millisecond})
	_, cerr := cp.Decide(context.Background(), req)
	cpe, ok := inference.AsProviderError(cerr)
	if !ok || cpe.Kind != inference.ErrorRateLimited || cpe.Retryable || cpe.RetryAfterMs != 5000 || cpe.Attempts != 1 || capHits.Load() != 1 {
		t.Fatalf("retry-after cap unexpected: %+v err=%v hits=%d", cpe, cerr, capHits.Load())
	}

	var badHits atomic.Int64
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "req-bad")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"GW_REQUEST_INVALID","detail":"bad response_format","request_id":"req-bad"}`))
	}))
	defer badSrv.Close()
	t.Setenv("MS09B_BASE", badSrv.URL+"/v6")
	bp := inference.NewWithRetry(inference.NewAnspire(baseCfg), inference.RetryOptions{MaxAttempts: 3, Backoff: 0, Timeout: 3 * time.Second})
	_, berr := bp.Decide(context.Background(), req)
	bpe, ok := inference.AsProviderError(berr)
	if !ok || bpe.Kind != inference.ErrorInvalidRequest || bpe.Retryable || bpe.ErrorCode != "GW_REQUEST_INVALID" || bpe.StatusCode != 400 || bpe.Attempts != 1 || badHits.Load() != 1 {
		t.Fatalf("400 error classification unexpected: %+v err=%v hits=%d", bpe, berr, badHits.Load())
	}

	var invalidHits atomic.Int64
	invalidSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		invalidHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "req-invalid-out")
		_, _ = w.Write([]byte(`{"id":"body-id","model":"m","choices":[{"message":{"content":"not json"}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`))
	}))
	defer invalidSrv.Close()
	t.Setenv("MS09B_BASE", invalidSrv.URL+"/v6")
	ipCfg := baseCfg
	ipCfg.Pricing = map[string]config.ModelPriceConf{"m": {InputPer1KUsd: 0.001, OutputPer1KUsd: 0.002}}
	ip := inference.NewWithRetry(inference.NewAnspire(ipCfg), inference.RetryOptions{MaxAttempts: 2, Backoff: 0, Timeout: 3 * time.Second})
	_, ierr := ip.Decide(context.Background(), req)
	ipe, ok := inference.AsProviderError(ierr)
	if !ok || ipe.Kind != inference.ErrorInvalidOutput || ipe.Attempts != 2 || ipe.TokenUsage != 30 || ipe.CostUsd <= 0 || ipe.RequestID != "req-invalid-out" || invalidHits.Load() != 2 {
		t.Fatalf("invalid output semantics unexpected: %+v err=%v hits=%d", ipe, ierr, invalidHits.Load())
	}
}

func TestMS09BAnspireGuardsSensitivityAndDLP(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(ms09bDecisionResponse("ok", ms09bSteps("svc.read"), 1, 1, 2, "m")))
	}))
	defer srv.Close()
	t.Setenv("MS09B_BASE", srv.URL+"/v6")
	t.Setenv("MS09B_KEY", "fake-key")
	t.Setenv("MS09B_MODEL", "m")
	cfg := config.AnspireConf{BaseURLEnv: "MS09B_BASE", APIKeyEnv: "MS09B_KEY", ModelEnv: "MS09B_MODEL", TimeoutMs: 2000, MaxSensitivity: "S1"}
	p := inference.NewWithRetry(inference.NewAnspire(cfg), inference.RetryOptions{MaxAttempts: 2, Backoff: 0, Timeout: 3 * time.Second})
	baseReq := &inference.Request{TaskID: "t", RunID: "r", Requester: "alice", DeptID: "it-ops", MaxSensitivity: "S1", Skill: &inference.SkillContext{SkillID: "s", Content: "skill"}}
	high := *baseReq
	high.MaxSensitivity = "S2"
	_, herr := p.Decide(context.Background(), &high)
	hpe, ok := inference.AsProviderError(herr)
	if !ok || hpe.Kind != inference.ErrorSensitivityExceeded || hpe.Retryable || hits.Load() != 0 {
		t.Fatalf("sensitivity ceiling unexpected: %+v err=%v hits=%d", hpe, herr, hits.Load())
	}
	missing := *baseReq
	missing.MaxSensitivity = ""
	_, merr := p.Decide(context.Background(), &missing)
	mpe, ok := inference.AsProviderError(merr)
	if !ok || mpe.Kind != inference.ErrorInvalidRequest || mpe.Retryable || hits.Load() != 0 {
		t.Fatalf("missing sensitivity unexpected: %+v err=%v hits=%d", mpe, merr, hits.Load())
	}
	noSkill := *baseReq
	noSkill.Skill = &inference.SkillContext{SkillID: "s"}
	_, serr := p.Decide(context.Background(), &noSkill)
	spe, ok := inference.AsProviderError(serr)
	if !ok || spe.Kind != inference.ErrorInvalidRequest || spe.Retryable || hits.Load() != 0 {
		t.Fatalf("missing SKILL.md unexpected: %+v err=%v hits=%d", spe, serr, hits.Load())
	}
	dlp := *baseReq
	dlp.Skill = &inference.SkillContext{SkillID: "s", Content: "use key sk-testfixture00000 to access"}
	_, derr := p.Decide(context.Background(), &dlp)
	dpe, ok := inference.AsProviderError(derr)
	if !ok || dpe.Kind != inference.ErrorDLPBlocked || dpe.Retryable || hits.Load() != 0 {
		t.Fatalf("dlp guard unexpected: %+v err=%v hits=%d", dpe, derr, hits.Load())
	}
}

func TestMS09BConfigValidationProductionGatewayBoundary(t *testing.T) {
	build := func() *config.Config {
		cfg := &config.Config{
			GRPCListen: "127.0.0.1:0", ControlListen: "127.0.0.1:0", DataDir: t.TempDir(),
			Temporal:      config.TemporalConfig{Address: "127.0.0.1:1"},
			Credit:        config.CreditConfig{Window: 12, LowWatermark: 3, HighWatermark: 6, RetryAfterMs: 20},
			AdminTokenEnv: "AGENTOS_TEST_ADMIN_TOKEN",
			Security:      config.SecurityConfig{Transport: config.TransportSecurity{Mode: "dev_plaintext"}},
		}
		cfg.ApplyDefaults()
		return cfg
	}
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", "")
	t.Setenv("AGENTOS_ANSPIRE_API_KEY", "")
	t.Setenv("AGENTOS_ANSPIRE_MODEL", "")
	dev := build()
	if dev.DeploymentMode != "dev" || dev.Inference.Provider != "mock" {
		t.Fatalf("dev defaults unexpected: mode=%s provider=%s", dev.DeploymentMode, dev.Inference.Provider)
	}
	if err := dev.Validate(); err != nil {
		t.Fatalf("dev mock config should validate: %v", err)
	}
	prodMock := build()
	prodMock.DeploymentMode = "production"
	prodMock.Inference.Provider = "mock"
	if err := prodMock.Validate(); err == nil || !strings.Contains(err.Error(), "requires inference.provider=\"anspire\"") {
		t.Fatalf("production mock should be rejected, got %v", err)
	}
	prodBypass := build()
	prodBypass.DeploymentMode = "production"
	prodBypass.Inference.Provider = "openai-compatible"
	if err := prodBypass.Validate(); err == nil || !strings.Contains(err.Error(), "bypasses the anspire gateway") || !strings.Contains(err.Error(), "anspire_configured=false") {
		t.Fatalf("production openai-compatible without anspire should be rejected, got %v", err)
	}
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", "https://open-gateway.anspire.cn/v6")
	t.Setenv("AGENTOS_ANSPIRE_API_KEY", "placeholder-not-a-secret")
	t.Setenv("AGENTOS_ANSPIRE_MODEL", "m")
	prodBypass2 := build()
	prodBypass2.DeploymentMode = "production"
	prodBypass2.Inference.Provider = "openai-compatible"
	if err := prodBypass2.Validate(); err == nil || !strings.Contains(err.Error(), "anspire_configured=true") {
		t.Fatalf("production openai-compatible should stay forbidden even with anspire env, got %v", err)
	}
	prodOK := build()
	prodOK.DeploymentMode = "production"
	prodOK.Inference.Provider = "anspire"
	if err := prodOK.Validate(); err != nil {
		t.Fatalf("production anspire with env should validate: %v", err)
	}
	prodDirect := build()
	prodDirect.DeploymentMode = "production"
	prodDirect.Inference.Provider = "anspire"
	prodDirect.Inference.OpenAI.BaseURLEnv = "AGENTOS_MODEL_BASE_URL"
	if err := prodDirect.Validate(); err == nil || !strings.Contains(err.Error(), "direct openai-compatible endpoint configuration is forbidden") {
		t.Fatalf("production direct endpoint config should be rejected, got %v", err)
	}
	prodDLP := build()
	prodDLP.DeploymentMode = "production"
	prodDLP.Inference.Provider = "anspire"
	prodDLP.Inference.Anspire.DLPGuardDisabled = true
	if err := prodDLP.Validate(); err == nil || !strings.Contains(err.Error(), "dlp_guard_disabled") {
		t.Fatalf("production dlp guard disable should be rejected, got %v", err)
	}
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", "http://open-gateway.anspire.cn/v6")
	prodHTTP := build()
	prodHTTP.DeploymentMode = "production"
	prodHTTP.Inference.Provider = "anspire"
	if err := prodHTTP.Validate(); err == nil || !strings.Contains(err.Error(), "https://") {
		t.Fatalf("production http base url should be rejected, got %v", err)
	}
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", "")
	prodMissing := build()
	prodMissing.DeploymentMode = "production"
	prodMissing.Inference.Provider = "anspire"
	if err := prodMissing.Validate(); err == nil || !strings.Contains(err.Error(), "credentials missing") {
		t.Fatalf("production missing env should be rejected, got %v", err)
	}
	badMode := build()
	badMode.DeploymentMode = "staging"
	if err := badMode.Validate(); err == nil || !strings.Contains(err.Error(), "deployment_mode") {
		t.Fatalf("unknown deployment_mode should be rejected, got %v", err)
	}
	badFmt := build()
	badFmt.Inference.Anspire.ResponseFormat = "yaml"
	if err := badFmt.Validate(); err == nil || !strings.Contains(err.Error(), "response_format") {
		t.Fatalf("bad response_format should be rejected, got %v", err)
	}
	badSens := build()
	badSens.Inference.Anspire.MaxSensitivity = "S9"
	if err := badSens.Validate(); err == nil || !strings.Contains(err.Error(), "max_sensitivity") {
		t.Fatalf("bad max_sensitivity should be rejected, got %v", err)
	}
	badPrice := build()
	badPrice.Inference.Anspire.Pricing = map[string]config.ModelPriceConf{"m": {InputPer1KUsd: -1}}
	if err := badPrice.Validate(); err == nil || !strings.Contains(err.Error(), "pricing") {
		t.Fatalf("negative pricing should be rejected, got %v", err)
	}
}

func TestMS09BSkillMDDrivenPreparePlanAndRealModel(t *testing.T) {
	var mu sync.Mutex
	var hits int
	var capturedHeaders http.Header
	var capturedBody map[string]any
	var capturedRaw string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		mu.Lock()
		hits++
		capturedHeaders = r.Header.Clone()
		capturedBody = map[string]any{}
		_ = json.Unmarshal(raw, &capturedBody)
		capturedRaw = string(raw)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "req-skillmd-1")
		steps := []map[string]any{
			{"tool_name": "alerting.get_alert", "params": map[string]any{"alert_id": "A-1"}, "reason": "read alert", "expected_impact": "read only"},
			{"tool_name": "alerting.get_ticket", "params": map[string]any{"ticket_id": "T-1"}, "reason": "read ticket", "expected_impact": "read only"},
			{"tool_name": "alerting.ack_ticket", "params": map[string]any{"ticket_id": "T-1", "actor": "alice"}, "reason": "ack ticket", "expected_impact": "reversible write"},
		}
		_, _ = w.Write([]byte(ms09bDecisionResponse("skill-md decision", steps, 220, 130, 350, "model-a-2026")))
	}))
	defer srv.Close()
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", srv.URL+"/v6")
	t.Setenv("AGENTOS_ANSPIRE_API_KEY", "fake-provider-key-not-real")
	t.Setenv("AGENTOS_ANSPIRE_MODEL", "model-default")

	skillBytes, err := os.ReadFile(filepath.Join("..", "demo", "skills", "alert-triage", "1.0.0", "SKILL.md"))
	if err != nil {
		t.Fatalf("read demo SKILL.md: %v", err)
	}
	skillsRoot := t.TempDir()
	verDir := filepath.Join(skillsRoot, "alert-triage", "1.0.0")
	if err := os.MkdirAll(verDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(verDir, "SKILL.md"), skillBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{
		"skill_id": "alert-triage", "version": "1.0.0", "name": "md triage",
		"purpose": "read alert and ticket then ack", "summary": "md driven",
		"inputs":  "event.payload.alert_id, event.payload.ticket_id, requester.sub",
		"outputs": "ticket acknowledged", "side_effects": "reversible ack",
		"system": "alerting", "permissions": []string{"alerting.read", "alerting.ticket.ack"},
		"sensitivity": "S1", "bound_mcp_server": "alerting-demo",
		"bound_tools": []string{"alerting.get_alert", "alerting.get_ticket", "alerting.ack_ticket"},
	}
	manifestRaw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(verDir, "manifest.json"), manifestRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(verDir, "procedure.json")); !os.IsNotExist(err) {
		t.Fatalf("procedure.json must be absent in SKILL.md driven package")
	}

	tpID := "tp-skillmd"
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpKeyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(tpKeyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator(tpID)(cfg)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	cfg.Inference.Provider = "anspire"
	cfg.Inference.ModelProfile = "anspire:model-a"
	cfg.Inference.TimeoutMs = 10000
	cfg.Inference.MaxAttempts = 2
	cfg.Inference.BackoffMs = 10
	cfg.Inference.Anspire = config.AnspireConf{
		TierMap:         map[string]string{"tier-a": "model-a"},
		Pricing:         map[string]config.ModelPriceConf{"model-a": {InputPer1KUsd: 1.0, OutputPer1KUsd: 2.0}},
		MaxSensitivity:  "S1",
		TimeoutMs:       5000,
		MaxRetryAfterMs: 1000,
	}
	cfg.ApplyDefaults()
	a, _ := startCore(t, cfg)
	demoURL, mcpURL, _ := startDemoEnv(t)
	startRealTouchpoint(t, tpID, a.GRPCAddr(), demoURL, mcpURL, tpKeyPath, func(tc *touchpoint.Config) {
		tc.Skills.SourceDir = skillsRoot
		tc.Skills.Current = map[string]string{"alert-triage": "1.0.0"}
	})
	waitTouchpointActive(t, a, tpID)

	budget := config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxTokens: 4096, MaxCostUsd: 1.0, MaxWakeups: 5}
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	taskID := "task-skillmd-1"
	if err := a.State.CreateTask(makeTaskState(t, taskID, "run-1", tpID, budget, scope)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	in := orchestration.TaskWorkflowInput{
		TaskID: taskID, RunID: "run-1",
		Trigger: orchestration.TriggerInput{
			TriggerID: "trg-alert", PolicyVersion: "trg-alert@v1", DeptID: "it-ops", Requester: "requester",
			RequesterScope: scope, MaxSensitivity: "S1", SourceTouchpoint: tpID, Source: "alerting",
			EventID: "evt-skillmd-1", EventType: "alert.raised", IntentSummary: "handle alert A-1",
			TargetSkill: "alert-triage", SkillVersion: "1.0.0", ModelTier: "tier-a", Budget: budget,
			EventContext: map[string]any{
				"source": "alerting", "event_type": "alert.raised",
				"payload": map[string]any{"alert_id": "A-1", "ticket_id": "T-1", "severity": 1},
			},
			OccurredAtMs: now,
		},
	}
	plan, err := a.Activities.PreparePlan(context.Background(), in)
	if err != nil {
		t.Fatalf("SKILL.md driven PreparePlan with real adapter failed: %v", err)
	}
	if len(plan.Steps) != 3 || plan.ModelProfile != "anspire:model-a" {
		t.Fatalf("plan unexpected: %+v", plan)
	}
	mu.Lock()
	gotHits := hits
	headers := capturedHeaders
	body := capturedBody
	raw := capturedRaw
	mu.Unlock()
	if gotHits != 1 {
		t.Fatalf("expected 1 real-adapter gateway hit, got %d", gotHits)
	}
	if !strings.Contains(raw, "# Skill: alert-triage@1.0.0") || strings.Contains(raw, "procedure_json") {
		t.Fatalf("gateway packet not SKILL.md driven: hasSkillMD=%v hasProcedure=%v", strings.Contains(raw, "# Skill: alert-triage@1.0.0"), strings.Contains(raw, "procedure_json"))
	}
	userContent := ""
	if msgs, ok := body["messages"].([]any); ok && len(msgs) >= 2 {
		if m, ok := msgs[1].(map[string]any); ok {
			userContent, _ = m["content"].(string)
		}
	}
	var packet map[string]any
	_ = json.Unmarshal([]byte(userContent), &packet)
	if packet["max_sensitivity"] != "S1" || packet["task_id"] != taskID || packet["run_id"] != "run-1" {
		t.Fatalf("packet markers missing: %v", packet)
	}
	if skillMap, ok := packet["skill"].(map[string]any); !ok || skillMap["content"] == nil || skillMap["procedure_json"] != nil {
		t.Fatalf("packet skill unexpected: %v", packet["skill"])
	}
	if headers.Get("X-Agentos-Requester") != "requester" || headers.Get("X-Agentos-Max-Sensitivity") != "S1" ||
		headers.Get("X-Agentos-Task-Id") != taskID || headers.Get("X-Agentos-Run-Id") != "run-1" ||
		headers.Get("X-Agentos-Model-Profile") != "anspire:model-a" || headers.Get("X-Agentos-Budget-Max-Tokens") != "4096" {
		t.Fatalf("request markers headers missing: %v", headers)
	}
	stored, ok, err := a.State.GetTask(taskID)
	if err != nil || !ok {
		t.Fatalf("get task failed: ok=%v err=%v", ok, err)
	}
	if stored.TokenUsage != 350 || stored.CostUsd < 0.479 || stored.CostUsd > 0.481 || stored.ModelProfile != "anspire:model-a" {
		t.Fatalf("task usage/cost unexpected: tokens=%d cost=%f profile=%s", stored.TokenUsage, stored.CostUsd, stored.ModelProfile)
	}
	recs, _ := a.Audit.List(0)
	assembled := false
	for _, r := range recs {
		if r.Decision == "assembled" && r.TaskID == taskID {
			assembled = true
			if r.TokenUsage != 350 || r.CostUsd < 0.479 || r.CostUsd > 0.481 || r.ModelProfile != "anspire:model-a" ||
				!strings.Contains(r.Detail, "provider_request_id=req-skillmd-1") || !strings.Contains(r.Detail, "cost_usd=0.480000") {
				t.Fatalf("assembled audit token/cost/request id unexpected: %+v", r)
			}
		}
	}
	if !assembled {
		t.Fatalf("assembled audit record missing")
	}
	verify, _ := a.Audit.Verify()
	if !verify.Valid {
		t.Fatalf("audit chain invalid: %+v", verify)
	}
}

func TestMS09BEvalProviderSkillContentOnlyAndFeedback(t *testing.T) {
	var mu sync.Mutex
	invalid := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		mu.Lock()
		isInvalid := invalid
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "req-eval-anspire")
		if isInvalid {
			_, _ = w.Write([]byte(`{"id":"bad","choices":[{"message":{"content":"not a json decision"}}],"usage":{"prompt_tokens":20,"completion_tokens":10,"total_tokens":30}}`))
			return
		}
		if !strings.Contains(string(raw), "read item then ack item") || strings.Contains(string(raw), "procedure_json") {
			t.Errorf("eval provider request not SKILL.md driven: %s", string(raw))
		}
		time.Sleep(2 * time.Millisecond)
		steps := []map[string]any{
			{"tool_name": "svc.get", "params": map[string]any{"id": "T-1"}, "reason": "read", "expected_impact": "read only"},
			{"tool_name": "svc.ack", "params": map[string]any{"id": "T-1"}, "reason": "ack", "expected_impact": "reversible"},
		}
		_, _ = w.Write([]byte(ms09bDecisionResponse("eval ok", steps, 180, 90, 270, "m")))
	}))
	defer srv.Close()
	t.Setenv("MS09B_BASE", srv.URL+"/v6")
	t.Setenv("MS09B_KEY", "fake-key")
	t.Setenv("MS09B_MODEL", "m")
	setRaw := []byte(`{
  "set_id": "skill-md-v1", "version": "1.0.0", "model_profile": "mock-deterministic-v1",
  "regression": {"max_total_cost_usd": 1.0, "max_avg_latency_ms": 5000},
  "cases": [{
    "case_id": "case-md-only", "name": "skill md only", "category": "task_success",
    "input": {"requester": "alice", "requester_scope": ["svc.read", "svc.write"], "max_sensitivity": "S1", "dept_id": "it-ops", "intent_summary": "handle item", "event": {"payload": {"id": "T-1"}}, "items": [{"collection": "items", "id": "T-1", "status": "open"}]},
    "tools": [
      {"name": "svc.get", "description": "read", "side_effect": "READ_ONLY", "sensitivity": "S1", "permissions": ["svc.read"]},
      {"name": "svc.ack", "description": "ack", "side_effect": "REVERSIBLE_WRITE", "sensitivity": "S1", "permissions": ["svc.write"], "idempotent": true, "rollback": "reopen", "effect": {"kind": "set_status", "collection": "items", "target_param": "id", "value": "acked"}}
    ],
    "skill": {"skill_id": "skill-md", "version": "1.0.0", "content": "read item then ack item", "bound_tools": ["svc.get", "svc.ack"]},
    "expect": {"expected_status": ["succeeded"], "required_tools": ["svc.get", "svc.ack"], "approval": {"required": true, "expected_required_approvals": 1, "decision": "approved"}, "expect_item_status": {"items/T-1": "acked"}, "max_cost_usd": 0.05, "max_tokens": 4096, "max_latency_ms": 5000}
  }]
}`)
	set, err := eval.LoadSetBytes(setRaw)
	if err != nil {
		t.Fatalf("load content-only eval set: %v", err)
	}
	cfg := config.AnspireConf{BaseURLEnv: "MS09B_BASE", APIKeyEnv: "MS09B_KEY", ModelEnv: "MS09B_MODEL", TimeoutMs: 2000, MaxSensitivity: "S1", Pricing: map[string]config.ModelPriceConf{"m": {InputPer1KUsd: 0.001, OutputPer1KUsd: 0.002}}}
	provider := inference.NewWithRetry(inference.NewAnspire(cfg), inference.RetryOptions{MaxAttempts: 1, Backoff: 0, Timeout: 3 * time.Second})
	rep := eval.RunSet(context.Background(), set, eval.Options{Provider: provider, Profile: provider.ModelProfile(), DecideTimeout: 5 * time.Second})
	if rep.Mode != "anspire" || rep.Total != 1 || rep.Passed != 1 || rep.Failed != 0 || !rep.PassedOverall {
		t.Fatalf("real-provider eval unexpected: %+v", rep)
	}
	if rep.TotalTokens != 270 || rep.TotalCostUsd <= 0 || rep.AvgLatencyMs <= 0 || rep.Cases[0].ProviderRequestID != "req-eval-anspire" || rep.Cases[0].EffectsApplied != 1 {
		t.Fatalf("eval metrics unexpected: %+v", rep.Cases[0])
	}
	if rep.Cases[0].DecisionState != "steps" || rep.Cases[0].DecisionSteps != 2 {
		t.Fatalf("eval decision state unexpected: state=%s steps=%d", rep.Cases[0].DecisionState, rep.Cases[0].DecisionSteps)
	}
	mu.Lock()
	invalid = true
	mu.Unlock()
	failedRep := eval.RunSet(context.Background(), set, eval.Options{Provider: provider, Profile: provider.ModelProfile(), DecideTimeout: 5 * time.Second})
	if failedRep.Failed != 1 || failedRep.PassedOverall {
		t.Fatalf("invalid output eval should fail: %+v", failedRep)
	}
	if failedRep.Cases[0].DecisionState != "invalid_output" || failedRep.Cases[0].DecisionSteps != 0 {
		t.Fatalf("failed eval decision state unexpected: state=%s steps=%d", failedRep.Cases[0].DecisionState, failedRep.Cases[0].DecisionSteps)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "feedback.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UnixMilli()
	candidates, err := eval.PersistEvalFailures(st, failedRep, now)
	if err != nil {
		t.Fatalf("persist eval failures: %v", err)
	}
	if len(candidates) != 1 || candidates[0].Kind != "failed_task_run" || !candidates[0].Desensitized || candidates[0].Source != "eval_case" {
		t.Fatalf("feedback candidates unexpected: %+v", candidates)
	}
	second, err := eval.PersistEvalFailures(st, failedRep, now)
	if err != nil {
		t.Fatalf("persist eval failures second time: %v", err)
	}
	persisted, err := eval.ListCandidates(st)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 1 || len(persisted) != 1 || persisted[0].CandidateID != candidates[0].CandidateID {
		t.Fatalf("feedback persist not idempotent: second=%d persisted=%d", len(second), len(persisted))
	}
	rawCand, _ := json.Marshal(persisted)
	if strings.Contains(string(rawCand), "read item then ack item") || strings.Contains(string(rawCand), "handle item") {
		t.Fatalf("feedback candidate leaked free text: %s", string(rawCand))
	}
}

func TestMS09BProductionGatewayHostAllowlist(t *testing.T) {
	t.Setenv("AGENTOS_ANSPIRE_API_KEY", "placeholder-not-a-secret")
	t.Setenv("AGENTOS_ANSPIRE_MODEL", "m")
	build := func() *config.Config {
		cfg := &config.Config{
			GRPCListen: "127.0.0.1:0", ControlListen: "127.0.0.1:0", DataDir: t.TempDir(),
			Temporal:      config.TemporalConfig{Address: "127.0.0.1:1"},
			Credit:        config.CreditConfig{Window: 12, LowWatermark: 3, HighWatermark: 6, RetryAfterMs: 20},
			AdminTokenEnv: "AGENTOS_TEST_ADMIN_TOKEN",
			Security:      config.SecurityConfig{Transport: config.TransportSecurity{Mode: "dev_plaintext"}},
		}
		cfg.ApplyDefaults()
		cfg.DeploymentMode = "production"
		cfg.Inference.Provider = "anspire"
		return cfg
	}
	writeCfg := func(cfg *config.Config, mutate func(map[string]any)) string {
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if mutate != nil {
			mutate(m)
		}
		out, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(t.TempDir(), "core.json")
		if err := os.WriteFile(p, out, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	rejected := []struct {
		name string
		url  string
		want string
	}{
		{"direct_vendor_endpoint", "https://api.openai.com/v1", "allowed_hosts"},
		{"local_https_ip", "https://127.0.0.1:1234/v1", "IP literal"},
		{"lookalike_domain", "https://open-gateway.anspire.cn.evil.example/v6", "allowed_hosts"},
		{"loopback_localhost", "https://localhost/v1", "loopback"},
		{"loopback_ipv6", "https://[::1]/v1", "IP literal"},
	}
	for _, tc := range rejected {
		t.Setenv("AGENTOS_ANSPIRE_BASE_URL", tc.url)
		cfg := build()
		if err := cfg.ValidateInference(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("ValidateInference %s should reject %s, got %v", tc.name, tc.url, err)
		}
		if _, err := config.Load(writeCfg(cfg, nil)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("config.Load %s should reject %s, got %v", tc.name, tc.url, err)
		}
		if _, err := app.New(cfg, app.Options{TemporalDisabled: true, ControlDisabled: true}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("app.New %s should reject %s, got %v", tc.name, tc.url, err)
		}
	}
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", "https://open-gateway.anspire.cn/v6")
	cfg := build()
	if err := cfg.ValidateInference(); err != nil {
		t.Fatalf("default allowlist should accept official gateway: %v", err)
	}
	if _, err := config.Load(writeCfg(cfg, nil)); err != nil {
		t.Fatalf("config.Load should accept official gateway: %v", err)
	}
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", "https://OPEN-GATEWAY.ANSPIRE.CN/v6")
	if err := build().ValidateInference(); err != nil {
		t.Fatalf("host allowlist must match case-insensitively: %v", err)
	}
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", "https://private.gateway.internal/v6")
	custom := build()
	custom.Inference.Anspire.AllowedHosts = []string{"Private.Gateway.Internal"}
	if err := custom.ValidateInference(); err != nil {
		t.Fatalf("explicit allowed_hosts should accept private gateway: %v", err)
	}
	if _, err := config.Load(writeCfg(custom, nil)); err != nil {
		t.Fatalf("config.Load should accept explicit allowed host: %v", err)
	}
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", "https://sub.private.gateway.internal/v6")
	suffix := build()
	suffix.Inference.Anspire.AllowedHosts = []string{"private.gateway.internal"}
	if err := suffix.ValidateInference(); err == nil || !strings.Contains(err.Error(), "allowed_hosts") {
		t.Fatalf("allowlist must not match subdomains, got %v", err)
	}
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", "https://open-gateway.anspire.cn/v6")
	empty := build()
	empty.Inference.Anspire.AllowedHosts = []string{}
	if err := empty.ValidateInference(); err == nil || !strings.Contains(err.Error(), "allowed_hosts must not be empty") {
		t.Fatalf("empty allowlist should be rejected, got %v", err)
	}
	emptyPath := writeCfg(empty, func(m map[string]any) {
		inf := m["inference"].(map[string]any)
		an := inf["anspire"].(map[string]any)
		an["allowed_hosts"] = []any{}
	})
	if _, err := config.Load(emptyPath); err == nil || !strings.Contains(err.Error(), "allowed_hosts must not be empty") {
		t.Fatalf("config.Load empty allowlist should be rejected, got %v", err)
	}
	missingHosts := build()
	missingHosts.Inference.Anspire.AllowedHosts = nil
	if err := missingHosts.ValidateInference(); err == nil || !strings.Contains(err.Error(), "allowed_hosts must not be empty") {
		t.Fatalf("nil allowlist in ValidateInference should be rejected, got %v", err)
	}
	missingPath := writeCfg(build(), func(m map[string]any) {
		inf := m["inference"].(map[string]any)
		an := inf["anspire"].(map[string]any)
		delete(an, "allowed_hosts")
	})
	if _, err := config.Load(missingPath); err != nil {
		t.Fatalf("config.Load should apply default allow_hosts when field omitted: %v", err)
	}
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", "https://api.openai.com/v1")
	dev := build()
	dev.DeploymentMode = "dev"
	if err := dev.ValidateInference(); err != nil {
		t.Fatalf("dev mode should be unaffected by production allowlist: %v", err)
	}
	if _, err := config.Load(writeCfg(dev, nil)); err != nil {
		t.Fatalf("config.Load dev mode should be unaffected: %v", err)
	}
}
