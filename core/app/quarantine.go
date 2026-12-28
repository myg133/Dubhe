package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"agentos/core/audit"
	"agentos/core/orchestration"
)

func taskBoundToTouchpoint(t *orchestration.TaskState, tpID string) bool {
	if t == nil || tpID == "" {
		return false
	}
	if t.SourceTouchpoint == tpID {
		return true
	}
	if strings.HasPrefix(t.SkillRef, tpID+"/") {
		return true
	}
	for _, st := range t.Steps {
		if st != nil && st.TouchpointID == tpID {
			return true
		}
	}
	return false
}

func (a *App) handleQuarantine(tpID, serial, reason, actor string) {
	if a == nil || a.State == nil || tpID == "" {
		return
	}
	if actor == "" {
		actor = "system:quarantine"
	}
	tasks, err := a.State.ListTasks()
	if err != nil {
		return
	}
	for _, t := range tasks {
		if t == nil || t.IsTerminal() || !taskBoundToTouchpoint(t, tpID) {
			continue
		}
		cancelReason := fmt.Sprintf("touchpoint compromised: quarantine isolation for %s (serial=%s)", tpID, serial)
		if a.Orchestrator != nil && t.WorkflowID != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, _ = a.Orchestrator.RequestCancel(ctx, t.TaskID, actor, cancelReason)
			cancel()
		}
		canceledApprovals, _ := a.Gov.CancelOpenApprovalsForTask(t.TaskID, "touchpoint quarantined: "+tpID)
		nowMs := time.Now().UnixMilli()
		_, _ = a.State.UpdateTask(t.TaskID, func(cur *orchestration.TaskState) error {
			if cur.IsTerminal() {
				return nil
			}
			cur.Status = orchestration.TaskCanceled
			cur.Reason = "canceled: touchpoint_quarantined: " + tpID
			cur.FinishedAtMs = nowMs
			if cur.UpdatedAtMs != 0 {
				cur.UpdatedAtMs = nowMs
			}
			for _, st := range cur.Steps {
				if st == nil {
					continue
				}
				switch st.Status {
				case orchestration.StepWaitingApproval, orchestration.StepDispatched, orchestration.StepAcked, orchestration.StepReconciling, orchestration.StepPending:
					st.Status = orchestration.StepFailed
					st.Outcome = "failed"
					st.Reason = "touchpoint_quarantined: " + tpID
					st.FinishedAtMs = nowMs
				}
			}
			return nil
		})
		_, _ = a.Audit.Append(audit.Record{
			EventType:    audit.TypeAdmin,
			DeptID:       t.DeptID,
			RequesterID:  actor,
			Principal:    &audit.Principal{UserID: actor, AgentID: "star-core"},
			TaskID:       t.TaskID,
			RunID:        t.RunID,
			TouchpointID: tpID,
			TraceID:      t.TraceID,
			Decision:     "task_quarantined_canceled",
			Detail:       fmt.Sprintf("task=%s approval_canceled=%d reason=touchpoint_quarantined serial=%s", t.TaskID, canceledApprovals, serial),
		})
	}
}
