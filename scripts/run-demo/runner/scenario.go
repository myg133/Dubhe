package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (d *demo) scenario() error {

	step("4/10 主闭环：注入告警 → 事件上行 → 漏斗 → 触发 → 任务 → 审批挂起 → 批准 → 命令 → 回执 → 对账")
	resp, _, err := d.demoAPI("POST", "/api/alerts", map[string]any{
		"title": "Checkout API 5xx 激增", "severity": 1, "service": "checkout-api",
	})
	if err != nil {
		return fmt.Errorf("inject alert: %w", err)
	}
	alert := asMap(resp["alert"])
	ticket := asMap(resp["ticket"])
	alertID, ticketID := asStr(alert["id"]), asStr(ticket["id"])
	info("注入 P1 告警：%s（%s，service=%s），生成工单 %s（open）", alertID, asStr(alert["title"]), asStr(alert["service"]), ticketID)

	task, err := d.waitTask(20*time.Second, func(t map[string]any) bool {
		return asStr(t["status"]) == "waiting_approval"
	})
	if err != nil {
		return err
	}
	taskID := asStr(task["task_id"])
	steps := asList(task["steps"])
	if len(steps) != 3 {
		return fmt.Errorf("expected 3 planned steps, got %d", len(steps))
	}
	info("任务 %s：3 个步骤（read→read→write）；step-1/step-2 只读已自动执行，step-3 写操作被治理挂起等待审批", taskID)

	tk, _, _ := d.demoAPI("GET", "/api/tickets/"+ticketID, nil)
	if asStr(tk["status"]) != "open" {
		return fmt.Errorf("ticket %s should still be open before approval, got %s", ticketID, asStr(tk["status"]))
	}
	var apr map[string]any
	if err := waitFor(10*time.Second, 100*time.Millisecond, "pending approval created", func() (bool, error) {
		approvals, _, err := d.api("GET", "/api/approvals?status=pending", nil)
		if err != nil {
			return false, nil
		}
		for _, it := range asList(approvals["approvals"]) {
			a := asMap(it)
			if asStr(a["task_id"]) == taskID {
				apr = a
				return true, nil
			}
		}
		return false, nil
	}); err != nil {
		return err
	}
	approvalID := asStr(apr["approval_id"])
	info("待审批 %s：tool=%s risk=%s required_approvals=%v args_digest=%s…", approvalID, asStr(apr["tool_name"]), asStr(apr["risk"]), apr["required_approvals"], short(asStr(apr["args_digest"])))
	info("审批摘要：%s", asStr(apr["request_summary"]))
	info("审批挂起期间工单状态 = %s（未批准的命令在触点 PEP 也不会执行）", asStr(tk["status"]))

	dec, code, err := d.apiAs("oncall-lead", []string{"approver"}, "POST", "/api/approvals/"+approvalID+"/decision", map[string]any{
		"decision": "approved", "approver": "oncall-lead", "comment": "demo: 同意确认工单",
	})
	if err != nil || code != 200 {
		return fmt.Errorf("approve failed (code=%d): %v %v", code, err, dec)
	}
	info("审批通过：approver=oncall-lead（IdP 角色 approver），审批凭证绑定 args_digest 与幂等键（Temporal 工作流从挂起恢复）")

	task, err = d.waitTask(25*time.Second, func(t map[string]any) bool {
		return asStr(t["task_id"]) == taskID && (asStr(t["status"]) == "succeeded" || asStr(t["status"]) == "failed" || asStr(t["status"]) == "canceled")
	})
	if err != nil {
		return err
	}
	if asStr(task["status"]) != "succeeded" {
		return fmt.Errorf("task ended with status=%s reason=%s", asStr(task["status"]), asStr(task["reason"]))
	}
	if !asBool(task["reconciled"]) {
		return errors.New("task succeeded but not marked reconciled")
	}
	info("任务终态：status=succeeded reconciled=true skill_ref=%s manifest=%s", short(asStr(task["skill_ref"])), manifestIDOf(task))
	for _, st := range asList(task["steps"]) {
		sm := asMap(st)
		info("  %s tool=%-22s status=%-9s decision=%-7s outcome=%-9s receipt=%s idempotent_replay=%v",
			asStr(sm["step_id"]), asStr(sm["tool_name"]), asStr(sm["status"]), asStr(sm["decision"]), asStr(sm["outcome"]), short(asStr(sm["receipt_id"])), asBool(sm["idempotent_replay"]))
	}
	tk, _, _ = d.demoAPI("GET", "/api/tickets/"+ticketID, nil)
	actions := asList(tk["actions"])
	if asStr(tk["status"]) != "acknowledged" || len(actions) != 1 {
		return fmt.Errorf("ticket after approval: status=%s actions=%d (want acknowledged/1)", asStr(tk["status"]), len(actions))
	}
	info("演示系统工单 %s：status=%s，副作用动作 %d 次（ack_ticket 经 MCP 工具执行；回执验签 + args_digest/result_digest + 幂等键绑定对账通过）", ticketID, asStr(tk["status"]), len(actions))

	step("5/10 断线续传：断开触点连接 → 断线期间注入 3 条告警 → 重连续传（不丢不重）")
	stBefore, err := d.status()
	if err != nil {
		return err
	}
	acceptedBefore := statNum(stBefore, "events_accepted")
	dupBefore := statNum(stBefore, "events_duplicate_cursor") + statNum(stBefore, "events_duplicate_dedup_key")
	cursorBefore := ackedCursorOf(stBefore, "alerting")
	tasksBefore := tasksTotal(stBefore)
	if _, code, err := d.api("POST", "/api/admin/disconnect", map[string]any{"touchpoint_id": "tp-demo"}); err != nil || code != 200 {
		return fmt.Errorf("disconnect failed: %v code=%d", err, code)
	}
	for i := 1; i <= 3; i++ {
		if _, _, err := d.demoAPI("POST", "/api/alerts", map[string]any{
			"title": fmt.Sprintf("断线期间告警 #%d", i), "severity": 3, "service": "search-api",
		}); err != nil {
			return err
		}
	}
	info("已断开 tp-demo 并注入 3 条 P3 告警（重连退避 600ms，事件在断线期间写入触点本地未确认队列）")
	if err := waitFor(20*time.Second, 150*time.Millisecond, "touchpoint reconnected and resumed 3 events", func() (bool, error) {
		st, err := d.status()
		if err != nil {
			return false, nil
		}
		if statNum(st, "events_accepted") < acceptedBefore+3 {
			return false, nil
		}
		if ackedCursorOf(st, "alerting") < cursorBefore+3 {
			return false, nil
		}
		gw := asMap(st["gateway"])
		for _, c := range asList(gw["connections"]) {
			cm := asMap(c)
			if asStr(cm["touchpoint_id"]) == "tp-demo" && asStr(cm["state"]) == "active" {
				return true, nil
			}
		}
		return false, nil
	}); err != nil {
		return err
	}
	stAfter, _ := d.status()
	acceptedAfter := statNum(stAfter, "events_accepted")
	dupAfter := statNum(stAfter, "events_duplicate_cursor") + statNum(stAfter, "events_duplicate_dedup_key")
	cursorAfter := ackedCursorOf(stAfter, "alerting")
	if acceptedAfter != acceptedBefore+3 || dupAfter != dupBefore || cursorAfter != cursorBefore+3 {
		return fmt.Errorf("resume check failed: accepted %d→%d dup %d→%d cursor %d→%d", acceptedBefore, acceptedAfter, dupBefore, dupAfter, cursorBefore, cursorAfter)
	}
	if tasksTotal(stAfter) != tasksBefore {
		return fmt.Errorf("resume generated unexpected tasks: %d → %d", tasksBefore, tasksTotal(stAfter))
	}
	info("断线续传结果：acked_cursor %d → %d，events_accepted +%d，重复 +%d，丢失 0，新增任务 0（P3 告警触发策略不匹配）", cursorBefore, cursorAfter, acceptedAfter-acceptedBefore, dupAfter-dupBefore)

	step("6/10 去重：请求触点按游标重放已发事件 → 星核按 (source,cursor) + dedup_key 丢弃重复")
	totalProduced := cursorAfter
	beforeReplay, _ := d.status()
	dupCurBefore := statNum(beforeReplay, "events_duplicate_cursor")
	tasksBeforeReplay := tasksTotal(beforeReplay)
	replayResp, code, err := d.api("POST", "/api/admin/replay", map[string]any{
		"touchpoint_id": "tp-demo", "source": "alerting", "from_cursor": 1, "to_cursor": totalProduced, "actor": "demo-operator",
	})
	if err != nil || code != 200 {
		return fmt.Errorf("replay command failed (code=%d): %v %v", code, err, replayResp)
	}
	if asStr(replayResp["outcome"]) != "succeeded" {
		return fmt.Errorf("replay receipt outcome=%s reason=%s", asStr(replayResp["outcome"]), asStr(replayResp["reason"]))
	}
	info("重放命令回执：%s  result=%s", short(asStr(replayResp["receipt_id"])), asStr(replayResp["result_json"]))
	if err := waitFor(10*time.Second, 100*time.Millisecond, "replayed events deduplicated", func() (bool, error) {
		st, err := d.status()
		if err != nil {
			return false, nil
		}
		return statNum(st, "events_duplicate_cursor") >= dupCurBefore+totalProduced && tasksTotal(st) == tasksBeforeReplay, nil
	}); err != nil {
		return err
	}
	afterReplay, _ := d.status()
	info("重放 %d 条重复事件：duplicate_cursor +%d，新增任务 0，events_accepted 不变（%d）——重放复用 cursor 与 dedup_key，幂等消费", totalProduced, statNum(afterReplay, "events_duplicate_cursor")-dupCurBefore, statNum(afterReplay, "events_accepted"))

	step("7/10 信用背压：暂停漏斗消费者制造积压 → 星核收紧 credit → 触点暂停发送 → 恢复后全部送达")
	if _, code, err := d.api("POST", "/api/admin/consumers/consumer_funnel/pause", nil); err != nil || code != 200 {
		return fmt.Errorf("pause consumer failed: %v code=%d", err, code)
	}

	const burstCount = 24
	cursorBeforeBurst := ackedCursorOf(afterReplay, "alerting")
	producedTotal := cursorBeforeBurst + burstCount
	for i := 1; i <= burstCount; i++ {
		if _, _, err := d.demoAPI("POST", "/api/alerts", map[string]any{
			"title": fmt.Sprintf("背压演示告警 #%d", i), "severity": 3, "service": "gateway",
		}); err != nil {
			return err
		}
	}
	var pausedStatus map[string]any
	if err := waitFor(12*time.Second, 100*time.Millisecond, "credit tightened to pause", func() (bool, error) {
		st, err := d.status()
		if err != nil {
			return false, nil
		}
		gw := asMap(st["gateway"])
		if asStr(gw["credit_action"]) == "pause" && asNum(gw["credit"]) == 0 && asNum(gw["backlog"]) >= 4 {
			pausedStatus = st
			return true, nil
		}
		return false, nil
	}); err != nil {
		return err
	}
	ackedAtPause := ackedCursorOf(pausedStatus, "alerting")
	if ackedAtPause >= producedTotal {
		return fmt.Errorf("backpressure did not slow touchpoint: acked %d of %d", ackedAtPause, producedTotal)
	}
	pausedGW := asMap(pausedStatus["gateway"])
	info("注入 %d 条告警后：backlog=%v，credit=%v，action=%s；已确认游标 %d / 已产生事件 %d → 触点减速/暂停，剩余 %d 条留在触点本地未确认队列",
		burstCount, pausedGW["backlog"], pausedGW["credit"], asStr(pausedGW["credit_action"]), ackedAtPause, producedTotal, producedTotal-ackedAtPause)
	if _, code, err := d.api("POST", "/api/admin/consumers/consumer_funnel/resume", nil); err != nil || code != 200 {
		return fmt.Errorf("resume consumer failed: %v code=%d", err, code)
	}
	if err := waitFor(20*time.Second, 100*time.Millisecond, "backlog drained and credits restored", func() (bool, error) {
		st, err := d.status()
		if err != nil {
			return false, nil
		}
		gw := asMap(st["gateway"])
		return ackedCursorOf(st, "alerting") == producedTotal && asNum(gw["backlog"]) == 0 && asStr(gw["credit_action"]) == "normal", nil
	}); err != nil {
		return err
	}
	stDrained, _ := d.status()
	if tasksTotal(stDrained) != tasksBeforeReplay {
		return fmt.Errorf("backpressure burst created unexpected tasks: %d → %d", tasksBeforeReplay, tasksTotal(stDrained))
	}
	info("恢复消费者后：backlog=0，credit_action=normal，acked_cursor=%d（%d 条全部送达），新增任务 0", ackedCursorOf(stDrained, "alerting"), burstCount)

	step("8/10 急停：在途任务挂起审批时触发全局急停 → 任务取消、审批中止、新事件被阻断、不下发任何命令")
	if _, _, err := d.demoAPI("POST", "/api/alerts", map[string]any{
		"title": "急停演示 P1 告警", "severity": 1, "service": "payments",
	}); err != nil {
		return err
	}
	estopTask, err := d.waitTask(20*time.Second, func(t map[string]any) bool {
		return asStr(t["status"]) == "waiting_approval"
	})
	if err != nil {
		return err
	}
	estopTaskID := asStr(estopTask["task_id"])
	estopApprovalID := ""
	if err := waitFor(10*time.Second, 100*time.Millisecond, "estop task pending approval created", func() (bool, error) {
		approvals, _, err := d.api("GET", "/api/approvals?status=pending", nil)
		if err != nil {
			return false, nil
		}
		for _, it := range asList(approvals["approvals"]) {
			a := asMap(it)
			if asStr(a["task_id"]) == estopTaskID {
				estopApprovalID = asStr(a["approval_id"])
				return true, nil
			}
		}
		return false, nil
	}); err != nil {
		return err
	}
	stE, _ := d.status()
	ticketOfEstopTask := ""

	if st := asMap(estopTask); st != nil {
		for _, s := range asList(estopTask["steps"]) {
			params := asMap(asMap(s)["params"])
			if tid := asStr(params["ticket_id"]); tid != "" && asStr(asMap(s)["tool_name"]) == "alerting.ack_ticket" {
				ticketOfEstopTask = tid
			}
		}
	}
	estopResp, code, err := d.api("POST", "/api/admin/estop", map[string]any{
		"scope": "global", "actor": "demo-operator", "reason": "演示全局急停",
	})
	if err != nil || code != 200 {
		return fmt.Errorf("estop failed: %v code=%d", err, code)
	}
	info("全局急停已触发（signaled_tasks=%v）；任务 %s 处于 waiting_approval", estopResp["signaled_tasks"], estopTaskID)
	if err := waitFor(8*time.Second, 100*time.Millisecond, "task canceled by estop", func() (bool, error) {
		t, _, err := d.api("GET", "/api/tasks/"+estopTaskID, nil)
		if err != nil {
			return false, nil
		}
		return asStr(t["status"]) == "canceled", nil
	}); err != nil {
		return err
	}

	decResp, decCode, _ := d.apiAs("oncall-lead", []string{"approver"}, "POST", "/api/approvals/"+estopApprovalID+"/decision", map[string]any{
		"decision": "approved", "approver": "oncall-lead", "comment": "estop demo: late approval attempt",
	})
	if decCode == 200 {

		info("注意：迟到批准返回 200（final=%v），由治理关口兜底拦截", decResp["final"])
	} else {
		info("急停后对已取消审批点击批准：被拒绝（HTTP %d：%s）", decCode, short(asStr(decResp["message"])))
	}
	if ticketOfEstopTask != "" {
		tk, _, _ := d.demoAPI("GET", "/api/tickets/"+ticketOfEstopTask, nil)
		if len(asList(tk["actions"])) != 0 {
			return fmt.Errorf("estop task ticket %s had side effects: %v", ticketOfEstopTask, tk["actions"])
		}
	}
	estopTask, _, _ = d.api("GET", "/api/tasks/"+estopTaskID, nil)
	if asStr(estopTask["status"]) != "canceled" {
		return fmt.Errorf("estop task status=%s reason=%s, want canceled", asStr(estopTask["status"]), asStr(estopTask["reason"]))
	}
	info("在途任务 %s：status=%s（reason=%s），工单 %s 未被确认（副作用 0 次）", estopTaskID, asStr(estopTask["status"]), asStr(estopTask["reason"]), ticketOfEstopTask)

	estopBlockedBefore := funnelNum(stE, "estop_blocked")
	respNew, _, err := d.demoAPI("POST", "/api/alerts", map[string]any{
		"title": "急停期间新告警（应被阻断）", "severity": 1, "service": "payments",
	})
	if err != nil {
		return err
	}
	blockedTicket := asStr(asMap(respNew["ticket"])["id"])
	time.Sleep(1200 * time.Millisecond)
	stAfterEstop, _ := d.status()
	if tasksTotal(stAfterEstop) != tasksTotal(stE) {
		return fmt.Errorf("estop did not block new trigger: tasks %d → %d", tasksTotal(stE), tasksTotal(stAfterEstop))
	}
	if funnelNum(stAfterEstop, "estop_blocked") <= estopBlockedBefore {
		return fmt.Errorf("estop_blocked counter did not increase")
	}
	tkb, _, _ := d.demoAPI("GET", "/api/tickets/"+blockedTicket, nil)
	if len(asList(tkb["actions"])) != 0 {
		return fmt.Errorf("estop-blocked ticket %s has side effects", blockedTicket)
	}
	info("急停期间注入 P1 告警：触发被阻断（funnel.estop_blocked +1），任务总数不变（%d），新工单 %s 保持 open、副作用 0", tasksTotal(stAfterEstop), blockedTicket)
	if _, code, err := d.api("POST", "/api/admin/estop/release", map[string]any{"scope": "global", "actor": "demo-operator"}); err != nil || code != 200 {
		return fmt.Errorf("estop release failed: %v code=%d", err, code)
	}
	info("急停已解除")

	step("9/10 北向意图、全链路 trace（北向→星核→Command→触点→MCP）、核心指标与 OTLP 导出")
	traceID, err := d.northboundTrace()
	if err != nil {
		return err
	}
	info("北向意图任务完成：trace_id=%s（traceparent 全链路透传）", traceID)
	requiredSpans := []struct{ service, component string }{
		{"agentos-core", "northbound"},
		{"agentos-core", "core.hub"},
		{"agentos-core", "core.orchestration"},
		{"agentos-core", "core.gateway"},
		{"agentos-touchpoint", "touchpoint"},
		{"agentos-touchpoint", "touchpoint.mcp"},
		{"agentos-mcp-server", "mcp-server"},
	}
	for _, rs := range requiredSpans {
		if !waitCollectorSpan(d.collector, traceID, rs.service, rs.component, 8*time.Second) {
			return fmt.Errorf("trace %s missing span service=%s component=%s", traceID, rs.service, rs.component)
		}
	}
	spans := d.collector.traceSpans(traceID)
	seenSpan := map[string]bool{}
	spanSummary := []string{}
	for _, sp := range spans {
		key := sp.Service + "/" + sp.Component + "/" + sp.Name
		if !seenSpan[key] {
			seenSpan[key] = true
			spanSummary = append(spanSummary, key)
		}
	}
	info("全链路 trace 贯通：trace_id=%s spans=%d %v", traceID, len(spans), spanSummary)
	if err := waitFor(10*time.Second, 120*time.Millisecond, "OTLP collector received metrics/traces/logs", func() (bool, error) {
		s := d.collector.summary()
		return asNum(s["metrics_requests"]) > 0 && asNum(s["traces_requests"]) > 0 && asNum(s["logs_requests"]) > 0 && asNum(s["span_count"]) >= float64(len(requiredSpans)), nil
	}); err != nil {
		return err
	}
	cs := d.collector.summary()
	info("本地 OTLP collector 收到导出：metrics_requests=%v traces_requests=%v logs_requests=%v log_records=%v spans=%v services=%v metric_names=%v",
		cs["metrics_requests"], cs["traces_requests"], cs["logs_requests"], cs["log_records"], cs["span_count"], cs["services"], cs["metric_names"])
	if _, _, verr := d.api("GET", "/api/audit/verify", nil); verr != nil {
		return fmt.Errorf("audit verify before observability snapshot failed: %w", verr)
	}
	obsSnap, code, err := d.api("GET", "/api/observability", nil)
	if err != nil || code != 200 {
		return fmt.Errorf("fetch observability snapshot failed (code=%d): %v", code, err)
	}
	ov := asMap(obsSnap["overview"])
	hists := asMap(obsSnap["histograms"])
	approvalWait := asMap(asMap(hists["agentos.approval.wait_ms"]))
	approvalWaitCount := 0.0
	for _, series := range approvalWait {
		approvalWaitCount += asNum(asMap(series)["count"])
	}
	if asNum(ov["events_total"]) <= 0 || asNum(ov["funnel_entered"]) <= 0 || asNum(ov["funnel_pass_rate"]) <= 0 ||
		asNum(ov["wakeups"]) <= 0 || asNum(ov["tasks_created"]) < 2 || asNum(ov["task_success_rate"]) <= 0 ||
		asNum(ov["approvals_decided"]) < 2 || asNum(ov["reconcile_total"]) <= 0 || approvalWaitCount <= 0 ||
		asNum(ov["audit_records"]) <= 0 || asNum(ov["audit_chain_valid"]) != 1 || asNum(ov["tokens_total"]) <= 0 ||
		asNum(ov["traces"]) <= 0 || asNum(ov["spans"]) <= 0 {
		return fmt.Errorf("observability overview missing core metrics: %v", ov)
	}
	info("核心指标：事件量=%v 漏斗进入=%v 通过率=%.1f%% 唤醒=%v 任务创建=%v 任务成功=%v 成功率=%.1f%% 审批决定=%v 审批平均耗时=%.2fms 审批P95=%.2fms 对账=%v unknown=%v 命令P99=%.2fms 步骤P99=%.2fms 任务P99=%.2fms 审计记录=%v 审计链valid=%v tokens=%v cost=%.6f traces=%v spans=%v",
		ov["events_total"], ov["funnel_entered"], asNum(ov["funnel_pass_rate"])*100, ov["wakeups"], ov["tasks_created"],
		ov["tasks_succeeded"], asNum(ov["task_success_rate"])*100, ov["approvals_decided"], asNum(ov["approval_wait_ms_avg"]),
		asNum(ov["approval_wait_ms_p95"]), ov["reconcile_total"], ov["unknown_total"], asNum(ov["command_latency_p99_ms"]),
		asNum(ov["step_latency_p99_ms"]), asNum(ov["task_latency_p99_ms"]), ov["audit_records"], ov["audit_chain_valid"],
		ov["tokens_total"], asNum(ov["cost_usd_total"]), ov["traces"], ov["spans"])
	for _, lf := range []string{"observability-core.jsonl", "observability-touchpoint.jsonl", "observability-mcp.jsonl"} {
		path := filepath.Join(d.runDir, "logs", lf)
		raw, rerr := os.ReadFile(path)
		if rerr != nil || len(strings.TrimSpace(string(raw))) == 0 {
			return fmt.Errorf("structured log file missing or empty: %s (%v)", path, rerr)
		}
		for _, ln := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var entry map[string]any
			if jerr := json.Unmarshal([]byte(ln), &entry); jerr != nil {
				return fmt.Errorf("structured log %s has non-JSON line: %v", path, jerr)
			}
			if asStr(entry["msg"]) == "" || asStr(entry["component"]) == "" {
				return fmt.Errorf("structured log %s missing msg/component: %s", path, short(ln))
			}
		}
	}
	info("结构化日志导出（JSON Lines）：observability-core.jsonl / observability-touchpoint.jsonl / observability-mcp.jsonl")

	step("10/10 审计哈希链校验、审计补齐字段抽查与收尾")
	verify, _, err := d.api("GET", "/api/audit/verify", nil)
	if err != nil {
		return err
	}
	if !asBool(verify["valid"]) {
		return fmt.Errorf("audit chain invalid: %v", verify)
	}
	auditRec, _, err := d.api("GET", "/api/audit?limit=500", nil)
	if err != nil {
		return err
	}
	typeCount := map[string]int{}
	assemblyWithModel := 0
	commandWithTrace := 0
	auditIDCount := 0
	principalCount := 0
	total := 0
	for _, r := range asList(auditRec["records"]) {
		rm := asMap(r)
		et := asStr(rm["event_type"])
		typeCount[et]++
		total++
		if asStr(rm["audit_id"]) != "" {
			auditIDCount++
		}
		if len(asMap(rm["principal"])) > 0 {
			principalCount++
		}
		if et == "assembly" && asStr(rm["model_profile"]) != "" && asNum(rm["token_usage"]) > 0 {
			assemblyWithModel++
		}
		if et == "command" && asStr(rm["trace_id"]) != "" {
			commandWithTrace++
		}
	}
	if assemblyWithModel == 0 {
		return fmt.Errorf("audit records missing assembly model_profile/token_usage fields")
	}
	if commandWithTrace == 0 {
		return fmt.Errorf("audit records missing command trace_id fields")
	}
	if auditIDCount != total || principalCount == 0 {
		return fmt.Errorf("audit records missing audit_id/principal fields: audit_id=%d/%d principal=%d", auditIDCount, total, principalCount)
	}
	info("审计补齐字段抽查：records=%d audit_id=%d/%d principal=%d assembly(model_profile+token_usage)=%d command(trace_id)=%d", total, auditIDCount, total, principalCount, assemblyWithModel, commandWithTrace)
	info("审计哈希链校验：valid=%v records=%v；记录类型分布=%v", verify["valid"], verify["count"], typeCount)
	info("本次运行目录（每次隔离）：%s", d.runDir)
	info("日志目录：%s（agentd.log / touchpointd.log / demo-system.log / mcp-server.log / temporal.log）", filepath.Join(d.runDir, "logs"))
	return nil
}
