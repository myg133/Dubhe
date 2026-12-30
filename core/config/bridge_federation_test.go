package config

import (
	"strings"
	"testing"
)

func TestBridgeFederationConfigDefaultsAndValidation(t *testing.T) {
	mk := func() *Config {
		c := bridgeTestConfig()
		c.NorthboundListen = "127.0.0.1:0"
		c.Bridge.Enabled = true
		c.Bridge.BridgeID = "hub-a"
		c.Bridge.Federation.Enabled = false
		c.ApplyDefaults()
		return c
	}
	c := mk()
	f := c.Bridge.Federation
	if f.Enabled || f.DefaultMode != "legacy" || f.CardTTLMs != 86400000 || f.ManifestCacheTTLMs != 300000 || f.DefaultMaxHops != 1 || f.PendingApprovalTTLMs != 604800000 {
		t.Fatalf("federation defaults unexpected: %+v", f)
	}
	c = mk()
	c.Bridge.Federation.Enabled = true
	if err := c.Validate(); err != nil {
		t.Fatalf("valid federation config rejected: %v", err)
	}
	bad := mk()
	bad.Bridge.Federation.Enabled = true
	bad.Bridge.Federation.DefaultMode = "wildcard"
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "federation.default_mode") {
		t.Fatalf("bad default_mode should fail: %v", err)
	}
	bad = mk()
	bad.Bridge.Federation.Enabled = true
	bad.Bridge.Federation.DefaultMaxHops = 4
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "default_max_hops") {
		t.Fatalf("bad default_max_hops should fail: %v", err)
	}
	bad = mk()
	bad.Bridge.Federation.Enabled = true
	bad.Bridge.Federation.PendingApprovalTTLMs = -1
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "ttl") {
		t.Fatalf("negative ttl should fail: %v", err)
	}
}
