package hub

import (
	"context"
	"encoding/json"
	"strings"

	"agentos/core/config"
	"agentos/core/orchestration"
)

func (s *Service) CancelTask(ctx context.Context, ident Identity, taskID, reason string) (CancelResult, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return CancelResult{}, herr
	}
	t, ok, err := s.d.State.GetTask(taskID)
	if err != nil {
		return CancelResult{}, NewError(CodeInternal, err.Error())
	}
	if !ok || !s.canSeeTask(ident, t) {
		return CancelResult{}, NewError(CodeTaskNotFound, "task not found")
	}
	if t.Requester != ident.Subject && !s.isOps(ident) {
		return CancelResult{}, NewError(CodeForbidden, "only requester or ops role may cancel task")
	}
	if t.IsTerminal() {
		return CancelResult{}, Errorf(CodeCancelNotAllowed, "task %s is already %s", taskID, t.Status)
	}
	if s.d.CancelTask == nil {
		return CancelResult{}, NewError(CodeStreamUnavailable, "cancel task unavailable")
	}
	if reason == "" {
		reason = "cancel_requested"
	}
	if err := config.ValidateCredential(reason); err != nil {
		return CancelResult{}, NewError(CodeUnsupportedType, "cancel reason rejected by content policy: "+err.Error())
	}
	status, err := s.d.CancelTask(ctx, taskID, ident.Subject, reason)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			return CancelResult{}, NewError(CodeTaskNotFound, err.Error())
		}
		return CancelResult{}, NewError(CodeStreamUnavailable, err.Error())
	}
	if t2, ok, gerr := s.d.State.GetTask(taskID); gerr == nil && ok && t2.IsTerminal() && s.d.TerminalHook != nil {
		s.d.TerminalHook(t2)
	}
	return CancelResult{TaskID: taskID, Status: status, Reason: reason}, nil
}

func (s *Service) taskView(ident Identity, t *orchestration.TaskState) map[string]any {
	raw, _ := json.Marshal(t)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	taskSens := t.MaxSensitivity
	if taskSens == "" {
		taskSens = "S3"
	}
	recs, _ := s.d.Audit.List(100)
	var receipt any
	for i := len(recs) - 1; i >= 0; i-- {
		if recs[i].TaskID == t.TaskID {
			receipt = map[string]any{
				"audit_id": recs[i].AuditID, "seq": recs[i].Seq,
				"record_hash": recs[i].RecordHash, "event_type": recs[i].EventType,
				"decision": recs[i].Decision,
			}
			break
		}
	}
	out["audit_receipt"] = receipt
	if t.Manifest != nil {
		out["manifest_id"] = t.Manifest.ManifestID
		out["manifest_hash"] = t.Manifest.ManifestHash
	}
	active, why := s.d.Gov.TakeoverBlocking(t.SourceTouchpoint, t.TaskID)
	if !active {
		for _, st := range t.Steps {
			if st.TouchpointID == "" {
				continue
			}
			if blocked, reason := s.d.Gov.TakeoverBlocking(st.TouchpointID, t.TaskID); blocked {
				active = true
				why = reason
				break
			}
		}
	}
	out["takeover_active"] = active
	if why != "" {
		out["takeover_reason"] = why
	}
	if unks, uerr := s.d.State.ListUnknown(); uerr == nil {
		items := []map[string]any{}
		for _, u := range unks {
			if u.TaskID != t.TaskID {
				continue
			}
			rawU, _ := json.Marshal(u)
			m := map[string]any{}
			_ = json.Unmarshal(rawU, &m)
			items = append(items, m)
		}
		out["unknown_records"] = items
	}
	if !sensitivityAllowed(ident.MaxSensitivity, taskSens) {
		out["trimmed"] = true
		delete(out, "manifest")
		delete(out, "manifest_id")
		delete(out, "manifest_hash")
		if steps, ok := out["steps"].([]any); ok {
			for _, st := range steps {
				if m, ok := st.(map[string]any); ok {
					delete(m, "params")
					delete(m, "plan_reason")
					delete(m, "expected_impact")
					delete(m, "result_excerpt")
				}
			}
		}
	}
	return out
}

func (s *Service) QueryTask(ctx context.Context, ident Identity, taskID string) (map[string]any, *HubError) {
	t, ok, err := s.d.State.GetTask(taskID)
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	if !ok || !s.canSeeTask(ident, t) {
		return nil, NewError(CodeTaskNotFound, "task not found")
	}
	return s.taskView(ident, t), nil
}

func (s *Service) ListTasks(ctx context.Context, ident Identity, filter TaskFilter) ([]map[string]any, *HubError) {
	tasks, err := s.d.State.ListTasks()
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	out := []map[string]any{}
	skipped := 0
	for _, t := range tasks {
		if !s.canSeeTask(ident, t) {
			continue
		}
		if filter.Status != "" && t.Status != filter.Status {
			continue
		}
		if filter.Offset > 0 && skipped < filter.Offset {
			skipped++
			continue
		}
		out = append(out, s.taskView(ident, t))
		if filter.Limit > 0 && len(out) >= filter.Limit {
			break
		}
	}
	return out, nil
}

type CancelResult struct {
	TaskID string `json:"task_id"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type TaskFilter struct {
	Status string
	Limit  int
	Offset int
}
