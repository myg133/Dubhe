package config

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const DefaultCallbackChallengeTTLMs = 60000
const DefaultCallbackSubscriptionTTLMs = 86400000
const DefaultCallbackMaxAttempts = 8

type CallbackPushConfig struct {
	Enabled                    bool     `json:"enabled"`
	AllowedHosts               []string `json:"allowed_hosts"`
	AllowedPrivateHosts        []string `json:"allowed_private_hosts"`
	AllowPrivate               bool     `json:"allow_private"`
	AllowedPorts               []int    `json:"allowed_ports"`
	CAFile                     string   `json:"ca_file"`
	SecretKeyFile              string   `json:"secret_key_file"`
	ChallengeTTLMs             int64    `json:"challenge_ttl_ms"`
	SubscriptionTTLMs          int64    `json:"subscription_ttl_ms"`
	ConnectTimeoutMs           int64    `json:"connect_timeout_ms"`
	RequestTimeoutMs           int64    `json:"request_timeout_ms"`
	MaxAttempts                int      `json:"max_attempts"`
	BackoffBaseMs              int64    `json:"backoff_base_ms"`
	BackoffMaxMs               int64    `json:"backoff_max_ms"`
	TimestampWindowMs          int64    `json:"timestamp_window_ms"`
	MaxQueueDepth              int      `json:"max_queue_depth"`
	MaxQueueAgeMs              int64    `json:"max_queue_age_ms"`
	RateLimitPerMin            int      `json:"rate_limit_per_min"`
	GlobalRateLimitPerMin      int      `json:"global_rate_limit_per_min"`
	MaxInFlight                int      `json:"max_in_flight"`
	MaxInFlightGlobal          int      `json:"max_in_flight_global"`
	MaxSubscriptionsPerSubject int      `json:"max_subscriptions_per_subject"`
	ChallengeRateLimitPer10Min int      `json:"challenge_rate_limit_per_10min"`
	MaxBodyBytes               int      `json:"max_body_bytes"`
}

func (c *Config) applyCallbackPushDefaults() {
	cb := &c.Security.CallbackPush
	applyCallbackNetworkDefaults(cb, c.DataDir)
	applyCallbackDeliveryDefaults(cb)
}

func applyCallbackNetworkDefaults(cb *CallbackPushConfig, dataDir string) {
	if len(cb.AllowedPorts) == 0 {
		cb.AllowedPorts = []int{443}
	}
	if strings.TrimSpace(cb.SecretKeyFile) == "" && strings.TrimSpace(dataDir) != "" {
		cb.SecretKeyFile = filepath.Join(dataDir, "callback-push.key")
	}
	if cb.ChallengeTTLMs == 0 {
		cb.ChallengeTTLMs = DefaultCallbackChallengeTTLMs
	}
	if cb.SubscriptionTTLMs == 0 {
		cb.SubscriptionTTLMs = DefaultCallbackSubscriptionTTLMs
	}
	if cb.ConnectTimeoutMs == 0 {
		cb.ConnectTimeoutMs = 2000
	}
	if cb.RequestTimeoutMs == 0 {
		cb.RequestTimeoutMs = 5000
	}
	if cb.TimestampWindowMs == 0 {
		cb.TimestampWindowMs = 300000
	}
	if cb.MaxQueueAgeMs == 0 {
		cb.MaxQueueAgeMs = 86400000
	}
	if cb.MaxBodyBytes == 0 {
		cb.MaxBodyBytes = 262144
	}
}

func applyCallbackDeliveryDefaults(cb *CallbackPushConfig) {
	if cb.MaxAttempts == 0 {
		cb.MaxAttempts = DefaultCallbackMaxAttempts
	}
	if cb.BackoffBaseMs == 0 {
		cb.BackoffBaseMs = 1000
	}
	if cb.BackoffMaxMs == 0 {
		cb.BackoffMaxMs = 300000
	}
	if cb.MaxQueueDepth == 0 {
		cb.MaxQueueDepth = 512
	}
	if cb.RateLimitPerMin == 0 {
		cb.RateLimitPerMin = 60
	}
	if cb.GlobalRateLimitPerMin == 0 {
		cb.GlobalRateLimitPerMin = 600
	}
	if cb.MaxInFlight == 0 {
		cb.MaxInFlight = 1
	}
	if cb.MaxInFlightGlobal == 0 {
		cb.MaxInFlightGlobal = 16
	}
	if cb.MaxSubscriptionsPerSubject == 0 {
		cb.MaxSubscriptionsPerSubject = 4
	}
	if cb.ChallengeRateLimitPer10Min == 0 {
		cb.ChallengeRateLimitPer10Min = 5
	}
}

func (c *Config) validateCallbackPush() error {
	cb := c.Security.CallbackPush
	if err := validateCallbackTimings(cb); err != nil {
		return err
	}
	if err := validateCallbackLimits(cb); err != nil {
		return err
	}
	if err := validateCallbackLists(cb); err != nil {
		return err
	}
	if cb.Enabled && strings.TrimSpace(c.NorthboundListen) == "" {
		return fmt.Errorf("config: security.callback_push.enabled requires northbound_listen")
	}
	if strings.TrimSpace(cb.CAFile) != "" {
		if err := validateCallbackCAFile(strings.TrimSpace(cb.CAFile)); err != nil {
			return fmt.Errorf("config: security.callback_push.ca_file: %w", err)
		}
	}
	return nil
}

func validateCallbackTimings(cb CallbackPushConfig) error {
	if cb.ChallengeTTLMs < 5000 || cb.ChallengeTTLMs > 600000 {
		return fmt.Errorf("config: security.callback_push.challenge_ttl_ms must be within [5000,600000]")
	}
	if cb.SubscriptionTTLMs <= 0 {
		return fmt.Errorf("config: security.callback_push.subscription_ttl_ms must be > 0")
	}
	if cb.ConnectTimeoutMs <= 0 || cb.RequestTimeoutMs <= 0 || cb.RequestTimeoutMs < cb.ConnectTimeoutMs {
		return fmt.Errorf("config: security.callback_push timeouts must be > 0 and request_timeout_ms >= connect_timeout_ms")
	}
	if cb.BackoffBaseMs <= 0 || cb.BackoffMaxMs < cb.BackoffBaseMs {
		return fmt.Errorf("config: security.callback_push backoff settings invalid")
	}
	if cb.TimestampWindowMs <= 0 {
		return fmt.Errorf("config: security.callback_push.timestamp_window_ms must be > 0")
	}
	return nil
}

func validateCallbackLimits(cb CallbackPushConfig) error {
	if cb.MaxAttempts < 1 || cb.MaxAttempts > 100 {
		return fmt.Errorf("config: security.callback_push.max_attempts must be within [1,100]")
	}
	if cb.MaxQueueDepth <= 0 || cb.MaxQueueAgeMs <= 0 {
		return fmt.Errorf("config: security.callback_push queue settings must be > 0")
	}
	if cb.RateLimitPerMin <= 0 || cb.GlobalRateLimitPerMin <= 0 {
		return fmt.Errorf("config: security.callback_push rate limits must be > 0")
	}
	if cb.MaxInFlight < 1 || cb.MaxInFlight > 4 {
		return fmt.Errorf("config: security.callback_push.max_in_flight must be within [1,4]")
	}
	if cb.MaxInFlightGlobal < cb.MaxInFlight {
		return fmt.Errorf("config: security.callback_push.max_in_flight_global must be >= max_in_flight")
	}
	if cb.MaxSubscriptionsPerSubject <= 0 {
		return fmt.Errorf("config: security.callback_push.max_subscriptions_per_subject must be > 0")
	}
	if cb.ChallengeRateLimitPer10Min <= 0 {
		return fmt.Errorf("config: security.callback_push.challenge_rate_limit_per_10min must be > 0")
	}
	if cb.MaxBodyBytes <= 0 {
		return fmt.Errorf("config: security.callback_push.max_body_bytes must be > 0")
	}
	return nil
}

func validateCallbackLists(cb CallbackPushConfig) error {
	if len(cb.AllowedPorts) == 0 {
		return fmt.Errorf("config: security.callback_push.allowed_ports must not be empty")
	}
	seenPort := map[int]bool{}
	for _, p := range cb.AllowedPorts {
		if p < 1 || p > 65535 {
			return fmt.Errorf("config: security.callback_push.allowed_ports entry %d invalid", p)
		}
		if seenPort[p] {
			return fmt.Errorf("config: security.callback_push.allowed_ports duplicate %d", p)
		}
		seenPort[p] = true
	}
	for _, h := range cb.AllowedHosts {
		if err := validateCallbackHostEntry(h); err != nil {
			return fmt.Errorf("config: security.callback_push.allowed_hosts: %w", err)
		}
	}
	for _, h := range cb.AllowedPrivateHosts {
		if err := validateCallbackHostEntry(h); err != nil {
			return fmt.Errorf("config: security.callback_push.allowed_private_hosts: %w", err)
		}
	}
	if cb.AllowPrivate && len(cb.AllowedPrivateHosts) == 0 {
		return fmt.Errorf("config: security.callback_push.allow_private requires allowed_private_hosts")
	}
	return nil
}

func validateCallbackCAFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	found := false
	for len(raw) > 0 {
		block, rest := pem.Decode(raw)
		if block == nil {
			break
		}
		raw = rest
		if block.Type != "CERTIFICATE" {
			continue
		}
		if _, perr := x509.ParseCertificate(block.Bytes); perr != nil {
			return perr
		}
		found = true
	}
	if !found {
		return fmt.Errorf("no PEM certificate found")
	}
	return nil
}

func validateCallbackHostEntry(entry string) error {
	raw := strings.TrimSpace(entry)
	if raw == "" || raw != entry {
		return fmt.Errorf("entry %q is empty or has surrounding whitespace", entry)
	}
	if len(raw) > 255 {
		return fmt.Errorf("entry %q is too long", entry)
	}
	for _, bad := range []string{"://", "/", "\\", "*", "?", "#", "@", " "} {
		if strings.Contains(raw, bad) {
			return fmt.Errorf("entry %q contains forbidden characters", entry)
		}
	}
	host, port, err := splitCallbackHostEntry(raw)
	if err != nil {
		return fmt.Errorf("entry %q: %w", entry, err)
	}
	if port != "" {
		n, perr := strconv.Atoi(port)
		if perr != nil || n < 1 || n > 65535 {
			return fmt.Errorf("entry %q has invalid port", entry)
		}
	}
	if !validCallbackHostName(host) {
		return fmt.Errorf("entry %q has invalid host", entry)
	}
	return nil
}

func splitCallbackHostEntry(raw string) (string, string, error) {
	if strings.HasPrefix(raw, "[") {
		idx := strings.Index(raw, "]")
		if idx <= 1 {
			return "", "", fmt.Errorf("invalid bracketed host")
		}
		host := raw[1:idx]
		rest := raw[idx+1:]
		if rest == "" {
			return host, "", nil
		}
		if !strings.HasPrefix(rest, ":") || len(rest) == 1 {
			return "", "", fmt.Errorf("invalid bracketed host suffix")
		}
		return host, rest[1:], nil
	}
	count := strings.Count(raw, ":")
	if count == 0 {
		return raw, "", nil
	}
	if count > 1 {
		return "", "", fmt.Errorf("ambiguous host")
	}
	parts := strings.SplitN(raw, ":", 2)
	if parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("invalid host:port")
	}
	return parts[0], parts[1], nil
}

func validHostLabel(l string) bool {
	if l == "" || len(l) > 63 || strings.HasPrefix(l, "-") || strings.HasSuffix(l, "-") {
		return false
	}
	for i := 0; i < len(l); i++ {
		ch := l[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' {
			continue
		}
		return false
	}
	return true
}

func hostLooksNumeric(host string) bool {
	hasDigit := false
	for i := 0; i < len(host); i++ {
		ch := host[i]
		if ch >= '0' && ch <= '9' {
			hasDigit = true
			continue
		}
		if ch == '.' {
			continue
		}
		return false
	}
	return hasDigit
}

func validCallbackHostName(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	lower := strings.ToLower(host)
	if strings.HasPrefix(lower, ".") || strings.HasSuffix(lower, ".") {
		return false
	}
	for _, l := range strings.Split(lower, ".") {
		if !validHostLabel(l) {
			return false
		}
	}
	return !hostLooksNumeric(lower)
}
