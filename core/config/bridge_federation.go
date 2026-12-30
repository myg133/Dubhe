package config

import (
	"errors"
	"strings"
)

const (
	BridgeFederationModeLegacy = "legacy"
	BridgeFederationModeGrants = "grants"
)

func (c *Config) applyBridgeFederationDefaults() {
	f := &c.Bridge.Federation
	if strings.TrimSpace(f.DefaultMode) == "" {
		f.DefaultMode = BridgeFederationModeLegacy
	}
	f.DefaultMode = strings.ToLower(strings.TrimSpace(f.DefaultMode))
	if f.CardTTLMs <= 0 {
		f.CardTTLMs = 86400000
	}
	if f.ManifestCacheTTLMs <= 0 {
		f.ManifestCacheTTLMs = 300000
	}
	if f.DefaultMaxHops <= 0 {
		f.DefaultMaxHops = 1
	}
	if f.PendingApprovalTTLMs <= 0 {
		f.PendingApprovalTTLMs = 604800000
	}
}

func (c *Config) validateBridgeFederation() error {
	f := c.Bridge.Federation
	if !f.Enabled {
		return nil
	}
	if f.DefaultMode != BridgeFederationModeLegacy && f.DefaultMode != BridgeFederationModeGrants {
		return errors.New("config: bridge.federation.default_mode must be legacy or grants")
	}
	if f.CardTTLMs <= 0 || f.ManifestCacheTTLMs <= 0 || f.PendingApprovalTTLMs <= 0 {
		return errors.New("config: bridge.federation ttl values must be > 0")
	}
	if f.DefaultMaxHops < 1 || f.DefaultMaxHops > 3 {
		return errors.New("config: bridge.federation.default_max_hops must be between 1 and 3")
	}
	return nil
}
