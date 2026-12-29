package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"agentos/core/situation"
)

func (b *Bridge) peerAllowedDepts(pr *peerRuntime) map[string]bool {
	out := map[string]bool{}
	for _, d := range pr.config().AllowedDepts {
		d = strings.TrimSpace(d)
		if d != "" {
			out[d] = true
		}
	}
	return out
}

func (b *Bridge) crossEventsToPeer(pr *peerRuntime) {
	cursorKey := "bridge:cursor:" + pr.config().PeerID
	cursor := int64(0)
	if raw, ok := b.kvGet(cursorKey); ok {
		_, _ = fmt.Sscanf(raw, "%d", &cursor)
	}
	recs, err := b.st.ReadEventsAfter(uint64(cursor), 100)
	if err != nil {
		pr.mu.Lock()
		pr.stats.LastCrossError = "read events: " + err.Error()
		pr.mu.Unlock()
		return
	}
	if len(recs) == 0 {
		return
	}
	maxRank := sensitivityRank(pr.config().MaxSensitivity)
	allowed := b.peerAllowedDepts(pr)
	lastSeq := cursor
	var blockedSens, blockedDept int
	events := make([]CrossEvent, 0, len(recs))
	for _, rec := range recs {
		if int64(rec.Seq) > lastSeq {
			lastSeq = int64(rec.Seq)
		}
		ev, perr := rec.EventPB()
		if perr != nil {
			continue
		}
		if ev.TouchpointId == b.bc.TouchpointID && ev.Source == EventSourcePeer {
			continue
		}
		sens := normalizeSensitivity(ev.Sensitivity)
		if sensitivityRank(sens) > maxRank {
			blockedSens++
			continue
		}
		dept := ""
		var payloadMap map[string]any
		if len(ev.Payload) > 0 {
			_ = json.Unmarshal(ev.Payload, &payloadMap)
		}
		if payloadMap != nil {
			if v, ok := payloadMap["dept_id"].(string); ok {
				dept = strings.TrimSpace(v)
			}
		}
		if dept == "" && ev.TouchpointId != "" && b.reg != nil {
			if info, ok := b.reg.Get(ev.TouchpointId); ok && info != nil {
				dept = strings.TrimSpace(info.OwnerDept)
			}
		}
		if dept == "" || !allowed[dept] {
			blockedDept++
			continue
		}
		events = append(events, CrossEvent{
			Seq: rec.Seq, EventID: ev.EventId, TouchpointID: ev.TouchpointId, Source: ev.Source,
			SchemaID: ev.SchemaId, SchemaVersion: ev.SchemaVersion, EventType: ev.EventType,
			Priority: ev.Priority.String(), Sensitivity: sens, OccurredAtMs: ev.OccurredAtMs,
			EntityID: ev.EntityId, TraceID: ev.TraceId, DeptID: dept, Payload: json.RawMessage(ev.Payload),
		})
	}
	if blockedSens > 0 || blockedDept > 0 {
		pr.mu.Lock()
		pr.stats.EventsBlockedSens += int64(blockedSens)
		pr.stats.EventsBlockedDept += int64(blockedDept)
		pr.mu.Unlock()
	}
	if len(events) == 0 {
		_ = b.kvPut(cursorKey, fmt.Sprintf("%d", lastSeq))
		return
	}
	req := CrossBatchRequest{OriginCoreID: b.cfg.CoreID, FromSeq: uint64(cursor), ToSeq: uint64(lastSeq), Events: events}
	ctx, cancel := context.WithTimeout(b.ctx, time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond)
	defer cancel()
	var resp CrossBatchResponse
	if err := b.doPeerJSON(ctx, pr, http.MethodPost, "/hub/v1/bridge/events", req, &resp); err != nil {
		pr.mu.Lock()
		pr.stats.LastCrossError = truncate(classifyRemoteErr(err), 120)
		pr.mu.Unlock()
		return
	}
	ack := int64(resp.AckSeq)
	if ack < lastSeq {
		ack = lastSeq
	}
	if ack > cursor {
		if err := b.kvPut(cursorKey, fmt.Sprintf("%d", ack)); err != nil {
			pr.mu.Lock()
			pr.stats.LastCrossError = "persist cursor failed"
			pr.mu.Unlock()
			return
		}
	}
	pr.mu.Lock()
	pr.stats.EventsSent += int64(len(events))
	pr.stats.EventsAcked += int64(resp.Accepted)
	pr.stats.EventsDuplicates += int64(resp.Duplicates)
	pr.stats.LastCrossAtMs = b.nowMs()
	pr.stats.LastCrossError = ""
	pr.mu.Unlock()
}

func (b *Bridge) pullSituation(pr *peerRuntime) {
	ctx, cancel := context.WithTimeout(b.ctx, time.Duration(b.bc.RequestTimeoutMs)*time.Millisecond)
	defer cancel()
	var summary SituationSummary
	if err := b.doPeerJSON(ctx, pr, http.MethodGet, "/hub/v1/bridge/situation/summary", nil, &summary); err != nil {
		pr.mu.Lock()
		pr.stats.LastSituationError = truncate(classifyRemoteErr(err), 120)
		pr.mu.Unlock()
		return
	}
	nowMs := b.nowMs()
	pr.mu.Lock()
	cp := summary
	pr.peerSituation = &cp
	pr.situationPulledAtMs = nowMs
	pr.stats.LastSituationPullMs = nowMs
	pr.stats.LastSituationError = ""
	pr.mu.Unlock()
	b.persistSituation(pr.config().PeerID, &summary, nowMs)
}

func (b *Bridge) buildSituationSummary(pr *peerRuntime) SituationSummary {
	nowMs := b.nowMs()
	capRank := sensitivityRank(pr.config().MaxSensitivity)
	out := SituationSummary{
		CoreID: b.cfg.CoreID, GeneratedAtMs: nowMs, ReadOnly: true,
		Depts: append([]string(nil), pr.config().AllowedDepts...), MaxSensitivity: pr.config().MaxSensitivity,
		Systems: []SituationSystem{}, AnomaliesBySeverity: map[string]int{},
	}
	if b.sit == nil {
		return out
	}
	systems := map[string]SituationSystem{}
	entitySeen := map[string]bool{}
	anomalySeen := map[string]bool{}
	for _, dept := range pr.config().AllowedDepts {
		dept = strings.TrimSpace(dept)
		if dept == "" {
			continue
		}
		snap, err := b.sit.Query(situation.Caller{
			Subject: "bridge:" + pr.config().PeerID, DeptID: dept, Roles: []string{},
			Scope: []string{}, MaxSensitivity: pr.config().MaxSensitivity,
		}, situation.QueryFilter{})
		if err != nil {
			continue
		}
		if snap.Revision > out.Revision {
			out.Revision = snap.Revision
		}
		for _, sys := range snap.Systems {
			if situation.SensitivityRank(sys.Sensitivity) > capRank {
				continue
			}
			out.Counts.Systems++
			if _, exists := systems[sys.SystemID]; !exists {
				systems[sys.SystemID] = SituationSystem{
					SystemID: sys.SystemID, Name: sys.Name, DeptID: sys.DeptID, Health: sys.Health,
					AnomalyCount: sys.AnomalyCount, Sensitivity: normalizeSensitivity(sys.Sensitivity),
				}
			}
		}
		for _, ent := range snap.Entities {
			if situation.SensitivityRank(ent.Sensitivity) > capRank {
				continue
			}
			key := ent.SystemID + "|" + ent.EntityType + "|" + ent.EntityID
			if entitySeen[key] {
				continue
			}
			entitySeen[key] = true
			out.Counts.Entities++
		}
		for _, an := range snap.Anomalies {
			if situation.SensitivityRank(an.Sensitivity) > capRank {
				continue
			}
			if anomalySeen[an.AnomalyID] {
				continue
			}
			anomalySeen[an.AnomalyID] = true
			out.Counts.Anomalies++
			active := an.Active
			if an.Status != "" {
				active = !(strings.EqualFold(an.Status, "resolved") || strings.EqualFold(an.Status, "closed"))
			}
			if active {
				out.Counts.ActiveAnomalies++
				sev := strings.ToLower(strings.TrimSpace(an.Severity))
				if sev == "" {
					sev = "unknown"
				}
				out.AnomaliesBySeverity[sev]++
			}
		}
	}
	ids := make([]string, 0, len(systems))
	for id := range systems {
		ids = append(ids, id)
	}
	sortStrings(ids)
	for _, id := range ids {
		out.Systems = append(out.Systems, systems[id])
	}
	return out
}

func sortStrings(a []string) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}

type crossStats struct {
	EventsSent          int64  `json:"events_sent"`
	EventsAcked         int64  `json:"events_acked"`
	EventsDuplicates    int64  `json:"events_duplicates"`
	EventsBlockedSens   int64  `json:"events_blocked_sensitivity"`
	EventsBlockedDept   int64  `json:"events_blocked_dept"`
	InboxAccepted       int64  `json:"inbox_accepted"`
	InboxDuplicates     int64  `json:"inbox_duplicates"`
	InboxBlockedSens    int64  `json:"inbox_blocked_sensitivity"`
	InboxBlockedDept    int64  `json:"inbox_blocked_dept"`
	DelegationsIn       int64  `json:"delegations_in"`
	DelegationsOut      int64  `json:"delegations_out"`
	DelegationsRejected int64  `json:"delegations_rejected"`
	LastCrossAtMs       int64  `json:"last_cross_at_ms,omitempty"`
	LastCrossError      string `json:"last_cross_error,omitempty"`
	LastSituationPullMs int64  `json:"last_situation_pull_ms,omitempty"`
	LastSituationError  string `json:"last_situation_error,omitempty"`
	LastRejectedInbound int64  `json:"last_rejected_inbound_ms,omitempty"`
}
