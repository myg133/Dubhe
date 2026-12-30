package orchestration

import (
	"context"

	"agentos/core/audit"
	"agentos/core/governance"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func HandlePepApprovalRequest(state *StateStore, gov *governance.Governance, tpID string, req *pb.ApprovalRequest) {
	if req == nil || req.TaskId == "" {
		return
	}
	task, ok, err := state.GetTask(req.TaskId)
	if err != nil || !ok {
		return
	}
	rec, err := gov.CreateApprovalFromPEP(tpID, req, task.Requester, task.DeptID, task.PolicyVersion, task.TraceID)
	if err != nil {
		return
	}
	_ = gov.AttachApprovalFederation(rec.ApprovalID, TaskCorrelation(task), TaskOriginRef(task))
	_, _ = state.UpdateTask(task.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		t.Status = TaskWaitingApproval
		t.ApprovalIDs = appendUnique(t.ApprovalIDs, rec.ApprovalID)
		if st := t.FindStep(rec.StepID); st != nil {
			st.Status = StepWaitingApproval
			st.ApprovalID = rec.ApprovalID
			st.ArgsDigest = rec.ArgsDigest
			st.IdempotencyKey = rec.IdempotencyKey
			st.TouchpointID = tpID
		}
		if t.Manifest != nil {
			t.Manifest.ApprovalTickets = appendUnique(t.Manifest.ApprovalTickets, rec.ApprovalID)
		}
		return nil
	})
}

func (a *Activities) ResolveApprovalTouchpoint(ctx context.Context, in DeliverApprovalInput) (string, error) {
	if in.TouchpointID != "" {
		return in.TouchpointID, nil
	}
	if in.StepID != "" {
		if task, ok, err := a.State.GetTask(in.TaskID); err == nil && ok {
			if st := task.FindStep(in.StepID); st != nil && st.TouchpointID != "" {
				return st.TouchpointID, nil
			}
		}
	}
	if rec, ok, err := a.Gov.GetApproval(in.ApprovalID); err == nil && ok && rec.TouchpointID != "" {
		return rec.TouchpointID, nil
	}
	return "", nil
}

func (a *Activities) DeliverApprovalDecision(ctx context.Context, in DeliverApprovalInput) error {
	dg, ok := a.GW.(interface {
		DeliverApprovalDecision(ctx context.Context, tpID string, dec *pb.ApprovalDecision) error
	})
	if !ok {
		return nil
	}
	tpID := in.TouchpointID
	if tpID == "" {
		resolved, _ := a.ResolveApprovalTouchpoint(ctx, in)
		tpID = resolved
	}
	if tpID == "" {
		return nil
	}
	dec := &pb.ApprovalDecision{
		ApprovalId:  in.ApprovalID,
		Decision:    in.Decision,
		Approvers:   append([]string(nil), in.Approvers...),
		ArgsDigest:  in.ArgsDigest,
		DecidedAtMs: in.DecidedAtMs,
		TraceId:     in.TraceID,
	}
	if dec.DecidedAtMs == 0 {
		dec.DecidedAtMs = a.nowMs()
	}
	if len(in.CredentialJSON) > 0 {
		cred := &pb.ApprovalCredential{}
		if err := storeUnmarshal(in.CredentialJSON, cred); err == nil {
			dec.Approval = cred
		}
	}
	if err := dg.DeliverApprovalDecision(ctx, tpID, dec); err != nil {
		return err
	}
	var task *TaskState
	if t, ok, err := a.State.GetTask(in.TaskID); err == nil && ok {
		task = t
	}
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeApproval, Principal: &audit.Principal{AgentID: "star-core"}, TaskID: in.TaskID, RunID: in.RunID, StepID: in.StepID,
		TouchpointID: tpID, ApprovalTicketID: in.ApprovalID, Decision: "decision_delivered",
		ArgsDigest: in.ArgsDigest, TraceID: in.TraceID, Detail: "decision=" + in.Decision,
		CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
	})
	return nil
}

type CreateApprovalInput struct {
	TaskID      string                    `json:"task_id"`
	RunID       string                    `json:"run_id"`
	StepID      string                    `json:"step_id"`
	Requirement ApprovalRequirementOutput `json:"requirement"`
}

type CreateApprovalResult struct {
	ApprovalID string `json:"approval_id"`
}

func decodeApproval(raw []byte) (*pb.ApprovalCredential, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	c := &pb.ApprovalCredential{}
	if err := storeUnmarshal(raw, c); err != nil {
		return nil, err
	}
	return c, nil
}

func (a *Activities) CreateApproval(ctx context.Context, in CreateApprovalInput) (CreateApprovalResult, error) {
	var out CreateApprovalResult
	task, step, err := a.loadTaskStep(in.TaskID, in.StepID)
	if err != nil {
		return out, err
	}
	req := &governance.ApprovalRequirement{
		ToolName: in.Requirement.ToolName, ArgsDigest: in.Requirement.ArgsDigest, IdempotencyKey: in.Requirement.IdempotencyKey,
		SideEffect: in.Requirement.SideEffect, RequiredApprovals: in.Requirement.RequiredApprovals,
		Risk: in.Requirement.Risk, Summary: in.Requirement.Summary, Rollback: in.Requirement.Rollback,
		CorrelationID: TaskCorrelation(task), OriginTaskRef: TaskOriginRef(task),
		ExecutionMode: in.Requirement.ExecutionMode, BoundedSummary: in.Requirement.BoundedSummary,
		SamplingRate: in.Requirement.SamplingRate, S3Excluded: in.Requirement.S3Excluded,
	}
	rec, err := a.Gov.CreateApproval(task.TaskID, task.RunID, step.StepID, step.TouchpointID, task.Requester, task.DeptID, task.PolicyVersion, task.TraceID, req)
	if err != nil {
		return out, err
	}
	_, err = a.State.UpdateTask(task.TaskID, func(t *TaskState) error {
		if t.IsTerminal() {
			return nil
		}
		t.Status = TaskWaitingApproval
		t.ApprovalIDs = appendUnique(t.ApprovalIDs, rec.ApprovalID)
		if st := t.FindStep(in.StepID); st != nil {
			st.Status = StepWaitingApproval
			st.ApprovalID = rec.ApprovalID
		}
		if t.Manifest != nil {
			t.Manifest.ApprovalTickets = appendUnique(t.Manifest.ApprovalTickets, rec.ApprovalID)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	out.ApprovalID = rec.ApprovalID
	return out, nil
}

type DeliverApprovalInput struct {
	TaskID         string   `json:"task_id"`
	RunID          string   `json:"run_id"`
	StepID         string   `json:"step_id"`
	TouchpointID   string   `json:"touchpoint_id"`
	ApprovalID     string   `json:"approval_id"`
	Decision       string   `json:"decision"`
	Approvers      []string `json:"approvers,omitempty"`
	CredentialJSON []byte   `json:"credential_json,omitempty"`
	ArgsDigest     string   `json:"args_digest,omitempty"`
	DecidedAtMs    int64    `json:"decided_at_ms,omitempty"`
	TraceID        string   `json:"trace_id,omitempty"`
}
