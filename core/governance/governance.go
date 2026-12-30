package governance

import (
	"strings"
	"sync"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/federation"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const CoreActor = "agentos-core"

type Governance struct {
	cfg   *config.Config
	kp    *sign.KeyPair
	st    *store.Store
	audit *audit.Logger
	reg   *registry.Registry
	now   func() time.Time

	mu         sync.Mutex
	wakeups    map[string][]int64
	approvalMu sync.Mutex
	idrt       *IdentityRuntime

	approvalHookMu      sync.RWMutex
	approvalCreatedHook func(*ApprovalRecord)

	policyMu                sync.RWMutex
	policyRequireApproval   *bool
	policyRequiredApprovals map[string]int
	policyForbiddenTools    map[string]bool
	policyRulesByTrigger    map[string]config.PolicyRulesConfig
}

func New(cfg *config.Config, kp *sign.KeyPair, st *store.Store, au *audit.Logger, reg *registry.Registry) *Governance {
	return &Governance{
		cfg:                  cfg,
		kp:                   kp,
		st:                   st,
		audit:                au,
		reg:                  reg,
		now:                  time.Now,
		wakeups:              map[string][]int64{},
		policyRulesByTrigger: map[string]config.PolicyRulesConfig{},
	}
}

func (g *Governance) SetClock(fn func() time.Time) { g.now = fn }

func (g *Governance) SetTriggerPolicyRules(triggerID string, rules *config.PolicyRulesConfig) {
	triggerID = strings.TrimSpace(triggerID)
	if triggerID == "" {
		return
	}
	g.policyMu.Lock()
	defer g.policyMu.Unlock()
	if g.policyRulesByTrigger == nil {
		g.policyRulesByTrigger = map[string]config.PolicyRulesConfig{}
	}
	if rules == nil {
		delete(g.policyRulesByTrigger, triggerID)
		return
	}
	cp := config.PolicyRulesConfig{}
	if rules.RequireApproval != nil {
		v := *rules.RequireApproval
		cp.RequireApproval = &v
	}
	if rules.RequireBoundTools != nil {
		v := *rules.RequireBoundTools
		cp.RequireBoundTools = &v
	}
	if len(rules.ForbiddenTools) > 0 {
		cp.ForbiddenTools = append([]string(nil), rules.ForbiddenTools...)
	}
	if len(rules.RequiredApprovals) > 0 {
		cp.RequiredApprovals = map[string]int{}
		for k, v := range rules.RequiredApprovals {
			cp.RequiredApprovals[strings.ToUpper(strings.TrimSpace(k))] = v
		}
	}
	g.policyRulesByTrigger[triggerID] = cp
}

func (g *Governance) triggerRulesLocked(triggerID string) (config.PolicyRulesConfig, bool) {
	if triggerID != "" && g.policyRulesByTrigger != nil {
		if rules, ok := g.policyRulesByTrigger[triggerID]; ok {
			return rules, true
		}
	}
	if g.policyRequireApproval != nil || g.policyRequiredApprovals != nil || g.policyForbiddenTools != nil {
		rules := config.PolicyRulesConfig{
			RequireApproval:   g.policyRequireApproval,
			RequiredApprovals: map[string]int{},
			ForbiddenTools:    []string{},
		}
		for k, v := range g.policyRequiredApprovals {
			rules.RequiredApprovals[k] = v
		}
		for k := range g.policyForbiddenTools {
			rules.ForbiddenTools = append(rules.ForbiddenTools, k)
		}
		return rules, true
	}
	return config.PolicyRulesConfig{}, false
}

func (g *Governance) RequireBoundToolsFor(triggerID string) bool {
	g.policyMu.RLock()
	defer g.policyMu.RUnlock()
	rules, ok := g.triggerRulesLocked(strings.TrimSpace(triggerID))
	if ok && rules.RequireBoundTools != nil {
		return *rules.RequireBoundTools
	}
	return true
}

func (g *Governance) SetCandidatePolicy(requireApproval *bool, required map[string]int, forbidden []string) {
	g.policyMu.Lock()
	defer g.policyMu.Unlock()
	if requireApproval != nil {
		v := *requireApproval
		g.policyRequireApproval = &v
	} else {
		g.policyRequireApproval = nil
	}
	g.policyRequiredApprovals = map[string]int{}
	for k, v := range required {
		g.policyRequiredApprovals[strings.ToUpper(strings.TrimSpace(k))] = v
	}
	g.policyForbiddenTools = map[string]bool{}
	for _, t := range forbidden {
		if n := strings.TrimSpace(t); n != "" {
			g.policyForbiddenTools[n] = true
		}
	}
}

func (g *Governance) approvalNeedFor(triggerID string, se pb.ToolContract_SideEffect) int {
	if se == pb.ToolContract_READ_ONLY {
		return 0
	}
	g.policyMu.RLock()
	defer g.policyMu.RUnlock()
	rules, ok := g.triggerRulesLocked(strings.TrimSpace(triggerID))
	if ok {
		if rules.RequireApproval != nil && !*rules.RequireApproval {
			return 0
		}
		if v, found := rules.RequiredApprovals[se.String()]; found {
			if v < 0 {
				return 0
			}
			return v
		}
	}
	return RequiredApprovals(se)
}

func (g *Governance) forbiddenByPolicyFor(triggerID, name string) bool {
	g.policyMu.RLock()
	defer g.policyMu.RUnlock()
	rules, ok := g.triggerRulesLocked(strings.TrimSpace(triggerID))
	if !ok {
		return false
	}
	for _, t := range rules.ForbiddenTools {
		if strings.TrimSpace(t) == name {
			return true
		}
	}
	return false
}

func (g *Governance) Now() time.Time { return g.now() }

func (g *Governance) TouchpointQuarantined(tpID string) bool {
	if g == nil || g.reg == nil || tpID == "" {
		return false
	}
	return g.reg.IsQuarantined(tpID)
}

func (g *Governance) TouchpointQuarantineReason(tpID string) string {
	if g == nil || g.reg == nil || tpID == "" {
		return ""
	}
	if st, ok := g.reg.Quarantine(tpID); ok {
		return st.Reason
	}
	return ""
}

func (g *Governance) KeyPair() *sign.KeyPair { return g.kp }

type ApprovalRequirement struct {
	ToolName          string
	ArgsDigest        string
	IdempotencyKey    string
	SideEffect        string
	RequiredApprovals int
	Risk              string
	Summary           string
	Rollback          string
	CorrelationID     string                    `json:"-"`
	OriginTaskRef     *federation.OriginTaskRef `json:"-"`
	ExecutionMode     string                    `json:"execution_mode,omitempty"`
	BoundedSummary    string                    `json:"bounded_summary,omitempty"`
	SamplingRate      float64                   `json:"sampling_rate,omitempty"`
	S3Excluded        bool                      `json:"s3_excluded,omitempty"`
}
