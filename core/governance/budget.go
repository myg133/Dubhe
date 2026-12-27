package governance

import (
	"errors"
	"fmt"

	"agentos/core/config"
)

type BudgetError struct {
	Dimension string
	Limit     string
	Used      string
}

func (e *BudgetError) Error() string {
	return fmt.Sprintf("budget_exceeded: %s (used %s, limit %s)", e.Dimension, e.Used, e.Limit)
}

func (g *Governance) CheckBudget(b config.BudgetConfig, usedToolCalls int32, taskStartedAtMs int64) error {
	if b.MaxToolCalls > 0 && usedToolCalls >= b.MaxToolCalls {
		return &BudgetError{Dimension: "max_tool_calls", Limit: fmt.Sprint(b.MaxToolCalls), Used: fmt.Sprint(usedToolCalls)}
	}
	if b.MaxWallTimeMs > 0 && taskStartedAtMs > 0 {
		elapsed := g.now().UnixMilli() - taskStartedAtMs
		if elapsed > b.MaxWallTimeMs {
			return &BudgetError{Dimension: "max_wall_time", Limit: fmt.Sprintf("%dms", b.MaxWallTimeMs), Used: fmt.Sprintf("%dms", elapsed)}
		}
	}
	return nil
}

func IsBudgetExceeded(err error) bool {
	var be *BudgetError
	return errors.As(err, &be)
}

func (g *Governance) CheckUsageBudget(b config.BudgetConfig, usedTokens int64, usedCostUsd float64) error {
	if b.MaxTokens > 0 && usedTokens >= b.MaxTokens {
		return &BudgetError{Dimension: "max_tokens", Limit: fmt.Sprint(b.MaxTokens), Used: fmt.Sprint(usedTokens)}
	}
	if b.MaxCostUsd > 0 && usedCostUsd >= b.MaxCostUsd {
		return &BudgetError{Dimension: "max_cost", Limit: fmt.Sprintf("%.6f", b.MaxCostUsd), Used: fmt.Sprintf("%.6f", usedCostUsd)}
	}
	return nil
}
