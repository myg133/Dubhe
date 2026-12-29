package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
)

const DefaultUsdCnyRate = 7.1

type ModelPriceEntry struct {
	Input  float64 `json:"input"`
	Output float64 `json:"output"`
}

type ModelPricesConf struct {
	Currency   string                     `json:"currency"`
	Unit       string                     `json:"unit"`
	Source     string                     `json:"source"`
	UsdCnyRate float64                    `json:"usd_cny_rate"`
	Models     map[string]ModelPriceEntry `json:"models"`
}

func (p *ModelPricesConf) ApplyDefaults() {
	if p == nil {
		return
	}
	if len(p.Models) == 0 && strings.TrimSpace(p.Currency) == "" && strings.TrimSpace(p.Unit) == "" && strings.TrimSpace(p.Source) == "" && p.UsdCnyRate == 0 {
		return
	}
	if strings.TrimSpace(p.Currency) == "" {
		p.Currency = "CNY"
	}
	if strings.TrimSpace(p.Unit) == "" {
		p.Unit = "per_million_tokens"
	}
	if p.UsdCnyRate == 0 {
		p.UsdCnyRate = DefaultUsdCnyRate
	}
}

func (p ModelPricesConf) Validate() error {
	if cur := strings.ToUpper(strings.TrimSpace(p.Currency)); cur != "" && cur != "CNY" {
		return fmt.Errorf("config: model_prices.currency must be CNY, got %q", p.Currency)
	}
	if unit := strings.ToLower(strings.TrimSpace(p.Unit)); unit != "" && unit != "per_million_tokens" {
		return fmt.Errorf("config: model_prices.unit must be per_million_tokens, got %q", p.Unit)
	}
	if math.IsNaN(p.UsdCnyRate) || math.IsInf(p.UsdCnyRate, 0) || p.UsdCnyRate < 0 {
		return errors.New("config: model_prices.usd_cny_rate must be finite and >= 0")
	}
	for model, price := range p.Models {
		if strings.TrimSpace(model) == "" {
			return errors.New("config: model_prices.models model key must be non-empty")
		}
		if !validModelPrice(price.Input) || !validModelPrice(price.Output) {
			return fmt.Errorf("config: model_prices.models[%s] input/output must be finite and >= 0", model)
		}
	}
	return nil
}

func validModelPrice(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func (p ModelPricesConf) EffectiveUsdCnyRate() float64 {
	if p.UsdCnyRate > 0 && !math.IsNaN(p.UsdCnyRate) && !math.IsInf(p.UsdCnyRate, 0) {
		return p.UsdCnyRate
	}
	return DefaultUsdCnyRate
}

func LoadModelPrices(path string) (ModelPricesConf, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ModelPricesConf{}, err
	}
	var doc struct {
		ModelPrices ModelPricesConf `json:"model_prices"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ModelPricesConf{}, fmt.Errorf("parse model_prices config: %w", err)
	}
	doc.ModelPrices.ApplyDefaults()
	if err := doc.ModelPrices.Validate(); err != nil {
		return ModelPricesConf{}, err
	}
	if len(doc.ModelPrices.Models) == 0 {
		return ModelPricesConf{}, errors.New("config: model_prices.models is empty")
	}
	return doc.ModelPrices, nil
}
