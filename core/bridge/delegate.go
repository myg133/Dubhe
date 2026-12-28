package bridge

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	"agentos/core/orchestration"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	idemStateInProgress = "in_progress"
	idemStateDone       = "done"
)

func (b *Bridge) corePub() ed25519.PublicKey {
	if b.gov == nil || b.gov.KeyPair() == nil {
		return nil
	}
	return b.gov.KeyPair().Public
}

func (b *Bridge) HandleCoreMessage(msg *pb.CoreMessage) {
	if msg == nil {
		return
	}
	switch m := msg.Body.(type) {
	case *pb.CoreMessage_Command:
		if m.Command != nil {
			b.handleCommand(m.Command)
		}
	case *pb.CoreMessage_DescribeSkill:
		if m.DescribeSkill != nil {
			b.handleDescribeSkill(m.DescribeSkill)
		}
	case *pb.CoreMessage_FetchSkill:
		if m.FetchSkill != nil {
			b.handleFetchSkill(m.FetchSkill)
		}
	default:
	}
}

func (b *Bridge) handleDescribeSkill(req *pb.DescribeSkill) {
	def := b.lookupSkill(req.GetSkillId(), req.GetVersion())
	var out *pb.SkillSummary
	if def == nil {
		out = &pb.SkillSummary{RequestId: req.GetRequestId(), SkillId: req.GetSkillId(), Version: req.GetVersion(), Found: false, Error: "skill not found"}
	} else {
		cp := proto.Clone(def.Summary).(*pb.SkillSummary)
		cp.RequestId = req.GetRequestId()
		cp.Found = true
		out = cp
	}
	if err := sign.SignSkillSummary(b.kp, out); err == nil {
		_ = b.gw.PublishBuiltinMessage(b.bc.TouchpointID, &pb.TouchpointMessage{ProtocolVersion: "tp.v1", Body: &pb.TouchpointMessage_SkillSummary{SkillSummary: out}})
	}
}

func (b *Bridge) handleFetchSkill(req *pb.FetchSkill) {
	def := b.lookupSkill(req.GetSkillId(), req.GetVersion())
	var out *pb.SkillDocument
	if def == nil {
		out = &pb.SkillDocument{RequestId: req.GetRequestId(), SkillId: req.GetSkillId(), Version: req.GetVersion(), Found: false, Error: "skill not found"}
	} else if req.GetExpectedDigest() != "" && req.GetExpectedDigest() != def.Doc.Digest {
		out = &pb.SkillDocument{RequestId: req.GetRequestId(), SkillId: req.GetSkillId(), Version: req.GetVersion(), Found: false, Error: "digest mismatch"}
	} else {
		cp := proto.Clone(def.Doc).(*pb.SkillDocument)
		cp.RequestId = req.GetRequestId()
		cp.Found = true
		out = cp
	}
	if err := sign.SignSkillDocument(b.kp, out); err == nil {
		_ = b.gw.PublishBuiltinMessage(b.bc.TouchpointID, &pb.TouchpointMessage{ProtocolVersion: "tp.v1", Body: &pb.TouchpointMessage_SkillDocument{SkillDocument: out}})
	}
}

func (b *Bridge) lookupSkill(id, version string) *skillDef {
	if version != "" {
		if d := b.skillsByID[id][version]; d != nil {
			return d
		}
	}
	return b.skills[id]
}

func (b *Bridge) handleCommand(cmd *pb.Command) {
	if cmd == nil {
		return
	}
	_ = b.gw.PublishBuiltinMessage(b.bc.TouchpointID, &pb.TouchpointMessage{
		ProtocolVersion: "tp.v1",
		Body: &pb.TouchpointMessage_Ack{Ack: &pb.Ack{
			AckedCommandSeq: cmd.CommandSeq, AckedCommandIds: []string{cmd.CommandId}, TimestampMs: b.nowMs(),
		}},
	})
	go func() {
		var receipt *pb.Receipt
		switch cmd.Action {
		case "tool_call", "read", "write":
			receipt = b.pepExecute(cmd)
		case "reconcile":
			receipt = b.handleReconcile(cmd)
		case "cancel":
			receipt = b.handleCancel(cmd)
		default:
			receipt = b.rejectReceipt(cmd, "command", "denied", "failed", "unsupported_action")
		}
		if receipt != nil {
			_ = b.gw.DeliverBuiltinReceipt(b.bc.TouchpointID, receipt)
		}
	}()
}

func (b *Bridge) rejectReceipt(cmd *pb.Command, kind, decision, outcome, reason string) *pb.Receipt {
	r := &pb.Receipt{
		ReceiptId: "rcpt-bridge-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, IdempotencyKey: cmd.IdempotencyKey, Decision: decision,
		Outcome: outcome, Reason: reason, PolicyVersion: "bridge.v1", Kind: kind, ToolName: cmd.ToolName,
		StartedAtMs: b.nowMs(), FinishedAtMs: b.nowMs(), TraceId: cmd.TraceId, TouchpointId: b.bc.TouchpointID,
		ArgsDigest: cmd.GetApproval().GetArgsDigest(),
	}
	_ = sign.SignReceipt(b.kp, r)
	return r
}

func (b *Bridge) validateToken(tok *pb.RequesterToken) (string, bool) {
	if tok == nil {
		return "missing requester token", false
	}
	pub := b.corePub()
	if len(pub) != ed25519.PublicKeySize {
		return "core public key not available", false
	}
	if err := sign.VerifyTokenSignature(pub, tok); err != nil {
		return "token signature invalid", false
	}
	nowMs := b.nowMs()
	if tok.Audience != b.bc.TouchpointID {
		return "token audience mismatch", false
	}
	if tok.Act != CoreActor {
		return "token act mismatch", false
	}
	if tok.Sub == "" || tok.DeptId == "" {
		return "token missing sub/dept_id", false
	}
	if tok.ExpiresAtMs <= nowMs {
		return "token expired", false
	}
	if tok.IssuedAtMs > nowMs+5*60_000 {
		return "token issued in the future", false
	}
	return "", true
}

func (b *Bridge) validateApproval(cmd *pb.Command, tool *pb.ToolContract, argsDigest string) (string, bool) {
	cred := cmd.Approval
	if cred == nil {
		return "approval_credential_missing", false
	}
	pub := b.corePub()
	if len(pub) != ed25519.PublicKeySize {
		return "core public key not available", false
	}
	if err := sign.VerifyApprovalCredential(pub, cred); err != nil {
		return "approval_signature_invalid", false
	}
	if cred.ToolName != cmd.ToolName {
		return "approval_tool_mismatch", false
	}
	if cred.ArgsDigest != argsDigest {
		return "approval_args_mismatch", false
	}
	if cred.IdempotencyKey != cmd.IdempotencyKey {
		return "approval_idempotency_mismatch", false
	}
	if cred.TaskId != cmd.TaskId || cred.RunId != cmd.RunId || cred.StepId != cmd.StepId {
		return "approval_binding_mismatch", false
	}
	if cred.ExpiresAtMs <= b.nowMs() {
		return "approval_expired", false
	}
	required := 1
	if tool.SideEffect == pb.ToolContract_IRREVERSIBLE_WRITE {
		required = 2
	}
	distinct := map[string]bool{}
	for _, approver := range cred.Approvers {
		if strings.TrimSpace(approver) != "" {
			distinct[approver] = true
		}
	}
	if len(distinct) < required {
		return "approval_insufficient_approvers", false
	}
	for approver := range distinct {
		if approver == cmd.Requester.GetSub() {
			return "self_approval_forbidden", false
		}
	}
	return "", true
}

func scopeCovers(scope []string, required []string) bool {
	has := func(p string) bool {
		for _, s := range scope {
			if s == p || s == "*" {
				return true
			}
		}
		return false
	}
	if len(required) == 0 {
		return has("*")
	}
	for _, r := range required {
		if !has(r) {
			return false
		}
	}
	return true
}

func sensitivityCovers(max, required string) bool {
	rank := func(v string) (int, bool) {
		s := strings.ToUpper(strings.TrimSpace(v))
		if !strings.HasPrefix(s, "S") {
			return 0, false
		}
		n, err := strconv.Atoi(strings.TrimPrefix(s, "S"))
		if err != nil {
			return 0, false
		}
		return n, true
	}
	mr, ok1 := rank(max)
	rr, ok2 := rank(required)
	if !ok1 || !ok2 {
		return false
	}
	return rr <= mr
}

func idemKeyOf(key string) string     { return "bridge:idem:" + key }
func delegOutKeyOf(key string) string { return "bridge:deleg_out:" + key }

func (b *Bridge) getIdemRecord(key string) (*bridgeIdemRecord, bool) {
	raw, ok := b.kvGet(idemKeyOf(key))
	if !ok || strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var rec bridgeIdemRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, false
	}
	return &rec, true
}

func (b *Bridge) saveIdemRecord(rec *bridgeIdemRecord) error {
	return b.kvPutJSON(idemKeyOf(rec.IdempotencyKey), rec)
}

func (b *Bridge) getOutRecord(key string) (*delegOutRecord, bool) {
	raw, ok := b.kvGet(delegOutKeyOf(key))
	if !ok || strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var rec delegOutRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, false
	}
	return &rec, true
}

func (b *Bridge) saveOutRecord(rec *delegOutRecord) error {
	return b.kvPutJSON(delegOutKeyOf(rec.IdempotencyKey), rec)
}

func (b *Bridge) replayReceipt(stored *pb.Receipt) *pb.Receipt {
	cp := proto.Clone(stored).(*pb.Receipt)
	cp.IdempotentReplay = true
	cp.TouchpointId = b.bc.TouchpointID
	_ = sign.SignReceipt(b.kp, cp)
	return cp
}

func (b *Bridge) sendApprovalRequest(cmd *pb.Command, tool *pb.ToolContract, argsDigest, idem string) {
	nowMs := b.nowMs()
	req := &pb.ApprovalRequest{
		ApprovalId: "apr-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, ToolName: cmd.ToolName,
		RequestSummary: "跨核任务委托需要审批：" + tool.Name + "（发起核审批后经星桥送达目标核，由目标核本地治理与审批执行）",
		Risk:           tool.SideEffect.String(), ArgsDigest: argsDigest, IdempotencyKey: idem,
		ExpiresAtMs: nowMs + 600_000, RequestedAtMs: nowMs,
	}
	_ = b.gw.PublishBuiltinMessage(b.bc.TouchpointID, &pb.TouchpointMessage{ProtocolVersion: "tp.v1", Body: &pb.TouchpointMessage_ApprovalRequest{ApprovalRequest: req}})
}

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

func (b *Bridge) handleReconcile(cmd *pb.Command) *pb.Receipt {
	r := &pb.Receipt{
		ReceiptId: "rcpt-bridge-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, PolicyVersion: "bridge.v1", Kind: "reconcile",
		ToolName: cmd.ToolName, StartedAtMs: b.nowMs(), TraceId: cmd.TraceId, TouchpointId: b.bc.TouchpointID,
	}
	signOnly := func() *pb.Receipt {
		r.FinishedAtMs = b.nowMs()
		_ = sign.SignReceipt(b.kp, r)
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
	_ = sign.SignReceipt(b.kp, r)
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
