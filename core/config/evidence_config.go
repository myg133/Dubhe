package config

import (
	"errors"
	"fmt"
)

type EvidenceConfig struct {
	SamplingRateS2     float64 `json:"sampling_rate_s2"`
	CircuitFailures    int     `json:"circuit_failures"`
	RetentionDays      int     `json:"retention_days"`
	FramesMax          int     `json:"frames_max"`
	FrameTTLMs         int64   `json:"frame_ttl_ms"`
	MultimodalEnabled  bool    `json:"multimodal_enabled"`
	PromotionMinSample int     `json:"promotion_min_samples"`
	PromotionRate      float64 `json:"promotion_min_consistency"`
}

func (c *Config) applyEvidenceDefaults() {
	e := &c.Evidence
	if e.SamplingRateS2 == 0 {
		e.SamplingRateS2 = 0.15
	}
	if e.CircuitFailures == 0 {
		e.CircuitFailures = 3
	}
	if e.RetentionDays == 0 {
		e.RetentionDays = 30
	}
	if e.FramesMax == 0 {
		e.FramesMax = 12
	}
	if e.FrameTTLMs == 0 {
		e.FrameTTLMs = 5000
	}
	if e.PromotionMinSample == 0 {
		e.PromotionMinSample = 50
	}
	if e.PromotionRate == 0 {
		e.PromotionRate = 0.99
	}
}

func (c *Config) ValidateEvidence() error {
	e := c.Evidence
	if e.SamplingRateS2 < 0 || e.SamplingRateS2 > 1 {
		return fmt.Errorf("config: evidence.sampling_rate_s2 must be within [0,1], got %g", e.SamplingRateS2)
	}
	if e.CircuitFailures < 1 || e.CircuitFailures > 100 {
		return errors.New("config: evidence.circuit_failures must be 1..100")
	}
	if e.RetentionDays < 1 || e.RetentionDays > 3650 {
		return errors.New("config: evidence.retention_days must be 1..3650")
	}
	if e.FramesMax < 1 || e.FramesMax > 12 {
		return errors.New("config: evidence.frames_max must be 1..12")
	}
	if e.FrameTTLMs < 1 || e.FrameTTLMs > 60000 {
		return errors.New("config: evidence.frame_ttl_ms must be 1..60000")
	}
	if e.PromotionMinSample < 1 || e.PromotionRate <= 0 || e.PromotionRate > 1 {
		return errors.New("config: evidence promotion thresholds invalid")
	}
	return nil
}
