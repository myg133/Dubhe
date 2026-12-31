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
	"agentos/shared/federation"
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
		_ = sign.SignReceipt(b.keyPair(), r)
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
		_ = sign.SignReceipt(b.keyPair(), r)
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
			_ = sign.SignReceipt(b.keyPair(), r)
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
		_ = sign.SignReceipt(b.keyPair(), r)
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
	_ = sign.SignReceipt(b.keyPair(), out)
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

func delegateArgs(args map[string]any) (string, string, string, string, map[string]any, bool) {
	peerID, _ := args["peer_id"].(string)
	targetSkill, _ := args["target_skill"].(string)
	intent, _ := args["intent"].(string)
	targetVersion, _ := args["target_version"].(string)
	peerID = strings.TrimSpace(peerID)
	targetSkill = strings.TrimSpace(targetSkill)
	intent = strings.TrimSpace(intent)
	targetVersion = strings.TrimSpace(targetVersion)
	if peerID == "" || targetSkill == "" || intent == "" || len(intent) > 16384 {
		return "", "", "", "", nil, false
	}
	var ctxMap map[string]any
	if v, ok := args["context"]; ok && v != nil {
		if m, ok := v.(map[string]any); ok {
			ctxMap = m
		}
	}
	return peerID, targetSkill, intent, targetVersion, ctxMap, true
}

func (b *Bridge) preflightDelegatePeer(peerID string) (*peerRuntime, string) {
	pr := b.findPeerByID(peerID)
	if pr == nil || !pr.config().IsEnabled() {
		return nil, "unknown_peer"
	}
	if b.PeerQuarantined(peerID) {
		b.auditPeer("bridge_delegation_rejected", peerID, "reason=peer_quarantined")
		return nil, "peer_quarantined"
	}
	pr.mu.Lock()
	state := pr.state
	pr.mu.Unlock()
	if state != PeerStateConnected {
		return nil, "peer_unavailable"
	}
	return pr, ""
}

func (b *Bridge) loadOrCreateOutRecord(cmd *pb.Command, argsDigest, peerID, targetSkill, targetVersion, intent string, ctxMap map[string]any) (*delegOutRecord, *pb.Receipt) {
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
			return nil, b.failDelegateReceipt(cmd, argsDigest, "denied", "delegation_persist_failed", false)
		}
	} else if outRec.ArgsDigest != argsDigest {
		return nil, b.failDelegateReceipt(cmd, argsDigest, "denied", "idempotency_key_conflict", false)
	}
	if outRec.RemoteTaskID == "" {
		if pr := b.findPeerByID(peerID); pr != nil {
			pr.mu.Lock()
			pr.stats.DelegationsOut++
			pr.mu.Unlock()
		}
	}
	return outRec, nil
}

func (b *Bridge) executeDelegate(cmd *pb.Command, args map[string]any, argsDigest string, base *pb.Receipt) *pb.Receipt {
	peerID, targetSkill, intent, targetVersion, ctxMap, ok := delegateArgs(args)
	if !ok {
		return b.failDelegateReceipt(cmd, argsDigest, "denied", "invalid_params", false)
	}
	pr, denyReason := b.preflightDelegatePeer(peerID)
	if denyReason != "" {
		return b.failDelegateReceipt(cmd, argsDigest, "denied", denyReason, false)
	}
	outRec, early := b.loadOrCreateOutRecord(cmd, argsDigest, peerID, targetSkill, targetVersion, intent, ctxMap)
	if early != nil {
		return early
	}
	req, buildReason := b.prepareDelegateRequest(cmd, args, outRec)
	if buildReason != "" {
		outRec.State = DelegStateFailed
		outRec.Reason = buildReason
		outRec.FinishedAtMs = b.nowMs()
		_ = b.saveOutRecord(outRec)
		b.auditPeerCorrelation("bridge_delegation_failed", peerID, outRec.CorrelationID, "delegation_id="+outRec.DelegationID+" reason="+buildReason)
		return b.failDelegateReceipt(cmd, argsDigest, "denied", buildReason, false)
	}
	if req.Schema == federation.SchemaDelegationV2 {
		if len(outRec.EnvelopeJSON) == 0 {
			if perr := b.persistV2Envelope(cmd, req, outRec); perr != nil {
				return b.failDelegateReceipt(cmd, argsDigest, "denied", "delegation_persist_failed", false)
			}
		} else {
			b.recordOutboundTaskFederation(cmd, req)
		}
	}
	return b.runDelegateLoop(cmd, argsDigest, pr, outRec, req)
}

func (b *Bridge) runDelegateLoop(cmd *pb.Command, argsDigest string, pr *peerRuntime, outRec *delegOutRecord, req *DelegationRequest) *pb.Receipt {
	deadline := outRec.CreatedAtMs + b.bc.DelegationTimeoutMs
	poll := time.Duration(b.bc.PollIntervalMs) * time.Millisecond
	for {
		if b.PeerQuarantined(outRec.PeerID) {
			outRec.State = DelegStateFailed
			outRec.Reason = "peer_quarantined"
			outRec.FinishedAtMs = b.nowMs()
			_ = b.saveOutRecord(outRec)
			b.auditPeerCorrelation("bridge_delegation_failed", outRec.PeerID, outRec.CorrelationID, "delegation_id="+outRec.DelegationID+" reason=peer_quarantined")
			return b.failDelegateReceipt(cmd, argsDigest, "denied", "peer_quarantined", outRec.RemoteTaskID != "")
		}
		if outRec.RemoteTaskID == "" {
			if receipt := b.delegateSendAttempt(cmd, argsDigest, pr, outRec, req, deadline); receipt != nil {
				return receipt
			}
		}
		if outRec.RemoteTaskID != "" {
			if receipt := b.delegatePollAttempt(cmd, argsDigest, pr, outRec, deadline); receipt != nil {
				return receipt
			}
		}
		if b.nowMs() >= deadline {
			return b.unknownDelegateReceipt(cmd, argsDigest, outRec, "delegation_timeout")
		}
		time.Sleep(poll)
	}
}

func (b *Bridge) delegateSendAttempt(cmd *pb.Command, argsDigest string, pr *peerRuntime, outRec *delegOutRecord, req *DelegationRequest, deadline int64) *pb.Receipt {
	ctx, cancel := context.WithTimeout(b.ctx, time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond)
	var resp DelegationResponse
	err := b.doPeerJSON(ctx, pr, http.MethodPost, "/hub/v1/bridge/delegations", req, &resp)
	cancel()
	if err == nil {
		outRec.RemoteTaskID = resp.TaskID
		outRec.State = DelegStateAccepted
		if resp.CorrelationID != "" {
			outRec.CorrelationID = resp.CorrelationID
		}
		if resp.CapabilityRef != nil {
			outRec.CapabilityRef = resp.CapabilityRef
		}
		outRec.RemotePrincipal = resp.Principal
		_ = b.saveOutRecord(outRec)
		b.auditPeerCorrelation("bridge_delegation_sent", outRec.PeerID, outRec.CorrelationID, "delegation_id="+outRec.DelegationID+" remote_task_id="+resp.TaskID+" skill="+outRec.TargetSkill+" idempotency_key="+outRec.IdempotencyKey)
		b.auditPeerCorrelation("bridge_delegation_routed", outRec.PeerID, outRec.CorrelationID, "delegation_id="+outRec.DelegationID+" local_task="+cmd.TaskId+" remote_task="+resp.TaskID)
		return nil
	}
	var re *remoteError
	if errors.As(err, &re) && terminalRemoteCode(re.Code) {
		reason := remoteRejectReason(re.Code, re.Reason)
		outRec.State = DelegStateFailed
		outRec.Reason = reason
		outRec.FinishedAtMs = b.nowMs()
		_ = b.saveOutRecord(outRec)
		b.auditPeerCorrelation("bridge_delegation_rejected", outRec.PeerID, outRec.CorrelationID, "delegation_id="+outRec.DelegationID+" reason="+reason)
		return b.failDelegateReceipt(cmd, argsDigest, "denied", reason, outRec.RemoteTaskID != "")
	}
	if b.nowMs() >= deadline {
		return b.unknownDelegateReceipt(cmd, argsDigest, outRec, "delegation_timeout")
	}
	return nil
}

func (b *Bridge) delegatePollAttempt(cmd *pb.Command, argsDigest string, pr *peerRuntime, outRec *delegOutRecord, deadline int64) *pb.Receipt {
	ctx, cancel := context.WithTimeout(b.ctx, time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond)
	var st DelegationStatus
	err := b.doPeerJSON(ctx, pr, http.MethodGet, "/hub/v1/bridge/delegations/"+outRec.DelegationID, nil, &st)
	cancel()
	if err != nil {
		var re *remoteError
		if errors.As(err, &re) && (re.Code == ErrQuarantined || re.Code == ErrAuth || re.Code == ErrPeerUnknown) {
			outRec.State = DelegStateFailed
			outRec.Reason = "remote_" + strings.ToLower(re.Code)
			outRec.FinishedAtMs = b.nowMs()
			_ = b.saveOutRecord(outRec)
			return b.failDelegateReceipt(cmd, argsDigest, "denied", outRec.Reason, true)
		}
		if b.nowMs() >= deadline {
			return b.unknownDelegateReceipt(cmd, argsDigest, outRec, "delegation_timeout")
		}
		return nil
	}
	if !st.Terminal {
		return nil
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
	receipt := b.delegateResultReceipt(cmd, argsDigest, outRec, nil)
	outRec.ReceiptID = receipt.ReceiptId
	outRec.ReceiptJSON = nil
	if raw, merr := store.MarshalProto(receipt); merr == nil {
		outRec.ReceiptJSON = raw
	}
	_ = b.saveOutRecord(outRec)
	b.auditPeerCorrelation("bridge_delegation_completed", outRec.PeerID, outRec.CorrelationID, "delegation_id="+outRec.DelegationID+" remote_task_id="+st.TaskID+" outcome="+st.Outcome+" correlation_id="+outRec.CorrelationID+" idempotency_key="+outRec.IdempotencyKey)
	return receipt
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
	if outRec.Schema == federation.SchemaDelegationV2 || outRec.CorrelationID != "" {
		payload["correlation_id"] = outRec.CorrelationID
		payload["hop_index"] = outRec.HopIndex
		payload["root_core_id"] = outRec.RootCoreID
		payload["capability_ref"] = outRec.CapabilityRef
		payload["remote_principal"] = outRec.RemotePrincipal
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
