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
	_, _ = a.Audit.Append(audit.Record{
		EventType: audit.TypeApproval, Principal: &audit.Principal{AgentID: "star-core"}, TaskID: in.TaskID, RunID: in.RunID, StepID: in.StepID,
		TouchpointID: tpID, ApprovalTicketID: in.ApprovalID, Decision: "decision_delivered",
		ArgsDigest: in.ArgsDigest, TraceID: in.TraceID, Detail: "decision=" + in.Decision,
	})
	return nil
}
