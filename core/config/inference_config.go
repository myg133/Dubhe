package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
)

type InferenceConfig struct {
	Provider     string           `json:"provider"`
	ModelProfile string           `json:"model_profile"`
	TimeoutMs    int              `json:"timeout_ms"`
	MaxAttempts  int              `json:"max_attempts"`
	BackoffMs    int              `json:"backoff_ms"`
	OpenAI       OpenAICompatConf `json:"openai"`
	Anspire      AnspireConf      `json:"anspire"`
}

type OpenAICompatConf struct {
	BaseURLEnv         string  `json:"base_url_env"`
	APIKeyEnv          string  `json:"api_key_env"`
	ModelEnv           string  `json:"model_env"`
	TimeoutMs          int     `json:"timeout_ms"`
	CostPer1KInputUsd  float64 `json:"cost_per_1k_input_usd"`
	CostPer1KOutputUsd float64 `json:"cost_per_1k_output_usd"`
}

type AnspireConf struct {
	BaseURLEnv       string                    `json:"base_url_env"`
	APIKeyEnv        string                    `json:"api_key_env"`
	ModelEnv         string                    `json:"model_env"`
	TimeoutMs        int                       `json:"timeout_ms"`
	MaxAttempts      int                       `json:"max_attempts"`
	TierMap          map[string]string         `json:"tier_map"`
	ChatPath         string                    `json:"chat_path"`
	ResponseFormat   string                    `json:"response_format"`
	MaxSensitivity   string                    `json:"max_sensitivity"`
	Pricing          map[string]ModelPriceConf `json:"pricing"`
	ModelPrices      ModelPricesConf           `json:"-"`
	MaxRetryAfterMs  int64                     `json:"max_retry_after_ms"`
	DLPGuardDisabled bool                      `json:"dlp_guard_disabled"`
	AllowedHosts     []string                  `json:"allowed_hosts,omitempty"`
}

type ModelPriceConf struct {
	InputPer1KUsd  float64 `json:"input_per_1k_usd"`
	OutputPer1KUsd float64 `json:"output_per_1k_usd"`
}

func validateAnspireLegacy(a AnspireConf) error {
	if cp := strings.TrimSpace(a.ChatPath); cp != "" && !strings.HasPrefix(cp, "/") {
		return errors.New("config: inference.anspire.chat_path must start with /")
	}
	for model, price := range a.Pricing {
		if strings.TrimSpace(model) == "" {
			return errors.New("config: inference.anspire.pricing model key must be non-empty")
		}
		if price.InputPer1KUsd < 0 || price.OutputPer1KUsd < 0 {
			return fmt.Errorf("config: inference.anspire.pricing[%s] rates must be >= 0", model)
		}
	}
	for tier, model := range a.TierMap {
		if strings.TrimSpace(tier) == "" || strings.TrimSpace(model) == "" {
			return errors.New("config: inference.anspire.tier_map requires non-empty tier and model")
		}
	}
	for _, allowed := range a.AllowedHosts {
		h := strings.TrimSpace(allowed)
		if h == "" || strings.ContainsAny(h, "/:\\*") || strings.HasPrefix(h, ".") {
			return errors.New("config: inference.anspire.allowed_hosts entries must be non-empty hostnames")
		}
	}
	return nil
}

func (c *Config) ValidateInference() error {
	mode := strings.ToLower(strings.TrimSpace(c.DeploymentMode))
	if mode == "" {
		mode = "dev"
	}
	switch mode {
	case "dev", "production":
	default:
		return fmt.Errorf("config: unknown deployment_mode %q", c.DeploymentMode)
	}
	switch c.Inference.Provider {
	case "mock", "openai-compatible", "anspire":
	default:
		return fmt.Errorf("config: unknown inference provider %q", c.Inference.Provider)
	}
	if c.Inference.TimeoutMs < 0 || c.Inference.MaxAttempts < 0 || c.Inference.BackoffMs < 0 {
		return errors.New("config: inference timeout/attempts/backoff must be >= 0")
	}
	if c.Inference.OpenAI.CostPer1KInputUsd < 0 || c.Inference.OpenAI.CostPer1KOutputUsd < 0 {
		return errors.New("config: inference.openai cost rates must be >= 0")
	}
	a := c.Inference.Anspire
	if a.TimeoutMs < 0 || a.MaxAttempts < 0 || a.MaxRetryAfterMs < 0 {
		return errors.New("config: inference.anspire timeout/attempts/retry settings must be >= 0")
	}
	switch strings.ToLower(strings.TrimSpace(a.ResponseFormat)) {
	case "", "json_object", "json_schema":
	default:
		return fmt.Errorf("config: unsupported inference.anspire.response_format %q", a.ResponseFormat)
	}
	if strings.TrimSpace(a.MaxSensitivity) != "" && !validSensitivity(a.MaxSensitivity) {
		return fmt.Errorf("config: invalid inference.anspire.max_sensitivity %q", a.MaxSensitivity)
	}
	if err := validateAnspireLegacy(a); err != nil {
		return err
	}
	if err := c.ModelPrices.Validate(); err != nil {
		return err
	}
	if mode == "production" {
		if c.Inference.Provider != "anspire" {
			if c.Inference.Provider == "openai-compatible" {
				configured := envPresence(a.BaseURLEnv, a.APIKeyEnv, a.ModelEnv)
				return fmt.Errorf("config: inference provider \"openai-compatible\" bypasses the anspire gateway and is forbidden in production (anspire_configured=%v); use inference.provider=\"anspire\"", configured)
			}
			return fmt.Errorf("config: deployment_mode=production requires inference.provider=\"anspire\", got %q", c.Inference.Provider)
		}
		if strings.TrimSpace(c.Inference.OpenAI.BaseURLEnv) != "" || strings.TrimSpace(c.Inference.OpenAI.APIKeyEnv) != "" || strings.TrimSpace(c.Inference.OpenAI.ModelEnv) != "" {
			return errors.New("config: direct openai-compatible endpoint configuration is forbidden in production (must use anspire gateway)")
		}
		if a.DLPGuardDisabled {
			return errors.New("config: inference.anspire.dlp_guard_disabled is forbidden in production")
		}
		if strings.TrimSpace(a.BaseURLEnv) == "" || strings.TrimSpace(a.APIKeyEnv) == "" || strings.TrimSpace(a.ModelEnv) == "" {
			return errors.New("config: production anspire requires base_url_env, api_key_env and model_env names")
		}
		if !envPresence(a.BaseURLEnv, a.APIKeyEnv, a.ModelEnv) {
			return fmt.Errorf("config: production anspire credentials missing: set env %s, %s and %s", a.BaseURLEnv, a.APIKeyEnv, a.ModelEnv)
		}
		baseURL := strings.TrimSpace(os.Getenv(a.BaseURLEnv))
		parsed, parseErr := url.Parse(baseURL)
		if parseErr != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Hostname() == "" {
			return fmt.Errorf("config: production %s must be a valid https:// URL", a.BaseURLEnv)
		}
		host := strings.ToLower(parsed.Hostname())
		if net.ParseIP(host) != nil {
			return fmt.Errorf("config: production %s host must be a gateway hostname, not an IP literal", a.BaseURLEnv)
		}
		if host == "localhost" || strings.HasSuffix(host, ".localhost") {
			return fmt.Errorf("config: production %s host must not be loopback", a.BaseURLEnv)
		}
		if len(a.AllowedHosts) == 0 {
			return errors.New("config: production inference.anspire.allowed_hosts must not be empty")
		}
		allowed := false
		for _, candidate := range a.AllowedHosts {
			if strings.EqualFold(strings.TrimSpace(candidate), host) {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("config: production %s host %q is not in inference.anspire.allowed_hosts", a.BaseURLEnv, host)
		}
	}
	return c.ValidateEvidence()
}
