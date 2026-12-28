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

func extractTaskTicketID(task *orchestration.TaskState) string {
	if task == nil {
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
		if v, ok := params["ticket_id"].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (s *Service) resolveReadonlyTool(task *orchestration.TaskState, toolName string) (string, *pb.ToolContract, bool) {
	if s.d.Reg == nil {
		return "", nil, false
	}
	if task != nil {
		for _, st := range task.Steps {
			if st == nil || st.TouchpointID == "" {
				continue
			}
			if st.ToolName == toolName || strings.HasSuffix(st.ToolName, ".get_ticket") || strings.HasSuffix(st.ToolName, ".ack_ticket") {
				if _, t, ok := s.d.Reg.FindToolOn(st.TouchpointID, toolName); ok && t != nil {
					return st.TouchpointID, t, true
				}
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
			if strings.HasSuffix(st.ToolName, ".get_ticket") {
				toolName = st.ToolName
				break
			}
			if i := strings.LastIndex(st.ToolName, "."); i > 0 {
				cand := st.ToolName[:i] + ".get_ticket"
				if tp, _, ok := s.resolveReadonlyTool(task, cand); ok && tp != "" {
					toolName = cand
					break
				}
			}
		}
	}
	if !strings.HasSuffix(toolName, ".get_ticket") {
		return nil, Errorf(CodeUnsupportedType, "readonly check only allows *.get_ticket tools, got %q", toolName)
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
	ticketID := extractTaskTicketID(task)
	if ticketID == "" {
		return nil, NewError(CodeUnsupportedType, "ticket_id not found in task steps")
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
	params, _ := json.Marshal(map[string]any{"ticket_id": ticketID})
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
		if st != nil && (st.ToolName == toolName || strings.HasSuffix(st.ToolName, ".get_ticket")) {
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
		Detail: fmt.Sprintf("tool=%s ticket_id=%s decision=%s outcome=%s receipt_id=%s memory_written=false",
			toolName, ticketID, receipt.Decision, receipt.Outcome, receipt.ReceiptId),
	})
	if aerr != nil {
		return nil, NewError(CodeInternal, "readonly check audit write failed: "+aerr.Error())
	}
	return map[string]any{
		"task_id": task.TaskID, "tool_name": toolName, "ticket_id": ticketID,
		"command_id": cmdID, "receipt_id": receipt.ReceiptId, "decision": receipt.Decision,
		"outcome": receipt.Outcome, "reason": receipt.Reason, "result": result,
		"signature_valid": true, "read_only": true, "memory_written": false,
		"audit_id": auditRec.AuditID, "audit_seq": auditRec.Seq,
		"started_at_ms": receipt.StartedAtMs, "finished_at_ms": receipt.FinishedAtMs,
	}, nil
}
