package callback

import (
	"encoding/json"

	"agentos/core/hub"
	"agentos/core/store"
	"agentos/shared/obs"
)

type enqueueTxResult struct {
	seq              int64
	dropped          map[string]any
	degraded         map[string]any
	degradedSubject  string
	degradedClientID string
}

func (s *Service) enqueueTx(tx *store.Tx, callbackID string, in hub.CallbackEnqueueInput, nowMs int64) (enqueueTxResult, error) {
	var res enqueueTxResult
	sub, ok, err := getSubTx(tx, callbackID)
	if err != nil || !ok || sub.State != hub.CallbackStateActive {
		return res, err
	}
	if sub.ExpiresAtMs > 0 && sub.ExpiresAtMs <= nowMs {
		return res, nil
	}
	items, err := listItemsTx(tx, callbackID)
	if err != nil {
		return res, err
	}
	depth := queueDepthItems(items, nowMs)
	if depth >= s.cfg.MaxQueueDepth {
		victim := oldestEvictableEvent(items, nowMs)
		if victim == nil {
			res.degraded = degradeSubTx(sub, "queue_overflow", nowMs, depth)
			res.degradedSubject = sub.Subject
			res.degradedClientID = sub.ClientID
			return res, putSubTx(tx, sub)
		}
		if err := delItemTx(tx, callbackID, victim.Seq); err != nil {
			return res, err
		}
		res.dropped = map[string]any{
			"callback_id": callbackID, "host": sub.URLHost, "reason": "queue_overflow",
			"limit": s.cfg.MaxQueueDepth, "observed": depth + 1,
		}
	}
	seq := sub.NextSeq
	if seq < 1 {
		seq = 1
	}
	sub.NextSeq = seq + 1
	sub.UpdatedAtMs = nowMs
	payload := in.PayloadJSON
	if len(payload) == 0 {
		payload = json.RawMessage("null")
	}
	it := &persistedItem{
		Seq: seq, DeliveryID: deriveDeliveryID(callbackID, seq),
		NotificationType: in.NotificationType, Topic: in.Topic,
		Sensitivity: in.Sensitivity, TraceID: in.TraceID,
		PayloadJSON: append(json.RawMessage(nil), payload...),
		TaskID:      in.TaskID, ContextID: in.ContextID,
		EnqueueAtMs: nowMs, State: itemStateQueued,
		ExpiresAtMs: nowMs + s.cfg.MaxQueueAgeMs,
	}
	if err := putItemTx(tx, callbackID, it); err != nil {
		return res, err
	}
	if err := putSubTx(tx, sub); err != nil {
		return res, err
	}
	res.seq = seq
	return res, nil
}

func (s *Service) CallbackEnqueue(callbackID string, in hub.CallbackEnqueueInput) (int64, *hub.HubError) {
	nowMs := s.nowMs()
	var out enqueueTxResult
	err := s.st.Update(func(tx *store.Tx) error {
		var terr error
		out, terr = s.enqueueTx(tx, callbackID, in, nowMs)
		return terr
	})
	if err != nil {
		return 0, hub.NewError(hub.CodeInternal, err.Error())
	}
	if out.dropped != nil {
		s.bestEffortAudit("queue_dropped", "", "", "", "", out.dropped)
		obs.Default().Counter("agentos.callback.queue_dropped", nil, 1)
	}
	if out.degraded != nil {
		s.bestEffortAudit("degraded", out.degradedSubject, "", out.degradedClientID, "", out.degraded)
		s.emitStatus(&persistedSub{Subject: out.degradedSubject, ClientID: out.degradedClientID, CallbackID: callbackID}, hub.CallbackStateDegraded, "queue_overflow", 0)
		obs.Default().Counter("agentos.callback.degraded", map[string]string{"reason": "queue_overflow"}, 1)
		return 0, nil
	}
	if out.seq > 0 {
		obs.Default().Counter("agentos.callback.enqueued", map[string]string{"notification_type": in.NotificationType}, 1)
	}
	return out.seq, nil
}
