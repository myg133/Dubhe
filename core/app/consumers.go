package app

import (
	"context"
	"fmt"

	"agentos/core/audit"
	"agentos/core/funnel"
	"agentos/core/pipeline"
	"agentos/core/situation"
	"agentos/core/store"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type FunnelConsumer struct {
	st   *store.Store
	ev   *funnel.Evaluator
	trig *funnel.TriggerEngine
}

func NewFunnelConsumer(st *store.Store, ev *funnel.Evaluator, trig *funnel.TriggerEngine) *FunnelConsumer {
	return &FunnelConsumer{st: st, ev: ev, trig: trig}
}

func (c *FunnelConsumer) Name() string { return pipeline.ConsumerFunnel }

func (c *FunnelConsumer) Handle(ctx context.Context, rec *store.EventRecord, ev *pb.Event) error {
	if ev.DedupKey != "" {
		claimed, err := c.st.ClaimKey(store.BKv, funnelSeenKey(ev.TouchpointId, ev.DedupKey), []byte("1"))
		if err != nil {
			return err
		}
		if !claimed {
			c.ev.Inc("funnel_redelivery_skipped")
			return nil
		}
	}
	payload := funnel.EventPayload(ev)
	pass, _ := c.ev.Evaluate(ev, payload)
	if pass {
		if _, _, _, err := c.trig.OnCandidate(ctx, ev, payload); err != nil {
			if ev.DedupKey != "" {
				_ = c.st.ReleaseKey(store.BKv, funnelSeenKey(ev.TouchpointId, ev.DedupKey))
			}
			return err
		}
	}
	return nil
}

func funnelSeenKey(touchpointID, dedupKey string) string {
	return "funnel_seen:" + string(store.DedupStorageKey(touchpointID, dedupKey))
}

type AuditConsumer struct {
	au *audit.Logger
}

func NewAuditConsumer(au *audit.Logger) *AuditConsumer { return &AuditConsumer{au: au} }

func (c *AuditConsumer) Name() string { return pipeline.ConsumerAudit }

func (c *AuditConsumer) Handle(ctx context.Context, rec *store.EventRecord, ev *pb.Event) error {
	_, err := c.au.Append(audit.Record{
		EventType:    audit.TypeEvent,
		TouchpointID: ev.TouchpointId,
		Principal:    &audit.Principal{AgentID: "star-core"},
		TraceID:      ev.TraceId,
		Decision:     "ingested",
		Detail: fmt.Sprintf("seq=%d source=%s cursor=%d event_type=%s event_id=%s priority=%s sensitivity=%s replay=%v dedup_key=%s",
			rec.Seq, ev.Source, ev.Cursor, ev.EventType, ev.EventId, ev.Priority.String(), ev.Sensitivity, ev.Replay, ev.DedupKey),
	})
	return err
}

type SituationConsumer struct {
	st  *store.Store
	sit *situation.Service
}

func NewSituationConsumer(st *store.Store, sit *situation.Service) *SituationConsumer {
	return &SituationConsumer{st: st, sit: sit}
}

func (c *SituationConsumer) Name() string { return pipeline.ConsumerSituation }

func (c *SituationConsumer) Handle(ctx context.Context, rec *store.EventRecord, ev *pb.Event) error {
	if c.sit != nil {
		return c.sit.ApplyEvent(rec, ev)
	}
	entity := ev.EntityId
	if entity == "" {
		entity = ev.EventId
	}
	key := ev.Source + "/" + entity
	return c.st.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BSituation))
		var prev struct {
			EventCount int64 `json:"event_count"`
		}
		_, _ = store.GetJSON(b, key, &prev)
		summary := map[string]any{
			"source":          ev.Source,
			"entity_id":       entity,
			"last_event_type": ev.EventType,
			"last_cursor":     ev.Cursor,
			"last_priority":   ev.Priority.String(),
			"sensitivity":     ev.Sensitivity,
			"last_seen_ms":    ev.OccurredAtMs,
			"event_count":     prev.EventCount + 1,
		}
		return store.PutJSON(b, key, summary)
	})
}

type ReplayConsumer struct{}

func NewReplayConsumer() *ReplayConsumer { return &ReplayConsumer{} }

func (c *ReplayConsumer) Name() string { return pipeline.ConsumerReplay }

func (c *ReplayConsumer) Handle(ctx context.Context, rec *store.EventRecord, ev *pb.Event) error {
	return nil
}
