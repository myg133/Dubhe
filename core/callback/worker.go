package callback

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"agentos/core/hub"
	"agentos/core/store"
	"agentos/shared/obs"
)

type notificationEnvelope struct {
	V                string          `json:"v"`
	Kind             string          `json:"kind"`
	CallbackID       string          `json:"callback_id"`
	DeliveryID       string          `json:"delivery_id"`
	Seq              int64           `json:"seq"`
	NotificationType string          `json:"notification_type"`
	Topic            string          `json:"topic"`
	TsMs             int64           `json:"ts_ms"`
	Attempt          int             `json:"attempt"`
	Sender           senderInfo      `json:"sender"`
	Sensitivity      string          `json:"sensitivity"`
	TraceID          string          `json:"trace_id,omitempty"`
	Payload          json.RawMessage `json:"payload"`
}

func (s *Service) run() {
	defer s.wg.Done()
	s.tickOnce()
	t := time.NewTicker(s.tick)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			s.tickOnce()
		}
	}
}

func (s *Service) tickOnce() {
	if !s.cfg.Enabled {
		return
	}
	nowMs := s.nowMs()
	s.sweepExpiredSubs(nowMs)
	s.sweepExpiredChallenges(nowMs)
	s.expireItems(nowMs)
	s.schedule(nowMs)
}

func (s *Service) loadSub(callbackID string) (*persistedSub, bool) {
	var out *persistedSub
	_ = s.st.View(func(tx *store.Tx) error {
		sub, ok, err := getSubTx(tx, callbackID)
		if err != nil || !ok {
			return err
		}
		cp := *sub
		out = &cp
		return nil
	})
	return out, out != nil
}

func (s *Service) loadItems(callbackID string) []*persistedItem {
	var out []*persistedItem
	_ = s.st.View(func(tx *store.Tx) error {
		items, err := listItemsTx(tx, callbackID)
		if err != nil {
			return err
		}
		out = items
		return nil
	})
	return out
}

func (s *Service) hasExpiredSubs(nowMs int64) bool {
	due := false
	_ = s.st.View(func(tx *store.Tx) error {
		subs, err := listSubsTx(tx)
		if err != nil {
			return err
		}
		for _, sub := range subs {
			if sub.State == hub.CallbackStateActive && sub.ExpiresAtMs > 0 && sub.ExpiresAtMs <= nowMs {
				due = true
				return nil
			}
		}
		return nil
	})
	return due
}

func (s *Service) sweepExpiredSubs(nowMs int64) {
	if !s.hasExpiredSubs(nowMs) {
		return
	}
	var expired []*persistedSub
	var details []map[string]any
	_ = s.st.Update(func(tx *store.Tx) error {
		subs, err := listSubsTx(tx)
		if err != nil {
			return err
		}
		for _, sub := range subs {
			if sub.State != hub.CallbackStateActive {
				continue
			}
			if sub.ExpiresAtMs == 0 || sub.ExpiresAtMs > nowMs {
				continue
			}
			items, ierr := listItemsTx(tx, sub.CallbackID)
			if ierr != nil {
				return ierr
			}
			prev := sub.State
			sub.State = hub.CallbackStateExpired
			sub.Pending = nil
			sub.ChallengeID = ""
			sub.StateBeforeChallenge = ""
			sub.LastErrorClass = "ttl_expired"
			sub.UpdatedAtMs = nowMs
			if err := putSubTx(tx, sub); err != nil {
				return err
			}
			cp := *sub
			expired = append(expired, &cp)
			details = append(details, map[string]any{
				"callback_id": sub.CallbackID, "previous_state": prev, "state": sub.State,
				"reason": "ttl_expired", "dead_letter_count": sub.DeadLetterCount,
				"queue_depth": queueDepthItems(items, nowMs),
			})
		}
		return nil
	})
	for i, sub := range expired {
		s.bestEffortAudit("expired", sub.Subject, sub.DeptID, sub.ClientID, "", details[i])
		s.emitStatus(sub, hub.CallbackStateExpired, "ttl_expired", 0)
	}
}

type expiredItemInfo struct {
	sub *persistedSub
	it  *persistedItem
}

func (s *Service) expireItemsForSubTx(tx *store.Tx, sub *persistedSub, nowMs int64) ([]expiredItemInfo, []degradedEvent, error) {
	items, err := listItemsTx(tx, sub.CallbackID)
	if err != nil {
		return nil, nil, err
	}
	var expired []expiredItemInfo
	changedSub := false
	for _, it := range items {
		if !nonTerminalItem(it) || it.ExpiresAtMs == 0 || it.ExpiresAtMs > nowMs {
			continue
		}
		it.State = itemStateDeadLetter
		it.DeadLetterAtMs = nowMs
		it.LastErrorClass = "ttl_expired"
		it.LeaseUntilMs = 0
		if err := putItemTx(tx, sub.CallbackID, it); err != nil {
			return nil, nil, err
		}
		cp := *it
		expired = append(expired, expiredItemInfo{sub: sub, it: &cp})
		recordDeadLetterWindow(sub, nowMs)
		changedSub = true
	}
	if !changedSub {
		return expired, nil, nil
	}
	var degs []degradedEvent
	if sub.State == hub.CallbackStateActive && deadLetterThresholdHit(sub, nowMs) {
		detail := degradeSubTx(sub, "dead_letter_threshold", nowMs, queueDepthItems(items, nowMs))
		degs = append(degs, degradedEvent{sub: sub, detail: detail, reason: "dead_letter_threshold"})
	}
	if err := advanceWatermarkTx(tx, sub); err != nil {
		return nil, nil, err
	}
	if err := putSubTx(tx, sub); err != nil {
		return nil, nil, err
	}
	return expired, degs, nil
}

func (s *Service) hasExpiredItems(nowMs int64) bool {
	due := false
	_ = s.st.View(func(tx *store.Tx) error {
		subs, err := listSubsTx(tx)
		if err != nil {
			return err
		}
		for _, sub := range subs {
			if sub.State == hub.CallbackStateRevoked {
				continue
			}
			items, ierr := listItemsTx(tx, sub.CallbackID)
			if ierr != nil {
				return ierr
			}
			for _, it := range items {
				if nonTerminalItem(it) && it.ExpiresAtMs > 0 && it.ExpiresAtMs <= nowMs {
					due = true
					return nil
				}
			}
		}
		return nil
	})
	return due
}

func (s *Service) expireItems(nowMs int64) {
	if !s.hasExpiredItems(nowMs) {
		return
	}
	var expired []expiredItemInfo
	var degradeEvents []degradedEvent
	_ = s.st.Update(func(tx *store.Tx) error {
		subs, err := listSubsTx(tx)
		if err != nil {
			return err
		}
		for _, sub := range subs {
			if sub.State == hub.CallbackStateRevoked {
				continue
			}
			ex, dg, eerr := s.expireItemsForSubTx(tx, sub, nowMs)
			if eerr != nil {
				return eerr
			}
			expired = append(expired, ex...)
			degradeEvents = append(degradeEvents, dg...)
		}
		return nil
	})
	for _, info := range expired {
		s.auditAttempt(info.sub, info.it, info.it.LastHTTPStatus, "dead_letter", "ttl_expired", 0)
	}
	s.emitDegraded(degradeEvents)
}

type degradedEvent struct {
	sub    *persistedSub
	detail map[string]any
	reason string
}

func (s *Service) emitDegraded(events []degradedEvent) {
	for _, ev := range events {
		s.bestEffortAudit("degraded", ev.sub.Subject, ev.sub.DeptID, ev.sub.ClientID, "", ev.detail)
		s.emitStatus(ev.sub, hub.CallbackStateDegraded, ev.reason, 0)
		obs.Default().Counter("agentos.callback.degraded", map[string]string{"reason": ev.reason}, 1)
	}
}

func (s *Service) schedule(nowMs int64) {
	for _, sub := range s.activeSubsForDispatch(nowMs) {
		subsInf, hostsInf, globalInf := s.inflightSnapshot()
		if globalInf >= s.cfg.MaxInFlightGlobal {
			return
		}
		capSlots := s.subSlots(sub, subsInf, hostsInf, globalInf)
		if capSlots <= 0 {
			continue
		}
		items := s.loadItems(sub.CallbackID)
		cands := s.pickCandidates(items, nowMs, capSlots)
		s.dispatchCandidates(sub, cands, nowMs)
	}
}

func (s *Service) activeSubsForDispatch(nowMs int64) []*persistedSub {
	out := []*persistedSub{}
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
			out = append(out, sub)
		}
		return nil
	})
	return out
}

func (s *Service) subSlots(sub *persistedSub, subsInf, hostsInf map[string]int, globalInf int) int {
	slots := s.cfg.MaxInFlight - subsInf[sub.CallbackID]
	if hostCap := 4 - hostsInf[sub.URLHost]; hostCap < slots {
		slots = hostCap
	}
	if globalCap := s.cfg.MaxInFlightGlobal - globalInf; globalCap < slots {
		slots = globalCap
	}
	return slots
}

func (s *Service) classifyItem(it *persistedItem, nowMs int64) string {
	if it.State == itemStateDelivered || it.State == itemStateDeadLetter {
		return "done"
	}
	if it.ExpiresAtMs > 0 && it.ExpiresAtMs <= nowMs {
		return "skip"
	}
	if it.State == itemStateInFlight {
		if it.LeaseUntilMs > nowMs {
			return "busy"
		}
		if it.Attempts >= s.cfg.MaxAttempts {
			return "lease_dead"
		}
		return "candidate"
	}
	if it.State == itemStateRetryWait && it.NextAttemptAtMs > nowMs {
		return "retry_future"
	}
	return "candidate"
}

func (s *Service) pickCandidates(items []*persistedItem, nowMs int64, capSlots int) []*persistedItem {
	out := []*persistedItem{}
	for _, it := range items {
		if len(out) >= capSlots {
			break
		}
		kind := s.classifyItem(it, nowMs)
		if kind == "done" || kind == "skip" {
			continue
		}
		if kind == "busy" || kind == "retry_future" {
			if s.cfg.MaxInFlight == 1 {
				return out
			}
			continue
		}
		out = append(out, it)
		if s.cfg.MaxInFlight == 1 {
			break
		}
	}
	return out
}

func (s *Service) dispatchCandidates(sub *persistedSub, cands []*persistedItem, nowMs int64) {
	for _, it := range cands {
		if it.State == itemStateInFlight && it.Attempts >= s.cfg.MaxAttempts {
			s.leaseExhausted(sub, it, nowMs)
			continue
		}
		if !s.allowRate(sub.CallbackID, nowMs) {
			s.deferItem(sub.CallbackID, it.Seq, nowMs+500)
			return
		}
		claimed, ok := s.claimItem(sub.CallbackID, it.Seq, nowMs)
		if !ok {
			continue
		}
		s.incInflight(sub.CallbackID, sub.URLHost)
		subCopy := *sub
		s.wg.Add(1)
		go s.attempt(&subCopy, claimed)
		if s.cfg.MaxInFlight == 1 {
			return
		}
	}
}

func (s *Service) leaseExhausted(sub *persistedSub, it *persistedItem, nowMs int64) {
	it.State = itemStateDeadLetter
	it.DeadLetterAtMs = nowMs
	it.LastErrorClass = "lease_expired"
	it.LeaseUntilMs = 0
	_ = s.st.Update(func(tx *store.Tx) error {
		return putItemTx(tx, sub.CallbackID, it)
	})
	s.finishDeadLetter(sub.CallbackID, it, 0, "lease_expired", nowMs)
}

func (s *Service) claimItem(callbackID string, seq int64, nowMs int64) (*persistedItem, bool) {
	var claimed *persistedItem
	err := s.st.Update(func(tx *store.Tx) error {
		it, ok, err := getItemTx(tx, callbackID, seq)
		if err != nil || !ok {
			return err
		}
		if it.State == itemStateDelivered || it.State == itemStateDeadLetter {
			return nil
		}
		if it.State == itemStateInFlight && it.LeaseUntilMs > nowMs {
			return nil
		}
		if it.State == itemStateRetryWait && it.NextAttemptAtMs > nowMs {
			return nil
		}
		it.State = itemStateInFlight
		it.Attempts++
		it.LeaseUntilMs = nowMs + s.cfg.RequestTimeoutMs + 2000
		it.NextAttemptAtMs = 0
		if err := putItemTx(tx, callbackID, it); err != nil {
			return err
		}
		cp := *it
		claimed = &cp
		return nil
	})
	if err != nil {
		return nil, false
	}
	return claimed, claimed != nil
}

func (s *Service) deferItem(callbackID string, seq int64, nextAtMs int64) {
	_ = s.st.Update(func(tx *store.Tx) error {
		it, ok, err := getItemTx(tx, callbackID, seq)
		if err != nil || !ok {
			return err
		}
		if !nonTerminalItem(it) || it.State == itemStateInFlight {
			return nil
		}
		it.State = itemStateRetryWait
		it.NextAttemptAtMs = nextAtMs
		return putItemTx(tx, callbackID, it)
	})
}

func (s *Service) revertClaim(callbackID string, seq int64) {
	_ = s.st.Update(func(tx *store.Tx) error {
		it, ok, err := getItemTx(tx, callbackID, seq)
		if err != nil || !ok {
			return err
		}
		if it.State != itemStateInFlight {
			return nil
		}
		it.State = itemStateQueued
		it.LeaseUntilMs = 0
		if it.Attempts > 0 {
			it.Attempts--
		}
		return putItemTx(tx, callbackID, it)
	})
}

func (s *Service) buildNotificationBody(sub *persistedSub, it *persistedItem, tsMs int64) ([]byte, error) {
	payload := it.PayloadJSON
	if len(payload) == 0 {
		payload = json.RawMessage("null")
	}
	return json.Marshal(notificationEnvelope{
		V: "callback.v1", Kind: "notification", CallbackID: sub.CallbackID, DeliveryID: it.DeliveryID,
		Seq: it.Seq, NotificationType: it.NotificationType, Topic: it.Topic, TsMs: tsMs,
		Attempt: it.Attempts, Sender: senderInfo{CoreID: s.coreID}, Sensitivity: it.Sensitivity,
		TraceID: it.TraceID, Payload: payload,
	})
}

func (s *Service) buildA2ATaskBody(ctx context.Context, sub *persistedSub, it *persistedItem) ([]byte, bool) {
	s.mu.Lock()
	builder := s.taskBuilder
	s.mu.Unlock()
	if builder == nil {
		return nil, false
	}
	taskID := sub.TaskID
	if taskID == "" {
		taskID = it.TaskID
	}
	if taskID == "" {
		return nil, false
	}
	ctxID := it.ContextID
	if ctxID == "" {
		ctxID = taskID
	}
	ident := hub.Identity{
		Subject: sub.Subject, DeptID: sub.DeptID, Roles: append([]string(nil), sub.Roles...),
		MaxSensitivity: sub.MaxSensitivity, ClientID: sub.ClientID,
	}
	task, ok := builder(ctx, ident, taskID, ctxID)
	if !ok || task == nil {
		return nil, false
	}
	raw, err := json.Marshal(task)
	if err != nil {
		return nil, false
	}
	return raw, true
}

type attemptOutcome struct {
	delivered      bool
	retry          bool
	httpStatus     int
	errClass       string
	retryAfterMs   int64
	delay          time.Duration
	buildFailed    bool
	shutdownCancel bool
}

func (s *Service) attempt(sub *persistedSub, it *persistedItem) {
	defer s.wg.Done()
	defer s.decInflight(sub.CallbackID, sub.URLHost)
	if s.ctx.Err() != nil {
		s.revertClaim(sub.CallbackID, it.Seq)
		return
	}
	fresh, ok := s.loadSub(sub.CallbackID)
	if !ok || fresh.State != hub.CallbackStateActive {
		s.revertClaim(sub.CallbackID, it.Seq)
		return
	}
	sub = fresh
	out := s.performAttempt(sub, it)
	if out.shutdownCancel {
		s.revertClaim(sub.CallbackID, it.Seq)
		return
	}
	s.finalizeAttempt(sub, it, out)
}

func (s *Service) buildAttemptBody(sub *persistedSub, it *persistedItem, nowMs int64) ([]byte, string) {
	if sub.WireProfile == hub.CallbackProfileA2A {
		raw, ok := s.buildA2ATaskBody(s.ctx, sub, it)
		if !ok {
			return nil, "task_unavailable"
		}
		return raw, ""
	}
	body, err := s.buildNotificationBody(sub, it, nowMs)
	if err != nil {
		return nil, "encode"
	}
	return body, ""
}

func (s *Service) buildAttemptRequest(sub *persistedSub, it *persistedItem, nowMs int64) ([]byte, http.Header, string) {
	cred, err := s.openSubCredential(sub)
	if err != nil {
		return nil, nil, "credential"
	}
	body, errClass := s.buildAttemptBody(sub, it, nowMs)
	if errClass != "" {
		return nil, nil, errClass
	}
	if len(body) > s.cfg.MaxBodyBytes {
		return nil, nil, "body_too_large"
	}
	hdrs, herr := s.signedHeaders(headerInput{
		callbackID: sub.CallbackID, deliveryID: it.DeliveryID, seq: it.Seq, includeSeq: true,
		notificationType: it.NotificationType, attempt: it.Attempts, tsMs: nowMs, cred: cred, body: body,
	})
	if herr != nil {
		return nil, nil, "credential"
	}
	return body, hdrs, ""
}

func (s *Service) performAttempt(sub *persistedSub, it *persistedItem) attemptOutcome {
	nowMs := s.nowMs()
	var out attemptOutcome
	if it.Attempts <= 0 {
		it.Attempts = 1
	}
	body, hdrs, buildClass := s.buildAttemptRequest(sub, it, nowMs)
	if buildClass != "" {
		out.errClass = buildClass
		return out
	}
	eval := evaluateCallbackURL(s.ctx, s.cfg, sub.URL, s.lookupWithTimeout)
	if !eval.Allowed {
		out.errClass = "url_blocked"
		return out
	}
	client := buildCallbackClient(s.cfg, eval, s.caPool, s.lookup)
	res := doPost(s.ctx, client, sub.URL, body, hdrs)
	out.httpStatus = res.Status
	out.errClass = res.Class
	out.retryAfterMs = res.RetryAfterMs
	if res.Err != nil && s.ctx.Err() != nil {
		out.shutdownCancel = true
		return out
	}
	if res.Status >= 200 && res.Status < 300 && res.Class == "" {
		out.delivered = true
		out.errClass = ""
		return out
	}
	if res.Retryable {
		out.retry = true
		out.delay = s.retryDelay(it.Attempts, res.RetryAfterMs)
		return out
	}
	if out.errClass == "" && res.Err != nil {
		out.errClass = "network"
	} else if out.errClass == "" {
		out.errClass = "http_error"
	}
	return out
}

func (s *Service) retryDelay(attempt int, retryAfterMs int64) time.Duration {
	if retryAfterMs > 0 {
		if retryAfterMs > s.cfg.BackoffMaxMs {
			retryAfterMs = s.cfg.BackoffMaxMs
		}
		return time.Duration(retryAfterMs) * time.Millisecond
	}
	v := s.cfg.BackoffBaseMs
	for i := 1; i < attempt; i++ {
		if v >= s.cfg.BackoffMaxMs {
			v = s.cfg.BackoffMaxMs
			break
		}
		v *= 2
	}
	if v > s.cfg.BackoffMaxMs {
		v = s.cfg.BackoffMaxMs
	}
	return s.jitter(attempt, time.Duration(v)*time.Millisecond)
}

func (s *Service) finalizeAttempt(sub *persistedSub, it *persistedItem, out attemptOutcome) {
	nowMs := s.nowMs()
	decision := "delivered"
	if !out.delivered {
		if out.retry && it.Attempts < s.cfg.MaxAttempts && nowMs < it.ExpiresAtMs {
			decision = "retry"
		} else {
			decision = "dead_letter"
		}
	}
	auditErr := s.appendAttemptAudit(sub, it, out.httpStatus, decision, out.errClass)
	if auditErr != nil {
		s.handleAuditBlock(sub, it, out.httpStatus, nowMs)
		return
	}
	s.applyAttemptState(sub, it, out, decision, nowMs)
}

func (s *Service) handleAuditBlock(sub *persistedSub, it *persistedItem, httpStatus int, nowMs int64) {
	var detail map[string]any
	var subOut *persistedSub
	err := s.st.Update(func(tx *store.Tx) error {
		it.State = itemStateDeadLetter
		it.DeadLetterAtMs = nowMs
		it.LastErrorClass = "audit_unavailable"
		it.LastHTTPStatus = httpStatus
		it.LeaseUntilMs = 0
		if err := putItemTx(tx, sub.CallbackID, it); err != nil {
			return err
		}
		fresh, ok, err := getSubTx(tx, sub.CallbackID)
		if err != nil || !ok {
			return err
		}
		items, _ := listItemsTx(tx, fresh.CallbackID)
		detail = degradeSubTx(fresh, "audit_unavailable", nowMs, queueDepthItems(items, nowMs))
		subOut = fresh
		return putSubTx(tx, fresh)
	})
	if err != nil || subOut == nil {
		return
	}
	s.emitDegraded([]degradedEvent{{sub: subOut, detail: detail, reason: "audit_unavailable"}})
}

func applyItemState(it *persistedItem, out attemptOutcome, decision string, nowMs int64) {
	it.LastHTTPStatus = out.httpStatus
	it.LeaseUntilMs = 0
	switch decision {
	case "delivered":
		it.State = itemStateDelivered
		it.DeliveredAtMs = nowMs
		it.LastErrorClass = ""
	case "retry":
		it.State = itemStateRetryWait
		it.NextAttemptAtMs = nowMs + out.delay.Milliseconds()
		it.LastErrorClass = out.errClass
	default:
		it.State = itemStateDeadLetter
		it.DeadLetterAtMs = nowMs
		it.LastErrorClass = out.errClass
	}
}

func deadLetterReason(fresh *persistedSub, out attemptOutcome, nowMs int64) string {
	if out.httpStatus == 401 || out.httpStatus == 403 {
		return "unauthorized"
	}
	if deadLetterThresholdHit(fresh, nowMs) {
		return "dead_letter_threshold"
	}
	return ""
}

func (s *Service) degradeAfterDead(tx *store.Tx, fresh *persistedSub, out attemptOutcome, nowMs int64) (degradedEvent, bool) {
	recordDeadLetterWindow(fresh, nowMs)
	reason := deadLetterReason(fresh, out, nowMs)
	if reason == "" || fresh.State != hub.CallbackStateActive {
		return degradedEvent{}, false
	}
	items, _ := listItemsTx(tx, fresh.CallbackID)
	detail := degradeSubTx(fresh, reason, nowMs, queueDepthItems(items, nowMs))
	return degradedEvent{sub: fresh, detail: detail, reason: reason}, true
}

func (s *Service) applyAttemptState(sub *persistedSub, it *persistedItem, out attemptOutcome, decision string, nowMs int64) {
	var degraded degradedEvent
	hasDegrade := false
	wasDelivered := false
	_ = s.st.Update(func(tx *store.Tx) error {
		fresh, ok, err := getSubTx(tx, sub.CallbackID)
		if err != nil {
			return err
		}
		applyItemState(it, out, decision, nowMs)
		wasDelivered = decision == "delivered"
		if err := putItemTx(tx, sub.CallbackID, it); err != nil {
			return err
		}
		if !ok || fresh == nil {
			return nil
		}
		if decision == "dead_letter" {
			degraded, hasDegrade = s.degradeAfterDead(tx, fresh, out, nowMs)
		}
		if err := advanceWatermarkTx(tx, fresh); err != nil {
			return err
		}
		return putSubTx(tx, fresh)
	})
	if decision == "delivered" && wasDelivered {
		obs.Default().Counter("agentos.callback.delivered", nil, 1)
	}
	if decision == "retry" {
		obs.Default().Counter("agentos.callback.failed", map[string]string{"error_class": out.errClass}, 1)
	}
	if decision == "dead_letter" {
		obs.Default().Counter("agentos.callback.dead_letter", map[string]string{"error_class": out.errClass}, 1)
	}
	if hasDegrade {
		s.emitDegraded([]degradedEvent{degraded})
	}
}

func (s *Service) auditAttempt(sub *persistedSub, it *persistedItem, httpStatus int, decision, errClass string, elapsedMs int64) {
	detail := map[string]any{
		"callback_id": sub.CallbackID, "delivery_id": it.DeliveryID, "seq": it.Seq,
		"notification_type": it.NotificationType, "topic": it.Topic, "attempt": it.Attempts,
		"host": sub.URLHost, "outcome": decision, "elapsed_ms": elapsedMs,
	}
	if httpStatus > 0 {
		detail["http_status"] = httpStatus
	}
	if errClass != "" {
		detail["error_class"] = errClass
	}
	s.bestEffortAudit(decision, sub.Subject, sub.DeptID, sub.ClientID, it.TraceID, detail)
}

func (s *Service) appendAttemptAudit(sub *persistedSub, it *persistedItem, httpStatus int, decision, errClass string) error {
	detail := map[string]any{
		"callback_id": sub.CallbackID, "delivery_id": it.DeliveryID, "seq": it.Seq,
		"notification_type": it.NotificationType, "topic": it.Topic, "attempt": it.Attempts,
		"host": sub.URLHost, "outcome": decision, "elapsed_ms": 0,
	}
	if httpStatus > 0 {
		detail["http_status"] = httpStatus
	}
	if errClass != "" {
		detail["error_class"] = errClass
	}
	return s.appendAudit(decision, sub.Subject, sub.DeptID, sub.ClientID, it.TraceID, detail)
}

func (s *Service) finishDeadLetter(callbackID string, it *persistedItem, httpStatus int, errClass string, nowMs int64) {
	var degraded degradedEvent
	hasDegrade := false
	var subOut *persistedSub
	_ = s.st.Update(func(tx *store.Tx) error {
		sub, ok, err := getSubTx(tx, callbackID)
		if err != nil || !ok {
			return err
		}
		recordDeadLetterWindow(sub, nowMs)
		if sub.State == hub.CallbackStateActive {
			reason := ""
			if httpStatus == 401 || httpStatus == 403 {
				reason = "unauthorized"
			} else if deadLetterThresholdHit(sub, nowMs) {
				reason = "dead_letter_threshold"
			}
			if reason != "" {
				items, _ := listItemsTx(tx, callbackID)
				detail := degradeSubTx(sub, reason, nowMs, queueDepthItems(items, nowMs))
				degraded = degradedEvent{sub: sub, detail: detail, reason: reason}
				hasDegrade = true
			}
		}
		if err := advanceWatermarkTx(tx, sub); err != nil {
			return err
		}
		cp := *sub
		subOut = &cp
		return putSubTx(tx, sub)
	})
	if subOut != nil {
		s.auditAttempt(subOut, it, httpStatus, "dead_letter", errClass, 0)
	}
	if hasDegrade {
		s.emitDegraded([]degradedEvent{degraded})
	}
}
