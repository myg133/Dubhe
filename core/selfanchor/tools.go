package selfanchor

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	"agentos/core/certmonitor"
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

func (a *Anchor) runReadTool(name string, args map[string]any) (any, error) {
	switch name {
	case ToolStatus:
		return a.toolStatus(), nil
	case ToolProcesses:
		return a.toolProcesses(), nil
	case ToolDisk:
		return a.toolDisk(), nil
	case ToolLogTail:
		return a.toolLogTail(args)
	default:
		return nil, fmt.Errorf("unknown_tool: %s", name)
	}
}

func (a *Anchor) toolStatus() map[string]any {
	nowMs := a.nowFn().UnixMilli()
	processes := a.toolProcesses()
	disk := a.toolDisk()
	certs := map[string]any{"configured": false, "ok": 0, "warning": 0, "critical": 0, "certs": []any{}}
	if a.certReport != nil {
		rep := a.certReport()
		list := []map[string]any{}
		ok, warn, crit := 0, 0, 0
		for _, c := range rep.Certs {
			list = append(list, map[string]any{"name": c.Name, "role": c.Role, "status": c.Status, "days_remaining": c.DaysRemaining})
			switch c.Status {
			case "ok":
				ok++
			case "warning":
				warn++
			default:
				crit++
			}
		}
		certs = map[string]any{"configured": true, "ok": ok, "warning": warn, "critical": crit, "certs": list}
	}
	sources := map[string]any{
		"process": a.sa.Sources.Process.IsEnabled(), "port": a.sa.Sources.Port.IsEnabled(),
		"disk": a.sa.Sources.Disk.IsEnabled(), "log": a.sa.Sources.Log.IsEnabled(),
		"cert": a.certReport != nil, "store": a.sa.Sources.Store.IsEnabled(),
	}
	return map[string]any{
		"type": "self.status", "touchpoint_id": a.sa.TouchpointID, "version": "r18-self-anchor",
		"pid": a.pid, "boot_id": a.bootID, "started_at_ms": a.startedAtMs, "uptime_ms": nowMs - a.startedAtMs,
		"connected_gateway": a.connID != "", "sensitivity": "S1",
		"components": map[string]any{
			"agentd":    map[string]any{"alive": true, "pid": a.pid, "boot_id": a.bootID},
			"processes": processes, "disk": disk, "certificates": certs,
			"store": map[string]any{"driver": a.cfg.Storage.Driver, "reachable": a.storeReachable(), "path_alias": "core.db"},
		},
		"sources": sources,
	}
}

func (a *Anchor) storeReachable() bool {
	if a.st == nil {
		return false
	}
	err := a.st.View(func(tx *store.Tx) error { return nil })
	return err == nil
}

func (a *Anchor) toolProcesses() map[string]any {
	list := []map[string]any{}
	for _, spec := range a.sa.Sources.Process.Processes {
		alive, pid := a.processProbe(spec.Name)
		role := spec.Role
		if role == "" {
			role = spec.Name
		}
		st := "unavailable"
		if alive {
			st = "alive"
		}
		list = append(list, map[string]any{"name": spec.Name, "role": role, "alive": alive, "pid": pid, "state": st, "started_at_ms": 0})
	}
	return map[string]any{"type": "self.processes", "processes": list, "count": len(list)}
}

func (a *Anchor) diskStats() map[string]any {
	nowMs := a.nowFn().UnixMilli()
	a.diskMu.Lock()
	if a.diskCache != nil && nowMs-a.diskAt >= 0 && nowMs-a.diskAt < 1500 {
		cp := a.diskCache
		a.diskMu.Unlock()
		return cp
	}
	a.diskMu.Unlock()
	dataDir := a.cfg.DataDir
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		abs = dataDir
	}
	total, free, derr := a.diskFreeFn(abs)
	out := map[string]any{"path_alias": "data_dir", "total_bytes": total, "free_bytes": free, "used_bytes": uint64(0), "used_pct": 0.0, "level": "ok", "error": ""}
	if total > free {
		used := total - free
		pct := float64(used) * 100 / float64(total)
		out["used_bytes"] = used
		out["used_pct"] = float64(int(pct*10+0.5)) / 10
		if pct >= a.sa.Sources.Disk.CriticalPct {
			out["level"] = "critical"
		} else if pct >= a.sa.Sources.Disk.WarnPct {
			out["level"] = "warn"
		}
	}
	if derr != nil {
		out["error"] = derr.Error()
	}
	a.diskMu.Lock()
	a.diskAt = nowMs
	a.diskCache = out
	a.diskMu.Unlock()
	return out
}

func (a *Anchor) toolDisk() map[string]any {
	d := a.diskStats()
	dataDir := a.cfg.DataDir
	dirBytes, dirErr := dirSize(dataDir)
	logBytes := int64(0)
	for _, lf := range a.sa.Sources.Log.LogFiles {
		if info, err := os.Stat(lf.Path); err == nil && !info.IsDir() {
			logBytes += info.Size()
		}
	}
	storeBytes := int64(0)
	if a.st != nil {
		if info, err := os.Stat(a.st.Path()); err == nil && !info.IsDir() {
			storeBytes = info.Size()
		}
	}
	out := map[string]any{
		"type": "self.disk", "volume": d, "var_dir_bytes": dirBytes,
		"logs_dir_bytes": logBytes, "store_bytes": storeBytes,
		"warn_pct": a.sa.Sources.Disk.WarnPct, "critical_pct": a.sa.Sources.Disk.CriticalPct,
	}
	if dirErr != nil {
		out["var_dir_error"] = dirErr.Error()
	}
	return out
}

var secretLinePattern = regexp.MustCompile(`(?i)(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|authorization)(\s*[:=]\s*|\s+)([^\s"',;]+)`)
var bearerLinePattern = regexp.MustCompile(`(?i)\b((?:authorization\s*[:=]\s*)?bearer)\s+[a-z0-9._~+/=-]{6,}`)

func redactLogLine(line string) string {
	line = bearerLinePattern.ReplaceAllString(line, "$1 [redacted]")
	return secretLinePattern.ReplaceAllString(line, "$1$2[redacted]")
}

func (a *Anchor) toolLogTail(args map[string]any) (any, error) {
	name, _ := args["name"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("invalid_params: name is required")
	}
	var target *configLogFile
	for i := range a.sa.Sources.Log.LogFiles {
		lf := a.sa.Sources.Log.LogFiles[i]
		if lf.Name == name {
			target = &configLogFile{Name: lf.Name, Path: lf.Path}
			break
		}
	}
	if target == nil {
		return nil, errors.New("invalid_params: log name not in whitelist")
	}
	lines := 50
	if v, ok := args["lines"].(float64); ok {
		lines = int(v)
	}
	if lines < 1 {
		lines = 1
	}
	if lines > 200 {
		lines = 200
	}
	maxBytes := int64(65536)
	if v, ok := args["max_bytes"].(float64); ok {
		maxBytes = int64(v)
	}
	if maxBytes < 1 {
		maxBytes = 1
	}
	if maxBytes > 65536 {
		maxBytes = 65536
	}
	lst, err := os.Lstat(target.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{"type": "self.log_tail", "name": name, "exists": false, "lines": []string{}, "truncated": false, "size_bytes": 0}, nil
		}
		return nil, fmt.Errorf("log_read_failed: %v", err)
	}
	if lst.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("log_path_rejected: symlink")
	}
	if !lst.Mode().IsRegular() {
		return nil, errors.New("log_path_rejected: not regular file")
	}
	f, err := os.Open(target.Path)
	if err != nil {
		return nil, fmt.Errorf("log_read_failed: %v", err)
	}
	defer f.Close()
	size := lst.Size()
	start := size - maxBytes
	truncated := false
	if start < 0 {
		start = 0
	}
	if start > 0 {
		truncated = true
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, fmt.Errorf("log_read_failed: %v", err)
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return nil, fmt.Errorf("log_read_failed: %v", err)
	}
	text := string(buf)
	parts := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if start > 0 && len(parts) > 0 {
		parts = parts[1:]
	}
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	outLines := make([]string, 0, len(parts))
	for _, line := range parts {
		if len(line) > 2048 {
			line = line[:2048]
			truncated = true
		}
		outLines = append(outLines, redactLogLine(line))
	}
	if size > maxBytes || len(text) > int(maxBytes) {
		truncated = true
	}
	return map[string]any{"type": "self.log_tail", "name": name, "exists": true, "lines": outLines, "truncated": truncated, "size_bytes": size}, nil
}

type configLogFile struct {
	Name string
	Path string
}

func dirSize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			total += info.Size()
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return total, err
	}
	return total, nil
}

func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func defaultProcessProbe(name string) (bool, int) {
	bin := name
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(bin), ".exe") {
		bin += ".exe"
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("tasklist", "/FI", "IMAGENAME eq "+bin, "/FO", "CSV", "/NH")
	} else {
		cmd = exec.Command("pgrep", "-x", name)
	}
	out, err := cmd.Output()
	if err != nil {
		return false, 0
	}
	text := string(out)
	if runtime.GOOS == "windows" {
		lower := strings.ToLower(text)
		if !strings.Contains(lower, strings.ToLower(bin)) {
			return false, 0
		}
		line := strings.Split(strings.TrimSpace(text), "\n")[0]
		fields := strings.Split(line, `","`)
		if len(fields) >= 2 {
			pid, _ := strconv.Atoi(strings.Trim(strings.TrimSpace(fields[1]), `"`))
			return true, pid
		}
		return true, 0
	}
	line := strings.Split(strings.TrimSpace(text), "\n")[0]
	pid, _ := strconv.Atoi(strings.TrimSpace(line))
	return pid > 0, pid
}

func defaultDiskFree(path string) (uint64, uint64, error) {
	if runtime.GOOS == "windows" {
		vol := filepath.VolumeName(path)
		if vol == "" {
			abs, err := filepath.Abs(path)
			if err == nil {
				vol = filepath.VolumeName(abs)
			}
		}
		vol = strings.TrimSuffix(vol, ":")
		if vol == "" {
			return 0, 0, errors.New("cannot resolve volume for path")
		}
		cmd := exec.Command("powershell", "-NoProfile", "-Command", fmt.Sprintf("$p=Get-PSDrive -Name '%s'; Write-Output (($p.Used+$p.Free).ToString()+' '+$p.Free.ToString())", strings.ReplaceAll(vol, "'", "")))
		out, err := cmd.Output()
		if err != nil {
			return 0, 0, err
		}
		fields := strings.Fields(strings.TrimSpace(string(out)))
		if len(fields) < 2 {
			return 0, 0, errors.New("disk stats unavailable")
		}
		total, _ := strconv.ParseUint(fields[0], 10, 64)
		free, _ := strconv.ParseUint(fields[1], 10, 64)
		return total, free, nil
	}
	out, err := exec.Command("df", "-k", path).Output()
	if err != nil {
		return 0, 0, err
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 {
		return 0, 0, errors.New("disk stats unavailable")
	}
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 4 {
		return 0, 0, errors.New("disk stats unavailable")
	}
	totalK, _ := strconv.ParseUint(fields[1], 10, 64)
	freeK, _ := strconv.ParseUint(fields[3], 10, 64)
	return totalK * 1024, freeK * 1024, nil
}

func defaultProbe(network, address string, timeout time.Duration) error {
	if network == "tcp-tls" {
		d := &net.Dialer{Timeout: timeout}
		conn, err := tls.DialWithDialer(d, "tcp", address, &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true})
		if err != nil {
			return err
		}
		_ = conn.Close()
		return nil
	}
	conn, err := net.DialTimeout("tcp", address, timeout)
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}

type ProcessRestartPrimitive struct {
	ConfigPath string
}

func (p *ProcessRestartPrimitive) Available() (bool, string) {
	exe, err := os.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return false, "executable path unavailable"
	}
	base := strings.ToLower(filepath.Base(exe))
	if !strings.Contains(base, "agentd") {
		return false, "not running as managed agentd binary"
	}
	return true, ""
}

func (p *ProcessRestartPrimitive) Trigger(ctx context.Context, req RestartRequest) error {
	if req.Target != RestartTarget {
		return errors.New("unsupported restart target")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{"-restart-relay-parent", strconv.Itoa(os.Getpid())}
	args = append(args, os.Args[1:]...)
	cmd := exec.Command(exe, args...)
	if cwd, cerr := os.Getwd(); cerr == nil {
		cmd.Dir = cwd
	}
	cmd.Env = os.Environ()
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = nil
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func processAlivePID(pid int) bool {
	if pid <= 0 {
		return false
	}
	if runtime.GOOS == "windows" {
		out, err := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/FO", "CSV", "/NH").Output()
		if err != nil {
			return false
		}
		return strings.Contains(string(out), strconv.Itoa(pid))
	}
	_, err := os.Stat(fmt.Sprintf("/proc/%d", pid))
	return err == nil
}

func pidProbeForRelay(pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !processAlivePID(pid) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return !processAlivePID(pid)
}

func sortStrings(list []string) []string {
	out := append([]string(nil), list...)
	sort.Strings(out)
	return out
}

func certPriority(state string) string {
	switch state {
	case "critical", "expired", "unreadable":
		return "CRITICAL"
	default:
		return "HIGH"
	}
}

func certReportSummary(rep certmonitor.Report) map[string]any {
	out := map[string]any{"checked_at_ms": rep.CheckedAtMs, "warn_days": rep.WarnDays, "certs": len(rep.Certs)}
	return out
}

func newTraceID() string { return obs.NewTraceID() }
