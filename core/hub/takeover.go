package hub

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"agentos/core/audit"
	"agentos/core/orchestration"
	"agentos/core/store"
	"agentos/shared/obs"
)

func (s *Service) RequestTakeover(ctx context.Context, ident Identity, scope, target, reason string) (TakeoverResult, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return TakeoverResult{}, herr
	}
	if !hasAnyRole(ident.Roles, s.d.Cfg.Security.Control.Roles.Takeover) {
		return TakeoverResult{}, Errorf(CodeTakeoverForbidden, "principal %q lacks takeover role", ident.Subject)
	}
	if (scope != "task" && scope != "touchpoint") || strings.TrimSpace(target) == "" {
		return TakeoverResult{}, NewError(CodeUnsupportedType, "scope must be task or touchpoint and target is required")
	}
	if scope == "task" {
		t, ok, err := s.d.State.GetTask(target)
		if err != nil {
			return TakeoverResult{}, NewError(CodeInternal, err.Error())
		}
		if !ok {
			return TakeoverResult{}, NewError(CodeTaskNotFound, "task not found: "+target)
		}
		if t.IsTerminal() && !s.taskHasPendingUnknown(t.TaskID) {
			return TakeoverResult{}, Errorf(CodeConflict, "task %s is already %s and cannot be taken over", target, t.Status)
		}
	}
	now := s.nowMs()
	affected := s.tasksForScope(scope, target)
	for _, t := range affected {
		if t.IsTerminal() {
			continue
		}
		if _, err := s.d.State.UpdateTask(t.TaskID, func(ts *orchestration.TaskState) error {
			if ts.IsTerminal() {
				return nil
			}
			ts.TakenOver = true
			ts.TakenOverBy = ident.Subject
			ts.TakenOverAtMs = now
			return nil
		}); err != nil {
			return TakeoverResult{}, NewError(CodeInternal, err.Error())
		}
	}
	handoff := s.buildHandoff(ident, scope, target)
	rec := TakeoverRecord{Scope: scope, Target: target, Actor: ident.Subject, Reason: reason, AtMs: now, Handoff: handoff}
	if err := s.d.Store.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BKv)), "takeover:"+scope+":"+target, rec)
	}); err != nil {
		return TakeoverResult{}, NewError(CodeInternal, err.Error())
	}
	if s.d.SignalTakeover != nil {
		for _, t := range affected {
			if t.IsTerminal() {
				continue
			}
			_ = s.d.SignalTakeover(ctx, t.TaskID, orchestration.TakeoverSignal{
				Active: true, Scope: scope, Target: target, Actor: ident.Subject, Reason: reason,
			})
		}
	}
	taskID, tpID := "", ""
	if scope == "task" {
		taskID = target
	} else {
		tpID = target
	}
	s.auditRecord(ident, audit.Record{
		EventType: audit.TypeTakeover, TaskID: taskID, TouchpointID: tpID, Decision: "taken_over",
		TraceID: obs.TraceIDFromContext(ctx),
		Detail:  "scope=" + scope + " target=" + target + " reason=" + reason + " " + handoffSummary(handoff),
	})
	obs.Default().Counter("agentos.takeover.events", map[string]string{"action": "requested", "scope": scope}, 1)
	obs.Default().LogWithContext(ctx, "info", "core.hub", "takeover_requested", map[string]any{
		"scope": scope, "task_id": taskID, "touchpoint_id": tpID, "outcome": "requested",
	})
	return TakeoverResult{Scope: scope, Target: target, Actor: ident.Subject, Reason: reason, Active: true, AtMs: now, Handoff: handoff}, nil
}

func (s *Service) taskHasPendingUnknown(taskID string) bool {
	if strings.TrimSpace(taskID) == "" || s.d.State == nil {
		return false
	}
	recs, err := s.d.State.ListUnknown()
	if err != nil {
		return false
	}
	for _, u := range recs {
		if u != nil && u.TaskID == taskID && u.Status == "pending_manual_reconciliation" {
			return true
		}
	}
	return false
}

func (s *Service) ReleaseTakeover(ctx context.Context, ident Identity, scope, target string) (TakeoverResult, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return TakeoverResult{}, herr
	}
	if !hasAnyRole(ident.Roles, s.d.Cfg.Security.Control.Roles.Takeover) {
		return TakeoverResult{}, Errorf(CodeTakeoverForbidden, "principal %q lacks takeover role", ident.Subject)
	}
	if (scope != "task" && scope != "touchpoint") || strings.TrimSpace(target) == "" {
		return TakeoverResult{}, NewError(CodeUnsupportedType, "scope must be task or touchpoint and target is required")
	}
	key := "takeover:" + scope + ":" + target
	found := false
	if err := s.d.Store.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BKv))
		if b.Get([]byte(key)) == nil {
			return nil
		}
		found = true
		return b.Delete([]byte(key))
	}); err != nil {
		return TakeoverResult{}, NewError(CodeInternal, err.Error())
	}
	if !found {
		return TakeoverResult{}, NewError(CodeNotFound, "takeover not active")
	}
	affected := s.tasksForScope(scope, target)
	for _, t := range affected {
		_, _ = s.d.State.UpdateTask(t.TaskID, func(ts *orchestration.TaskState) error {
			ts.TakenOver = false
			ts.TakenOverBy = ""
			ts.TakenOverAtMs = 0
			ts.TakeoverPaused = false
			return nil
		})
	}
	if s.d.SignalTakeover != nil {
		for _, t := range affected {
			_ = s.d.SignalTakeover(ctx, t.TaskID, orchestration.TakeoverSignal{
				Active: false, Scope: scope, Target: target, Actor: ident.Subject,
			})
		}
	}
	handoff := s.buildHandoff(ident, scope, target)
	taskID, tpID := "", ""
	if scope == "task" {
		taskID = target
	} else {
		tpID = target
	}
	s.auditRecord(ident, audit.Record{
		EventType: audit.TypeTakeover, TaskID: taskID, TouchpointID: tpID, Decision: "released",
		TraceID: obs.TraceIDFromContext(ctx),
		Detail:  "scope=" + scope + " target=" + target + " " + handoffSummary(handoff),
	})
	obs.Default().Counter("agentos.takeover.events", map[string]string{"action": "released", "scope": scope}, 1)
	return TakeoverResult{Scope: scope, Target: target, Actor: ident.Subject, Active: false, Handoff: handoff}, nil
}

func (s *Service) ListTakeovers(ctx context.Context, ident Identity) ([]TakeoverRecord, *HubError) {
	records := []TakeoverRecord{}
	err := s.d.Store.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).ForEach(func(k, v []byte) error {
			if !strings.HasPrefix(string(k), "takeover:") {
				return nil
			}
			var rec TakeoverRecord
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			records = append(records, rec)
			return nil
		})
	})
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	out := []TakeoverRecord{}
	for _, rec := range records {
		if !s.canSeeTakeover(ident, rec) {
			continue
		}
		rec.Handoff = s.buildHandoff(ident, rec.Scope, rec.Target)
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		return out[i].Target < out[j].Target
	})
	return out, nil
}

type TakeoverRecord struct {
	Scope   string       `json:"scope"`
	Target  string       `json:"target"`
	Actor   string       `json:"actor"`
	Reason  string       `json:"reason,omitempty"`
	AtMs    int64        `json:"at_ms"`
	Handoff *HandoffView `json:"handoff,omitempty"`
}

type TakeoverResult struct {
	Scope   string       `json:"scope"`
	Target  string       `json:"target"`
	Actor   string       `json:"actor"`
	Reason  string       `json:"reason,omitempty"`
	Active  bool         `json:"active"`
	AtMs    int64        `json:"at_ms,omitempty"`
	Handoff *HandoffView `json:"handoff,omitempty"`
}
