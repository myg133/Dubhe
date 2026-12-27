package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"

	"agentos/core/app"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/orchestration"
	sys "agentos/demo/system"
	"agentos/shared/sign"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type ms04TwoTPEnv struct {
	a    *app.App
	sysA *sys.System
	sysB *sys.System
	tpA  *touchpoint.Touchpoint
	tpB  *touchpoint.Touchpoint
}

func ms04Trigger(triggerID, tpID string) config.TriggerConfig {
	return config.TriggerConfig{
		TriggerID: triggerID, Enabled: true, DeptID: "it-ops", Requester: "requester",
		RequesterScope: []string{"alerting.read", "alerting.ticket.ack"}, MaxSensitivity: "S1",
		SourceTouchpoint: tpID, Source: "alerting", EventType: "alert.raised",
		Conditions:  []config.Condition{{Field: "payload.severity", Op: "lte", Value: 2}},
		TargetSkill: "alert-triage", ModelTier: "mock",
		IntentTemplate:    "handle {{payload.alert_id}}",
		Budget:            config.BudgetConfig{MaxToolCalls: 8, MaxWallTimeMs: 60000},
		WakeupQuotaPerMin: 1000, PolicyVersion: triggerID + "@v1",
	}
}

func startMS04TwoTouchpoints(t *testing.T) *ms04TwoTPEnv {
	t.Helper()
	keys := map[string]*sign.KeyPair{}
	keyPaths := map[string]string{}
	for _, id := range []string{"tp-a", "tp-b"} {
		kp, err := sign.GenerateKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		keys[id] = kp
		p := filepath.Join(t.TempDir(), id+".key")
		if err := kp.Save(p); err != nil {
			t.Fatal(err)
		}
		keyPaths[id] = p
	}
	cfg := baseCoreConfig(t)
	cfg.Funnel.Rules = []config.FunnelRule{{ID: "alerting-alert-raised", Source: "alerting", EventType: "alert.raised"}}
	cfg.Triggers = []config.TriggerConfig{ms04Trigger("trg-a", "tp-a"), ms04Trigger("trg-b", "tp-b")}
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{
		{TouchpointID: "tp-a", OwnerDept: "it-ops", Scope: "dept-private", PublicKey: sign.EncodePublicKey(keys["tp-a"].Public)},
		{TouchpointID: "tp-b", OwnerDept: "it-ops", Scope: "dept-private", PublicKey: sign.EncodePublicKey(keys["tp-b"].Public)},
	}
	a, _ := startCore(t, cfg)
	urlA, mcpA, sA := startDemoEnv(t)
	urlB, mcpB, sB := startDemoEnv(t)
	tpA := startRealTouchpoint(t, "tp-a", a.GRPCAddr(), urlA, mcpA, keyPaths["tp-a"], func(tc *touchpoint.Config) {
		tc.ReconnectMinMs = 60000
		tc.ReconnectMaxMs = 60000
		tc.Skills.WatchIntervalMs = 60000
	})
	tpB := startRealTouchpoint(t, "tp-b", a.GRPCAddr(), urlB, mcpB, keyPaths["tp-b"], func(tc *touchpoint.Config) {
		tc.ReconnectMinMs = 60000
		tc.ReconnectMaxMs = 60000
		tc.Skills.WatchIntervalMs = 60000
		tc.MCPServerName = "alerting-b"
		tc.Skills.Current = map[string]string{"alert-triage": "0.9.0"}
		tc.ToolContracts["alerting.ack_ticket"] = touchpoint.ToolContractConfig{
			Permissions: []string{"alerting.ticket.ack"}, Sensitivity: "S1", Rollback: "none",
		}
	})
	waitTouchpointActive(t, a, "tp-a")
	waitTouchpointActive(t, a, "tp-b")
	return &ms04TwoTPEnv{a: a, sysA: sA, sysB: sB, tpA: tpA, tpB: tpB}
}

func ms04SendRead(e *ms04TwoTPEnv, tpID, alertID string) (*pb.Receipt, error) {
	tok, err := e.a.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: "requester", DeptID: "it-ops", Scope: []string{"alerting.read", "alerting.ticket.ack"},
		MaxSensitivity: "S1", TouchpointID: tpID,
	})
	if err != nil {
		return nil, err
	}
	params := []byte(fmt.Sprintf(`{"alert_id":%q}`, alertID))
	cmd := &pb.Command{
		CommandId: "cmd-ms04-read-" + tpID + "-" + alertID, Action: "read", ToolName: "alerting.get_alert",
		Params: params, IdempotencyKey: "idem-ms04-read-" + tpID + "-" + alertID, Requester: tok,
		DeadlineMs: time.Now().Add(time.Minute).UnixMilli(), TraceId: "trace-ms04-read",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	return e.a.Gateway.SendCommandAndWaitReceipt(ctx, cmd)
}

func ms04ReadCommand(t *testing.T, e *ms04TwoTPEnv, tpID, alertID string) *pb.Receipt {
	t.Helper()
	receipt, err := ms04SendRead(e, tpID, alertID)
	if err != nil {
		t.Fatalf("read command to %s failed: %v", tpID, err)
	}
	return receipt
}

func ms04WriteCommand(t *testing.T, e *ms04TwoTPEnv, tpID, taskID, ticketID string) *pb.Receipt {
	t.Helper()
	params, err := json.Marshal(map[string]any{"ticket_id": ticketID, "actor": "requester", "note": "ms04 routing"})
	if err != nil {
		t.Fatal(err)
	}
	digest, err := sign.DigestJSON(params)
	if err != nil {
		t.Fatal(err)
	}
	idem := "idem-ms04-write-" + tpID + "-" + ticketID
	rec, err := e.a.Gov.CreateApproval(taskID, "run-1", "step-1", tpID, "requester", "it-ops", "trg-a@v1", "trace-ms04-write",
		&governance.ApprovalRequirement{
			ToolName: "alerting.ack_ticket", ArgsDigest: digest, IdempotencyKey: idem,
			SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write",
			Summary: "ms04 routing", Rollback: "manual reopen",
		})
	if err != nil {
		t.Fatal(err)
	}
	_, cred, final, err := e.a.Gov.DecideApproval(rec.ApprovalID, "approved", "approver-a", "ok")
	if err != nil || !final || cred == nil {
		t.Fatalf("approval finalize: final=%v cred=%v err=%v", final, cred, err)
	}
	tok, err := e.a.Gov.IssueRequesterToken(governance.TokenClaims{
		Subject: "requester", DeptID: "it-ops", Scope: []string{"alerting.read", "alerting.ticket.ack"},
		MaxSensitivity: "S1", TaskID: taskID, RunID: "run-1", TouchpointID: tpID,
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := &pb.Command{
		CommandId: "cmd-" + idem, IntentId: "task:" + taskID, TaskId: taskID, RunId: "run-1", StepId: "step-1",
		Action: "write", ToolName: "alerting.ack_ticket", Params: params, IdempotencyKey: idem,
		Requester: tok, Approval: cred, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(), TraceId: "trace-ms04-write",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	receipt, err := e.a.Gateway.SendCommandAndWaitReceipt(ctx, cmd)
	if err != nil {
		t.Fatalf("write command to %s failed: %v", tpID, err)
	}
	return receipt
}

func TestMS04MultiTouchpointRegistrationAndRouting(t *testing.T) {
	e := startMS04TwoTouchpoints(t)
	infoA, okA := e.a.Registry.Get("tp-a")
	infoB, okB := e.a.Registry.Get("tp-b")
	if !okA || !okB || !infoA.Connected || !infoB.Connected {
		t.Fatalf("both touchpoints should be registered and connected: a=%v b=%v", okA, okB)
	}
	if infoA.ManifestVersion == infoB.ManifestVersion {
		t.Fatalf("two touchpoints must have independent manifests, both got %s", infoA.ManifestVersion)
	}
	if err := sign.VerifyManifest(infoA.PublicKey, infoA.Manifest); err != nil {
		t.Fatalf("manifest A signature: %v", err)
	}
	if err := sign.VerifyManifest(infoB.PublicKey, infoB.Manifest); err != nil {
		t.Fatalf("manifest B signature: %v", err)
	}
	if len(infoA.Skills) != 1 || len(infoB.Skills) != 1 {
		t.Fatalf("expected one skill on each touchpoint, got a=%d b=%d", len(infoA.Skills), len(infoB.Skills))
	}
	if infoA.Skills[0].Version != "1.0.0" || infoB.Skills[0].Version != "0.9.0" {
		t.Fatalf("independent skill versions expected 1.0.0/0.9.0, got %s/%s", infoA.Skills[0].Version, infoB.Skills[0].Version)
	}
	if infoA.Skills[0].Digest == infoB.Skills[0].Digest {
		t.Fatalf("skill digests must be independent, both %s", infoA.Skills[0].Digest)
	}
	toolA := infoA.Tools["alerting.ack_ticket"]
	toolB := infoB.Tools["alerting.ack_ticket"]
	if toolA == nil || toolB == nil {
		t.Fatalf("missing alerting.ack_ticket tool contract on one touchpoint")
	}
	if toolA.Rollback != "manual reopen" || toolB.Rollback != "none" {
		t.Fatalf("independent tool contracts expected rollback manual reopen/none, got %q/%q", toolA.Rollback, toolB.Rollback)
	}
	if toolA.McpServer != "alerting-test" || toolB.McpServer != "alerting-b" {
		t.Fatalf("independent mcp server bindings expected alerting-test/alerting-b, got %q/%q", toolA.McpServer, toolB.McpServer)
	}

	alertA1, ticketA1 := e.sysA.CreateAlert("alpha-only", 1, "svc")
	alertB1, ticketB1 := e.sysB.CreateAlert("beta-first", 1, "svc")
	alertB2, ticketB2 := e.sysB.CreateAlert("beta-second", 1, "svc")

	readA := ms04ReadCommand(t, e, "tp-a", alertA1.ID)
	if readA.TouchpointId != "tp-a" || readA.Outcome != "succeeded" || !strings.Contains(readA.ResultJson, "alpha-only") {
		t.Fatalf("tp-a read routing failed: touchpoint=%s outcome=%s result=%s", readA.TouchpointId, readA.Outcome, readA.ResultJson)
	}
	readAMissing := ms04ReadCommand(t, e, "tp-a", alertB2.ID)
	if readAMissing.TouchpointId != "tp-a" || readAMissing.Outcome != "failed" {
		t.Fatalf("tp-a must not see tp-b data: touchpoint=%s outcome=%s result=%s", readAMissing.TouchpointId, readAMissing.Outcome, readAMissing.ResultJson)
	}
	readB := ms04ReadCommand(t, e, "tp-b", alertB2.ID)
	if readB.TouchpointId != "tp-b" || readB.Outcome != "succeeded" || !strings.Contains(readB.ResultJson, "beta-second") {
		t.Fatalf("tp-b read routing failed: touchpoint=%s outcome=%s result=%s", readB.TouchpointId, readB.Outcome, readB.ResultJson)
	}

	writeB := ms04WriteCommand(t, e, "tp-b", "task-ms04-write-b", ticketB2.ID)
	if writeB.TouchpointId != "tp-b" || writeB.Decision != "allowed" || writeB.Outcome != "succeeded" || !writeB.SideEffect {
		t.Fatalf("tp-b write routing failed: touchpoint=%s decision=%s outcome=%s side_effect=%v reason=%s", writeB.TouchpointId, writeB.Decision, writeB.Outcome, writeB.SideEffect, writeB.Reason)
	}
	tkA1, _ := e.sysA.GetTicket(ticketA1.ID)
	tkB1, _ := e.sysB.GetTicket(ticketB1.ID)
	tkB2, _ := e.sysB.GetTicket(ticketB2.ID)
	if tkA1.Status != "open" || len(tkA1.Actions) != 0 {
		t.Fatalf("tp-a ticket must be untouched: status=%s actions=%d", tkA1.Status, len(tkA1.Actions))
	}
	if tkB1.Status != "open" || len(tkB1.Actions) != 0 {
		t.Fatalf("tp-b unrelated ticket must be untouched: status=%s actions=%d", tkB1.Status, len(tkB1.Actions))
	}
	if tkB2.Status != "acknowledged" || len(tkB2.Actions) != 1 {
		t.Fatalf("tp-b routed ticket should be acknowledged once: status=%s actions=%d", tkB2.Status, len(tkB2.Actions))
	}
	if alertA1.TicketID != ticketA1.ID || alertB1.TicketID != ticketB1.ID {
		t.Fatal("unexpected demo system bookkeeping")
	}
}

func TestMS04TouchpointDisconnectIsolation(t *testing.T) {
	e := startMS04TwoTouchpoints(t)
	alertA, ticketA := e.sysA.CreateAlert("alpha-task", 1, "svc")
	alertB, ticketB := e.sysB.CreateAlert("beta-task", 1, "svc")
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	budget := config.BudgetConfig{MaxToolCalls: 8, MaxWallTimeMs: 60000}
	taskID := "task-ms04-isolation"
	if err := e.a.State.CreateTask(makeTaskState(t, taskID, "run-1", "tp-b", budget, scope)); err != nil {
		t.Fatal(err)
	}
	input := taskWorkflowInput(taskID, "run-1", "tp-b", alertB.ID, ticketB.ID, budget, scope)
	input.Opts = orchestration.WorkflowOpts{
		CommandTimeoutMs: 4000, CommandMaxAttempts: 3,
		ReconcileTimeoutMs: 4000, ReconcileMaxAttempts: 2, ApprovalTimeoutMs: 120000,
	}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(e.a.Activities)
	disconnected := false
	tpBUsableAfterDisconnect := false
	approved := false
	env.RegisterDelayedCallback(func() {
		waitUntil(t, 6*time.Second, "task waiting approval before disconnecting tp-a", func() bool {
			tsk, ok, _ := e.a.State.GetTask(taskID)
			return ok && tsk.Status == orchestration.TaskWaitingApproval
		})
		if !e.a.Gateway.DisconnectTouchpoint("tp-a") {
			t.Error("tp-a should have an active connection to disconnect")
		}
		waitUntil(t, 4*time.Second, "tp-a disconnected while tp-b stays active", func() bool {
			if e.a.Gateway.TouchpointActive("tp-a") {
				return false
			}
			if !e.a.Gateway.TouchpointActive("tp-b") {
				return false
			}
			info, ok := e.a.Registry.Get("tp-a")
			return !ok || !info.Connected
		})
		disconnected = true
		receipt, readErr := ms04SendRead(e, "tp-b", alertB.ID)
		if readErr != nil {
			t.Errorf("read command to tp-b after tp-a disconnect failed: %v", readErr)
			return
		}
		tpBUsableAfterDisconnect = receipt.Outcome == "succeeded" && strings.Contains(receipt.ResultJson, "beta-task")
		tokA, err := e.a.Gov.IssueRequesterToken(governance.TokenClaims{
			Subject: "requester", DeptID: "it-ops", Scope: []string{"alerting.read"},
			MaxSensitivity: "S1", TouchpointID: "tp-a",
		})
		if err != nil {
			t.Errorf("issue token for tp-a: %v", err)
			return
		}
		cmdA := &pb.Command{
			CommandId: "cmd-ms04-down-a", Action: "read", ToolName: "alerting.get_alert",
			Params: []byte(fmt.Sprintf(`{"alert_id":%q}`, alertA.ID)), IdempotencyKey: "idem-ms04-down-a",
			Requester: tokA, DeadlineMs: time.Now().Add(time.Minute).UnixMilli(),
		}
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		_, err = e.a.Gateway.SendCommandAndWaitReceipt(ctx, cmdA)
		cancel()
		if err == nil || !strings.Contains(err.Error(), "touchpoint_unavailable") {
			t.Errorf("command to disconnected tp-a should fail with touchpoint_unavailable, got %v", err)
		}
		if approvePendingForTask(t, e.a.Gov, env, taskID, 1) {
			approved = true
		}
	}, 1500*time.Millisecond)
	env.ExecuteWorkflow(orchestration.TaskWorkflow, input)
	var res orchestration.TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if !disconnected || !tpBUsableAfterDisconnect || !approved {
		t.Fatalf("disconnect setup failed: disconnected=%v tpBUsable=%v approved=%v", disconnected, tpBUsableAfterDisconnect, approved)
	}
	if res.Status != orchestration.TaskSucceeded {
		t.Fatalf("committed task result=%s reason=%s, want succeeded", res.Status, res.Reason)
	}
	final, ok, err := e.a.State.GetTask(taskID)
	if err != nil || !ok || final.Status != orchestration.TaskSucceeded || !final.Reconciled {
		t.Fatalf("task should recover to succeeded/reconciled: ok=%v status=%s reconciled=%v err=%v", ok, final.Status, final.Reconciled, err)
	}
	if !strings.HasPrefix(final.SkillRef, "tp-b/alert-triage@0.9.0#") {
		t.Fatalf("task should be planned on tp-b skill 0.9.0, got %s", final.SkillRef)
	}
	for _, st := range final.Steps {
		if st.TouchpointID != "tp-b" {
			t.Fatalf("step %s routed to %s, want tp-b", st.StepID, st.TouchpointID)
		}
	}
	tkB, _ := e.sysB.GetTicket(ticketB.ID)
	if tkB.Status != "acknowledged" || len(tkB.Actions) != 1 {
		t.Fatalf("tp-b ticket after task: status=%s actions=%d", tkB.Status, len(tkB.Actions))
	}
	tkA, _ := e.sysA.GetTicket(ticketA.ID)
	if tkA.Status != "open" || len(tkA.Actions) != 0 {
		t.Fatalf("tp-a ticket must remain untouched: status=%s actions=%d", tkA.Status, len(tkA.Actions))
	}
	infoB, okB := e.a.Registry.Get("tp-b")
	if !okB || !infoB.Connected {
		t.Fatalf("tp-b should stay connected after tp-a disconnect: ok=%v", okB)
	}
	if e.tpA.Status().ConnectionState == "active" {
		t.Fatalf("tp-a should not be active after forced disconnect, state=%s", e.tpA.Status().ConnectionState)
	}
}
