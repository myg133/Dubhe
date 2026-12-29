package tests

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/client"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"agentos/core/app"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/orchestration"
	"agentos/core/store"
	sys "agentos/demo/system"
	"agentos/shared/sign"
	"agentos/shared/temporalcli"
	"agentos/touchpoint"
)

type ms10TemporalProc struct {
	bin     string
	dir     string
	addr    string
	port    string
	ns      string
	dbPath  string
	logFile *os.File
	cmd     *exec.Cmd
	extra   []string
}

func startMS10TemporalProc(t *testing.T, opts ...string) *ms10TemporalProc {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	bin, err := temporalcli.Locate(root)
	if err != nil {
		t.Skipf("temporal binary unavailable: %v", err)
	}
	addr := freeAddr(t)
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	logFile, err := os.OpenFile(filepath.Join(dir, "temporal.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	p := &ms10TemporalProc{bin: bin, dir: dir, addr: addr, port: port, ns: "default", dbPath: filepath.Join(dir, "temporal.db"), logFile: logFile, extra: opts}
	p.start(t)
	t.Cleanup(func() {
		p.stop()
		_ = logFile.Close()
	})
	return p
}

func (p *ms10TemporalProc) start(t *testing.T) {
	t.Helper()
	args := []string{"server", "start-dev", "--headless", "--ip", "127.0.0.1", "--port", p.port, "--db-filename", p.dbPath}
	if p.ns != "" && p.ns != "default" {
		args = append(args, "--namespace", p.ns)
	}
	args = append(args, p.extra...)
	cmd := exec.Command(p.bin, args...)
	cmd.Dir = p.dir
	cmd.Stdout = p.logFile
	cmd.Stderr = p.logFile
	if err := cmd.Start(); err != nil {
		t.Fatalf("start temporal: %v", err)
	}
	p.cmd = cmd
	deadline := time.Now().Add(45 * time.Second)
	for {
		conn, derr := net.DialTimeout("tcp", p.addr, 250*time.Millisecond)
		if derr == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			raw, _ := os.ReadFile(filepath.Join(p.dir, "temporal.log"))
			t.Fatalf("temporal not ready at %s: %s", p.addr, string(raw))
		}
		time.Sleep(120 * time.Millisecond)
	}
}

func (p *ms10TemporalProc) stop() {
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
		_, _ = p.cmd.Process.Wait()
		p.cmd = nil
	}
}

type ms10TemporalEnv struct {
	App  *app.App
	Sys  *sys.System
	TP   *touchpoint.Touchpoint
	Cfg  *config.Config
	TPID string
}

func startMS10TemporalEnv(t *testing.T, temporalAddr string, mutateCore func(*config.Config)) *ms10TemporalEnv {
	t.Helper()
	tpID := "tp-ms10-temporal"
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator(tpID)(cfg)
	cfg.Temporal = config.TemporalConfig{Address: temporalAddr, Namespace: "default", TaskQueue: "agent-os-core"}
	cfg.ColdStart = config.ColdStartConfig{ExpectedTouchpoints: []string{tpID}, MaxWaitMs: 15000}
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	if mutateCore != nil {
		mutateCore(cfg)
	}
	cfg.ApplyDefaults()
	cfg.KeyFile = filepath.Join(cfg.DataDir, "core.key")
	a, err := app.New(cfg, app.Options{TemporalDisabled: false, ControlDisabled: true})
	if err != nil {
		t.Fatalf("start temporal core: %v", err)
	}
	t.Cleanup(a.Stop)
	demoURL, mcpURL, demoSystem := startDemoEnv(t)
	tp := startRealTouchpoint(t, tpID, a.GRPCAddr(), demoURL, mcpURL, keyPath, nil)
	waitTouchpointActive(t, a, tpID)
	waitUntil(t, 15*time.Second, "cold start ended", func() bool {
		return !a.Gateway.Status().ColdStart
	})
	return &ms10TemporalEnv{App: a, Sys: demoSystem, TP: tp, Cfg: cfg, TPID: tpID}
}

func ms10StartTask(t *testing.T, a *app.App, cfg *config.Config, tpID, alertID, ticketID, eventID, dedupKey string) (string, error) {
	t.Helper()
	req := funnel.TaskStartRequest{
		TriggerID: "trg-alert", PolicyVersion: "trg-alert@v1", DeptID: "it-ops", Requester: "requester",
		RequesterScope: []string{"alerting.read", "alerting.ticket.ack"}, MaxSensitivity: "S1",
		SourceTouchpoint: tpID, Source: "alerting", EventID: eventID, EventType: "alert.raised",
		EventCursor: 1, DedupKey: dedupKey, TraceID: "trace-ms10-" + eventID, IntentSummary: "handle " + alertID + " and " + ticketID,
		TargetSkill: "alert-triage", SkillVersion: "1.0.0", ModelTier: "mock",
		Budget:       cfg.Triggers[0].Budget,
		OccurredAtMs: time.Now().UnixMilli(),
		EventContext: map[string]any{
			"source": "alerting", "event_type": "alert.raised", "priority": "NORMAL", "sensitivity": "S1",
			"event_id": eventID, "occurred_at_ms": time.Now().UnixMilli(),
			"payload": map[string]any{"alert_id": alertID, "ticket_id": ticketID, "severity": 1},
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return a.Starter.StartTask(ctx, req)
}

func ms10WaitTaskStatus(t *testing.T, a *app.App, taskID string, timeout time.Duration, statuses ...string) *orchestration.TaskState {
	t.Helper()
	want := map[string]bool{}
	for _, s := range statuses {
		want[s] = true
	}
	var last *orchestration.TaskState
	waitUntil(t, timeout, "task "+taskID+" status "+strings.Join(statuses, "/"), func() bool {
		task, ok, err := a.State.GetTask(taskID)
		if err != nil || !ok {
			return false
		}
		last = task
		return want[task.Status]
	})
	return last
}

func ms10WaitApprovalReady(t *testing.T, a *app.App, taskID string, timeout time.Duration) *orchestration.TaskState {
	t.Helper()
	var ready *orchestration.TaskState
	waitUntil(t, timeout, "task "+taskID+" waiting approval with approval id", func() bool {
		task, ok, err := a.State.GetTask(taskID)
		if err != nil || !ok {
			return false
		}
		if task.Status == orchestration.TaskWaitingApproval && len(task.ApprovalIDs) > 0 {
			ready = task
			return true
		}
		return false
	})
	return ready
}

func ms10ApproveAndSignal(t *testing.T, a *app.App, orch *orchestration.Orchestrator, taskID string) error {
	t.Helper()
	task, ok, err := a.State.GetTask(taskID)
	if err != nil || !ok {
		t.Fatalf("load task for approval: ok=%v err=%v", ok, err)
	}
	if len(task.ApprovalIDs) == 0 {
		t.Fatalf("task has no approval id")
	}
	approvalID := task.ApprovalIDs[len(task.ApprovalIDs)-1]
	rec, cred, final, err := a.Gov.DecideApproval(approvalID, "approved", "approver-a", "temporal drill approval")
	if err != nil || !final || cred == nil {
		t.Fatalf("decide approval: final=%v cred=%v err=%v", final, cred, err)
	}
	raw, err := store.MarshalProto(cred)
	if err != nil {
		t.Fatal(err)
	}
	sig := orchestration.ApprovalSignal{
		ApprovalID: approvalID, Decision: "approved", Approvers: append([]string(nil), rec.Approvers...),
		CredentialJSON: raw, ArgsDigest: rec.ArgsDigest,
	}
	deadline := time.Now().Add(20 * time.Second)
	var lastErr error
	for {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		err := orch.SignalApproval(sctx, taskID, sig)
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return lastErr
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestMS10TemporalWorkerKillReplayRecovery(t *testing.T) {
	proc := startMS10TemporalProc(t)
	env := startMS10TemporalEnv(t, proc.addr, nil)
	alert, ticket := env.Sys.CreateAlert("ms10 worker kill", 3, "svc")
	taskID, err := ms10StartTask(t, env.App, env.Cfg, env.TPID, alert.ID, ticket.ID, "evt-worker-kill", "dedup-worker-kill")
	if err != nil {
		t.Fatalf("start task: %v", err)
	}
	ms10WaitApprovalReady(t, env.App, taskID, 20*time.Second)
	env.App.Orchestrator.Stop()
	replacement := orchestration.NewOrchestrator(env.Cfg, env.App.State, env.App.Activities)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := replacement.Start(ctx); err != nil {
		t.Fatalf("restart worker after kill: %v", err)
	}
	env.App.Orchestrator = replacement
	if err := ms10ApproveAndSignal(t, env.App, replacement, taskID); err != nil {
		t.Fatalf("signal approval after worker restart: %v", err)
	}
	ms10WaitTaskStatus(t, env.App, taskID, 20*time.Second, orchestration.TaskSucceeded, orchestration.TaskFailed)
	final, _, _ := env.App.State.GetTask(taskID)
	if final.Status != orchestration.TaskSucceeded {
		t.Fatalf("task did not succeed after worker replay recovery: status=%s reason=%s", final.Status, final.Reason)
	}
	tk, ok := env.Sys.GetTicket(ticket.ID)
	if !ok || tk.Status != sys.TicketStatusAcknowledged {
		t.Fatalf("side effect not applied exactly once after worker recovery: ok=%v status=%s", ok, tk.Status)
	}
}

func TestMS10TemporalUnavailableRejectsNewAndPausesInflight(t *testing.T) {
	proc := startMS10TemporalProc(t)
	env := startMS10TemporalEnv(t, proc.addr, nil)
	alert, ticket := env.Sys.CreateAlert("ms10 outage", 3, "svc")
	taskID, err := ms10StartTask(t, env.App, env.Cfg, env.TPID, alert.ID, ticket.ID, "evt-outage-1", "dedup-outage-1")
	if err != nil {
		t.Fatalf("start first task: %v", err)
	}
	ms10WaitApprovalReady(t, env.App, taskID, 20*time.Second)
	before, err := env.App.State.ListTasks()
	if err != nil {
		t.Fatal(err)
	}
	proc.stop()
	time.Sleep(400 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	_, err = env.App.Starter.StartTask(ctx, funnel.TaskStartRequest{
		TriggerID: "trg-alert", PolicyVersion: "trg-alert@v1", DeptID: "it-ops", Requester: "requester",
		RequesterScope: []string{"alerting.read", "alerting.ticket.ack"}, MaxSensitivity: "S1",
		SourceTouchpoint: env.TPID, Source: "alerting", EventID: "evt-outage-2", EventType: "alert.raised",
		EventCursor: 2, DedupKey: "dedup-outage-2", TraceID: "trace-ms10-evt-outage-2", IntentSummary: "handle outage task 2",
		TargetSkill: "alert-triage", SkillVersion: "1.0.0", ModelTier: "mock", Budget: env.Cfg.Triggers[0].Budget,
		EventContext: map[string]any{"payload": map[string]any{"alert_id": alert.ID, "ticket_id": ticket.ID}},
	})
	cancel()
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "temporal") {
		t.Fatalf("new task must be rejected while Temporal unavailable: %v", err)
	}
	after, err := env.App.State.ListTasks()
	if err != nil || len(after) != len(before) {
		t.Fatalf("rejected task must not be persisted: before=%d after=%d err=%v", len(before), len(after), err)
	}
	paused, ok, err := env.App.State.GetTask(taskID)
	if err != nil || !ok || paused.Status != orchestration.TaskWaitingApproval {
		t.Fatalf("in-flight task must stay paused in waiting_approval: ok=%v status=%s err=%v", ok, paused.Status, err)
	}
	time.Sleep(300 * time.Millisecond)
	if again, _, _ := env.App.State.GetTask(taskID); again.Status != orchestration.TaskWaitingApproval {
		t.Fatalf("in-flight task changed while Temporal down: status=%s", again.Status)
	}
	proc.start(t)
	if err := ms10ApproveAndSignal(t, env.App, env.App.Orchestrator, taskID); err != nil {
		t.Fatalf("signal approval after Temporal restart: %v", err)
	}
	ms10WaitTaskStatus(t, env.App, taskID, 25*time.Second, orchestration.TaskSucceeded, orchestration.TaskFailed)
	final, _, _ := env.App.State.GetTask(taskID)
	if final.Status != orchestration.TaskSucceeded {
		t.Fatalf("in-flight task did not resume after Temporal restart: status=%s reason=%s", final.Status, final.Reason)
	}
}

func ms10CompatActivityV1(ctx workflow.Context) (string, error) {
	ao := workflow.ActivityOptions{StartToCloseTimeout: 5 * time.Second, RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 1}}
	ctx = workflow.WithActivityOptions(ctx, ao)
	var out string
	if err := workflow.ExecuteActivity(ctx, ms10CompatActivityActivity).Get(ctx, &out); err != nil {
		return "", err
	}
	return "v1-" + out, nil
}

func ms10CompatActivityV2(ctx workflow.Context) (string, error) {
	version := workflow.GetVersion(ctx, "ms10-compat-v2", workflow.DefaultVersion, 1)
	ao := workflow.ActivityOptions{StartToCloseTimeout: 5 * time.Second, RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 1}}
	ctx = workflow.WithActivityOptions(ctx, ao)
	var out string
	if version == workflow.DefaultVersion {
		if err := workflow.ExecuteActivity(ctx, ms10CompatActivityActivity).Get(ctx, &out); err != nil {
			return "", err
		}
		return "v1-" + out, nil
	}
	if err := workflow.ExecuteActivity(ctx, ms10CompatActivityActivityV2).Get(ctx, &out); err != nil {
		return "", err
	}
	return "v2-" + out, nil
}

func ms10CompatActivityActivity(ctx context.Context) (string, error)   { return "ok", nil }
func ms10CompatActivityActivityV2(ctx context.Context) (string, error) { return "ok2", nil }

func ms10FetchHistory(t *testing.T, c client.Client, namespace, workflowID, runID string) *historypb.History {
	t.Helper()
	iter := c.GetWorkflowHistory(context.Background(), workflowID, runID, false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	hist := &historypb.History{}
	for iter.HasNext() {
		ev, err := iter.Next()
		if err != nil {
			t.Fatalf("read workflow history: %v", err)
		}
		hist.Events = append(hist.Events, ev)
	}
	if len(hist.Events) == 0 {
		t.Fatalf("empty workflow history")
	}
	return hist
}

func TestMS10TemporalWorkflowVersionCompatibilityReplay(t *testing.T) {
	proc := startMS10TemporalProc(t)
	c, err := client.Dial(client.Options{HostPort: proc.addr, Namespace: "default"})
	if err != nil {
		t.Fatalf("dial temporal: %v", err)
	}
	defer c.Close()
	queue := "ms10-compat"
	w1 := worker.New(c, queue, worker.Options{})
	w1.RegisterWorkflowWithOptions(ms10CompatActivityV1, workflow.RegisterOptions{Name: "MS10CompatWorkflow"})
	w1.RegisterActivity(ms10CompatActivityActivity)
	if err := w1.Start(); err != nil {
		t.Fatalf("start v1 worker: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	wfID := "ms10-compat-v1"
	run, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: wfID, TaskQueue: queue}, "MS10CompatWorkflow")
	if err != nil {
		w1.Stop()
		t.Fatalf("execute v1 workflow: %v", err)
	}
	var res string
	if err := run.Get(ctx, &res); err != nil || res != "v1-ok" {
		w1.Stop()
		t.Fatalf("v1 result=%q err=%v", res, err)
	}
	histV1 := ms10FetchHistory(t, c, "default", wfID, run.GetRunID())
	w1.Stop()
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(ms10CompatActivityV2, workflow.RegisterOptions{Name: "MS10CompatWorkflow"})
	quiet := tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := replayer.ReplayWorkflowHistory(quiet, histV1); err != nil {
		t.Fatalf("v2 must replay old v1 history deterministically: %v", err)
	}
	w2 := worker.New(c, queue, worker.Options{})
	w2.RegisterWorkflowWithOptions(ms10CompatActivityV2, workflow.RegisterOptions{Name: "MS10CompatWorkflow"})
	w2.RegisterActivity(ms10CompatActivityActivity)
	w2.RegisterActivity(ms10CompatActivityActivityV2)
	if err := w2.Start(); err != nil {
		t.Fatalf("start v2 worker: %v", err)
	}
	defer w2.Stop()
	wfID2 := "ms10-compat-v2"
	run2, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: wfID2, TaskQueue: queue}, "MS10CompatWorkflow")
	if err != nil {
		t.Fatalf("execute v2 workflow: %v", err)
	}
	var res2 string
	if err := run2.Get(ctx, &res2); err != nil || res2 != "v2-ok2" {
		t.Fatalf("v2 result=%q err=%v", res2, err)
	}
	histV2 := ms10FetchHistory(t, c, "default", wfID2, run2.GetRunID())
	if err := replayer.ReplayWorkflowHistory(quiet, histV2); err != nil {
		t.Fatalf("v2 history replay failed: %v", err)
	}
}
