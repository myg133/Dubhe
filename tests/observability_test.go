package tests

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/orchestration"
	"agentos/shared/obs"
)

func TestMS09ObservabilityTraceOTLPAndAudit(t *testing.T) {
	env := startMS09Env(t, nil, true)
	alert, ticket := env.Demo.CreateAlert("MS09 trace ticket", 4, "checkout-api")
	traceID := strings.ReplaceAll(uuid.NewString(), "-", "")
	spanID := traceID[:16]
	traceparent := "00-" + traceID + "-" + spanID + "-01"
	const secret = "MS09-TRACE-INTENT-SECRET-TEXT"
	intentBody := map[string]any{
		"text":            "处置工单 " + ticket.ID + " " + secret,
		"idempotency_key": "ms09-" + traceID[:10],
		"task_hint": map[string]any{
			"skill_id": "alert-triage", "touchpoint_id": env.TPID,
			"context": map[string]any{"alert_id": alert.ID, "ticket_id": ticket.ID},
		},
	}
	intentResp, code := ms09HTTP(t, "POST", env.Base+"/hub/v1/intents", env.Tokens["alice"], traceparent, intentBody)
	if code != 200 {
		t.Fatalf("northbound intent failed: code=%d resp=%v", code, intentResp)
	}
	taskID := asStr(intentResp["task_id"])
	if taskID == "" {
		t.Fatalf("northbound intent returned empty task_id: %v", intentResp)
	}
	ms09WaitTaskStatus(t, env, taskID, orchestration.TaskWaitingApproval)
	var approval *governance.ApprovalRecord
	waitUntil(t, 10*time.Second, "pending approval for intent task", func() bool {
		recs, err := env.App.Gov.ListApprovals(governance.ApprovalPending)
		if err != nil {
			return false
		}
		for _, rec := range recs {
			if rec.TaskID == taskID {
				approval = rec
				return true
			}
		}
		return false
	})
	decResp, decCode := ms09HTTP(t, "POST", env.Base+"/hub/v1/approvals/"+approval.ApprovalID+"/decision", env.Tokens["lead"], traceparent, map[string]any{
		"args_digest": approval.ArgsDigest, "decision": "approved", "comment": "ms09 approved",
	})
	if decCode != 200 || asStr(decResp["status"]) != "approved" {
		t.Fatalf("northbound approval failed: code=%d resp=%v", decCode, decResp)
	}
	ms09WaitTaskStatus(t, env, taskID, orchestration.TaskSucceeded)
	waitUntil(t, 8*time.Second, "ticket acknowledged via northbound flow", func() bool {
		tk, ok := env.Demo.GetTicket(ticket.ID)
		return ok && tk.Status == "acknowledged" && len(tk.Actions) == 1
	})

	requiredComponents := []string{"northbound", "core.hub", "core.orchestration", "core.gateway", "touchpoint", "touchpoint.mcp", "mcp-server"}
	waitUntil(t, 10*time.Second, "trace spans across northbound/core/command/touchpoint/mcp", func() bool {
		spans := obs.Default().TraceSpans(traceID)
		have := map[string]bool{}
		for _, sp := range spans {
			have[sp.Component] = true
		}
		for _, want := range requiredComponents {
			if !have[want] {
				return false
			}
		}
		return true
	})
	spans := obs.Default().TraceSpans(traceID)
	names := map[string]bool{}
	bySpanID := map[string]obs.Span{}
	for _, sp := range spans {
		if sp.TraceID != traceID || sp.W3CTraceID != traceID || sp.SpanID == "" {
			t.Fatalf("span trace identity mismatch: %+v", sp)
		}
		if _, dup := bySpanID[sp.SpanID]; dup {
			t.Fatalf("duplicate span id %s in trace %s", sp.SpanID, traceID)
		}
		bySpanID[sp.SpanID] = sp
		names[sp.Name] = true
	}
	for _, wantName := range []string{"northbound.request", "hub.intent", "core.plan.decide", "core.step.execute", "core.command.send", "touchpoint.command", "mcp.call", "mcp.server"} {
		if !names[wantName] {
			t.Fatalf("trace %s missing span name %s; names=%v", traceID, wantName, names)
		}
	}
	for _, sp := range spans {
		if sp.ParentSpanID == "" {
			continue
		}
		if _, ok := bySpanID[sp.ParentSpanID]; ok {
			continue
		}
		if sp.Name == "northbound.request" && sp.ParentSpanID == spanID {
			continue
		}
		t.Fatalf("dangling parent span: span=%s/%s parent=%s trace=%s", sp.Component, sp.Name, sp.ParentSpanID, traceID)
	}
	findSpan := func(name string) obs.Span {
		for _, sp := range spans {
			if sp.Name == name {
				return sp
			}
		}
		t.Fatalf("trace %s missing span %s", traceID, name)
		return obs.Span{}
	}
	northSpan := findSpan("northbound.request")
	hubSpan := findSpan("hub.intent")
	planSpan := findSpan("core.plan.decide")
	stepSpan := findSpan("core.step.execute")
	cmdSpan := findSpan("core.command.send")
	tpSpan := findSpan("touchpoint.command")
	mcpCallSpan := findSpan("mcp.call")
	mcpServerSpan := findSpan("mcp.server")
	if northSpan.ParentSpanID != spanID {
		t.Fatalf("northbound.request should parent to incoming span %s, got %s", spanID, northSpan.ParentSpanID)
	}
	if hubSpan.ParentSpanID != northSpan.SpanID {
		t.Fatalf("hub.intent parent=%s want northbound.request span=%s", hubSpan.ParentSpanID, northSpan.SpanID)
	}
	if planSpan.ParentSpanID != "" {
		t.Fatalf("core.plan.decide root should not have dangling parent, got %s", planSpan.ParentSpanID)
	}
	if stepSpan.ParentSpanID != "" {
		t.Fatalf("core.step.execute root should not have dangling parent, got %s", stepSpan.ParentSpanID)
	}
	if cmdSpan.ParentSpanID != stepSpan.SpanID {
		t.Fatalf("core.command.send parent=%s want core.step.execute span=%s", cmdSpan.ParentSpanID, stepSpan.SpanID)
	}
	if tpSpan.ParentSpanID != "" {
		t.Fatalf("touchpoint.command root should not have dangling parent, got %s", tpSpan.ParentSpanID)
	}
	if mcpCallSpan.ParentSpanID != tpSpan.SpanID {
		t.Fatalf("mcp.call parent=%s want touchpoint.command span=%s", mcpCallSpan.ParentSpanID, tpSpan.SpanID)
	}
	if mcpServerSpan.ParentSpanID != mcpCallSpan.SpanID {
		t.Fatalf("mcp.server parent=%s want mcp.call span=%s", mcpServerSpan.ParentSpanID, mcpCallSpan.SpanID)
	}
	waitUntil(t, 10*time.Second, "OTLP collector receives metrics/traces/logs for trace", func() bool {
		m, tr, lg, lr, _ := env.Collector.counts()
		return m > 0 && tr > 0 && lg > 0 && lr > 0 && env.Collector.hasTrace(traceID)
	})
	requiredMetrics := []string{
		"agentos.events.received", "agentos.funnel.entered", "agentos.wakeups", "agentos.tasks.created",
		"agentos.tasks.terminal", "agentos.approvals.decided", "agentos.approval.wait_ms",
		"agentos.command.latency_ms", "agentos.audit.records", "agentos.inference.tokens",
	}
	waitUntil(t, 10*time.Second, "OTLP collector exports core metrics and span components", func() bool {
		for _, name := range requiredMetrics {
			if !env.Collector.hasMetric(name) {
				return false
			}
		}
		for _, comp := range []string{"northbound", "core.hub", "core.gateway", "touchpoint", "touchpoint.mcp", "mcp-server"} {
			if !env.Collector.hasComponent(comp) {
				return false
			}
		}
		return true
	})

	verify, err := env.App.Audit.Verify()
	if err != nil || !verify.Valid || verify.Count == 0 {
		t.Fatalf("audit chain invalid: result=%+v err=%v", verify, err)
	}
	recs, err := env.App.Audit.List(0)
	if err != nil {
		t.Fatal(err)
	}
	auditByID := map[string]audit.Record{}
	assemblyFound, commandFound, receiptFound, reconcileFound := 0, 0, 0, 0
	for _, rec := range recs {
		auditByID[rec.AuditID] = rec
		if rec.AuditID == "" || rec.Seq == 0 || rec.Principal == nil || rec.PrevHash == "" || rec.RecordHash == "" {
			t.Fatalf("audit record missing required fields: %+v", rec)
		}
		if rec.TraceID != traceID {
			continue
		}
		switch rec.EventType {
		case audit.TypeAssembly:
			if rec.ModelProfile != "" && rec.TokenUsage > 0 && rec.Principal != nil && len(rec.AssetRefs) > 0 {
				assemblyFound++
			}
		case audit.TypeCommand:
			if rec.TokenID != "" && len(rec.ActChain) > 0 && rec.ArgsDigest != "" && rec.IdempotencyKey != "" {
				commandFound++
			}
		case audit.TypeReceipt:
			if rec.ReceiptID != "" && rec.ResultDigest != "" {
				receiptFound++
			}
		case audit.TypeReconcile:
			if rec.TaskID == taskID {
				reconcileFound++
			}
		}
	}
	if assemblyFound == 0 || commandFound == 0 || receiptFound == 0 || reconcileFound == 0 {
		t.Fatalf("audit field completion missing for trace %s: assembly=%d command=%d receipt=%d reconcile=%d",
			traceID, assemblyFound, commandFound, receiptFound, reconcileFound)
	}

	snap := obs.Default().Snapshot()
	ov := snap.Overview
	if ov.EventsTotal <= 0 || ov.FunnelEntered <= 0 || ov.FunnelPassRate <= 0 || ov.Wakeups <= 0 ||
		ov.TasksCreated < 1 || ov.TasksSucceeded < 1 || ov.TaskSuccessRate <= 0 ||
		ov.ApprovalsDecided < 1 || ov.ReconcileTotal <= 0 || ov.CommandsDispatched < 1 ||
		ov.UnknownTotal != 0 || ov.AuditRecords <= 0 || ov.AuditChainValid != 1 ||
		ov.TokensTotal <= 0 || ov.Traces <= 0 || ov.Spans <= 0 {
		t.Fatalf("observability overview missing core metrics: %+v", ov)
	}
	if snap.Counters["agentos.command.latency_ms"] != nil {
		t.Fatalf("latency must be a histogram, not a counter")
	}
	histCount := func(name string) int64 {
		var total int64
		for _, series := range snap.Histograms[name] {
			total += series.Count
		}
		return total
	}
	if histCount("agentos.approval.wait_ms") <= 0 || histCount("agentos.command.latency_ms") <= 0 ||
		histCount("agentos.step.duration_ms") <= 0 || histCount("agentos.task.duration_ms") <= 0 {
		t.Fatalf("expected latency histograms populated: approval=%d command=%d step=%d task=%d",
			histCount("agentos.approval.wait_ms"), histCount("agentos.command.latency_ms"),
			histCount("agentos.step.duration_ms"), histCount("agentos.task.duration_ms"))
	}
	rawSnap, _ := json.Marshal(snap)
	if strings.Contains(string(rawSnap), secret) {
		t.Fatalf("observability snapshot leaked user text")
	}
	logRaw, err := os.ReadFile(env.LogFile)
	if err != nil || len(strings.TrimSpace(string(logRaw))) == 0 {
		t.Fatalf("structured log file missing or empty: %v", err)
	}
	if strings.Contains(string(logRaw), secret) {
		t.Fatalf("structured log leaked user text")
	}
	lines := strings.Split(strings.TrimSpace(string(logRaw)), "\n")
	foundAuditLog := false
	for _, ln := range lines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(ln), &entry); err != nil {
			t.Fatalf("structured log line is not JSON: %v line=%s", err, ln)
		}
		if asStr(entry["msg"]) == "audit_appended" && asStr(entry["trace_id"]) == traceID {
			aid := asStr(entry["audit_id"])
			if aid == "" {
				t.Fatalf("audit log entry missing audit_id: %s", ln)
			}
			if _, ok := auditByID[aid]; !ok {
				t.Fatalf("audit log audit_id %s not found in audit chain", aid)
			}
			foundAuditLog = true
		}
	}
	if !foundAuditLog {
		t.Fatalf("no structured audit log correlated by trace_id=%s in %s", traceID, env.LogFile)
	}
}

func TestMS09InvalidOutputWorkflowNoSideEffects(t *testing.T) {
	obs.Reset()
	scripted := &ms09ScriptedProvider{profile: "mock-invalid-json-v1", tokensEach: 10, invalidEach: true}
	wrapped := inference.NewWithRetry(scripted, inference.RetryOptions{MaxAttempts: 3, Backoff: 0, Timeout: time.Second})
	env := startMS09Env(t, wrapped, false)
	alert, ticket := env.Demo.CreateAlert("MS09 invalid output alert", 1, "checkout-api")
	var task *orchestration.TaskState
	waitUntil(t, 25*time.Second, "task failed with invalid output", func() bool {
		tasks, err := env.App.State.ListTasks()
		if err != nil {
			return false
		}
		for _, ts := range tasks {
			if strings.Contains(ts.IntentSummary, alert.ID) && ts.Status == orchestration.TaskFailed {
				task = ts
				return true
			}
		}
		return false
	})
	if !strings.Contains(task.Reason, "plan_failed") || !strings.Contains(task.Reason, "invalid_output") {
		t.Fatalf("invalid output failure reason unclear: %s", task.Reason)
	}
	if task.ModelProfile != "mock-invalid-json-v1" || task.TokenUsage != 30 || task.CostUsd != 0 {
		t.Fatalf("task model usage not recorded on failure: profile=%s tokens=%d cost=%f", task.ModelProfile, task.TokenUsage, task.CostUsd)
	}
	if len(task.Steps) != 0 || len(task.ReceiptIDs) != 0 {
		t.Fatalf("invalid output task must not have steps/receipts: steps=%d receipts=%d", len(task.Steps), len(task.ReceiptIDs))
	}
	if calls := scripted.calls.Load(); calls != 3 {
		t.Fatalf("expected 3 provider attempts for invalid output, got %d", calls)
	}
	tk, ok := env.Demo.GetTicket(ticket.ID)
	if !ok || tk.Status != "open" || len(tk.Actions) != 0 {
		t.Fatalf("invalid output must not cause side effects: %+v", tk)
	}
	verify, err := env.App.Audit.Verify()
	if err != nil || !verify.Valid {
		t.Fatalf("audit chain invalid after invalid output: %+v err=%v", verify, err)
	}
	recs, err := env.App.Audit.List(0)
	if err != nil {
		t.Fatal(err)
	}
	foundPlanFailed := false
	for _, rec := range recs {
		if rec.TaskID != task.TaskID {
			continue
		}
		if rec.EventType == audit.TypeCommand || rec.EventType == audit.TypeReceipt {
			t.Fatalf("invalid output must not dispatch commands or produce receipts: %+v", rec)
		}
		if rec.EventType == audit.TypeAssembly && rec.Decision == "plan_failed" {
			if rec.ModelProfile != "mock-invalid-json-v1" || rec.TokenUsage != 30 || rec.TraceID != task.TraceID || rec.Principal == nil {
				t.Fatalf("plan_failed audit missing model/token/trace/principal fields: %+v", rec)
			}
			foundPlanFailed = true
		}
	}
	if !foundPlanFailed {
		t.Fatalf("plan_failed audit record missing for task %s", task.TaskID)
	}
}
