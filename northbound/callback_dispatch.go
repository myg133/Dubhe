package northbound

import (
	"encoding/json"

	"agentos/core/hub"
)

func callbackIdentity(sub hub.CallbackSubInfo) hub.Identity {
	return hub.Identity{
		Subject: sub.Subject, DeptID: sub.DeptID, Roles: sub.Roles,
		MaxSensitivity: sub.MaxSensitivity, ClientID: sub.ClientID,
	}
}

func callbackNotificationType(ev hub.Event) string {
	if ev.Topic == "tasks" {
		if terminal, _ := ev.Data["terminal"].(bool); terminal {
			return hub.CallbackTypeTaskTerminal
		}
	}
	if ev.Topic == "approvals" {
		if status, _ := ev.Data["status"].(string); status == "pending" {
			return hub.CallbackTypeApprovalRequest
		}
	}
	return hub.CallbackTypeEvent
}

func pickPayloadFields(data map[string]any, keys []string) map[string]any {
	out := map[string]any{}
	for _, k := range keys {
		if v, ok := data[k]; ok {
			out[k] = v
		}
	}
	return out
}

var taskTerminalPayloadKeys = []string{
	"task_id", "state", "status", "run_id", "summary", "terminal",
	"manifest_id", "manifest_hash", "artifacts", "audit_receipt", "error",
}

var approvalRequestPayloadKeys = []string{
	"approval_id", "task_id", "run_id", "step_id", "tool_name", "risk", "args_digest",
	"summary", "request_summary", "impact", "rollback", "required_approvals", "expires_at_ms",
	"status", "requester", "dept_id", "side_effect",
}

func (s *Server) callbackPayload(ident hub.Identity, sub hub.CallbackSubInfo, ev hub.Event) (string, map[string]any, bool) {
	typ := callbackNotificationType(ev)
	if !callbackSubMatches(sub, typ, ev) {
		return "", nil, false
	}
	switch typ {
	case hub.CallbackTypeTaskTerminal:
		if ident.Subject != ev.Requester || !allowedForCeiling(sub.MaxSensitivity, ev.Sensitivity) {
			return "", nil, false
		}
		return typ, pickPayloadFields(ev.Data, taskTerminalPayloadKeys), true
	case hub.CallbackTypeApprovalRequest:
		if !s.backend.ApproverEligible(ident) || ident.Subject == ev.Requester || !allowedForCeiling(sub.MaxSensitivity, ev.Sensitivity) {
			return "", nil, false
		}
		return typ, pickPayloadFields(ev.Data, approvalRequestPayloadKeys), true
	}
	return s.callbackEventPayload(ident, sub, ev)
}

func callbackSubMatches(sub hub.CallbackSubInfo, typ string, ev hub.Event) bool {
	if !containsStringValue(sub.Notify.Types, typ) {
		return false
	}
	if !containsStringValue(sub.Notify.Topics, ev.Topic) {
		return false
	}
	if sub.TaskID != "" && ev.TaskID != sub.TaskID {
		return false
	}
	return filterMatches(sub.Notify.Filters, ev)
}

func containsStringValue(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func (s *Server) callbackEventPayload(ident hub.Identity, sub hub.CallbackSubInfo, ev hub.Event) (string, map[string]any, bool) {
	if ev.Topic == "audit" {
		if et, _ := ev.Data["event_type"].(string); et == "callback" {
			return "", nil, false
		}
	}
	if !canSeeTopicEvent(ident, ev) || !allowedForCeiling(sub.MaxSensitivity, ev.Sensitivity) {
		return "", nil, false
	}
	if ev.Topic == "situation" {
		data, ok := situationEventFor(ident, ev)
		if !ok {
			return "", nil, false
		}
		return hub.CallbackTypeEvent, data, true
	}
	return hub.CallbackTypeEvent, copyMap(ev.Data), true
}

func (s *Server) sessionsNotSuppressed(sessions []*Session, matched map[string]struct{}) []*Session {
	if len(matched) == 0 {
		return sessions
	}
	out := make([]*Session, 0, len(sessions))
	for _, sess := range sessions {
		if _, ok := matched[sess.Identity.Subject+"\x00"+sess.ClientID]; ok {
			continue
		}
		out = append(out, sess)
	}
	return out
}

func (s *Server) dispatchCallbacks(ev hub.Event) map[string]struct{} {
	cb := s.callbackBackend()
	if cb == nil || !cb.CallbackEnabled() {
		return nil
	}
	subs := cb.CallbackActiveSubscriptions()
	if len(subs) == 0 {
		return nil
	}
	matched := map[string]struct{}{}
	for _, sub := range subs {
		ident := callbackIdentity(sub)
		typ, payload, ok := s.callbackPayload(ident, sub, ev)
		if !ok {
			continue
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			continue
		}
		in := hub.CallbackEnqueueInput{
			NotificationType: typ, Topic: ev.Topic, Sensitivity: ev.Sensitivity,
			PayloadJSON: raw, TaskID: ev.TaskID, ContextID: ev.TaskID,
		}
		if _, herr := cb.CallbackEnqueue(sub.CallbackID, in); herr == nil {
			matched[sub.Subject+"\x00"+sub.ClientID] = struct{}{}
		}
	}
	return matched
}
