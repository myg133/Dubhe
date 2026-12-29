package callback

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"agentos/core/hub"
	"agentos/core/store"
	"agentos/shared/obs"
)

const maxChallengeAttempts = 3

type senderInfo struct {
	CoreID string `json:"core_id"`
}

type challengeEnvelope struct {
	V           string     `json:"v"`
	Kind        string     `json:"kind"`
	CallbackID  string     `json:"callback_id"`
	ChallengeID string     `json:"challenge_id"`
	Nonce       string     `json:"nonce"`
	TsMs        int64      `json:"ts_ms"`
	ExpiresAtMs int64      `json:"expires_at_ms"`
	Sender      senderInfo `json:"sender"`
}

type headerInput struct {
	callbackID       string
	deliveryID       string
	seq              int64
	includeSeq       bool
	notificationType string
	attempt          int
	tsMs             int64
	cred             hub.CallbackCredential
	body             []byte
	challengeID      string
}

func (s *Service) signedHeaders(in headerInput) (http.Header, error) {
	secret, err := base64.RawURLEncoding.DecodeString(in.cred.HMACSecret)
	if err != nil {
		return nil, err
	}
	ts := strconv.FormatInt(in.tsMs, 10)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(in.body)
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("User-Agent", "Dubhe-Callback/1.0")
	h.Set("X-Dubhe-Callback-Id", in.callbackID)
	h.Set("X-Dubhe-Delivery-Id", in.deliveryID)
	if in.includeSeq {
		h.Set("X-Dubhe-Seq", strconv.FormatInt(in.seq, 10))
	}
	h.Set("X-Dubhe-Notification-Type", in.notificationType)
	h.Set("X-Dubhe-Attempt", strconv.Itoa(in.attempt))
	h.Set("X-Dubhe-Timestamp", ts)
	h.Set("X-Dubhe-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	if in.challengeID != "" {
		h.Set("X-Dubhe-Challenge-Id", in.challengeID)
	}
	if in.cred.BearerToken != "" {
		h.Set("Authorization", "Bearer "+in.cred.BearerToken)
	}
	return h, nil
}

func (s *Service) loadChallenge(id string) (*persistedChallenge, bool) {
	var out *persistedChallenge
	_ = s.st.View(func(tx *store.Tx) error {
		ch, ok, err := getChallengeTx(tx, id)
		if err != nil || !ok {
			return err
		}
		cp := *ch
		out = &cp
		return nil
	})
	return out, out != nil
}

func (s *Service) nonceFor(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nonces[id]
}

func (s *Service) clearNonce(id string) {
	s.mu.Lock()
	delete(s.nonces, id)
	s.mu.Unlock()
}

func (s *Service) markChallengeAttempt(id string, attempt int) {
	_ = s.st.Update(func(tx *store.Tx) error {
		ch, ok, err := getChallengeTx(tx, id)
		if err != nil || !ok {
			return err
		}
		if ch.State != challengeStatePending {
			return nil
		}
		ch.Attempts = attempt
		return putChallengeTx(tx, ch)
	})
}

func (s *Service) challengeDelay(attempt int) time.Duration {
	idx := attempt - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(s.challengeBackoffs) {
		idx = len(s.challengeBackoffs) - 1
	}
	if idx < 0 {
		return 0
	}
	return s.challengeBackoffs[idx]
}

type challengeAttemptResult struct {
	Success   bool
	Retryable bool
	Class     string
	ElapsedMs int64
}

func (s *Service) sendChallengeOnce(ch *persistedChallenge, nonce string, attempt int) challengeAttemptResult {
	cred, err := s.open(ch.CallbackID, ch.CredentialSealed)
	if err != nil {
		return challengeAttemptResult{Class: "credential", Retryable: false}
	}
	eval := evaluateCallbackURL(s.ctx, s.cfg, ch.URL, s.lookupWithTimeout)
	if !eval.Allowed {
		return challengeAttemptResult{Class: "url_blocked", Retryable: false}
	}
	ts := s.nowMs()
	body, merr := json.Marshal(challengeEnvelope{
		V: "callback.v1", Kind: "challenge", CallbackID: ch.CallbackID, ChallengeID: ch.ChallengeID,
		Nonce: nonce, TsMs: ts, ExpiresAtMs: ch.ExpiresAtMs, Sender: senderInfo{CoreID: s.coreID},
	})
	if merr != nil {
		return challengeAttemptResult{Class: "encode", Retryable: false}
	}
	hdrs, herr := s.signedHeaders(headerInput{
		callbackID: ch.CallbackID, deliveryID: ch.ChallengeID, notificationType: "challenge",
		attempt: attempt, tsMs: ts, cred: cred, body: body, challengeID: ch.ChallengeID,
	})
	if herr != nil {
		return challengeAttemptResult{Class: "credential", Retryable: false}
	}
	client := buildCallbackClient(s.cfg, eval, s.caPool, s.lookup)
	res := doPost(s.ctx, client, ch.URL, body, hdrs)
	out := challengeAttemptResult{Class: res.Class, Retryable: res.Retryable, ElapsedMs: res.ElapsedMs}
	if res.Retryable {
		return out
	}
	if res.Status >= 200 && res.Status < 300 {
		return verifyChallengeResponse(ch, res.Body, out)
	}
	if out.Class == "" {
		out.Class = "challenge_http"
	}
	return out
}

func verifyChallengeResponse(ch *persistedChallenge, body []byte, out challengeAttemptResult) challengeAttemptResult {
	var resp struct {
		ChallengeID string `json:"challenge_id"`
		Nonce       string `json:"nonce"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		out.Class = "challenge_bad_response"
		return out
	}
	gotHash := sha256Hex(resp.Nonce)
	if subtle.ConstantTimeCompare([]byte(gotHash), []byte(ch.NonceHash)) != 1 || resp.ChallengeID != ch.ChallengeID {
		out.Class = "challenge_mismatch"
		return out
	}
	out.Success = true
	out.Class = ""
	return out
}

func (s *Service) runChallenge(challengeID string) {
	defer s.wg.Done()
	ch, ok := s.loadChallenge(challengeID)
	if !ok || ch.State != challengeStatePending {
		s.clearNonce(challengeID)
		return
	}
	defer s.clearNonce(challengeID)
	nonce := s.nonceFor(challengeID)
	for attempt := 1; attempt <= maxChallengeAttempts; attempt++ {
		if s.ctx.Err() != nil {
			return
		}
		if s.nowMs() >= ch.ExpiresAtMs {
			s.completeChallengeFailure(ch.CallbackID, challengeID, attempt-1, "expired", 0)
			return
		}
		res := s.sendChallengeOnce(ch, nonce, attempt)
		s.markChallengeAttempt(challengeID, attempt)
		s.bestEffortAudit("challenge_sent", ch.Subject, "", ch.ClientID, "", map[string]any{
			"callback_id": ch.CallbackID, "challenge_id": challengeID, "attempt": attempt,
			"outcome": "sent", "error_class": res.Class, "elapsed_ms": res.ElapsedMs,
		})
		if res.Success {
			s.completeChallengeSuccess(ch.CallbackID, challengeID, attempt, res.ElapsedMs)
			return
		}
		if !res.Retryable || attempt >= maxChallengeAttempts {
			s.completeChallengeFailure(ch.CallbackID, challengeID, attempt, res.Class, res.ElapsedMs)
			return
		}
		if !s.waitChallengeRetry(ch, challengeID, attempt, res.Class, res.ElapsedMs) {
			return
		}
	}
	s.completeChallengeFailure(ch.CallbackID, challengeID, maxChallengeAttempts, "attempts_exhausted", 0)
}

func (s *Service) waitChallengeRetry(ch *persistedChallenge, challengeID string, attempt int, class string, elapsedMs int64) bool {
	delay := s.challengeDelay(attempt)
	remaining := ch.ExpiresAtMs - s.nowMs()
	if remaining <= 0 {
		s.completeChallengeFailure(ch.CallbackID, challengeID, attempt, "expired", elapsedMs)
		return false
	}
	if delay.Milliseconds() > remaining {
		delay = time.Duration(remaining) * time.Millisecond
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-s.ctx.Done():
		return false
	case <-timer.C:
	}
	if s.nowMs() >= ch.ExpiresAtMs {
		s.completeChallengeFailure(ch.CallbackID, challengeID, attempt, "expired", elapsedMs)
		return false
	}
	return true
}

func pendingConfigChanges(p *pendingConfig, oldURL, oldHost, oldPath, oldCred string, oldTypes, oldTopics []string, oldFilters map[string]any) []string {
	changed := []string{}
	if p.URL != oldURL || p.URLHost != oldHost || p.URLPathSHA256 != oldPath {
		changed = append(changed, "url")
	}
	if p.CredentialSealed != oldCred {
		changed = append(changed, "credential")
	}
	if !stringSlicesEqual(p.Types, oldTypes) || !stringSlicesEqual(p.Topics, oldTopics) || !filtersEqual(p.Filters, oldFilters) {
		changed = append(changed, "notify")
	}
	return changed
}

func applyPendingConfig(sub *persistedSub, p *pendingConfig) {
	sub.URL = p.URL
	sub.URLHost = p.URLHost
	sub.URLPathSHA256 = p.URLPathSHA256
	sub.CredentialSealed = p.CredentialSealed
	sub.Types = p.Types
	sub.Topics = p.Topics
	sub.Filters = p.Filters
	sub.Pending = nil
}

func (s *Service) applyChallengeSuccessTx(tx *store.Tx, sub *persistedSub, nowMs int64) (map[string]any, map[string]any, bool, error) {
	oldURL, oldHost, oldPath, oldCred := sub.URL, sub.URLHost, sub.URLPathSHA256, sub.CredentialSealed
	oldTypes, oldTopics, oldFilters := sub.Types, sub.Topics, sub.Filters
	changed := []string{}
	applied := false
	if sub.Pending != nil {
		changed = pendingConfigChanges(sub.Pending, oldURL, oldHost, oldPath, oldCred, oldTypes, oldTopics, oldFilters)
		applyPendingConfig(sub, sub.Pending)
		applied = true
	}
	prevState := sub.StateBeforeChallenge
	sub.State = hub.CallbackStateActive
	sub.ExpiresAtMs = nowMs + s.cfg.SubscriptionTTLMs
	sub.ChallengeID = ""
	sub.StateBeforeChallenge = ""
	sub.LastErrorClass = ""
	sub.UpdatedAtMs = nowMs
	changedDetail := regAuditDetail(sub, changed, "")
	var recovered map[string]any
	if prevState == hub.CallbackStateDegraded || prevState == hub.CallbackStateExpired {
		items, _ := listItemsTx(tx, sub.CallbackID)
		recovered = map[string]any{
			"callback_id": sub.CallbackID, "previous_state": prevState, "state": sub.State,
			"reason": "challenge_verified", "dead_letter_count": sub.DeadLetterCount,
			"queue_depth": queueDepthItems(items, nowMs),
		}
	}
	return changedDetail, recovered, applied, nil
}

func (s *Service) completeChallengeSuccess(callbackID, challengeID string, attempt int, elapsedMs int64) {
	nowMs := s.nowMs()
	var subOut *persistedSub
	var changedDetail map[string]any
	var recovered map[string]any
	appliedPending := false
	known := false
	err := s.st.Update(func(tx *store.Tx) error {
		ch, ok, err := getChallengeTx(tx, challengeID)
		if err != nil {
			return err
		}
		if !ok || ch.State != challengeStatePending {
			return nil
		}
		known = true
		ch.State = challengeStateVerified
		sub, ok, err := getSubTx(tx, callbackID)
		if err != nil {
			return err
		}
		if !ok || sub.ChallengeID != challengeID {
			return putChallengeTx(tx, ch)
		}
		changedDetail, recovered, appliedPending, err = s.applyChallengeSuccessTx(tx, sub, nowMs)
		if err != nil {
			return err
		}
		subOut = sub
		if err := putSubTx(tx, sub); err != nil {
			return err
		}
		return putChallengeTx(tx, ch)
	})
	if err != nil || !known || subOut == nil {
		return
	}
	if appliedPending {
		s.bestEffortAudit("config_changed", subOut.Subject, subOut.DeptID, subOut.ClientID, "", changedDetail)
	}
	if recovered != nil {
		s.bestEffortAudit("recovered", subOut.Subject, subOut.DeptID, subOut.ClientID, "", recovered)
	}
	s.bestEffortAudit("challenge_succeeded", subOut.Subject, subOut.DeptID, subOut.ClientID, "", map[string]any{
		"callback_id": callbackID, "challenge_id": challengeID, "attempt": attempt,
		"outcome": "succeeded", "elapsed_ms": elapsedMs,
	})
	obs.Default().Counter("agentos.callback.challenge", map[string]string{"outcome": "succeeded"}, 1)
	s.emitStatus(subOut, hub.CallbackStateActive, "challenge_verified", subOut.ExpiresAtMs)
}

func applyChallengeFailureTx(sub *persistedSub, nowMs int64) {
	if sub.State == hub.CallbackStateActive && sub.Pending != nil {
		sub.Pending = nil
		sub.ChallengeID = ""
		sub.UpdatedAtMs = nowMs
		return
	}
	sub.Pending = nil
	sub.State = hub.CallbackStateRejected
	sub.StateBeforeChallenge = ""
	sub.ChallengeID = ""
	sub.LastErrorClass = "challenge_failed"
	sub.UpdatedAtMs = nowMs
}

func (s *Service) completeChallengeFailure(callbackID, challengeID string, attempt int, errClass string, elapsedMs int64) {
	nowMs := s.nowMs()
	var subOut *persistedSub
	known := false
	err := s.st.Update(func(tx *store.Tx) error {
		ch, ok, err := getChallengeTx(tx, challengeID)
		if err != nil {
			return err
		}
		if !ok || ch.State != challengeStatePending {
			return nil
		}
		known = true
		if attempt < ch.Attempts {
			attempt = ch.Attempts
		}
		ch.State = challengeStateFailed
		sub, ok, err := getSubTx(tx, callbackID)
		if err != nil {
			return err
		}
		if !ok || sub.ChallengeID != challengeID {
			return putChallengeTx(tx, ch)
		}
		applyChallengeFailureTx(sub, nowMs)
		subOut = sub
		if err := putSubTx(tx, sub); err != nil {
			return err
		}
		return putChallengeTx(tx, ch)
	})
	if err != nil || !known || subOut == nil {
		return
	}
	s.bestEffortAudit("challenge_failed", subOut.Subject, subOut.DeptID, subOut.ClientID, "", map[string]any{
		"callback_id": callbackID, "challenge_id": challengeID, "attempt": attempt,
		"outcome": "failed", "error_class": errClass, "elapsed_ms": elapsedMs,
	})
	obs.Default().Counter("agentos.callback.challenge", map[string]string{"outcome": "failed"}, 1)
	exp := int64(0)
	if subOut.State == hub.CallbackStateActive {
		exp = subOut.ExpiresAtMs
	}
	s.emitStatus(subOut, subOut.State, "challenge_failed", exp)
}

func (s *Service) sweepExpiredChallenges(nowMs int64) {
	var expired []persistedChallenge
	_ = s.st.View(func(tx *store.Tx) error {
		list, err := listChallengesTx(tx)
		if err != nil {
			return err
		}
		for _, ch := range list {
			if ch.State == challengeStatePending && ch.ExpiresAtMs <= nowMs {
				expired = append(expired, *ch)
			}
		}
		return nil
	})
	for _, ch := range expired {
		s.completeChallengeFailure(ch.CallbackID, ch.ChallengeID, ch.Attempts, "expired", 0)
	}
}
