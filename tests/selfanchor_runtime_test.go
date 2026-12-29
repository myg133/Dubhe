package tests

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"google.golang.org/protobuf/proto"

	"agentos/core/app"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/governance"
	"agentos/core/orchestration"
	"agentos/core/selfanchor"
	"agentos/core/store"
	"agentos/shared/identity"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func r18Bool(v bool) *bool { return &v }

func r18SelfAnchorBaseConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := baseCoreConfig(t)
	cfg.SelfAnchor.Enabled = true
	cfg.SelfAnchor.Sources.Process.Enabled = r18Bool(false)
	cfg.SelfAnchor.Sources.Port.Enabled = r18Bool(false)
	cfg.SelfAnchor.Sources.Disk.Enabled = r18Bool(false)
	cfg.SelfAnchor.Sources.Log.Enabled = r18Bool(false)
	cfg.SelfAnchor.Sources.Store.Enabled = r18Bool(false)
	cfg.ApplyDefaults()
	return cfg
}

func r18WaitSelfAnchor(t *testing.T, a *app.App) {
	t.Helper()
	waitUntil(t, 8*time.Second, "self-anchor registered active", func() bool {
		for _, info := range a.Registry.All() {
			if info != nil && info.TouchpointID == "self-anchor" && info.Connected {
				return true
			}
		}
		return false
	})
}

func r18ReadEvents(t *testing.T, a *app.App) []*pb.Event {
	t.Helper()
	recs, err := a.Store.ReadEventsAfter(0, 2000)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]*pb.Event, 0, len(recs))
	for _, rec := range recs {
		ev, eerr := rec.EventPB()
		if eerr != nil {
			continue
		}
		out = append(out, ev)
	}
	return out
}

func r18HasAudit(a *app.App, decision, detailPart string) bool {
	recs, err := a.Audit.List(0)
	if err != nil {
		return false
	}
	for _, r := range recs {
		if r.Decision == decision && (detailPart == "" || strings.Contains(r.Detail, detailPart)) {
			return true
		}
	}
	return false
}

func TestR18SelfAnchorManifestAndSixEventSources(t *testing.T) {
	dir := t.TempDir()
	ca, err := identity.NewLocalCA("r18-ca", "agentos.local")
	if err != nil {
		t.Fatal(err)
	}
	ca.Now = func() time.Time { return time.Now().Add(-120 * 24 * time.Hour) }
	expCert, err := ca.IssueTouchpoint("tp-r18-exp", "it-ops", "dept-private", 125*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ca.Now = nil
	expPath := filepath.Join(dir, "expiring.crt")
	if err := os.WriteFile(expPath, expCert.CertPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "grow.log")
	if err := os.WriteFile(logPath, []byte(strings.Repeat("a", 4096)), 0o644); err != nil {
		t.Fatal(err)
	}
	stopGrow := make(chan struct{})
	defer close(stopGrow)
	go func() {
		f, ferr := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
		if ferr != nil {
			return
		}
		defer f.Close()
		for {
			select {
			case <-stopGrow:
				return
			case <-time.After(30 * time.Millisecond):
				_, _ = f.Write([]byte(strings.Repeat("b", 131072)))
				_ = f.Sync()
			}
		}
	}()
	closedAddr := freeAddr(t)
	cfg := baseCoreConfig(t)
	cfg.Security.CertMonitor = config.CertMonitorConfig{
		Enabled: true, WarnDays: 30, CheckIntervalMs: 60000,
		Certs: []config.CertTarget{{Name: "r18-expiring", Role: "test", Path: expPath}},
	}
	cfg.SelfAnchor = config.SelfAnchorConfig{
		Enabled: true, TouchpointID: "self-anchor", OwnerDept: "it-ops", Scope: "platform-internal",
		ReemitIntervalMs: 3600_000, ReceiptAnomalyMaxLatencyMs: 15000,
		Sources: config.SelfAnchorSources{
			Process: config.SelfAnchorProcessSource{
				Enabled: r18Bool(true), IntervalMs: 30, FailureThreshold: 1,
				Processes: []config.SelfAnchorProcessSpec{{Name: "definitely-no-such-process-r18", Role: "ghost"}},
			},
			Port: config.SelfAnchorPortSource{
				Enabled: r18Bool(true), IntervalMs: 30, TimeoutMs: 80, FailureThreshold: 1,
				Probes: []config.SelfAnchorPortProbe{{Name: "closed", Address: closedAddr, Protocol: "tcp"}},
			},
			Disk:  config.SelfAnchorDiskSource{Enabled: r18Bool(true), IntervalMs: 30, WarnPct: 0.0001, CriticalPct: 0.0002},
			Log:   config.SelfAnchorLogSource{Enabled: r18Bool(true), IntervalMs: 30, GrowthBytesPerMin: 1, MaxFileBytes: 1 << 30, LogFiles: []config.SelfAnchorLogFile{{Name: "r18", Path: logPath}}},
			Store: config.SelfAnchorStoreSource{Enabled: r18Bool(true), IntervalMs: 30, WarnBytes: 1, CriticalBytes: 2, GrowthBytesPerHour: 1 << 30},
		},
	}
	cfg.ApplyDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config validate: %v", err)
	}
	a, _ := startCore(t, cfg)
	r18WaitSelfAnchor(t, a)
	info, ok := a.Registry.Get("self-anchor")
	if !ok || info == nil {
		t.Fatal("self-anchor registry entry missing")
	}
	if !info.Builtin || info.Kind != "self" || info.Quarantined || !info.Connected {
		t.Fatalf("self-anchor registry flags unexpected: builtin=%v kind=%q quarantined=%v connected=%v", info.Builtin, info.Kind, info.Quarantined, info.Connected)
	}
	if len(info.Tools) != 5 || len(info.Skills) != 2 || len(info.EventSources) != 6 {
		t.Fatalf("self-anchor manifest counts tools=%d skills=%d events=%d want 5/2/6", len(info.Tools), len(info.Skills), len(info.EventSources))
	}
	if err := sign.VerifyManifest(info.PublicKey, info.Manifest); err != nil {
		t.Fatalf("manifest signature invalid: %v", err)
	}
	for _, name := range []string{"selfops.status", "selfops.processes", "selfops.disk", "selfops.log_tail", "selfops.restart_runtime"} {
		if info.Tools[name] == nil {
			t.Fatalf("manifest missing tool %s", name)
		}
	}
	if info.Tools["selfops.log_tail"].Sensitivity != "S2" {
		t.Fatalf("log_tail sensitivity=%q want S2", info.Tools["selfops.log_tail"].Sensitivity)
	}
	if info.Tools["selfops.restart_runtime"].SideEffect != pb.ToolContract_REVERSIBLE_WRITE {
		t.Fatalf("restart side effect=%v", info.Tools["selfops.restart_runtime"].SideEffect)
	}
	expected := map[string]string{
		"self-process": "self.process.unavailable",
		"self-port":    "self.port.unhealthy",
		"self-disk":    "self.disk.watermark",
		"self-log":     "self.log.growth_anomaly",
		"self-cert":    "self.cert.expiring",
		"self-store":   "self.store.pressure",
	}
	seen := map[string]*pb.Event{}
	deadline := time.Now().Add(12 * time.Second)
	for {
		for _, ev := range r18ReadEvents(t, a) {
			if ev.TouchpointId != "self-anchor" {
				continue
			}
			if want, ok := expected[ev.Source]; ok && ev.EventType == want {
				seen[ev.Source] = ev
			}
		}
		if len(seen) == 6 || time.Now().After(deadline) {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if len(seen) != 6 {
		keys := make([]string, 0, len(seen))
		for k := range seen {
			keys = append(keys, k)
		}
		all := map[string][]string{}
		for _, ev := range r18ReadEvents(t, a) {
			if ev.TouchpointId == "self-anchor" {
				all[ev.Source] = append(all[ev.Source], ev.EventType)
			}
		}
		t.Fatalf("six self-anchor event sources not ingested: seen=%v all=%v", keys, all)
	}
	for source, ev := range seen {
		if ev.SchemaId != expected[source] || ev.SchemaVersion != "1" || ev.Cursor <= 0 || ev.DedupKey == "" || ev.Sensitivity != "S1" {
			t.Fatalf("event envelope invalid for %s: %+v", source, ev)
		}
		payload := funnel.EventPayload(ev)
		switch source {
		case "self-process":
			for _, k := range []string{"type", "name", "role", "state", "last_seen_ms", "consecutive_failures"} {
				if _, ok := payload[k]; !ok {
					t.Fatalf("process payload missing %s: %v", k, payload)
				}
			}
		case "self-port":
			for _, k := range []string{"type", "name", "address", "protocol", "ok", "latency_ms", "consecutive_failures", "error_class"} {
				if _, ok := payload[k]; !ok {
					t.Fatalf("port payload missing %s: %v", k, payload)
				}
			}
		case "self-disk":
			for _, k := range []string{"type", "volume", "path_alias", "total_bytes", "used_bytes", "free_bytes", "used_pct", "level", "warn_pct", "critical_pct"} {
				if _, ok := payload[k]; !ok {
					t.Fatalf("disk payload missing %s: %v", k, payload)
				}
			}
		case "self-log":
			for _, k := range []string{"type", "name", "size_bytes", "growth_bytes_per_min", "window_ms", "threshold_bytes_per_min", "exceeded_windows"} {
				if _, ok := payload[k]; !ok {
					t.Fatalf("log payload missing %s: %v", k, payload)
				}
			}
		case "self-cert":
			for _, k := range []string{"type", "name", "role", "state", "days_left", "warn_days", "not_after_ms"} {
				if _, ok := payload[k]; !ok {
					t.Fatalf("cert payload missing %s: %v", k, payload)
				}
			}
		case "self-store":
			for _, k := range []string{"type", "name", "driver", "reachable", "db_bytes", "growth_bytes_per_hour", "level"} {
				if _, ok := payload[k]; !ok {
					t.Fatalf("store payload missing %s: %v", k, payload)
				}
			}
		}
	}
	counts := map[string]int{}
	for _, ev := range r18ReadEvents(t, a) {
		if ev.TouchpointId == "self-anchor" && ev.Source == "self-process" {
			counts["self-process"]++
		}
	}
	time.Sleep(250 * time.Millisecond)
	after := 0
	for _, ev := range r18ReadEvents(t, a) {
		if ev.TouchpointId == "self-anchor" && ev.Source == "self-process" {
			after++
		}
	}
	if after != counts["self-process"] {
		t.Fatalf("steady abnormal state re-emitted too early: before=%d after=%d", counts["self-process"], after)
	}
	if verify, verr := a.Audit.Verify(); verr != nil || !verify.Valid {
		t.Fatalf("audit chain invalid: %+v err=%v", verify, verr)
	}
}

func r18SelfAnchorTaskState(taskID, runID string, budget config.BudgetConfig) *orchestration.TaskState {
	now := time.Now().UnixMilli()
	return &orchestration.TaskState{
		TaskID: taskID, RunID: runID, WorkflowID: "wf-" + taskID, Status: orchestration.TaskReceived,
		TriggerID: "northbound", PolicyVersion: "northbound-v1", DeptID: "it-ops",
		Requester: "user/it-ops", RequesterScope: []string{"selfops.read", "selfops.restart"},
		MaxSensitivity: "S2", IntentSummary: "检查 Agent OS 自身运行时状态（只读巡检）",
		Source: "northbound", SourceTouchpoint: "self-anchor", TraceID: "trace-" + taskID,
		Budget: budget, Steps: []*orchestration.StepState{}, ApprovalIDs: []string{}, ReceiptIDs: []string{},
		CreatedAtMs: now, UpdatedAtMs: now,
	}
}

func TestR18SelfAnchorReadOnlyTaskFullChain(t *testing.T) {
	cfg := r18SelfAnchorBaseConfig(t)
	cfg.Reconcile.InProgressMaxWaitMs = 1000
	cfg.Reconcile.PollIntervalMs = 20
	a, _ := startCore(t, cfg)
	r18WaitSelfAnchor(t, a)
	taskID := "task-r18-readonly"
	runID := "run-1"
	budget := cfg.Budgets.Default
	if err := a.State.CreateTask(r18SelfAnchorTaskState(taskID, runID, budget)); err != nil {
		t.Fatal(err)
	}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(a.Activities)
	input := orchestration.TaskWorkflowInput{
		TaskID: taskID, RunID: runID,
		Trigger: orchestration.TriggerInput{
			TriggerID: "northbound", PolicyVersion: "northbound-v1", DeptID: "it-ops", Requester: "user/it-ops",
			RequesterScope: []string{"selfops.read", "selfops.restart"}, MaxSensitivity: "S2",
			SourceTouchpoint: "self-anchor", Source: "northbound", EventID: "evt-r18-readonly", EventType: "intent.submit",
			IntentSummary: "检查 Agent OS 自身运行时状态（只读巡检）", TargetSkill: "self-ops", ModelTier: "mock", Budget: budget,
			EventContext: map[string]any{"source": "northbound", "event_type": "intent.submit", "payload": map[string]any{}},
		},
		Opts: orchestration.WorkflowOpts{
			CommandTimeoutMs: 3000, CommandMaxAttempts: 2,
			ReconcileTimeoutMs: 3000, ReconcileMaxAttempts: 2, ApprovalTimeoutMs: 30000,
		},
	}
	env.ExecuteWorkflow(orchestration.TaskWorkflow, input)
	var res orchestration.TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if res.Status != orchestration.TaskSucceeded {
		t.Fatalf("workflow result=%s reason=%s, want succeeded", res.Status, res.Reason)
	}
	fin, ok, err := a.State.GetTask(taskID)
	if err != nil || !ok || fin.Status != orchestration.TaskSucceeded {
		t.Fatalf("task final status=%v ok=%v err=%v", fin, ok, err)
	}
	if len(fin.Steps) != 3 {
		t.Fatalf("steps=%d want 3", len(fin.Steps))
	}
	info, _ := a.Registry.Get("self-anchor")
	for i, st := range fin.Steps {
		if st.Status != orchestration.StepSucceeded || st.ReceiptID == "" || st.TouchpointID != "self-anchor" {
			t.Fatalf("step-%d not succeeded with receipt: %+v", i+1, st)
		}
		rcpt, found := a.Gateway.LookupStoredReceipt(st.IdempotencyKey)
		if !found {
			t.Fatalf("stored receipt missing for step-%d idem=%s", i+1, st.IdempotencyKey)
		}
		if err := sign.VerifyReceipt(info.PublicKey, rcpt); err != nil {
			t.Fatalf("receipt signature invalid: %v", err)
		}
		if rcpt.Outcome != "succeeded" || rcpt.Decision != "allowed" || rcpt.TouchpointId != "self-anchor" {
			t.Fatalf("receipt invalid: %+v", rcpt)
		}
	}
	recs, _ := a.Audit.List(0)
	decisions := map[string]int{}
	for _, r := range recs {
		decisions[r.Decision]++
	}
	for _, want := range []string{"assembled", "dispatched", "matched", "task_reconciled"} {
		if decisions[want] < 1 {
			t.Fatalf("audit missing decision %q: %v", want, decisions)
		}
	}
	if verify, verr := a.Audit.Verify(); verr != nil || !verify.Valid {
		t.Fatalf("audit chain invalid: %+v err=%v", verify, verr)
	}
}

func TestR18SelfAnchorLogTailWhitelistAndRedaction(t *testing.T) {
	cfg := r18SelfAnchorBaseConfig(t)
	logPath := filepath.Join(cfg.DataDir, "core.log")
	content := "line1 ok\nline2 token=fixlogtoken\nauthorization: Bearer fixturebearer\nline4 end\n"
	if err := os.WriteFile(logPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg.SelfAnchor.Sources.Log.Enabled = r18Bool(true)
	cfg.SelfAnchor.Sources.Log.IntervalMs = 3600_000
	cfg.SelfAnchor.Sources.Log.LogFiles = []config.SelfAnchorLogFile{{Name: "core", Path: logPath}}
	cfg.ApplyDefaults()
	a, _ := startCore(t, cfg)
	r18WaitSelfAnchor(t, a)
	readToken, err := a.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: "user/it-ops", DeptID: "it-ops", Scope: []string{"selfops.read"}, MaxSensitivity: "S2",
		TaskID: "task-r18-log", RunID: "run-1", TouchpointID: "self-anchor",
	})
	if err != nil {
		t.Fatal(err)
	}
	send := func(tool string, params string, tok *pb.RequesterToken) *pb.Receipt {
		cmd := &pb.Command{
			CommandId: "cmd-r18-log-" + tool, IntentId: "task:task-r18-log", TaskId: "task-r18-log", RunId: "run-1", StepId: "step-log",
			Action: "read", Params: []byte(params), Requester: tok, ToolName: tool,
			DeadlineMs: time.Now().Add(5 * time.Second).UnixMilli(), TraceId: "trace-r18-log",
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		r, rerr := a.Gateway.SendCommandAndWaitReceipt(ctx, cmd)
		if rerr != nil {
			t.Fatalf("send %s: %v", tool, rerr)
		}
		return r
	}
	rcpt := send("selfops.log_tail", `{"name":"core","lines":3,"max_bytes":1024}`, readToken)
	if rcpt.Outcome != "succeeded" || rcpt.Decision != "allowed" {
		t.Fatalf("log_tail failed: %+v", rcpt)
	}
	if strings.Contains(rcpt.ResultJson, "fixlogtoken") || strings.Contains(rcpt.ResultJson, "fixturebearer") {
		t.Fatalf("log_tail leaked secret: %s", rcpt.ResultJson)
	}
	if !strings.Contains(rcpt.ResultJson, "[redacted]") || !strings.Contains(rcpt.ResultJson, "line4 end") {
		t.Fatalf("log_tail result unexpected: %s", rcpt.ResultJson)
	}
	rcpt2 := send("selfops.log_tail", `{"name":"../../etc/passwd"}`, readToken)
	if rcpt2.Outcome != "failed" || !strings.Contains(rcpt2.Reason, "not in whitelist") {
		t.Fatalf("whitelist bypass not denied: %+v", rcpt2)
	}
	cfg2 := r18SelfAnchorBaseConfig(t)
	linkPath := filepath.Join(cfg2.DataDir, "link.log")
	symlinkCreated := os.Symlink(logPath, linkPath) == nil
	if !symlinkCreated {
		_ = os.MkdirAll(linkPath, 0o755)
	}
	cfg2.SelfAnchor.Sources.Log.Enabled = r18Bool(true)
	cfg2.SelfAnchor.Sources.Log.IntervalMs = 3600_000
	cfg2.SelfAnchor.Sources.Log.LogFiles = []config.SelfAnchorLogFile{{Name: "link", Path: linkPath}}
	a2, _ := startCore(t, cfg2)
	r18WaitSelfAnchor(t, a2)
	tok2, err := a2.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: "user/it-ops", DeptID: "it-ops", Scope: []string{"selfops.read"}, MaxSensitivity: "S2",
		TaskID: "task-r18-log2", RunID: "run-1", TouchpointID: "self-anchor",
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := &pb.Command{
		CommandId: "cmd-r18-link", IntentId: "task:task-r18-log2", TaskId: "task-r18-log2", RunId: "run-1", StepId: "step-log",
		Action: "read", Params: []byte(`{"name":"link"}`), Requester: tok2, ToolName: "selfops.log_tail",
		DeadlineMs: time.Now().Add(5 * time.Second).UnixMilli(), TraceId: "trace-r18-log2",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rLink, err := a2.Gateway.SendCommandAndWaitReceipt(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	if rLink.Outcome != "failed" {
		t.Fatalf("non-regular log path not rejected: %+v", rLink)
	}
	if symlinkCreated && !strings.Contains(rLink.Reason, "symlink") {
		t.Fatalf("symlink log path not rejected as symlink: %+v", rLink)
	}
	if !symlinkCreated && !strings.Contains(rLink.Reason, "not regular file") {
		t.Fatalf("directory log path not rejected: %+v", rLink)
	}
}

type r18FakeRestart struct {
	available bool
	triggered int
	err       error
}

func (f *r18FakeRestart) Available() (bool, string) {
	if !f.available {
		return false, "fake restart unavailable"
	}
	return true, ""
}

func (f *r18FakeRestart) Trigger(ctx context.Context, req selfanchor.RestartRequest) error {
	f.triggered++
	return f.err
}

func r18RestartSetup(t *testing.T, a *app.App, restartID, stepID, params string) (*pb.RequesterToken, *pb.ApprovalCredential, string, string) {
	t.Helper()
	taskID := "task-r18-restart"
	runID := "run-1"
	tok, err := a.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: "user/it-ops", DeptID: "it-ops", Scope: []string{"selfops.read", "selfops.restart"},
		MaxSensitivity: "S1", TaskID: taskID, RunID: runID, TouchpointID: "self-anchor",
	})
	if err != nil {
		t.Fatal(err)
	}
	argsDigest, err := sign.DigestJSON([]byte(params))
	if err != nil {
		t.Fatal(err)
	}
	idem := governance.IdempotencyKey(taskID, runID, stepID)
	ap, err := a.Gov.CreateApproval(taskID, runID, stepID, "self-anchor", "user/it-ops", "it-ops", "northbound-v1", "trace-r18-restart", &governance.ApprovalRequirement{
		ToolName: "selfops.restart_runtime", ArgsDigest: argsDigest, IdempotencyKey: idem,
		SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write",
		Summary: "受控自重启 agentd（R-18 测试）", Rollback: "Temporal 恢复与 MS-02 对账",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, cred, _, err := a.Gov.DecideApprovalAs(ap.ApprovalID, "approved", governance.ApproverIdentity{
		Subject: "user/approver", Roles: []string{"approver"}, DeptID: "it-ops",
	}, "R18 测试审批：受控自重启")
	if err != nil || cred == nil {
		t.Fatalf("approve restart: err=%v cred=%v", err, cred)
	}
	return tok, cred, idem, argsDigest
}

func TestR18ControlledSelfRestartRecoveryReplayReconcileAndUnknown(t *testing.T) {
	cfg := r18SelfAnchorBaseConfig(t)
	cfg.Approvers.Allowed = []string{"user/approver"}
	cfg.Reconcile.InProgressMaxWaitMs = 120
	cfg.Reconcile.PollIntervalMs = 10
	cfg.ApplyDefaults()
	fake := &r18FakeRestart{available: true}
	a1, err := app.New(cfg, app.Options{TemporalDisabled: true, ControlDisabled: true, SelfRestart: fake})
	if err != nil {
		t.Fatal(err)
	}
	r18WaitSelfAnchor(t, a1)
	tok, cred, idem, argsDigest := r18RestartSetup(t, a1, "apr", "step-2", `{"target":"agentd","reason":"R-18 controlled restart test"}`)
	params := `{"target":"agentd","reason":"R-18 controlled restart test"}`
	baseCmd := &pb.Command{
		CommandId: "cmd-r18-restart-1", IntentId: "task:task-r18-restart", TaskId: "task-r18-restart", RunId: "run-1", StepId: "step-2",
		Action: "write", Params: []byte(params), IdempotencyKey: idem, Requester: tok, Approval: cred,
		DeadlineMs: time.Now().Add(15000 * time.Millisecond).UnixMilli(), TraceId: "trace-r18-restart", ToolName: "selfops.restart_runtime",
	}
	ctx1, cancel1 := context.WithTimeout(context.Background(), 600*time.Millisecond)
	_, err = a1.Gateway.SendCommandAndWaitReceipt(ctx1, baseCmd)
	cancel1()
	if err == nil {
		t.Fatalf("restart command should not receive an immediate receipt from the exiting process")
	}
	waitUntil(t, 3*time.Second, "restart primitive triggered", func() bool { return fake.triggered == 1 })
	if !r18HasAudit(a1, "self_anchor_restart_in_progress", idem) || !r18HasAudit(a1, "self_anchor_restart_issued", idem) {
		t.Fatal("restart write-ahead audits missing")
	}
	var recBefore map[string]any
	_ = a1.Store.View(func(tx *store.Tx) error {
		raw := tx.Bucket([]byte(store.BKv)).Get([]byte("self_anchor:idem:" + idem))
		if raw != nil {
			_ = json.Unmarshal(raw, &recBefore)
		}
		return nil
	})
	if recBefore["state"] != "restart_issued" || recBefore["boot_id_before"] == "" {
		t.Fatalf("pre-restart record not durable/restart_issued: %v", recBefore)
	}
	bootBefore, _ := recBefore["boot_id_before"].(string)
	a1.Stop()

	cfg2 := *cfg
	cfg2.GRPCListen = freeAddr(t)
	cfg2.ControlListen = "127.0.0.1:0"
	fake2 := &r18FakeRestart{available: true}
	a2, err := app.New(&cfg2, app.Options{TemporalDisabled: true, ControlDisabled: true, SelfRestart: fake2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a2.Stop)
	r18WaitSelfAnchor(t, a2)
	if a2.SelfAnchor.BootID() == bootBefore {
		t.Fatal("new process boot_id did not change")
	}
	if !r18HasAudit(a2, "self_anchor_restart_recovered", idem) {
		t.Fatal("startup recovery audit missing")
	}
	var recAfter map[string]any
	_ = a2.Store.View(func(tx *store.Tx) error {
		raw := tx.Bucket([]byte(store.BKv)).Get([]byte("self_anchor:idem:" + idem))
		if raw != nil {
			_ = json.Unmarshal(raw, &recAfter)
		}
		return nil
	})
	if recAfter["state"] != "executed" || recAfter["boot_id_after"] != a2.SelfAnchor.BootID() || recAfter["receipt_id"] == "" {
		t.Fatalf("post-restart record not recovered: %v", recAfter)
	}
	if fake2.triggered != 0 {
		t.Fatalf("recovery unexpectedly executed restart primitive %d times", fake2.triggered)
	}
	tok2, err := a2.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: "user/it-ops", DeptID: "it-ops", Scope: []string{"selfops.read", "selfops.restart"},
		MaxSensitivity: "S1", TaskID: "task-r18-restart", RunID: "run-1", TouchpointID: "self-anchor",
	})
	if err != nil {
		t.Fatal(err)
	}
	recCmd := &pb.Command{
		CommandId: "cmd-r18-reconcile-1", IntentId: "task:task-r18-restart", TaskId: "task-r18-restart", RunId: "run-1", StepId: "step-2",
		Action: "reconcile", Params: []byte(`{"idempotency_key":"` + idem + `"}`), Requester: tok2,
		DeadlineMs: time.Now().Add(5000 * time.Millisecond).UnixMilli(), TraceId: "trace-r18-restart", ToolName: "selfops.restart_runtime",
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	rec, err := a2.Gateway.SendCommandAndWaitReceipt(ctx2, recCmd)
	cancel2()
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	info, _ := a2.Registry.Get("self-anchor")
	if err := sign.VerifyReceipt(info.PublicKey, rec); err != nil {
		t.Fatalf("reconcile receipt signature: %v", err)
	}
	if rec.Kind != "reconcile" || rec.ReconcileStatus != "executed" || rec.Outcome != "succeeded" || rec.ArgsDigest != argsDigest {
		t.Fatalf("reconcile receipt unexpected: %+v", rec)
	}
	retryCmd := &pb.Command{
		CommandId: "cmd-r18-restart-2", IntentId: "task:task-r18-restart", TaskId: "task-r18-restart", RunId: "run-1", StepId: "step-2",
		Action: "write", Params: []byte(params), IdempotencyKey: idem, Requester: tok2, Approval: cred,
		DeadlineMs: time.Now().Add(5000 * time.Millisecond).UnixMilli(), TraceId: "trace-r18-restart", ToolName: "selfops.restart_runtime",
	}
	ctx3, cancel3 := context.WithTimeout(context.Background(), 3*time.Second)
	replay, err := a2.Gateway.SendCommandAndWaitReceipt(ctx3, retryCmd)
	cancel3()
	if err != nil {
		t.Fatalf("same-key retry: %v", err)
	}
	if replay.Outcome != "succeeded" || !replay.IdempotentReplay || recAfter["receipt_id"] == "" {
		t.Fatalf("same-key replay receipt unexpected: %+v", replay)
	}
	if fake2.triggered != 0 {
		t.Fatalf("same-key replay re-triggered primitive: %d", fake2.triggered)
	}
	conflictParams := `{"target":"agentd","reason":"different params"}`
	conflictDigest, _ := sign.DigestJSON([]byte(conflictParams))
	conflictCmd := &pb.Command{
		CommandId: "cmd-r18-restart-conflict", IntentId: "task:task-r18-restart", TaskId: "task-r18-restart", RunId: "run-1", StepId: "step-2",
		Action: "write", Params: []byte(conflictParams), IdempotencyKey: idem, Requester: tok2, Approval: cred,
		DeadlineMs: time.Now().Add(5000 * time.Millisecond).UnixMilli(), TraceId: "trace-r18-restart", ToolName: "selfops.restart_runtime",
	}
	_ = conflictDigest
	ctx4, cancel4 := context.WithTimeout(context.Background(), 3*time.Second)
	conflict, err := a2.Gateway.SendCommandAndWaitReceipt(ctx4, conflictCmd)
	cancel4()
	if err != nil {
		t.Fatalf("conflict command: %v", err)
	}
	if conflict.Decision != "denied" || !strings.Contains(conflict.Reason, "idempotency_key_conflict") {
		t.Fatalf("same-key different-args not denied: %+v", conflict)
	}

	unknownKey := "idem-r18-unknown-inprogress"
	unknownParams := `{"target":"agentd","reason":"stuck in progress"}`
	unknownDigest, _ := sign.DigestJSON([]byte(unknownParams))
	unknownRec := map[string]any{
		"idempotency_key": unknownKey, "args_digest": unknownDigest, "command_id": "cmd-r18-unknown",
		"task_id": "task-r18-unknown", "run_id": "run-1", "step_id": "step-1", "tool_name": "selfops.restart_runtime",
		"target": "agentd", "state": "in_progress", "boot_id_before": a2.SelfAnchor.BootID(),
		"requested_at_ms": time.Now().UnixMilli(), "trace_id": "trace-r18-unknown",
	}
	rawUnknown, _ := json.Marshal(unknownRec)
	if err := a2.Store.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).Put([]byte("self_anchor:idem:"+unknownKey), rawUnknown)
	}); err != nil {
		t.Fatal(err)
	}
	knownStep := &orchestration.StepState{
		StepID: "step-1", Index: 0, ToolName: "selfops.restart_runtime", Params: json.RawMessage(unknownParams),
		TouchpointID: "self-anchor", SideEffect: "REVERSIBLE_WRITE", Status: orchestration.StepReconciling,
		ArgsDigest: unknownDigest, IdempotencyKey: unknownKey,
	}
	unknownTask := r18SelfAnchorTaskState("task-r18-unknown", "run-1", cfg.Budgets.Default)
	unknownTask.Status = orchestration.TaskRunning
	unknownTask.Steps = []*orchestration.StepState{knownStep}
	if err := a2.State.CreateTask(unknownTask); err != nil {
		t.Fatal(err)
	}
	_, recErr := a2.Activities.ReconcileStep(context.Background(), orchestration.ReconcileInput{TaskID: "task-r18-unknown", RunID: "run-1", StepID: "step-1"})
	if recErr == nil || !strings.Contains(recErr.Error(), "reconcile_in_progress_timeout") {
		t.Fatalf("in-progress record should time out for unknown handling, got %v", recErr)
	}
	if err := a2.Activities.MarkUnknown(context.Background(), orchestration.MarkUnknownInput{
		TaskID: "task-r18-unknown", RunID: "run-1", StepID: "step-1", Reason: recErr.Error(),
	}); err != nil {
		t.Fatal(err)
	}
	finalUnknown, _, _ := a2.State.GetTask("task-r18-unknown")
	urec, ufound, _ := a2.State.GetUnknown("task-r18-unknown", "run-1", "step-1")
	if finalUnknown.Status != orchestration.TaskFailed || finalUnknown.Reason != "manual_reconciliation_required" || !ufound || urec.Status != "pending_manual_reconciliation" {
		t.Fatalf("unknown handling not persisted: task=%+v unknown=%+v", finalUnknown, urec)
	}
	if verify, verr := a2.Audit.Verify(); verr != nil || !verify.Valid {
		t.Fatalf("audit chain invalid: %+v err=%v", verify, verr)
	}
}

func TestR18RestartRequiresApprovalAndPrimitiveAvailable(t *testing.T) {
	cfg := r18SelfAnchorBaseConfig(t)
	cfg.Approvers.Allowed = []string{"user/approver"}
	cfg.ApplyDefaults()
	fake := &r18FakeRestart{available: false}
	a, err := app.New(cfg, app.Options{TemporalDisabled: true, ControlDisabled: true, SelfRestart: fake})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Stop)
	r18WaitSelfAnchor(t, a)
	tok, err := a.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: "user/it-ops", DeptID: "it-ops", Scope: []string{"selfops.restart"},
		MaxSensitivity: "S1", TaskID: "task-r18-noappr", RunID: "run-1", TouchpointID: "self-anchor",
	})
	if err != nil {
		t.Fatal(err)
	}
	params := `{"target":"agentd","reason":"no approval"}`
	idem := governance.IdempotencyKey("task-r18-noappr", "run-1", "step-1")
	cmd := &pb.Command{
		CommandId: "cmd-r18-noappr", IntentId: "task:task-r18-noappr", TaskId: "task-r18-noappr", RunId: "run-1", StepId: "step-1",
		Action: "write", Params: []byte(params), IdempotencyKey: idem, Requester: tok,
		DeadlineMs: time.Now().Add(5000 * time.Millisecond).UnixMilli(), TraceId: "trace-r18-noappr", ToolName: "selfops.restart_runtime",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	rcpt, err := a.Gateway.SendCommandAndWaitReceipt(ctx, cmd)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	if rcpt.Decision != "needs_approval" || rcpt.Outcome != "failed" || rcpt.Reason != "approval_required" {
		t.Fatalf("missing approval must yield needs_approval: %+v", rcpt)
	}
	if fake.triggered != 0 {
		t.Fatalf("primitive triggered without approval")
	}
	_, cred, _, err := a.Gov.DecideApprovalAs("", "approved", governance.ApproverIdentity{Subject: "user/approver", Roles: []string{"approver"}}, "x")
	if err == nil || cred != nil {
		t.Fatal("unexpected empty approval")
	}
	ap, err := a.Gov.CreateApproval("task-r18-noappr", "run-1", "step-1", "self-anchor", "user/it-ops", "it-ops", "northbound-v1", "trace-r18-noappr", &governance.ApprovalRequirement{
		ToolName: "selfops.restart_runtime", ArgsDigest: mustDigest(t, params), IdempotencyKey: idem,
		SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "restart no primitive", Rollback: "none",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, cred, _, err = a.Gov.DecideApprovalAs(ap.ApprovalID, "approved", governance.ApproverIdentity{Subject: "user/approver", Roles: []string{"approver"}}, "approved for primitive check")
	if err != nil {
		t.Fatal(err)
	}
	cmd2 := proto.Clone(cmd).(*pb.Command)
	cmd2.CommandId = "cmd-r18-noappr-2"
	cmd2.Approval = cred
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	rcpt2, err := a.Gateway.SendCommandAndWaitReceipt(ctx2, cmd2)
	cancel2()
	if err != nil {
		t.Fatal(err)
	}
	if rcpt2.Decision != "denied" || rcpt2.Outcome != "failed" || !strings.Contains(rcpt2.Reason, "restart_unavailable") {
		t.Fatalf("unavailable primitive should fail closed: %+v", rcpt2)
	}
	if fake.triggered != 0 {
		t.Fatalf("unavailable primitive triggered")
	}
}

func mustDigest(t *testing.T, raw string) string {
	t.Helper()
	d, err := sign.DigestJSON([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return d
}
