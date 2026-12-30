package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/notify"
	"agentos/core/orchestration"
	"agentos/core/store"
	"agentos/shared/federation"
	"agentos/shared/obs"
)

type ApprovalNotifier interface {
	Notify(notice notify.Notice) bool
	ReminderDue(approvalID string, expiresAtMs, nowMs, remindBeforeMs int64) bool
}

func approvalToView(rec *governance.ApprovalRecord, sens string, nowMs int64) ApprovalView {
	actions := make([]map[string]any, 0, len(rec.Actions))
	for _, a := range rec.Actions {
		actions = append(actions, map[string]any{"approver": a.Approver, "decision": a.Decision, "comment": a.Comment, "at_ms": a.AtMs})
	}
	if rec.Approvers == nil {
		rec.Approvers = []string{}
	}
	impact := fmt.Sprintf("side_effect=%s rollback=%s dept=%s", rec.SideEffect, rec.Rollback, rec.DeptID)
	status := rec.Status
	if status == governance.ApprovalPending && rec.ExpiresAtMs > 0 && nowMs > rec.ExpiresAtMs {
		status = governance.ApprovalExpired
	}
	var originTaskRef *federation.OriginTaskRef
	if rec.OriginTaskRef != nil {
		cp := *rec.OriginTaskRef
		originTaskRef = &cp
	}
	return ApprovalView{
		ApprovalID: rec.ApprovalID, TaskID: rec.TaskID, RunID: rec.RunID, StepID: rec.StepID,
		ToolName: rec.ToolName, TouchpointID: rec.TouchpointID, RequestSummary: rec.RequestSummary,
		Risk: rec.Risk, SideEffect: rec.SideEffect, Rollback: rec.Rollback, Requester: rec.Requester,
		DeptID: rec.DeptID, Status: status, ArgsDigest: rec.ArgsDigest, IdempotencyKey: rec.IdempotencyKey,
		RequiredApprovals: rec.RequiredApprovals, Approvers: append([]string(nil), rec.Approvers...),
		Actions: actions, CreatedAtMs: rec.CreatedAtMs, ExpiresAtMs: rec.ExpiresAtMs,
		DecidedAtMs: rec.DecidedAtMs, PolicyVersion: rec.PolicyVersion, Sensitivity: sens, Impact: impact,
		CorrelationID: rec.CorrelationID, OriginTaskRef: originTaskRef,
		ExecutionMode: rec.ExecutionMode, BoundedSummary: rec.BoundedSummary,
		SamplingRate: rec.SamplingRate, S3Excluded: rec.S3Excluded,
	}
}

func (s *Service) approvalViewFor(ident Identity, rec *governance.ApprovalRecord) ApprovalView {
	sens := s.approvalSensitivity(rec)
	v := approvalToView(rec, sens, s.nowMs())
	if !sensitivityAllowed(ident.MaxSensitivity, sens) {
		v.RequestSummary = ""
		v.Impact = ""
		v.Rollback = ""
		v.ArgsDigest = ""
		v.IdempotencyKey = ""
		v.Actions = []map[string]any{}
		v.Trimmed = true
	}
	return v
}

type BreakGlassStep struct {
	StepID         string `json:"step_id"`
	ToolName       string `json:"tool_name"`
	Status         string `json:"status"`
	Params         any    `json:"params,omitempty"`
	PlanReason     string `json:"plan_reason,omitempty"`
	ExpectedImpact string `json:"expected_impact,omitempty"`
}

type BreakGlassView struct {
	ApprovalID     string           `json:"approval_id"`
	TaskID         string           `json:"task_id"`
	RunID          string           `json:"run_id"`
	StepID         string           `json:"step_id"`
	ToolName       string           `json:"tool_name"`
	RequestSummary string           `json:"request_summary"`
	Impact         string           `json:"impact"`
	Rollback       string           `json:"rollback"`
	Risk           string           `json:"risk"`
	SideEffect     string           `json:"side_effect"`
	Sensitivity    string           `json:"sensitivity"`
	ArgsDigest     string           `json:"args_digest"`
	IdempotencyKey string           `json:"idempotency_key"`
	ManifestID     string           `json:"manifest_id,omitempty"`
	ManifestHash   string           `json:"manifest_hash,omitempty"`
	IntentSummary  string           `json:"intent_summary,omitempty"`
	Steps          []BreakGlassStep `json:"steps"`
	GrantedAtMs    int64            `json:"granted_at_ms"`
	ExpiresAtMs    int64            `json:"expires_at_ms"`
	AuditID        string           `json:"audit_id"`
	AuditSeq       uint64           `json:"audit_seq"`
}

func (s *Service) BreakGlassApproval(ctx context.Context, ident Identity, approvalID, reason string) (map[string]any, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return nil, herr
	}
	if strings.TrimSpace(reason) == "" {
		return nil, NewError(CodeUnsupportedType, "break-glass reason is required")
	}
	if err := config.ValidateCredential(reason); err != nil {
		return nil, NewError(CodeUnsupportedType, "break-glass reason rejected by content policy: "+err.Error())
	}
	rec, ok, err := s.d.Gov.GetApproval(approvalID)
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	if !ok {
		return nil, Errorf(CodeNotFound, "approval %s not found", approvalID)
	}
	if !s.ApproverEligible(ident) {
		return nil, Errorf(CodeApprovalForbidden, "principal %q is not an eligible approver for break-glass reveal", ident.Subject)
	}
	if rec.Status != governance.ApprovalPending || (rec.ExpiresAtMs > 0 && s.nowMs() > rec.ExpiresAtMs) {
		return nil, Errorf(CodeApprovalNotPending, "approval %s is not pending", approvalID)
	}
	sens := s.approvalSensitivity(rec)
	if sensitivityAllowed(ident.MaxSensitivity, sens) {
		return nil, NewError(CodeUnsupportedType, "approval is already within caller sensitivity ceiling")
	}
	now := s.nowMs()
	expires := now + 60000
	auditRec, err := s.d.Audit.Append(audit.Record{
		EventType: audit.TypeApproval, DeptID: rec.DeptID, RequesterID: ident.Subject,
		Principal: &audit.Principal{UserID: ident.Subject, ClientID: ident.ClientID, AgentID: "northbound"},
		TokenID:   ident.JTI, ActChain: append([]string(nil), ident.ActChain...),
		TaskID: rec.TaskID, RunID: rec.RunID, StepID: rec.StepID,
		TouchpointID: rec.TouchpointID, ApprovalTicketID: rec.ApprovalID,
		PolicyIDVersion: rec.PolicyVersion, Decision: "break_glass_revealed",
		ArgsDigest: rec.ArgsDigest, IdempotencyKey: rec.IdempotencyKey,
		TraceID: obs.TraceIDFromContext(ctx),
		Detail: fmt.Sprintf("approval_id=%s sensitivity=%s reason=%s expires_at_ms=%d fields=summary,impact,args_digest,steps,manifest",
			rec.ApprovalID, sens, reason, expires),
	})
	if err != nil {
		return nil, NewError(CodeInternal, "break-glass audit write failed: "+err.Error())
	}
	view := BreakGlassView{
		ApprovalID: rec.ApprovalID, TaskID: rec.TaskID, RunID: rec.RunID, StepID: rec.StepID,
		ToolName: rec.ToolName, RequestSummary: rec.RequestSummary,
		Impact:   approvalToView(rec, sens, now).Impact,
		Rollback: rec.Rollback, Risk: rec.Risk, SideEffect: rec.SideEffect, Sensitivity: sens,
		ArgsDigest: rec.ArgsDigest, IdempotencyKey: rec.IdempotencyKey, Steps: []BreakGlassStep{},
		GrantedAtMs: now, ExpiresAtMs: expires, AuditID: auditRec.AuditID, AuditSeq: auditRec.Seq,
	}
	if t, ok, gerr := s.d.State.GetTask(rec.TaskID); gerr == nil && ok && t != nil {
		view.IntentSummary = t.IntentSummary
		if t.Manifest != nil {
			view.ManifestID = t.Manifest.ManifestID
			view.ManifestHash = t.Manifest.ManifestHash
		}
		for _, st := range t.Steps {
			view.Steps = append(view.Steps, BreakGlassStep{
				StepID: st.StepID, ToolName: st.ToolName, Status: st.Status,
				Params: jsonToAny(st.Params), PlanReason: st.PlanReason, ExpectedImpact: st.ExpectedImpact,
			})
		}
	}
	raw, _ := json.Marshal(view)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

func (s *Service) approvalSensitivity(rec *governance.ApprovalRecord) string {
	if s.d.Reg != nil && rec.TouchpointID != "" {
		if _, tool, ok := s.d.Reg.FindToolOn(rec.TouchpointID, rec.ToolName); ok && tool != nil && tool.Sensitivity != "" {
			return tool.Sensitivity
		}
	}
	return "S1"
}

func (s *Service) approverIdent(ident Identity) governance.ApproverIdentity {
	chain := append([]string(nil), ident.ActChain...)
	if len(chain) == 0 {
		chain = []string{ident.Subject, governance.CoreActor}
	} else if chain[len(chain)-1] != governance.CoreActor {
		chain = append(chain, governance.CoreActor)
	}
	return governance.ApproverIdentity{
		Subject: ident.Subject, Roles: append([]string(nil), ident.Roles...), DeptID: ident.DeptID,
		TokenID: ident.JTI, ActChain: chain, Source: "northbound",
	}
}

func (s *Service) DecideApproval(ctx context.Context, ident Identity, req ApprovalDecisionRequest) (ApprovalDecisionResult, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return ApprovalDecisionResult{}, herr
	}
	if strings.TrimSpace(req.ApprovalID) == "" {
		return ApprovalDecisionResult{}, NewError(CodeUnsupportedType, "approval_id is required")
	}
	if req.Decision != "approved" && req.Decision != "rejected" {
		return ApprovalDecisionResult{}, Errorf(CodeUnsupportedType, "decision must be approved or rejected, got %q", req.Decision)
	}
	if req.Decision == "rejected" && strings.TrimSpace(req.Comment) == "" {
		return ApprovalDecisionResult{}, NewError(CodeApprovalReasonNeeded, "rejection requires a non-empty reason/comment")
	}
	rec, ok, err := s.d.Gov.GetApproval(req.ApprovalID)
	if err != nil {
		return ApprovalDecisionResult{}, NewError(CodeInternal, err.Error())
	}
	if !ok {
		return ApprovalDecisionResult{}, Errorf(CodeNotFound, "approval %s not found", req.ApprovalID)
	}
	if req.Ticket != "" {
		if valid, why := s.VerifyTicket(req.Ticket, req.ApprovalID, req.ArgsDigest); !valid {
			return ApprovalDecisionResult{}, NewError(CodeApprovalForbidden, "invalid approval ticket: "+why)
		}
	}
	if strings.TrimSpace(req.ArgsDigest) == "" || req.ArgsDigest != rec.ArgsDigest {
		return ApprovalDecisionResult{}, NewError(CodeApprovalArgsMismatch, "args_digest does not match pending approval record")
	}
	if rec.Status != governance.ApprovalPending {
		e := Errorf(CodeApprovalNotPending, "approval %s is not pending (status=%s)", req.ApprovalID, rec.Status)
		e.Approval = map[string]any{"status": rec.Status}
		return ApprovalDecisionResult{}, e
	}
	updated, cred, final, err := s.d.Gov.DecideApprovalAs(req.ApprovalID, req.Decision, s.approverIdent(ident), req.Comment)
	if err != nil {
		msg := err.Error()
		switch {
		case strings.Contains(msg, "not found"):
			return ApprovalDecisionResult{}, NewError(CodeNotFound, msg)
		case strings.Contains(msg, "rejection reason is required"):
			return ApprovalDecisionResult{}, NewError(CodeApprovalReasonNeeded, msg)
		case strings.Contains(msg, "not pending"), strings.Contains(msg, "expired"):
			e := NewError(CodeApprovalNotPending, msg)
			if updated != nil {
				e.Approval = map[string]any{"status": updated.Status}
			}
			return ApprovalDecisionResult{}, e
		case strings.Contains(msg, "already approved"):
			return ApprovalDecisionResult{}, NewError(CodeApprovalForbidden, msg)
		case strings.Contains(msg, "not in the allowed"), strings.Contains(msg, "cannot approve"), strings.Contains(msg, "lacks approver role"), strings.Contains(msg, "quarantined"):
			return ApprovalDecisionResult{}, NewError(CodeApprovalForbidden, msg)
		default:
			return ApprovalDecisionResult{}, NewError(CodeUnsupportedType, msg)
		}
	}
	out := ApprovalDecisionResult{
		ApprovalID: updated.ApprovalID, TaskID: updated.TaskID, Status: updated.Status,
		ArgsDigest: updated.ArgsDigest, Final: final,
		Approvers: append([]string(nil), updated.Approvers...), RequiredApprovals: updated.RequiredApprovals,
	}
	if final && s.d.SignalApproval != nil {
		sig := orchestration.ApprovalSignal{ApprovalID: updated.ApprovalID, Decision: updated.Status, Approvers: updated.Approvers, ArgsDigest: updated.ArgsDigest}
		if updated.Status == governance.ApprovalApproved {
			sig.Decision = "approved"
			if cred == nil {
				if c, cerr := updated.CredentialPB(); cerr == nil {
					cred = c
				}
			}
			if cred != nil {
				if raw, rerr := store.MarshalProto(cred); rerr == nil {
					sig.CredentialJSON = raw
				}
			}
		} else {
			sig.Decision = "rejected"
		}
		if err := s.d.SignalApproval(ctx, updated.TaskID, sig); err != nil {
			out.SignalError = err.Error()
		} else {
			out.Signaled = true
		}
	}
	return out, nil
}

func (s *Service) DecideApprovalBatch(ctx context.Context, ident Identity, req ApprovalBatchRequest) (ApprovalBatchResult, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return ApprovalBatchResult{}, herr
	}
	res := ApprovalBatchResult{
		Total:   len(req.Items),
		Results: make([]ApprovalBatchItemResult, 0, len(req.Items)),
		RiskSummary: ApprovalBatchRiskSummary{
			Total:        len(req.Items),
			BySideEffect: map[string]int{},
			ByRisk:       map[string]int{},
		},
		Note: "items are decided independently; partial success is allowed; irreversible approvals still require 2 distinct non-requester approvers",
	}
	if len(req.Items) == 0 {
		return ApprovalBatchResult{}, NewError(CodeUnsupportedType, "items must contain at least one approval decision")
	}
	for i, item := range req.Items {
		itemRes := ApprovalBatchItemResult{Index: i, ApprovalID: item.ApprovalID}
		rec, found, gerr := s.d.Gov.GetApproval(item.ApprovalID)
		sideEffect := "unknown"
		risk := "unknown"
		if gerr == nil && found && rec != nil {
			itemRes.Risk = rec.Risk
			itemRes.SideEffect = rec.SideEffect
			itemRes.RequiredApprovals = rec.RequiredApprovals
			if strings.TrimSpace(rec.Risk) != "" {
				risk = rec.Risk
			}
			if strings.TrimSpace(rec.SideEffect) != "" {
				sideEffect = rec.SideEffect
			}
		}
		res.RiskSummary.BySideEffect[sideEffect]++
		res.RiskSummary.ByRisk[risk]++
		if strings.EqualFold(sideEffect, "IRREVERSIBLE_WRITE") || strings.Contains(strings.ToLower(risk), "irreversible") {
			res.RiskSummary.Irreversible++
		}
		decisionReq := ApprovalDecisionRequest{
			ApprovalID: item.ApprovalID, ArgsDigest: item.ArgsDigest, Decision: item.Decision,
			Comment: item.Comment, IdempotencyKey: item.IdempotencyKey, Ticket: item.Ticket, TraceID: req.TraceID,
		}
		out, herr := s.DecideApproval(ctx, ident, decisionReq)
		if herr != nil {
			itemRes.OK = false
			itemRes.Error = herr
			res.Failed++
			auditRec := audit.Record{
				EventType: audit.TypeApproval, Decision: "batch_denied", ApprovalTicketID: item.ApprovalID,
				TraceID: req.TraceID, Detail: fmt.Sprintf("item=%d code=%s", i, herr.Code),
			}
			if rec != nil {
				auditRec.DeptID = rec.DeptID
				auditRec.RequesterID = rec.Requester
				auditRec.TaskID = rec.TaskID
				auditRec.StepID = rec.StepID
				auditRec.TouchpointID = rec.TouchpointID
				auditRec.PolicyIDVersion = rec.PolicyVersion
				auditRec.ArgsDigest = rec.ArgsDigest
			}
			s.auditRecord(ident, auditRec)
		} else {
			itemRes.OK = true
			cp := out
			itemRes.Result = &cp
			res.Succeeded++
			switch out.Status {
			case governance.ApprovalApproved:
				res.RiskSummary.ApprovedFinal++
			case governance.ApprovalRejected:
				res.RiskSummary.Rejected++
			case governance.ApprovalPending:
				res.RiskSummary.PartialApproved++
			}
		}
		res.Results = append(res.Results, itemRes)
	}
	res.RiskSummary.Succeeded = res.Succeeded
	res.RiskSummary.Failed = res.Failed
	s.auditRecord(ident, audit.Record{
		EventType: audit.TypeApproval, Decision: "batch_submitted", TraceID: req.TraceID,
		Detail: fmt.Sprintf("total=%d succeeded=%d failed=%d approved_final=%d rejected=%d partial_approved=%d irreversible=%d",
			res.Total, res.Succeeded, res.Failed, res.RiskSummary.ApprovedFinal, res.RiskSummary.Rejected, res.RiskSummary.PartialApproved, res.RiskSummary.Irreversible),
	})
	return res, nil
}

func (s *Service) notifyOOBURL(approvalID, ticket string) string {
	base := strings.TrimRight(strings.TrimSpace(s.d.BaseURL), "/")
	if base == "" {
		base = "https://hub.local"
	}
	return base + "/hub/v1/oob/approval/" + url.PathEscape(approvalID) + "?ticket=" + url.QueryEscape(ticket)
}

func (s *Service) approvalNotice(event string, rec *governance.ApprovalRecord) notify.Notice {
	ticket, err := s.SignTicket(rec.ApprovalID, rec.ArgsDigest, rec.ExpiresAtMs)
	oob := ""
	if err == nil {
		oob = s.notifyOOBURL(rec.ApprovalID, ticket)
	}
	return notify.BuildNotice(event, notify.Input{
		ApprovalID: rec.ApprovalID, TaskID: rec.TaskID, StepID: rec.StepID, ToolName: rec.ToolName,
		Risk: rec.Risk, SideEffect: rec.SideEffect, DeptID: rec.DeptID,
		RequiredApprovals: rec.RequiredApprovals, ApprovedCount: len(rec.Approvers),
		ExpiresAtMs: rec.ExpiresAtMs, OutOfBandURL: oob,
	})
}

func (s *Service) onApprovalCreated(rec *governance.ApprovalRecord) {
	if s.d.Notifier == nil || rec == nil {
		return
	}
	s.d.Notifier.Notify(s.approvalNotice(notify.EventApprovalPending, rec))
}

func (s *Service) CheckApprovalReminders() int {
	if s.d.Notifier == nil || s.d.Gov == nil || s.d.Cfg == nil {
		return 0
	}
	remindBefore := s.d.Cfg.Approval.RemindBeforeMs
	if remindBefore <= 0 {
		return 0
	}
	pending, err := s.d.Gov.ListApprovals(governance.ApprovalPending)
	if err != nil {
		return 0
	}
	nowMs := s.nowMs()
	sent := 0
	for _, rec := range pending {
		if rec == nil || rec.ExpiresAtMs <= 0 {
			continue
		}
		if !s.d.Notifier.ReminderDue(rec.ApprovalID, rec.ExpiresAtMs, nowMs, remindBefore) {
			continue
		}
		if s.d.Notifier.Notify(s.approvalNotice(notify.EventApprovalReminder, rec)) {
			sent++
		}
	}
	return sent
}

func (s *Service) ReminderLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.CheckApprovalReminders()
		}
	}
}

func (s *Service) GetApproval(ctx context.Context, ident Identity, approvalID string) (ApprovalView, *HubError) {
	rec, ok, err := s.d.Gov.GetApproval(approvalID)
	if err != nil {
		return ApprovalView{}, NewError(CodeInternal, err.Error())
	}
	if !ok {
		return ApprovalView{}, Errorf(CodeNotFound, "approval %s not found", approvalID)
	}
	if rec.Requester != ident.Subject && rec.DeptID != ident.DeptID && !s.ApproverEligible(ident) && !hasAnyRole(ident.Roles, s.readRoles()) {
		return ApprovalView{}, Errorf(CodeNotFound, "approval %s not found", approvalID)
	}
	return s.approvalViewFor(ident, rec), nil
}

func (s *Service) ListApprovals(ctx context.Context, ident Identity, status string) ([]ApprovalView, *HubError) {
	all, err := s.d.Gov.ListApprovals(status)
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	eligible := s.ApproverEligible(ident) && !s.isAuditor(ident)
	priv := hasAnyRole(ident.Roles, s.readRoles())
	out := []ApprovalView{}
	for _, rec := range all {
		if !(rec.Requester == ident.Subject || rec.DeptID == ident.DeptID || eligible || priv) {
			continue
		}
		if !sensitivityAllowed(ident.MaxSensitivity, s.approvalSensitivity(rec)) && !eligible {
			continue
		}
		out = append(out, s.approvalViewFor(ident, rec))
	}
	return out, nil
}

func (s *Service) ApproverEligible(ident Identity) bool {
	if ident.Subject == "" {
		return false
	}
	return s.d.Gov.ApproverEligible(governance.ApproverIdentity{Subject: ident.Subject, Roles: ident.Roles, DeptID: ident.DeptID})
}

type ApprovalDecisionRequest struct {
	ApprovalID     string `json:"approval_id"`
	ArgsDigest     string `json:"args_digest"`
	Decision       string `json:"decision"`
	Comment        string `json:"comment"`
	IdempotencyKey string `json:"idempotency_key"`
	Ticket         string `json:"ticket,omitempty"`
	TraceID        string `json:"-"`
}

type ApprovalDecisionResult struct {
	ApprovalID        string   `json:"approval_id"`
	TaskID            string   `json:"task_id"`
	Status            string   `json:"status"`
	ArgsDigest        string   `json:"args_digest"`
	Final             bool     `json:"final"`
	Approvers         []string `json:"approvers"`
	RequiredApprovals int      `json:"required_approvals"`
	Signaled          bool     `json:"signaled"`
	SignalError       string   `json:"signal_error,omitempty"`
}

type ApprovalBatchItem struct {
	ApprovalID     string `json:"approval_id"`
	ArgsDigest     string `json:"args_digest"`
	Decision       string `json:"decision"`
	Comment        string `json:"comment"`
	IdempotencyKey string `json:"idempotency_key"`
	Ticket         string `json:"ticket,omitempty"`
}

type ApprovalBatchRequest struct {
	Items   []ApprovalBatchItem `json:"items"`
	TraceID string              `json:"-"`
}

type ApprovalBatchItemResult struct {
	Index             int                     `json:"index"`
	ApprovalID        string                  `json:"approval_id"`
	OK                bool                    `json:"ok"`
	Result            *ApprovalDecisionResult `json:"result,omitempty"`
	Error             *HubError               `json:"error,omitempty"`
	Risk              string                  `json:"risk,omitempty"`
	SideEffect        string                  `json:"side_effect,omitempty"`
	RequiredApprovals int                     `json:"required_approvals,omitempty"`
}

type ApprovalBatchRiskSummary struct {
	Total           int            `json:"total"`
	Succeeded       int            `json:"succeeded"`
	Failed          int            `json:"failed"`
	ApprovedFinal   int            `json:"approved_final"`
	Rejected        int            `json:"rejected"`
	PartialApproved int            `json:"partial_approved"`
	Irreversible    int            `json:"irreversible"`
	BySideEffect    map[string]int `json:"by_side_effect"`
	ByRisk          map[string]int `json:"by_risk"`
}

type ApprovalBatchResult struct {
	Total       int                       `json:"total"`
	Succeeded   int                       `json:"succeeded"`
	Failed      int                       `json:"failed"`
	Results     []ApprovalBatchItemResult `json:"results"`
	RiskSummary ApprovalBatchRiskSummary  `json:"risk_summary"`
	Note        string                    `json:"note"`
}

type ApprovalView struct {
	ApprovalID        string                    `json:"approval_id"`
	TaskID            string                    `json:"task_id"`
	RunID             string                    `json:"run_id"`
	StepID            string                    `json:"step_id"`
	ToolName          string                    `json:"tool_name"`
	TouchpointID      string                    `json:"touchpoint_id"`
	RequestSummary    string                    `json:"request_summary"`
	Risk              string                    `json:"risk"`
	SideEffect        string                    `json:"side_effect"`
	Rollback          string                    `json:"rollback"`
	Requester         string                    `json:"requester"`
	DeptID            string                    `json:"dept_id"`
	Status            string                    `json:"status"`
	ArgsDigest        string                    `json:"args_digest"`
	IdempotencyKey    string                    `json:"idempotency_key"`
	RequiredApprovals int                       `json:"required_approvals"`
	Approvers         []string                  `json:"approvers"`
	Actions           []map[string]any          `json:"actions"`
	CreatedAtMs       int64                     `json:"created_at_ms"`
	ExpiresAtMs       int64                     `json:"expires_at_ms"`
	DecidedAtMs       int64                     `json:"decided_at_ms,omitempty"`
	PolicyVersion     string                    `json:"policy_version,omitempty"`
	Sensitivity       string                    `json:"sensitivity"`
	Impact            string                    `json:"impact"`
	Trimmed           bool                      `json:"trimmed,omitempty"`
	CorrelationID     string                    `json:"correlation_id,omitempty"`
	OriginTaskRef     *federation.OriginTaskRef `json:"origin_task_ref,omitempty"`
	ExecutionMode     string                    `json:"execution_mode,omitempty"`
	BoundedSummary    string                    `json:"bounded_summary,omitempty"`
	SamplingRate      float64                   `json:"sampling_rate,omitempty"`
	S3Excluded        bool                      `json:"s3_excluded,omitempty"`
}
