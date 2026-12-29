package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"

	"agentos/core/governance"
	"agentos/core/orchestration"
	"agentos/core/store"
)

func hashAny(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (s *Service) PollEvents(ctx context.Context, afterSeq int64) ([]Event, error) {
	s.feedMu.Lock()
	defer s.feedMu.Unlock()
	first := !s.feedReady
	if first {
		s.feedReady = true
	}
	emit := func(ev Event) {
		if first {
			return
		}
		s.feedSeq++
		ev.Seq = s.feedSeq
		s.events = append(s.events, ev)
		if len(s.events) > 1024 {
			s.events = append([]Event(nil), s.events[len(s.events)-1024:]...)
		}
	}
	s.pollTasksLocked(emit)
	s.pollApprovalsLocked(emit)
	s.pollFunnelLocked(emit)
	s.pollAuditLocked(emit)
	s.pollSituationLocked(emit)
	out := []Event{}
	for _, ev := range s.events {
		if ev.Seq > afterSeq {
			out = append(out, ev)
		}
	}
	return out, nil
}

func taskHash(t *orchestration.TaskState) string {
	steps := make([]string, 0, len(t.Steps))
	for _, st := range t.Steps {
		steps = append(steps, st.StepID+":"+st.Status+":"+st.ApprovalID+":"+st.ReceiptID+":"+st.Outcome)
	}
	return hashAny(map[string]any{
		"status": t.Status, "reason": t.Reason, "updated": t.UpdatedAtMs, "steps": steps,
		"approvals": t.ApprovalIDs, "receipts": t.ReceiptIDs, "taken": t.TakenOver, "taken_by": t.TakenOverBy,
		"paused": t.TakeoverPaused,
	})
}

func (s *Service) pollTasksLocked(emit func(Event)) {
	tasks, err := s.d.State.ListTasks()
	if err != nil {
		return
	}
	seen := map[string]bool{}
	for _, t := range tasks {
		seen[t.TaskID] = true
		h := taskHash(t)
		if s.taskHashes[t.TaskID] == h {
			continue
		}
		s.taskHashes[t.TaskID] = h
		steps := make([]map[string]any, 0, len(t.Steps))
		for _, st := range t.Steps {
			summary := st.Reason
			if summary == "" {
				summary = st.Outcome
			}
			steps = append(steps, map[string]any{
				"step_id": st.StepID, "title": st.ToolName, "status": st.Status, "summary": summary,
				"tool_name": st.ToolName,
			})
		}
		sens := t.MaxSensitivity
		if sens == "" {
			sens = "S3"
		}
		data := map[string]any{
			"task_id": t.TaskID, "state": t.Status, "status": t.Status, "run_id": t.RunID,
			"steps": steps, "reason": t.Reason, "requester": t.Requester, "dept_id": t.DeptID,
			"intent_summary": t.IntentSummary, "skill_ref": t.SkillRef,
			"taken_over": t.TakenOver, "taken_over_by": t.TakenOverBy, "takeover_paused": t.TakeoverPaused,
			"terminal": t.IsTerminal(), "updated_at_ms": t.UpdatedAtMs,
		}
		if t.WaitingPrompt != "" && t.Status == orchestration.TaskWaitingInput {
			data["blocked_reason"] = t.WaitingPrompt
		}
		if t.Status == orchestration.TaskWaitingApproval || t.Status == orchestration.TaskWaitingBudget {
			data["blocked_reason"] = t.Status
		}
		if t.IsTerminal() {
			artifacts := []map[string]any{}
			if t.Manifest != nil {
				artifacts = append(artifacts, map[string]any{
					"name": "manifest", "ref": "manifest:" + t.Manifest.ManifestID,
					"digest": t.Manifest.ManifestHash,
				})
				data["manifest_id"] = t.Manifest.ManifestID
				data["manifest_hash"] = t.Manifest.ManifestHash
			}
			data["summary"] = t.ModelSummary
			data["artifacts"] = artifacts
			if t.Reason != "" {
				data["error"] = map[string]any{"message": t.Reason}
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
			data["audit_receipt"] = receipt
		}
		emit(Event{
			Topic: "tasks", Sensitivity: sens, Requester: t.Requester, DeptID: t.DeptID,
			TaskID: t.TaskID, Data: data,
		})
	}
	for id := range s.taskHashes {
		if !seen[id] {
			delete(s.taskHashes, id)
		}
	}
}

func (s *Service) pollApprovalsLocked(emit func(Event)) {
	list, err := s.d.Gov.ListApprovals("")
	if err != nil {
		return
	}
	seen := map[string]bool{}
	for _, rec := range list {
		seen[rec.ApprovalID] = true
		h := hashAny(map[string]any{"status": rec.Status, "approvers": rec.Approvers, "decided": rec.DecidedAtMs, "actions": len(rec.Actions)})
		prev, existed := s.apprHashes[rec.ApprovalID]
		if existed && prev == h {
			continue
		}
		s.apprHashes[rec.ApprovalID] = h
		sens := s.approvalSensitivity(rec)
		v := approvalToView(rec, sens, s.nowMs())
		data := map[string]any{
			"approval_id": v.ApprovalID, "task_id": v.TaskID, "run_id": v.RunID, "step_id": v.StepID,
			"tool_name": v.ToolName, "risk": v.Risk, "args_digest": v.ArgsDigest,
			"summary": v.RequestSummary, "request_summary": v.RequestSummary, "impact": v.Impact,
			"rollback": v.Rollback, "required_approvals": v.RequiredApprovals,
			"expires_at_ms": v.ExpiresAtMs, "status": v.Status, "approvers": v.Approvers,
			"requester": v.Requester, "dept_id": v.DeptID, "side_effect": v.SideEffect,
			"idempotency_key": v.IdempotencyKey, "created_at_ms": v.CreatedAtMs,
		}
		emit(Event{
			Topic: "approvals", Sensitivity: sens, Requester: rec.Requester, DeptID: rec.DeptID,
			TaskID: rec.TaskID, ApprovalID: rec.ApprovalID, Data: data,
		})
		if !existed && rec.Status == governance.ApprovalPending {
			notice := map[string]any{
				"notice_id": "notice-approval-" + rec.ApprovalID, "severity": "high",
				"title": "Approval required: " + rec.ToolName, "body": rec.RequestSummary,
				"refs": []string{"approval:" + rec.ApprovalID, "task:" + rec.TaskID},
				"actions": []map[string]any{{
					"kind": "approve", "approval_id": rec.ApprovalID, "args_digest": rec.ArgsDigest,
				}},
				"approval_id": rec.ApprovalID, "task_id": rec.TaskID, "args_digest": rec.ArgsDigest,
				"requester": rec.Requester,
			}
			emit(Event{
				Topic: "notices", Sensitivity: sens, Requester: rec.Requester, DeptID: rec.DeptID,
				TaskID: rec.TaskID, ApprovalID: rec.ApprovalID, Data: notice,
			})
		}
	}
	for id := range s.apprHashes {
		if !seen[id] {
			delete(s.apprHashes, id)
		}
	}
}

func (s *Service) pollFunnelLocked(emit func(Event)) {
	if s.d.Funnel == nil {
		return
	}
	snap := s.d.Funnel.Snapshot()
	keys := map[string]bool{}
	for k := range snap {
		keys[k] = true
	}
	for k := range s.funnelSnap {
		keys[k] = true
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		val := snap[name]
		old := s.funnelSnap[name]
		if val == old {
			continue
		}
		s.funnelSnap[name] = val
		emit(Event{Topic: "funnel", Sensitivity: "S1", Data: map[string]any{"name": name, "value": val, "delta": val - old}})
	}
}

func (s *Service) pollAuditLocked(emit func(Event)) {
	recs, err := s.d.Audit.List(0)
	if err != nil {
		return
	}
	for _, r := range recs {
		if r.Seq <= s.auditSeq {
			continue
		}
		s.auditSeq = r.Seq
		raw, _ := json.Marshal(r)
		data := map[string]any{}
		_ = json.Unmarshal(raw, &data)
		reqID := r.RequesterID
		if reqID == "" && r.Principal != nil {
			reqID = r.Principal.UserID
		}
		emit(Event{
			Topic: "audit", Sensitivity: "S1", Requester: reqID, DeptID: r.DeptID,
			TaskID: r.TaskID, ApprovalID: r.ApprovalTicketID, Data: data,
		})
	}
}

func (s *Service) pollSituationLocked(emit func(Event)) {
	changed := false
	_ = s.d.Store.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BSituation)).ForEach(func(k, v []byte) error {
			key := string(k)
			h := hashAny(json.RawMessage(v))
			if s.situation[key] != h {
				s.situation[key] = h
				changed = true
			}
			return nil
		})
	})
	rev := uint64(0)
	if s.d.Situation != nil {
		rev = s.d.Situation.Revision()
	}
	if rev != s.sitRev || changed {
		s.sitRev = rev
		emit(Event{Topic: "situation", Sensitivity: "S1", TaskID: "", Data: map[string]any{
			"structured": true, "revision": rev,
		}})
	}
}

type Event struct {
	Seq         int64          `json:"seq"`
	Topic       string         `json:"topic"`
	Sensitivity string         `json:"sensitivity"`
	Requester   string         `json:"requester,omitempty"`
	DeptID      string         `json:"dept_id,omitempty"`
	TaskID      string         `json:"task_id,omitempty"`
	ApprovalID  string         `json:"approval_id,omitempty"`
	Data        map[string]any `json:"data"`
}
