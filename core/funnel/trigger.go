package funnel

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/shared/obs"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type TaskStartRequest struct {
	TriggerID        string              `json:"trigger_id"`
	PolicyVersion    string              `json:"policy_version"`
	DeptID           string              `json:"dept_id"`
	Requester        string              `json:"requester"`
	RequesterScope   []string            `json:"requester_scope"`
	MaxSensitivity   string              `json:"max_sensitivity"`
	SourceTouchpoint string              `json:"source_touchpoint"`
	Source           string              `json:"source"`
	EventID          string              `json:"event_id"`
	EventType        string              `json:"event_type"`
	EventCursor      int64               `json:"event_cursor"`
	DedupKey         string              `json:"dedup_key"`
	TraceID          string              `json:"trace_id"`
	IntentSummary    string              `json:"intent_summary"`
	TargetSkill      string              `json:"target_skill"`
	SkillVersion     string              `json:"skill_version"`
	ModelTier        string              `json:"model_tier"`
	Budget           config.BudgetConfig `json:"budget"`
	ConversationID   string              `json:"conversation_id,omitempty"`
	GoalID           string              `json:"goal_id,omitempty"`
	EventContext     map[string]any      `json:"event_context"`
	OccurredAtMs     int64               `json:"occurred_at_ms"`
}

type TaskStarter interface {
	StartTask(ctx context.Context, req TaskStartRequest) (taskID string, err error)
}

type TriggerEngine struct {
	mu       sync.RWMutex
	triggers []config.TriggerConfig
	gov      *governance.Governance
	audit    *audit.Logger
	starter  TaskStarter
	funnel   *Evaluator
}

func ValidateTriggerConfig(tr config.TriggerConfig) error {
	if err := config.ValidateIntentTemplate(tr.IntentTemplate); err != nil {
		return fmt.Errorf("trigger %s intent_template rejected by content policy: %w", tr.TriggerID, err)
	}
	if tr.WakeupTotalLimit != nil && *tr.WakeupTotalLimit < 0 {
		return fmt.Errorf("trigger %s wakeup_total_limit must be >= 0", tr.TriggerID)
	}
	return nil
}

func NewTriggerEngine(triggers []config.TriggerConfig, gov *governance.Governance, au *audit.Logger, ev *Evaluator, starter TaskStarter) *TriggerEngine {
	cp := append([]config.TriggerConfig(nil), triggers...)
	if gov != nil {
		for i := range cp {
			gov.SetTriggerPolicyRules(cp[i].TriggerID, cp[i].PolicyRules)
		}
	}
	return &TriggerEngine{triggers: cp, gov: gov, audit: au, starter: starter, funnel: ev}
}

func (e *TriggerEngine) Upsert(tr config.TriggerConfig) error {
	if err := ValidateTriggerConfig(tr); err != nil {
		return err
	}
	e.mu.Lock()
	for i := range e.triggers {
		if e.triggers[i].TriggerID == tr.TriggerID {
			e.triggers[i] = tr
			e.mu.Unlock()
			if e.gov != nil {
				e.gov.SetTriggerPolicyRules(tr.TriggerID, tr.PolicyRules)
			}
			return nil
		}
	}
	e.triggers = append(e.triggers, tr)
	e.mu.Unlock()
	if e.gov != nil {
		e.gov.SetTriggerPolicyRules(tr.TriggerID, tr.PolicyRules)
	}
	return nil
}

func (e *TriggerEngine) Get(triggerID string) (config.TriggerConfig, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for _, tr := range e.triggers {
		if tr.TriggerID == triggerID {
			return tr, true
		}
	}
	return config.TriggerConfig{}, false
}

func (e *TriggerEngine) All() []config.TriggerConfig {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return append([]config.TriggerConfig(nil), e.triggers...)
}

func (e *TriggerEngine) OnCandidate(ctx context.Context, ev *pb.Event, payload map[string]any) (bool, string, string, error) {
	e.mu.RLock()
	triggers := append([]config.TriggerConfig(nil), e.triggers...)
	e.mu.RUnlock()

	if blocked, why := e.gov.EstopBlocking(ev.TouchpointId, ""); blocked {
		e.funnel.Inc(ReasonEstopBlocked)
		obs.Default().Counter("agentos.wakeups.blocked", map[string]string{"reason": "estop"}, 1)
		_, _ = e.audit.Append(audit.Record{
			EventType:    audit.TypeEstop,
			Principal:    &audit.Principal{AgentID: "star-core"},
			TouchpointID: ev.TouchpointId,
			Decision:     "trigger_blocked",
			TraceID:      ev.TraceId,
			Detail:       why,
		})
		return false, "", "", nil
	}
	if blocked, why := e.gov.TakeoverBlocking(ev.TouchpointId, ""); blocked {
		e.funnel.Inc(ReasonTakeoverBlocked)
		obs.Default().Counter("agentos.wakeups.blocked", map[string]string{"reason": "takeover"}, 1)
		_, _ = e.audit.Append(audit.Record{
			EventType:    audit.TypeTakeover,
			Principal:    &audit.Principal{AgentID: "star-core"},
			TouchpointID: ev.TouchpointId,
			Decision:     "trigger_blocked",
			TraceID:      ev.TraceId,
			Detail:       why,
		})
		return false, "", "", nil
	}

	matchedAny := false
	quotaExceeded := false
	deptBlocked := false
	for _, tr := range triggers {
		if !tr.Enabled {
			continue
		}
		if tr.Source != "" && tr.Source != ev.Source {
			continue
		}
		if tr.SourceTouchpoint != "" && tr.SourceTouchpoint != ev.TouchpointId {
			continue
		}
		if tr.EventType != "" && tr.EventType != ev.EventType {
			continue
		}
		if blocked, why := e.gov.EstopBlockingDept(tr.DeptID); blocked {
			deptBlocked = true
			_, _ = e.audit.Append(audit.Record{
				EventType:    audit.TypeEstop,
				Principal:    &audit.Principal{AgentID: "star-core"},
				DeptID:       tr.DeptID,
				TouchpointID: ev.TouchpointId,
				Decision:     "trigger_blocked",
				TraceID:      ev.TraceId,
				Detail:       why,
			})
			continue
		}
		condOK := true
		for _, c := range tr.Conditions {
			ok, err := EvalCondition(ev, payload, c.Field, c.Op, c.Value)
			if err != nil || !ok {
				condOK = false
				break
			}
		}
		if !condOK {
			continue
		}
		matchedAny = true
		if allowed, _ := e.gov.AllowWakeupLayers(tr.DeptID, ev.Source, tr.TriggerID, tr.WakeupQuotaPerMin, tr.EffectiveWakeupTotalLimit()); !allowed {
			quotaExceeded = true
			obs.Default().Counter("agentos.wakeups.blocked", map[string]string{"reason": "quota"}, 1)
			continue
		}
		intent := renderIntentTemplate(tr.IntentTemplate, ev, payload)
		if intent == "" {
			intent = fmt.Sprintf("处理事件 %s (%s)", ev.EventType, ev.EventId)
		}
		req := TaskStartRequest{
			TriggerID:        tr.TriggerID,
			PolicyVersion:    tr.PolicyVersion,
			DeptID:           tr.DeptID,
			Requester:        tr.Requester,
			RequesterScope:   append([]string(nil), tr.RequesterScope...),
			MaxSensitivity:   tr.MaxSensitivity,
			SourceTouchpoint: ev.TouchpointId,
			Source:           ev.Source,
			EventID:          ev.EventId,
			EventType:        ev.EventType,
			EventCursor:      ev.Cursor,
			DedupKey:         ev.DedupKey,
			TraceID:          ev.TraceId,
			IntentSummary:    intent,
			TargetSkill:      tr.TargetSkill,
			SkillVersion:     tr.SkillVersion,
			ModelTier:        tr.ModelTier,
			Budget:           tr.Budget,
			OccurredAtMs:     ev.OccurredAtMs,
			EventContext: map[string]any{
				"source":         ev.Source,
				"event_type":     ev.EventType,
				"priority":       ev.Priority.String(),
				"sensitivity":    ev.Sensitivity,
				"event_id":       ev.EventId,
				"occurred_at_ms": ev.OccurredAtMs,
				"payload":        payload,
			},
		}
		startCtx := obs.ContextWithTraceID(ctx, ev.TraceId)
		spanCtx, span := obs.StartSpan(startCtx, "funnel.trigger", "core.funnel", map[string]string{"trigger_id": tr.TriggerID, "source": ev.Source})
		_ = spanCtx
		taskID, err := e.starter.StartTask(ctx, req)
		if err != nil {
			span.End("error")
			return false, "", "", fmt.Errorf("start task for trigger %s: %w", tr.TriggerID, err)
		}
		span.End("ok")
		e.funnel.Inc(KeyTriggered)
		rec := obs.Default()
		rec.Counter("agentos.wakeups", map[string]string{"trigger": tr.TriggerID}, 1)
		if ev.OccurredAtMs > 0 {
			if latency := float64(time.Now().UnixMilli() - ev.OccurredAtMs); latency >= 0 {
				rec.Observe("agentos.event_to_task_ms", map[string]string{"trigger": tr.TriggerID}, latency)
			}
		}
		_, _ = e.audit.Append(audit.Record{
			EventType:       audit.TypeIntent,
			DeptID:          tr.DeptID,
			RequesterID:     tr.Requester,
			Principal:       &audit.Principal{UserID: tr.Requester, AgentID: "star-core"},
			TaskID:          taskID,
			RunID:           "run-1",
			PolicyIDVersion: tr.PolicyVersion,
			Decision:        "task_created",
			TraceID:         ev.TraceId,
			Detail:          fmt.Sprintf("trigger=%s skill=%s event=%s cursor=%d intent=%s", tr.TriggerID, tr.TargetSkill, ev.EventId, ev.Cursor, intent),
		})
		return true, taskID, tr.TriggerID, nil
	}
	if quotaExceeded {
		e.funnel.Inc(ReasonWakeupQuotaExceeded)
	} else if !matchedAny {
		if deptBlocked {
			e.funnel.Inc(ReasonEstopBlocked)
		} else {
			e.funnel.Inc(ReasonTriggerNoMatch)
		}
	}
	return false, "", "", nil
}

func EventPayload(ev *pb.Event) map[string]any {
	out := map[string]any{}
	if len(ev.Payload) == 0 {
		return out
	}
	if err := json.Unmarshal(ev.Payload, &out); err != nil {
		return map[string]any{}
	}
	if out == nil {
		out = map[string]any{}
	}
	return out
}

var intentPlaceholder = regexp.MustCompile(`\{\{\s*([\w\.]+)\s*\}\}`)

func renderIntentTemplate(tpl string, ev *pb.Event, payload map[string]any) string {
	if strings.TrimSpace(tpl) == "" {
		return ""
	}
	return intentPlaceholder.ReplaceAllStringFunc(tpl, func(m string) string {
		sub := intentPlaceholder.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		v, ok := FieldValue(ev, payload, strings.TrimSpace(sub[1]))
		if !ok {
			return ""
		}
		switch t := v.(type) {
		case string:
			return t
		case float64:
			if t == float64(int64(t)) {
				return fmt.Sprintf("%d", int64(t))
			}
			return fmt.Sprintf("%g", t)
		default:
			b, _ := json.Marshal(v)
			return string(b)
		}
	})
}
