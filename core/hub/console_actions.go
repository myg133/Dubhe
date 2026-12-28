package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/governance"
	"agentos/core/orchestration"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func extractReadonlyParam(task *orchestration.TaskState, field string) string {
	if task == nil || field == "" {
		return ""
	}
	for _, st := range task.Steps {
		if st == nil || len(st.Params) == 0 {
			continue
		}
		var params map[string]any
		if err := json.Unmarshal(st.Params, &params); err != nil {
			continue
		}
		if v, ok := params[field].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func matchReadonlySuffix(toolName string, suffixes []string) bool {
	for _, suffix := range suffixes {
		s := strings.TrimSpace(suffix)
		if s != "" && strings.HasSuffix(toolName, s) {
			return true
		}
	}
	return false
}

func (s *Service) resolveReadonlyTool(task *orchestration.TaskState, toolName string) (string, *pb.ToolContract, bool) {
	if s.d.Reg == nil {
		return "", nil, false
	}
	if task != nil {
		for _, st := range task.Steps {
			if st == nil || st.TouchpointID == "" || st.ToolName != toolName {
				continue
			}
			if _, t, ok := s.d.Reg.FindToolOn(st.TouchpointID, toolName); ok && t != nil {
				return st.TouchpointID, t, true
			}
		}
		for _, st := range task.Steps {
			if st == nil || st.TouchpointID == "" {
				continue
			}
			if _, t, ok := s.d.Reg.FindToolOn(st.TouchpointID, toolName); ok && t != nil {
				return st.TouchpointID, t, true
			}
		}
		if task.SourceTouchpoint != "" {
			if _, t, ok := s.d.Reg.FindToolOn(task.SourceTouchpoint, toolName); ok && t != nil {
				return task.SourceTouchpoint, t, true
			}
		}
	}
	for _, info := range s.d.Reg.All() {
		if info == nil {
			continue
		}
		if _, t, ok := s.d.Reg.FindToolOn(info.TouchpointID, toolName); ok && t != nil {
			return info.TouchpointID, t, true
		}
	}
	return "", nil, false
}

func (s *Service) ReadonlyCheck(ctx context.Context, ident Identity, taskID, toolName string) (map[string]any, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return nil, herr
	}
	if s.isOps(ident) == false && !hasAnyRole(ident.Roles, s.privilegeRoles()) {
		return nil, Errorf(CodeForbidden, "principal %q lacks role for readonly check", ident.Subject)
	}
	if s.d.Cfg == nil {
		return nil, NewError(CodeUnsupportedType, "readonly check is not configured")
	}
	cfg := s.d.Cfg.Security.Control.ReadonlyCheck
	paramField := strings.TrimSpace(cfg.ParamField)
	if !cfg.Enabled || len(cfg.ToolSuffixes) == 0 || paramField == "" {
		return nil, NewError(CodeUnsupportedType, "readonly check is not configured")
	}
	suffixes := append([]string(nil), cfg.ToolSuffixes...)
	toolName = strings.TrimSpace(toolName)
	if strings.TrimSpace(taskID) == "" {
		return nil, NewError(CodeTaskNotFound, "task not found")
	}
	task, ok, err := s.d.State.GetTask(taskID)
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	if !ok || !s.canSeeTask(ident, task) {
		return nil, NewError(CodeTaskNotFound, "task not found")
	}
	if toolName == "" {
		for _, st := range task.Steps {
			if st == nil || st.ToolName == "" {
				continue
			}
			if matchReadonlySuffix(st.ToolName, suffixes) {
				toolName = st.ToolName
				break
			}
			i := strings.LastIndex(st.ToolName, ".")
			if i <= 0 {
				continue
			}
			prefix := st.ToolName[:i]
			found := false
			for _, suffix := range suffixes {
				if strings.TrimSpace(suffix) == "" {
					continue
				}
				cand := prefix + strings.TrimSpace(suffix)
				if tp, _, ok := s.resolveReadonlyTool(task, cand); ok && tp != "" {
					toolName = cand
					found = true
					break
				}
			}
			if found {
				break
			}
		}
	}
	if toolName == "" || !matchReadonlySuffix(toolName, suffixes) {
		return nil, Errorf(CodeUnsupportedType, "readonly check tool not allowed: %q", toolName)
	}
	if s.d.SendCommand == nil || s.d.Gov == nil || s.d.Reg == nil {
		return nil, NewError(CodeStreamUnavailable, "readonly check unavailable")
	}
	tpID, contract, found := s.resolveReadonlyTool(task, toolName)
	if !found {
		return nil, Errorf(CodeUnsupportedType, "readonly tool %s is not registered", toolName)
	}
	if contract.SideEffect != pb.ToolContract_READ_ONLY {
		return nil, Errorf(CodeUnsupportedType, "tool %s is not READ_ONLY", toolName)
	}
	if !governance.PermissionSatisfied(ident.Scope, contract.Permissions) {
		return nil, Errorf(CodeForbidden, "caller lacks permission %v for %s", contract.Permissions, toolName)
	}
	if !sensitivityAllowed(ident.MaxSensitivity, contract.Sensitivity) {
		return nil, Errorf(CodeForbidden, "tool %s sensitivity exceeds caller ceiling", toolName)
	}
	paramVal := extractReadonlyParam(task, paramField)
	if paramVal == "" {
		return nil, Errorf(CodeUnsupportedType, "%s not found in task steps", paramField)
	}
	tok, err := s.d.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: ident.Subject, DeptID: ident.DeptID, Scope: ident.Scope,
		MaxSensitivity: ident.MaxSensitivity, TaskID: task.TaskID, RunID: task.RunID, TouchpointID: tpID,
	})
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	pub, err := s.d.Reg.PublicKey(tpID)
	if err != nil {
		return nil, NewError(CodeStreamUnavailable, err.Error())
	}
	params, _ := json.Marshal(map[string]any{paramField: paramVal})
	idemKey := "readonly-check-" + uuid.NewString()
	cmdID := "cmd-check-" + uuid.NewString()[:12]
	now := s.nowMs()
	timeoutMs := s.d.Cfg.Command.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 30000
	}
	cmd := &pb.Command{
		CommandId: cmdID, IntentId: "task:" + task.TaskID, TaskId: task.TaskID, RunId: task.RunID,
		StepId: "readonly-check", Action: "read", Params: params, IdempotencyKey: idemKey,
		Requester: tok, DeadlineMs: now + int64(timeoutMs), TraceId: task.TraceID,
		ToolName: toolName, SkillRef: task.SkillRef,
	}
	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMs)*time.Millisecond)
	receipt, err := s.d.SendCommand(waitCtx, cmd)
	cancel()
	if err != nil {
		return nil, NewError(CodeStreamUnavailable, "readonly check failed: "+err.Error())
	}
	if err := sign.VerifyReceipt(pub, receipt); err != nil {
		return nil, NewError(CodeInternal, "readonly check receipt signature invalid: "+err.Error())
	}
	if receipt.Kind != "command" || receipt.CommandId != cmdID || receipt.TaskId != task.TaskID ||
		receipt.RunId != task.RunID || receipt.TouchpointId != tpID ||
		receipt.IdempotencyKey != idemKey || receipt.ToolName != toolName {
		return nil, NewError(CodeInternal, "readonly check receipt binding mismatch")
	}
	var result any
	if receipt.ResultJson != "" {
		if jerr := json.Unmarshal([]byte(receipt.ResultJson), &result); jerr != nil {
			result = receipt.ResultJson
		}
	}
	stepID := "readonly-check"
	for _, st := range task.Steps {
		if st != nil && (st.ToolName == toolName || matchReadonlySuffix(st.ToolName, suffixes)) {
			stepID = st.StepID
			break
		}
	}
	auditRec, aerr := s.d.Audit.Append(audit.Record{
		EventType: audit.TypeCommand, DeptID: task.DeptID, RequesterID: task.Requester,
		Principal: &audit.Principal{UserID: ident.Subject, ClientID: ident.ClientID, AgentID: "northbound"},
		TokenID:   ident.JTI, ActChain: append([]string(nil), ident.ActChain...),
		TaskID: task.TaskID, RunID: task.RunID, StepID: stepID, TouchpointID: tpID,
		PolicyIDVersion: task.PolicyVersion, Decision: "readonly_check",
		IdempotencyKey: idemKey, ReceiptID: receipt.ReceiptId,
		TraceID: obs.TraceIDFromContext(ctx),
		Detail: fmt.Sprintf("tool=%s %s=%s decision=%s outcome=%s receipt_id=%s memory_written=false",
			toolName, paramField, paramVal, receipt.Decision, receipt.Outcome, receipt.ReceiptId),
	})
	if aerr != nil {
		return nil, NewError(CodeInternal, "readonly check audit write failed: "+aerr.Error())
	}
	out := map[string]any{
		"task_id": task.TaskID, "tool_name": toolName, "param_field": paramField, "param_value": paramVal,
		"command_id": cmdID, "receipt_id": receipt.ReceiptId, "decision": receipt.Decision,
		"outcome": receipt.Outcome, "reason": receipt.Reason, "result": result,
		"signature_valid": true, "read_only": true, "memory_written": false,
		"audit_id": auditRec.AuditID, "audit_seq": auditRec.Seq,
		"started_at_ms": receipt.StartedAtMs, "finished_at_ms": receipt.FinishedAtMs,
	}
	out[paramField] = paramVal
	return out, nil
}
