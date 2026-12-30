package governance

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/store"
	"agentos/shared/federation"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	ApprovalPending  = "pending"
	ApprovalApproved = "approved"
	ApprovalRejected = "rejected"
	ApprovalExpired  = "expired"
	ApprovalCanceled = "canceled"
)

type ApprovalAction struct {
	Approver string `json:"approver"`
	Decision string `json:"decision"`
	Comment  string `json:"comment,omitempty"`
	AtMs     int64  `json:"at_ms"`
}

type ApproverIdentity struct {
	Subject  string
	Roles    []string
	DeptID   string
	TokenID  string
	ActChain []string
	Source   string
}

type ApprovalRecord struct {
	ApprovalID        string                    `json:"approval_id"`
	TaskID            string                    `json:"task_id"`
	RunID             string                    `json:"run_id"`
	StepID            string                    `json:"step_id"`
	ToolName          string                    `json:"tool_name"`
	TouchpointID      string                    `json:"touchpoint_id"`
	ArgsDigest        string                    `json:"args_digest"`
	IdempotencyKey    string                    `json:"idempotency_key"`
	RequestSummary    string                    `json:"request_summary"`
	Risk              string                    `json:"risk"`
	SideEffect        string                    `json:"side_effect"`
	Rollback          string                    `json:"rollback"`
	Requester         string                    `json:"requester"`
	DeptID            string                    `json:"dept_id"`
	Status            string                    `json:"status"`
	RequiredApprovals int                       `json:"required_approvals"`
	Approvers         []string                  `json:"approvers"`
	Actions           []ApprovalAction          `json:"actions"`
	CreatedAtMs       int64                     `json:"created_at_ms"`
	ExpiresAtMs       int64                     `json:"expires_at_ms"`
	DecidedAtMs       int64                     `json:"decided_at_ms,omitempty"`
	PolicyVersion     string                    `json:"policy_version"`
	TraceID           string                    `json:"trace_id,omitempty"`
	CorrelationID     string                    `json:"correlation_id,omitempty"`
	OriginTaskRef     *federation.OriginTaskRef `json:"origin_task_ref,omitempty"`
	Credential        json.RawMessage           `json:"credential,omitempty"`
	ExecutionMode     string                    `json:"execution_mode,omitempty"`
	BoundedSummary    string                    `json:"bounded_summary,omitempty"`
	SamplingRate      float64                   `json:"sampling_rate,omitempty"`
	S3Excluded        bool                      `json:"s3_excluded,omitempty"`
}

func (r *ApprovalRecord) CredentialPB() (*pb.ApprovalCredential, error) {
	if len(r.Credential) == 0 {
		return nil, errors.New("approval has no credential yet")
	}
	c := &pb.ApprovalCredential{}
	if err := store.UnmarshalProto(r.Credential, c); err != nil {
		return nil, err
	}
	return c, nil
}

func approvalBucketKey(id string) string { return id }

func (g *Governance) CreateApproval(taskID, runID, stepID, touchpointID, requester, deptID, policyVersion, traceID string, req *ApprovalRequirement) (*ApprovalRecord, error) {
	g.approvalMu.Lock()
	if req == nil {
		g.approvalMu.Unlock()
		return nil, errors.New("approval requirement is nil")
	}
	now := g.now().UnixMilli()
	rec := &ApprovalRecord{
		ApprovalID:        "apr-" + uuid.NewString()[:12],
		TaskID:            taskID,
		RunID:             runID,
		StepID:            stepID,
		ToolName:          req.ToolName,
		TouchpointID:      touchpointID,
		ArgsDigest:        req.ArgsDigest,
		IdempotencyKey:    req.IdempotencyKey,
		RequestSummary:    req.Summary,
		Risk:              req.Risk,
		SideEffect:        req.SideEffect,
		Rollback:          req.Rollback,
		Requester:         requester,
		DeptID:            deptID,
		Status:            ApprovalPending,
		RequiredApprovals: req.RequiredApprovals,
		Approvers:         []string{},
		Actions:           []ApprovalAction{},
		CreatedAtMs:       now,
		ExpiresAtMs:       now + g.cfg.ApprovalSLA(),
		PolicyVersion:     policyVersion,
		TraceID:           traceID,
		CorrelationID:     req.CorrelationID,
		OriginTaskRef:     req.OriginTaskRef,
		ExecutionMode:     req.ExecutionMode,
		BoundedSummary:    req.BoundedSummary,
		SamplingRate:      req.SamplingRate,
		S3Excluded:        req.S3Excluded,
	}
	auditRec := audit.Record{
		EventType:        audit.TypeApproval,
		DeptID:           deptID,
		RequesterID:      requester,
		Principal:        &audit.Principal{UserID: requester, AgentID: "star-core"},
		TaskID:           taskID,
		RunID:            runID,
		StepID:           stepID,
		TouchpointID:     touchpointID,
		PolicyIDVersion:  policyVersion,
		Decision:         "requested",
		ArgsDigest:       req.ArgsDigest,
		IdempotencyKey:   req.IdempotencyKey,
		ApprovalTicketID: rec.ApprovalID,
		TraceID:          traceID,
		CorrelationID:    req.CorrelationID,
		OriginTaskRef:    req.OriginTaskRef,
		Detail:           fmt.Sprintf("tool=%s required_approvals=%d risk=%s", req.ToolName, req.RequiredApprovals, req.Risk),
	}
	err := g.st.Update(func(tx *store.Tx) error {
		if _, err := g.audit.AppendTx(tx, auditRec); err != nil {
			return err
		}
		return store.PutJSON(tx.Bucket([]byte(store.BApprovals)), approvalBucketKey(rec.ApprovalID), rec)
	})
	if err != nil {
		g.approvalMu.Unlock()
		return nil, err
	}
	obs.Default().Counter("agentos.approvals.created", map[string]string{"side_effect": req.SideEffect}, 1)
	g.approvalMu.Unlock()
	g.fireApprovalCreated(rec)
	return rec, nil
}

func (g *Governance) GetApproval(id string) (*ApprovalRecord, bool, error) {
	var rec ApprovalRecord
	var found bool
	err := g.st.View(func(tx *store.Tx) error {
		var err error
		found, err = store.GetJSON(tx.Bucket([]byte(store.BApprovals)), approvalBucketKey(id), &rec)
		return err
	})
	if err != nil || !found {
		return nil, found, err
	}
	return &rec, true, nil
}

func (g *Governance) ListApprovals(status string) ([]*ApprovalRecord, error) {
	var out []*ApprovalRecord
	err := g.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BApprovals)).ForEach(func(k, v []byte) error {
			var rec ApprovalRecord
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			if status == "" || rec.Status == status {
				out = append(out, &rec)
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAtMs < out[j].CreatedAtMs })
	return out, nil
}

func (g *Governance) approverAllowed(ident ApproverIdentity) bool {
	if strings.TrimSpace(ident.Subject) == "" {
		return false
	}
	for _, a := range g.cfg.Approvers.Allowed {
		if a == ident.Subject {
			return true
		}
	}
	required := g.cfg.Approvers.Roles
	if len(required) == 0 {
		required = []string{"approver"}
	}
	for _, have := range ident.Roles {
		for _, want := range required {
			if have == want || have == "*" {
				return true
			}
		}
	}
	return false
}

func (g *Governance) ApproverAllowed(subject string, roles []string) bool {
	return g.approverAllowed(ApproverIdentity{Subject: subject, Roles: roles})
}

func approverLevelMatches(lvl config.ApproverLevel, rec *ApprovalRecord) bool {
	if rec == nil {
		return false
	}
	if v := strings.TrimSpace(lvl.DeptID); v != "" && v != rec.DeptID {
		return false
	}
	if v := strings.TrimSpace(lvl.TouchpointID); v != "" && v != rec.TouchpointID {
		return false
	}
	if v := strings.TrimSpace(lvl.Tool); v != "" && v != rec.ToolName {
		return false
	}
	if v := strings.TrimSpace(lvl.Risk); v != "" {
		if !strings.EqualFold(v, rec.Risk) && !strings.EqualFold(v, rec.SideEffect) {
			return false
		}
	}
	return true
}

func approverLevelAllows(lvl config.ApproverLevel, ident ApproverIdentity) bool {
	for _, a := range lvl.Allowed {
		if strings.TrimSpace(a) == ident.Subject {
			return true
		}
	}
	for _, have := range ident.Roles {
		for _, want := range lvl.Roles {
			if strings.TrimSpace(want) == "" {
				continue
			}
			if have == want || have == "*" {
				return true
			}
		}
	}
	return false
}

func (g *Governance) approverAllowedFor(rec *ApprovalRecord, ident ApproverIdentity) bool {
	if g.approverAllowed(ident) {
		return true
	}
	if rec == nil {
		return false
	}
	for _, lvl := range g.cfg.Approvers.Levels {
		if !approverLevelMatches(lvl, rec) {
			continue
		}
		if approverLevelAllows(lvl, ident) {
			return true
		}
	}
	return false
}

func (g *Governance) ApproverEligible(ident ApproverIdentity) bool {
	if strings.TrimSpace(ident.Subject) == "" {
		return false
	}
	if g.approverAllowed(ident) {
		return true
	}
	for _, lvl := range g.cfg.Approvers.Levels {
		if d := strings.TrimSpace(lvl.DeptID); d != "" && d != ident.DeptID {
			continue
		}
		if approverLevelAllows(lvl, ident) {
			return true
		}
	}
	return false
}

func (g *Governance) SetApprovalCreatedHook(fn func(*ApprovalRecord)) {
	g.approvalHookMu.Lock()
	g.approvalCreatedHook = fn
	g.approvalHookMu.Unlock()
}

func (g *Governance) fireApprovalCreated(rec *ApprovalRecord) {
	g.approvalHookMu.RLock()
	fn := g.approvalCreatedHook
	g.approvalHookMu.RUnlock()
	if fn == nil || rec == nil {
		return
	}
	cp := *rec
	cp.Approvers = append([]string(nil), rec.Approvers...)
	cp.Actions = append([]ApprovalAction(nil), rec.Actions...)
	cp.Credential = append([]byte(nil), rec.Credential...)
	fn(&cp)
}

func approverAuditToken(ident ApproverIdentity) (string, []string) {
	chain := ident.ActChain
	if len(chain) == 0 {
		chain = []string{ident.Subject, "star-core"}
	} else {
		chain = append([]string(nil), chain...)
	}
	return ident.TokenID, chain
}

func (g *Governance) DecideApproval(approvalID, decision, approver, comment string) (rec *ApprovalRecord, cred *pb.ApprovalCredential, final bool, err error) {
	return g.DecideApprovalAs(approvalID, decision, ApproverIdentity{Subject: approver}, comment)
}

func (g *Governance) DecideApprovalAs(approvalID, decision string, ident ApproverIdentity, comment string) (rec *ApprovalRecord, cred *pb.ApprovalCredential, final bool, err error) {
	g.approvalMu.Lock()
	defer g.approvalMu.Unlock()
	approver := ident.Subject
	if existing, ok, gerr := g.GetApproval(approvalID); gerr == nil && ok && existing != nil && g.reg != nil && g.reg.IsQuarantined(existing.TouchpointID) {
		_, _ = g.audit.Append(audit.Record{
			EventType: audit.TypeApproval, DeptID: existing.DeptID, RequesterID: existing.Requester,
			Principal: &audit.Principal{UserID: approver, AgentID: "star-core"}, TaskID: existing.TaskID,
			RunID: existing.RunID, StepID: existing.StepID, TouchpointID: existing.TouchpointID,
			PolicyIDVersion: existing.PolicyVersion, Decision: "denied_quarantined", ArgsDigest: existing.ArgsDigest,
			IdempotencyKey: existing.IdempotencyKey, ApprovalTicketID: existing.ApprovalID, TraceID: existing.TraceID,
			CorrelationID: existing.CorrelationID, OriginTaskRef: existing.OriginTaskRef,
			Detail: "touchpoint=" + existing.TouchpointID + " quarantined; approval blocked",
		})
		obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "approval_quarantined"}, 1)
		return nil, nil, false, fmt.Errorf("touchpoint %s is quarantined; approval cannot be granted", existing.TouchpointID)
	}
	if decision != "approved" && decision != "rejected" {
		return nil, nil, false, fmt.Errorf("invalid approval decision %q", decision)
	}
	if decision == "rejected" && strings.TrimSpace(comment) == "" {
		return nil, nil, false, errors.New("rejection reason is required")
	}
	var out *ApprovalRecord
	var outCred *pb.ApprovalCredential
	var outFinal bool
	var bizErr error
	var decided string
	nowForObs := int64(0)
	err = g.st.Update(func(tx *store.Tx) error {
		var cur ApprovalRecord
		found, err := store.GetJSON(tx.Bucket([]byte(store.BApprovals)), approvalBucketKey(approvalID), &cur)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("approval %s not found", approvalID)
		}
		now := g.now().UnixMilli()
		if cur.Status != ApprovalPending {
			return fmt.Errorf("approval %s is not pending (status=%s)", approvalID, cur.Status)
		}
		if cur.ExpiresAtMs > 0 && now > cur.ExpiresAtMs {
			cur.Status = ApprovalExpired
			cur.DecidedAtMs = now
			if err := store.PutJSON(tx.Bucket([]byte(store.BApprovals)), approvalBucketKey(cur.ApprovalID), &cur); err != nil {
				return err
			}
			cp := cur
			out = &cp
			outFinal = true
			bizErr = fmt.Errorf("approval %s expired", approvalID)
			return nil
		}
		if !g.approverAllowedFor(&cur, ident) {
			obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "approver_forbidden"}, 1)
			bizErr = fmt.Errorf("approver %q is not in the allowed approver list or lacks approver role", approver)
			return nil
		}
		if approver == cur.Requester {
			obs.Default().Counter("agentos.governance.denied", map[string]string{"reason": "self_approval"}, 1)
			bizErr = errors.New("requester cannot approve their own action")
			return nil
		}
		tokenID, actChain := approverAuditToken(ident)
		action := ApprovalAction{Approver: approver, Decision: decision, Comment: comment, AtMs: now}
		if decision == "rejected" {
			cur.Actions = append(cur.Actions, action)
			cur.Status = ApprovalRejected
			cur.DecidedAtMs = now
			rec := audit.Record{
				EventType:        audit.TypeApproval,
				DeptID:           cur.DeptID,
				RequesterID:      cur.Requester,
				Principal:        &audit.Principal{UserID: approver, AgentID: "star-core"},
				TokenID:          tokenID,
				ActChain:         actChain,
				TaskID:           cur.TaskID,
				RunID:            cur.RunID,
				StepID:           cur.StepID,
				TouchpointID:     cur.TouchpointID,
				PolicyIDVersion:  cur.PolicyVersion,
				Decision:         "rejected",
				ArgsDigest:       cur.ArgsDigest,
				IdempotencyKey:   cur.IdempotencyKey,
				ApprovalTicketID: cur.ApprovalID,
				TraceID:          cur.TraceID,
				CorrelationID:    cur.CorrelationID,
				OriginTaskRef:    cur.OriginTaskRef,
				Detail:           "approver=" + approver + " comment=" + comment,
			}
			if _, err := g.audit.AppendTx(tx, rec); err != nil {
				return err
			}
			if err := store.PutJSON(tx.Bucket([]byte(store.BApprovals)), approvalBucketKey(cur.ApprovalID), &cur); err != nil {
				return err
			}
			cp := cur
			out = &cp
			outFinal = true
			decided = "rejected"
			nowForObs = now
			return nil
		}
		for _, a := range cur.Approvers {
			if a == approver {
				bizErr = fmt.Errorf("approver %q already approved this request", approver)
				return nil
			}
		}
		cur.Actions = append(cur.Actions, action)
		cur.Approvers = append(cur.Approvers, approver)
		if len(cur.Approvers) < cur.RequiredApprovals {
			rec := audit.Record{
				EventType:        audit.TypeApproval,
				DeptID:           cur.DeptID,
				RequesterID:      cur.Requester,
				Principal:        &audit.Principal{UserID: approver, AgentID: "star-core"},
				TokenID:          tokenID,
				ActChain:         actChain,
				TaskID:           cur.TaskID,
				RunID:            cur.RunID,
				StepID:           cur.StepID,
				TouchpointID:     cur.TouchpointID,
				PolicyIDVersion:  cur.PolicyVersion,
				Decision:         "partial_approved",
				ArgsDigest:       cur.ArgsDigest,
				IdempotencyKey:   cur.IdempotencyKey,
				ApprovalTicketID: cur.ApprovalID,
				TraceID:          cur.TraceID,
				CorrelationID:    cur.CorrelationID,
				OriginTaskRef:    cur.OriginTaskRef,
				Detail:           fmt.Sprintf("approver=%s approvals=%d/%d", approver, len(cur.Approvers), cur.RequiredApprovals),
			}
			if _, err := g.audit.AppendTx(tx, rec); err != nil {
				return err
			}
			if err := store.PutJSON(tx.Bucket([]byte(store.BApprovals)), approvalBucketKey(cur.ApprovalID), &cur); err != nil {
				return err
			}
			cp := cur
			out = &cp
			outFinal = false
			decided = "partial_approved"
			return nil
		}
		cred = &pb.ApprovalCredential{
			ApprovalId:     cur.ApprovalID,
			TaskId:         cur.TaskID,
			RunId:          cur.RunID,
			StepId:         cur.StepID,
			ToolName:       cur.ToolName,
			ArgsDigest:     cur.ArgsDigest,
			IdempotencyKey: cur.IdempotencyKey,
			Approvers:      append([]string(nil), cur.Approvers...),
			ApprovedAtMs:   now,
			ExpiresAtMs:    now + g.cfg.Approvers.CredentialTTLMs,
			PolicyVersion:  cur.PolicyVersion,
		}
		if err := sign.SignApprovalCredential(g.kp, cred); err != nil {
			return err
		}
		raw, err := store.MarshalProto(cred)
		if err != nil {
			return err
		}
		cur.Credential = raw
		cur.Status = ApprovalApproved
		cur.DecidedAtMs = now
		finalAudit := audit.Record{
			EventType:        audit.TypeApproval,
			DeptID:           cur.DeptID,
			RequesterID:      cur.Requester,
			Principal:        &audit.Principal{UserID: approver, AgentID: "star-core"},
			TokenID:          tokenID,
			ActChain:         actChain,
			TaskID:           cur.TaskID,
			RunID:            cur.RunID,
			StepID:           cur.StepID,
			TouchpointID:     cur.TouchpointID,
			PolicyIDVersion:  cur.PolicyVersion,
			Decision:         "approved",
			ArgsDigest:       cur.ArgsDigest,
			IdempotencyKey:   cur.IdempotencyKey,
			ApprovalTicketID: cur.ApprovalID,
			TraceID:          cur.TraceID,
			CorrelationID:    cur.CorrelationID,
			OriginTaskRef:    cur.OriginTaskRef,
			Detail:           "approvers=" + strings.Join(cur.Approvers, ",") + " comment=" + comment,
		}
		if _, err := g.audit.AppendTx(tx, finalAudit); err != nil {
			return err
		}
		if err := store.PutJSON(tx.Bucket([]byte(store.BApprovals)), approvalBucketKey(cur.ApprovalID), &cur); err != nil {
			return err
		}
		cp := cur
		out = &cp
		outCred = cred
		outFinal = true
		decided = "approved"
		nowForObs = now
		return nil
	})
	if err != nil {
		return nil, nil, false, err
	}
	if bizErr != nil {
		return out, nil, outFinal, bizErr
	}
	if out == nil {
		return nil, nil, false, errors.New("approval decision produced no result")
	}
	obs.Default().Counter("agentos.approvals.decided", map[string]string{"decision": decided}, 1)
	if decided == "rejected" || decided == "approved" {
		if out.CreatedAtMs > 0 && nowForObs >= out.CreatedAtMs {
			obs.Default().Observe("agentos.approval.wait_ms", map[string]string{"decision": decided}, float64(nowForObs-out.CreatedAtMs))
		}
		obs.Default().Log("info", "core.governance", "approval_"+decided, map[string]any{
			"trace_id": out.TraceID, "task_id": out.TaskID, "approval_id": out.ApprovalID, "decision": decided,
		})
	}
	return out, outCred, outFinal, nil
}

func (g *Governance) IssuePolicyCredential(plan *StepPlan, taskID, runID, stepID, requester string) (*pb.ApprovalCredential, error) {
	if plan == nil || plan.Tool == nil {
		return nil, errors.New("compensation plan is missing tool")
	}
	need := RequiredApprovals(plan.Tool.SideEffect)
	if need < 1 {
		need = 1
	}
	approvers := make([]string, 0, need)
	for i := 0; i < need; i++ {
		approvers = append(approvers, fmt.Sprintf("policy:compensation:%d", i+1))
	}
	now := g.now().UnixMilli()
	policyVersion := g.cfg.Compensation.PolicyVersion
	if policyVersion == "" {
		policyVersion = "compensation-v1"
	}
	cred := &pb.ApprovalCredential{
		ApprovalId:     "apr-comp-" + uuid.NewString()[:12],
		TaskId:         taskID,
		RunId:          runID,
		StepId:         stepID,
		ToolName:       plan.Tool.Name,
		ArgsDigest:     plan.ArgsDigest,
		IdempotencyKey: plan.IdempotencyKey,
		Approvers:      approvers,
		ApprovedAtMs:   now,
		ExpiresAtMs:    now + g.cfg.Approvers.CredentialTTLMs,
		PolicyVersion:  policyVersion,
	}
	if err := sign.SignApprovalCredential(g.kp, cred); err != nil {
		return nil, err
	}
	return cred, nil
}

func (g *Governance) CreateApprovalFromPEP(tpID string, req *pb.ApprovalRequest, requester, deptID, policyVersion, traceID string) (*ApprovalRecord, error) {
	return g.CreateApprovalFromPEPForTrigger(tpID, req, requester, deptID, policyVersion, traceID, "")
}

func (g *Governance) CreateApprovalFromPEPForTrigger(tpID string, req *pb.ApprovalRequest, requester, deptID, policyVersion, traceID, triggerID string) (*ApprovalRecord, error) {
	if req == nil {
		return nil, errors.New("approval requirement is nil")
	}
	g.approvalMu.Lock()
	id := req.ApprovalId
	if id == "" {
		id = "apr-" + uuid.NewString()[:12]
	}
	var out *ApprovalRecord
	created := false
	err := g.st.Update(func(tx *store.Tx) error {
		var existing ApprovalRecord
		found, err := store.GetJSON(tx.Bucket([]byte(store.BApprovals)), approvalBucketKey(id), &existing)
		if err != nil {
			return err
		}
		if found {
			cp := existing
			out = &cp
			return nil
		}
		now := g.now().UnixMilli()
		required := 2
		sideEffect := req.Risk
		rollback := "none"
		risk := req.Risk
		if _, tool, ok := g.reg.FindToolOn(tpID, req.ToolName); ok && tool != nil {
			required = g.approvalNeedFor(triggerID, tool.SideEffect)
			sideEffect = tool.SideEffect.String()
			rollback = tool.Rollback
			if risk == "" {
				risk = riskLabel(tool.SideEffect)
			}
		}
		if required == 0 {
			required = 1
		}
		expires := req.ExpiresAtMs
		if expires <= 0 {
			expires = now + g.cfg.ApprovalSLA()
		}
		rec := &ApprovalRecord{
			ApprovalID:        id,
			TaskID:            req.TaskId,
			RunID:             req.RunId,
			StepID:            req.StepId,
			ToolName:          req.ToolName,
			TouchpointID:      tpID,
			ArgsDigest:        req.ArgsDigest,
			IdempotencyKey:    req.IdempotencyKey,
			RequestSummary:    req.RequestSummary,
			Risk:              risk,
			SideEffect:        sideEffect,
			Rollback:          rollback,
			Requester:         requester,
			DeptID:            deptID,
			Status:            ApprovalPending,
			RequiredApprovals: required,
			Approvers:         []string{},
			Actions:           []ApprovalAction{},
			CreatedAtMs:       now,
			ExpiresAtMs:       expires,
			PolicyVersion:     policyVersion,
			TraceID:           traceID,
		}
		if _, err := g.audit.AppendTx(tx, audit.Record{
			EventType:        audit.TypeApproval,
			DeptID:           deptID,
			RequesterID:      requester,
			Principal:        &audit.Principal{UserID: requester, AgentID: "star-core"},
			TaskID:           rec.TaskID,
			RunID:            rec.RunID,
			StepID:           rec.StepID,
			TouchpointID:     tpID,
			PolicyIDVersion:  policyVersion,
			Decision:         "requested",
			ArgsDigest:       rec.ArgsDigest,
			IdempotencyKey:   rec.IdempotencyKey,
			ApprovalTicketID: rec.ApprovalID,
			TraceID:          traceID,
			Detail:           fmt.Sprintf("pep_initiated=true tool=%s required_approvals=%d risk=%s", rec.ToolName, rec.RequiredApprovals, rec.Risk),
		}); err != nil {
			return err
		}
		if err := store.PutJSON(tx.Bucket([]byte(store.BApprovals)), approvalBucketKey(rec.ApprovalID), rec); err != nil {
			return err
		}
		out = rec
		created = true
		return nil
	})
	if err != nil {
		g.approvalMu.Unlock()
		return nil, err
	}
	g.approvalMu.Unlock()
	if created {
		g.fireApprovalCreated(out)
	}
	return out, nil
}

func (g *Governance) AttachApprovalFederation(approvalID, correlationID string, originRef *federation.OriginTaskRef) error {
	if g == nil || approvalID == "" || (correlationID == "" && originRef == nil) {
		return nil
	}
	g.approvalMu.Lock()
	defer g.approvalMu.Unlock()
	return g.st.Update(func(tx *store.Tx) error {
		var rec ApprovalRecord
		found, err := store.GetJSON(tx.Bucket([]byte(store.BApprovals)), approvalBucketKey(approvalID), &rec)
		if err != nil || !found {
			return err
		}
		rec.CorrelationID = correlationID
		rec.OriginTaskRef = originRef
		return store.PutJSON(tx.Bucket([]byte(store.BApprovals)), approvalBucketKey(rec.ApprovalID), &rec)
	})
}

func (g *Governance) CancelOpenApprovalsForTask(taskID, reason string) (int, error) {
	g.approvalMu.Lock()
	defer g.approvalMu.Unlock()
	now := g.now().UnixMilli()
	canceledIDs := []string{}
	err := g.st.Update(func(tx *store.Tx) error {
		var all []*ApprovalRecord
		if err := tx.Bucket([]byte(store.BApprovals)).ForEach(func(k, v []byte) error {
			var rec ApprovalRecord
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			if rec.TaskID == taskID && rec.Status == ApprovalPending {
				cp := rec
				all = append(all, &cp)
			}
			return nil
		}); err != nil {
			return err
		}
		for _, rec := range all {
			rec.Status = ApprovalCanceled
			rec.DecidedAtMs = now
			if _, err := g.audit.AppendTx(tx, audit.Record{
				EventType:        audit.TypeApproval,
				DeptID:           rec.DeptID,
				RequesterID:      rec.Requester,
				Principal:        &audit.Principal{AgentID: "star-core"},
				TaskID:           rec.TaskID,
				RunID:            rec.RunID,
				StepID:           rec.StepID,
				TouchpointID:     rec.TouchpointID,
				PolicyIDVersion:  rec.PolicyVersion,
				Decision:         "canceled",
				ArgsDigest:       rec.ArgsDigest,
				IdempotencyKey:   rec.IdempotencyKey,
				ApprovalTicketID: rec.ApprovalID,
				TraceID:          rec.TraceID,
				CorrelationID:    rec.CorrelationID,
				OriginTaskRef:    rec.OriginTaskRef,
				Detail:           reason,
			}); err != nil {
				return err
			}
			if err := store.PutJSON(tx.Bucket([]byte(store.BApprovals)), approvalBucketKey(rec.ApprovalID), rec); err != nil {
				return err
			}
			canceledIDs = append(canceledIDs, rec.ApprovalID)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for range canceledIDs {
		obs.Default().Counter("agentos.approvals.decided", map[string]string{"decision": "canceled"}, 1)
	}
	return len(canceledIDs), nil
}

func (g *Governance) ApprovalTimeout() time.Duration {
	return time.Duration(g.cfg.ApprovalSLA()) * time.Millisecond
}
