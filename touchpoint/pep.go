package touchpoint

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	"agentos/shared/anchorloop"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func pepRejectCategory(reason string) string {
	switch {
	case reason == "permission_denied":
		return "permission_denied"
	case reason == "sensitivity_exceeded":
		return "sensitivity_exceeded"
	case reason == "unknown_tool":
		return "unknown_tool"
	case reason == "missing_idempotency_key":
		return "missing_idempotency_key"
	case reason == "idempotency_key_conflict":
		return "idempotency_conflict"
	case reason == "deadline_exceeded":
		return "deadline_exceeded"
	case strings.HasPrefix(reason, "action_mismatch"):
		return "action_mismatch"
	case strings.HasPrefix(reason, "invalid_params"):
		return "invalid_params"
	case strings.HasPrefix(reason, "approval_"), strings.HasPrefix(reason, "approval "):
		return "approval_invalid"
	case strings.Contains(reason, "token"), strings.Contains(reason, "core public key"):
		return "auth"
	}
	return "other"
}

func scopeSatisfied(scope []string, required []string) bool {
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

func sensitivityOK(max, required string) bool {
	rank := func(v string) (int, bool) {
		s := strings.ToUpper(strings.TrimSpace(v))
		if !strings.HasPrefix(s, "S") {
			return 0, false
		}
		n := 0
		for _, c := range s[1:] {
			if c < '0' || c > '9' {
				return 0, false
			}
			n = n*10 + int(c-'0')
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

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func (t *Touchpoint) baseReceipt(cmd *pb.Command, kind string) *pb.Receipt {
	return &pb.Receipt{
		ReceiptId:      "rcpt-" + uuid.NewString()[:12],
		CommandId:      cmd.CommandId,
		TaskId:         cmd.TaskId,
		RunId:          cmd.RunId,
		StepId:         cmd.StepId,
		IdempotencyKey: cmd.IdempotencyKey,
		PolicyVersion:  t.cfg.PEPPolicyVersion,
		StartedAtMs:    t.now().UnixMilli(),
		TraceId:        cmd.TraceId,
		TouchpointId:   t.cfg.TouchpointID,
		Kind:           kind,
		ToolName:       cmd.ToolName,
	}
}

func (t *Touchpoint) signOnly(r *pb.Receipt) *pb.Receipt {
	r.FinishedAtMs = t.now().UnixMilli()
	_ = sign.SignReceipt(t.kp, r)
	return r
}

func (t *Touchpoint) validateToken(tok *pb.RequesterToken) (string, bool) {
	if tok == nil {
		return "missing requester token", false
	}
	pub := t.corePublicKey()
	if pub == nil {
		return "core public key not available (no handshake)", false
	}
	if err := sign.VerifyTokenSignature(pub, tok); err != nil {
		return "token signature invalid", false
	}
	nowMs := t.now().UnixMilli()
	if tok.Audience != t.cfg.TouchpointID {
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

func (t *Touchpoint) validateApproval(cmd *pb.Command, tool *pb.ToolContract, argsDigest string) (string, bool) {
	cred := cmd.Approval
	pub := t.corePublicKey()
	if pub == nil {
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
	nowMs := t.now().UnixMilli()
	if cred.ExpiresAtMs <= nowMs {
		return "approval_expired", false
	}
	required := 1
	if tool.SideEffect == pb.ToolContract_IRREVERSIBLE_WRITE {
		required = 2
	}
	distinct := map[string]bool{}
	for _, a := range cred.Approvers {
		if strings.TrimSpace(a) != "" {
			distinct[a] = true
		}
	}
	if len(distinct) < required {
		return "approval_insufficient_approvers", false
	}
	return "", true
}

func (t *Touchpoint) handleCommand(ctx context.Context, cmd *pb.Command) *pb.Receipt {
	if cmd == nil {
		return nil
	}
	switch cmd.Action {
	case "tool_call", "read", "write":
		return t.pepExecute(ctx, cmd)
	case "replay":
		return t.handleReplay(cmd)
	case "reconcile":
		return t.handleReconcile(cmd)
	case "cancel":
		return t.handleCancel(cmd)
	default:
		t.counters.DeniedCommands.Add(1)
		t.counters.UnsupportedActions.Add(1)
		return t.rejectReceipt(cmd, "command", "denied", "failed", "unsupported_action")
	}
}

func (t *Touchpoint) handleApprovalDecision(dec *pb.ApprovalDecision) {
	if dec == nil || dec.ApprovalId == "" {
		return
	}
	t.inflightMu.Lock()
	if dec.Approval != nil {
		t.pepDecisions[dec.ApprovalId] = dec.Approval
	}
	t.inflightMu.Unlock()
	t.counters.ApprovalDecisionsRecv.Add(1)
}

func (t *Touchpoint) handleCancel(cmd *pb.Command) *pb.Receipt {
	t.counters.CancelsReceived.Add(1)
	r := t.baseReceipt(cmd, "cancel")
	if why, ok := t.validateToken(cmd.Requester); !ok {
		t.counters.DeniedCommands.Add(1)
		r.Decision = "denied"
		r.Outcome = "failed"
		r.Reason = why
		return t.signOnly(r)
	}
	var p struct {
		TargetCommandID string `json:"target_command_id"`
		TargetIdemKey   string `json:"target_idempotency_key"`
		Reason          string `json:"reason"`
	}
	_ = json.Unmarshal(cmd.Params, &p)
	r.Decision = "allowed"
	r.Outcome = "succeeded"
	targetCmd := p.TargetCommandID
	targetIdem := p.TargetIdemKey
	if targetIdem == "" {
		targetIdem = cmd.IdempotencyKey
	}
	if targetCmd != "" || targetIdem != "" {
		t.inflightMu.Lock()
		var cancel context.CancelFunc
		if targetCmd != "" {
			cancel = t.inflightCmds[targetCmd]
		}
		if cancel == nil && targetIdem != "" {
			cancel = t.inflightIdem[targetIdem]
		}
		t.inflightMu.Unlock()
		if cancel != nil {
			cancel()
			r.Reason = "cancel_inflight"
			r.ResultJson = `{"cancelled":true,"target_command_id":"` + targetCmd + `"}`
			return t.signOnly(r)
		}
	}
	if targetIdem != "" {
		if rec, found, err := t.store.GetIdem(targetIdem); err == nil && found {
			r.SideEffect = rec.Outcome == "succeeded"
			r.SideEffectDesc = "already_executed"
			r.Reason = "already_executed"
			r.ResultJson = `{"already_executed":true}`
			return t.signOnly(r)
		}
	}
	r.Reason = "cancel_acknowledged"
	r.ResultJson = `{"cancel_acknowledged":true}`
	return t.signOnly(r)
}

func (t *Touchpoint) sendApprovalRequest(cmd *pb.Command, tool *pb.ToolContract, argsDigest, idem string) {
	nowMs := t.now().UnixMilli()
	ttl := t.cfg.ApprovalTTLMs
	if ttl <= 0 {
		ttl = 600_000
	}
	req := &pb.ApprovalRequest{
		ApprovalId:     "apr-" + uuid.NewString()[:12],
		CommandId:      cmd.CommandId,
		TaskId:         cmd.TaskId,
		RunId:          cmd.RunId,
		StepId:         cmd.StepId,
		ToolName:       cmd.ToolName,
		RequestSummary: "pep approval required for " + tool.Name,
		Risk:           tool.SideEffect.String(),
		ArgsDigest:     argsDigest,
		IdempotencyKey: idem,
		ExpiresAtMs:    nowMs + ttl,
		RequestedAtMs:  nowMs,
	}
	t.counters.ApprovalRequestsSent.Add(1)
	_ = t.sendMsg(&pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_ApprovalRequest{ApprovalRequest: req}})
}

func (t *Touchpoint) rejectReceipt(cmd *pb.Command, kind, decision, outcome, reason string) *pb.Receipt {
	r := t.baseReceipt(cmd, kind)
	r.Decision = decision
	r.Outcome = outcome
	r.Reason = reason
	return t.signOnly(r)
}

func (t *Touchpoint) replayIdempotent(cmd *pb.Command, argsDigest string, r *pb.Receipt) (*pb.Receipt, bool) {
	if cmd.IdempotencyKey != "" {
		t.inflightMu.Lock()
		owner, busy := t.inflightIdemCmd[cmd.IdempotencyKey]
		t.inflightMu.Unlock()
		if busy && owner != cmd.CommandId {
			r.Decision = "allowed"
			r.Outcome = "unknown"
			r.Reason = "in_progress"
			return t.signOnly(r), true
		}
	}
	if cmd.IdempotencyKey == "" {
		return nil, false
	}
	rec, found, err := t.store.GetIdem(cmd.IdempotencyKey)
	if err != nil || !found {
		return nil, false
	}
	if rec.ArgsDigest != argsDigest {
		r.Decision = "denied"
		r.Outcome = "failed"
		r.Reason = "idempotency_key_conflict"
		t.counters.DeniedCommands.Add(1)
		return t.signOnly(r), true
	}
	if rec.Outcome == "in_progress" {
		t.counters.IdempotencyHits.Add(1)
		r.Decision = "allowed"
		r.Outcome = "unknown"
		r.Reason = "in_progress"
		return t.signOnly(r), true
	}
	stored, err := rec.ReceiptPB()
	if err != nil {
		return nil, false
	}
	t.counters.IdempotencyHits.Add(1)
	obs.Default().Counter("agentos.touchpoint.idempotency_hits", map[string]string{"touchpoint_id": t.cfg.TouchpointID}, 1)
	return stored, true
}

func (t *Touchpoint) pepExecute(ctx context.Context, cmd *pb.Command) *pb.Receipt {
	r := t.baseReceipt(cmd, "command")
	deny := func(decision, reason string) *pb.Receipt {
		t.counters.DeniedCommands.Add(1)
		r.Decision = decision
		r.Outcome = "failed"
		r.Reason = reason
		return t.signOnly(r)
	}

	if why, ok := t.validateToken(cmd.Requester); !ok {
		return deny("denied", why)
	}

	tool := t.toolContracts()[cmd.ToolName]
	if tool == nil {
		return deny("denied", t.missingToolReason(cmd.ToolName))
	}
	if t.isInternalTool(cmd.ToolName) && !t.skillBindsPrimitive(cmd.SkillRef, cmd.ToolName) {
		return deny("denied", anchorloop.ReasonToolNotExposed)
	}
	if why := t.checkLoopSD3(tool, cmd.BoundedGrant); why != "" {
		return deny("denied", why)
	}
	if cmd.Action == "read" && tool.SideEffect != pb.ToolContract_READ_ONLY {
		return deny("denied", "action_mismatch: read action for write tool")
	}

	if !scopeSatisfied(cmd.Requester.Scope, tool.Permissions) {
		return deny("denied", "permission_denied")
	}
	if !sensitivityOK(cmd.Requester.MaxSensitivity, tool.Sensitivity) {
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
	if replay, done := t.replayIdempotent(cmd, argsDigest, r); done {
		return replay
	}
	if t.desktopGate != nil && t.desktopGate.Handles(cmd.ToolName) {
		if why, ok := t.desktopGate.Check(cmd, tool, argsDigest); !ok {
			return deny("denied", why)
		}
	}

	if isWrite {
		if cmd.Approval == nil {
			t.sendApprovalRequest(cmd, tool, argsDigest, cmd.IdempotencyKey)
			return deny("needs_approval", "approval_required")
		}
		if why, ok := t.validateApproval(cmd, tool, argsDigest); !ok {
			return deny("denied", why)
		}
	}

	nowMs := t.now().UnixMilli()
	if cmd.DeadlineMs > 0 && nowMs > cmd.DeadlineMs {
		return deny("denied", "deadline_exceeded")
	}

	var args map[string]any
	if err := json.Unmarshal(params, &args); err != nil {
		return deny("denied", "invalid_params: "+err.Error())
	}
	if args == nil {
		args = map[string]any{}
	}
	if why := t.beginWriteIntent(cmd, isWrite, argsDigest); why != "" {
		return deny("denied", why)
	}
	r.Decision = "allowed"
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(t.toolTimeoutMs(cmd.ToolName))*time.Millisecond)
	defer cancel()
	if toolIsBoundedLoop(tool) {
		applyLoopResult(r, t.executeBoundedLoop(ctx, cmd, tool, args, argsDigest), t)
	} else if sp, ok := t.scriptBinding(cmd.ToolName); ok {
		t.counters.ScriptExecutions.Add(1)
		input, merr := json.Marshal(args)
		if merr != nil {
			r.Outcome = "failed"
			r.Reason = "sandbox_input_error: " + truncate(merr.Error(), 200)
		} else {
			raw, runErr := t.sandbox.Run(callCtx, sp.Wasm, input, sp.Entrypoint)
			if runErr != nil {
				r.Outcome = "failed"
				r.Reason = "sandbox_error: " + truncate(runErr.Error(), 300)
			} else {
				r.Outcome = "succeeded"
				if isWrite {
					r.SideEffect = true
					r.SideEffectDesc = tool.SideEffect.String() + ":" + tool.Name
				} else {
					r.SideEffectDesc = "read_only_script"
				}
				if d, derr := sign.DigestJSON(raw); derr == nil {
					r.ResultDigest = d
				} else {
					r.ResultDigest = sign.DigestBytes(raw)
				}
				r.ResultJson = truncate(string(raw), 2048)
			}
		}
	} else if permit, berr := t.breaker.allow(tool.McpServer+"/"+cmd.ToolName, tool.SideEffect == pb.ToolContract_READ_ONLY && tool.Idempotent); berr != nil {
		r.Outcome = "failed"
		r.Reason = "circuit_open: " + cmd.ToolName
	} else {
		defer permit.release()
		res, callErr := t.invokeTool(callCtx, cmd, args)
		if callErr != nil {
			permit.failure()
			r.Outcome = "failed"
			r.Reason = toolCallErrorReasonFor(callErr, callCtx, t.isNewUpstreamTool(cmd.ToolName))
		} else if res.IsError {
			permit.failure()
			r.Outcome = "failed"
			reason, sideEffect, desc := classifyToolResultError(res.RawText(), callCtx)
			if t.isNewUpstreamTool(cmd.ToolName) {
				reason, sideEffect, desc = sanitizeNewUpstreamToolResultError(res.RawText(), callCtx)
			}
			r.Reason = reason
			r.SideEffect = sideEffect
			r.SideEffectDesc = desc
			if raw, err := json.Marshal(res.StructuredContent); err == nil && res.StructuredContent != nil {
				if d, err := sign.DigestJSON(raw); err == nil {
					r.ResultDigest = d
				}
			}
		} else {
			permit.success()
			r.Outcome = "succeeded"
			if isWrite {
				r.SideEffect = true
				r.SideEffectDesc = tool.SideEffect.String() + ":" + tool.Name
			} else {
				r.SideEffectDesc = "read_only"
			}
			var raw []byte
			if res.StructuredContent != nil {
				raw, _ = json.Marshal(res.StructuredContent)
			} else {
				raw = []byte(res.RawText())
			}
			if d, err := sign.DigestJSON(raw); err == nil {
				r.ResultDigest = d
			}
			r.ResultJson = truncate(string(raw), 2048)
		}
	}

	r.FinishedAtMs = t.now().UnixMilli()
	_ = sign.SignReceipt(t.kp, r)
	t.finalizeIdempotency(cmd, isWrite, argsDigest, r)
	return r
}

func (t *Touchpoint) beginWriteIntent(cmd *pb.Command, isWrite bool, argsDigest string) string {
	if !isWrite || cmd.IdempotencyKey == "" {
		return ""
	}
	if t.store == nil {
		return "idempotency_intent_failed"
	}
	if err := t.store.SaveIdem(cmd.IdempotencyKey, &IdemRecord{
		ArgsDigest: argsDigest, Outcome: "in_progress", CreatedAtMs: t.now().UnixMilli(),
	}); err != nil {
		return "idempotency_intent_failed"
	}
	return ""
}

func (t *Touchpoint) finalizeIdempotency(cmd *pb.Command, isWrite bool, argsDigest string, r *pb.Receipt) {
	if cmd.IdempotencyKey == "" {
		return
	}
	if isWrite && (r.Reason == "tool_panic" || r.Reason == "tool_timeout") {
		return
	}
	if raw, err := tpMarshalProto(r); err == nil {
		_ = t.store.SaveIdem(cmd.IdempotencyKey, &IdemRecord{
			ArgsDigest: argsDigest, Outcome: r.Outcome, ReceiptID: r.ReceiptId,
			ReceiptJSON: raw, CreatedAtMs: r.FinishedAtMs,
		})
	}
}

func toolCallErrorReason(callErr error, callCtx context.Context) string {
	return toolCallErrorReasonFor(callErr, callCtx, false)
}

func toolCallErrorReasonFor(callErr error, callCtx context.Context, newUpstream bool) string {
	if callErr != nil && strings.HasPrefix(callErr.Error(), "tool_panic") {
		return "tool_panic"
	}
	if errors.Is(callErr, context.DeadlineExceeded) || (callCtx != nil && errors.Is(callCtx.Err(), context.DeadlineExceeded)) {
		return "tool_timeout"
	}
	if newUpstream {
		var cfgErr *toolSourceConfigError
		if errors.As(callErr, &cfgErr) {
			msg := cfgErr.Error()
			switch {
			case strings.Contains(msg, "credential unavailable"):
				return "mcp_error: credential_unavailable"
			case strings.Contains(msg, "credential invalid"):
				return "mcp_error: credential_invalid"
			default:
				return "mcp_error: credential"
			}
		}
		var urlErr *url.Error
		if errors.As(callErr, &urlErr) && !errors.Is(urlErr, errMCPRedirect) {
			return "mcp_error: unreachable"
		}
	}
	return sanitizedMCPErrorReason(callErr)
}

func sanitizedMCPErrorReason(err error) string {
	var statusErr *mcpStatusError
	if errors.As(err, &statusErr) {
		if statusErr.Code != 0 {
			return fmt.Sprintf("mcp_error: HTTP %d: mcp error %d", statusErr.Status, statusErr.Code)
		}
		return fmt.Sprintf("mcp_error: HTTP %d", statusErr.Status)
	}
	var unavailable *mcpUnavailableError
	if errors.As(err, &unavailable) {
		return fmt.Sprintf("mcp_error: HTTP %d", unavailable.Status)
	}
	var rpcErr *mcpRPCError
	if errors.As(err, &rpcErr) {
		return fmt.Sprintf("mcp_error: mcp error %d", rpcErr.Code)
	}
	var protocolErr *mcpProtocolError
	if errors.As(err, &protocolErr) {
		return "mcp_error: protocol"
	}
	if errors.Is(err, errMCPRedirect) {
		return "mcp_error: redirect_blocked"
	}
	return "mcp_error"
}

func classifyToolResultError(raw string, callCtx context.Context) (string, bool, string) {
	if callCtx != nil && errors.Is(callCtx.Err(), context.DeadlineExceeded) {
		return "tool_timeout", false, ""
	}
	return pepToolError(raw)
}

func sanitizeNewUpstreamToolResultError(raw string, callCtx context.Context) (string, bool, string) {
	if callCtx != nil && errors.Is(callCtx.Err(), context.DeadlineExceeded) {
		return "tool_timeout", false, ""
	}
	code := pepToolErrorLeadingCode(raw)
	switch code {
	case "local_audit_failed":
		return "local_audit_failed", false, "local_audit_failed:not_executed"
	case "local_audit_failed_after_exec":
		return "local_audit_failed_after_exec", true, "local_audit_failed_after_exec:may_have_side_effect"
	}
	return "tool_error", false, ""
}

func pepToolError(raw string) (string, bool, string) {
	code := pepToolErrorLeadingCode(raw)
	switch code {
	case "local_audit_failed":
		return "local_audit_failed", false, "local_audit_failed:not_executed"
	case "local_audit_failed_after_exec":
		return "local_audit_failed_after_exec", true, "local_audit_failed_after_exec:may_have_side_effect"
	}
	return "tool_error: " + truncate(raw, 300), false, ""
}

func pepToolErrorLeadingCode(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, ": \t\r\n"); i >= 0 {
		s = s[:i]
	}
	return s
}

func toolCallMeta(cmd *pb.Command) map[string]any {
	meta := map[string]any{}
	if cmd.CommandId != "" {
		meta["command_ref"] = cmd.CommandId
	}
	if cmd.Approval != nil && cmd.Approval.ApprovalId != "" {
		meta["approval_ref"] = cmd.Approval.ApprovalId
	}
	return meta
}

func applyLoopResult(r *pb.Receipt, res loopRunResult, t *Touchpoint) {
	r.Decision = res.Decision
	r.Outcome = res.Outcome
	r.Reason = res.Reason
	if res.Decision == "denied" {
		t.counters.DeniedCommands.Add(1)
	}
	if res.Outcome == "succeeded" {
		r.SideEffect = res.LoopStats != nil && res.LoopStats.StepsUsed > 0
		r.SideEffectDesc = "bounded_loop:" + r.ToolName
	} else {
		r.SideEffectDesc = "bounded_loop_stopped:" + r.ToolName
	}
	r.EvidenceId = res.EvidenceID
	r.EvidenceDigest = res.EvidenceDigest
	r.EvidenceSignature = res.EvidenceSig
	r.StopReason = res.StopReason
	r.LoopStats = res.LoopStats
	r.EvidenceJson = res.EvidenceJSON
	r.ResultJson = truncate(res.ResultJSON, 2048)
	if d, err := sign.DigestJSON([]byte(res.ResultJSON)); err == nil {
		r.ResultDigest = d
	}
}

func (t *Touchpoint) missingToolReason(name string) string {
	if t.isInternalTool(name) {
		return anchorloop.ReasonToolNotExposed
	}
	return "unknown_tool"
}

func (t *Touchpoint) handleReconcile(cmd *pb.Command) *pb.Receipt {
	r := t.baseReceipt(cmd, "reconcile")
	if why, ok := t.validateToken(cmd.Requester); !ok {
		t.counters.DeniedCommands.Add(1)
		r.Decision = "denied"
		r.Outcome = "failed"
		r.ReconcileStatus = "unknown"
		r.Reason = why
		return t.signOnly(r)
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
		return t.signOnly(r)
	}
	t.inflightMu.Lock()
	_, inFlight := t.inflightIdem[p.IdempotencyKey]
	t.inflightMu.Unlock()
	if inFlight {
		r.Outcome = "unknown"
		r.ReconcileStatus = "in_progress"
		r.Reason = "in_progress"
		return t.signOnly(r)
	}
	rec, found, err := t.store.GetIdem(p.IdempotencyKey)
	if err != nil {
		r.Outcome = "failed"
		r.ReconcileStatus = "unknown"
		r.Reason = err.Error()
		return t.signOnly(r)
	}
	if !found {
		r.Outcome = "failed"
		r.ReconcileStatus = "not_executed"
		r.Reason = "not_executed"
		return t.signOnly(r)
	}
	if rec.Outcome == "in_progress" {
		r.Outcome = "unknown"
		r.ReconcileStatus = "in_progress"
		r.Reason = "in_progress"
		r.ArgsDigest = rec.ArgsDigest
		return t.signOnly(r)
	}
	orig, err := rec.ReceiptPB()
	if err != nil {
		r.Outcome = "failed"
		r.ReconcileStatus = "unknown"
		r.Reason = "stored receipt unreadable: " + err.Error()
		return t.signOnly(r)
	}
	r.Outcome = orig.Outcome
	r.ReconcileStatus = "executed"
	r.ArgsDigest = rec.ArgsDigest
	r.ResultDigest = orig.ResultDigest
	r.SideEffect = orig.SideEffect
	r.SideEffectDesc = "idempotency_record_found"
	r.Reason = "idempotency_record_found"
	r.ResultJson = truncate(string(rec.ReceiptJSON), 2048)
	return t.signOnly(r)
}

func (t *Touchpoint) handleReplay(cmd *pb.Command) *pb.Receipt {
	r := t.baseReceipt(cmd, "replay")
	if why, ok := t.validateToken(cmd.Requester); !ok {
		t.counters.DeniedCommands.Add(1)
		r.Decision = "denied"
		r.Outcome = "failed"
		r.Reason = why
		return t.signOnly(r)
	}
	if !scopeSatisfied(cmd.Requester.Scope, []string{"protocol.replay"}) {
		t.counters.DeniedCommands.Add(1)
		r.Decision = "denied"
		r.Outcome = "failed"
		r.Reason = "permission_denied: protocol.replay required"
		return t.signOnly(r)
	}
	source := cmd.ReplaySource
	from, to := cmd.ReplayFromCursor, cmd.ReplayToCursor
	if source == "" || from <= 0 || to < from {
		r.Decision = "denied"
		r.Outcome = "failed"
		r.Reason = "invalid_replay_range"
		return t.signOnly(r)
	}
	events, err := t.store.EventLogRange(source, from, to)
	if err != nil {
		r.Decision = "allowed"
		r.Outcome = "failed"
		r.Reason = "event_log_read_failed: " + err.Error()
		return t.signOnly(r)
	}
	clones := make([]*pb.Event, 0, len(events))
	for _, e := range events {
		cp := proto.Clone(e).(*pb.Event)
		cp.Replay = true
		clones = append(clones, cp)
	}
	t.ch.mu.Lock()
	t.ch.replayQueue = append(t.ch.replayQueue, clones...)
	t.ch.mu.Unlock()
	t.notifyWake()
	r.Decision = "allowed"
	r.Outcome = "succeeded"
	result := fmt.Sprintf(`{"replayed":%d,"source":%q,"from_cursor":%d,"to_cursor":%d}`, len(clones), source, from, to)
	r.ResultJson = result
	if d, err := sign.DigestJSON([]byte(result)); err == nil {
		r.ResultDigest = d
	}
	r.Reason = "replay_enqueued"
	return t.signOnly(r)
}
