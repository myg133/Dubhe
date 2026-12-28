package governance

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/obs"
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

type EstopRecord struct {
	Scope       string `json:"scope"`
	Target      string `json:"target,omitempty"`
	Actor       string `json:"actor"`
	Reason      string `json:"reason"`
	EngagedAtMs int64  `json:"engaged_at_ms"`
}

func estopKey(scope, target string) string {
	switch scope {
	case "global":
		return "global"
	case "touchpoint", "task":
		return scope + ":" + target
	default:
		return scope + ":" + target
	}
}

func (g *Governance) EngageEstop(scope, target, actor, reason string) error {
	if scope != "global" && scope != "dept" && scope != "touchpoint" && scope != "task" {
		return fmt.Errorf("invalid estop scope %q", scope)
	}
	if scope != "global" && target == "" {
		return fmt.Errorf("estop scope %s requires target", scope)
	}
	_, err := g.audit.Append(audit.Record{
		EventType:   audit.TypeEstop,
		RequesterID: actor,
		Principal:   &audit.Principal{UserID: actor, AgentID: "star-core"},
		Decision:    "engaged",
		Detail:      fmt.Sprintf("scope=%s target=%s reason=%s", scope, target, reason),
	})
	if err != nil {
		return err
	}
	rec := EstopRecord{Scope: scope, Target: target, Actor: actor, Reason: reason, EngagedAtMs: g.now().UnixMilli()}
	err = g.st.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BEstop)), estopKey(scope, target), rec)
	})
	if err == nil {
		obs.Default().Counter("agentos.estop.events", map[string]string{"action": "engaged", "scope": scope}, 1)
		obs.Default().Log("info", "core.governance", "estop_engaged", map[string]any{"scope": scope, "actor": actor})
	}
	return err
}

func (g *Governance) ReleaseEstop(scope, target, actor string) error {
	key := estopKey(scope, target)
	err := g.st.View(func(tx *store.Tx) error {
		if tx.Bucket([]byte(store.BEstop)).Get([]byte(key)) == nil {
			return fmt.Errorf("estop %s not engaged", key)
		}
		return nil
	})
	if err != nil {
		return err
	}
	_, err = g.audit.Append(audit.Record{
		EventType:   audit.TypeEstop,
		RequesterID: actor,
		Principal:   &audit.Principal{UserID: actor, AgentID: "star-core"},
		Decision:    "released",
		Detail:      fmt.Sprintf("scope=%s target=%s", scope, target),
	})
	if err != nil {
		return err
	}
	obs.Default().Counter("agentos.estop.events", map[string]string{"action": "released", "scope": scope}, 1)
	return g.st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BEstop)).Delete([]byte(key))
	})
}

func (g *Governance) EstopState() ([]EstopRecord, error) {
	var out []EstopRecord
	err := g.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BEstop)).ForEach(func(k, v []byte) error {
			var r EstopRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return err
			}
			out = append(out, r)
			return nil
		})
	})
	return out, err
}

func (g *Governance) EstopBlocking(touchpointID, taskID string) (bool, string) {
	recs, err := g.EstopState()
	if err != nil {

		return true, "estop_state_unreadable"
	}
	for _, r := range recs {
		switch r.Scope {
		case "global":
			return true, "global_estop: " + r.Reason
		case "touchpoint":
			if touchpointID != "" && r.Target == touchpointID {
				return true, "touchpoint_estop: " + r.Target
			}
		case "task":
			if taskID != "" && r.Target == taskID {
				return true, "task_estop: " + r.Target
			}
		}
	}
	return false, ""
}

func (g *Governance) EstopBlockingDept(deptID string) (bool, string) {
	recs, err := g.EstopState()
	if err != nil {
		return true, "estop_state_unreadable"
	}
	for _, r := range recs {
		if r.Scope == "dept" && deptID != "" && r.Target == deptID {
			return true, "dept_estop: " + r.Target
		}
	}
	return false, ""
}

type takeoverRecord struct {
	Scope  string `json:"scope"`
	Target string `json:"target"`
	Actor  string `json:"actor"`
	Reason string `json:"reason,omitempty"`
	AtMs   int64  `json:"at_ms"`
}

func (g *Governance) TakeoverState() ([]takeoverRecord, error) {
	var out []takeoverRecord
	err := g.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).ForEach(func(k, v []byte) error {
			if !strings.HasPrefix(string(k), "takeover:") {
				return nil
			}
			var r takeoverRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return err
			}
			out = append(out, r)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		return out[i].Target < out[j].Target
	})
	return out, nil
}

func (g *Governance) TakeoverBlocking(touchpointID, taskID string) (bool, string) {
	recs, err := g.TakeoverState()
	if err != nil {
		return true, "takeover_state_unreadable"
	}
	for _, r := range recs {
		switch r.Scope {
		case "task":
			if taskID != "" && r.Target == taskID {
				return true, "task_takeover: " + r.Target
			}
		case "touchpoint":
			if touchpointID != "" && r.Target == touchpointID {
				return true, "touchpoint_takeover: " + r.Target
			}
		}
	}
	return false, ""
}

func (g *Governance) AllowWakeup(key string, perMinute int) bool {
	if perMinute <= 0 {
		return true
	}
	ok, _ := g.AllowWakeupLayers("", "", key, perMinute, 0)
	return ok
}

type quotaCounter struct {
	key   string
	limit int
}

func (g *Governance) WakeupTotalCount(triggerID string) (int, error) {
	triggerID = strings.TrimSpace(triggerID)
	if triggerID == "" {
		return 0, nil
	}
	var cur uint64
	err := g.st.View(func(tx *store.Tx) error {
		cur = store.DecodeBE64(tx.Bucket([]byte(store.BQuota)).Get([]byte("trigger:" + triggerID + ":total")))
		return nil
	})
	if err != nil {
		return 0, err
	}
	return int(cur), nil
}

func (g *Governance) AllowWakeupLayers(deptID, source, triggerID string, perMinute int, maxWakeups int32) (bool, string) {
	if perMinute <= 0 && maxWakeups <= 0 &&
		g.cfg.Quota.Dept.PerMin == 0 && g.cfg.Quota.Dept.PerHour == 0 && g.cfg.Quota.Dept.PerDay == 0 &&
		g.cfg.Quota.Source.PerMin == 0 && g.cfg.Quota.Source.PerHour == 0 && g.cfg.Quota.Source.PerDay == 0 &&
		g.cfg.Quota.Trigger.PerMin == 0 && g.cfg.Quota.Trigger.PerHour == 0 && g.cfg.Quota.Trigger.PerDay == 0 {
		return true, ""
	}
	nowMs := g.now().UnixMilli()
	minute := nowMs / 60_000
	hour := nowMs / 3_600_000
	day := nowMs / 86_400_000
	merged := map[string]int{}
	add := func(key string, limit int) {
		if limit <= 0 || key == "" {
			return
		}
		if cur, ok := merged[key]; !ok || limit < cur {
			merged[key] = limit
		}
	}
	windowKeys := func(layer, id string, q config.WindowQuota, includeLegacyMin bool) {
		if id == "" {
			return
		}
		pm := q.PerMin
		if includeLegacyMin && perMinute > 0 {
			if pm == 0 || perMinute < pm {
				pm = perMinute
			}
		}
		add(layer+":"+id+":min:"+strconv.FormatInt(minute, 10), pm)
		add(layer+":"+id+":hour:"+strconv.FormatInt(hour, 10), q.PerHour)
		add(layer+":"+id+":day:"+strconv.FormatInt(day, 10), q.PerDay)
	}
	if triggerID != "" {
		windowKeys("trigger", triggerID, g.cfg.Quota.Trigger, true)
	} else if perMinute > 0 {
		add("trigger:"+":min:"+strconv.FormatInt(minute, 10), 0)
	}
	if deptID != "" {
		windowKeys("dept", deptID, g.cfg.Quota.Dept, false)
	}
	if source != "" {
		windowKeys("source", source, g.cfg.Quota.Source, false)
	}
	counters := make([]quotaCounter, 0, len(merged))
	for k, lim := range merged {
		counters = append(counters, quotaCounter{key: k, limit: lim})
	}
	sort.Slice(counters, func(i, j int) bool { return counters[i].key < counters[j].key })
	totalKey := "trigger:" + triggerID + ":total"
	allowed := false
	reason := ""
	err := g.st.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BQuota))
		for _, c := range counters {
			cur := store.DecodeBE64(b.Get([]byte(c.key)))
			if cur >= uint64(c.limit) {
				reason = "quota_exceeded"
				return nil
			}
		}
		if maxWakeups > 0 {
			cur := store.DecodeBE64(b.Get([]byte(totalKey)))
			if cur >= uint64(maxWakeups) {
				reason = "max_wakeups_exhausted"
				return nil
			}
		}
		for _, c := range counters {
			cur := store.DecodeBE64(b.Get([]byte(c.key)))
			if err := b.Put([]byte(c.key), quotaBe64(cur+1)); err != nil {
				return err
			}
		}
		if maxWakeups > 0 {
			cur := store.DecodeBE64(b.Get([]byte(totalKey)))
			if err := b.Put([]byte(totalKey), quotaBe64(cur+1)); err != nil {
				return err
			}
		}
		allowed = true
		return nil
	})
	if err != nil {
		return false, "quota_store_error"
	}
	return allowed, reason
}

func quotaBe64(v uint64) []byte {
	b := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		b[i] = byte(v)
		v >>= 8
	}
	return b
}

func PermissionSatisfied(scope []string, required []string) bool {
	has := func(p string) bool {
		for _, s := range scope {
			if s == p || s == "*" {
				return true
			}
		}
		return false
	}
	if len(required) == 0 {
		return has("*")
	}
	for _, r := range required {
		if !has(r) {
			return false
		}
	}
	return true
}

func SensitivityAllowed(maxSensitivity string, required string) bool {
	mr, ok1 := sensitivityRank(maxSensitivity)
	rr, ok2 := sensitivityRank(required)
	if !ok1 || !ok2 {
		return false
	}
	return rr <= mr
}

func sensitivityRank(v string) (int, bool) {
	s := strings.ToUpper(strings.TrimSpace(v))
	if !strings.HasPrefix(s, "S") {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(s, "S"))
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

type TokenClaims struct {
	Subject        string
	DeptID         string
	Scope          []string
	MaxSensitivity string
	TaskID         string
	RunID          string
	TouchpointID   string
	TTLMs          int64
	TokenID        string
	ActChain       []string
}

func (g *Governance) IssueRequesterToken(c TokenClaims) (*pb.RequesterToken, error) {
	if c.Subject == "" || c.TouchpointID == "" {
		return nil, errors.New("token requires subject and audience")
	}
	ttl := c.TTLMs
	if ttl <= 0 {
		ttl = g.cfg.Command.TokenTTLMs
	}
	if capMs := g.cfg.EffectiveTokenTTLMaxMs(); capMs > 0 && ttl > capMs {
		ttl = capMs
	}
	now := g.now().UnixMilli()
	tokenID := c.TokenID
	if tokenID == "" {
		tokenID = uuid.NewString()
	}
	tok := &pb.RequesterToken{
		TokenId:        tokenID,
		Sub:            c.Subject,
		Act:            CoreActor,
		DeptId:         c.DeptID,
		Scope:          append([]string(nil), c.Scope...),
		Audience:       c.TouchpointID,
		IssuedAtMs:     now,
		ExpiresAtMs:    now + ttl,
		TaskId:         c.TaskID,
		RunId:          c.RunID,
		MaxSensitivity: c.MaxSensitivity,
	}
	if err := sign.SignToken(g.kp, tok); err != nil {
		return nil, err
	}
	return tok, nil
}

type ApprovalRequirement struct {
	ToolName          string
	ArgsDigest        string
	IdempotencyKey    string
	SideEffect        string
	RequiredApprovals int
	Risk              string
	Summary           string
	Rollback          string
}

type StepInput struct {
	TriggerID       string
	TaskID          string
	RunID           string
	StepID          string
	TouchpointID    string
	ToolName        string
	Params          []byte
	Requester       string
	DeptID          string
	RequesterScope  []string
	MaxSensitivity  string
	Approval        *pb.ApprovalCredential
	Budget          config.BudgetConfig
	UsedToolCalls   int32
	TaskStartedAtMs int64
	PolicyVersion   string
	TraceID         string
	UsedTokens      int64
	UsedCostUsd     float64
}

type StepPlan struct {
	Profiles            string
	Tool                *pb.ToolContract
	TouchpointID        string
	ArgsDigest          string
	IdempotencyKey      string
	NeedsApproval       bool
	ApprovalRequirement *ApprovalRequirement
	ApprovalValid       bool
	Approvers           []string
}

func RequiredApprovals(se pb.ToolContract_SideEffect) int {
	switch se {
	case pb.ToolContract_READ_ONLY:
		return 0
	case pb.ToolContract_IRREVERSIBLE_WRITE:
		return 2
	default:
		return 1
	}
}

func IdempotencyKey(taskID, runID, stepID string) string {
	return sign.DigestBytes([]byte("idem|" + taskID + "|" + runID + "|" + stepID))
}

func canonicalParams(raw []byte) []byte {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return []byte("{}")
	}
	return raw
}

func (g *Governance) PrepareStep(in StepInput) (*StepPlan, error) {
	return g.prepareStep(in, false, false)
}

func (g *Governance) PrepareCompensation(in StepInput) (*StepPlan, error) {
	return g.prepareStep(in, true, true)
}

func (g *Governance) prepareStep(in StepInput, skipApprovalRequirement bool, skipBudget bool) (*StepPlan, error) {
	if blocked, why := g.EstopBlocking(in.TouchpointID, in.TaskID); blocked {
		return nil, &GateError{Code: "estop_active", Message: why}
	}
	if blocked, why := g.EstopBlockingDept(in.DeptID); blocked {
		return nil, &GateError{Code: "estop_active", Message: why}
	}
	if blocked, why := g.TakeoverBlocking(in.TouchpointID, in.TaskID); blocked {
		return nil, &GateError{Code: "takeover_active", Message: why}
	}
	if g.reg != nil && g.reg.IsQuarantined(in.TouchpointID) {
		return nil, &GateError{Code: "touchpoint_quarantined", Message: "touchpoint quarantined: " + in.TouchpointID}
	}
	owner, tool, ok := g.reg.FindToolOn(in.TouchpointID, in.ToolName)
	if !ok {
		obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "unknown_tool"}, 1)
		return nil, &GateError{Code: "unknown_tool", Message: "tool not registered: " + in.ToolName}
	}
	if in.TouchpointID != "" && owner != in.TouchpointID {
		obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "tool_touchpoint_mismatch"}, 1)
		return nil, &GateError{Code: "tool_touchpoint_mismatch", Message: fmt.Sprintf("tool %s belongs to touchpoint %s, not %s", in.ToolName, owner, in.TouchpointID)}
	}
	if g.reg != nil && g.reg.IsQuarantined(owner) {
		return nil, &GateError{Code: "touchpoint_quarantined", Message: "touchpoint quarantined: " + owner}
	}
	if g.forbiddenByPolicyFor(in.TriggerID, tool.Name) {
		obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "policy_forbidden"}, 1)
		return nil, &GateError{Code: "policy_forbidden", Message: "tool forbidden by trigger policy: " + tool.Name}
	}
	if !PermissionSatisfied(in.RequesterScope, tool.Permissions) {
		obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "permission_denied"}, 1)
		return nil, &GateError{Code: "permission_denied", Message: fmt.Sprintf("requester %s lacks permission for %s", in.Requester, in.ToolName)}
	}
	if !SensitivityAllowed(in.MaxSensitivity, tool.Sensitivity) {
		obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "sensitivity_exceeded"}, 1)
		return nil, &GateError{Code: "sensitivity_exceeded", Message: fmt.Sprintf("tool sensitivity %s exceeds requester ceiling %s", tool.Sensitivity, in.MaxSensitivity)}
	}
	if !skipBudget {
		if err := g.CheckBudget(in.Budget, in.UsedToolCalls, in.TaskStartedAtMs); err != nil {
			obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "budget_exceeded"}, 1)
			return nil, &GateError{Code: "budget_exceeded", Message: err.Error()}
		}
		if err := g.CheckUsageBudget(in.Budget, in.UsedTokens, in.UsedCostUsd); err != nil {
			obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "budget_exceeded"}, 1)
			return nil, &GateError{Code: "budget_exceeded", Message: err.Error()}
		}
	}
	params := canonicalParams(in.Params)
	argsDigest, err := sign.DigestJSON(params)
	if err != nil {
		return nil, &GateError{Code: "invalid_params", Message: err.Error()}
	}
	idem := IdempotencyKey(in.TaskID, in.RunID, in.StepID)
	plan := &StepPlan{
		Profiles:       in.ToolName,
		Tool:           tool,
		TouchpointID:   owner,
		ArgsDigest:     argsDigest,
		IdempotencyKey: idem,
	}
	need := g.approvalNeedFor(in.TriggerID, tool.SideEffect)
	if need == 0 || skipApprovalRequirement {
		return plan, nil
	}
	if in.Approval == nil {
		plan.NeedsApproval = true
		plan.ApprovalRequirement = &ApprovalRequirement{
			ToolName:          tool.Name,
			ArgsDigest:        argsDigest,
			IdempotencyKey:    idem,
			SideEffect:        tool.SideEffect.String(),
			RequiredApprovals: need,
			Risk:              riskLabel(tool.SideEffect),
			Summary:           approvalSummary(tool, in.Requester, params),
			Rollback:          tool.Rollback,
		}
		return plan, nil
	}
	if err := g.ValidateApprovalCredential(in.Approval, in.TaskID, in.RunID, in.StepID, tool.Name, argsDigest, idem, need); err != nil {
		obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "approval_invalid"}, 1)
		return nil, &GateError{Code: "approval_invalid", Message: err.Error()}
	}
	plan.ApprovalValid = true
	plan.Approvers = append([]string(nil), in.Approval.Approvers...)
	return plan, nil
}

func (g *Governance) AuthorizeForPep(in StepInput) (*pb.RequesterToken, *StepPlan, error) {
	plan, err := g.prepareStep(in, true, false)
	if err != nil {
		return nil, nil, err
	}
	if in.Approval != nil {
		need := g.approvalNeedFor(in.TriggerID, plan.Tool.SideEffect)
		if need > 0 {
			if err := g.ValidateApprovalCredential(in.Approval, in.TaskID, in.RunID, in.StepID, plan.Tool.Name, plan.ArgsDigest, plan.IdempotencyKey, need); err != nil {
				return nil, nil, &GateError{Code: "approval_invalid", Message: err.Error()}
			}
			plan.ApprovalValid = true
			plan.Approvers = append([]string(nil), in.Approval.Approvers...)
		}
	}
	tok, err := g.IssueRequesterToken(TokenClaims{
		Subject:        in.Requester,
		DeptID:         in.DeptID,
		Scope:          in.RequesterScope,
		MaxSensitivity: in.MaxSensitivity,
		TaskID:         in.TaskID,
		RunID:          in.RunID,
		TouchpointID:   plan.TouchpointID,
	})
	if err != nil {
		return nil, nil, err
	}
	return tok, plan, nil
}

func (g *Governance) AuthorizeCommand(in StepInput) (*pb.RequesterToken, *pb.ApprovalCredential, *StepPlan, error) {
	plan, err := g.PrepareStep(in)
	if err != nil {
		return nil, nil, nil, err
	}
	if plan.NeedsApproval {
		return nil, nil, nil, &GateError{Code: "approval_required", Message: "write operation requires approval credential before dispatch"}
	}
	tok, err := g.IssueRequesterToken(TokenClaims{
		Subject:        in.Requester,
		DeptID:         in.DeptID,
		Scope:          in.RequesterScope,
		MaxSensitivity: in.MaxSensitivity,
		TaskID:         in.TaskID,
		RunID:          in.RunID,
		TouchpointID:   plan.TouchpointID,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	var cred *pb.ApprovalCredential
	if plan.ApprovalValid {
		cred = in.Approval
	}
	return tok, cred, plan, nil
}

func (g *Governance) ValidateApprovalCredential(cred *pb.ApprovalCredential, taskID, runID, stepID, toolName, argsDigest, idemKey string, requiredApprovers int) error {
	if cred == nil {
		return errors.New("missing approval credential")
	}
	if err := sign.VerifyApprovalCredential(g.kp.Public, cred); err != nil {
		return errors.New("approval credential signature invalid")
	}
	if cred.ToolName != toolName || cred.ArgsDigest != argsDigest || cred.IdempotencyKey != idemKey ||
		cred.TaskId != taskID || cred.RunId != runID || cred.StepId != stepID {
		return errors.New("approval credential binding mismatch (tool/args/idempotency/task/run/step)")
	}
	if g.now().UnixMilli() >= cred.ExpiresAtMs {
		return errors.New("approval credential expired")
	}
	distinct := map[string]bool{}
	for _, a := range cred.Approvers {
		if strings.TrimSpace(a) != "" {
			distinct[a] = true
		}
	}
	if len(distinct) < requiredApprovers {
		return fmt.Errorf("approval requires %d distinct approvers, got %d", requiredApprovers, len(distinct))
	}
	return nil
}

func riskLabel(se pb.ToolContract_SideEffect) string {
	switch se {
	case pb.ToolContract_IRREVERSIBLE_WRITE:
		return "irreversible_write"
	case pb.ToolContract_REVERSIBLE_WRITE:
		return "reversible_write"
	default:
		return "read_only"
	}
}

func approvalSummary(tool *pb.ToolContract, requester string, params []byte) string {
	return fmt.Sprintf("请求人 %s 请求执行 %s（%s）；副作用类别 %s；回滚方式：%s；参数：%s",
		requester, tool.Name, tool.Description, riskLabel(tool.SideEffect), tool.Rollback, string(params))
}

type GateError struct {
	Code    string
	Message string
}

func (e *GateError) Error() string { return e.Code + ": " + e.Message }

func IsGateCode(err error, code string) (*GateError, bool) {
	var ge *GateError
	if errors.As(err, &ge) && ge.Code == code {
		return ge, true
	}
	return nil, false
}
