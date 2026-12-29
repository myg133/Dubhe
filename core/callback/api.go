package callback

import (
	"encoding/json"

	"agentos/core/hub"
	"agentos/core/store"
)

func notifyOf(types, topics []string, filters map[string]any) hub.CallbackNotify {
	return hub.CallbackNotify{
		Types:   append([]string(nil), types...),
		Topics:  append([]string(nil), topics...),
		Filters: cloneFilters(filters),
	}
}

func cloneFilters(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func subInfo(sub *persistedSub, depth int) hub.CallbackSubInfo {
	return hub.CallbackSubInfo{
		CallbackID:      sub.CallbackID,
		Subject:         sub.Subject,
		DeptID:          sub.DeptID,
		MaxSensitivity:  sub.MaxSensitivity,
		Roles:           append([]string(nil), sub.Roles...),
		ClientID:        sub.ClientID,
		Source:          sub.Source,
		WireProfile:     sub.WireProfile,
		TaskID:          sub.TaskID,
		URL:             sub.URL,
		URLHost:         sub.URLHost,
		URLPathSHA256:   sub.URLPathSHA256,
		Notify:          notifyOf(sub.Types, sub.Topics, sub.Filters),
		State:           sub.State,
		NextSeq:         sub.NextSeq,
		DeliveredSeq:    sub.DeliveredSeq,
		QueueDepth:      depth,
		DeadLetterCount: sub.DeadLetterCount,
		ExpiresAtMs:     sub.ExpiresAtMs,
		ChallengeID:     sub.ChallengeID,
		LastErrorClass:  sub.LastErrorClass,
		CreatedAtMs:     sub.CreatedAtMs,
		UpdatedAtMs:     sub.UpdatedAtMs,
	}
}

func (s *Service) CallbackList(ident hub.Identity) []hub.CallbackSubInfo {
	out := []hub.CallbackSubInfo{}
	nowMs := s.nowMs()
	_ = s.st.View(func(tx *store.Tx) error {
		subs, err := listSubsTx(tx)
		if err != nil {
			return err
		}
		for _, sub := range subs {
			if sub.Subject != ident.Subject {
				continue
			}
			items, ierr := listItemsTx(tx, sub.CallbackID)
			if ierr != nil {
				return ierr
			}
			out = append(out, subInfo(sub, queueDepthItems(items, nowMs)))
		}
		return nil
	})
	return out
}

func (s *Service) CallbackActiveSubscriptions() []hub.CallbackSubInfo {
	out := []hub.CallbackSubInfo{}
	nowMs := s.nowMs()
	_ = s.st.View(func(tx *store.Tx) error {
		subs, err := listSubsTx(tx)
		if err != nil {
			return err
		}
		for _, sub := range subs {
			if sub.State != hub.CallbackStateActive {
				continue
			}
			if sub.ExpiresAtMs > 0 && sub.ExpiresAtMs <= nowMs {
				continue
			}
			out = append(out, subInfo(sub, 0))
		}
		return nil
	})
	return out
}

func (s *Service) CallbackRevoke(ident hub.Identity, callbackID, traceID string) *hub.HubError {
	nowMs := s.nowMs()
	var herr *hub.HubError
	var auditDetail map[string]any
	var queueDepth int
	err := s.st.Update(func(tx *store.Tx) error {
		sub, ok, err := getSubTx(tx, callbackID)
		if err != nil {
			return err
		}
		if !ok {
			herr = hub.NewError(hub.CodeNotFound, "callback not found")
			return nil
		}
		if sub.Subject != ident.Subject {
			herr = hub.NewError(hub.CodeForbidden, "callback belongs to another subject")
			return nil
		}
		if sub.State == hub.CallbackStateRevoked {
			return nil
		}
		items, ierr := listItemsTx(tx, callbackID)
		if ierr != nil {
			return ierr
		}
		queueDepth = queueDepthItems(items, nowMs)
		prev := sub.State
		sub.State = hub.CallbackStateRevoked
		sub.CredentialSealed = ""
		sub.Pending = nil
		sub.ChallengeID = ""
		sub.StateBeforeChallenge = ""
		sub.UpdatedAtMs = nowMs
		if err := putSubTx(tx, sub); err != nil {
			return err
		}
		auditDetail = map[string]any{
			"callback_id": sub.CallbackID, "previous_state": prev, "state": sub.State,
			"reason": "owner_revoked", "dead_letter_count": sub.DeadLetterCount, "queue_depth": queueDepth,
		}
		return nil
	})
	if err != nil {
		return hub.NewError(hub.CodeInternal, err.Error())
	}
	if herr != nil {
		return herr
	}
	if auditDetail != nil {
		s.bestEffortAudit("revoked", ident.Subject, ident.DeptID, ident.ClientID, traceID, auditDetail)
		s.emitStatus(&persistedSub{Subject: ident.Subject, ClientID: ident.ClientID, CallbackID: callbackID}, hub.CallbackStateRevoked, "owner_revoked", 0)
	}
	return nil
}

func buildPullPage(sub *persistedSub, items []*persistedItem, sinceSeq int64, limit int, nowMs int64) hub.CallbackPullPage {
	page := hub.CallbackPullPage{CallbackID: sub.CallbackID, Events: []hub.CallbackPullItem{}, NextSeq: sinceSeq}
	page.LatestSeq = sub.NextSeq - 1
	if page.LatestSeq < 0 {
		page.LatestSeq = 0
	}
	for _, it := range items {
		if it.Seq <= sinceSeq {
			continue
		}
		if it.ExpiresAtMs > 0 && it.ExpiresAtMs <= nowMs {
			continue
		}
		payload := it.PayloadJSON
		if len(payload) == 0 {
			payload = json.RawMessage("null")
		}
		page.Events = append(page.Events, hub.CallbackPullItem{
			Seq: it.Seq, NotificationType: it.NotificationType, Topic: it.Topic,
			TsMs: it.EnqueueAtMs, DeliveryID: it.DeliveryID, DeliveryState: it.State,
			Payload: payload, Attempts: it.Attempts,
		})
		page.NextSeq = it.Seq
		if len(page.Events) >= limit {
			break
		}
	}
	return page
}

func (s *Service) CallbackPull(ident hub.Identity, callbackID string, sinceSeq int64, limit int) (hub.CallbackPullPage, *hub.HubError) {
	var page hub.CallbackPullPage
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	nowMs := s.nowMs()
	var herr *hub.HubError
	err := s.st.View(func(tx *store.Tx) error {
		sub, ok, err := getSubTx(tx, callbackID)
		if err != nil {
			return err
		}
		if !ok || sub.State == hub.CallbackStateRevoked {
			herr = hub.NewError(hub.CodeNotFound, "callback not found")
			return nil
		}
		if sub.Subject != ident.Subject {
			herr = hub.NewError(hub.CodeForbidden, "callback belongs to another subject")
			return nil
		}
		items, ierr := listItemsTx(tx, callbackID)
		if ierr != nil {
			return ierr
		}
		page = buildPullPage(sub, items, sinceSeq, limit, nowMs)
		return nil
	})
	if err != nil {
		return page, hub.NewError(hub.CodeInternal, err.Error())
	}
	if herr != nil {
		return page, herr
	}
	return page, nil
}
