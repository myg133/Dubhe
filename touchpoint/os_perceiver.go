package touchpoint

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/osops"
	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	SourceKindSystemdFailed               = "systemd-failed-poll"
	SourceKindJournalUnit                 = "journal-unit-poll"
	DefaultOSPollIntervalMs         int64 = 15000
	EventTypeUnitFailed                   = "os.unit.failed"
	EventTypeServiceAbnormalRestart       = "os.service.abnormal_restart"
)

func eventSourceDescription(s SourceConfig) string {
	switch s.Kind {
	case SourceKindSystemdFailed:
		return fmt.Sprintf("systemd failed/active guard poller (interval_ms=%d)", s.IntervalMs)
	case SourceKindJournalUnit:
		return fmt.Sprintf("journal unit state poller (interval_ms=%d, units=%s)", s.IntervalMs, strings.Join(s.Units, ","))
	case SourceKindHostMemory:
		return fmt.Sprintf("host memory watermark poller (interval_ms=%d, warn_pct=%d, critical_pct=%d)", s.IntervalMs, s.WarnPct, s.CriticalPct)
	default:
		return "alert-poll source (" + s.URL + ")"
	}
}

func eventSourceLocalProcessing(s SourceConfig) string {
	switch s.Kind {
	case SourceKindSystemdFailed:
		return "touchpoint-side systemd failed/active guard poller + normalization"
	case SourceKindJournalUnit:
		return "touchpoint-side journal unit state poller + normalization"
	case SourceKindHostMemory:
		return "touchpoint-side host memory watermark poller + normalization"
	default:
		return "touchpoint-side alert poller + normalization"
	}
}

func osSourceInterval(src SourceConfig) time.Duration {
	ms := src.IntervalMs
	if ms <= 0 {
		ms = DefaultOSPollIntervalMs
	}
	return time.Duration(ms) * time.Millisecond
}

func (t *Touchpoint) runOSSourcePoller(ctx context.Context, src SourceConfig) {
	interval := osSourceInterval(src)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		switch src.Kind {
		case SourceKindSystemdFailed:
			t.pollSystemdFailedSource(ctx, src)
		case SourceKindJournalUnit:
			t.pollJournalUnitSource(ctx, src)
		case SourceKindHostMemory:
			t.pollHostMemorySource(ctx, src)
		case SourceKindDesktopPresence:
			t.pollDesktopPresenceSource(ctx, src)
		case SourceKindArmPowerNet:
			t.pollArmPowerNetSource(ctx, src)
		case SourceKindArmCron:
			t.pollArmCronSource(ctx, src)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (t *Touchpoint) pollSystemdFailedSource(ctx context.Context, src SourceConfig) {
	nowMs := t.now().UnixMilli()
	unhealthy := map[string]map[string]any{}
	probed := false
	listRes := t.osRunner(ctx, osops.PathSystemctl, "list-units", "--state=failed", "--no-legend", "--plain", "--no-pager")
	if !listRes.Failed() {
		probed = true
		for _, u := range osops.ParseFailedUnits(listRes.Stdout) {
			unhealthy[u.Unit] = map[string]any{
				"type":         EventTypeUnitFailed,
				"unit":         u.Unit,
				"load_state":   u.LoadState,
				"active_state": u.ActiveState,
				"sub_state":    u.SubState,
				"reason":       "systemd_failed",
			}
		}
	}
	failedProbeUnits := map[string]bool{}
	for _, unit := range src.Units {
		if _, ok := unhealthy[unit]; ok {
			continue
		}
		showRes := t.osRunner(ctx, osops.PathSystemctl, "show", unit, "--no-pager", "-p", "LoadState", "-p", "ActiveState", "-p", "SubState")
		if showRes.Failed() {
			failedProbeUnits[unit] = true
			continue
		}
		probed = true
		props := osops.ParseShowOutput(showRes.Stdout)
		if props["LoadState"] != "loaded" {
			continue
		}
		active := props["ActiveState"]
		sub := props["SubState"]
		if active == "failed" {
			unhealthy[unit] = map[string]any{
				"type": EventTypeUnitFailed, "unit": unit, "load_state": props["LoadState"],
				"active_state": active, "sub_state": sub, "reason": "systemd_failed",
			}
		} else if active == "inactive" || active == "deactivating" {
			unhealthy[unit] = map[string]any{
				"type": EventTypeUnitFailed, "unit": unit, "load_state": props["LoadState"],
				"active_state": active, "sub_state": sub, "reason": "monitored_unit_inactive",
			}
		}
	}
	if !probed {
		return
	}
	kvKey := "perceiver:" + src.Source + ":os_episode"
	prev := map[string]string{}
	if raw, ok := t.store.GetKV(kvKey); ok {
		_ = json.Unmarshal([]byte(raw), &prev)
	}
	seqKey := "perceiver:" + src.Source + ":episode_seq"
	var episodeSeq int64
	if raw, ok := t.store.GetKV(seqKey); ok {
		episodeSeq, _ = strconv.ParseInt(raw, 10, 64)
	}
	next := map[string]string{}
	for unit, payload := range unhealthy {
		stateKey := fmt.Sprintf("%s|%s|%s|%s", payload["reason"], payload["load_state"], payload["active_state"], payload["sub_state"])
		if stored, ok := prev[unit]; ok {
			if key, _, ok2 := strings.Cut(stored, "\x00"); ok2 && key == stateKey {
				next[unit] = stored
				continue
			}
		}
		episodeSeq++
		next[unit] = stateKey + "\x00" + strconv.FormatInt(nowMs, 10) + "\x00" + strconv.FormatInt(episodeSeq, 10)
		payload["observed_at_ms"] = nowMs
		dedupKey := sign.DigestBytes([]byte(fmt.Sprintf("%s|%s|%s|%s|%d|%d", src.Source, EventTypeUnitFailed, unit, stateKey, nowMs, episodeSeq)))
		ev := t.buildOSSourceEvent(src, EventTypeUnitFailed, unit, nowMs, payload, dedupKey)
		t.appendOSSourceEvent(src, ev)
	}
	_ = t.store.PutKV(seqKey, strconv.FormatInt(episodeSeq, 10))
	for _, unit := range src.Units {
		if failedProbeUnits[unit] {
			if stored, ok := prev[unit]; ok {
				if _, exists := next[unit]; !exists {
					next[unit] = stored
				}
			}
		}
	}
	if raw, err := json.Marshal(next); err == nil {
		_ = t.store.PutKV(kvKey, string(raw))
	}
}

func (t *Touchpoint) pollJournalUnitSource(ctx context.Context, src SourceConfig) {
	units := src.Units
	if len(units) == 0 {
		return
	}
	cursorKey := "perceiver:" + src.Source + ":journal_cursor"
	cursor, ok := t.store.GetKV(cursorKey)
	if !ok || cursor == "" {
		seedArgs := []string{"--no-pager", "--output=json", "--lines", "1"}
		for _, u := range units {
			seedArgs = append(seedArgs, "--unit", u)
		}
		seedRes := t.osRunner(ctx, osops.PathJournalctl, seedArgs...)
		if seedRes.Failed() {
			return
		}
		seedRecords := osops.ParseJournalRecords(seedRes.Stdout)
		if len(seedRecords) == 0 {
			_ = t.store.PutKV(cursorKey, "")
			return
		}
		_ = t.store.PutKV(cursorKey, seedRecords[len(seedRecords)-1].Cursor)
		return
	}
	args := []string{"--no-pager", "--output=json", "--after-cursor=" + cursor}
	for _, u := range units {
		args = append(args, "--unit", u)
	}
	res := t.osRunner(ctx, osops.PathJournalctl, args...)
	if res.Failed() {
		return
	}
	allowed := map[string]bool{}
	for _, u := range units {
		allowed[u] = true
	}
	stateKey := "perceiver:" + src.Source + ":unit_state"
	states := map[string]string{}
	if raw, ok := t.store.GetKV(stateKey); ok {
		_ = json.Unmarshal([]byte(raw), &states)
	}
	stateChanged := false
	records := osops.ParseJournalRecords(res.Stdout)
	for _, rec := range records {
		if rec.Cursor != "" {
			cursor = rec.Cursor
		}
		if rec.Comm != "systemd" || rec.PID != "1" {
			continue
		}
		unit := rec.Unit
		if !allowed[unit] {
			continue
		}
		msg := strings.TrimSpace(rec.Message)
		prev := states[unit]
		reason := ""
		nextState := prev
		switch {
		case strings.HasPrefix(msg, "Stopped "+unit):
			if prev != "stopped" {
				reason = "unexpected_stop"
				nextState = "stopped"
				stateChanged = true
			}
		case strings.HasPrefix(msg, "Started "+unit):
			if prev == "stopped" || prev == "failed" {
				reason = "started_after_stop"
				nextState = "active"
				stateChanged = true
			} else if prev == "" {
				nextState = "active"
				stateChanged = true
			}
		case strings.Contains(msg, unit+": Scheduled restart job"):
			reason = "scheduled_restart"
			nextState = "restarting"
			stateChanged = true
		case strings.Contains(msg, unit+": Failed with result"):
			reason = "process_failed"
			nextState = "failed"
			stateChanged = true
		case strings.Contains(msg, unit+": Unit entered failed state"):
			reason = "unit_failed"
			nextState = "failed"
			stateChanged = true
		}
		if reason == "" {
			continue
		}
		if nextState != prev {
			states[unit] = nextState
			stateChanged = true
		}
		payload := map[string]any{"type": EventTypeServiceAbnormalRestart, "unit": unit, "reason": reason}
		dedupKey := sign.DigestBytes([]byte(fmt.Sprintf("%s|%s|%s|%s|%s", src.Source, EventTypeServiceAbnormalRestart, unit, reason, rec.Cursor)))
		ev := t.buildOSSourceEvent(src, EventTypeServiceAbnormalRestart, unit, rec.TimestampMs, payload, dedupKey)
		t.appendOSSourceEvent(src, ev)
	}
	if cursor != "" {
		_ = t.store.PutKV(cursorKey, cursor)
	}
	if stateChanged {
		if raw, err := json.Marshal(states); err == nil {
			_ = t.store.PutKV(stateKey, string(raw))
		}
	}
}

func (t *Touchpoint) buildOSSourceEvent(src SourceConfig, eventType, entityID string, occurredAtMs int64, payload map[string]any, dedupKey string) *pb.Event {
	if occurredAtMs <= 0 {
		occurredAtMs = t.now().UnixMilli()
	}
	if _, ok := payload["type"]; !ok {
		payload["type"] = eventType
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		raw = []byte("{}")
	}
	return &pb.Event{
		EventId:       "evt-" + uuid.NewString()[:12],
		TouchpointId:  t.cfg.TouchpointID,
		Source:        src.Source,
		SchemaId:      src.SchemaID,
		SchemaVersion: src.SchemaVersion,
		DedupKey:      dedupKey,
		Priority:      parsePriority(src.PriorityDefault),
		Sensitivity:   src.Sensitivity,
		OccurredAtMs:  occurredAtMs,
		Payload:       raw,
		TraceId:       obs.NewTraceID(),
		EntityId:      entityID,
		EventType:     eventType,
	}
}

func (t *Touchpoint) appendOSSourceEvent(src SourceConfig, ev *pb.Event) {
	if ok, reason := t.admitLocally(ev); !ok {
		if reason == "local_budget_throttled" {
			t.counters.EventsBudgetThrottled.Add(1)
		} else {
			t.counters.EventsFiltered.Add(1)
		}
		return
	}
	appended, info, err := t.store.AppendEvent(src.Source, func(cursor int64) (*pb.Event, error) {
		return ev, nil
	}, t.cfg.EventLogMaxEvents, t.cfg.MaxUnackedQueue)
	if err != nil {
		log.Printf("[touchpoint %s] append os event: %v", t.cfg.TouchpointID, err)
		return
	}
	if info.Dropped > 0 {
		t.counters.EventsDroppedQueue.Add(int64(info.Dropped))
	}
	if info.IncomingDropped || appended == nil {
		t.counters.EventsIncomingDropped.Add(1)
	} else {
		t.counters.EventsProduced.Add(1)
		t.notifyWake()
	}
}
