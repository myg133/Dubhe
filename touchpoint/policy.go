package touchpoint

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	pb "agentos/var/gen/proto/touchpoint/v1"
)

type localCondition struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value any    `json:"value"`
}

type localFilterSpec struct {
	Conditions []localCondition `json:"conditions"`
	Prefilter  bool             `json:"prefilter"`
}

func parseFilterSpec(raw string) localFilterSpec {
	var spec localFilterSpec
	if strings.TrimSpace(raw) == "" {
		return spec
	}
	_ = json.Unmarshal([]byte(raw), &spec)
	return spec
}

func (t *Touchpoint) applyTriggerPolicyUpdate(u *pb.TriggerPolicyUpdate) {
	if u == nil || u.TriggerId == "" {
		return
	}
	t.policyMu.Lock()
	defer t.policyMu.Unlock()
	if t.policies == nil {
		t.policies = map[string]*pb.TriggerPolicyUpdate{}
	}
	if cur := t.policies[u.TriggerId]; cur != nil && cur.PolicyVersion != "" && u.PolicyVersion != "" && cur.PolicyVersion >= u.PolicyVersion {
		return
	}
	t.policies[u.TriggerId] = u
	t.counters.PolicyUpdatesReceived.Add(1)
	t.notifyWake()
}

func (t *Touchpoint) applyBudgetUpdate(u *pb.BudgetUpdate) {
	if u == nil {
		return
	}
	t.policyMu.Lock()
	defer t.policyMu.Unlock()
	if cur := t.budgetUpdate; cur != nil && cur.PolicyVersion != "" && u.PolicyVersion != "" && cur.PolicyVersion >= u.PolicyVersion {
		return
	}
	t.budgetUpdate = u
	t.counters.BudgetUpdatesReceived.Add(1)
}

func (t *Touchpoint) policyVersions() map[string]string {
	t.policyMu.RLock()
	defer t.policyMu.RUnlock()
	out := make(map[string]string, len(t.policies))
	for id, p := range t.policies {
		out[id] = p.PolicyVersion
	}
	return out
}

func (t *Touchpoint) budgetPolicyVersion() string {
	t.policyMu.RLock()
	defer t.policyMu.RUnlock()
	if t.budgetUpdate == nil {
		return ""
	}
	return t.budgetUpdate.PolicyVersion
}

func (t *Touchpoint) admitLocally(ev *pb.Event) (bool, string) {
	var payload map[string]any
	if len(ev.Payload) > 0 {
		_ = json.Unmarshal(ev.Payload, &payload)
	}
	if payload == nil {
		payload = map[string]any{}
	}
	t.policyMu.RLock()
	prefilterActive := false
	matchedAny := false
	var prefilterPolicies []*pb.TriggerPolicyUpdate
	for _, p := range t.policies {
		if p == nil || !p.Enabled {
			continue
		}
		if p.Source != "" && p.Source != ev.Source {
			continue
		}
		spec := parseFilterSpec(p.FilterJson)
		if !spec.Prefilter {
			continue
		}
		prefilterActive = true
		prefilterPolicies = append(prefilterPolicies, p)
	}
	t.policyMu.RUnlock()
	if prefilterActive {
		for _, p := range prefilterPolicies {
			spec := parseFilterSpec(p.FilterJson)
			if p.EventType != "" && p.EventType != ev.EventType {
				continue
			}
			ok := true
			for _, c := range spec.Conditions {
				if !evalLocalCondition(ev, payload, c.Field, c.Op, c.Value) {
					ok = false
					break
				}
			}
			if ok {
				matchedAny = true
				break
			}
		}
		if !matchedAny {
			return false, "policy_prefiltered"
		}
	}
	nowMs := t.now().UnixMilli()
	t.policyMu.Lock()
	defer t.policyMu.Unlock()
	b := t.budgetUpdate
	if b != nil && b.Budget != nil && b.Budget.MaxWakeups > 0 {
		if b.EffectiveAtMs > 0 && nowMs < b.EffectiveAtMs {
			return true, ""
		}
		cutoff := nowMs - 60_000
		ts := t.budgetWindow
		keep := ts[:0]
		for _, x := range ts {
			if x > cutoff {
				keep = append(keep, x)
			}
		}
		if len(keep) >= int(b.Budget.MaxWakeups) {
			t.budgetWindow = keep
			return false, "local_budget_throttled"
		}
		t.budgetWindow = append(keep, nowMs)
	}
	return true, ""
}

func evalLocalCondition(ev *pb.Event, payload map[string]any, field, op string, want any) bool {
	var actual any
	switch field {
	case "source":
		actual = ev.Source
	case "event_type":
		actual = ev.EventType
	case "priority":
		actual = priorityRankLocal(ev.Priority.String())
	case "sensitivity":
		actual = sensitivityRankLocal(ev.Sensitivity)
	default:
		path := strings.TrimPrefix(field, "payload.")
		var cur any = payload
		found := true
		for _, seg := range strings.Split(path, ".") {
			m, ok := cur.(map[string]any)
			if !ok {
				found = false
				break
			}
			v, exists := m[seg]
			if !exists {
				found = false
				break
			}
			cur = v
		}
		if !found {
			return false
		}
		actual = cur
		if op == "eq" || op == "==" || op == "neq" || op == "!=" {
			if field == "priority" {
				actual = priorityRankLocal(stringFromAny(actual))
			}
		}
	}
	return compareLocal(actual, op, want)
}

func priorityRankLocal(v string) int {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "LOW":
		return 1
	case "NORMAL", "":
		return 2
	case "HIGH":
		return 3
	case "CRITICAL":
		return 4
	}
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
		return n
	}
	return 2
}

func sensitivityRankLocal(v string) int {
	s := strings.ToUpper(strings.TrimSpace(v))
	if strings.HasPrefix(s, "S") {
		if n, err := strconv.Atoi(strings.TrimPrefix(s, "S")); err == nil {
			return n
		}
	}
	return -1
}

func localFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int32:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	}
	return 0, false
}

func compareLocal(actual any, op string, want any) bool {
	switch op {
	case "eq", "==":
		return localEqual(actual, want)
	case "neq", "!=":
		return !localEqual(actual, want)
	case "lt", "lte", "gt", "gte":
		a, aok := localFloat(actual)
		b, bok := localFloat(want)
		if !aok || !bok {
			return false
		}
		switch op {
		case "lt":
			return a < b
		case "lte":
			return a <= b
		case "gt":
			return a > b
		case "gte":
			return a >= b
		}
	case "in":
		if arr, ok := want.([]any); ok {
			for _, item := range arr {
				if localEqual(actual, item) {
					return true
				}
			}
		}
	}
	return false
}

func localEqual(a, b any) bool {
	if af, ok := localFloat(a); ok {
		if bf, ok2 := localFloat(b); ok2 {
			return af == bf
		}
	}
	as, aok := a.(string)
	bs, bok := b.(string)
	if aok && bok {
		return as == bs
	}
	if ab, ok := a.(bool); ok {
		if bb, ok2 := b.(bool); ok2 {
			return ab == bb
		}
	}
	aj, _ := json.Marshal(a)
	bj, _ := json.Marshal(b)
	return string(aj) == string(bj)
}

var _ = time.Now
