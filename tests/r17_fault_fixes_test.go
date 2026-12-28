package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/certmonitor"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/retention"
	"agentos/core/store"
	"agentos/shared/identity"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func r17Ptr(v int32) *int32 { return &v }

func TestR17CertMonitorThresholdsAndDedup(t *testing.T) {
	dir := t.TempDir()
	ca, err := identity.NewLocalCA("r17-ca", "agentos.local")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 28, 2, 0, 0, 0, time.UTC)
	ca.Now = func() time.Time { return now }
	okCert, err := ca.IssueTouchpoint("tp-ok", "it-ops", "dept-private", 90*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	warnCert, err := ca.IssueTouchpoint("tp-warn", "it-ops", "dept-private", 5*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ca.Now = func() time.Time { return now.Add(-40 * 24 * time.Hour) }
	expiredCert, err := ca.IssueTouchpoint("tp-expired", "it-ops", "dept-private", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ca.Now = func() time.Time { return now }
	write := func(name string, ic *identity.IssuedCert) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, ic.CertPEM, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	okPath := write("ok.crt", okCert)
	warnPath := write("warn.crt", warnCert)
	expiredPath := write("expired.crt", expiredCert)
	missingPath := filepath.Join(dir, "missing.crt")
	targets := []config.CertTarget{
		{Name: "ok", Role: "ca", Path: okPath},
		{Name: "warn", Role: "southbound", Path: warnPath},
		{Name: "expired", Role: "northbound", Path: expiredPath},
		{Name: "missing", Role: "touchpoint_client", Path: missingPath},
	}
	alerts := []certmonitor.Alert{}
	mon := certmonitor.New(config.CertMonitorConfig{Enabled: true, WarnDays: 30, CheckIntervalMs: 1000}, targets, func(a certmonitor.Alert) {
		alerts = append(alerts, a)
	}, func() time.Time { return now })
	rep := mon.RunOnce()
	if len(rep.Certs) != 4 {
		t.Fatalf("certs=%d", len(rep.Certs))
	}
	if rep.Certs[0].Status != "ok" || rep.Certs[1].Status != "warning" || rep.Certs[2].Status != "expired" || rep.Certs[3].Status != "error" {
		t.Fatalf("statuses unexpected: %+v", rep.Certs)
	}
	if rep.Certs[1].DaysRemaining != 5 || rep.Certs[2].Serial == "" {
		t.Fatalf("cert fields unexpected: %+v", rep.Certs)
	}
	if len(alerts) != 3 {
		t.Fatalf("alerts=%d want 3: %+v", len(alerts), alerts)
	}
	byName := map[string]certmonitor.Alert{}
	for _, a := range alerts {
		byName[a.Name] = a
	}
	if byName["warn"].Severity != "warning" || byName["expired"].Severity != "critical" || byName["missing"].Status != "error" {
		t.Fatalf("alert fields unexpected: %+v", byName)
	}
	mon.RunOnce()
	if len(alerts) != 3 {
		t.Fatalf("same-day rerun must not re-emit alerts, got %d", len(alerts))
	}
	now = now.Add(24 * time.Hour)
	mon.RunOnce()
	if len(alerts) != 6 {
		t.Fatalf("next-day rerun must emit daily reminders, got %d", len(alerts))
	}
	if len(mon.Report().Certs) != 4 {
		t.Fatalf("report snapshot lost certs")
	}
}

func TestR17CertMonitorAppAlertPipelineAuditEvent(t *testing.T) {
	dir := t.TempDir()
	ca, err := identity.NewLocalCA("r17-app-ca", "agentos.local")
	if err != nil {
		t.Fatal(err)
	}
	ca.Now = func() time.Time { return time.Now().Add(-120 * 24 * time.Hour) }
	expCert, err := ca.IssueTouchpoint("tp-exp", "it-ops", "dept-private", 125*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ca.Now = nil
	expPath := filepath.Join(dir, "expiring.crt")
	if err := os.WriteFile(expPath, expCert.CertPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	cfg.Security.CertMonitor = config.CertMonitorConfig{
		Enabled: true, WarnDays: 30, CheckIntervalMs: 60000,
		Certs: []config.CertTarget{{Name: "expiring-test", Role: "test", Path: expPath}},
	}
	a, _ := startCore(t, cfg)
	if a.CertMonitor == nil {
		t.Fatalf("cert monitor not started")
	}
	if a.Funnel.Snapshot()[funnel.KeyCertExpiryWarning] < 1 {
		t.Fatalf("funnel counter missing: %v", a.Funnel.Snapshot())
	}
	gs := a.GovernanceStatus()
	alerts, _ := gs["governance_alerts"].([]map[string]any)
	foundAlert := false
	for _, al := range alerts {
		if al["kind"] == "certificate" && al["subject"] == "expiring-test" && al["severity"] == "warning" {
			foundAlert = true
		}
	}
	if !foundAlert {
		t.Fatalf("governance status missing certificate alert: %v", gs)
	}
	recs, err := a.Audit.List(0)
	if err != nil {
		t.Fatal(err)
	}
	auditHit := false
	for _, rec := range recs {
		if rec.Decision == "cert_expiry_warning" && strings.Contains(rec.Detail, "name=expiring-test") && rec.RequesterID == "system:cert-monitor" {
			auditHit = true
		}
	}
	if !auditHit {
		t.Fatalf("cert_expiry_warning audit record missing")
	}
	stored, err := a.Store.ReadEventsAfter(0, 500)
	if err != nil {
		t.Fatal(err)
	}
	eventHit := false
	for _, rec := range stored {
		ev, eerr := rec.EventPB()
		if eerr != nil {
			continue
		}
		if ev.Source == "core-governance" && ev.EventType == "governance.cert_expiry" {
			payload := funnel.EventPayload(ev)
			if payload["subject"] == "expiring-test" && payload["kind"] == "certificate" {
				eventHit = true
			}
		}
	}
	if !eventHit {
		t.Fatalf("governance.cert_expiry event missing")
	}
	if verify, verr := a.Audit.Verify(); verr != nil || !verify.Valid {
		t.Fatalf("audit chain invalid after cert alert: %+v err=%v", verify, verr)
	}
}

func TestR17RetentionDryRunAndCleanup(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Retention = config.RetentionConfig{
		EventRetentionDays: 1, TaskRetentionDays: 1, ApprovalRetentionDays: 1,
		ReceiptRetentionDays: 1, IdempotencyRetentionDays: 1, UnknownRetentionDays: 1,
		AuditHotRetentionDays: 1,
	}
	cfg.ApplyDefaults()
	st, err := store.Open(filepath.Join(cfg.DataDir, "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Now()
	old := now.Add(-48 * time.Hour)
	au := audit.New(st)
	au.SetClock(func() time.Time { return old })
	if _, err := au.Append(audit.Record{EventType: audit.TypeAdmin, Decision: "old_audit", Detail: "old"}); err != nil {
		t.Fatal(err)
	}
	au.SetClock(time.Now)
	if _, err := au.Append(audit.Record{EventType: audit.TypeAdmin, Decision: "fresh_audit", Detail: "fresh"}); err != nil {
		t.Fatal(err)
	}
	evOld := &pb.Event{
		EventId: "evt-r17-old", TouchpointId: "tp-r17", Source: "src-r17", SchemaId: "src.e", SchemaVersion: "1",
		Cursor: 1, DedupKey: "dk-r17-old", Priority: pb.Event_NORMAL, Sensitivity: "S1",
		OccurredAtMs: old.UnixMilli(), Payload: []byte(`{"id":"old"}`), TraceId: "t1", EntityId: "e1", EventType: "src.created",
	}
	r1, err := st.AppendEvent(evOld, old.UnixMilli(), 60000)
	if err != nil || r1.Duplicate {
		t.Fatalf("append old event: %+v %v", r1, err)
	}
	if err := st.SetConsumerCursor("consumer_funnel", r1.Record.Seq); err != nil {
		t.Fatal(err)
	}
	oldReceipt := &pb.Receipt{ReceiptId: "rcpt-r17-old", IdempotencyKey: "idem-r17-old", TaskId: "task-r17-old", Decision: "allowed", Outcome: "succeeded", FinishedAtMs: old.UnixMilli()}
	rawReceipt, _ := store.MarshalProto(oldReceipt)
	kp, _ := sign.GenerateKeyPair()
	gov := governance.New(cfg, kp, st, au, registry.New())
	req := &governance.ApprovalRequirement{ToolName: "svc.write_item", ArgsDigest: "sha256:a", IdempotencyKey: "idem-r17-apr", SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "old", Rollback: "revert"}
	gov.SetClock(func() time.Time { return old })
	apOld, err := gov.CreateApproval("task-r17-clean", "run-1", "step-1", "tp-r17", "requester", "it-ops", "p@v1", "trace-clean", req)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := gov.DecideApproval(apOld.ApprovalID, "rejected", "approver-a", "old reject"); err != nil {
		t.Fatal(err)
	}
	state := orchestration.NewStateStore(st)
	oldTask := &orchestration.TaskState{
		TaskID: "task-r17-old", RunID: "run-1", WorkflowID: "wf-r17-old", Status: orchestration.TaskSucceeded,
		TriggerID: "trg", PolicyVersion: "p@v1", DeptID: "it-ops", Requester: "requester",
		RequesterScope: []string{"svc.read"}, MaxSensitivity: "S1", IntentSummary: "retention old",
		TraceID: "trace-r17-old", Budget: cfg.Budgets.Default,
		ApprovalIDs: []string{}, ReceiptIDs: []string{}, Steps: []*orchestration.StepState{},
		CreatedAtMs: old.UnixMilli(), UpdatedAtMs: old.UnixMilli(), FinishedAtMs: old.UnixMilli(),
	}
	if err := state.CreateTask(oldTask); err != nil {
		t.Fatal(err)
	}
	if err := st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BReceipts)).Put([]byte("idem-r17-old"), rawReceipt)
	}); err != nil {
		t.Fatal(err)
	}
	auditBefore, _ := au.List(0)
	dry, err := retention.CleanupWithOptions(cfg, st, au, now.UnixMilli(), true)
	if err != nil {
		t.Fatal(err)
	}
	if !dry.DryRun || dry.EventsDeleted != 1 || dry.EventSrcDeleted != 1 || dry.ReceiptsDeleted != 1 ||
		dry.ApprovalsDeleted != 1 || dry.TasksArchived != 1 || dry.AuditArchived != 1 {
		t.Fatalf("dry-run stats unexpected: %+v", dry)
	}
	if _, ok, _ := state.GetTask("task-r17-old"); !ok {
		t.Fatalf("dry-run must not delete task")
	}
	if _, ok, _ := gov.GetApproval(apOld.ApprovalID); !ok {
		t.Fatalf("dry-run must not delete approval")
	}
	if rec, _ := st.LookupBySourceCursor("src-r17", 1); rec == nil {
		t.Fatalf("dry-run must not delete event")
	}
	if _, ok, _ := state.GetUnknown("task-r17-old", "run-1", "step-1"); ok {
		t.Fatalf("no unknown expected")
	}
	auditAfterDry, _ := au.List(0)
	if len(auditAfterDry) != len(auditBefore) {
		t.Fatalf("dry-run must not append audit: before=%d after=%d", len(auditBefore), len(auditAfterDry))
	}
	var coldBefore uint64
	_ = st.View(func(tx *store.Tx) error {
		coldBefore = store.DecodeBE64(tx.Bucket([]byte(store.BAuditMeta)).Get([]byte("cold_before_seq")))
		return nil
	})
	if coldBefore != 0 {
		t.Fatalf("dry-run must not move audit cold cursor: %d", coldBefore)
	}
	real, err := retention.CleanupWithOptions(cfg, st, au, now.UnixMilli(), false)
	if err != nil {
		t.Fatal(err)
	}
	if real.DryRun || real.EventsDeleted != 1 || real.EventSrcDeleted != 1 || real.ReceiptsDeleted != 1 ||
		real.ApprovalsDeleted != 1 || real.TasksArchived != 1 || real.AuditArchived != 1 || real.AuditColdSeq == 0 {
		t.Fatalf("real cleanup stats unexpected: %+v", real)
	}
	if _, ok, _ := state.GetTask("task-r17-old"); ok {
		t.Fatalf("real cleanup must archive old task")
	}
	if _, ok, _ := gov.GetApproval(apOld.ApprovalID); ok {
		t.Fatalf("real cleanup must delete old approval")
	}
	auditAfterReal, _ := au.List(0)
	retentionAudits := 0
	for _, rec := range auditAfterReal {
		if rec.Decision == "retention_cleanup" {
			retentionAudits++
		}
	}
	if retentionAudits != 1 {
		t.Fatalf("real cleanup audit records=%d want 1", retentionAudits)
	}
	if verify, verr := au.Verify(); verr != nil || !verify.Valid {
		t.Fatalf("audit chain invalid after retention cleanup: %+v err=%v", verify, verr)
	}
}

func TestR17WakeupAlertsStopAndRestart(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Triggers[0].WakeupQuotaPerMin = 1000
	cfg.Triggers[0].WakeupTotalLimit = r17Ptr(5)
	cfg.Triggers[0].Budget.MaxWakeups = 1000
	cfg.Triggers[0].WakeupExhaustedMode = "stop"
	cfg.Budgets.WakeupWarnPercent = 80
	cfg.ApplyDefaults()
	a, starter := startCore(t, cfg)
	ev := &pb.Event{
		EventId: "evt-r17-wake", TouchpointId: "tp-fake", Source: "src", SchemaId: "src.e", SchemaVersion: "1",
		Cursor: 1, Priority: pb.Event_HIGH, Sensitivity: "S1", OccurredAtMs: time.Now().UnixMilli(),
		Payload: []byte(`{"id":"a1"}`), TraceId: "trace-r17-wake", EntityId: "e1", EventType: "src.created",
	}
	payload := map[string]any{"id": "a1"}
	for i := 0; i < 4; i++ {
		ok, taskID, _, err := a.Triggers.OnCandidate(context.Background(), ev, payload)
		if err != nil || !ok || taskID == "" {
			t.Fatalf("wakeup %d failed: ok=%v task=%q err=%v", i+1, ok, taskID, err)
		}
		if i < 3 && a.Funnel.Snapshot()[funnel.KeyWakeupLimitWarning] != 0 {
			t.Fatalf("warning emitted too early at %d", i+1)
		}
	}
	if a.Funnel.Snapshot()[funnel.KeyWakeupLimitWarning] < 1 {
		t.Fatalf("80%% warning missing: %v", a.Funnel.Snapshot())
	}
	gs := a.GovernanceStatus()
	if !r17HasAlert(gs, "wakeup_limit", "warning", "trg-src") {
		t.Fatalf("governance status warning missing: %v", gs)
	}
	ok, _, _, err := a.Triggers.OnCandidate(context.Background(), ev, payload)
	if err != nil || !ok {
		t.Fatalf("5th wakeup should reach limit: ok=%v err=%v", ok, err)
	}
	if a.Funnel.Snapshot()[funnel.KeyWakeupLimitExhausted] < 1 {
		t.Fatalf("exhausted counter missing at limit: %v", a.Funnel.Snapshot())
	}
	if !r17HasAlert(a.GovernanceStatus(), "wakeup_limit", "exhausted", "trg-src") {
		t.Fatalf("governance status exhausted missing")
	}
	ok, _, _, err = a.Triggers.OnCandidate(context.Background(), ev, payload)
	if err != nil || ok {
		t.Fatalf("6th wakeup must be blocked in stop mode: ok=%v err=%v", ok, err)
	}
	if starter.Count() != 5 {
		t.Fatalf("starter count=%d want 5", starter.Count())
	}
	if a.Funnel.Snapshot()[funnel.KeyWakeupLimitExhausted] != 1 {
		t.Fatalf("same-day exhausted alert must be deduped, got %v", a.Funnel.Snapshot())
	}
	audits, _ := a.Audit.List(0)
	warnAudits, exhaustAudits := 0, 0
	for _, rec := range audits {
		if rec.Decision == "wakeup_limit_warning" {
			warnAudits++
		}
		if rec.Decision == "wakeup_limit_exhausted" {
			exhaustAudits++
		}
	}
	if warnAudits != 1 || exhaustAudits != 1 {
		t.Fatalf("wakeup alert audits warn=%d exhausted=%d want 1/1", warnAudits, exhaustAudits)
	}
	events, _ := a.Store.ReadEventsAfter(0, 500)
	govEvents := 0
	for _, rec := range events {
		evp, eerr := rec.EventPB()
		if eerr == nil && evp.Source == "core-governance" && evp.EventType == "governance.wakeup_limit" {
			govEvents++
		}
	}
	if govEvents < 2 {
		t.Fatalf("governance wakeup events=%d want >=2", govEvents)
	}
	a.Stop()
	cfg2 := *cfg
	cfg2.GRPCListen = freeAddr(t)
	a2, starter2 := startCore(t, &cfg2)
	tr, found := a2.Triggers.Get("trg-src")
	if !found || tr.EffectiveWakeupTotalLimit() != 5 || tr.WakeupExhaustedMode != "stop" {
		t.Fatalf("policy mismatch after restart: found=%v tr=%+v", found, tr)
	}
	count, err := a2.Gov.WakeupTotalCount("trg-src")
	if err != nil || count != 5 {
		t.Fatalf("wakeup count after restart=%d err=%v want 5", count, err)
	}
	if !r17HasAlert(a2.GovernanceStatus(), "wakeup_limit", "exhausted", "trg-src") {
		t.Fatalf("restart must surface exhausted alert from persisted counter")
	}
	ok, _, _, err = a2.Triggers.OnCandidate(context.Background(), ev, payload)
	if err != nil || ok || starter2.Count() != 0 {
		t.Fatalf("restart must keep limit enforced: ok=%v count=%d err=%v", ok, starter2.Count(), err)
	}
}

func TestR17WakeupExhaustedModeContinue(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Triggers[0].WakeupQuotaPerMin = 1000
	cfg.Triggers[0].WakeupTotalLimit = r17Ptr(1)
	cfg.Triggers[0].Budget.MaxWakeups = 1000
	cfg.Triggers[0].WakeupExhaustedMode = "continue"
	cfg.ApplyDefaults()
	a, starter := startCore(t, cfg)
	ev := &pb.Event{
		EventId: "evt-r17-cont", TouchpointId: "tp-fake", Source: "src", SchemaId: "src.e", SchemaVersion: "1",
		Cursor: 2, Priority: pb.Event_NORMAL, Sensitivity: "S1", OccurredAtMs: time.Now().UnixMilli(),
		Payload: []byte(`{"id":"a2"}`), TraceId: "trace-r17-cont", EntityId: "e2", EventType: "src.created",
	}
	for i := 0; i < 2; i++ {
		ok, taskID, _, err := a.Triggers.OnCandidate(context.Background(), ev, map[string]any{"id": "a2"})
		if err != nil || !ok || taskID == "" {
			t.Fatalf("continue mode wakeup %d failed: ok=%v task=%q err=%v", i+1, ok, taskID, err)
		}
	}
	if starter.Count() != 2 {
		t.Fatalf("continue mode must keep creating tasks, count=%d", starter.Count())
	}
	if a.Funnel.Snapshot()[funnel.ReasonWakeupLimitOverrun] < 1 {
		t.Fatalf("overrun counter missing: %v", a.Funnel.Snapshot())
	}
	if !r17HasAlert(a.GovernanceStatus(), "wakeup_limit", "exhausted", "trg-src") {
		t.Fatalf("continue mode must still raise exhausted alert")
	}
}

func TestR17RuntimePolicyAndBudgetPersistenceAcrossRestart(t *testing.T) {
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpKeyPath := filepath.Join(t.TempDir(), "tp-policy.key")
	if err := tpKeys.Save(tpKeyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator("tp-policy")(cfg)
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-policy", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	cfg.ApplyDefaults()
	a, err := app.New(cfg, app.Options{TemporalDisabled: true})
	if err != nil {
		t.Fatalf("start core with control: %v", err)
	}
	policyBody := map[string]any{
		"trigger_id": "trg-alert", "policy_version": "trg-alert@v2", "enabled": true,
		"dept_id": "it-ops", "requester": "requester",
		"requester_scope": []string{"alerting.read", "alerting.ticket.ack"}, "max_sensitivity": "S1",
		"source_touchpoint": "tp-policy", "source": "alerting", "event_type": "alert.raised",
		"conditions":   []map[string]any{{"field": "payload.severity", "op": "lte", "value": 1}},
		"target_skill": "alert-triage", "model_tier": "mock", "intent_template": "handle {{payload.id}}",
		"budget":             map[string]any{"max_tool_calls": 8, "max_wall_time_ms": 60000, "max_tokens": 4096, "max_cost_usd": 0.05, "max_wakeups": 10},
		"wakeup_total_limit": 5, "wakeup_quota_per_min": 1000, "wakeup_exhausted_mode": "stop",
		"policy_rules": map[string]any{"require_approval": true, "required_approvals": map[string]any{"REVERSIBLE_WRITE": 1, "IRREVERSIBLE_WRITE": 2}, "require_bound_tools": true},
	}
	resp, code := postControlJSON(t, a.ControlAddr(), "/api/admin/policies/trigger", policyBody)
	if code != 200 || resp["ok"] != true {
		t.Fatalf("trigger policy update failed: code=%d resp=%v", code, resp)
	}
	budgetBody := map[string]any{
		"touchpoint_id": "tp-policy", "policy_version": "budget@v2",
		"budget": map[string]any{"max_tool_calls": 8, "max_wall_time_ms": 60000, "max_tokens": 4096, "max_cost_usd": 0.05, "max_wakeups": 1},
	}
	bresp, bcode := postControlJSON(t, a.ControlAddr(), "/api/admin/policies/budget", budgetBody)
	if bcode != 200 || bresp["ok"] != true {
		t.Fatalf("budget update failed: code=%d resp=%v", bcode, bresp)
	}
	ev := &pb.Event{
		EventId: "evt-r17-persist", TouchpointId: "tp-policy", Source: "alerting", SchemaId: "alerting.alert", SchemaVersion: "1",
		Cursor: 1, Priority: pb.Event_HIGH, Sensitivity: "S1", OccurredAtMs: time.Now().UnixMilli(),
		Payload: []byte(`{"id":"a1","severity":1}`), TraceId: "trace-r17-persist", EntityId: "e1", EventType: "alert.raised",
	}
	for i := 0; i < 2; i++ {
		ok, taskID, _, oerr := a.Triggers.OnCandidate(context.Background(), ev, map[string]any{"id": "a1", "severity": float64(1)})
		if oerr != nil || !ok || taskID == "" {
			t.Fatalf("wakeup before restart failed: ok=%v task=%q err=%v", ok, taskID, oerr)
		}
	}
	a.Stop()
	cfg2 := *cfg
	cfg2.GRPCListen = freeAddr(t)
	cfg2.ControlListen = "127.0.0.1:0"
	a2, err := app.New(&cfg2, app.Options{TemporalDisabled: true})
	if err != nil {
		t.Fatalf("restart core: %v", err)
	}
	t.Cleanup(a2.Stop)
	tr, found := a2.Triggers.Get("trg-alert")
	if !found || tr.PolicyVersion != "trg-alert@v2" || tr.EffectiveWakeupTotalLimit() != 5 || tr.MaxSensitivity != "S1" {
		t.Fatalf("persisted trigger policy not loaded: found=%v tr=%+v", found, tr)
	}
	if len(tr.Conditions) != 1 || tr.Conditions[0].Field != "payload.severity" {
		t.Fatalf("persisted trigger conditions lost: %+v", tr.Conditions)
	}
	count, err := a2.Gov.WakeupTotalCount("trg-alert")
	if err != nil || count != 2 {
		t.Fatalf("wakeup count after restart=%d err=%v want 2", count, err)
	}
	demoURL, mcpURL, _ := startDemoEnv(t)
	tp := startRealTouchpoint(t, "tp-policy", a2.GRPCAddr(), demoURL, mcpURL, tpKeyPath, nil)
	waitTouchpointActive(t, a2, "tp-policy")
	waitUntil(t, 6*time.Second, "persisted trigger+budget policies pushed to reconnected touchpoint", func() bool {
		st := tp.Status()
		return st.PolicyVersions["trg-alert"] == "trg-alert@v2" && st.BudgetPolicyVersion == "budget@v2"
	})
}

func TestR17ReadonlyCheckConfigDrivenAndUnconfigured(t *testing.T) {
	cfg := baseCoreConfig(t)
	svc := hub.NewService(hub.Deps{Cfg: cfg})
	ident := hub.Identity{Subject: "owner", DeptID: "it-ops", Roles: []string{"platform_ops"}, Scope: []string{"*"}, MaxSensitivity: "S3"}
	cfg.Security.Control.ReadonlyCheck = config.ReadonlyCheckSecurity{}
	_, herr := svc.ReadonlyCheck(context.Background(), ident, "task-x", "")
	if herr == nil || herr.Code != hub.CodeUnsupportedType || !strings.Contains(herr.Message, "not configured") {
		t.Fatalf("unconfigured readonly check must fail closed: %+v", herr)
	}
	cfg.Security.Control.ReadonlyCheck = config.ReadonlyCheckSecurity{Enabled: true, ToolSuffixes: []string{".get_ticket"}, ParamField: "ticket_id"}
	if err := cfg.ValidateSecurity(); err != nil {
		t.Fatalf("valid readonly check config rejected: %v", err)
	}
	cfg.Security.Control.ReadonlyCheck = config.ReadonlyCheckSecurity{Enabled: true}
	if err := cfg.ValidateSecurity(); err == nil {
		t.Fatalf("enabled readonly check without suffixes/param must be rejected")
	}
}

func TestR17RetentionCleanupEndpointDryRun(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Retention.CleanupIntervalMs = 3600000
	cfg.ApplyDefaults()
	a, err := app.New(cfg, app.Options{TemporalDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Stop)
	dryResp, dryCode := postControlJSON(t, a.ControlAddr(), "/api/admin/retention/cleanup", map[string]any{"dry_run": true})
	if dryCode != http.StatusOK || dryResp["ok"] != true || dryResp["dry_run"] != true {
		t.Fatalf("cleanup dry-run endpoint failed: code=%d resp=%v", dryCode, dryResp)
	}
	stats, _ := dryResp["stats"].(map[string]any)
	if stats["dry_run"] != true {
		t.Fatalf("cleanup dry-run stats missing dry_run: %v", stats)
	}
	realResp, realCode := postControlJSON(t, a.ControlAddr(), "/api/admin/retention/cleanup", map[string]any{})
	if realCode != http.StatusOK || realResp["ok"] != true || realResp["dry_run"] != false {
		t.Fatalf("cleanup real endpoint failed: code=%d resp=%v", realCode, realResp)
	}
	statsReq := map[string]any{}
	req, _ := http.NewRequest(http.MethodGet, "http://"+a.ControlAddr()+"/api/admin/storage/stats", nil)
	req.Header.Set("X-Admin-Token", os.Getenv("AGENTOS_TEST_ADMIN_TOKEN"))
	httpResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		t.Fatalf("storage stats status=%d", httpResp.StatusCode)
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&statsReq); err != nil {
		t.Fatal(err)
	}
	if statsReq["audit_chain"] == nil || statsReq["buckets"] == nil || statsReq["db_bytes"] == nil {
		t.Fatalf("storage stats incomplete: %v", statsReq)
	}
	audits, _ := a.Audit.List(0)
	cleanupAudits := 0
	for _, rec := range audits {
		if rec.Decision == "retention_cleanup" {
			cleanupAudits++
		}
	}
	if cleanupAudits != 1 {
		t.Fatalf("dry-run must not audit and real run must audit once: count=%d", cleanupAudits)
	}
}

func r17HasAlert(gs map[string]any, kind, status, subject string) bool {
	alerts, _ := gs["governance_alerts"].([]map[string]any)
	for _, al := range alerts {
		if al["kind"] == kind && al["status"] == status && al["subject"] == subject {
			return true
		}
	}
	return false
}
