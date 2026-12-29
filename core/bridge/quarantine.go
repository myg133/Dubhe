package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"agentos/core/audit"
	"agentos/core/orchestration"
)

func quarantineKey(peerID string) string { return "bridge:quarantine:" + peerID }

func (b *Bridge) quarantineState(peerID string) (quarantineRecord, bool) {
	raw, ok := b.kvGet(quarantineKey(peerID))
	if !ok || strings.TrimSpace(raw) == "" {
		return quarantineRecord{}, false
	}
	var rec quarantineRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return quarantineRecord{}, false
	}
	return rec, true
}

func (b *Bridge) QuarantinePeer(peerID, actor, reason string) (int, int, error) {
	peerID = strings.TrimSpace(peerID)
	if peerID == "" {
		return 0, 0, errors.New("bridge: peer_id is required")
	}
	pr := b.findPeerByID(peerID)
	if pr == nil {
		return 0, 0, fmt.Errorf("bridge: unknown peer %s", peerID)
	}
	if actor == "" {
		actor = "admin"
	}
	if reason == "" {
		reason = "operator_quarantine"
	}
	if _, exists := b.quarantineState(peerID); exists {
		return 0, 0, nil
	}
	nowMs := b.nowMs()
	rec := quarantineRecord{PeerID: peerID, Reason: reason, Actor: actor, AtMs: nowMs}
	if err := b.kvPutJSON(quarantineKey(peerID), rec); err != nil {
		return 0, 0, err
	}
	pr.mu.Lock()
	pr.state = PeerStateQuarantined
	pr.lastError = "quarantined: " + reason
	pr.mu.Unlock()
	b.auditPeer("bridge_peer_quarantined", peerID, "actor="+actor+" reason="+truncate(reason, 160))
	b.emitPeerEvent(peerID, "quarantined", truncate(reason, 160))
	canceledTasks := 0
	canceledApprovals := 0
	for _, taskID := range b.taskIDsForPeer(peerID) {
		t, ok, err := b.state.GetTask(taskID)
		if err != nil || !ok || t == nil || t.IsTerminal() {
			continue
		}
		cancelReason := "canceled: bridge_peer_quarantined: " + peerID
		if b.cancelTask != nil && t.WorkflowID != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, _ = b.cancelTask(ctx, t.TaskID, actor, "bridge_peer_quarantined: "+peerID)
			cancel()
		}
		n, _ := b.gov.CancelOpenApprovalsForTask(t.TaskID, "bridge peer quarantined: "+peerID)
		canceledApprovals += n
		fnow := b.nowMs()
		_, _ = b.state.UpdateTask(t.TaskID, func(cur *orchestration.TaskState) error {
			if cur.IsTerminal() {
				return nil
			}
			cur.Status = orchestration.TaskCanceled
			cur.Reason = cancelReason
			cur.FinishedAtMs = fnow
			if cur.UpdatedAtMs != 0 {
				cur.UpdatedAtMs = fnow
			}
			for _, st := range cur.Steps {
				if st == nil {
					continue
				}
				switch st.Status {
				case orchestration.StepWaitingApproval, orchestration.StepDispatched, orchestration.StepAcked, orchestration.StepReconciling, orchestration.StepPending:
					st.Status = orchestration.StepFailed
					st.Outcome = "failed"
					st.Reason = "bridge_peer_quarantined: " + peerID
					st.FinishedAtMs = fnow
				}
			}
			return nil
		})
		canceledTasks++
		_, _ = b.au.Append(audit.Record{
			EventType: audit.TypeAdmin, DeptID: t.DeptID, RequesterID: actor,
			Principal: &audit.Principal{UserID: actor, AgentID: "star-bridge"},
			TaskID:    t.TaskID, RunID: t.RunID, TouchpointID: b.bc.TouchpointID, TraceID: t.TraceID,
			Decision: "bridge_task_quarantined_canceled",
			Detail:   fmt.Sprintf("task=%s peer=%s approvals_canceled=%d reason=bridge_peer_quarantined", t.TaskID, peerID, n),
		})
	}
	for _, raw := range b.kvList("bridge:deleg_out:") {
		var rec delegOutRecord
		if json.Unmarshal([]byte(raw), &rec) != nil || rec.PeerID != peerID {
			continue
		}
		if rec.State == DelegStateSucceeded || rec.State == DelegStateFailed {
			continue
		}
		rec.State = DelegStateFailed
		rec.Reason = "peer_quarantined"
		rec.FinishedAtMs = b.nowMs()
		_ = b.saveOutRecord(&rec)
	}
	return canceledTasks, canceledApprovals, nil
}

func (b *Bridge) UnquarantinePeer(peerID, actor, reason string) (bool, error) {
	peerID = strings.TrimSpace(peerID)
	if peerID == "" {
		return false, errors.New("bridge: peer_id is required")
	}
	pr := b.findPeerByID(peerID)
	if pr == nil {
		return false, fmt.Errorf("bridge: unknown peer %s", peerID)
	}
	if _, exists := b.quarantineState(peerID); !exists {
		return false, nil
	}
	if err := b.kvDelete(quarantineKey(peerID)); err != nil {
		return false, err
	}
	if actor == "" {
		actor = "admin"
	}
	pr.mu.Lock()
	pr.state = PeerStateDisconnected
	pr.lastError = "unquarantined"
	pr.lastHeartbeatMs = 0
	pr.mu.Unlock()
	b.auditPeer("bridge_peer_unquarantined", peerID, "actor="+actor+" reason="+truncate(reason, 160))
	b.emitPeerEvent(peerID, "unquarantined", truncate(reason, 160))
	return true, nil
}

type quarantineRecord struct {
	PeerID string `json:"peer_id"`
	Reason string `json:"reason,omitempty"`
	Actor  string `json:"actor,omitempty"`
	AtMs   int64  `json:"at_ms"`
}
