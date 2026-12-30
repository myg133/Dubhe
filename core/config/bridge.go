package config

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
)

type BridgePeerConfig struct {
	PeerID         string   `json:"peer_id"`
	CoreID         string   `json:"core_id"`
	Endpoint       string   `json:"endpoint"`
	PublicKey      string   `json:"public_key"`
	CAFile         string   `json:"ca_file,omitempty"`
	AllowedDepts   []string `json:"allowed_depts,omitempty"`
	MaxSensitivity string   `json:"max_sensitivity,omitempty"`
	Note           string   `json:"note,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
}

type BridgeFederationConfig struct {
	Enabled              bool   `json:"enabled"`
	DefaultMode          string `json:"default_mode,omitempty"`
	CardTTLMs            int64  `json:"card_ttl_ms,omitempty"`
	ManifestCacheTTLMs   int64  `json:"manifest_cache_ttl_ms,omitempty"`
	DefaultMaxHops       int    `json:"default_max_hops,omitempty"`
	AllowSubdelegation   bool   `json:"allow_subdelegation,omitempty"`
	PendingApprovalTTLMs int64  `json:"pending_approval_ttl_ms,omitempty"`
}

type BridgeConfig struct {
	Enabled                bool                   `json:"enabled"`
	BridgeID               string                 `json:"bridge_id,omitempty"`
	KeyFile                string                 `json:"key_file,omitempty"`
	TouchpointID           string                 `json:"touchpoint_id,omitempty"`
	OwnerDept              string                 `json:"owner_dept,omitempty"`
	Scope                  string                 `json:"scope,omitempty"`
	HeartbeatIntervalMs    int64                  `json:"heartbeat_interval_ms,omitempty"`
	ReconnectMinMs         int64                  `json:"reconnect_min_ms,omitempty"`
	ReconnectMaxMs         int64                  `json:"reconnect_max_ms,omitempty"`
	RequestTimeoutMs       int64                  `json:"request_timeout_ms,omitempty"`
	PollIntervalMs         int64                  `json:"poll_interval_ms,omitempty"`
	DelegationTimeoutMs    int64                  `json:"delegation_timeout_ms,omitempty"`
	CrossIntervalMs        int64                  `json:"cross_interval_ms,omitempty"`
	MaxSensitivity         string                 `json:"max_sensitivity,omitempty"`
	DelegateAllowedSkills  []string               `json:"delegate_allowed_skills,omitempty"`
	DelegateDept           string                 `json:"delegate_dept,omitempty"`
	DelegateScope          []string               `json:"delegate_scope,omitempty"`
	DelegateMaxSensitivity string                 `json:"delegate_max_sensitivity,omitempty"`
	DelegateModelTier      string                 `json:"delegate_model_tier,omitempty"`
	InviteTTLMs            int64                  `json:"invite_ttl_ms,omitempty"`
	Peers                  []BridgePeerConfig     `json:"peers,omitempty"`
	Federation             BridgeFederationConfig `json:"federation"`
}

func (p BridgePeerConfig) IsEnabled() bool {
	if p.Enabled == nil {
		return true
	}
	return *p.Enabled
}

func (p BridgePeerConfig) EffectiveMaxSensitivity(fallback string) string {
	if strings.TrimSpace(p.MaxSensitivity) != "" {
		return strings.ToUpper(strings.TrimSpace(p.MaxSensitivity))
	}
	return strings.ToUpper(strings.TrimSpace(fallback))
}

func (c *Config) applyBridgeDefaults() {
	b := &c.Bridge
	if strings.TrimSpace(b.BridgeID) == "" {
		b.BridgeID = "bridge-" + strings.TrimSpace(c.CoreID)
	}
	if strings.TrimSpace(b.KeyFile) == "" && strings.TrimSpace(c.DataDir) != "" {
		b.KeyFile = c.DataDir + "/bridge.key"
	}
	if strings.TrimSpace(b.TouchpointID) == "" {
		b.TouchpointID = "bridge"
	}
	if strings.TrimSpace(b.OwnerDept) == "" {
		b.OwnerDept = "it-ops"
	}
	if strings.TrimSpace(b.Scope) == "" {
		b.Scope = "platform-internal"
	}
	if b.HeartbeatIntervalMs <= 0 {
		b.HeartbeatIntervalMs = 1500
	}
	if b.ReconnectMinMs <= 0 {
		b.ReconnectMinMs = 200
	}
	if b.ReconnectMaxMs <= 0 {
		b.ReconnectMaxMs = 5000
	}
	if b.RequestTimeoutMs <= 0 {
		b.RequestTimeoutMs = 4000
	}
	if b.PollIntervalMs <= 0 {
		b.PollIntervalMs = 200
	}
	if b.DelegationTimeoutMs <= 0 {
		b.DelegationTimeoutMs = 600_000
	}
	if b.CrossIntervalMs <= 0 {
		b.CrossIntervalMs = 500
	}
	if b.InviteTTLMs <= 0 {
		b.InviteTTLMs = 24 * 60 * 60 * 1000
	}
	if strings.TrimSpace(b.MaxSensitivity) == "" {
		b.MaxSensitivity = "S1"
	}
	b.MaxSensitivity = strings.ToUpper(strings.TrimSpace(b.MaxSensitivity))
	if strings.TrimSpace(b.DelegateMaxSensitivity) == "" {
		b.DelegateMaxSensitivity = b.MaxSensitivity
	}
	b.DelegateMaxSensitivity = strings.ToUpper(strings.TrimSpace(b.DelegateMaxSensitivity))
	for i := range b.Peers {
		p := &b.Peers[i]
		if strings.TrimSpace(p.PeerID) == "" {
			p.PeerID = strings.TrimSpace(p.CoreID)
		}
		if strings.TrimSpace(p.CoreID) == "" {
			p.CoreID = strings.TrimSpace(p.PeerID)
		}
		if strings.TrimSpace(p.MaxSensitivity) == "" {
			p.MaxSensitivity = b.MaxSensitivity
		}
		p.MaxSensitivity = strings.ToUpper(strings.TrimSpace(p.MaxSensitivity))
	}
	c.applyBridgeFederationDefaults()
}

func (c *Config) validateBridge() error {
	b := c.Bridge
	if !b.Enabled {
		return nil
	}
	if strings.TrimSpace(c.NorthboundListen) == "" {
		return errors.New("config: bridge.enabled requires northbound_listen (bridge reuses the stargate HTTPS listener)")
	}
	if !asciiToken(b.BridgeID, 64) {
		return fmt.Errorf("config: bridge.bridge_id %q is not a valid identifier", b.BridgeID)
	}
	if !asciiToken(b.TouchpointID, 64) {
		return fmt.Errorf("config: bridge.touchpoint_id %q is not a valid identifier", b.TouchpointID)
	}
	if strings.TrimSpace(b.KeyFile) == "" {
		return errors.New("config: bridge.key_file is required when enabled")
	}
	for _, e := range c.ExpectedTouchpoints {
		if e.TouchpointID == b.TouchpointID {
			return fmt.Errorf("config: bridge.touchpoint_id %q conflicts with expected_touchpoints", b.TouchpointID)
		}
	}
	if c.SelfAnchor.Enabled && c.SelfAnchor.TouchpointID == b.TouchpointID {
		return fmt.Errorf("config: bridge.touchpoint_id %q conflicts with self_anchor.touchpoint_id", b.TouchpointID)
	}
	if strings.TrimSpace(b.OwnerDept) == "" || strings.TrimSpace(b.Scope) == "" {
		return errors.New("config: bridge.owner_dept and bridge.scope are required")
	}
	if b.HeartbeatIntervalMs <= 0 || b.RequestTimeoutMs <= 0 || b.PollIntervalMs <= 0 || b.DelegationTimeoutMs <= 0 || b.CrossIntervalMs <= 0 {
		return errors.New("config: bridge heartbeat/request/poll/delegation_timeout/cross timings must be > 0")
	}
	if b.ReconnectMinMs <= 0 || b.ReconnectMaxMs < b.ReconnectMinMs {
		return errors.New("config: bridge reconnect_min_ms must be > 0 and reconnect_max_ms >= reconnect_min_ms")
	}
	if !validSensitivity(b.MaxSensitivity) {
		return fmt.Errorf("config: bridge.max_sensitivity %q is invalid", b.MaxSensitivity)
	}
	if !validSensitivity(b.DelegateMaxSensitivity) {
		return fmt.Errorf("config: bridge.delegate_max_sensitivity %q is invalid", b.DelegateMaxSensitivity)
	}
	if len(b.DelegateAllowedSkills) > 0 {
		if strings.TrimSpace(b.DelegateDept) == "" || !asciiToken(strings.TrimSpace(b.DelegateDept), 64) {
			return errors.New("config: bridge.delegate_dept is required and must be a valid identifier when delegate_allowed_skills is set")
		}
		if len(b.DelegateScope) == 0 {
			return errors.New("config: bridge.delegate_scope is required when delegate_allowed_skills is set")
		}
		seenSkill := map[string]bool{}
		for _, s := range b.DelegateAllowedSkills {
			s = strings.TrimSpace(s)
			if s == "" || len(s) > 128 {
				return errors.New("config: bridge.delegate_allowed_skills contains empty or oversized skill id")
			}
			if seenSkill[s] {
				return fmt.Errorf("config: bridge.delegate_allowed_skills duplicate %q", s)
			}
			seenSkill[s] = true
		}
		for _, sc := range b.DelegateScope {
			if strings.TrimSpace(sc) == "" {
				return errors.New("config: bridge.delegate_scope contains empty entry")
			}
		}
	}
	mode := strings.ToLower(strings.TrimSpace(c.DeploymentMode))
	seen := map[string]bool{}
	for i, p := range b.Peers {
		pid := strings.TrimSpace(p.PeerID)
		if !asciiToken(pid, 64) {
			return fmt.Errorf("config: bridge.peers[%d].peer_id %q is not a valid identifier", i, p.PeerID)
		}
		if pid == b.BridgeID {
			return fmt.Errorf("config: bridge.peers[%d].peer_id equals local bridge_id", i)
		}
		if seen[pid] {
			return fmt.Errorf("config: bridge.peers duplicate peer_id %q", pid)
		}
		seen[pid] = true
		cid := strings.TrimSpace(p.CoreID)
		if cid == "" || !asciiToken(cid, 64) {
			return fmt.Errorf("config: bridge.peers[%d].core_id is invalid", i)
		}
		if cid == strings.TrimSpace(c.CoreID) {
			return fmt.Errorf("config: bridge.peers[%d].core_id equals local core_id", i)
		}
		if !p.IsEnabled() {
			continue
		}
		u, err := url.Parse(strings.TrimSpace(p.Endpoint))
		if err != nil || u == nil || u.Host == "" {
			return fmt.Errorf("config: bridge.peers[%d].endpoint is invalid", i)
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return fmt.Errorf("config: bridge.peers[%d].endpoint must be http(s)", i)
		}
		if mode == "production" && scheme != "https" {
			return fmt.Errorf("config: bridge.peers[%d].endpoint must use https in production", i)
		}
		pk, err := base64.StdEncoding.DecodeString(strings.TrimSpace(p.PublicKey))
		if err != nil || len(pk) != 32 {
			return fmt.Errorf("config: bridge.peers[%d].public_key must be a base64 ed25519 public key", i)
		}
		if strings.TrimSpace(p.CAFile) != "" {
			raw, rerr := os.ReadFile(strings.TrimSpace(p.CAFile))
			if rerr != nil {
				return fmt.Errorf("config: bridge.peers[%d].ca_file: %w", i, rerr)
			}
			block, _ := pem.Decode(raw)
			if block == nil || block.Type != "CERTIFICATE" {
				return fmt.Errorf("config: bridge.peers[%d].ca_file must contain a PEM certificate", i)
			}
			if _, perr := x509.ParseCertificate(block.Bytes); perr != nil {
				return fmt.Errorf("config: bridge.peers[%d].ca_file: %w", i, perr)
			}
		}
		if len(p.AllowedDepts) == 0 {
			return fmt.Errorf("config: bridge.peers[%d].allowed_depts is required", i)
		}
		for _, d := range p.AllowedDepts {
			if strings.TrimSpace(d) == "" {
				return fmt.Errorf("config: bridge.peers[%d].allowed_depts contains empty entry", i)
			}
		}
		if !validSensitivity(p.MaxSensitivity) {
			return fmt.Errorf("config: bridge.peers[%d].max_sensitivity %q is invalid", i, p.MaxSensitivity)
		}
	}
	return c.validateBridgeFederation()
}
