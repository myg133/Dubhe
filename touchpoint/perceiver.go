package touchpoint

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/shared/obs"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func (t *Touchpoint) runAlertPoller(ctx context.Context, src SourceConfig) {
	client := &http.Client{Timeout: 3 * time.Second}
	interval := time.Duration(t.cfg.PollIntervalMs) * time.Millisecond
	if interval <= 0 {
		interval = 300 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		t.pollAlertSource(ctx, client, src)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (t *Touchpoint) pollAlertSource(ctx context.Context, client *http.Client, src SourceConfig) {
	afterSeq := int64(0)
	if v, ok := t.store.GetKV("perceiver:" + src.Source + ":last_seq"); ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			afterSeq = n
		}
	}
	base := strings.TrimRight(src.URL, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/api/alerts?after_seq=%d", base, afterSeq), nil)
	if err != nil {
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return
	}
	var body struct {
		Alerts    []map[string]any `json:"alerts"`
		LatestSeq int64            `json:"latest_seq"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		log.Printf("[touchpoint %s] alert feed decode: %v", t.cfg.TouchpointID, err)
		return
	}
	for _, alert := range body.Alerts {
		ev, err := t.buildAlertEvent(src, alert, 0)
		if err != nil {
			log.Printf("[touchpoint %s] append alert event: %v", t.cfg.TouchpointID, err)
			continue
		}
		if ok, reason := t.admitLocally(ev); !ok {
			if reason == "local_budget_throttled" {
				t.counters.EventsBudgetThrottled.Add(1)
			} else {
				t.counters.EventsFiltered.Add(1)
			}
			if seq := int64FromAny(alert["seq"]); seq > 0 {
				_ = t.store.PutKV("perceiver:"+src.Source+":last_seq", strconv.FormatInt(seq, 10))
			}
			continue
		}
		appended, info, err := t.store.AppendEvent(src.Source, func(cursor int64) (*pb.Event, error) {
			return ev, nil
		}, t.cfg.EventLogMaxEvents, t.cfg.MaxUnackedQueue)
		if err != nil {
			log.Printf("[touchpoint %s] append alert event: %v", t.cfg.TouchpointID, err)
			continue
		}
		if info.Dropped > 0 {
			t.counters.EventsDroppedQueue.Add(int64(info.Dropped))
		}
		if info.IncomingDropped || appended == nil {
			t.counters.EventsIncomingDropped.Add(1)
		} else {
			t.counters.EventsProduced.Add(1)
		}
		if seq := int64FromAny(alert["seq"]); seq > 0 {
			_ = t.store.PutKV("perceiver:"+src.Source+":last_seq", strconv.FormatInt(seq, 10))
		}
	}
	if body.LatestSeq > afterSeq && len(body.Alerts) == 0 {
		_ = t.store.PutKV("perceiver:"+src.Source+":last_seq", strconv.FormatInt(body.LatestSeq, 10))
	}
	t.notifyWake()
}

func (t *Touchpoint) buildAlertEvent(src SourceConfig, alert map[string]any, cursor int64) (*pb.Event, error) {
	id := stringFromAny(alert["id"])
	if id == "" {
		return nil, fmt.Errorf("alert missing id")
	}
	seq := int64FromAny(alert["seq"])
	severity := int(int64FromAny(alert["severity"]))
	ticketID := stringFromAny(alert["ticket_id"])
	title := stringFromAny(alert["title"])
	service := stringFromAny(alert["service"])
	status := stringFromAny(alert["status"])
	occurred := int64FromAny(alert["updated_at_ms"])
	if occurred == 0 {
		occurred = t.now().UnixMilli()
	}
	payload := map[string]any{
		"type":      "alert.raised",
		"alert_id":  id,
		"ticket_id": ticketID,
		"title":     title,
		"severity":  severity,
		"service":   service,
		"status":    status,
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	priority := pb.Event_HIGH
	if severity > 2 || severity <= 0 {
		priority = parsePriority(src.PriorityDefault)
	}
	if severity > 2 {
		priority = pb.Event_NORMAL
	}
	if severity >= 1 && severity <= 2 {
		priority = pb.Event_HIGH
	}
	dedupKey := sign.DigestBytes([]byte(fmt.Sprintf("%s|%s|%d", src.Source, id, seq)))
	return &pb.Event{
		EventId:       "evt-" + uuid.NewString()[:12],
		TouchpointId:  t.cfg.TouchpointID,
		Source:        src.Source,
		SchemaId:      src.SchemaID,
		SchemaVersion: src.SchemaVersion,
		DedupKey:      dedupKey,
		Priority:      priority,
		Sensitivity:   src.Sensitivity,
		OccurredAtMs:  occurred,
		Payload:       payloadJSON,
		TraceId:       obs.NewTraceID(),
		EntityId:      id,
		EventType:     "alert.raised",
	}, nil
}

func parsePriority(s string) pb.Event_Priority {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "LOW":
		return pb.Event_LOW
	case "NORMAL":
		return pb.Event_NORMAL
	case "HIGH":
		return pb.Event_HIGH
	case "CRITICAL":
		return pb.Event_CRITICAL
	default:
		return pb.Event_NORMAL
	}
}

func stringFromAny(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func int64FromAny(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	}
	return 0
}
