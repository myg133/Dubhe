package funnel

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentos/core/config"
	"agentos/shared/obs"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	KeyL1Entered = "l1_entered"
	KeyL1Passed  = "l1_passed"

	ReasonNoRuleMatch     = "no_rule_match"
	ReasonThresholdNotMet = "threshold_not_met"
	ReasonStormSuppressed = "storm_suppression"

	ReasonTriggerNoMatch      = "trigger_no_match"
	ReasonWakeupQuotaExceeded = "wakeup_quota_exceeded"
	ReasonWakeupLimitOverrun  = "wakeup_limit_overrun"
	ReasonEstopBlocked        = "estop_blocked"
	ReasonTakeoverBlocked     = "takeover_blocked"
	KeyTriggered              = "triggered"
	KeyCertExpiryWarning      = "cert_expiry_warning"
	KeyCertExpiryCritical     = "cert_expiry_critical"
	KeyWakeupLimitWarning     = "wakeup_limit_warning"
	KeyWakeupLimitExhausted   = "wakeup_limit_exhausted"
	ReasonQuarantineBlocked   = "quarantine_blocked"
)

type Evaluator struct {
	cfg config.FunnelConfig

	mu       sync.Mutex
	now      func() time.Time
	counters map[string]int64
	storm    map[string][]int64
}

func New(cfg config.FunnelConfig) *Evaluator {
	return &Evaluator{
		cfg:      cfg,
		now:      time.Now,
		counters: map[string]int64{},
		storm:    map[string][]int64{},
	}
}

func (e *Evaluator) SetClock(fn func() time.Time) { e.now = fn }

func (e *Evaluator) Evaluate(ev *pb.Event, payload map[string]any) (passed bool, reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.counters[KeyL1Entered]++
	rec := obs.Default()
	rec.Counter("agentos.funnel.entered", map[string]string{"source": ev.Source}, 1)

	anyPass := false
	thresholdFailed := false
	for _, r := range e.cfg.Rules {
		if r.Source != "" && r.Source != ev.Source {
			continue
		}
		if r.EventType != "" && r.EventType != ev.EventType {
			continue
		}
		if r.Field == "" {
			anyPass = true
			break
		}
		ok, err := EvalCondition(ev, payload, r.Field, r.Op, r.Value)
		if err != nil || !ok {
			thresholdFailed = true
			continue
		}
		anyPass = true
		break
	}
	if !anyPass {
		if thresholdFailed {
			e.counters["dropped_"+ReasonThresholdNotMet]++
			rec.Counter("agentos.funnel.dropped", map[string]string{"reason": ReasonThresholdNotMet}, 1)
			return false, ReasonThresholdNotMet
		}
		e.counters["dropped_"+ReasonNoRuleMatch]++
		rec.Counter("agentos.funnel.dropped", map[string]string{"reason": ReasonNoRuleMatch}, 1)
		return false, ReasonNoRuleMatch
	}

	if e.cfg.Storm.WindowMs > 0 && e.cfg.Storm.MaxPerWindow > 0 {
		nowMs := e.now().UnixMilli()
		cutoff := nowMs - e.cfg.Storm.WindowMs
		ts := e.storm[ev.Source]
		keep := ts[:0]
		for _, t := range ts {
			if t > cutoff {
				keep = append(keep, t)
			}
		}
		ts = keep
		if len(ts) >= e.cfg.Storm.MaxPerWindow {
			e.storm[ev.Source] = ts
			e.counters["dropped_"+ReasonStormSuppressed]++
			rec.Counter("agentos.funnel.dropped", map[string]string{"reason": ReasonStormSuppressed}, 1)
			return false, ReasonStormSuppressed
		}
		e.storm[ev.Source] = append(ts, nowMs)
	}

	e.counters[KeyL1Passed]++
	rec.Counter("agentos.funnel.passed", map[string]string{"source": ev.Source}, 1)
	return true, ""
}

func (e *Evaluator) Inc(key string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.counters[key]++
	obs.Default().Counter("agentos.funnel.counter", map[string]string{"key": key}, 1)
}

func (e *Evaluator) Snapshot() map[string]int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[string]int64, len(e.counters))
	for k, v := range e.counters {
		out[k] = v
	}
	return out
}

func SortedSnapshotKeys(m map[string]int64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func FieldValue(ev *pb.Event, payload map[string]any, field string) (any, bool) {
	switch field {
	case "source":
		return ev.Source, true
	case "event_type":
		return ev.EventType, true
	case "priority":
		return ev.Priority.String(), true
	case "sensitivity":
		return ev.Sensitivity, true
	}
	path := strings.TrimPrefix(field, "payload.")
	if path == "" {
		return nil, false
	}
	var cur any = payload
	for _, seg := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		v, exists := m[seg]
		if !exists {
			return nil, false
		}
		cur = v
	}
	return cur, true
}

func EvalCondition(ev *pb.Event, payload map[string]any, field, op string, value any) (bool, error) {
	if field == "priority" {
		return evalRanked(ev.Priority.String(), value, op, priorityRank)
	}
	if field == "sensitivity" {
		return evalRanked(ev.Sensitivity, value, op, sensitivityRank)
	}
	lv, ok := FieldValue(ev, payload, field)
	if !ok {
		return false, fmt.Errorf("field %q not found", field)
	}
	return CompareValues(lv, op, value)
}

func evalRanked(actual string, want any, op string, rank func(any) (int, bool)) (bool, error) {
	ar, ok := rank(actual)
	if !ok {
		return false, fmt.Errorf("cannot rank %q", actual)
	}
	wr, ok := rank(want)
	if !ok {
		return false, fmt.Errorf("cannot rank rule value %v", want)
	}
	return compareFloat(float64(ar), op, float64(wr))
}

func CompareValues(actual any, op string, want any) (bool, error) {
	switch op {
	case "eq", "==":
		return valuesEqual(actual, want), nil
	case "neq", "!=":
		return !valuesEqual(actual, want), nil
	case "lt", "lte", "gt", "gte":
		af, aok := toFloat(actual)
		wf, wok := toFloat(want)
		if !aok || !wok {
			return false, fmt.Errorf("op %s requires numeric values (got %T and %T)", op, actual, want)
		}
		return compareFloat(af, op, wf)
	case "in":
		arr, ok := want.([]any)
		if !ok {
			return false, fmt.Errorf("op in requires array rule value")
		}
		for _, item := range arr {
			if valuesEqual(actual, item) {
				return true, nil
			}
		}
		return false, nil
	default:
		return false, fmt.Errorf("unknown op %q", op)
	}
}

func compareFloat(a float64, op string, b float64) (bool, error) {
	switch op {
	case "lt":
		return a < b, nil
	case "lte":
		return a <= b, nil
	case "gt":
		return a > b, nil
	case "gte":
		return a >= b, nil
	case "eq", "==":
		return a == b, nil
	case "neq", "!=":
		return a != b, nil
	default:
		return false, fmt.Errorf("unknown comparison op %q", op)
	}
}

func valuesEqual(a, b any) bool {
	if af, aok := toFloat(a); aok {
		if bf, bok := toFloat(b); bok {
			return af == bf
		}
	}
	if as, aok := a.(string); aok {
		if bs, bok := b.(string); bok {
			return as == bs
		}
		return false
	}
	if ab, aok := a.(bool); aok {
		if bb, bok := b.(bool); bok {
			return ab == bb
		}
		return false
	}

	aj, _ := json.Marshal(a)
	bj, _ := json.Marshal(b)
	return string(aj) == string(bj)
}

func toFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
	case int:
		return float64(t), true
	case int32:
		return float64(t), true
	case int64:
		return float64(t), true
	case uint64:
		return float64(t), true
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(t, 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func priorityRank(v any) (int, bool) {
	switch t := v.(type) {
	case string:
		switch strings.ToUpper(t) {
		case "LOW":
			return 1, true
		case "NORMAL":
			return 2, true
		case "HIGH":
			return 3, true
		case "CRITICAL":
			return 4, true
		}
		if n, err := strconv.Atoi(t); err == nil {
			return n, true
		}
	case float64:
		return int(t), true
	case int:
		return t, true
	case int32:
		return int(t), true
	case int64:
		return int(t), true
	}
	return 0, false
}

func sensitivityRank(v any) (int, bool) {
	switch t := v.(type) {
	case string:
		s := strings.ToUpper(strings.TrimSpace(t))
		if strings.HasPrefix(s, "S") {
			if n, err := strconv.Atoi(strings.TrimPrefix(s, "S")); err == nil {
				return n, true
			}
		}
	case float64:
		return int(t), true
	case int:
		return t, true
	case int32:
		return int(t), true
	case int64:
		return int(t), true
	}
	return -1, false
}

func SensitivityRank(v string) (int, bool) { return sensitivityRank(v) }

func PriorityRank(v any) (int, bool) { return priorityRank(v) }
