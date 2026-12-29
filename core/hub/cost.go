package hub

import (
	"context"
	"sort"
	"strings"

	"agentos/core/orchestration"
)

type runCostEntry struct {
	RunID      string
	Status     string
	TokenUsage int64
	CostUsd    float64
}

func taskRunCostEntries(t *orchestration.TaskState) []runCostEntry {
	var out []runCostEntry
	var closedTokens int64
	var closedCost float64
	for _, r := range t.Runs {
		if r == nil {
			continue
		}
		out = append(out, runCostEntry{RunID: r.RunID, Status: r.Status, TokenUsage: r.TokenUsage, CostUsd: r.CostUsd})
		closedTokens += r.TokenUsage
		closedCost += r.CostUsd
	}
	activeTokens := t.TokenUsage - closedTokens
	if activeTokens < 0 {
		activeTokens = 0
	}
	activeCost := t.CostUsd - closedCost
	if activeCost < 0 {
		activeCost = 0
	}
	out = append(out, runCostEntry{RunID: t.RunID, Status: t.Status, TokenUsage: activeTokens, CostUsd: activeCost})
	return out
}

func (s *Service) QueryCosts(ctx context.Context, ident Identity, filter CostFilter) (CostSummary, *HubError) {
	var out CostSummary
	_ = ctx
	if s.d.State == nil {
		return out, NewError(CodeInternal, "task state unavailable")
	}
	tasks, err := s.d.State.ListTasks()
	if err != nil {
		return out, NewError(CodeInternal, err.Error())
	}
	goalBuckets := map[string]*CostBucket{}
	var goalOrder []string
	var totals CostBucket
	for _, t := range tasks {
		if t == nil || !s.canSeeTask(ident, t) {
			continue
		}
		goalID := strings.TrimSpace(t.GoalID)
		if goalID == "" {
			goalID = t.TaskID
		}
		if filter.GoalID != "" && goalID != filter.GoalID {
			continue
		}
		if filter.TaskID != "" && t.TaskID != filter.TaskID {
			continue
		}
		if filter.DeptID != "" && t.DeptID != filter.DeptID {
			continue
		}
		runs := taskRunCostEntries(t)
		var selected []runCostEntry
		for _, rc := range runs {
			if filter.RunID != "" && rc.RunID != filter.RunID {
				continue
			}
			selected = append(selected, rc)
		}
		if len(selected) == 0 {
			continue
		}
		var taskTokens int64
		var taskCost float64
		if filter.RunID != "" {
			for _, rc := range selected {
				taskTokens += rc.TokenUsage
				taskCost += rc.CostUsd
			}
		} else {
			taskTokens = t.TokenUsage
			taskCost = t.CostUsd
		}
		bucket := goalBuckets[goalID]
		if bucket == nil {
			bucket = &CostBucket{GoalID: goalID, DeptID: t.DeptID}
			goalBuckets[goalID] = bucket
			goalOrder = append(goalOrder, goalID)
		}
		bucket.TokenUsage += taskTokens
		bucket.CostUsd += taskCost
		bucket.Tasks++
		totals.TokenUsage += taskTokens
		totals.CostUsd += taskCost
		totals.Tasks++
		for _, rc := range selected {
			out.ByRun = append(out.ByRun, CostBucket{
				GoalID: goalID, TaskID: t.TaskID, RunID: rc.RunID, DeptID: t.DeptID, Status: rc.Status,
				TokenUsage: rc.TokenUsage, CostUsd: rc.CostUsd, Runs: 1,
			})
			totals.Runs++
		}
	}
	sort.Strings(goalOrder)
	for _, goalID := range goalOrder {
		out.ByGoal = append(out.ByGoal, *goalBuckets[goalID])
	}
	sort.Slice(out.ByRun, func(i, j int) bool {
		a, b := out.ByRun[i], out.ByRun[j]
		if a.GoalID != b.GoalID {
			return a.GoalID < b.GoalID
		}
		if a.TaskID != b.TaskID {
			return a.TaskID < b.TaskID
		}
		return a.RunID < b.RunID
	})
	if out.ByGoal == nil {
		out.ByGoal = []CostBucket{}
	}
	if out.ByRun == nil {
		out.ByRun = []CostBucket{}
	}
	out.Totals = totals
	out.GoalCount = len(out.ByGoal)
	out.TaskCount = totals.Tasks
	out.RunCount = len(out.ByRun)
	return out, nil
}

type CostFilter struct {
	GoalID string
	TaskID string
	DeptID string
	RunID  string
}

type CostBucket struct {
	GoalID     string  `json:"goal_id,omitempty"`
	TaskID     string  `json:"task_id,omitempty"`
	RunID      string  `json:"run_id,omitempty"`
	DeptID     string  `json:"dept_id,omitempty"`
	Status     string  `json:"status,omitempty"`
	TokenUsage int64   `json:"token_usage"`
	CostUsd    float64 `json:"cost_usd"`
	Tasks      int     `json:"tasks,omitempty"`
	Runs       int     `json:"runs,omitempty"`
}

type CostSummary struct {
	ByGoal    []CostBucket `json:"by_goal"`
	ByRun     []CostBucket `json:"by_run"`
	Totals    CostBucket   `json:"totals"`
	GoalCount int          `json:"goal_count"`
	TaskCount int          `json:"task_count"`
	RunCount  int          `json:"run_count"`
}
