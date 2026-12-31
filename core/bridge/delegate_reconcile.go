package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/core/orchestration"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (b *Bridge) handleReconcile(cmd *pb.Command) *pb.Receipt {
	r := &pb.Receipt{
		ReceiptId: "rcpt-bridge-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, PolicyVersion: "bridge.v1", Kind: "reconcile",
		ToolName: cmd.ToolName, StartedAtMs: b.nowMs(), TraceId: cmd.TraceId, TouchpointId: b.bc.TouchpointID,
	}
	signOnly := func() *pb.Receipt {
		r.FinishedAtMs = b.nowMs()
		_ = sign.SignReceipt(b.keyPair(), r)
		return r
	}
	if why, ok := b.validateToken(cmd.Requester); !ok {
		r.Decision = "denied"
		r.Outcome = "failed"
		r.ReconcileStatus = "unknown"
		r.Reason = why
		return signOnly()
	}
	var p struct {
		IdempotencyKey string `json:"idempotency_key"`
	}
	_ = json.Unmarshal(cmd.Params, &p)
	r.IdempotencyKey = p.IdempotencyKey
	r.Decision = "allowed"
	if p.IdempotencyKey == "" {
		r.Outcome = "failed"
		r.ReconcileStatus = "unknown"
		r.Reason = "missing idempotency_key"
		return signOnly()
	}
	b.idemMu.Lock()
	_, inFlight := b.inflight[p.IdempotencyKey]
	b.idemMu.Unlock()
	if inFlight {
		r.Outcome = "unknown"
		r.ReconcileStatus = "in_progress"
		r.Reason = "in_progress"
		return signOnly()
	}
	outRec, found := b.getOutRecord(p.IdempotencyKey)
	if !found {
		r.Outcome = "failed"
		r.ReconcileStatus = "not_executed"
		r.Reason = "not_executed"
		return signOnly()
	}
	if len(outRec.ReceiptJSON) > 0 && (outRec.State == DelegStateSucceeded || outRec.State == DelegStateFailed) {
		var orig pb.Receipt
		if store.UnmarshalProto(outRec.ReceiptJSON, &orig) == nil {
			r.Outcome = orig.Outcome
			r.ReconcileStatus = "executed"
			r.ArgsDigest = outRec.ArgsDigest
			r.ResultDigest = orig.ResultDigest
			r.SideEffect = orig.SideEffect
			r.SideEffectDesc = "idempotency_record_found"
			r.Reason = "idempotency_record_found"
			r.ResultJson = truncate(orig.ResultJson, 2048)
			return signOnly()
		}
	}
	if b.PeerQuarantined(outRec.PeerID) {
		r.Outcome = "unknown"
		r.ReconcileStatus = "unknown"
		r.Reason = "peer_quarantined"
		return signOnly()
	}
	pr := b.findPeerByID(outRec.PeerID)
	if pr == nil {
		r.Outcome = "unknown"
		r.ReconcileStatus = "unknown"
		r.Reason = "peer_unknown"
		return signOnly()
	}
	if outRec.RemoteTaskID == "" {
		r.Outcome = "unknown"
		r.ReconcileStatus = "in_progress"
		r.Reason = "awaiting_remote_accept"
		return signOnly()
	}
	ctx, cancel := context.WithTimeout(b.ctx, time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond)
	defer cancel()
	var st DelegationStatus
	if err := b.doPeerJSON(ctx, pr, http.MethodGet, "/hub/v1/bridge/delegations/"+outRec.DelegationID, nil, &st); err != nil {
		r.Outcome = "unknown"
		r.ReconcileStatus = "in_progress"
		r.Reason = "remote_unavailable: " + truncate(classifyRemoteErr(err), 80)
		return signOnly()
	}
	if !st.Terminal {
		r.Outcome = "unknown"
		r.ReconcileStatus = "in_progress"
		r.Reason = "remote_status=" + st.Status
		return signOnly()
	}
	outRec.RemoteTaskID = st.TaskID
	outRec.RemoteStatus = st.Status
	outRec.RemoteOutcome = st.Outcome
	outRec.RemoteReason = st.Reason
	outRec.RemoteSummary = st.Summary
	outRec.RemoteApprovals = st.Approvals
	outRec.RemoteReceipts = st.Receipts
	if st.Outcome == "succeeded" {
		outRec.State = DelegStateSucceeded
	} else {
		outRec.State = DelegStateFailed
	}
	outRec.FinishedAtMs = b.nowMs()
	orig := b.delegateResultReceipt(cmd, outRec.ArgsDigest, outRec, nil)
	outRec.ReceiptID = orig.ReceiptId
	if raw, merr := store.MarshalProto(orig); merr == nil {
		outRec.ReceiptJSON = raw
	}
	_ = b.saveOutRecord(outRec)
	b.auditPeer("bridge_delegation_reconciled", outRec.PeerID, "delegation_id="+outRec.DelegationID+" remote_task_id="+st.TaskID+" outcome="+st.Outcome)
	r.Outcome = orig.Outcome
	r.ReconcileStatus = "executed"
	r.ArgsDigest = outRec.ArgsDigest
	r.ResultDigest = orig.ResultDigest
	r.SideEffect = true
	r.SideEffectDesc = "reconcile_remote_terminal"
	r.Reason = "reconcile_remote_terminal"
	r.ResultJson = truncate(orig.ResultJson, 2048)
	return signOnly()
}

func (b *Bridge) handleCancel(cmd *pb.Command) *pb.Receipt {
	r := &pb.Receipt{
		ReceiptId: "rcpt-bridge-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, IdempotencyKey: cmd.IdempotencyKey, Kind: "cancel",
		ToolName: cmd.ToolName, StartedAtMs: b.nowMs(), TraceId: cmd.TraceId, TouchpointId: b.bc.TouchpointID,
	}
	if why, ok := b.validateToken(cmd.Requester); !ok {
		r.Decision = "denied"
		r.Outcome = "failed"
		r.Reason = why
	} else {
		r.Decision = "allowed"
		r.Outcome = "succeeded"
		r.Reason = "cancel_acknowledged"
		r.ResultJson = `{"cancel_acknowledged":true}`
	}
	r.FinishedAtMs = b.nowMs()
	_ = sign.SignReceipt(b.keyPair(), r)
	return r
}

func (b *Bridge) inboundDelegationTaskIDs(peerID string) []string {
	if b.state == nil {
		return nil
	}
	tasks, err := b.state.ListTasks()
	if err != nil {
		return nil
	}
	out := []string{}
	for _, t := range tasks {
		if t == nil {
			continue
		}
		if t.Requester == "bridge:"+peerID {
			out = append(out, t.TaskID)
		}
	}
	return out
}

func (b *Bridge) outboundTaskIDsForPeer(peerID string) []string {
	out := []string{}
	for _, raw := range b.kvList("bridge:deleg_out:") {
		var rec delegOutRecord
		if json.Unmarshal([]byte(raw), &rec) != nil {
			continue
		}
		if rec.PeerID == peerID && rec.TaskID != "" {
			out = append(out, rec.TaskID)
		}
	}
	return out
}

func (b *Bridge) taskBoundToPeer(t *orchestration.TaskState, peerID string) bool {
	if t == nil {
		return false
	}
	if t.Requester == "bridge:"+peerID {
		return true
	}
	for _, st := range t.Steps {
		if st == nil || st.TouchpointID != b.bc.TouchpointID || len(st.Params) == 0 {
			continue
		}
		var params map[string]any
		if json.Unmarshal(st.Params, &params) != nil {
			continue
		}
		if v, ok := params["peer_id"].(string); ok && strings.TrimSpace(v) == peerID {
			return true
		}
	}
	return false
}

func (b *Bridge) taskIDsForPeer(peerID string) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, id := range append(b.outboundTaskIDsForPeer(peerID), b.inboundDelegationTaskIDs(peerID)...) {
		add(id)
	}
	if b.state != nil {
		if tasks, err := b.state.ListTasks(); err == nil {
			for _, t := range tasks {
				if t != nil && !t.IsTerminal() && b.taskBoundToPeer(t, peerID) {
					add(t.TaskID)
				}
			}
		}
	}
	return out
}
