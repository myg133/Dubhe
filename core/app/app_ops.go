package app

import (
	"context"
	"fmt"
	"time"

	"agentos/core/orchestration"
	"agentos/core/retention"
)

func (a *App) SignalInput(ctx context.Context, taskID, text, actor string) error {
	if a.Orchestrator == nil {
		return fmt.Errorf("orchestrator unavailable")
	}
	return a.Orchestrator.SignalInput(ctx, taskID, text, actor)
}

func (a *App) RequestCancel(ctx context.Context, taskID, actor, reason string) (string, error) {
	if a.Orchestrator != nil {
		return a.Orchestrator.RequestCancel(ctx, taskID, actor, reason)
	}
	orch := orchestration.NewOrchestrator(a.Cfg, a.State, a.Activities)
	return orch.RequestCancel(ctx, taskID, actor, reason)
}

func (a *App) signalSelfRestart() {
	a.selfRestartOne.Do(func() {
		if a.selfRestartCh != nil {
			close(a.selfRestartCh)
		}
	})
}

func (a *App) RestartSignaled() <-chan struct{} { return a.selfRestartCh }

func (a *App) ResolveUnknown(ctx context.Context, in orchestration.ResolveUnknownInput) (*orchestration.UnknownRecord, error) {
	return a.Activities.ResolveUnknown(ctx, in)
}

func (a *App) CompensateTask(ctx context.Context, in orchestration.CompensateTaskInput) (orchestration.CompensateTaskResult, error) {
	return a.Activities.CompensateTask(ctx, in)
}

func (a *App) RunCleanup(ctx context.Context) (retention.Stats, error) {
	return a.RunCleanupMode(ctx, false)
}

func (a *App) RunCleanupMode(ctx context.Context, dryRun bool) (retention.Stats, error) {
	stats, err := retention.CleanupWithOptions(a.Cfg, a.Store, a.Audit, time.Now().UnixMilli(), dryRun)
	if err == nil && !dryRun && a.Evidence != nil {
		a.Evidence.CleanupExpired()
	}
	return stats, err
}

func (a *App) SignalBudget(ctx context.Context, taskID string, sig orchestration.BudgetSignal) error {
	if a.Orchestrator == nil {
		return fmt.Errorf("orchestrator unavailable")
	}
	return a.Orchestrator.SignalBudget(ctx, taskID, sig)
}

func (a *App) RecordTerminalTask(task *orchestration.TaskState) {
	if a.Activities != nil {
		orchestration.RecordTaskTerminal(a.Activities, task)
	}
}

func (a *App) runCleanupLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = a.RunCleanup(ctx)
		}
	}
}
