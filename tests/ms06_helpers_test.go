package tests

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/core/hub"
	"agentos/northbound"
)

type stubTask struct {
	ID             string
	Status         string
	Reason         string
	Requester      string
	DeptID         string
	MaxSensitivity string
	Intent         string
	SkillRef       string
	ModelSummary   string
	Steps          []map[string]any
	ApprovalIDs    []string
	ManifestID     string
	ManifestHash   string
	TakenOver      bool
	TakenOverBy    string
	CreatedAtMs    int64
	UpdatedAtMs    int64
}

type stubIdem struct {
	digest string
	taskID string
}

type stubBackend struct {
	mu             sync.Mutex
	tokens         map[string]hub.Identity
	tasks          map[string]*stubTask
	taskOrder      []string
	approvals      map[string]*hub.ApprovalView
	events         []hub.Event
	seq            int64
	degradations   []hub.DegradationRecord
	takeovers      map[string]hub.TakeoverRecord
	estops         map[string]map[string]any
	idem           map[string]stubIdem
	auditRecords   []map[string]any
	unknown        []map[string]any
	situation      map[string]map[string]any
	registry       map[string]any
	approverRoles  []string
	allowedApprove map[string]bool
	taskSeq        int
	approvalSeq    int
	now            func() time.Time
}

func newStubBackend() *stubBackend {
	return &stubBackend{
		tokens: map[string]hub.Identity{}, tasks: map[string]*stubTask{},
		approvals: map[string]*hub.ApprovalView{}, takeovers: map[string]hub.TakeoverRecord{},
		estops: map[string]map[string]any{}, idem: map[string]stubIdem{},
		situation: map[string]map[string]any{}, registry: map[string]any{"touchpoints": []any{}},
		approverRoles: []string{"approver"}, allowedApprove: map[string]bool{"bob": true},
		now: time.Now,
	}
}

func (s *stubBackend) registerToken(token string, ident hub.Identity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ident.MaxSensitivity == "" {
		ident.MaxSensitivity = "S1"
	}
	s.tokens[token] = ident
}

func hasRoleIn(roles []string, want []string) bool {
	for _, r := range roles {
		if r == "*" {
			return true
		}
		for _, w := range want {
			if r == w {
				return true
			}
		}
	}
	return false
}

func rankSens(v string) int {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "S0":
		return 0
	case "S1":
		return 1
	case "S2":
		return 2
	case "S3":
		return 3
	default:
		return 0
	}
}

func (s *stubBackend) AuthenticateToken(raw string) (hub.Identity, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ident, ok := s.tokens[raw]
	if !ok {
		return hub.Identity{}, hub.NewError(hub.CodeAuthInvalid, "invalid idp token")
	}
	if len(ident.ActChain) == 0 {
		ident.ActChain = []string{ident.Subject, "agentos-core"}
	}
	return ident, nil
}

func cloneStubEventData(data map[string]any) map[string]any {
	raw, err := json.Marshal(data)
	if err == nil {
		var cp map[string]any
		if uerr := json.Unmarshal(raw, &cp); uerr == nil {
			return cp
		}
	}
	cp := map[string]any{}
	for k, v := range data {
		cp[k] = v
	}
	return cp
}

func (s *stubBackend) appendLocked(topic, sens, requester, dept, taskID, approvalID string, data map[string]any) {
	s.seq++
	s.events = append(s.events, hub.Event{
		Seq: s.seq, Topic: topic, Sensitivity: sens, Requester: requester,
		DeptID: dept, TaskID: taskID, ApprovalID: approvalID, Data: cloneStubEventData(data),
	})
}

func (s *stubBackend) AppendEvent(topic, sens, requester, dept, taskID, approvalID string, data map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appendLocked(topic, sens, requester, dept, taskID, approvalID, data)
}

func (s *stubBackend) taskEventDataLocked(t *stubTask, terminal bool) map[string]any {
	steps := make([]map[string]any, 0, len(t.Steps))
	for _, st := range t.Steps {
		steps = append(steps, st)
	}
	data := map[string]any{
		"task_id": t.ID, "state": t.Status, "status": t.Status, "run_id": "run-1",
		"steps": steps, "reason": t.Reason, "requester": t.Requester, "dept_id": t.DeptID,
		"intent_summary": t.Intent, "skill_ref": t.SkillRef, "terminal": terminal,
		"summary": t.ModelSummary, "manifest_id": t.ManifestID, "manifest_hash": t.ManifestHash,
		"taken_over": t.TakenOver, "taken_over_by": t.TakenOverBy, "updated_at_ms": t.UpdatedAtMs,
	}
	if terminal {
		artifacts := []map[string]any{}
		if t.ManifestID != "" {
			artifacts = append(artifacts, map[string]any{"name": "manifest", "ref": "manifest:" + t.ManifestID, "digest": t.ManifestHash})
		}
		data["artifacts"] = artifacts
		data["audit_receipt"] = map[string]any{"audit_id": "aud-stub-1", "seq": 1, "record_hash": "sha256:stub-audit-receipt"}
		if t.Status == "failed" && t.Reason != "" {
			data["error"] = map[string]any{"message": t.Reason}
		}
	}
	return data
}

func (s *stubBackend) approvalEventDataLocked(a *hub.ApprovalView) map[string]any {
	return map[string]any{
		"approval_id": a.ApprovalID, "task_id": a.TaskID, "run_id": a.RunID, "step_id": a.StepID,
		"tool_name": a.ToolName, "risk": a.Risk, "args_digest": a.ArgsDigest,
		"summary": a.RequestSummary, "request_summary": a.RequestSummary, "impact": a.Impact,
		"rollback": a.Rollback, "required_approvals": a.RequiredApprovals,
		"expires_at_ms": a.ExpiresAtMs, "status": a.Status, "approvers": a.Approvers,
		"requester": a.Requester, "dept_id": a.DeptID, "side_effect": a.SideEffect,
		"idempotency_key": a.IdempotencyKey, "created_at_ms": a.CreatedAtMs,
	}
}

func (s *stubBackend) SubmitIntent(ctx context.Context, ident hub.Identity, req hub.IntentRequest) (hub.IntentResult, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.Contains(req.Text, "FAIL:RATE") {
		e := hub.NewError(hub.CodeRateLimited, "rate limited by test trigger")
		e.RetryAfterMs = 1000
		return hub.IntentResult{}, e
	}
	if strings.Contains(req.Text, "FAIL:FORBIDDEN") {
		return hub.IntentResult{}, hub.NewError(hub.CodeForbidden, "forbidden by test trigger")
	}
	if strings.Contains(req.Text, "FAIL:UNAVAILABLE") {
		return hub.IntentResult{}, hub.NewError(hub.CodeStreamUnavailable, "orchestrator unavailable by test trigger")
	}
	if strings.TrimSpace(req.Text) == "" {
		return hub.IntentResult{}, hub.NewError(hub.CodeUnsupportedType, "intent text is required")
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" {
		return hub.IntentResult{}, hub.NewError(hub.CodeUnsupportedType, "idempotency_key is required")
	}
	raw, _ := json.Marshal(map[string]any{"text": req.Text, "hint": req.TaskHint, "attachments": req.Attachments, "refs": req.ContextRefs})
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	key := ident.Subject + "|" + req.IdempotencyKey
	if prev, ok := s.idem[key]; ok {
		if prev.digest != digest {
			return hub.IntentResult{}, hub.NewError(hub.CodeIdempotencyConflict, "same idempotency_key with different content")
		}
		t := s.tasks[prev.taskID]
		st := "received"
		if t != nil {
			st = t.Status
		}
		return hub.IntentResult{TaskID: prev.taskID, Status: st, IdempotencyKey: req.IdempotencyKey}, nil
	}
	s.taskSeq++
	taskID := fmt.Sprintf("task-stub-%03d", s.taskSeq)
	now := s.now().UnixMilli()
	skillRef := "stub/skill@1.0.0#sha256:stub"
	if req.TaskHint != nil && req.TaskHint.SkillID != "" {
		skillRef = "stub/" + req.TaskHint.SkillID + "@1.0.0#sha256:stub"
	}
	t := &stubTask{
		ID: taskID, Status: "received", Requester: ident.Subject, DeptID: ident.DeptID,
		MaxSensitivity: ident.MaxSensitivity, Intent: req.Text, SkillRef: skillRef,
		Steps: []map[string]any{
			{"step_id": "step-1", "title": "read", "tool_name": "svc.read_item", "status": "succeeded", "summary": "ok"},
			{"step_id": "step-2", "title": "write", "tool_name": "svc.write_item", "status": "pending", "summary": ""},
		},
		ApprovalIDs: []string{}, CreatedAtMs: now, UpdatedAtMs: now,
	}
	s.tasks[taskID] = t
	s.taskOrder = append(s.taskOrder, taskID)
	s.idem[key] = stubIdem{digest: digest, taskID: taskID}
	t.Status = "running"
	t.UpdatedAtMs = now + 1
	s.appendLocked("tasks", t.MaxSensitivity, t.Requester, t.DeptID, taskID, "", s.taskEventDataLocked(t, false))
	s.approvalSeq++
	approvalID := fmt.Sprintf("apr-stub-%03d", s.approvalSeq)
	expires := now + 600000
	a := &hub.ApprovalView{
		ApprovalID: approvalID, TaskID: taskID, RunID: "run-1", StepID: "step-2",
		ToolName: "svc.write_item", TouchpointID: "tp-stub", RequestSummary: "summary for " + req.Text,
		Risk: "reversible_write", SideEffect: "REVERSIBLE_WRITE", Rollback: "revert",
		Requester: ident.Subject, DeptID: ident.DeptID, Status: "pending",
		ArgsDigest: "sha256:args-" + taskID, IdempotencyKey: "idem-" + taskID,
		RequiredApprovals: 1, Approvers: []string{}, Actions: []map[string]any{},
		CreatedAtMs: now, ExpiresAtMs: expires, Sensitivity: "S1",
		Impact: "side_effect=REVERSIBLE_WRITE rollback=revert dept=" + ident.DeptID,
	}
	s.approvals[approvalID] = a
	t.ApprovalIDs = append(t.ApprovalIDs, approvalID)
	t.Status = "waiting_approval"
	t.UpdatedAtMs = now + 2
	t.Steps[1]["status"] = "waiting_approval"
	t.Steps[1]["approval_id"] = approvalID
	s.appendLocked("tasks", t.MaxSensitivity, t.Requester, t.DeptID, taskID, "", s.taskEventDataLocked(t, false))
	s.appendLocked("approvals", "S1", a.Requester, a.DeptID, taskID, approvalID, s.approvalEventDataLocked(a))
	s.appendLocked("notices", "S1", a.Requester, a.DeptID, taskID, approvalID, map[string]any{
		"notice_id": "notice-approval-" + approvalID, "severity": "high",
		"title": "Approval required: " + a.ToolName, "body": a.RequestSummary,
		"refs":        []string{"approval:" + approvalID, "task:" + taskID},
		"actions":     []map[string]any{{"kind": "approve", "approval_id": approvalID, "args_digest": a.ArgsDigest}},
		"approval_id": approvalID, "task_id": taskID, "args_digest": a.ArgsDigest, "requester": a.Requester,
	})
	return hub.IntentResult{TaskID: taskID, Status: "received", IdempotencyKey: req.IdempotencyKey}, nil
}

func (s *stubBackend) SensoryInput(ctx context.Context, ident hub.Identity, req hub.SensoryInputRequest) (hub.SensoryInputResult, *hub.HubError) {
	if strings.TrimSpace(req.Ref) == "" {
		return hub.SensoryInputResult{}, hub.NewError(hub.CodeUnsupportedType, "ref is required")
	}
	switch req.Kind {
	case "clarification_answer", "selection", "upload", "takeover_request":
	default:
		return hub.SensoryInputResult{}, hub.Errorf(hub.CodeUnsupportedType, "unknown sensory.input kind %q", req.Kind)
	}
	return hub.SensoryInputResult{Ref: req.Ref, Kind: req.Kind, Status: "accepted"}, nil
}

func (s *stubBackend) eligible(ident hub.Identity) bool {
	if s.allowedApprove[ident.Subject] {
		return true
	}
	return hasRoleIn(ident.Roles, s.approverRoles)
}

func (s *stubBackend) DecideApproval(ctx context.Context, ident hub.Identity, req hub.ApprovalDecisionRequest) (hub.ApprovalDecisionResult, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.Decision != "approved" && req.Decision != "rejected" {
		return hub.ApprovalDecisionResult{}, hub.Errorf(hub.CodeUnsupportedType, "invalid decision %q", req.Decision)
	}
	a, ok := s.approvals[req.ApprovalID]
	if !ok {
		return hub.ApprovalDecisionResult{}, hub.Errorf(hub.CodeNotFound, "approval %s not found", req.ApprovalID)
	}
	if req.Ticket != "" {
		if valid, why := s.VerifyTicket(req.Ticket, req.ApprovalID, req.ArgsDigest); !valid {
			return hub.ApprovalDecisionResult{}, hub.NewError(hub.CodeApprovalForbidden, "invalid ticket: "+why)
		}
	}
	if strings.TrimSpace(req.ArgsDigest) == "" || req.ArgsDigest != a.ArgsDigest {
		return hub.ApprovalDecisionResult{}, hub.NewError(hub.CodeApprovalArgsMismatch, "args_digest mismatch")
	}
	if a.Status != "pending" {
		e := hub.Errorf(hub.CodeApprovalNotPending, "approval not pending: %s", a.Status)
		e.Approval = map[string]any{"status": a.Status}
		return hub.ApprovalDecisionResult{}, e
	}
	if ident.Subject == a.Requester {
		return hub.ApprovalDecisionResult{}, hub.NewError(hub.CodeApprovalForbidden, "requester cannot approve own action")
	}
	if !s.eligible(ident) {
		return hub.ApprovalDecisionResult{}, hub.NewError(hub.CodeApprovalForbidden, "approver not allowed")
	}
	for _, ap := range a.Approvers {
		if ap == ident.Subject {
			return hub.ApprovalDecisionResult{}, hub.NewError(hub.CodeApprovalForbidden, "approver already approved")
		}
	}
	now := s.now().UnixMilli()
	a.Approvers = append(a.Approvers, ident.Subject)
	a.DecidedAtMs = now
	t := s.tasks[a.TaskID]
	if req.Decision == "rejected" {
		a.Status = "rejected"
		if t != nil {
			t.Status = "failed"
			t.Reason = "approval_rejected"
			t.UpdatedAtMs = now
		}
		s.appendLocked("approvals", "S1", a.Requester, a.DeptID, a.TaskID, a.ApprovalID, s.approvalEventDataLocked(a))
		if t != nil {
			s.appendLocked("tasks", t.MaxSensitivity, t.Requester, t.DeptID, t.ID, "", s.taskEventDataLocked(t, true))
		}
		return hub.ApprovalDecisionResult{
			ApprovalID: a.ApprovalID, TaskID: a.TaskID, Status: a.Status, ArgsDigest: a.ArgsDigest,
			Final: true, Approvers: append([]string(nil), a.Approvers...), RequiredApprovals: a.RequiredApprovals, Signaled: true,
		}, nil
	}
	a.Status = "approved"
	if t != nil {
		t.Status = "succeeded"
		t.ModelSummary = "completed by stub backend"
		t.ManifestID = "manifest-" + t.ID
		t.ManifestHash = "sha256:manifest-" + t.ID
		t.UpdatedAtMs = now
		if len(t.Steps) > 1 {
			t.Steps[1]["status"] = "succeeded"
			t.Steps[1]["summary"] = "done"
			t.Steps[1]["outcome"] = "succeeded"
		}
	}
	s.appendLocked("approvals", "S1", a.Requester, a.DeptID, a.TaskID, a.ApprovalID, s.approvalEventDataLocked(a))
	if t != nil {
		s.appendLocked("tasks", t.MaxSensitivity, t.Requester, t.DeptID, t.ID, "", s.taskEventDataLocked(t, true))
	}
	return hub.ApprovalDecisionResult{
		ApprovalID: a.ApprovalID, TaskID: a.TaskID, Status: a.Status, ArgsDigest: a.ArgsDigest,
		Final: true, Approvers: append([]string(nil), a.Approvers...), RequiredApprovals: a.RequiredApprovals, Signaled: true,
	}, nil
}

func (s *stubBackend) GetApproval(ctx context.Context, ident hub.Identity, approvalID string) (hub.ApprovalView, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.approvals[approvalID]
	if !ok {
		return hub.ApprovalView{}, hub.Errorf(hub.CodeNotFound, "approval %s not found", approvalID)
	}
	if ident.Subject != a.Requester && ident.DeptID != a.DeptID && !hasRoleIn(ident.Roles, []string{"*"}) && !s.eligible(ident) {
		return hub.ApprovalView{}, hub.Errorf(hub.CodeNotFound, "approval %s not found", approvalID)
	}
	return *a, nil
}

func (s *stubBackend) ListApprovals(ctx context.Context, ident hub.Identity, status string) ([]hub.ApprovalView, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.approvals))
	for id := range s.approvals {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := []hub.ApprovalView{}
	for _, id := range ids {
		a := s.approvals[id]
		if status != "" && a.Status != status {
			continue
		}
		if ident.Subject != a.Requester && ident.DeptID != a.DeptID && !s.eligible(ident) && !hasRoleIn(ident.Roles, []string{"*", "platform_ops", "oncall", "security_oncall"}) {
			continue
		}
		out = append(out, *a)
	}
	return out, nil
}

func (s *stubBackend) CancelTask(ctx context.Context, ident hub.Identity, taskID, reason string) (hub.CancelResult, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[taskID]
	if !ok {
		return hub.CancelResult{}, hub.NewError(hub.CodeTaskNotFound, "task not found")
	}
	if t.Requester != ident.Subject && !hasRoleIn(ident.Roles, []string{"platform_ops", "oncall"}) {
		return hub.CancelResult{}, hub.NewError(hub.CodeForbidden, "only requester or ops may cancel")
	}
	if t.Status == "succeeded" || t.Status == "failed" || t.Status == "canceled" || t.Status == "rejected" {
		return hub.CancelResult{}, hub.Errorf(hub.CodeCancelNotAllowed, "task is already %s", t.Status)
	}
	now := s.now().UnixMilli()
	t.Status = "canceled"
	t.Reason = "canceled: " + reason
	t.UpdatedAtMs = now
	for _, id := range t.ApprovalIDs {
		if a, ok := s.approvals[id]; ok && a.Status == "pending" {
			a.Status = "canceled"
			a.DecidedAtMs = now
			s.appendLocked("approvals", "S1", a.Requester, a.DeptID, a.TaskID, a.ApprovalID, s.approvalEventDataLocked(a))
		}
	}
	s.appendLocked("tasks", t.MaxSensitivity, t.Requester, t.DeptID, t.ID, "", s.taskEventDataLocked(t, true))
	return hub.CancelResult{TaskID: taskID, Status: t.Status, Reason: reason}, nil
}

func (s *stubBackend) RequestTakeover(ctx context.Context, ident hub.Identity, scope, target, reason string) (hub.TakeoverResult, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !hasRoleIn(ident.Roles, []string{"domain_owner", "oncall"}) {
		return hub.TakeoverResult{}, hub.Errorf(hub.CodeTakeoverForbidden, "principal %q lacks takeover role", ident.Subject)
	}
	if (scope != "task" && scope != "touchpoint") || strings.TrimSpace(target) == "" {
		return hub.TakeoverResult{}, hub.NewError(hub.CodeUnsupportedType, "scope must be task or touchpoint and target is required")
	}
	if scope == "task" {
		t, ok := s.tasks[target]
		if !ok {
			return hub.TakeoverResult{}, hub.NewError(hub.CodeTaskNotFound, "task not found")
		}
		t.TakenOver = true
		t.TakenOverBy = ident.Subject
		s.appendLocked("tasks", t.MaxSensitivity, t.Requester, t.DeptID, t.ID, "", s.taskEventDataLocked(t, false))
	}
	now := s.now().UnixMilli()
	rec := hub.TakeoverRecord{Scope: scope, Target: target, Actor: ident.Subject, Reason: reason, AtMs: now}
	s.takeovers[scope+":"+target] = rec
	return hub.TakeoverResult{Scope: scope, Target: target, Actor: ident.Subject, Reason: reason, Active: true, AtMs: now}, nil
}

func (s *stubBackend) ReleaseTakeover(ctx context.Context, ident hub.Identity, scope, target string) (hub.TakeoverResult, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !hasRoleIn(ident.Roles, []string{"domain_owner", "oncall"}) {
		return hub.TakeoverResult{}, hub.Errorf(hub.CodeTakeoverForbidden, "principal %q lacks takeover role", ident.Subject)
	}
	key := scope + ":" + target
	if _, ok := s.takeovers[key]; !ok {
		return hub.TakeoverResult{}, hub.NewError(hub.CodeNotFound, "takeover not active")
	}
	delete(s.takeovers, key)
	if scope == "task" {
		if t, ok := s.tasks[target]; ok {
			t.TakenOver = false
			t.TakenOverBy = ""
			s.appendLocked("tasks", t.MaxSensitivity, t.Requester, t.DeptID, t.ID, "", s.taskEventDataLocked(t, false))
		}
	}
	return hub.TakeoverResult{Scope: scope, Target: target, Actor: ident.Subject, Active: false}, nil
}

func (s *stubBackend) ListTakeovers(ctx context.Context, ident hub.Identity) ([]hub.TakeoverRecord, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []hub.TakeoverRecord{}
	for _, r := range s.takeovers {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Target < out[j].Target })
	return out, nil
}

func (s *stubBackend) estopRoleOK(scope string, roles []string) bool {
	if scope == "global" {
		return hasRoleIn(roles, []string{"oncall", "security_oncall", "platform_ops"})
	}
	return hasRoleIn(roles, []string{"domain_owner", "oncall", "security_oncall"})
}

func (s *stubBackend) EngageEstop(ctx context.Context, ident hub.Identity, scope, target, reason string) (hub.EstopResult, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if scope != "global" && scope != "touchpoint" && scope != "task" {
		return hub.EstopResult{}, hub.Errorf(hub.CodeUnsupportedType, "invalid estop scope %q", scope)
	}
	if scope != "global" && strings.TrimSpace(target) == "" {
		return hub.EstopResult{}, hub.NewError(hub.CodeUnsupportedType, "target is required")
	}
	allowed := s.estopRoleOK(scope, ident.Roles)
	if scope == "global" && strings.TrimSpace(ident.Subject) != "" && !hasRoleIn(ident.Roles, []string{"auditor"}) {
		allowed = true
	}
	if !allowed {
		return hub.EstopResult{}, hub.NewError(hub.CodeForbidden, "principal lacks estop role")
	}
	key := scope
	if target != "" {
		key += ":" + target
	}
	s.estops[key] = map[string]any{"scope": scope, "target": target, "actor": ident.Subject, "reason": reason}
	signaled := 0
	now := s.now().UnixMilli()
	for _, t := range s.tasks {
		if t.Status == "succeeded" || t.Status == "failed" || t.Status == "canceled" || t.Status == "rejected" {
			continue
		}
		match := scope == "global" || (scope == "task" && t.ID == target) || (scope == "touchpoint" && strings.Contains(t.SkillRef, target))
		if !match {
			continue
		}
		t.Status = "canceled"
		t.Reason = "estop: " + reason
		t.UpdatedAtMs = now
		for _, id := range t.ApprovalIDs {
			if a, ok := s.approvals[id]; ok && a.Status == "pending" {
				a.Status = "canceled"
				a.DecidedAtMs = now
				s.appendLocked("approvals", "S1", a.Requester, a.DeptID, a.TaskID, a.ApprovalID, s.approvalEventDataLocked(a))
			}
		}
		s.appendLocked("tasks", t.MaxSensitivity, t.Requester, t.DeptID, t.ID, "", s.taskEventDataLocked(t, true))
		signaled++
	}
	return hub.EstopResult{Scope: scope, Target: target, Reason: reason, Active: true, Signaled: signaled}, nil
}

func (s *stubBackend) ReleaseEstop(ctx context.Context, ident hub.Identity, scope, target string) (hub.EstopResult, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.estopRoleOK(scope, ident.Roles) {
		return hub.EstopResult{}, hub.NewError(hub.CodeForbidden, "principal lacks estop role")
	}
	key := scope
	if target != "" {
		key += ":" + target
	}
	if _, ok := s.estops[key]; !ok {
		return hub.EstopResult{}, hub.NewError(hub.CodeUnsupportedType, "estop not engaged")
	}
	delete(s.estops, key)
	return hub.EstopResult{Scope: scope, Target: target, Active: false}, nil
}

func (s *stubBackend) GetEstop(ctx context.Context, ident hub.Identity) ([]map[string]any, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, v := range s.estops {
		out = append(out, v)
	}
	return out, nil
}

func (s *stubBackend) taskMapLocked(ident hub.Identity, t *stubTask) map[string]any {
	steps := make([]any, 0, len(t.Steps))
	for _, st := range t.Steps {
		cp := map[string]any{}
		for k, v := range st {
			cp[k] = v
		}
		steps = append(steps, cp)
	}
	approvals := make([]any, 0, len(t.ApprovalIDs))
	for _, id := range t.ApprovalIDs {
		if a, ok := s.approvals[id]; ok {
			approvals = append(approvals, map[string]any{"approval_id": a.ApprovalID, "status": a.Status, "args_digest": a.ArgsDigest})
		}
	}
	out := map[string]any{
		"task_id": t.ID, "run_id": "run-1", "status": t.Status, "reason": t.Reason,
		"requester": t.Requester, "dept_id": t.DeptID, "max_sensitivity": t.MaxSensitivity,
		"intent_summary": t.Intent, "skill_ref": t.SkillRef, "model_summary": t.ModelSummary,
		"steps": steps, "approval_ids": t.ApprovalIDs, "approvals": approvals,
		"manifest_id": t.ManifestID, "manifest_hash": t.ManifestHash,
		"taken_over": t.TakenOver, "taken_over_by": t.TakenOverBy,
		"created_at_ms": t.CreatedAtMs, "updated_at_ms": t.UpdatedAtMs,
		"audit_receipt": map[string]any{"audit_id": "aud-stub-1", "seq": 1, "record_hash": "sha256:stub-audit-receipt"},
	}
	if !hasRoleIn(ident.Roles, []string{"*"}) && rankSens(t.MaxSensitivity) > rankSens(ident.MaxSensitivity) {
		out["trimmed"] = true
		for _, st := range out["steps"].([]any) {
			if m, ok := st.(map[string]any); ok {
				delete(m, "params")
			}
		}
	}
	return out
}

func (s *stubBackend) visible(ident hub.Identity, t *stubTask) bool {
	if t.Requester == ident.Subject || t.DeptID == ident.DeptID {
		return true
	}
	return hasRoleIn(ident.Roles, []string{"*", "platform_ops", "oncall", "security_oncall", "domain_owner"})
}

func (s *stubBackend) QueryTask(ctx context.Context, ident hub.Identity, taskID string) (map[string]any, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tasks[taskID]
	if !ok || !s.visible(ident, t) {
		return nil, hub.NewError(hub.CodeTaskNotFound, "task not found")
	}
	return s.taskMapLocked(ident, t), nil
}

func (s *stubBackend) ListTasks(ctx context.Context, ident hub.Identity, filter hub.TaskFilter) ([]map[string]any, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	skipped := 0
	for _, id := range s.taskOrder {
		t := s.tasks[id]
		if t == nil || !s.visible(ident, t) {
			continue
		}
		if filter.Status != "" && t.Status != filter.Status {
			continue
		}
		if filter.Offset > 0 && skipped < filter.Offset {
			skipped++
			continue
		}
		out = append(out, s.taskMapLocked(ident, t))
		if filter.Limit > 0 && len(out) >= filter.Limit {
			break
		}
	}
	return out, nil
}

func (s *stubBackend) QuerySituation(ctx context.Context, ident hub.Identity) (map[string]any, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := map[string]any{}
	for k, v := range s.situation {
		cp := map[string]any{}
		for kk, vv := range v {
			cp[kk] = vv
		}
		sens, _ := cp["sensitivity"].(string)
		if sens == "" {
			sens = "S1"
		}
		if rankSens(sens) > rankSens(ident.MaxSensitivity) {
			items[k] = map[string]any{
				"entity_id": cp["entity_id"], "last_seen_ms": cp["last_seen_ms"],
				"event_count": cp["event_count"], "sensitivity": sens, "trimmed": true,
			}
			continue
		}
		items[k] = cp
	}
	return map[string]any{"situation": items}, nil
}

func (s *stubBackend) QueryRegistry(ctx context.Context, ident hub.Identity) (map[string]any, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.registry, nil
}

func (s *stubBackend) QueryAudit(ctx context.Context, ident hub.Identity, limit int) (map[string]any, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, r := range s.auditRecords {
		if hasRoleIn(ident.Roles, []string{"*", "platform_ops", "oncall", "security_oncall"}) {
			out = append(out, r)
			continue
		}
		if fmt.Sprint(r["requester_id"]) == ident.Subject {
			out = append(out, r)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return map[string]any{"records": out, "count": len(out), "chain": map[string]any{"valid": true, "count": len(out)}}, nil
}

func (s *stubBackend) QueryUnknown(ctx context.Context, ident hub.Identity) ([]map[string]any, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any{}, s.unknown...), nil
}

func (s *stubBackend) ResolveUnknown(ctx context.Context, ident hub.Identity, req hub.ResolveUnknownRequest) (map[string]any, *hub.HubError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !hasRoleIn(ident.Roles, []string{"platform_ops", "oncall"}) {
		return nil, hub.NewError(hub.CodeForbidden, "ops role required")
	}
	for _, u := range s.unknown {
		if fmt.Sprint(u["task_id"]) == req.TaskID && fmt.Sprint(u["run_id"]) == req.RunID && fmt.Sprint(u["step_id"]) == req.StepID {
			if u["status"] != "pending_manual_reconciliation" {
				return nil, hub.NewError(hub.CodeConflict, "already resolved")
			}
			u["status"] = "resolved_" + req.Resolution
			u["resolution"] = req.Resolution
			return u, nil
		}
	}
	return nil, hub.NewError(hub.CodeNotFound, "unknown record not found")
}

func (s *stubBackend) ApproverEligible(ident hub.Identity) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.eligible(ident)
}

func (s *stubBackend) PollEvents(ctx context.Context, afterSeq int64) ([]hub.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []hub.Event{}
	for _, ev := range s.events {
		if ev.Seq > afterSeq {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (s *stubBackend) RecordDegradation(ctx context.Context, ident hub.Identity, rec hub.DegradationRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.degradations = append(s.degradations, rec)
	s.auditRecords = append(s.auditRecords, map[string]any{
		"event_type": "degradation", "decision": "degraded", "requester_id": ident.Subject,
		"dept_id": ident.DeptID, "detail": fmt.Sprintf("degraded:%s:%s->%s", rec.Capability, rec.From, rec.To),
		"capability": rec.Capability, "session_id": rec.SessionID,
	})
	return nil
}

func (s *stubBackend) degradationList() []hub.DegradationRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]hub.DegradationRecord(nil), s.degradations...)
}

func (s *stubBackend) SignTicket(approvalID, argsDigest string, expiresAtMs int64) (string, error) {
	if expiresAtMs <= 0 {
		expiresAtMs = s.now().UnixMilli() + 600000
	}
	raw := fmt.Sprintf("%s|%s|%d", approvalID, argsDigest, expiresAtMs)
	return base64.RawURLEncoding.EncodeToString([]byte(raw)), nil
}

func (s *stubBackend) VerifyTicket(ticket, approvalID, argsDigest string) (bool, string) {
	raw, err := base64.RawURLEncoding.DecodeString(ticket)
	if err != nil {
		return false, "malformed ticket"
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != 3 {
		return false, "malformed ticket"
	}
	if parts[0] != approvalID {
		return false, "approval_id mismatch"
	}
	if argsDigest != "" && parts[1] != argsDigest {
		return false, "args_digest mismatch"
	}
	var exp int64
	_, _ = fmt.Sscanf(parts[2], "%d", &exp)
	if exp > 0 && s.now().UnixMilli() > exp {
		return false, "ticket expired"
	}
	return true, ""
}

func (s *stubBackend) setToken(t *testing.T, token string, ident hub.Identity) {
	t.Helper()
	s.registerToken(token, ident)
}

func (s *stubBackend) addSituationRecord(key string, rec map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.situation[key] = rec
}

func (s *stubBackend) addAuditRecord(rec map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.auditRecords = append(s.auditRecords, rec)
}

func (s *stubBackend) addUnknownRecord(rec map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unknown = append(s.unknown, rec)
}

func newTestHubServer(t *testing.T, configure func(*northbound.Options)) (*httptest.Server, *northbound.Server, *stubBackend, *tls.Config, string) {
	t.Helper()
	stub := newStubBackend()
	opts := northbound.Options{
		Backend: stub, MaxMessageBytes: 4096, MaxUploadBytes: 512, MaxSubscriptions: 2,
		PollInterval: 15 * time.Millisecond, SessionTTL: 5 * time.Minute, UploadDir: t.TempDir(),
	}
	if configure != nil {
		configure(&opts)
	}
	hubSrv := northbound.NewServer(opts)
	ts := httptest.NewTLSServer(hubSrv)
	hubSrv.SetBaseURL(ts.URL)
	pool := x509.NewCertPool()
	pool.AddCert(ts.Certificate())
	tlsCfg := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	u, _ := url.Parse(ts.URL)
	tlsCfg.ServerName = u.Hostname()
	t.Cleanup(func() {
		ts.Close()
		hubSrv.Stop()
	})
	return ts, hubSrv, stub, tlsCfg, ts.URL
}

func restCall(t *testing.T, base string, tlsCfg *tls.Config, method, path, token string, body any) (map[string]any, int) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		switch b := body.(type) {
		case []byte:
			rd = bytes.NewReader(b)
		case string:
			rd = strings.NewReader(b)
		default:
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rd = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out, resp.StatusCode
}

func rawWSCall(t *testing.T, base string, tlsCfg *tls.Config, token string) *northbound.WSConn {
	t.Helper()
	wsURL := strings.Replace(base, "https://", "wss://", 1) + "/hub/v1/ws"
	conn, _, err := northbound.DialWS(context.Background(), wsURL, tlsCfg, nil)
	if err != nil {
		t.Fatalf("raw ws dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func rawSendEnv(t *testing.T, conn *northbound.WSConn, typ, id string, payload any) {
	t.Helper()
	rawPayload, _ := json.Marshal(payload)
	env := map[string]any{
		"v": "hub.v1", "id": id, "type": typ, "ts_ms": time.Now().UnixMilli(),
		"payload": json.RawMessage(rawPayload),
	}
	raw, _ := json.Marshal(env)
	if err := conn.WriteText(raw); err != nil {
		t.Fatalf("raw ws write: %v", err)
	}
}

func rawReadEnv(t *testing.T, conn *northbound.WSConn, timeout time.Duration) map[string]any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	raw, err := conn.ReadText()
	if err != nil {
		t.Fatalf("raw ws read: %v", err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("raw ws decode: %v", err)
	}
	return out
}

func dialTestClient(t *testing.T, base string, tlsCfg *tls.Config, token string, caps *northbound.HelloCapabilities) (*northbound.Client, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return northbound.Dial(ctx, base, northbound.ClientOptions{
		Token: token, ClientID: "test-client", ClientType: "web", Capabilities: caps, TLSConfig: tlsCfg,
	})
}

func mustDialClient(t *testing.T, base string, tlsCfg *tls.Config, token string, caps *northbound.HelloCapabilities) *northbound.Client {
	t.Helper()
	c, err := dialTestClient(t, base, tlsCfg, token, caps)
	if err != nil {
		t.Fatalf("dial hub client: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func boolPtr(v bool) *bool { return &v }

func fullCaps() *northbound.HelloCapabilities {
	return &northbound.HelloCapabilities{
		Streaming: boolPtr(true), ApprovalUI: boolPtr(true), RichMedia: boolPtr(true), Push: boolPtr(true),
		Async: boolPtr(true), MaxMessageBytes: 65536,
	}
}

func waitForEnvelope(t *testing.T, c *northbound.Client, timeout time.Duration, pred func(northbound.Envelope) bool) northbound.Envelope {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case <-deadline:
			t.Fatalf("timeout waiting for matching envelope")
		case env, ok := <-c.Events():
			if !ok {
				t.Fatalf("client events closed while waiting")
			}
			if pred(env) {
				return env
			}
		}
	}
}

func waitForEnvelopeType(t *testing.T, c *northbound.Client, timeout time.Duration, typ string, pred func(map[string]any) bool) (northbound.Envelope, map[string]any) {
	t.Helper()
	var outEnv northbound.Envelope
	var outData map[string]any
	waitForEnvelope(t, c, timeout, func(env northbound.Envelope) bool {
		if env.Type != typ {
			return false
		}
		data := map[string]any{}
		_ = json.Unmarshal(env.Payload, &data)
		if pred != nil && !pred(data) {
			return false
		}
		outEnv = env
		outData = data
		return true
	})
	return outEnv, outData
}

func asList(v any) []any {
	if list, ok := v.([]any); ok {
		return list
	}
	if list, ok := v.([]map[string]any); ok {
		out := make([]any, len(list))
		for i := range list {
			out[i] = list[i]
		}
		return out
	}
	return []any{}
}

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func asStr(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	default:
		return fmt.Sprint(t)
	}
}

func findStubDegradations(list []hub.DegradationRecord, capability string) *hub.DegradationRecord {
	for i := range list {
		if list[i].Capability == capability {
			return &list[i]
		}
	}
	return nil
}
