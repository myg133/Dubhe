package selfanchor

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	"agentos/core/store"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	StateInProgress    = "in_progress"
	StateRestartIssued = "restart_issued"
	StateExecuted      = "executed"
	StateFailed        = "failed"
)

type SelfIdemRecord struct {
	IdempotencyKey string          `json:"idempotency_key"`
	ArgsDigest     string          `json:"args_digest"`
	CommandID      string          `json:"command_id"`
	TaskID         string          `json:"task_id"`
	RunID          string          `json:"run_id"`
	StepID         string          `json:"step_id"`
	ToolName       string          `json:"tool_name"`
	Target         string          `json:"target,omitempty"`
	State          string          `json:"state"`
	BootIDBefore   string          `json:"boot_id_before"`
	BootIDAfter    string          `json:"boot_id_after,omitempty"`
	RequestedAtMs  int64           `json:"requested_at_ms"`
	FinishedAtMs   int64           `json:"finished_at_ms,omitempty"`
	ResultJSON     string          `json:"result_json,omitempty"`
	ReceiptID      string          `json:"receipt_id,omitempty"`
	ReceiptJSON    json.RawMessage `json:"receipt_json,omitempty"`
	Reason         string          `json:"reason,omitempty"`
	TraceID        string          `json:"trace_id,omitempty"`
	Outcome        string          `json:"outcome,omitempty"`
}

func idemKey(key string) string { return "self_anchor:idem:" + key }

func (a *Anchor) getRecord(key string) (*SelfIdemRecord, bool) {
	raw, ok := a.kvGet(idemKey(key))
	if !ok || strings.TrimSpace(raw) == "" {
		return nil, false
	}
	var rec SelfIdemRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, false
	}
	return &rec, true
}

func (a *Anchor) saveRecord(rec *SelfIdemRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return a.kvPut(idemKey(rec.IdempotencyKey), string(raw))
}

func (a *Anchor) recordReceipt(cmd *pb.Command, kind, decision, outcome, reason string) *pb.Receipt {
	r := &pb.Receipt{
		ReceiptId: "rcpt-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, IdempotencyKey: cmd.IdempotencyKey, Decision: decision,
		Outcome: outcome, Reason: reason, PolicyVersion: "pep.self.v1", Kind: kind, ToolName: cmd.ToolName,
		StartedAtMs: a.nowFn().UnixMilli(), TraceId: cmd.TraceId, TouchpointId: a.sa.TouchpointID,
	}
	r.FinishedAtMs = a.nowFn().UnixMilli()
	_ = sign.SignReceipt(a.kp, r)
	return r
}

func (a *Anchor) replayReceipt(stored *pb.Receipt) *pb.Receipt {
	cp := proto.Clone(stored).(*pb.Receipt)
	cp.IdempotentReplay = true
	cp.TouchpointId = a.sa.TouchpointID
	_ = sign.SignReceipt(a.kp, cp)
	return cp
}

func (a *Anchor) recoverPending() error {
	recs := []*SelfIdemRecord{}
	err := a.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).ForEach(func(k, v []byte) error {
			if !strings.HasPrefix(string(k), "self_anchor:idem:") {
				return nil
			}
			var rec SelfIdemRecord
			if err := json.Unmarshal(v, &rec); err != nil {
				return nil
			}
			recs = append(recs, &rec)
			return nil
		})
	})
	if err != nil {
		return err
	}
	nowMs := a.nowFn().UnixMilli()
	for _, rec := range recs {
		if rec.State != StateInProgress && rec.State != StateRestartIssued {
			continue
		}
		if rec.BootIDBefore == "" || rec.BootIDBefore == a.bootID {
			continue
		}
		rec.State = StateExecuted
		rec.BootIDAfter = a.bootID
		rec.FinishedAtMs = nowMs
		rec.Outcome = "succeeded"
		rec.Reason = "recovered_after_restart"
		rec.ResultJSON = fmt.Sprintf(`{"restarted":true,"target":"%s","boot_id_before":"%s","boot_id_after":"%s"}`, rec.Target, rec.BootIDBefore, a.bootID)
		r := &pb.Receipt{
			ReceiptId: "rcpt-" + uuid.NewString()[:12], CommandId: rec.CommandID, TaskId: rec.TaskID,
			RunId: rec.RunID, StepId: rec.StepID, IdempotencyKey: rec.IdempotencyKey,
			Decision: "allowed", Outcome: "succeeded", PolicyVersion: "pep.self.v1",
			ArgsDigest: rec.ArgsDigest, SideEffect: true,
			SideEffectDesc: "REVERSIBLE_WRITE:" + rec.ToolName, StartedAtMs: rec.RequestedAtMs,
			FinishedAtMs: nowMs, TraceId: rec.TraceID, Reason: "recovered_after_restart",
			TouchpointId: a.sa.TouchpointID, Kind: "command", ToolName: rec.ToolName,
			ResultJson: rec.ResultJSON,
		}
		if d, derr := sign.DigestJSON([]byte(rec.ResultJSON)); derr == nil {
			r.ResultDigest = d
		}
		_ = sign.SignReceipt(a.kp, r)
		raw, merr := store.MarshalProto(r)
		if merr == nil {
			rec.ReceiptJSON = raw
		}
		rec.ReceiptID = r.ReceiptId
		if err := a.saveRecord(rec); err != nil {
			return err
		}
		a.audit("self_anchor_restart_recovered", fmt.Sprintf("idempotency_key=%s target=%s boot_id_before=%s boot_id_after=%s receipt_id=%s", rec.IdempotencyKey, rec.Target, rec.BootIDBefore, a.bootID, rec.ReceiptID))
	}
	return nil
}

func (a *Anchor) validateToken(tok *pb.RequesterToken) (string, bool) {
	if tok == nil {
		return "missing requester token", false
	}
	if len(a.corePub) != ed25519.PublicKeySize {
		return "core public key not available", false
	}
	if err := sign.VerifyTokenSignature(a.corePub, tok); err != nil {
		return "token signature invalid", false
	}
	nowMs := a.nowFn().UnixMilli()
	if tok.Audience != a.sa.TouchpointID {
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
	if tok.IssuedAtMs > nowMs+5*60*1000 {
		return "token issued in the future", false
	}
	return "", true
}

func (a *Anchor) validateApproval(cmd *pb.Command, tool *pb.ToolContract, argsDigest string) (string, bool) {
	cred := cmd.Approval
	if cred == nil {
		return "approval_credential_missing", false
	}
	if err := sign.VerifyApprovalCredential(a.corePub, cred); err != nil {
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
	nowMs := a.nowFn().UnixMilli()
	if cred.ExpiresAtMs <= nowMs {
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

func scopeCovered(scope []string, required []string) bool {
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

func (a *Anchor) sendApprovalRequest(cmd *pb.Command, tool *pb.ToolContract, argsDigest, idem string) {
	nowMs := a.nowFn().UnixMilli()
	ttl := int64(600_000)
	req := &pb.ApprovalRequest{
		ApprovalId: "apr-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, ToolName: cmd.ToolName,
		RequestSummary: "pep approval required for " + tool.Name + ": 受控自重启将短暂中断星核运行时，在途任务由 Temporal 恢复，未闭环步骤按 MS-02 对账",
		Risk:           tool.SideEffect.String(), ArgsDigest: argsDigest, IdempotencyKey: idem,
		ExpiresAtMs: nowMs + ttl, RequestedAtMs: nowMs,
	}
	_ = a.gw.PublishBuiltinMessage(a.sa.TouchpointID, &pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_ApprovalRequest{ApprovalRequest: req}})
}

func (a *Anchor) pepExecute(cmd *pb.Command) *pb.Receipt {
	r := &pb.Receipt{
		ReceiptId: "rcpt-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, IdempotencyKey: cmd.IdempotencyKey,
		PolicyVersion: "pep.self.v1", StartedAtMs: a.nowFn().UnixMilli(), TraceId: cmd.TraceId,
		TouchpointId: a.sa.TouchpointID, Kind: "command", ToolName: cmd.ToolName,
	}
	deny := func(decision, reason string) *pb.Receipt {
		r.Decision = decision
		r.Outcome = "failed"
		r.Reason = reason
		r.FinishedAtMs = a.nowFn().UnixMilli()
		_ = sign.SignReceipt(a.kp, r)
		return r
	}
	if why, ok := a.validateToken(cmd.Requester); !ok {
		return deny("denied", why)
	}
	tool := a.tools[cmd.ToolName]
	if tool == nil {
		return deny("denied", "unknown_tool")
	}
	if cmd.Action == "read" && tool.SideEffect != pb.ToolContract_READ_ONLY {
		return deny("denied", "action_mismatch: read action for write tool")
	}
	if !scopeCovered(cmd.Requester.Scope, tool.Permissions) {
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
	isWrite := tool.SideEffect != pb.ToolContract_READ_ONLY
	if isWrite && cmd.IdempotencyKey == "" {
		return deny("denied", "missing_idempotency_key")
	}
	if cmd.IdempotencyKey != "" {
		a.idemMu.Lock()
		owner, busy := a.inflight[cmd.IdempotencyKey]
		a.idemMu.Unlock()
		if busy && owner != cmd.CommandId {
			r.Decision = "allowed"
			r.Outcome = "unknown"
			r.Reason = "in_progress"
			r.FinishedAtMs = a.nowFn().UnixMilli()
			_ = sign.SignReceipt(a.kp, r)
			return r
		}
		if rec, found := a.getRecord(cmd.IdempotencyKey); found {
			if rec.ArgsDigest != argsDigest {
				return deny("denied", "idempotency_key_conflict")
			}
			if rec.State == StateInProgress || rec.State == StateRestartIssued {
				r.Decision = "allowed"
				r.Outcome = "unknown"
				r.Reason = "in_progress"
				r.FinishedAtMs = a.nowFn().UnixMilli()
				_ = sign.SignReceipt(a.kp, r)
				return r
			}
			if len(rec.ReceiptJSON) > 0 {
				var stored pb.Receipt
				if uerr := store.UnmarshalProto(rec.ReceiptJSON, &stored); uerr == nil {
					return a.replayReceipt(&stored)
				}
			}
		}
	}
	if isWrite {
		if cmd.Approval == nil {
			a.sendApprovalRequest(cmd, tool, argsDigest, cmd.IdempotencyKey)
			return deny("needs_approval", "approval_required")
		}
		if why, ok := a.validateApproval(cmd, tool, argsDigest); !ok {
			return deny("denied", why)
		}
	}
	if cmd.DeadlineMs > 0 && a.nowFn().UnixMilli() > cmd.DeadlineMs {
		return deny("denied", "deadline_exceeded")
	}
	var args map[string]any
	if err := json.Unmarshal(params, &args); err != nil {
		return deny("denied", "invalid_params: "+err.Error())
	}
	if args == nil {
		args = map[string]any{}
	}
	r.Decision = "allowed"
	if cmd.IdempotencyKey != "" {
		a.idemMu.Lock()
		a.inflight[cmd.IdempotencyKey] = cmd.CommandId
		a.idemMu.Unlock()
		defer func() {
			a.idemMu.Lock()
			if a.inflight[cmd.IdempotencyKey] == cmd.CommandId {
				delete(a.inflight, cmd.IdempotencyKey)
			}
			a.idemMu.Unlock()
		}()
	}
	if cmd.ToolName == ToolRestart {
		return a.executeRestart(cmd, args, argsDigest)
	}
	result, callErr := a.runReadTool(cmd.ToolName, args)
	if callErr != nil {
		r.Outcome = "failed"
		r.Reason = callErr.Error()
		raw, _ := json.Marshal(map[string]any{"error": callErr.Error()})
		r.ResultJson = truncateStr(string(raw), 2048)
		r.ResultDigest = sign.DigestBytes(raw)
	} else {
		r.Outcome = "succeeded"
		r.SideEffectDesc = "read_only"
		raw, _ := json.Marshal(result)
		if d, derr := sign.DigestJSON(raw); derr == nil {
			r.ResultDigest = d
		} else {
			r.ResultDigest = sign.DigestBytes(raw)
		}
		r.ResultJson = truncateStr(string(raw), 4096)
	}
	r.FinishedAtMs = a.nowFn().UnixMilli()
	_ = sign.SignReceipt(a.kp, r)
	if cmd.IdempotencyKey != "" {
		if raw, merr := store.MarshalProto(r); merr == nil {
			state := StateExecuted
			if r.Outcome != "succeeded" {
				state = StateFailed
			}
			_ = a.saveRecord(&SelfIdemRecord{
				IdempotencyKey: cmd.IdempotencyKey, ArgsDigest: argsDigest, CommandID: cmd.CommandId,
				TaskID: cmd.TaskId, RunID: cmd.RunId, StepID: cmd.StepId, ToolName: cmd.ToolName,
				State: state, BootIDBefore: a.bootID, RequestedAtMs: r.StartedAtMs, FinishedAtMs: r.FinishedAtMs,
				ReceiptID: r.ReceiptId, ReceiptJSON: raw, Reason: r.Reason, TraceID: cmd.TraceId, Outcome: r.Outcome,
			})
		}
	}
	return r
}

func (a *Anchor) executeRestart(cmd *pb.Command, args map[string]any, argsDigest string) *pb.Receipt {
	nowMs := a.nowFn().UnixMilli()
	target, _ := args["target"].(string)
	target = strings.TrimSpace(target)
	reason, _ := args["reason"].(string)
	if len([]rune(reason)) > 200 {
		return a.failWriteRecord(cmd, argsDigest, target, "invalid_params: reason exceeds 200 characters", nowMs)
	}
	if target != RestartTarget {
		return a.failWriteRecord(cmd, argsDigest, target, "invalid_params: target not in platform whitelist", nowMs)
	}
	recent := a.restartRateCount(nowMs)
	if len(recent) >= 3 {
		a.audit("self_anchor_restart_rate_limited", fmt.Sprintf("idempotency_key=%s count=%d limit=3", cmd.IdempotencyKey, len(recent)))
		return a.failWriteRecord(cmd, argsDigest, target, "restart_rate_limited", nowMs)
	}
	if ok, why := a.restart.Available(); !ok {
		return a.failWriteRecord(cmd, argsDigest, target, "restart_unavailable: "+why, nowMs)
	}
	rec := &SelfIdemRecord{
		IdempotencyKey: cmd.IdempotencyKey, ArgsDigest: argsDigest, CommandID: cmd.CommandId,
		TaskID: cmd.TaskId, RunID: cmd.RunId, StepID: cmd.StepId, ToolName: ToolRestart, Target: target,
		State: StateInProgress, BootIDBefore: a.bootID, RequestedAtMs: nowMs, TraceID: cmd.TraceId, Reason: reason,
	}
	if err := a.saveRecord(rec); err != nil {
		r := a.recordReceipt(cmd, "command", "allowed", "failed", "idempotency_persist_failed: "+err.Error())
		r.ArgsDigest = argsDigest
		r.SideEffect = false
		_ = sign.SignReceipt(a.kp, r)
		return r
	}
	a.audit("self_anchor_restart_in_progress", fmt.Sprintf("idempotency_key=%s target=%s boot_id_before=%s", cmd.IdempotencyKey, target, a.bootID))
	if err := a.restart.Trigger(a.ctx, RestartRequest{Target: target, BootIDBefore: a.bootID, RequestedAtMs: nowMs}); err != nil {
		rec.State = StateFailed
		rec.FinishedAtMs = a.nowFn().UnixMilli()
		rec.Outcome = "failed"
		rec.Reason = "restart_trigger_failed: " + err.Error()
		r := a.recordReceipt(cmd, "command", "allowed", "failed", rec.Reason)
		r.ArgsDigest = argsDigest
		raw, _ := json.Marshal(map[string]any{"restarted": false, "error": rec.Reason})
		r.ResultJson = string(raw)
		r.ResultDigest = sign.DigestBytes(raw)
		_ = sign.SignReceipt(a.kp, r)
		rec.ReceiptID = r.ReceiptId
		if mraw, merr := store.MarshalProto(r); merr == nil {
			rec.ReceiptJSON = mraw
		}
		_ = a.saveRecord(rec)
		a.audit("self_anchor_restart_failed", fmt.Sprintf("idempotency_key=%s target=%s reason=%s", cmd.IdempotencyKey, target, rec.Reason))
		return r
	}
	rec.State = StateRestartIssued
	_ = a.saveRecord(rec)
	a.addRestartTime(nowMs)
	a.audit("self_anchor_restart_issued", fmt.Sprintf("idempotency_key=%s target=%s boot_id_before=%s reason=%s", cmd.IdempotencyKey, target, a.bootID, truncateStr(reason, 120)))
	if a.shutdownFn != nil {
		go func() {
			time.Sleep(150 * time.Millisecond)
			a.shutdownFn()
		}()
	}
	return nil
}

func (a *Anchor) failWriteRecord(cmd *pb.Command, argsDigest, target, reason string, nowMs int64) *pb.Receipt {
	r := a.recordReceipt(cmd, "command", "denied", "failed", reason)
	r.ArgsDigest = argsDigest
	r.SideEffect = false
	raw, _ := json.Marshal(map[string]any{"restarted": false, "error": reason})
	r.ResultJson = string(raw)
	r.ResultDigest = sign.DigestBytes(raw)
	_ = sign.SignReceipt(a.kp, r)
	if cmd.IdempotencyKey != "" {
		if mraw, merr := store.MarshalProto(r); merr == nil {
			_ = a.saveRecord(&SelfIdemRecord{
				IdempotencyKey: cmd.IdempotencyKey, ArgsDigest: argsDigest, CommandID: cmd.CommandId,
				TaskID: cmd.TaskId, RunID: cmd.RunId, StepID: cmd.StepId, ToolName: cmd.ToolName, Target: target,
				State: StateFailed, BootIDBefore: a.bootID, RequestedAtMs: nowMs, FinishedAtMs: r.FinishedAtMs,
				ReceiptID: r.ReceiptId, ReceiptJSON: mraw, Reason: reason, TraceID: cmd.TraceId, Outcome: "failed",
			})
		}
	}
	return r
}

func (a *Anchor) handleReconcile(cmd *pb.Command) *pb.Receipt {
	r := &pb.Receipt{
		ReceiptId: "rcpt-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, PolicyVersion: "pep.self.v1", Kind: "reconcile",
		ToolName: cmd.ToolName, StartedAtMs: a.nowFn().UnixMilli(), TraceId: cmd.TraceId,
		TouchpointId: a.sa.TouchpointID,
	}
	signOnly := func() *pb.Receipt {
		r.FinishedAtMs = a.nowFn().UnixMilli()
		_ = sign.SignReceipt(a.kp, r)
		return r
	}
	if why, ok := a.validateToken(cmd.Requester); !ok {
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
	a.idemMu.Lock()
	_, inFlight := a.inflight[p.IdempotencyKey]
	a.idemMu.Unlock()
	if inFlight {
		r.Outcome = "unknown"
		r.ReconcileStatus = "in_progress"
		r.Reason = "in_progress"
		return signOnly()
	}
	rec, found := a.getRecord(p.IdempotencyKey)
	if !found {
		r.Outcome = "failed"
		r.ReconcileStatus = "not_executed"
		r.Reason = "not_executed"
		return signOnly()
	}
	if rec.State == StateInProgress || rec.State == StateRestartIssued {
		r.Outcome = "unknown"
		r.ReconcileStatus = "in_progress"
		r.Reason = "in_progress"
		return signOnly()
	}
	var orig pb.Receipt
	if len(rec.ReceiptJSON) == 0 || store.UnmarshalProto(rec.ReceiptJSON, &orig) != nil {
		r.Outcome = "failed"
		r.ReconcileStatus = "unknown"
		r.Reason = "stored receipt unreadable"
		return signOnly()
	}
	r.Outcome = orig.Outcome
	r.ReconcileStatus = "executed"
	r.ArgsDigest = rec.ArgsDigest
	r.ResultDigest = orig.ResultDigest
	r.SideEffect = orig.SideEffect
	r.SideEffectDesc = "idempotency_record_found"
	r.Reason = "idempotency_record_found"
	r.ResultJson = truncateStr(string(rec.ReceiptJSON), 2048)
	return signOnly()
}

func (a *Anchor) handleCancel(cmd *pb.Command) *pb.Receipt {
	r := &pb.Receipt{
		ReceiptId: "rcpt-" + uuid.NewString()[:12], CommandId: cmd.CommandId, TaskId: cmd.TaskId,
		RunId: cmd.RunId, StepId: cmd.StepId, IdempotencyKey: cmd.IdempotencyKey, Kind: "cancel",
		ToolName: cmd.ToolName, StartedAtMs: a.nowFn().UnixMilli(), TraceId: cmd.TraceId,
		TouchpointId: a.sa.TouchpointID,
	}
	if why, ok := a.validateToken(cmd.Requester); !ok {
		r.Decision = "denied"
		r.Outcome = "failed"
		r.Reason = why
	} else {
		r.Decision = "allowed"
		r.Outcome = "succeeded"
		r.Reason = "cancel_acknowledged"
		r.ResultJson = `{"cancel_acknowledged":true}`
	}
	r.FinishedAtMs = a.nowFn().UnixMilli()
	_ = sign.SignReceipt(a.kp, r)
	return r
}

func newTraceID() string { return obs.NewTraceID() }
