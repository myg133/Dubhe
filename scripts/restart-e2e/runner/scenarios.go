package main

import (
	"fmt"
	"strings"
	"time"
)

func (h *harness) runScenarios() error {
	if err := h.scenarioCoreKill(); err != nil {
		return fmt.Errorf("场景 1/3 失败: %w", err)
	}
	if err := h.scenarioTouchpointKill(); err != nil {
		return fmt.Errorf("场景 2/3 失败: %w", err)
	}
	if err := h.scenarioBothKill(); err != nil {
		return fmt.Errorf("场景 3/3 失败: %w", err)
	}
	if err := h.waitEventsSettled(20 * time.Second); err != nil {
		return err
	}
	verify, err := h.assertAuditValid()
	if err != nil {
		return err
	}
	st, err := h.status()
	if err != nil {
		return err
	}
	tasks := asMap(st["tasks"])
	fmt.Println()
	fmt.Println("============================================================")
	fmt.Printf("[restart-e2e] RESTART E2E PASS：3 个强制终止场景全部通过（告警事件 %d 条不丢不重，任务恢复终态，副作用无重复，审批 TTL 与凭证正确，审计 valid=%v count=%v，tasks=%v）\n",
		h.expectedAlerts, verify["valid"], verify["count"], tasks["by_status"])
	fmt.Println("============================================================")
	return nil
}

func (h *harness) injectAlert(title string, severity int) (string, string, error) {
	resp, code, err := h.demoAPI("POST", "/api/alerts", map[string]any{"title": title, "severity": severity, "service": "checkout-api"})
	if err != nil || code != 201 {
		return "", "", fmt.Errorf("inject alert %q: code=%d err=%v", title, code, err)
	}
	alert := asMap(resp["alert"])
	ticket := asMap(resp["ticket"])
	alertID, ticketID := asStr(alert["id"]), asStr(ticket["id"])
	if alertID == "" || ticketID == "" {
		return "", "", fmt.Errorf("inject alert %q: missing ids", title)
	}
	h.expectedAlerts++
	return alertID, ticketID, nil
}

func taskTicketID(task map[string]any) string {
	for _, it := range asList(task["steps"]) {
		step := asMap(it)
		params := asMap(step["params"])
		if tid := asStr(params["ticket_id"]); tid != "" {
			return tid
		}
	}
	return ""
}

func taskStep(task map[string]any, stepID string) map[string]any {
	for _, it := range asList(task["steps"]) {
		step := asMap(it)
		if asStr(step["step_id"]) == stepID {
			return step
		}
	}
	return map[string]any{}
}

func (h *harness) waitTaskForTicket(timeout time.Duration, ticketID string, pred func(t map[string]any) bool) (map[string]any, error) {
	var found map[string]any
	err := waitFor(timeout, 100*time.Millisecond, "task for ticket "+ticketID, func() (bool, error) {
		m, code, err := h.api("GET", "/api/tasks", nil)
		if err != nil || code != 200 {
			return false, nil
		}
		for _, it := range asList(m["tasks"]) {
			t := asMap(it)
			if taskTicketID(t) != ticketID {
				continue
			}
			if pred == nil || pred(t) {
				found = t
				return true, nil
			}
		}
		return false, nil
	})
	return found, err
}

func (h *harness) waitTaskStepStatus(timeout time.Duration, taskID, stepID, want string) error {
	last := ""
	return waitFor(timeout, 80*time.Millisecond, "task "+taskID+" step "+stepID+" status "+want, func() (bool, error) {
		t, code, err := h.api("GET", "/api/tasks/"+taskID, nil)
		if err != nil || code != 200 {
			last = fmt.Sprintf("code=%d err=%v", code, err)
			return false, nil
		}
		st := taskStep(t, stepID)
		last = asStr(st["status"])
		return last == want, nil
	})
}

func (h *harness) waitPendingApproval(timeout time.Duration, taskID string) (map[string]any, error) {
	var found map[string]any
	err := waitFor(timeout, 100*time.Millisecond, "pending approval for task "+taskID, func() (bool, error) {
		m, code, err := h.api("GET", "/api/approvals?status=pending", nil)
		if err != nil || code != 200 {
			return false, nil
		}
		for _, it := range asList(m["approvals"]) {
			apr := asMap(it)
			if asStr(apr["task_id"]) == taskID {
				found = apr
				return true, nil
			}
		}
		return false, nil
	})
	return found, err
}

func (h *harness) getApproval(approvalID string) (map[string]any, error) {
	apr, code, err := h.api("GET", "/api/approvals/"+approvalID, nil)
	if err != nil {
		return nil, err
	}
	if code != 200 {
		return nil, fmt.Errorf("get approval %s: HTTP %d: %v", approvalID, code, apr)
	}
	return apr, nil
}

func (h *harness) approve(approvalID string) (map[string]any, error) {
	resp, code, err := h.apiAs("oncall-lead", []string{"approver"}, "POST", "/api/approvals/"+approvalID+"/decision", map[string]any{
		"decision": "approved", "approver": "oncall-lead", "comment": "restart-e2e approved",
	})
	if err != nil || code != 200 {
		return nil, fmt.Errorf("approve %s: code=%d err=%v resp=%v", approvalID, code, err, resp)
	}
	if !asBool(resp["final"]) {
		return nil, fmt.Errorf("approve %s: decision not final: %v", approvalID, resp)
	}
	apr := asMap(resp["approval"])
	if asStr(apr["status"]) != "approved" {
		return nil, fmt.Errorf("approve %s: status=%s", approvalID, asStr(apr["status"]))
	}
	return apr, nil
}

func (h *harness) checkPendingApproval(apr map[string]any) error {
	if asStr(apr["status"]) != "pending" {
		return fmt.Errorf("approval status=%s want pending", asStr(apr["status"]))
	}
	if asStr(apr["tool_name"]) != "alerting.ack_ticket" || asStr(apr["risk"]) != "reversible_write" {
		return fmt.Errorf("approval tool/risk mismatch: tool=%s risk=%s", asStr(apr["tool_name"]), asStr(apr["risk"]))
	}
	if int(asNum(apr["required_approvals"])) != 1 {
		return fmt.Errorf("approval required_approvals=%v want 1", apr["required_approvals"])
	}
	created := int64(asNum(apr["created_at_ms"]))
	expires := int64(asNum(apr["expires_at_ms"]))
	if created <= 0 || expires-created != h.approvalTTLMs {
		return fmt.Errorf("approval TTL mismatch: created=%d expires=%d diff=%d want=%d", created, expires, expires-created, h.approvalTTLMs)
	}
	return nil
}

func approvalHasCredential(apr map[string]any) bool {
	switch v := apr["credential"].(type) {
	case map[string]any:
		return len(v) > 0
	case string:
		return strings.TrimSpace(v) != ""
	case []any:
		return len(v) > 0
	}
	return false
}

func (h *harness) checkApprovedApproval(apr map[string]any, created, expires int64) error {
	if asStr(apr["status"]) != "approved" {
		return fmt.Errorf("approved approval status=%s", asStr(apr["status"]))
	}
	if int64(asNum(apr["created_at_ms"])) != created || int64(asNum(apr["expires_at_ms"])) != expires {
		return fmt.Errorf("approval TTL changed: created %d→%v expires %d→%v", created, apr["created_at_ms"], expires, apr["expires_at_ms"])
	}
	if expires-created != h.approvalTTLMs {
		return fmt.Errorf("approval TTL diff=%d want=%d", expires-created, h.approvalTTLMs)
	}
	if !approvalHasCredential(apr) {
		return fmt.Errorf("approved approval %s missing persisted credential", asStr(apr["approval_id"]))
	}
	approvers := asList(apr["approvers"])
	foundApprover := false
	for _, a := range approvers {
		if asStr(a) == "oncall-lead" {
			foundApprover = true
		}
	}
	if !foundApprover {
		return fmt.Errorf("approval approvers=%v missing oncall-lead", approvers)
	}
	decided := int64(asNum(apr["decided_at_ms"]))
	if decided <= 0 || decided > expires {
		return fmt.Errorf("approval decided_at_ms=%d outside validity (created=%d expires=%d)", decided, created, expires)
	}
	return nil
}

func (h *harness) checkTicket(ticketID, wantStatus string, wantActions int) error {
	tk, code, err := h.demoAPI("GET", "/api/tickets/"+ticketID, nil)
	if err != nil {
		return err
	}
	if code != 200 {
		return fmt.Errorf("get ticket %s: HTTP %d: %v", ticketID, code, tk)
	}
	actions := len(asList(tk["actions"]))
	if asStr(tk["status"]) != wantStatus || actions != wantActions {
		return fmt.Errorf("ticket %s: status=%s actions=%d, want status=%s actions=%d", ticketID, asStr(tk["status"]), actions, wantStatus, wantActions)
	}
	return nil
}

func (h *harness) waitTaskTerminal(timeout time.Duration, taskID string) (map[string]any, error) {
	var found map[string]any
	err := waitFor(timeout, 100*time.Millisecond, "task "+taskID+" terminal", func() (bool, error) {
		t, code, err := h.api("GET", "/api/tasks/"+taskID, nil)
		if err != nil || code != 200 {
			return false, nil
		}
		switch asStr(t["status"]) {
		case "succeeded", "failed", "canceled", "rejected":
			found = t
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	return found, nil
}

func (h *harness) waitTaskTerminalSucceeded(timeout time.Duration, taskID string) (map[string]any, error) {
	task, err := h.waitTaskTerminal(timeout, taskID)
	if err != nil {
		return nil, err
	}
	if err := checkTaskSucceeded(task); err != nil {
		return nil, err
	}
	return task, nil
}

func checkTaskSucceeded(task map[string]any) error {
	if asStr(task["status"]) != "succeeded" {
		return fmt.Errorf("task %s status=%s reason=%s, want succeeded", asStr(task["task_id"]), asStr(task["status"]), asStr(task["reason"]))
	}
	if !asBool(task["reconciled"]) {
		return fmt.Errorf("task %s succeeded but reconciled=false", asStr(task["task_id"]))
	}
	steps := asList(task["steps"])
	if len(steps) != 3 {
		return fmt.Errorf("task %s has %d steps, want 3", asStr(task["task_id"]), len(steps))
	}
	ack := asMap(steps[2])
	if asStr(ack["tool_name"]) != "alerting.ack_ticket" || asStr(ack["status"]) != "succeeded" ||
		asStr(ack["decision"]) != "allowed" || asStr(ack["outcome"]) != "succeeded" ||
		asStr(ack["touchpoint_id"]) != "tp-demo" || asStr(ack["receipt_id"]) == "" {
		return fmt.Errorf("task %s ack step unexpected: tool=%s status=%s decision=%s outcome=%s touchpoint=%s receipt=%s",
			asStr(task["task_id"]), asStr(ack["tool_name"]), asStr(ack["status"]), asStr(ack["decision"]),
			asStr(ack["outcome"]), asStr(ack["touchpoint_id"]), asStr(ack["receipt_id"]))
	}
	return nil
}

func checkTaskFailedNotExecuted(task map[string]any) error {
	if asStr(task["status"]) != "failed" || !strings.Contains(asStr(task["reason"]), "reconcile: not_executed") {
		return fmt.Errorf("task %s status=%s reason=%s, want failed/reconcile: not_executed", asStr(task["task_id"]), asStr(task["status"]), asStr(task["reason"]))
	}
	ack := taskStep(task, "step-3")
	if asStr(ack["status"]) != "failed" || asStr(ack["reason"]) != "reconcile_not_executed" {
		return fmt.Errorf("task %s step-3 status=%s reason=%s, want failed/reconcile_not_executed", asStr(task["task_id"]), asStr(ack["status"]), asStr(ack["reason"]))
	}
	return nil
}

func (h *harness) waitEventsSettled(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	last := ""
	for time.Now().Before(deadline) {
		alertsCount := int64(-1)
		if m, code, err := h.demoAPI("GET", "/api/alerts?after_seq=0", nil); err == nil && code == 200 {
			alertsCount = int64(len(asList(m["alerts"])))
		}
		st, err := h.status()
		if err == nil && alertsCount >= 0 {
			gw := asMap(st["gateway"])
			conn := connOf(st, "tp-demo")
			connAcked := int64(asNum(asMap(conn["acked_cursors"])["alerting"]))
			queueDepth := int(asNum(conn["queue_depth"]))
			dedupCount := int64(asNum(st["dedup_count"]))
			ok := alertsCount == h.expectedAlerts &&
				dedupCount == h.expectedAlerts &&
				statNum(st, "events_duplicate_cursor") == 0 &&
				statNum(st, "events_duplicate_dedup_key") == 0 &&
				int64(asNum(st["last_event_seq"])) == h.expectedAlerts &&
				ackedCursorOf(st, "alerting") == h.expectedAlerts &&
				asNum(gw["backlog"]) == 0 &&
				asStr(gw["credit_action"]) == "normal" &&
				asStr(conn["state"]) == "active" &&
				connAcked == h.expectedAlerts &&
				queueDepth == 0
			if ok {
				return nil
			}
			last = fmt.Sprintf("alerts=%d dedup=%d accepted_epoch=%d dup_cursor=%d dup_dedup=%d last_event_seq=%v acked_cursor=%d backlog=%v credit_action=%s conn_state=%s conn_acked=%d queue_depth=%d",
				alertsCount, dedupCount, statNum(st, "events_accepted"), statNum(st, "events_duplicate_cursor"), statNum(st, "events_duplicate_dedup_key"),
				st["last_event_seq"], ackedCursorOf(st, "alerting"), gw["backlog"], asStr(gw["credit_action"]), asStr(conn["state"]), connAcked, queueDepth)
		} else if err != nil {
			last = err.Error()
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("events did not settle (expected %d): %s", h.expectedAlerts, last)
}

func (h *harness) assertAuditValid() (map[string]any, error) {
	v, code, err := h.api("GET", "/api/audit/verify", nil)
	if err != nil {
		return nil, err
	}
	if code != 200 {
		return nil, fmt.Errorf("audit verify HTTP %d: %v", code, v)
	}
	if !asBool(v["valid"]) {
		return nil, fmt.Errorf("audit hash chain invalid: %v", v)
	}
	return v, nil
}

func (h *harness) waitTaskAWaitingApproval(title string) (string, string, map[string]any, error) {
	_, ticketID, err := h.injectAlert(title, 1)
	if err != nil {
		return "", "", nil, err
	}
	task, err := h.waitTaskForTicket(20*time.Second, ticketID, func(t map[string]any) bool {
		return asStr(t["status"]) == "waiting_approval"
	})
	if err != nil {
		return "", "", nil, err
	}
	taskID := asStr(task["task_id"])
	apr, err := h.waitPendingApproval(10*time.Second, taskID)
	if err != nil {
		return "", "", nil, err
	}
	if err := h.checkPendingApproval(apr); err != nil {
		return "", "", nil, fmt.Errorf("任务 %s 审批记录异常: %w", taskID, err)
	}
	return taskID, ticketID, apr, nil
}

func (h *harness) scenarioCoreKill() error {
	step("场景 1/3：强杀星核（任务 waiting_approval + 另一任务写命令在途且副作用已发生、回执被扣住）")
	taskAID, ticketA, aprA, err := h.waitTaskAWaitingApproval("restart-core-approval")
	if err != nil {
		return err
	}
	aprAID := asStr(aprA["approval_id"])
	createdA := int64(asNum(aprA["created_at_ms"]))
	expiresA := int64(asNum(aprA["expires_at_ms"]))
	info("任务 A %s waiting_approval；审批 %s TTL=%dms（created=%d expires=%d）", taskAID, aprAID, expiresA-createdA, createdA, expiresA)

	taskBID, ticketB, aprB, err := h.waitTaskAWaitingApproval("restart-core-inflight")
	if err != nil {
		return err
	}
	aprBID := asStr(aprB["approval_id"])
	ph := h.proxy.Arm("hold_after")
	if _, err := h.approve(aprBID); err != nil {
		return err
	}
	if err := waitChan(ph.arrived, 15*time.Second, "写命令到达 MCP（副作用已发生、响应被扣住）"); err != nil {
		return err
	}
	if err := h.checkTicket(ticketB, "acknowledged", 1); err != nil {
		return fmt.Errorf("写命令副作用断言失败: %w", err)
	}
	if err := h.waitTaskStepStatus(5*time.Second, taskBID, "step-3", "acked"); err != nil {
		return err
	}
	info("任务 B %s：写命令已到触点并产生副作用（工单 %s acknowledged/actions=1），回执被扣住未送达，step-3=acked", taskBID, ticketB)
	if err := h.waitEventsSettled(5 * time.Second); err != nil {
		return err
	}

	if err := h.killProc("agentd"); err != nil {
		return err
	}
	if _, _, err := h.injectAlert("restart-core-offline-p3", 3); err != nil {
		return err
	}
	info("星核离线期间注入 1 条 P3 告警（触点在本地保存事件，重连后续传）")
	ph.Release()
	if err := waitChan(ph.responded, 5*time.Second, "扣住的 MCP 响应释放给触点"); err != nil {
		return err
	}
	time.Sleep(250 * time.Millisecond)
	h.proxy.Arm("pass")
	if err := h.startCore(); err != nil {
		return err
	}
	if err := h.waitReady(30 * time.Second); err != nil {
		return err
	}
	info("星核已重新拉起：cold_start 结束，tp-demo 重连注册成功")

	aprAAfter, err := h.getApproval(aprAID)
	if err != nil {
		return err
	}
	if err := h.checkPendingApproval(aprAAfter); err != nil {
		return fmt.Errorf("重启后待审批 A 异常: %w", err)
	}
	if int64(asNum(aprAAfter["created_at_ms"])) != createdA || int64(asNum(aprAAfter["expires_at_ms"])) != expiresA {
		return fmt.Errorf("重启后待审批 A 的 TTL 被改写: created %d→%v expires %d→%v", createdA, aprAAfter["created_at_ms"], expiresA, aprAAfter["expires_at_ms"])
	}
	info("重启后审批 A %s 仍 pending，TTL 未重置（created/expires 不变）", aprAID)

	taskBFinal, err := h.waitTaskTerminalSucceeded(40*time.Second, taskBID)
	if err != nil {
		return fmt.Errorf("任务 B 重启恢复失败: %w", err)
	}
	if err := checkTaskSucceeded(taskBFinal); err != nil {
		return err
	}
	if err := h.checkTicket(ticketB, "acknowledged", 1); err != nil {
		return fmt.Errorf("任务 B 恢复后幂等副作用断言失败: %w", err)
	}
	info("任务 B %s 重启后恢复终态 succeeded/reconciled；工单 %s 仍 acknowledged 且 actions=1（对账/重发未重复副作用）", taskBID, ticketB)

	aprAApproved, err := h.approve(aprAID)
	if err != nil {
		return err
	}
	if err := h.checkApprovedApproval(aprAApproved, createdA, expiresA); err != nil {
		return err
	}
	info("重启后批准审批 A：status=approved，凭证已持久化，approvers=%v，decided_at_ms<=expires_at_ms", aprAApproved["approvers"])
	taskAFinal, err := h.waitTaskTerminalSucceeded(25*time.Second, taskAID)
	if err != nil {
		return fmt.Errorf("任务 A 批准后未成功: %w", err)
	}
	if err := checkTaskSucceeded(taskAFinal); err != nil {
		return err
	}
	if err := h.checkTicket(ticketA, "acknowledged", 1); err != nil {
		return err
	}
	if err := h.waitEventsSettled(15 * time.Second); err != nil {
		return err
	}
	verify, err := h.assertAuditValid()
	if err != nil {
		return err
	}
	st, _ := h.status()
	info("场景 1 通过：事件 last_event_seq=%v acked_cursor=%d 重复 0；任务 A/B 终态 succeeded，工单副作用各 1 次；审计 valid=%v count=%v",
		st["last_event_seq"], ackedCursorOf(st, "alerting"), verify["valid"], verify["count"])
	return nil
}

func (h *harness) scenarioTouchpointKill() error {
	step("场景 2/3：强杀触点（任务 waiting_approval + 写命令在途且尚未产生副作用）")
	taskAID, ticketA, aprA, err := h.waitTaskAWaitingApproval("restart-tp-approval")
	if err != nil {
		return err
	}
	aprAID := asStr(aprA["approval_id"])
	createdA := int64(asNum(aprA["created_at_ms"]))
	expiresA := int64(asNum(aprA["expires_at_ms"]))

	taskBID, ticketB, aprB, err := h.waitTaskAWaitingApproval("restart-tp-inflight")
	if err != nil {
		return err
	}
	aprBID := asStr(aprB["approval_id"])
	ph := h.proxy.Arm("hold_before")
	if _, err := h.approve(aprBID); err != nil {
		return err
	}
	if err := waitChan(ph.arrived, 15*time.Second, "写命令到达 MCP 代理（转发前被扣住）"); err != nil {
		return err
	}
	if err := h.checkTicket(ticketB, "open", 0); err != nil {
		return fmt.Errorf("杀进程前不应有副作用: %w", err)
	}
	if err := h.waitTaskStepStatus(5*time.Second, taskBID, "step-3", "acked"); err != nil {
		return err
	}
	info("任务 B %s：写命令在途（被扣在 MCP 代理、未转发），工单 %s 仍 open/actions=0，step-3=acked", taskBID, ticketB)

	if err := h.killProc("touchpointd"); err != nil {
		return err
	}
	ph.Release()
	h.proxy.Arm("pass")
	if _, _, err := h.injectAlert("restart-tp-offline-p3", 3); err != nil {
		return err
	}
	info("触点离线期间注入 1 条 P3 告警（演示系统保留，触点重启后按本地游标拉取）")
	if err := h.startTouchpoint(); err != nil {
		return err
	}
	if err := h.waitReady(30 * time.Second); err != nil {
		return err
	}
	info("触点已重新拉起并重连注册成功")

	taskBFinal, err := h.waitTaskTerminalSucceeded(40*time.Second, taskBID)
	if err != nil {
		return fmt.Errorf("任务 B 在触点重启后恢复失败: %w", err)
	}
	if err := checkTaskSucceeded(taskBFinal); err != nil {
		return err
	}
	if err := h.checkTicket(ticketB, "acknowledged", 1); err != nil {
		return fmt.Errorf("任务 B 物权重启后副作用断言失败: %w", err)
	}
	info("任务 B %s 在触点重启后重试执行成功并进入终态 succeeded/reconciled；工单 %s acknowledged/actions=1（仅一次副作用）", taskBID, ticketB)

	aprAAfter, err := h.getApproval(aprAID)
	if err != nil {
		return err
	}
	if err := h.checkPendingApproval(aprAAfter); err != nil {
		return fmt.Errorf("触点重启后待审批 A 异常: %w", err)
	}
	if int64(asNum(aprAAfter["created_at_ms"])) != createdA || int64(asNum(aprAAfter["expires_at_ms"])) != expiresA {
		return fmt.Errorf("触点重启后待审批 A 的 TTL 被改写")
	}
	aprAApproved, err := h.approve(aprAID)
	if err != nil {
		return err
	}
	if err := h.checkApprovedApproval(aprAApproved, createdA, expiresA); err != nil {
		return err
	}
	taskAFinal, err := h.waitTaskTerminalSucceeded(25*time.Second, taskAID)
	if err != nil {
		return fmt.Errorf("任务 A 批准后未成功: %w", err)
	}
	if err := checkTaskSucceeded(taskAFinal); err != nil {
		return err
	}
	if err := h.checkTicket(ticketA, "acknowledged", 1); err != nil {
		return err
	}
	if err := h.waitEventsSettled(15 * time.Second); err != nil {
		return err
	}
	verify, err := h.assertAuditValid()
	if err != nil {
		return err
	}
	st, _ := h.status()
	info("场景 2 通过：事件 last_event_seq=%v acked_cursor=%d 重复 0；任务 A/B 终态 succeeded，工单副作用各 1 次；审计 valid=%v count=%v",
		st["last_event_seq"], ackedCursorOf(st, "alerting"), verify["valid"], verify["count"])
	return nil
}

func (h *harness) scenarioBothKill() error {
	step("场景 3/3：同时强杀星核与触点（waiting_approval + 写命令在途未产生副作用 + 两者离线期间事件）")
	taskAID, ticketA, aprA, err := h.waitTaskAWaitingApproval("restart-both-approval")
	if err != nil {
		return err
	}
	aprAID := asStr(aprA["approval_id"])
	createdA := int64(asNum(aprA["created_at_ms"]))
	expiresA := int64(asNum(aprA["expires_at_ms"]))

	taskBID, ticketB, aprB, err := h.waitTaskAWaitingApproval("restart-both-inflight")
	if err != nil {
		return err
	}
	aprBID := asStr(aprB["approval_id"])
	ph := h.proxy.Arm("hold_before")
	if _, err := h.approve(aprBID); err != nil {
		return err
	}
	if err := waitChan(ph.arrived, 15*time.Second, "写命令到达 MCP 代理（转发前被扣住）"); err != nil {
		return err
	}
	if err := h.checkTicket(ticketB, "open", 0); err != nil {
		return fmt.Errorf("杀进程前不应有副作用: %w", err)
	}
	if err := h.waitTaskStepStatus(5*time.Second, taskBID, "step-3", "acked"); err != nil {
		return err
	}
	info("任务 B %s：写命令在途（被扣住未转发），工单 %s open/actions=0，step-3=acked", taskBID, ticketB)
	if err := h.waitEventsSettled(5 * time.Second); err != nil {
		return err
	}

	if err := h.killProc("touchpointd"); err != nil {
		return err
	}
	ph.Release()
	h.proxy.Arm("pass")
	if err := h.killProc("agentd"); err != nil {
		return err
	}
	if _, _, err := h.injectAlert("restart-both-offline-p3-a", 3); err != nil {
		return err
	}
	if _, _, err := h.injectAlert("restart-both-offline-p3-b", 3); err != nil {
		return err
	}
	info("星核与触点同时离线期间注入 2 条 P3 告警（演示系统保留，触点重启后拉取补发）")
	if err := h.startCore(); err != nil {
		return err
	}
	if err := h.startTouchpoint(); err != nil {
		return err
	}
	if err := h.waitReady(30 * time.Second); err != nil {
		return err
	}
	info("星核与触点已重新拉起：cold_start 结束，tp-demo 重连注册成功")

	aprAAfter, err := h.getApproval(aprAID)
	if err != nil {
		return err
	}
	if err := h.checkPendingApproval(aprAAfter); err != nil {
		return fmt.Errorf("双杀后待审批 A 异常: %w", err)
	}
	if int64(asNum(aprAAfter["created_at_ms"])) != createdA || int64(asNum(aprAAfter["expires_at_ms"])) != expiresA {
		return fmt.Errorf("双杀后待审批 A 的 TTL 被改写")
	}
	info("双杀重启后审批 A %s 仍 pending，TTL/created/expires 不变", aprAID)

	taskBFinal, err := h.waitTaskTerminal(40*time.Second, taskBID)
	if err != nil {
		return fmt.Errorf("任务 B 双杀后未进入终态: %w", err)
	}
	if err := checkTaskFailedNotExecuted(taskBFinal); err != nil {
		return fmt.Errorf("任务 B 双杀后终态不符合设计（启动扫描对账未执行→失败，不自动重试写）: %w", err)
	}
	if err := h.checkTicket(ticketB, "open", 0); err != nil {
		return fmt.Errorf("任务 B 未执行却出现副作用: %w", err)
	}
	info("任务 B %s 双杀后由启动扫描对账判定 not_executed：终态 failed（reconcile: not_executed），工单 %s open/actions=0", taskBID, ticketB)

	aprAApproved, err := h.approve(aprAID)
	if err != nil {
		return err
	}
	if err := h.checkApprovedApproval(aprAApproved, createdA, expiresA); err != nil {
		return err
	}
	taskAFinal, err := h.waitTaskTerminalSucceeded(25*time.Second, taskAID)
	if err != nil {
		return fmt.Errorf("任务 A 双杀重启并批准后未成功: %w", err)
	}
	if err := checkTaskSucceeded(taskAFinal); err != nil {
		return err
	}
	if err := h.checkTicket(ticketA, "acknowledged", 1); err != nil {
		return err
	}
	info("任务 A %s 双杀重启后批准成功：终态 succeeded/reconciled，工单 %s acknowledged/actions=1", taskAID, ticketA)

	if err := h.waitEventsSettled(15 * time.Second); err != nil {
		return err
	}
	time.Sleep(13 * time.Second)
	late, code, err := h.api("GET", "/api/tasks/"+taskBID, nil)
	if err != nil || code != 200 {
		return fmt.Errorf("复查任务 B 失败: code=%d err=%v", code, err)
	}
	if err := checkTaskFailedNotExecuted(late); err != nil {
		return fmt.Errorf("任务 B 终态在 Temporal 活动重试后发生变化: %w", err)
	}
	if err := h.checkTicket(ticketB, "open", 0); err != nil {
		return fmt.Errorf("任务 B 终态后出现迟到副作用: %w", err)
	}
	verify, err := h.assertAuditValid()
	if err != nil {
		return err
	}
	st, _ := h.status()
	info("场景 3 通过：事件 last_event_seq=%v acked_cursor=%d 重复 0；任务 A 终态 succeeded，任务 B 终态 failed 且无副作用；审计 valid=%v count=%v",
		st["last_event_seq"], ackedCursorOf(st, "alerting"), verify["valid"], verify["count"])
	return nil
}
