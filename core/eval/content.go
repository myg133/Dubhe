package eval

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"agentos/core/config"
	"agentos/shared/sign"
)

func DigestContent(data []byte) string {
	return sign.DigestBytes(data)
}

func LoadAssetContent(uri string) ([]byte, error) {
	return LoadAssetContentInRoot(uri, "")
}

func LoadAssetContentInRoot(uri, root string) ([]byte, error) {
	raw := strings.TrimSpace(uri)
	if raw == "" {
		return nil, fmt.Errorf("asset content_uri is required")
	}
	if strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, "//") {
		return nil, fmt.Errorf("asset content_uri rejects UNC path")
	}
	path := raw
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("parse asset content_uri: %w", err)
		}
		if !strings.EqualFold(u.Scheme, "file") {
			return nil, fmt.Errorf("unsupported asset content scheme %q", u.Scheme)
		}
		if u.Host != "" && u.Host != "localhost" {
			return nil, fmt.Errorf("unsupported asset content host %q", u.Host)
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("asset content_uri rejects query or fragment")
		}
		p := u.Path
		if strings.HasPrefix(p, "//") || strings.HasPrefix(p, `\\`) {
			return nil, fmt.Errorf("asset content_uri rejects UNC path")
		}
		if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' &&
			((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) {
			p = p[1:]
		}
		if p == "" {
			return nil, fmt.Errorf("asset content_uri has empty path")
		}
		path = filepath.FromSlash(p)
	}
	if strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//") {
		return nil, fmt.Errorf("asset content_uri rejects UNC path")
	}
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, fmt.Errorf("asset content root is not configured")
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve asset content root: %w", err)
	}
	rootReal, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return nil, fmt.Errorf("asset content root unavailable: %w", err)
	}
	targetAbs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve asset content path: %w", err)
	}
	targetReal, err := filepath.EvalSymlinks(targetAbs)
	if err != nil {
		return nil, fmt.Errorf("asset content unavailable: %w", err)
	}
	rel, err := filepath.Rel(rootReal, targetReal)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, fmt.Errorf("asset content_uri escapes configured content root")
	}
	data, err := os.ReadFile(targetReal)
	if err != nil {
		return nil, fmt.Errorf("asset content unavailable: %w", err)
	}
	return data, nil
}

func ParsePolicyCandidate(raw []byte) (PolicyCandidate, error) {
	var doc PolicyCandidateDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return PolicyCandidate{}, fmt.Errorf("parse policy candidate: %w", err)
	}
	if doc.Enabled == nil {
		return PolicyCandidate{}, fmt.Errorf("policy candidate enabled is required")
	}
	perms := append([]string(nil), doc.RequesterScope...)
	perms = append(perms, doc.Permissions...)
	perms = dedupeStrings(perms)
	rules := config.PolicyRulesConfig{}
	if doc.PolicyRules != nil {
		rules = *doc.PolicyRules
		if len(rules.ForbiddenTools) == 0 {
			rules.ForbiddenTools = append([]string(nil), doc.ForbiddenTools...)
		}
		if rules.RequireApproval == nil {
			rules.RequireApproval = doc.RequireApproval
		}
		if len(rules.RequiredApprovals) == 0 {
			rules.RequiredApprovals = doc.RequiredApprovals
		}
		if rules.RequireBoundTools == nil {
			rules.RequireBoundTools = doc.RequireBoundTools
		}
	} else {
		rules.ForbiddenTools = append([]string(nil), doc.ForbiddenTools...)
		rules.RequireApproval = doc.RequireApproval
		rules.RequiredApprovals = doc.RequiredApprovals
		rules.RequireBoundTools = doc.RequireBoundTools
	}
	return PolicyCandidate{
		Enabled:        *doc.Enabled,
		Permissions:    perms,
		MaxSensitivity: strings.TrimSpace(doc.MaxSensitivity),
		ModelTier:      strings.TrimSpace(doc.ModelTier),
		ModelProfile:   strings.TrimSpace(doc.ModelProfile),
		Budget:         doc.Budget,
		Rules:          rules,
	}, nil
}

func ParseBudgetCandidate(raw []byte) (config.BudgetConfig, error) {
	var wrapper struct {
		Budget        *config.BudgetConfig `json:"budget"`
		MaxToolCalls  int32                `json:"max_tool_calls"`
		MaxWallTimeMs int64                `json:"max_wall_time_ms"`
		MaxTokens     int64                `json:"max_tokens"`
		MaxCostUsd    float64              `json:"max_cost_usd"`
		MaxWakeups    int32                `json:"max_wakeups"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return config.BudgetConfig{}, fmt.Errorf("parse budget candidate: %w", err)
	}
	if wrapper.Budget != nil {
		return *wrapper.Budget, nil
	}
	return config.BudgetConfig{
		MaxToolCalls: wrapper.MaxToolCalls, MaxWallTimeMs: wrapper.MaxWallTimeMs,
		MaxTokens: wrapper.MaxTokens, MaxCostUsd: wrapper.MaxCostUsd, MaxWakeups: wrapper.MaxWakeups,
	}, nil
}

func ParseModelCandidate(raw []byte) (string, string, error) {
	var doc struct {
		ModelProfile string `json:"model_profile"`
		ModelTier    string `json:"model_tier"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", "", fmt.Errorf("parse model candidate: %w", err)
	}
	profile := strings.TrimSpace(doc.ModelProfile)
	tier := strings.TrimSpace(doc.ModelTier)
	if profile == "" || tier == "" {
		return "", "", fmt.Errorf("model candidate requires model_profile and model_tier")
	}
	return profile, tier, nil
}
