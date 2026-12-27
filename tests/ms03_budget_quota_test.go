package tests

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func readSteps(alertID, ticketID string) []inference.PlannedStep {
	return []inference.PlannedStep{
		{ToolName: "alerting.get_alert", Params: map[string]any{"alert_id": alertID}, Reason: "read alert"},
		{ToolName: "alerting.get_ticket", Params: map[string]any{"ticket_id": ticketID}, Reason: "read ticket"},
	}
}

func TestMS03BudgetPauseApproveToolCalls(t *testing.T) {
	a, s, _, cfg := setupStandard(t, "tp-budget", nil, nil)
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	alert, ticket := s.CreateAlert("budget-pause", 1, "svc")
	budget := config.BudgetConfig{MaxToolCalls: 1, MaxWallTimeMs: 60000}
	taskID := "task-budget-1"
	if err := a.State.CreateTask(makeTaskState(t, taskID, "run-1", "tp-budget", budget, scope)); err != nil {
		t.Fatal(err)
	}
	steps := readSteps(alert.ID, ticket.ID)
	prov := &scriptedProvider{
		first:  newScriptedDecision(steps),
		second: newScriptedDecision(steps),
	}
	acts := &orchestration.Activities{Cfg: cfg, State: a.State, Reg: a.Registry, GW: a.Gateway, Gov: a.Gov, Inf: prov, Audit: a.Audit}
	input := taskWorkflowInput(taskID, "run-1", "tp-budget", alert.ID, ticket.ID, budget, scope)
	input.Opts.BudgetMode = "pause"
	input.Opts.BudgetTimeoutMs = 120000
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(acts)
	seenWaiting := false
	approved := false
	env.RegisterDelayedCallback(func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			tsk, ok, _ := a.State.GetTask(taskID)
			if ok && tsk.Status == orchestration.TaskWaitingBudget && tsk.BudgetStatus == "pending" {
				seenWaiting = true
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		env.SignalWorkflow(orchestration.SignalBudget, orchestration.BudgetSignal{
			Decision: "approved", Approver: "approver-a", Comment: "extend calls",
			Extend: config.BudgetConfig{MaxToolCalls: 2},
		})
		approved = true
	}, 2*time.Second)
	env.ExecuteWorkflow(orchestration.TaskWorkflow, input)
	var res orchestration.TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if !seenWaiting || !approved {
		t.Fatalf("task did not pause waiting_budget: seen=%v approved=%v", seenWaiting, approved)
	}
	if res.Status != orchestration.TaskSucceeded {
		t.Fatalf("workflow result=%s reason=%s, want succeeded", res.Status, res.Reason)
	}
	final, _, _ := a.State.GetTask(taskID)
	if final.Status != orchestration.TaskSucceeded || final.BudgetExtensions != 1 || final.BudgetStatus != "approved" {
		t.Fatalf("task after budget extension: status=%s extensions=%d budget_status=%s", final.Status, final.BudgetExtensions, final.BudgetStatus)
	}
	if final.Budget.MaxToolCalls != 3 || final.UsedToolCalls != 2 {
		t.Fatalf("budget/use mismatch: max_calls=%d used=%d", final.Budget.MaxToolCalls, final.UsedToolCalls)
	}
	decisions := auditDecisions(t, a.Audit)
	idxPaused := indexOf(decisions, "budget_paused")
	idxExtended := indexOf(decisions, "budget_extended")
	if idxPaused < 0 || idxExtended < 0 || idxPaused >= idxExtended {
		t.Fatalf("expected budget_paused before budget_extended: paused=%d extended=%d decisions=%v", idxPaused, idxExtended, decisions)
	}
}

func TestMS03BudgetPauseApproveWallTime(t *testing.T) {
	a, s, _, cfg := setupStandard(t, "tp-budget-wall", nil, nil)
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	alert, ticket := s.CreateAlert("budget-wall", 1, "svc")
	budget := config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 1}
	taskID := "task-budget-wall"
	task := makeTaskState(t, taskID, "run-1", "tp-budget-wall", budget, scope)
	task.CreatedAtMs = time.Now().Add(-5 * time.Second).UnixMilli()
	task.UpdatedAtMs = task.CreatedAtMs
	if err := a.State.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	steps := readSteps(alert.ID, ticket.ID)
	prov := &scriptedProvider{first: newScriptedDecision(steps), second: newScriptedDecision(steps)}
	acts := &orchestration.Activities{Cfg: cfg, State: a.State, Reg: a.Registry, GW: a.Gateway, Gov: a.Gov, Inf: prov, Audit: a.Audit}
	newInput := func() orchestration.TaskWorkflowInput {
		in := taskWorkflowInput(taskID, "run-1", "tp-budget-wall", alert.ID, ticket.ID, budget, scope)
		in.Opts.BudgetMode = "pause"
		in.Opts.BudgetTimeoutMs = 120000
		return in
	}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(acts)
	seenWaiting := false
	env.RegisterDelayedCallback(func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			tsk, ok, _ := a.State.GetTask(taskID)
			if ok && tsk.Status == orchestration.TaskWaitingBudget {
				seenWaiting = true
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		env.SignalWorkflow(orchestration.SignalBudget, orchestration.BudgetSignal{
			Decision: "approved", Approver: "approver-a",
			Extend: config.BudgetConfig{MaxWallTimeMs: 60000},
		})
	}, 2*time.Second)
	env.ExecuteWorkflow(orchestration.TaskWorkflow, newInput())
	var res orchestration.TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if !seenWaiting {
		t.Fatal("task did not pause on wall time exceeded")
	}
	if res.Status != orchestration.TaskSucceeded {
		t.Fatalf("workflow result=%s reason=%s, want succeeded", res.Status, res.Reason)
	}
	final, _, _ := a.State.GetTask(taskID)
	if final.Budget.MaxWallTimeMs != 60001 || final.UsedToolCalls != 2 || final.Status != orchestration.TaskSucceeded {
		t.Fatalf("final task budget/use wrong: %+v", final.Budget)
	}
}

func TestMS03BudgetFailureModeLegacy(t *testing.T) {
	a, s, _, cfg := setupStandard(t, "tp-budget-fail", nil, nil)
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	alert, ticket := s.CreateAlert("budget-fail", 1, "svc")
	budget := config.BudgetConfig{MaxToolCalls: 1, MaxWallTimeMs: 60000}
	taskID := "task-budget-fail"
	if err := a.State.CreateTask(makeTaskState(t, taskID, "run-1", "tp-budget-fail", budget, scope)); err != nil {
		t.Fatal(err)
	}
	steps := readSteps(alert.ID, ticket.ID)
	prov := &scriptedProvider{first: newScriptedDecision(steps), second: newScriptedDecision(steps)}
	acts := &orchestration.Activities{Cfg: cfg, State: a.State, Reg: a.Registry, GW: a.Gateway, Gov: a.Gov, Inf: prov, Audit: a.Audit}
	input := taskWorkflowInput(taskID, "run-1", "tp-budget-fail", alert.ID, ticket.ID, budget, scope)
	input.Opts.BudgetMode = "fail"
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(acts)
	env.ExecuteWorkflow(orchestration.TaskWorkflow, input)
	var res orchestration.TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if res.Status != orchestration.TaskFailed || !strings.Contains(res.Reason, "budget_exceeded") || !strings.Contains(res.Reason, "gate_rejected") {
		t.Fatalf("legacy budget failure path wrong: status=%s reason=%s", res.Status, res.Reason)
	}
	final, _, _ := a.State.GetTask(taskID)
	if final.Status != orchestration.TaskFailed || final.BudgetStatus == "pending" {
		t.Fatalf("task should fail without waiting_budget: status=%s budget_status=%s", final.Status, final.BudgetStatus)
	}
	if indexOf(auditDecisions(t, a.Audit), "budget_paused") >= 0 {
		t.Fatalf("legacy fail mode must not pause: %v", auditDecisions(t, a.Audit))
	}
}

func TestMS03BudgetTokensAndCost(t *testing.T) {
	a, s, _, cfg := setupStandard(t, "tp-budget-tok", func(cfg *config.Config) {
		cfg.Eval.BudgetLimits.MaxCostUsd = 20
	}, nil)
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	alert, ticket := s.CreateAlert("budget-token", 1, "svc")
	budget := config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxTokens: 100, MaxCostUsd: 0.5}
	taskID := "task-budget-tok"
	if err := a.State.CreateTask(makeTaskState(t, taskID, "run-1", "tp-budget-tok", budget, scope)); err != nil {
		t.Fatal(err)
	}
	oneStep := []inference.PlannedStep{{ToolName: "alerting.get_alert", Params: map[string]any{"alert_id": alert.ID}, Reason: "read alert"}}
	first := &inference.Decision{Summary: "first", Steps: oneStep, ModelProfile: "scripted-v1", TokenUsage: 500, CostUsd: 1.5}
	second := &inference.Decision{Summary: "second", Steps: oneStep, ModelProfile: "scripted-v1", TokenUsage: 100, CostUsd: 0.1}
	prov := &scriptedProvider{first: first, second: second}
	acts := &orchestration.Activities{Cfg: cfg, State: a.State, Reg: a.Registry, GW: a.Gateway, Gov: a.Gov, Inf: prov, Audit: a.Audit}
	input := taskWorkflowInput(taskID, "run-1", "tp-budget-tok", alert.ID, ticket.ID, budget, scope)
	input.Opts.BudgetMode = "pause"
	input.Opts.BudgetTimeoutMs = 120000
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(acts)
	seenWaiting := false
	env.RegisterDelayedCallback(func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			tsk, ok, _ := a.State.GetTask(taskID)
			if ok && tsk.Status == orchestration.TaskWaitingBudget {
				seenWaiting = true
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		env.SignalWorkflow(orchestration.SignalBudget, orchestration.BudgetSignal{
			Decision: "approved", Approver: "approver-a",
			Extend: config.BudgetConfig{MaxTokens: 1000, MaxCostUsd: 10},
		})
	}, 2*time.Second)
	env.ExecuteWorkflow(orchestration.TaskWorkflow, input)
	var res orchestration.TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if !seenWaiting || res.Status != orchestration.TaskSucceeded {
		t.Fatalf("token budget pause failed: waiting=%v status=%s reason=%s", seenWaiting, res.Status, res.Reason)
	}
	final, _, _ := a.State.GetTask(taskID)
	if final.TokenUsage != 600 || math.Abs(final.CostUsd-1.6) > 0.0001 {
		t.Fatalf("cumulative usage wrong: tokens=%d cost=%f", final.TokenUsage, final.CostUsd)
	}
	if final.Budget.MaxTokens != 1100 || math.Abs(final.Budget.MaxCostUsd-10.5) > 0.0001 {
		t.Fatalf("extended budget wrong: %+v", final.Budget)
	}
}

func TestMS03BudgetCostOnlyAndZeroUnlimited(t *testing.T) {
	a, s, _, cfg := setupStandard(t, "tp-budget-cost", func(cfg *config.Config) {
		cfg.Eval.BudgetLimits.MaxCostUsd = 20
	}, nil)
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	alert, ticket := s.CreateAlert("budget-cost", 1, "svc")
	oneStep := []inference.PlannedStep{{ToolName: "alerting.get_alert", Params: map[string]any{"alert_id": alert.ID}, Reason: "read alert"}}
	budget := config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxCostUsd: 1.0}
	taskID := "task-budget-cost"
	if err := a.State.CreateTask(makeTaskState(t, taskID, "run-1", "tp-budget-cost", budget, scope)); err != nil {
		t.Fatal(err)
	}
	first := &inference.Decision{Summary: "costly", Steps: oneStep, ModelProfile: "scripted-v1", TokenUsage: 10, CostUsd: 2.0}
	second := &inference.Decision{Summary: "cheap", Steps: oneStep, ModelProfile: "scripted-v1", TokenUsage: 10, CostUsd: 0.5}
	prov := &scriptedProvider{first: first, second: second}
	acts := &orchestration.Activities{Cfg: cfg, State: a.State, Reg: a.Registry, GW: a.Gateway, Gov: a.Gov, Inf: prov, Audit: a.Audit}
	input := taskWorkflowInput(taskID, "run-1", "tp-budget-cost", alert.ID, ticket.ID, budget, scope)
	input.Opts.BudgetMode = "pause"
	input.Opts.BudgetTimeoutMs = 120000
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(acts)
	seenWaiting := false
	env.RegisterDelayedCallback(func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			tsk, ok, _ := a.State.GetTask(taskID)
			if ok && tsk.Status == orchestration.TaskWaitingBudget {
				seenWaiting = true
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		env.SignalWorkflow(orchestration.SignalBudget, orchestration.BudgetSignal{
			Decision: "approved", Approver: "approver-a", Extend: config.BudgetConfig{MaxCostUsd: 5},
		})
	}, 2*time.Second)
	env.ExecuteWorkflow(orchestration.TaskWorkflow, input)
	var res orchestration.TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if !seenWaiting || res.Status != orchestration.TaskSucceeded {
		t.Fatalf("cost budget pause failed: waiting=%v status=%s reason=%s", seenWaiting, res.Status, res.Reason)
	}
	final, _, _ := a.State.GetTask(taskID)
	if math.Abs(final.CostUsd-2.5) > 0.0001 || math.Abs(final.Budget.MaxCostUsd-6.0) > 0.0001 {
		t.Fatalf("cost budget tracking wrong: cost=%f max=%f", final.CostUsd, final.Budget.MaxCostUsd)
	}

	zeroBudget := config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000}
	zeroTaskID := "task-budget-zero"
	if err := a.State.CreateTask(makeTaskState(t, zeroTaskID, "run-1", "tp-budget-cost", zeroBudget, scope)); err != nil {
		t.Fatal(err)
	}
	bigUsage := &inference.Decision{Summary: "free", Steps: oneStep, ModelProfile: "scripted-v1", TokenUsage: 9000, CostUsd: 0}
	prov2 := &scriptedProvider{first: bigUsage, second: bigUsage}
	acts2 := &orchestration.Activities{Cfg: cfg, State: a.State, Reg: a.Registry, GW: a.Gateway, Gov: a.Gov, Inf: prov2, Audit: a.Audit}
	in2 := taskWorkflowInput(zeroTaskID, "run-1", "tp-budget-cost", alert.ID, ticket.ID, zeroBudget, scope)
	in2.Opts.BudgetMode = "pause"
	var suite2 testsuite.WorkflowTestSuite
	env2 := suite2.NewTestWorkflowEnvironment()
	env2.RegisterWorkflow(orchestration.TaskWorkflow)
	env2.RegisterActivity(acts2)
	env2.ExecuteWorkflow(orchestration.TaskWorkflow, in2)
	var res2 orchestration.TaskWorkflowResult
	if err := env2.GetWorkflowResult(&res2); err != nil {
		t.Fatalf("zero budget workflow error: %v", err)
	}
	if res2.Status != orchestration.TaskSucceeded {
		t.Fatalf("zero max_tokens/max_cost must be unlimited, got status=%s reason=%s", res2.Status, res2.Reason)
	}
}

func TestMS03BudgetTimeoutAndReject(t *testing.T) {
	a, s, _, cfg := setupStandard(t, "tp-budget-term", nil, nil)
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	alert, ticket := s.CreateAlert("budget-term", 1, "svc")
	oneStep := []inference.PlannedStep{{ToolName: "alerting.get_alert", Params: map[string]any{"alert_id": alert.ID}, Reason: "read alert"}}
	prov := &scriptedProvider{first: newScriptedDecision(oneStep), second: newScriptedDecision(oneStep)}
	acts := &orchestration.Activities{Cfg: cfg, State: a.State, Reg: a.Registry, GW: a.Gateway, Gov: a.Gov, Inf: prov, Audit: a.Audit}

	timeoutBudget := config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 1}
	timeoutTask := "task-budget-timeout"
	tTask := makeTaskState(t, timeoutTask, "run-1", "tp-budget-term", timeoutBudget, scope)
	tTask.CreatedAtMs = time.Now().Add(-5 * time.Second).UnixMilli()
	tTask.UpdatedAtMs = tTask.CreatedAtMs
	if err := a.State.CreateTask(tTask); err != nil {
		t.Fatal(err)
	}
	inTimeout := taskWorkflowInput(timeoutTask, "run-1", "tp-budget-term", alert.ID, ticket.ID, timeoutBudget, scope)
	inTimeout.Opts.BudgetMode = "pause"
	inTimeout.Opts.BudgetTimeoutMs = 150
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(orchestration.TaskWorkflow)
	env.RegisterActivity(acts)
	env.ExecuteWorkflow(orchestration.TaskWorkflow, inTimeout)
	var res orchestration.TaskWorkflowResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatalf("timeout workflow error: %v", err)
	}
	if res.Status != orchestration.TaskFailed || res.Reason != "budget_extension_timeout" {
		t.Fatalf("timeout result=%s reason=%s, want failed budget_extension_timeout", res.Status, res.Reason)
	}
	finalTimeout, _, _ := a.State.GetTask(timeoutTask)
	if finalTimeout.Status != orchestration.TaskFailed || finalTimeout.BudgetStatus != "timeout" {
		t.Fatalf("timeout task state wrong: status=%s budget_status=%s", finalTimeout.Status, finalTimeout.BudgetStatus)
	}
	if indexOf(auditDecisions(t, a.Audit), "budget_timeout") < 0 {
		t.Fatalf("missing budget_timeout audit: %v", auditDecisions(t, a.Audit))
	}

	rejectBudget := config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 1}
	rejectTask := "task-budget-reject"
	rTask := makeTaskState(t, rejectTask, "run-1", "tp-budget-term", rejectBudget, scope)
	rTask.CreatedAtMs = time.Now().Add(-5 * time.Second).UnixMilli()
	rTask.UpdatedAtMs = rTask.CreatedAtMs
	if err := a.State.CreateTask(rTask); err != nil {
		t.Fatal(err)
	}
	inReject := taskWorkflowInput(rejectTask, "run-1", "tp-budget-term", alert.ID, ticket.ID, rejectBudget, scope)
	inReject.Opts.BudgetMode = "pause"
	inReject.Opts.BudgetTimeoutMs = 120000
	var suite2 testsuite.WorkflowTestSuite
	env2 := suite2.NewTestWorkflowEnvironment()
	env2.RegisterWorkflow(orchestration.TaskWorkflow)
	env2.RegisterActivity(acts)
	env2.RegisterDelayedCallback(func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			tsk, ok, _ := a.State.GetTask(rejectTask)
			if ok && tsk.Status == orchestration.TaskWaitingBudget {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		env2.SignalWorkflow(orchestration.SignalBudget, orchestration.BudgetSignal{Decision: "rejected", Approver: "approver-a", Comment: "no more"})
	}, 2*time.Second)
	env2.ExecuteWorkflow(orchestration.TaskWorkflow, inReject)
	var res2 orchestration.TaskWorkflowResult
	if err := env2.GetWorkflowResult(&res2); err != nil {
		t.Fatalf("reject workflow error: %v", err)
	}
	if res2.Status != orchestration.TaskFailed || res2.Reason != "budget_extension_rejected" {
		t.Fatalf("reject result=%s reason=%s, want failed budget_extension_rejected", res2.Status, res2.Reason)
	}
	finalReject, _, _ := a.State.GetTask(rejectTask)
	if finalReject.Status != orchestration.TaskFailed || finalReject.BudgetStatus != "rejected" {
		t.Fatalf("reject task state wrong: status=%s budget_status=%s", finalReject.Status, finalReject.BudgetStatus)
	}
}

func newQuotaFixture(t *testing.T, cfg *config.Config, dbPath string) (*governance.Governance, *store.Store) {
	t.Helper()
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	kp, _ := sign.GenerateKeyPair()
	au := audit.New(st)
	gov := governance.New(cfg, kp, st, au, registry.New())
	return gov, st
}

func TestMS03WakeupQuotaPersistentAndLayers(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Quota = config.QuotaConfig{
		Dept:    config.WindowQuota{PerMin: 2},
		Source:  config.WindowQuota{PerMin: 3},
		Trigger: config.WindowQuota{PerMin: 4, PerDay: 6},
	}
	fixed := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	dbPath := filepath.Join(t.TempDir(), "quota.db")
	gov, st := newQuotaFixture(t, cfg, dbPath)
	gov.SetClock(func() time.Time { return fixed })
	if ok, _ := gov.AllowWakeupLayers("dept-a", "src-a", "trg-a", 100, 0); !ok {
		t.Fatal("first wakeup should be allowed")
	}
	if ok, _ := gov.AllowWakeupLayers("dept-a", "src-a", "trg-a", 100, 0); !ok {
		t.Fatal("second wakeup should be allowed")
	}
	if ok, why := gov.AllowWakeupLayers("dept-a", "src-a", "trg-a", 100, 0); ok {
		t.Fatalf("third wakeup for same dept should be rejected (dept limit 2), why=%s", why)
	}
	if ok, _ := gov.AllowWakeupLayers("dept-b", "src-a", "trg-a", 100, 0); !ok {
		t.Fatal("other dept should pass until source limit")
	}
	if ok, _ := gov.AllowWakeupLayers("dept-c", "src-a", "trg-other", 100, 0); ok {
		t.Fatal("source limit 3 should now reject")
	}
	for i := 0; i < 4; i++ {
		dept := "dept-tr-" + string(rune('a'+i))
		src := "src-tr-" + string(rune('a'+i))
		if ok, why := gov.AllowWakeupLayers(dept, src, "trg-limit", 100, 0); !ok {
			t.Fatalf("trigger layer call %d should be allowed: %s", i+1, why)
		}
	}
	if ok, _ := gov.AllowWakeupLayers("dept-tr-e", "src-tr-e", "trg-limit", 100, 0); ok {
		t.Fatal("trigger layer per_min 4 should reject fifth call")
	}
	gov.SetClock(func() time.Time { return fixed.Add(61 * time.Second) })
	if ok, _ := gov.AllowWakeupLayers("dept-a", "src-a", "trg-limit", 100, 0); !ok {
		t.Fatal("new minute window should allow dept-a again")
	}
	_ = st.Close()

	cfg2 := baseCoreConfig(t)
	cfg2.Quota = config.QuotaConfig{Trigger: config.WindowQuota{PerMin: 2}}
	db2 := filepath.Join(t.TempDir(), "quota2.db")
	gov2, st2 := newQuotaFixture(t, cfg2, db2)
	clock := fixed
	gov2.SetClock(func() time.Time { return clock })
	if ok, _ := gov2.AllowWakeupLayers("", "", "trg-persist", 100, 0); !ok {
		t.Fatal("persist first allowed")
	}
	if ok, _ := gov2.AllowWakeupLayers("", "", "trg-persist", 100, 0); !ok {
		t.Fatal("persist second allowed")
	}
	if ok, _ := gov2.AllowWakeupLayers("", "", "trg-persist", 100, 0); ok {
		t.Fatal("persist third should be rejected")
	}
	_ = st2.Close()
	gov3, st3 := newQuotaFixture(t, cfg2, db2)
	gov3.SetClock(func() time.Time { return clock })
	if ok, _ := gov3.AllowWakeupLayers("", "", "trg-persist", 100, 0); ok {
		t.Fatal("quota counter must survive process restart")
	}
	clock = fixed.Add(61 * time.Second)
	if ok, _ := gov3.AllowWakeupLayers("", "", "trg-persist", 100, 0); !ok {
		t.Fatal("new minute after restart should allow wakeup")
	}
	_ = st3.Close()
}

func TestMS03MaxWakeupsCumulativePerTrigger(t *testing.T) {
	cfg := baseCoreConfig(t)
	cfg.Quota = config.QuotaConfig{}
	cfg.Triggers = []config.TriggerConfig{{
		TriggerID: "trg-max", Enabled: true, DeptID: "it-ops", Requester: "tester",
		RequesterScope: []string{"alerting.read"}, MaxSensitivity: "S1",
		SourceTouchpoint: "tp-max", Source: "alerting", EventType: "alert.raised",
		TargetSkill: "alert-triage", ModelTier: "mock", IntentTemplate: "handle {{payload.id}}",
		Budget:            config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxWakeups: 2},
		WakeupQuotaPerMin: 100, PolicyVersion: "trg-max@v1",
	}}
	cfg.ApplyDefaults()
	path := filepath.Join(t.TempDir(), "maxwake.db")
	fixed := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	newEngine := func() (*funnel.TriggerEngine, *ms03Starter, *store.Store, *governance.Governance) {
		st, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		kp, _ := sign.GenerateKeyPair()
		au := audit.New(st)
		gov := governance.New(cfg, kp, st, au, registry.New())
		gov.SetClock(func() time.Time { return fixed })
		starter := &ms03Starter{}
		ev := funnel.New(cfg.Funnel)
		eng := funnel.NewTriggerEngine(cfg.Triggers, gov, au, ev, starter)
		return eng, starter, st, gov
	}
	ev := &pb.Event{
		EventId: "evt-1", TouchpointId: "tp-max", Source: "alerting", SchemaId: "alerting.alert", SchemaVersion: "1",
		Cursor: 1, Priority: pb.Event_HIGH, Sensitivity: "S1", OccurredAtMs: fixed.UnixMilli(),
		Payload: []byte(`{"id":"a1","severity":1}`), TraceId: "trace-max", EntityId: "e1", EventType: "alert.raised",
	}
	payload := map[string]any{"id": "a1", "severity": float64(1)}
	eng, starter, st, _ := newEngine()
	for i := 0; i < 2; i++ {
		ok, taskID, _, err := eng.OnCandidate(context.Background(), ev, payload)
		if err != nil || !ok || taskID == "" {
			t.Fatalf("wakeup %d should create task: ok=%v task=%s err=%v", i+1, ok, taskID, err)
		}
	}
	ok, _, _, err := eng.OnCandidate(context.Background(), ev, payload)
	if err != nil || ok {
		t.Fatalf("third wakeup beyond max_wakeups should be rejected: ok=%v err=%v", ok, err)
	}
	if starter.Count() != 2 {
		t.Fatalf("starter should have 2 tasks, got %d", starter.Count())
	}
	_ = st.Close()
	eng2, starter2, st2, _ := newEngine()
	ok, _, _, err = eng2.OnCandidate(context.Background(), ev, payload)
	if err != nil || ok {
		t.Fatalf("max_wakeups cumulative must survive restart: ok=%v err=%v", ok, err)
	}
	if starter2.Count() != 0 {
		t.Fatalf("no task should be created after restart beyond max_wakeups, got %d", starter2.Count())
	}
	_ = st2.Close()
}

type ms03Starter struct {
	mu   sync.Mutex
	reqs []funnel.TaskStartRequest
}

func (s *ms03Starter) StartTask(ctx context.Context, req funnel.TaskStartRequest) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, req)
	return fmt.Sprintf("task-quota-%d", len(s.reqs)), nil
}

func (s *ms03Starter) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.reqs)
}
