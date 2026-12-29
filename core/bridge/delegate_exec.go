package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (b *Bridge) pepExecute(cmd *pb.Command) *pb.Receipt {
	nowMs := b.nowMs()
	r := &pb.Receipt{
		ReceiptId: "rcpt-bridge-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, IdempotencyKey: cmd.IdempotencyKey, PolicyVersion: "bridge.v1",
		StartedAtMs: nowMs, TraceId: cmd.TraceId, TouchpointId: b.bc.TouchpointID, Kind: "command", ToolName: cmd.ToolName,
	}
	deny := func(decision, reason string) *pb.Receipt {
		r.Decision = decision
		r.Outcome = "failed"
		r.Reason = reason
		r.FinishedAtMs = b.nowMs()
		_ = sign.SignReceipt(b.kp, r)
		return r
	}
	if why, ok := b.validateToken(cmd.Requester); !ok {
		return deny("denied", why)
	}
	tool := b.tool
	if tool == nil || cmd.ToolName != tool.Name {
		return deny("denied", "unknown_tool")
	}
	if cmd.Action == "read" && tool.SideEffect != pb.ToolContract_READ_ONLY {
		return deny("denied", "action_mismatch")
	}
	if !scopeCovers(cmd.Requester.Scope, tool.Permissions) {
		return deny("denied", "permission_denied")
	}
	if !sensitivityCovers(cmd.Requester.MaxSensitivity, tool.Sensitivity) {
		return deny("denied", "sensitivity_exceeded")
	}
	params := cmd.Params
	if len(bytes.TrimSpace(params)) == 0 {
		params = []byte("{}")
	}
	argsDigest, err := sign.DigestJSON(params)
	if err != nil {
		return deny("denied", "invalid_params: "+err.Error())
	}
	r.ArgsDigest = argsDigest
	if cmd.IdempotencyKey == "" {
		return deny("denied", "missing_idempotency_key")
	}
	b.idemMu.Lock()
	owner, busy := b.inflight[cmd.IdempotencyKey]
	b.idemMu.Unlock()
	if busy && owner != cmd.CommandId {
		r.Decision = "allowed"
		r.Outcome = "unknown"
		r.Reason = "in_progress"
		r.SideEffect = true
		r.FinishedAtMs = b.nowMs()
		_ = sign.SignReceipt(b.kp, r)
		return r
	}
	if rec, found := b.getIdemRecord(cmd.IdempotencyKey); found {
		if rec.ArgsDigest != argsDigest {
			return deny("denied", "idempotency_key_conflict")
		}
		if rec.State == idemStateInProgress {
			r.Decision = "allowed"
			r.Outcome = "unknown"
			r.Reason = "in_progress"
			r.SideEffect = true
			r.FinishedAtMs = b.nowMs()
			_ = sign.SignReceipt(b.kp, r)
			return r
		}
		if len(rec.ReceiptJSON) > 0 {
			var stored pb.Receipt
			if uerr := store.UnmarshalProto(rec.ReceiptJSON, &stored); uerr == nil {
				return b.replayReceipt(&stored)
			}
		}
	}
	if cmd.Approval == nil {
		b.sendApprovalRequest(cmd, tool, argsDigest, cmd.IdempotencyKey)
		return deny("needs_approval", "approval_required")
	}
	if why, ok := b.validateApproval(cmd, tool, argsDigest); !ok {
		return deny("denied", why)
	}
	if cmd.DeadlineMs > 0 && b.nowMs() > cmd.DeadlineMs {
		return deny("denied", "deadline_exceeded")
	}
	var args map[string]any
	if err := json.Unmarshal(params, &args); err != nil || args == nil {
		return deny("denied", "invalid_params")
	}
	r.Decision = "allowed"
	r.SideEffect = true
	r.SideEffectDesc = "REVERSIBLE_WRITE:" + tool.Name
	b.idemMu.Lock()
	b.inflight[cmd.IdempotencyKey] = cmd.CommandId
	b.idemMu.Unlock()
	defer func() {
		b.idemMu.Lock()
		if b.inflight[cmd.IdempotencyKey] == cmd.CommandId {
			delete(b.inflight, cmd.IdempotencyKey)
		}
		b.idemMu.Unlock()
	}()
	inprog := &bridgeIdemRecord{
		IdempotencyKey: cmd.IdempotencyKey, ArgsDigest: argsDigest, CommandID: cmd.CommandId,
		TaskID: cmd.TaskId, RunID: cmd.RunId, StepID: cmd.StepId, ToolName: tool.Name,
		State: idemStateInProgress, RequestedAtMs: r.StartedAtMs, TraceID: cmd.TraceId,
	}
	if err := b.saveIdemRecord(inprog); err != nil {
		r.Decision = "denied"
		r.Outcome = "failed"
		r.Reason = "idempotency_persist_failed"
		r.SideEffect = false
		r.FinishedAtMs = b.nowMs()
		_ = sign.SignReceipt(b.kp, r)
		return r
	}
	out := b.executeDelegate(cmd, args, argsDigest, r)
	if out == nil {
		out = r
	}
	out.StartedAtMs = r.StartedAtMs
	if out.ReceiptId == "" {
		out.ReceiptId = r.ReceiptId
	}
	out.FinishedAtMs = b.nowMs()
	_ = sign.SignReceipt(b.kp, out)
	state := idemStateDone
	if out.Outcome == "unknown" {
		state = idemStateInProgress
	}
	inprog.State = state
	inprog.FinishedAtMs = out.FinishedAtMs
	inprog.ReceiptID = out.ReceiptId
	inprog.Outcome = out.Outcome
	inprog.Reason = out.Reason
	if raw, merr := store.MarshalProto(out); merr == nil {
		inprog.ReceiptJSON = raw
	}
	_ = b.saveIdemRecord(inprog)
	return out
}

func delegationIDForKey(idemKey string) string {
	d := sign.DigestBytes([]byte("bridge-deleg|" + idemKey))
	return "dlg-" + strings.TrimPrefix(d, "sha256:")[:16]
}

func (b *Bridge) failDelegateReceipt(cmd *pb.Command, argsDigest, decision, reason string, sideEffect bool) *pb.Receipt {
	r := &pb.Receipt{
		ReceiptId: "rcpt-bridge-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, IdempotencyKey: cmd.IdempotencyKey, Decision: decision,
		Outcome: "failed", Reason: reason, PolicyVersion: "bridge.v1", Kind: "command", ToolName: cmd.ToolName,
		StartedAtMs: b.nowMs(), TraceId: cmd.TraceId, TouchpointId: b.bc.TouchpointID,
		ArgsDigest: argsDigest, SideEffect: sideEffect,
	}
	if sideEffect {
		r.SideEffectDesc = "REVERSIBLE_WRITE:" + ToolDelegate
	}
	rawResult, _ := json.Marshal(map[string]any{"error": reason, "outcome": "failed"})
	r.ResultJson = string(rawResult)
	if d, derr := sign.DigestJSON([]byte(r.ResultJson)); derr == nil {
		r.ResultDigest = d
	} else {
		r.ResultDigest = sign.DigestBytes([]byte(r.ResultJson))
	}
	return r
}

func (b *Bridge) executeDelegate(cmd *pb.Command, args map[string]any, argsDigest string, base *pb.Receipt) *pb.Receipt {
	peerID, _ := args["peer_id"].(string)
	targetSkill, _ := args["target_skill"].(string)
	intent, _ := args["intent"].(string)
	targetVersion, _ := args["target_version"].(string)
	peerID = strings.TrimSpace(peerID)
	targetSkill = strings.TrimSpace(targetSkill)
	intent = strings.TrimSpace(intent)
	targetVersion = strings.TrimSpace(targetVersion)
	if peerID == "" || targetSkill == "" || intent == "" || len(intent) > 16384 {
		return b.failDelegateReceipt(cmd, argsDigest, "denied", "invalid_params", false)
	}
	var ctxMap map[string]any
	if v, ok := args["context"]; ok && v != nil {
		if m, ok := v.(map[string]any); ok {
			ctxMap = m
		}
	}
	pr := b.findPeerByID(peerID)
	if pr == nil || !pr.config().IsEnabled() {
		return b.failDelegateReceipt(cmd, argsDigest, "denied", "unknown_peer", false)
	}
	if b.PeerQuarantined(peerID) {
		b.auditPeer("bridge_delegation_rejected", peerID, "reason=peer_quarantined idempotency_key="+cmd.IdempotencyKey)
		return b.failDelegateReceipt(cmd, argsDigest, "denied", "peer_quarantined", false)
	}
	pr.mu.Lock()
	state := pr.state
	pr.mu.Unlock()
	if state != PeerStateConnected {
		return b.failDelegateReceipt(cmd, argsDigest, "denied", "peer_unavailable", false)
	}
	nowMs := b.nowMs()
	outRec, found := b.getOutRecord(cmd.IdempotencyKey)
	if !found {
		outRec = &delegOutRecord{
			DelegationID: delegationIDForKey(cmd.IdempotencyKey), PeerID: peerID,
			TargetSkill: targetSkill, TargetVersion: targetVersion, Intent: intent, Context: ctxMap,
			Requester: cmd.Requester.GetSub(), DeptID: cmd.Requester.GetDeptId(), MaxSensitivity: cmd.Requester.GetMaxSensitivity(),
			TraceID: cmd.TraceId, IdempotencyKey: cmd.IdempotencyKey, ArgsDigest: argsDigest,
			TaskID: cmd.TaskId, RunID: cmd.RunId, StepID: cmd.StepId, State: DelegStatePending, CreatedAtMs: nowMs,
		}
		if err := b.saveOutRecord(outRec); err != nil {
			return b.failDelegateReceipt(cmd, argsDigest, "denied", "delegation_persist_failed", false)
		}
	} else if outRec.ArgsDigest != argsDigest {
		return b.failDelegateReceipt(cmd, argsDigest, "denied", "idempotency_key_conflict", false)
	}
	if outRec.RemoteTaskID == "" {
		pr.mu.Lock()
		pr.stats.DelegationsOut++
		pr.mu.Unlock()
	}
	req := DelegationRequest{
		DelegationID: outRec.DelegationID, OriginCoreID: b.cfg.CoreID, OriginBridgeID: b.bc.BridgeID,
		TargetSkill: outRec.TargetSkill, TargetVersion: outRec.TargetVersion, Intent: outRec.Intent,
		Context: outRec.Context, RequesterSubject: outRec.Requester, RequesterDept: outRec.DeptID,
		MaxSensitivity: outRec.MaxSensitivity, TraceID: outRec.TraceID,
	}
	deadline := outRec.CreatedAtMs + b.bc.DelegationTimeoutMs
	poll := time.Duration(b.bc.PollIntervalMs) * time.Millisecond
	for {
		if b.PeerQuarantined(peerID) {
			outRec.State = DelegStateFailed
			outRec.Reason = "peer_quarantined"
			outRec.FinishedAtMs = b.nowMs()
			_ = b.saveOutRecord(outRec)
			b.auditPeer("bridge_delegation_failed", peerID, "delegation_id="+outRec.DelegationID+" reason=peer_quarantined")
			return b.failDelegateReceipt(cmd, argsDigest, "denied", "peer_quarantined", outRec.RemoteTaskID != "")
		}
		ctx, cancel := context.WithTimeout(b.ctx, time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond)
		var remoteErr error
		if outRec.RemoteTaskID == "" {
			var resp DelegationResponse
			remoteErr = b.doPeerJSON(ctx, pr, http.MethodPost, "/hub/v1/bridge/delegations", req, &resp)
			if remoteErr == nil {
				outRec.RemoteTaskID = resp.TaskID
				outRec.State = DelegStateAccepted
				_ = b.saveOutRecord(outRec)
				b.auditPeer("bridge_delegation_sent", peerID, "delegation_id="+outRec.DelegationID+" remote_task_id="+resp.TaskID+" skill="+outRec.TargetSkill+" idempotency_key="+outRec.IdempotencyKey)
				b.auditPeer("bridge_delegation_routed", peerID, "delegation_id="+outRec.DelegationID+" local_task="+cmd.TaskId+" remote_task="+resp.TaskID)
			}
		}
		cancel()
		if remoteErr != nil {
			var re *remoteError
			if errors.As(remoteErr, &re) {
				if re.Code == ErrQuarantined || re.Code == ErrDelegationDenied || re.Code == ErrAuth || re.Code == ErrPeerUnknown || re.Code == ErrBadRequest {
					outRec.State = DelegStateFailed
					outRec.Reason = "remote_" + strings.ToLower(re.Code)
					outRec.FinishedAtMs = b.nowMs()
					_ = b.saveOutRecord(outRec)
					return b.failDelegateReceipt(cmd, argsDigest, "denied", outRec.Reason, outRec.RemoteTaskID != "")
				}
			}
			if b.nowMs() >= deadline {
				return b.unknownDelegateReceipt(cmd, argsDigest, outRec, "delegation_timeout")
			}
			time.Sleep(poll)
			continue
		}
		ctx2, cancel2 := context.WithTimeout(b.ctx, time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond)
		var st DelegationStatus
		statusErr := b.doPeerJSON(ctx2, pr, http.MethodGet, "/hub/v1/bridge/delegations/"+outRec.DelegationID, nil, &st)
		cancel2()
		if statusErr != nil {
			var re *remoteError
			if errors.As(statusErr, &re) && (re.Code == ErrQuarantined || re.Code == ErrAuth || re.Code == ErrPeerUnknown) {
				outRec.State = DelegStateFailed
				outRec.Reason = "remote_" + strings.ToLower(re.Code)
				outRec.FinishedAtMs = b.nowMs()
				_ = b.saveOutRecord(outRec)
				return b.failDelegateReceipt(cmd, argsDigest, "denied", outRec.Reason, true)
			}
			if b.nowMs() >= deadline {
				return b.unknownDelegateReceipt(cmd, argsDigest, outRec, "delegation_timeout")
			}
			time.Sleep(poll)
			continue
		}
		if st.Terminal {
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
			receipt := b.delegateResultReceipt(cmd, argsDigest, outRec, nil)
			outRec.ReceiptID = receipt.ReceiptId
			outRec.ReceiptJSON = nil
			if raw, merr := store.MarshalProto(receipt); merr == nil {
				outRec.ReceiptJSON = raw
			}
			_ = b.saveOutRecord(outRec)
			b.auditPeer("bridge_delegation_completed", peerID, "delegation_id="+outRec.DelegationID+" remote_task_id="+st.TaskID+" outcome="+st.Outcome+" idempotency_key="+outRec.IdempotencyKey)
			return receipt
		}
		if b.nowMs() >= deadline {
			return b.unknownDelegateReceipt(cmd, argsDigest, outRec, "delegation_timeout")
		}
		time.Sleep(poll)
	}
}

func (b *Bridge) delegatedResultJSON(outRec *delegOutRecord, outcome, reason string) string {
	payload := map[string]any{
		"delegation_id": outRec.DelegationID, "peer_id": outRec.PeerID,
		"remote_core_id": "", "remote_task_id": outRec.RemoteTaskID, "remote_status": outRec.RemoteStatus,
		"remote_outcome": outRec.RemoteOutcome, "remote_reason": outRec.RemoteReason,
		"remote_summary": outRec.RemoteSummary, "remote_approvals": outRec.RemoteApprovals,
		"remote_receipts": outRec.RemoteReceipts, "outcome": outcome, "reason": reason,
	}
	if pr := b.findPeerByID(outRec.PeerID); pr != nil {
		payload["remote_core_id"] = pr.config().CoreID
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

func (b *Bridge) delegateResultReceipt(cmd *pb.Command, argsDigest string, outRec *delegOutRecord, base *pb.Receipt) *pb.Receipt {
	r := &pb.Receipt{
		ReceiptId: "rcpt-bridge-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, IdempotencyKey: cmd.IdempotencyKey, Decision: "allowed",
		PolicyVersion: "bridge.v1", Kind: "command", ToolName: cmd.ToolName,
		StartedAtMs: b.nowMs(), FinishedAtMs: b.nowMs(), TraceId: cmd.TraceId, TouchpointId: b.bc.TouchpointID,
		ArgsDigest: argsDigest, SideEffect: true, SideEffectDesc: "REVERSIBLE_WRITE:" + ToolDelegate,
	}
	if base != nil {
		r.StartedAtMs = base.StartedAtMs
	}
	if outRec.State == DelegStateSucceeded {
		r.Outcome = "succeeded"
		r.Reason = "remote_succeeded"
	} else {
		r.Outcome = "failed"
		r.Reason = "remote_failed"
		if outRec.RemoteReason != "" {
			r.Reason = "remote_failed: " + truncate(outRec.RemoteReason, 120)
		}
	}
	r.ResultJson = b.delegatedResultJSON(outRec, r.Outcome, r.Reason)
	if d, derr := sign.DigestJSON([]byte(r.ResultJson)); derr == nil {
		r.ResultDigest = d
	} else {
		r.ResultDigest = sign.DigestBytes([]byte(r.ResultJson))
	}
	r.FinishedAtMs = b.nowMs()
	return r
}

func (b *Bridge) unknownDelegateReceipt(cmd *pb.Command, argsDigest string, outRec *delegOutRecord, reason string) *pb.Receipt {
	r := &pb.Receipt{
		ReceiptId: "rcpt-bridge-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, IdempotencyKey: cmd.IdempotencyKey, Decision: "allowed",
		Outcome: "unknown", Reason: reason, PolicyVersion: "bridge.v1", Kind: "command", ToolName: cmd.ToolName,
		StartedAtMs: b.nowMs(), FinishedAtMs: b.nowMs(), TraceId: cmd.TraceId, TouchpointId: b.bc.TouchpointID,
		ArgsDigest: argsDigest, SideEffect: true, SideEffectDesc: "REVERSIBLE_WRITE:" + ToolDelegate,
	}
	r.ResultJson = b.delegatedResultJSON(outRec, "unknown", reason)
	if d, derr := sign.DigestJSON([]byte(r.ResultJson)); derr == nil {
		r.ResultDigest = d
	} else {
		r.ResultDigest = sign.DigestBytes([]byte(r.ResultJson))
	}
	return r
}
