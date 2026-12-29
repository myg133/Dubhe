package touchpoint

import (
	"sort"

	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (t *Touchpoint) handleDescribeSkill(req *pb.DescribeSkill) {
	summary := t.skills.Describe(req.GetRequestId(), req.GetSkillId(), req.GetVersion())
	_ = t.sendMsg(&pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_SkillSummary{SkillSummary: summary}})
}

func (t *Touchpoint) handleFetchSkill(req *pb.FetchSkill) {
	doc := t.skills.Fetch(req.GetRequestId(), req.GetSkillId(), req.GetVersion(), req.GetExpectedDigest(), t.toolSchemaMap())
	_ = t.sendMsg(&pb.TouchpointMessage{ProtocolVersion: ProtocolVersion, Body: &pb.TouchpointMessage_SkillDocument{SkillDocument: doc}})
}

type TPStatus struct {
	TouchpointID          string              `json:"touchpoint_id"`
	ConnectionState       string              `json:"connection_state"`
	ConnectionID          string              `json:"connection_id,omitempty"`
	Credit                int32               `json:"credit"`
	UnackedQueue          int                 `json:"unacked_queue"`
	Subscribed            []string            `json:"subscribed_sources"`
	LastCursors           map[string]int64    `json:"last_cursors"`
	EventsProduced        int64               `json:"events_produced"`
	EventsSent            int64               `json:"events_sent"`
	EventsReplayed        int64               `json:"events_replayed"`
	ReceiptsSent          int64               `json:"receipts_sent"`
	CommandsReceived      int64               `json:"commands_received"`
	IdempotencyHits       int64               `json:"idempotency_hits"`
	DeniedCommands        int64               `json:"denied_commands"`
	HeartbeatSent         int64               `json:"heartbeat_sent"`
	EventsDroppedQueue    int64               `json:"events_dropped_queue"`
	EventsIncomingDropped int64               `json:"events_incoming_dropped"`
	EventsFiltered        int64               `json:"events_policy_filtered"`
	EventsBudgetThrottled int64               `json:"events_budget_throttled"`
	CancelsReceived       int64               `json:"cancels_received"`
	UnsupportedActions    int64               `json:"unsupported_actions"`
	CommandSeqRejected    int64               `json:"command_seq_rejected"`
	ApprovalRequestsSent  int64               `json:"approval_requests_sent"`
	ApprovalDecisionsRecv int64               `json:"approval_decisions_received"`
	PolicyVersions        map[string]string   `json:"policy_versions"`
	BudgetPolicyVersion   string              `json:"budget_policy_version"`
	ManifestChangesSent   int64               `json:"manifest_changes_sent"`
	UnackedPruned         int64               `json:"unacked_pruned"`
	EventLogPruned        int64               `json:"event_log_pruned"`
	IdemPruned            int64               `json:"idem_pruned"`
	ReceiptsPruned        int64               `json:"receipts_pruned"`
	SkillVersionsPruned   int64               `json:"skill_versions_pruned"`
	RetentionRuns         int64               `json:"retention_runs"`
	ScriptExecutions      int64               `json:"script_executions"`
	SkillIndex            []*pb.SkillIndex    `json:"-"`
	SkillVersions         map[string][]string `json:"skill_versions"`
}

func (t *Touchpoint) Status() TPStatus {
	t.ch.mu.Lock()
	state := t.ch.state
	connID := t.ch.connID
	credit := t.ch.credit
	subs := make([]string, 0, len(t.ch.subscribed))
	for s := range t.ch.subscribed {
		subs = append(subs, s)
	}
	t.ch.mu.Unlock()
	sort.Strings(subs)
	versions := map[string][]string{}
	for _, sk := range t.skills.Index() {
		versions[sk.SkillId] = t.skills.Versions(sk.SkillId)
	}
	return TPStatus{
		TouchpointID: t.cfg.TouchpointID, ConnectionState: state, ConnectionID: connID, Credit: credit,
		UnackedQueue: t.store.UnackedCount(), Subscribed: subs, LastCursors: t.store.LastCursors(),
		EventsProduced: t.counters.EventsProduced.Load(), EventsSent: t.counters.EventsSent.Load(),
		EventsReplayed: t.counters.EventsReplayed.Load(), ReceiptsSent: t.counters.ReceiptsSent.Load(),
		CommandsReceived: t.counters.CommandsReceived.Load(), IdempotencyHits: t.counters.IdempotencyHits.Load(),
		DeniedCommands: t.counters.DeniedCommands.Load(), HeartbeatSent: t.counters.HeartbeatSent.Load(),
		EventsDroppedQueue:    t.counters.EventsDroppedQueue.Load(),
		EventsIncomingDropped: t.counters.EventsIncomingDropped.Load(),
		EventsFiltered:        t.counters.EventsFiltered.Load(),
		EventsBudgetThrottled: t.counters.EventsBudgetThrottled.Load(),
		CancelsReceived:       t.counters.CancelsReceived.Load(),
		UnsupportedActions:    t.counters.UnsupportedActions.Load(),
		CommandSeqRejected:    t.counters.CommandSeqRejected.Load(),
		ApprovalRequestsSent:  t.counters.ApprovalRequestsSent.Load(),
		ApprovalDecisionsRecv: t.counters.ApprovalDecisionsRecv.Load(),
		PolicyVersions:        t.policyVersions(),
		BudgetPolicyVersion:   t.budgetPolicyVersion(),
		ManifestChangesSent:   t.counters.ManifestChangesSent.Load(),
		UnackedPruned:         t.counters.UnackedPruned.Load(),
		EventLogPruned:        t.counters.EventLogPruned.Load(),
		IdemPruned:            t.counters.IdemPruned.Load(),
		ReceiptsPruned:        t.counters.ReceiptsPruned.Load(),
		SkillVersionsPruned:   t.counters.SkillVersionsPruned.Load(),
		RetentionRuns:         t.counters.RetentionRuns.Load(),
		ScriptExecutions:      t.counters.ScriptExecutions.Load(),
		SkillVersions:         versions,
	}
}
