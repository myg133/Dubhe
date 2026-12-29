package hub

import (
	"context"
	"strings"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/orchestration"
	"agentos/shared/obs"
)

func (s *Service) estopRoles(scope string) []string {
	rp := s.d.Cfg.Security.Control.Roles
	if scope == "global" {
		return rp.EstopGlobal
	}
	return rp.EstopLocal
}

func (s *Service) EngageEstop(ctx context.Context, ident Identity, scope, target, reason string) (EstopResult, *HubError) {
	if scope != "global" && scope != "dept" && scope != "touchpoint" && scope != "task" {
		return EstopResult{}, Errorf(CodeUnsupportedType, "invalid estop scope %q", scope)
	}
	if scope != "global" && strings.TrimSpace(target) == "" {
		return EstopResult{}, Errorf(CodeUnsupportedType, "estop scope %s requires target", scope)
	}
	if s.isAuditor(ident) {
		return EstopResult{}, Errorf(CodeForbidden, "principal %q has read-only auditor role", ident.Subject)
	}
	fallback := false
	roleMatched := hasAnyRole(ident.Roles, s.estopRoles(scope))
	if scope == "global" {
		if !s.canEngageGlobalEstop(ident) {
			return EstopResult{}, Errorf(CodeForbidden, "principal %q cannot engage global estop", ident.Subject)
		}
		fallback = !roleMatched
	} else if !roleMatched {
		return EstopResult{}, Errorf(CodeForbidden, "principal %q lacks estop role for scope %s", ident.Subject, scope)
	}
	if err := config.ValidateCredential(reason); err != nil {
		return EstopResult{}, NewError(CodeUnsupportedType, "estop reason rejected by content policy: "+err.Error())
	}
	if err := s.d.Gov.EngageEstop(scope, target, ident.Subject, reason); err != nil {
		return EstopResult{}, NewError(CodeUnsupportedType, err.Error())
	}
	if fallback {
		s.auditRecord(ident, audit.Record{
			EventType: audit.TypeEstop, Decision: "global_fallback",
			TraceID: obs.TraceIDFromContext(ctx),
			Detail:  "scope=global reason=" + reason + " safety_first=true roles=" + strings.Join(ident.Roles, ","),
		})
	}
	signaled := 0
	if s.d.NotifyEstop != nil {
		signaled = s.d.NotifyEstop(ctx, scope, target, reason)
	}
	if !s.d.HasOrchestrator {
		signaled += s.cancelTasksForEstop(ident, scope, target, reason)
	}
	return EstopResult{Scope: scope, Target: target, Reason: reason, Active: true, Signaled: signaled}, nil
}

func (s *Service) cancelTasksForEstop(ident Identity, scope, target, reason string) int {
	tasks, err := s.d.State.ListTasks()
	if err != nil {
		return 0
	}
	n := 0
	now := s.nowMs()
	for _, t := range tasks {
		if t.IsTerminal() {
			continue
		}
		match := false
		switch scope {
		case "global":
			match = true
		case "dept":
			match = t.DeptID == target
		case "task":
			match = t.TaskID == target
		case "touchpoint":
			if t.SourceTouchpoint == target {
				match = true
			}
			for _, st := range t.Steps {
				if st.TouchpointID == target {
					match = true
				}
			}
		}
		if !match {
			continue
		}
		_, err := s.d.State.UpdateTask(t.TaskID, func(ts *orchestration.TaskState) error {
			if ts.IsTerminal() {
				return nil
			}
			ts.Status = orchestration.TaskCanceled
			ts.Reason = "estop: " + reason
			ts.FinishedAtMs = now
			return nil
		})
		if err != nil {
			continue
		}
		if updated, ok, gerr := s.d.State.GetTask(t.TaskID); gerr == nil && ok && s.d.TerminalHook != nil {
			s.d.TerminalHook(updated)
		}
		obs.Default().Counter("agentos.tasks.terminal", map[string]string{"status": orchestration.TaskCanceled}, 1)
		if t.CreatedAtMs > 0 && now >= t.CreatedAtMs {
			obs.Default().Observe("agentos.task.duration_ms", map[string]string{"status": orchestration.TaskCanceled}, float64(now-t.CreatedAtMs))
		}
		_, _ = s.d.Gov.CancelOpenApprovalsForTask(t.TaskID, "estop: "+reason)
		s.auditRecord(ident, audit.Record{
			EventType: audit.TypeAdmin, DeptID: t.DeptID, RequesterID: t.Requester,
			Principal: &audit.Principal{UserID: ident.Subject, AgentID: "northbound"},
			TaskID:    t.TaskID, RunID: t.RunID, TraceID: t.TraceID,
			Decision: "task_terminal", Detail: "status=canceled reason=estop: " + reason,
		})
		n++
	}
	return n
}

func (s *Service) ReleaseEstop(ctx context.Context, ident Identity, scope, target string) (EstopResult, *HubError) {
	if scope != "global" && scope != "dept" && scope != "touchpoint" && scope != "task" {
		return EstopResult{}, Errorf(CodeUnsupportedType, "invalid estop scope %q", scope)
	}
	if scope != "global" && strings.TrimSpace(target) == "" {
		return EstopResult{}, Errorf(CodeUnsupportedType, "estop scope %s requires target", scope)
	}
	if s.isAuditor(ident) {
		return EstopResult{}, Errorf(CodeForbidden, "principal %q has read-only auditor role", ident.Subject)
	}
	if !hasAnyRole(ident.Roles, s.estopRoles(scope)) {
		return EstopResult{}, Errorf(CodeForbidden, "principal %q lacks estop role for scope %s", ident.Subject, scope)
	}
	if err := s.d.Gov.ReleaseEstop(scope, target, ident.Subject); err != nil {
		return EstopResult{}, NewError(CodeUnsupportedType, err.Error())
	}
	return EstopResult{Scope: scope, Target: target, Active: false}, nil
}

func (s *Service) GetEstop(ctx context.Context, ident Identity) ([]map[string]any, *HubError) {
	recs, err := s.d.Gov.EstopState()
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	out := make([]map[string]any, 0, len(recs))
	for _, r := range recs {
		out = append(out, map[string]any{"scope": r.Scope, "target": r.Target, "actor": r.Actor, "reason": r.Reason, "engaged_at_ms": r.EngagedAtMs})
	}
	return out, nil
}

type EstopResult struct {
	Scope    string `json:"scope"`
	Target   string `json:"target,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Active   bool   `json:"active"`
	Signaled int    `json:"signaled_tasks"`
}
