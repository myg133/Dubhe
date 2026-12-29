package tests

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"agentos/core/config"
	"agentos/core/eval"
	"agentos/core/inference"
)

func modelPricesTestConf(rate float64) config.ModelPricesConf {
	return config.ModelPricesConf{
		Currency: "CNY", Unit: "per_million_tokens", UsdCnyRate: rate,
		Source: "Anspire 官网页面 2026-12-29；测试用途估算基准",
		Models: map[string]config.ModelPriceEntry{
			"deepseek-v4.1-flash": {Input: 0.6, Output: 2.4},
			"glm-5.3":             {Input: 4.8, Output: 16.8},
		},
	}
}

func modelPricesTestRequest() *inference.Request {
	return &inference.Request{
		TaskID: "task-cost", RunID: "run-1", DeptID: "it-ops", Requester: "alice",
		MaxSensitivity: "S1", Budget: config.BudgetConfig{MaxToolCalls: 3, MaxTokens: 512},
		Skill: &inference.SkillContext{SkillID: "s1", Version: "1.0.0", Content: "skill-md"},
	}
}

func modelPricesDecideServer(t *testing.T, promptTokens, completionTokens int64, calls *atomic.Int64) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls != nil {
			calls.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(ms09bDecisionResponse("ok", ms09bSteps("alerting.get_ticket"), promptTokens, completionTokens, promptTokens+completionTokens, "deepseek-v4.1-flash")))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAnspireModelPricesCostEstimate(t *testing.T) {
	t.Setenv("AGENTOS_ANSPIRE_API_KEY", "fake-model-prices-key")
	srv := modelPricesDecideServer(t, 400000, 100000, nil)
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", srv.URL+"/v6")
	t.Setenv("AGENTOS_ANSPIRE_MODEL", "deepseek-v4.1-flash")
	cfg := config.AnspireConf{
		BaseURLEnv: "AGENTOS_ANSPIRE_BASE_URL", APIKeyEnv: "AGENTOS_ANSPIRE_API_KEY", ModelEnv: "AGENTOS_ANSPIRE_MODEL",
		MaxSensitivity: "S1", TimeoutMs: 2000, ModelPrices: modelPricesTestConf(7.1),
	}
	provider := inference.NewAnspire(cfg)
	dec, err := provider.Decide(context.Background(), modelPricesTestRequest())
	if err != nil {
		t.Fatalf("decide failed: %v", err)
	}
	want := (400000.0/1_000_000.0*0.6 + 100000.0/1_000_000.0*2.4) / 7.1
	if math.Abs(dec.CostUsd-want) > 1e-12 {
		t.Fatalf("cost usd = %.12f want %.12f", dec.CostUsd, want)
	}
	if dec.TokenUsage != 500000 {
		t.Fatalf("token usage = %d want 500000", dec.TokenUsage)
	}
	cfg.ModelPrices = modelPricesTestConf(6.0)
	customRate := inference.NewAnspire(cfg)
	dec2, err := customRate.Decide(context.Background(), modelPricesTestRequest())
	if err != nil {
		t.Fatalf("decide custom rate failed: %v", err)
	}
	if math.Abs(dec2.CostUsd-0.08) > 1e-12 {
		t.Fatalf("custom rate cost usd = %.12f want 0.08", dec2.CostUsd)
	}
}

func TestAnspireModelPricesWiringAndUnknownModel(t *testing.T) {
	t.Setenv("AGENTOS_ANSPIRE_API_KEY", "fake-model-prices-key")
	srv := modelPricesDecideServer(t, 400000, 100000, nil)
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", srv.URL+"/v6")
	t.Setenv("AGENTOS_ANSPIRE_MODEL", "deepseek-v4.1-flash")
	cfg := &config.Config{
		Inference:   config.InferenceConfig{Provider: "anspire", MaxAttempts: 1, TimeoutMs: 3000},
		ModelPrices: modelPricesTestConf(7.1),
	}
	cfg.ApplyDefaults()
	if cfg.ModelPrices.Currency != "CNY" || cfg.ModelPrices.Unit != "per_million_tokens" || cfg.ModelPrices.EffectiveUsdCnyRate() != 7.1 {
		t.Fatalf("model prices defaults unexpected: %+v", cfg.ModelPrices)
	}
	prov, err := inference.New(cfg)
	if err != nil {
		t.Fatalf("new provider failed: %v", err)
	}
	dec, err := prov.Decide(context.Background(), modelPricesTestRequest())
	if err != nil {
		t.Fatalf("decide via config failed: %v", err)
	}
	want := 0.48 / 7.1
	if math.Abs(dec.CostUsd-want) > 1e-12 {
		t.Fatalf("wired cost usd = %.12f want %.12f", dec.CostUsd, want)
	}
	t.Setenv("AGENTOS_ANSPIRE_MODEL", "unpriced-model-x")
	unknownCfg := config.AnspireConf{
		BaseURLEnv: "AGENTOS_ANSPIRE_BASE_URL", APIKeyEnv: "AGENTOS_ANSPIRE_API_KEY", ModelEnv: "AGENTOS_ANSPIRE_MODEL",
		MaxSensitivity: "S1", TimeoutMs: 2000, ModelPrices: modelPricesTestConf(7.1),
	}
	decUnknown, err := inference.NewAnspire(unknownCfg).Decide(context.Background(), modelPricesTestRequest())
	if err != nil {
		t.Fatalf("decide unknown model failed: %v", err)
	}
	if decUnknown.CostUsd != 0 {
		t.Fatalf("unpriced model cost usd = %f want 0", decUnknown.CostUsd)
	}
}

func TestAnspireModelPricesErrorPathCost(t *testing.T) {
	t.Setenv("AGENTOS_ANSPIRE_API_KEY", "fake-model-prices-key")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"req-bad","choices":[{"message":{"role":"assistant","content":"not-json"}}],"usage":{"prompt_tokens":1000000,"completion_tokens":0,"total_tokens":1000000}}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", srv.URL+"/v6")
	t.Setenv("AGENTOS_ANSPIRE_MODEL", "deepseek-v4.1-flash")
	cfg := config.AnspireConf{
		BaseURLEnv: "AGENTOS_ANSPIRE_BASE_URL", APIKeyEnv: "AGENTOS_ANSPIRE_API_KEY", ModelEnv: "AGENTOS_ANSPIRE_MODEL",
		MaxSensitivity: "S1", TimeoutMs: 2000, ModelPrices: modelPricesTestConf(7.1),
	}
	_, err := inference.NewAnspire(cfg).Decide(context.Background(), modelPricesTestRequest())
	pe, ok := inference.AsProviderError(err)
	if !ok || pe.Kind != inference.ErrorInvalidOutput {
		t.Fatalf("expected invalid_output provider error, got %v", err)
	}
	want := 0.6 / 7.1
	if math.Abs(pe.CostUsd-want) > 1e-12 || pe.TokenUsage != 1000000 {
		t.Fatalf("error path cost/tokens = %.12f/%d want %.12f/1000000", pe.CostUsd, pe.TokenUsage, want)
	}
}

func TestModelPricesConfigValidationAndLoad(t *testing.T) {
	valid := modelPricesTestConf(7.1)
	valid.ApplyDefaults()
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid model prices rejected: %v", err)
	}
	badCurrency := valid
	badCurrency.Currency = "USD"
	if err := badCurrency.Validate(); err == nil || !strings.Contains(err.Error(), "currency") {
		t.Fatalf("non-CNY currency should be rejected, got %v", err)
	}
	badUnit := valid
	badUnit.Unit = "per_1k_tokens"
	if err := badUnit.Validate(); err == nil || !strings.Contains(err.Error(), "unit") {
		t.Fatalf("bad unit should be rejected, got %v", err)
	}
	badRate := valid
	badRate.UsdCnyRate = -1
	if err := badRate.Validate(); err == nil || !strings.Contains(err.Error(), "usd_cny_rate") {
		t.Fatalf("negative rate should be rejected, got %v", err)
	}
	badModel := valid
	badModel.Models = map[string]config.ModelPriceEntry{"glm-5.3": {Input: -0.1, Output: 1}}
	if err := badModel.Validate(); err == nil || !strings.Contains(err.Error(), "glm-5.3") {
		t.Fatalf("negative model rate should be rejected, got %v", err)
	}
	var cfg config.Config
	raw, _ := json.Marshal(map[string]any{"model_prices": map[string]any{
		"currency": "CNY", "unit": "per_million_tokens", "usd_cny_rate": 7.1,
		"source": "Anspire 官网页面 2026-12-29；测试用途估算基准",
		"models": map[string]any{"deepseek-v4.1-flash": map[string]any{"input": 0.6, "output": 2.4}},
	}})
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal config model_prices: %v", err)
	}
	cfg.ApplyDefaults()
	if cfg.ModelPrices.Models["deepseek-v4.1-flash"].Input != 0.6 || cfg.ModelPrices.Models["deepseek-v4.1-flash"].Output != 2.4 {
		t.Fatalf("config model_prices decode unexpected: %+v", cfg.ModelPrices)
	}
	path := filepath.Join(t.TempDir(), "core.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.LoadModelPrices(path)
	if err != nil {
		t.Fatalf("load model prices failed: %v", err)
	}
	if loaded.Currency != "CNY" || loaded.Unit != "per_million_tokens" || loaded.EffectiveUsdCnyRate() != 7.1 || loaded.Source == "" {
		t.Fatalf("loaded model prices unexpected: %+v", loaded)
	}
	emptyPath := filepath.Join(t.TempDir(), "empty.json")
	if err := os.WriteFile(emptyPath, []byte(`{"model_prices":{"models":{}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.LoadModelPrices(emptyPath); err == nil {
		t.Fatal("empty model_prices should be rejected")
	}
}

func TestEvalSetCostLimitsConfigured(t *testing.T) {
	set, err := eval.LoadSet(filepath.Join("..", "eval", "sets", "minimal-v1.json"))
	if err != nil {
		t.Fatalf("load eval set: %v", err)
	}
	for _, c := range set.Cases {
		if c.Expect.MaxCostUsd == nil || *c.Expect.MaxCostUsd <= 0 {
			t.Fatalf("case %s max_cost_usd must be > 0", c.CaseID)
		}
		if *c.Expect.MaxCostUsd < 0.01 || *c.Expect.MaxCostUsd > 0.1 {
			t.Fatalf("case %s max_cost_usd %.4f outside expected envelope", c.CaseID, *c.Expect.MaxCostUsd)
		}
	}
}
