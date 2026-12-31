package hub

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"agentos/core/audit"
	"agentos/core/governance"
	"agentos/core/orchestration"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type ActionPermissions struct {
	EstopGlobal bool `json:"estop_global"`
	EstopLocal  bool `json:"estop_local"`
	Takeover    bool `json:"takeover"`
	Replay      bool `json:"replay"`
	Ops         bool `json:"ops"`
	Approver    bool `json:"approver"`
	Auditor     bool `json:"auditor"`
	ReadOnly    bool `json:"read_only"`
}

type HandoffStep struct {
	TaskID         string `json:"task_id,omitempty"`
	StepID         string `json:"step_id"`
	Status         string `json:"status"`
	ToolName       string `json:"tool_name"`
	TouchpointID   string `json:"touchpoint_id,omitempty"`
	ApprovalID     string `json:"approval_id,omitempty"`
	ReceiptID      string `json:"receipt_id,omitempty"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	SideEffect     string `json:"side_effect,omitempty"`
	Params         any    `json:"params,omitempty"`
	PlanReason     string `json:"plan_reason,omitempty"`
	ExpectedImpact string `json:"expected_impact,omitempty"`
	Reason         string `json:"reason,omitempty"`
	Trimmed        bool   `json:"trimmed,omitempty"`
}

type HandoffView struct {
	Scope            string         `json:"scope"`
	Target           string         `json:"target"`
	GeneratedAtMs    int64          `json:"generated_at_ms"`
	TaskIDs          []string       `json:"task_ids"`
	Situation        map[string]any `json:"situation"`
	UnclosedSteps    []HandoffStep  `json:"unclosed_steps"`
	PendingApprovals []ApprovalView `json:"pending_approvals"`
	OperationSheet   []HandoffStep  `json:"operation_sheet"`
	Suggestions      []string       `json:"suggestions"`
}

type ConsoleBackend interface {
	QueryEvents(ctx context.Context, ident Identity, afterSeq int64, limit int) (map[string]any, *HubError)
	QueryPipeline(ctx context.Context, ident Identity) (map[string]any, *HubError)
	QueryReceipts(ctx context.Context, ident Identity, taskID string, limit int) (map[string]any, *HubError)
	Permissions(ident Identity) ActionPermissions
}

func (s *Service) Permissions(ident Identity) ActionPermissions {
	rp := s.d.Cfg.Security.Control.Roles
	auditor := s.isAuditor(ident)
	return ActionPermissions{
		EstopGlobal: s.canEngageGlobalEstop(ident),
		EstopLocal:  !auditor && hasAnyRole(ident.Roles, rp.EstopLocal),
		Takeover:    !auditor && hasAnyRole(ident.Roles, rp.Takeover),
		Replay:      !auditor && hasAnyRole(ident.Roles, rp.Replay),
		Ops:         !auditor && hasAnyRole(ident.Roles, rp.Ops),
		Approver:    !auditor && s.ApproverEligible(ident),
		Auditor:     auditor,
		ReadOnly:    auditor,
	}
}

func (s *Service) QueryEvents(ctx context.Context, ident Identity, afterSeq int64, limit int) (map[string]any, *HubError) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if afterSeq < 0 {
		afterSeq = 0
	}
	latest, err := s.d.Store.LastEventSeq()
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	start := uint64(afterSeq)
	if afterSeq == 0 && latest > uint64(limit) {
		start = latest - uint64(limit)
	}
	recs, err := s.d.Store.ReadEventsAfter(start, limit)
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	out := make([]map[string]any, 0, len(recs))
	for _, rec := range recs {
		ev, derr := rec.EventPB()
		if derr != nil {
			continue
		}
		sens := ev.Sensitivity
		if sens == "" {
			sens = "S3"
		}
		item := map[string]any{
			"seq": rec.Seq, "received_at_ms": rec.ReceivedAtMs,
			"source": ev.Source, "cursor": ev.Cursor, "touchpoint_id": ev.TouchpointId,
			"event_type": ev.EventType, "priority": ev.Priority.String(),
			"sensitivity": sens, "occurred_at_ms": ev.OccurredAtMs, "replay": ev.Replay,
		}
		if sensitivityAllowed(ident.MaxSensitivity, sens) {
			item["event_id"] = ev.EventId
			item["schema_id"] = ev.SchemaId
			item["schema_version"] = ev.SchemaVersion
			item["dedup_key"] = ev.DedupKey
			item["trace_id"] = ev.TraceId
			item["entity_id"] = ev.EntityId
			if len(ev.Payload) > 0 {
				var payload any
				if jerr := json.Unmarshal(ev.Payload, &payload); jerr == nil {
					item["payload"] = payload
				}
			}
		} else {
			item["trimmed"] = true
		}
		out = append(out, item)
	}
	return map[string]any{"events": out, "count": len(out), "latest_seq": latest, "after_seq": afterSeq}, nil
}

func (s *Service) QueryPipeline(ctx context.Context, ident Identity) (map[string]any, *HubError) {
	out := map[string]any{}
	if s.d.Cfg != nil && strings.TrimSpace(s.d.Cfg.CoreID) != "" {
		out["core_id"] = strings.TrimSpace(s.d.Cfg.CoreID)
	}
	funnel := map[string]int64{}
	if s.d.Funnel != nil {
		funnel = s.d.Funnel.Snapshot()
	}
	for _, k := range []string{
		"l1_entered", "l1_passed", "triggered", "estop_blocked", "takeover_blocked",
		"dropped_no_rule_match", "dropped_threshold_not_met", "dropped_storm_suppression",
		"trigger_no_match", "wakeup_quota_exceeded", "wakeup_limit_overrun",
		"wakeup_limit_warning", "wakeup_limit_exhausted",
		"cert_expiry_warning", "cert_expiry_critical",
	} {
		if _, ok := funnel[k]; !ok {
			funnel[k] = 0
		}
	}
	out["funnel"] = funnel
	consumers, err := s.d.Store.AllConsumerCursors()
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	if consumers == nil {
		consumers = map[string]uint64{}
	}
	out["consumers"] = consumers
	acked, _ := s.d.Store.AllAckedCursors()
	if acked == nil {
		acked = map[string]map[string]int64{}
	}
	out["acked_cursors"] = acked
	latest, _ := s.d.Store.LastEventSeq()
	out["latest_seq"] = latest
	minCursor := latest
	for _, c := range consumers {
		if c < minCursor {
			minCursor = c
		}
	}
	if len(consumers) == 0 {
		minCursor = latest
	}
	out["consumer_backlog"] = int64(latest) - int64(minCursor)
	if s.d.RuntimeStatus != nil {
		for k, v := range s.d.RuntimeStatus() {
			out[k] = v
		}
	}
	if s.d.GovernanceStatus != nil {
		for k, v := range s.d.GovernanceStatus() {
			out[k] = v
		}
	}
	if s.d.BridgeStatus != nil {
		if bst := s.d.BridgeStatus(); bst != nil {
			out["bridge"] = bst
		}
	}
	estops, _ := s.d.Gov.EstopState()
	activeEstops := make([]map[string]any, 0, len(estops))
	for _, r := range estops {
		activeEstops = append(activeEstops, map[string]any{
			"scope": r.Scope, "target": r.Target, "actor": r.Actor, "reason": r.Reason, "engaged_at_ms": r.EngagedAtMs,
		})
	}
	out["estop"] = activeEstops
	return out, nil
}

func (s *Service) QueryReceipts(ctx context.Context, ident Identity, taskID string, limit int) (map[string]any, *HubError) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if strings.TrimSpace(taskID) != "" {
		t, ok, err := s.d.State.GetTask(taskID)
		if err != nil {
			return nil, NewError(CodeInternal, err.Error())
		}
		if !ok || !s.canSeeTask(ident, t) {
			return nil, NewError(CodeTaskNotFound, "task not found")
		}
	}
	auditRecs, _ := s.d.Audit.List(0)
	reconcileByReceipt := map[string]string{}
	idemHitByReceipt := map[string]bool{}
	for _, r := range auditRecs {
		if r.ReceiptID == "" {
			continue
		}
		if r.EventType == audit.TypeReconcile && r.Decision != "" && reconcileByReceipt[r.ReceiptID] == "" {
			reconcileByReceipt[r.ReceiptID] = r.Decision
		}
		if r.EventType == audit.TypeReceipt && strings.Contains(r.Detail, "idempotent_replay=true") {
			idemHitByReceipt[r.ReceiptID] = true
		}
	}
	taskList, terr := s.d.State.ListTasks()
	if terr != nil {
		return nil, NewError(CodeInternal, terr.Error())
	}
	tasksByID := make(map[string]*orchestration.TaskState, len(taskList))
	for _, t := range taskList {
		tasksByID[t.TaskID] = t
	}
	out := make([]map[string]any, 0)
	err := s.d.Store.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BReceipts)).ForEach(func(k, v []byte) error {
			var r pb.Receipt
			if uerr := store.UnmarshalProto(v, &r); uerr != nil {
				return nil
			}
			if taskID != "" && r.TaskId != taskID {
				return nil
			}
			if r.TaskId == "" {
				return nil
			}
			t, ok := tasksByID[r.TaskId]
			if !ok || !s.canSeeTask(ident, t) {
				return nil
			}
			sigValid := false
			sigStatus := "unverified"
			if pub, perr := s.d.Reg.PublicKey(r.TouchpointId); perr == nil {
				if verr := sign.VerifyReceipt(pub, &r); verr == nil {
					sigValid = true
					sigStatus = "verified"
				} else {
					sigStatus = "invalid"
				}
			} else {
				sigStatus = "touchpoint_unknown"
			}
			reconcileStatus := r.ReconcileStatus
			if reconcileStatus == "" {
				if d, ok := reconcileByReceipt[r.ReceiptId]; ok {
					reconcileStatus = d
				} else {
					reconcileStatus = "pending"
				}
			}
			idemHit := r.IdempotentReplay || idemHitByReceipt[r.ReceiptId]
			stepReplay := false
			if st := t.FindStep(r.StepId); st != nil {
				stepReplay = st.IdempotentReplay
			}
			if stepReplay {
				idemHit = true
			}
			item := map[string]any{
				"receipt_id": r.ReceiptId, "command_id": r.CommandId, "task_id": r.TaskId,
				"run_id": r.RunId, "step_id": r.StepId, "idempotency_key": r.IdempotencyKey,
				"tool_name": r.ToolName, "kind": r.Kind, "decision": r.Decision, "outcome": r.Outcome,
				"args_digest": r.ArgsDigest, "result_digest": r.ResultDigest,
				"side_effect": r.SideEffect, "side_effect_desc": r.SideEffectDesc,
				"reconcile_status": reconcileStatus, "idempotent_replay": r.IdempotentReplay,
				"idempotency_hit": idemHit, "signature_valid": sigValid, "signature_status": sigStatus,
				"touchpoint_id": r.TouchpointId, "policy_version": r.PolicyVersion,
				"started_at_ms": r.StartedAtMs, "finished_at_ms": r.FinishedAtMs,
				"reason": r.Reason, "trace_id": r.TraceId,
			}
			if r.ResultJson != "" && sensitivityAllowed(ident.MaxSensitivity, taskSensitivity(t)) {
				item["result_json"] = r.ResultJson
			} else if r.ResultJson != "" {
				item["trimmed"] = true
			}
			out = append(out, item)
			return nil
		})
	})
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	sort.SliceStable(out, func(i, j int) bool {
		return asInt64(out[i]["finished_at_ms"]) > asInt64(out[j]["finished_at_ms"])
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return map[string]any{"receipts": out, "count": len(out)}, nil
}

func asInt64(v any) int64 {
	switch t := v.(type) {
	case int64:
		return t
	case int:
		return int64(t)
	case float64:
		return int64(t)
	case uint64:
		return int64(t)
	}
	return 0
}

func taskSensitivity(t *orchestration.TaskState) string {
	if t != nil && t.MaxSensitivity != "" {
		return t.MaxSensitivity
	}
	return "S3"
}

func (s *Service) approvalVisibility(ident Identity, rec *governance.ApprovalRecord) bool {
	if rec.Requester == ident.Subject || rec.DeptID == ident.DeptID || s.ApproverEligible(ident) || hasAnyRole(ident.Roles, s.readRoles()) {
		return true
	}
	return false
}

func jsonToAny(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	return v
}

func (s *Service) tasksForScope(scope, target string) []*orchestration.TaskState {
	tasks, err := s.d.State.ListTasks()
	if err != nil {
		return nil
	}
	out := []*orchestration.TaskState{}
	for _, t := range tasks {
		switch scope {
		case "task":
			if t.TaskID == target {
				out = append(out, t)
			}
		case "touchpoint":
			match := t.SourceTouchpoint == target
			if !match {
				for _, st := range t.Steps {
					if st.TouchpointID == target {
						match = true
						break
					}
				}
			}
			if match {
				out = append(out, t)
			}
		}
	}
	return out
}

func (s *Service) canSeeTakeover(ident Identity, rec TakeoverRecord) bool {
	if rec.Actor != "" && rec.Actor == ident.Subject {
		return true
	}
	if hasAnyRole(ident.Roles, s.readRoles()) {
		return true
	}
	switch rec.Scope {
	case "task":
		t, ok, err := s.d.State.GetTask(rec.Target)
		if err != nil || !ok {
			return false
		}
		return s.canSeeTask(ident, t)
	case "touchpoint":
		if s.d.Reg != nil {
			if info, ok := s.d.Reg.Get(rec.Target); ok && info.OwnerDept != "" && info.OwnerDept == ident.DeptID {
				return true
			}
		}
		for _, t := range s.tasksForScope("touchpoint", rec.Target) {
			if s.canSeeTask(ident, t) {
				return true
			}
		}
	}
	return false
}

func (s *Service) buildHandoff(ident Identity, scope, target string) *HandoffView {
	now := s.nowMs()
	view := &HandoffView{
		Scope: scope, Target: target, GeneratedAtMs: now,
		TaskIDs: []string{}, UnclosedSteps: []HandoffStep{}, PendingApprovals: []ApprovalView{},
		OperationSheet: []HandoffStep{}, Suggestions: []string{},
	}
	situation, herr := s.QuerySituation(context.Background(), ident)
	if herr == nil && situation != nil {
		view.Situation = situation
	} else {
		view.Situation = map[string]any{"situation": map[string]any{}}
	}
	tasks := s.tasksForScope(scope, target)
	taskSeen := map[string]bool{}
	for _, t := range tasks {
		if !s.canSeeTask(ident, t) {
			continue
		}
		taskSeen[t.TaskID] = true
		if view.TaskIDs == nil || !containsString(view.TaskIDs, t.TaskID) {
			view.TaskIDs = append(view.TaskIDs, t.TaskID)
		}
		if t.IsTerminal() {
			continue
		}
		allow := sensitivityAllowed(ident.MaxSensitivity, taskSensitivity(t))
		for _, st := range t.Steps {
			if st.Status == orchestration.StepSucceeded || st.Status == orchestration.StepFailed {
				continue
			}
			entry := HandoffStep{
				TaskID: t.TaskID, StepID: st.StepID, Status: st.Status, ToolName: st.ToolName,
				TouchpointID: st.TouchpointID, ApprovalID: st.ApprovalID, ReceiptID: st.ReceiptID,
				IdempotencyKey: st.IdempotencyKey, SideEffect: st.SideEffect, Reason: st.Reason,
			}
			if allow {
				entry.Params = jsonToAny(st.Params)
				entry.PlanReason = st.PlanReason
				entry.ExpectedImpact = st.ExpectedImpact
			} else {
				entry.Trimmed = true
			}
			view.UnclosedSteps = append(view.UnclosedSteps, entry)
			view.OperationSheet = append(view.OperationSheet, entry)
		}
	}
	approvals, herr := s.ListApprovals(context.Background(), ident, governance.ApprovalPending)
	if herr == nil {
		for _, a := range approvals {
			if taskSeen[a.TaskID] || (scope == "task" && a.TaskID == target) {
				view.PendingApprovals = append(view.PendingApprovals, a)
			}
		}
	}
	view.Suggestions = append(view.Suggestions, "自动执行与主动触发已禁用；星核仅提供信息、建议与操作单")
	if len(view.UnclosedSteps) > 0 {
		view.Suggestions = append(view.Suggestions, "存在未闭环 Step，请按操作单人工处置后交还控制权")
	}
	if len(view.PendingApprovals) > 0 {
		view.Suggestions = append(view.Suggestions, "存在待审批项，可在审批页查看风险、参数摘要与影响")
	}
	if len(tasks) == 0 {
		view.Suggestions = append(view.Suggestions, "当前范围内没有关联任务")
	}
	return view
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func handoffSummary(h *HandoffView) string {
	if h == nil {
		return "handoff=none"
	}
	return "handoff_tasks=" + strconv.Itoa(len(h.TaskIDs)) + " unclosed_steps=" + strconv.Itoa(len(h.UnclosedSteps)) + " pending_approvals=" + strconv.Itoa(len(h.PendingApprovals))
}
