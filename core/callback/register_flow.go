package callback

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"time"

	"agentos/core/hub"
	"agentos/core/store"
)

var errStateChanged = errors.New("callback state changed")

func (s *Service) lookupWithTimeout(ctx context.Context, host string) ([]net.IP, error) {
	timeout := time.Duration(s.cfg.ConnectTimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return s.lookup(cctx, host)
}

func ptrNotify(n hub.CallbackNotify) *hub.CallbackNotify {
	cp := n
	return &cp
}

func sha256Hex(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

func (s *Service) createChallengeTx(tx *store.Tx, sub *persistedSub, rawURL, host, pathHash, credSealed string, nowMs int64) (string, int64, error) {
	chID := "chl-" + randomHex(6)
	nonce := randomToken(24)
	exp := nowMs + s.cfg.ChallengeTTLMs
	ch := &persistedChallenge{
		ChallengeID: chID, CallbackID: sub.CallbackID, Subject: sub.Subject, ClientID: sub.ClientID,
		URL: rawURL, CredentialSealed: credSealed, NonceHash: sha256Hex(nonce),
		Attempts: 0, State: challengeStatePending, CreatedAtMs: nowMs, ExpiresAtMs: exp,
	}
	if err := putChallengeTx(tx, ch); err != nil {
		return "", 0, err
	}
	s.mu.Lock()
	s.nonces[chID] = nonce
	s.mu.Unlock()
	sub.ChallengeID = chID
	sub.UpdatedAtMs = nowMs
	return chID, exp, nil
}

func (s *Service) launchChallenge(challengeID string) {
	if challengeID == "" {
		return
	}
	s.wg.Add(1)
	go s.runChallenge(challengeID)
}

func effectiveAuditFields(sub *persistedSub) (string, string, []string, []string) {
	if sub.Pending != nil {
		return sub.Pending.URLHost, sub.Pending.URLPathSHA256, append([]string(nil), sub.Pending.Types...), append([]string(nil), sub.Pending.Topics...)
	}
	return sub.URLHost, sub.URLPathSHA256, append([]string(nil), sub.Types...), append([]string(nil), sub.Topics...)
}

func regAuditDetail(sub *persistedSub, changed []string, correlationID string) map[string]any {
	host, pathHash, types, topics := effectiveAuditFields(sub)
	state := sub.State
	if sub.Pending != nil {
		state = hub.CallbackStateChallengePending
	}
	return map[string]any{
		"callback_id": sub.CallbackID, "client_id": sub.ClientID, "host": host, "path_sha256": pathHash,
		"types": types, "topics": topics, "state": state, "changed": changed, "correlation_id": correlationID,
	}
}

func (s *Service) challengeRateDenied(ident hub.Identity, clientID, callbackID, host, correlationID string, retryMs int64) *hub.HubError {
	s.bestEffortAudit("rate_limited", ident.Subject, ident.DeptID, clientID, correlationID, map[string]any{
		"callback_id": callbackID, "host": host, "reason": "challenge_rate_limit",
		"limit": s.cfg.ChallengeRateLimitPer10Min, "observed": s.cfg.ChallengeRateLimitPer10Min + 1,
	})
	e := hub.NewError(hub.CodeRateLimited, "challenge rate limit exceeded")
	if retryMs > 0 {
		e.RetryAfterMs = int(retryMs)
	} else {
		e.RetryAfterMs = 1000
	}
	return e
}

func rejectHostPath(raw string, eval urlPolicyResult) (string, string) {
	host := eval.Host
	pathHash := eval.PathSHA256
	if host != "" && pathHash != "" {
		return host, pathHash
	}
	if parsed, reason := parseCallbackURL(raw); reason == "" {
		if host == "" {
			host = parsed.Host
		}
		if pathHash == "" {
			pathHash = pathDigest(parsed.Path)
		}
	}
	return host, pathHash
}

func (s *Service) rejectDisabled(ident hub.Identity, req hub.CallbackRegisterRequest, decl hub.CallbackDeclaration) (hub.CallbackRegisterResult, *hub.HubError) {
	var res hub.CallbackRegisterResult
	host, pathHash := rejectHostPath(decl.URL, urlPolicyResult{})
	if req.Source == hub.CallbackSourceA2A {
		s.bestEffortAudit("blocked_ssrf", ident.Subject, ident.DeptID, req.ClientID, req.CorrelationID, map[string]any{
			"callback_id": req.RequestedID, "host": host, "reason": "disabled", "limit": 0, "observed": 0,
		})
		return res, hub.NewError(hub.CodeCallbackRejected, "callback push disabled")
	}
	s.bestEffortAudit("subscribed", ident.Subject, ident.DeptID, req.ClientID, req.CorrelationID, map[string]any{
		"callback_id": "", "client_id": req.ClientID, "host": host, "path_sha256": pathHash,
		"types": decl.Notify.Types, "topics": decl.Notify.Topics, "state": hub.CallbackStateRejected,
		"changed": []string{"disabled"}, "correlation_id": req.CorrelationID,
	})
	res.Welcome = hub.CallbackWelcome{State: hub.CallbackStateRejected, Reason: "disabled", Notify: decl.Notify}
	return res, nil
}

func (s *Service) rejectBlocked(ident hub.Identity, req hub.CallbackRegisterRequest, decl hub.CallbackDeclaration, eval urlPolicyResult, nowMs int64) (hub.CallbackRegisterResult, *hub.HubError) {
	var res hub.CallbackRegisterResult
	host, pathHash := rejectHostPath(decl.URL, eval)
	if req.Source == hub.CallbackSourceA2A {
		s.bestEffortAudit("blocked_ssrf", ident.Subject, ident.DeptID, req.ClientID, req.CorrelationID, map[string]any{
			"callback_id": req.RequestedID, "host": host, "reason": eval.Reason, "limit": 0, "observed": 0,
		})
		return res, hub.NewError(hub.CodeCallbackRejected, "callback url rejected by policy")
	}
	existing, _ := s.findExistingSub(ident, req)
	if existing != nil && existing.State == hub.CallbackStateActive {
		s.bestEffortAudit("blocked_ssrf", ident.Subject, ident.DeptID, req.ClientID, req.CorrelationID, map[string]any{
			"callback_id": existing.CallbackID, "host": host, "reason": eval.Reason, "limit": 0, "observed": 0,
		})
		res.Welcome = hub.CallbackWelcome{
			CallbackID: existing.CallbackID, State: hub.CallbackStateRejected,
			Reason: "url_blocked", Notify: decl.Notify,
		}
		return res, nil
	}
	callbackID := ""
	if existing != nil {
		callbackID = existing.CallbackID
	}
	if callbackID == "" && s.countSubjectSubs(ident) < s.cfg.MaxSubscriptionsPerSubject {
		callbackID = "cb-" + randomHex(6)
	}
	if callbackID != "" {
		_ = s.st.Update(func(tx *store.Tx) error {
			sub, ok, err := getSubTx(tx, callbackID)
			if err != nil {
				return err
			}
			if !ok {
				sub = &persistedSub{CallbackID: callbackID, Subject: ident.Subject, ClientID: req.ClientID, Source: req.Source, WireProfile: req.WireProfile, NextSeq: 1, CreatedAtMs: nowMs}
			}
			sub.DeptID = ident.DeptID
			sub.MaxSensitivity = ident.MaxSensitivity
			sub.Roles = append([]string(nil), ident.Roles...)
			sub.TaskID = req.TaskID
			sub.URL = ""
			sub.URLHost = host
			sub.URLPathSHA256 = pathHash
			sub.CredentialSealed = ""
			sub.Types = decl.Notify.Types
			sub.Topics = decl.Notify.Topics
			sub.Filters = decl.Notify.Filters
			sub.State = hub.CallbackStateRejected
			sub.StateBeforeChallenge = ""
			sub.Pending = nil
			sub.ChallengeID = ""
			sub.LastErrorClass = "url_blocked"
			sub.UpdatedAtMs = nowMs
			return putSubTx(tx, sub)
		})
	}
	s.bestEffortAudit("blocked_ssrf", ident.Subject, ident.DeptID, req.ClientID, req.CorrelationID, map[string]any{
		"callback_id": callbackID, "host": host, "reason": eval.Reason, "limit": 0, "observed": 0,
	})
	res.Welcome = hub.CallbackWelcome{
		CallbackID: callbackID, State: hub.CallbackStateRejected,
		Reason: "url_blocked", Notify: decl.Notify,
	}
	return res, nil
}

func (s *Service) registerNew(ident hub.Identity, req hub.CallbackRegisterRequest, decl hub.CallbackDeclaration, eval urlPolicyResult, callbackID, sealed string, nowMs int64, res hub.CallbackRegisterResult) (hub.CallbackRegisterResult, *hub.HubError) {
	allowed, retry := s.consumeChallengeRate(ident.Subject, nowMs)
	if !allowed {
		return res, s.challengeRateDenied(ident, req.ClientID, callbackID, eval.Host, req.CorrelationID, retry)
	}
	sub := &persistedSub{
		CallbackID: callbackID, Subject: ident.Subject, DeptID: ident.DeptID,
		MaxSensitivity: ident.MaxSensitivity, Roles: append([]string(nil), ident.Roles...),
		ClientID: req.ClientID, Source: req.Source, WireProfile: req.WireProfile, TaskID: req.TaskID,
		URL: decl.URL, URLHost: eval.Host, URLPathSHA256: eval.PathSHA256, CredentialSealed: sealed,
		Types: decl.Notify.Types, Topics: decl.Notify.Topics, Filters: decl.Notify.Filters,
		State: hub.CallbackStateChallengePending, NextSeq: 1, CreatedAtMs: nowMs, UpdatedAtMs: nowMs,
	}
	var chExp int64
	err := s.st.Update(func(tx *store.Tx) error {
		_, exp, cerr := s.createChallengeTx(tx, sub, decl.URL, eval.Host, eval.PathSHA256, sealed, nowMs)
		if cerr != nil {
			return cerr
		}
		chExp = exp
		return putSubTx(tx, sub)
	})
	if err != nil {
		return res, hub.NewError(hub.CodeInternal, err.Error())
	}
	s.bestEffortAudit("subscribed", sub.Subject, sub.DeptID, sub.ClientID, req.CorrelationID, regAuditDetail(sub, []string{"created"}, req.CorrelationID))
	s.launchChallenge(sub.ChallengeID)
	res.Welcome = hub.CallbackWelcome{
		CallbackID: callbackID, State: hub.CallbackStateChallengePending,
		ChallengeID: sub.ChallengeID, ExpiresAtMs: chExp, Notify: ptrNotify(*decl.Notify),
	}
	res.Record = subInfo(sub, 0)
	return res, nil
}

func (s *Service) registerExisting(ident hub.Identity, req hub.CallbackRegisterRequest, decl hub.CallbackDeclaration, eval urlPolicyResult, existing *persistedSub, sealed string, nowMs int64, res hub.CallbackRegisterResult) (hub.CallbackRegisterResult, *hub.HubError) {
	switch existing.State {
	case hub.CallbackStateActive:
		return s.registerActive(ident, req, decl, eval, existing, sealed, nowMs, res)
	case hub.CallbackStateChallengePending:
		return s.registerPending(ident, req, decl, eval, existing, sealed, nowMs, res)
	default:
		return s.registerRechallenge(ident, req, decl, eval, existing, sealed, nowMs, res)
	}
}

func (s *Service) registerActive(ident hub.Identity, req hub.CallbackRegisterRequest, decl hub.CallbackDeclaration, eval urlPolicyResult, existing *persistedSub, sealed string, nowMs int64, res hub.CallbackRegisterResult) (hub.CallbackRegisterResult, *hub.HubError) {
	oldCred, credErr := s.openSubCredential(existing)
	credSame := credErr == nil && credentialsEqual(oldCred, *decl.Credential)
	urlSame := existing.URL == decl.URL
	notifySame := sameNotify(existing.Types, existing.Topics, existing.Filters, decl)
	if !urlSame || !credSame {
		return s.registerActiveChange(ident, req, decl, eval, existing, sealed, nowMs, res)
	}
	changed := []string{}
	decision := "subscribed"
	if !notifySame {
		changed = []string{"notify"}
		decision = "config_changed"
	}
	err := s.st.Update(func(tx *store.Tx) error {
		sub, ok, err := getSubTx(tx, existing.CallbackID)
		if err != nil {
			return err
		}
		if !ok || sub.State != hub.CallbackStateActive {
			return errStateChanged
		}
		sub.DeptID = ident.DeptID
		sub.MaxSensitivity = ident.MaxSensitivity
		sub.Roles = append([]string(nil), ident.Roles...)
		if !notifySame {
			sub.Types = decl.Notify.Types
			sub.Topics = decl.Notify.Topics
			sub.Filters = decl.Notify.Filters
		}
		sub.ExpiresAtMs = nowMs + s.cfg.SubscriptionTTLMs
		sub.UpdatedAtMs = nowMs
		sub.LastErrorClass = ""
		return putSubTx(tx, sub)
	})
	if err != nil {
		return res, hub.NewError(hub.CodeConflict, "callback state changed during registration")
	}
	s.bestEffortAudit(decision, ident.Subject, ident.DeptID, req.ClientID, req.CorrelationID, regAuditDetail(&persistedSub{
		CallbackID: existing.CallbackID, ClientID: existing.ClientID, URLHost: eval.Host, URLPathSHA256: eval.PathSHA256,
		Types: decl.Notify.Types, Topics: decl.Notify.Topics, State: hub.CallbackStateActive,
	}, changed, req.CorrelationID))
	subView := *existing
	subView.Types = decl.Notify.Types
	subView.Topics = decl.Notify.Topics
	subView.Filters = decl.Notify.Filters
	subView.URL = decl.URL
	subView.URLHost = eval.Host
	subView.URLPathSHA256 = eval.PathSHA256
	subView.State = hub.CallbackStateActive
	subView.ExpiresAtMs = nowMs + s.cfg.SubscriptionTTLMs
	subView.UpdatedAtMs = nowMs
	res.Welcome = hub.CallbackWelcome{
		CallbackID: existing.CallbackID, State: hub.CallbackStateActive,
		ExpiresAtMs: subView.ExpiresAtMs, Notify: ptrNotify(*decl.Notify),
	}
	res.Record = subInfo(&subView, 0)
	return res, nil
}

func (s *Service) registerActiveChange(ident hub.Identity, req hub.CallbackRegisterRequest, decl hub.CallbackDeclaration, eval urlPolicyResult, existing *persistedSub, sealed string, nowMs int64, res hub.CallbackRegisterResult) (hub.CallbackRegisterResult, *hub.HubError) {
	allowed, retry := s.consumeChallengeRate(ident.Subject, nowMs)
	if !allowed {
		return res, s.challengeRateDenied(ident, req.ClientID, existing.CallbackID, eval.Host, req.CorrelationID, retry)
	}
	oldCred, credErr := s.openSubCredential(existing)
	changed := []string{}
	if existing.URL != decl.URL {
		changed = append(changed, "url")
	}
	if credErr != nil || !credentialsEqual(oldCred, *decl.Credential) {
		changed = append(changed, "credential")
	}
	if len(changed) == 0 {
		changed = []string{"config"}
	}
	var chExp int64
	var subAfter persistedSub
	err := s.st.Update(func(tx *store.Tx) error {
		sub, ok, err := getSubTx(tx, existing.CallbackID)
		if err != nil {
			return err
		}
		if !ok || sub.State != hub.CallbackStateActive {
			return errStateChanged
		}
		chID, exp, cerr := s.createChallengeTx(tx, sub, decl.URL, eval.Host, eval.PathSHA256, sealed, nowMs)
		if cerr != nil {
			return cerr
		}
		chExp = exp
		sub.Pending = &pendingConfig{
			URL: decl.URL, URLHost: eval.Host, URLPathSHA256: eval.PathSHA256, CredentialSealed: sealed,
			Types: decl.Notify.Types, Topics: decl.Notify.Topics, Filters: decl.Notify.Filters, ChallengeID: chID,
		}
		sub.DeptID = ident.DeptID
		sub.MaxSensitivity = ident.MaxSensitivity
		sub.Roles = append([]string(nil), ident.Roles...)
		sub.UpdatedAtMs = nowMs
		subAfter = *sub
		return putSubTx(tx, sub)
	})
	if err != nil {
		return res, hub.NewError(hub.CodeConflict, "callback state changed during registration")
	}
	s.bestEffortAudit("config_changed", ident.Subject, ident.DeptID, req.ClientID, req.CorrelationID, regAuditDetail(&subAfter, changed, req.CorrelationID))
	s.launchChallenge(subAfter.ChallengeID)
	res.Welcome = hub.CallbackWelcome{
		CallbackID: existing.CallbackID, State: hub.CallbackStateChallengePending,
		ChallengeID: subAfter.ChallengeID, ExpiresAtMs: chExp, Notify: ptrNotify(*decl.Notify),
	}
	res.Record = subInfo(&subAfter, 0)
	return res, nil
}

func (s *Service) pendingChallengeUsable(sub *persistedSub, nowMs int64) (int64, bool) {
	if sub.ChallengeID == "" {
		return 0, false
	}
	var exp int64
	usable := false
	_ = s.st.View(func(tx *store.Tx) error {
		ch, ok, err := getChallengeTx(tx, sub.ChallengeID)
		if err != nil || !ok {
			return err
		}
		if ch.State == challengeStatePending && ch.ExpiresAtMs > nowMs && ch.CallbackID == sub.CallbackID {
			exp = ch.ExpiresAtMs
			usable = true
		}
		return nil
	})
	return exp, usable
}

func (s *Service) reusePendingChallenge(ident hub.Identity, req hub.CallbackRegisterRequest, decl hub.CallbackDeclaration, existing *persistedSub, nowMs int64, res hub.CallbackRegisterResult) (hub.CallbackRegisterResult, bool) {
	exp, usable := s.pendingChallengeUsable(existing, nowMs)
	if !usable {
		return res, false
	}
	_ = s.st.Update(func(tx *store.Tx) error {
		sub, ok, err := getSubTx(tx, existing.CallbackID)
		if err != nil || !ok || sub.State != hub.CallbackStateChallengePending {
			return err
		}
		sub.DeptID = ident.DeptID
		sub.MaxSensitivity = ident.MaxSensitivity
		sub.Roles = append([]string(nil), ident.Roles...)
		sub.UpdatedAtMs = nowMs
		return putSubTx(tx, sub)
	})
	s.bestEffortAudit("subscribed", ident.Subject, ident.DeptID, req.ClientID, req.CorrelationID, regAuditDetail(existing, []string{}, req.CorrelationID))
	res.Welcome = hub.CallbackWelcome{
		CallbackID: existing.CallbackID, State: hub.CallbackStateChallengePending,
		ChallengeID: existing.ChallengeID, ExpiresAtMs: exp, Notify: ptrNotify(*decl.Notify),
	}
	res.Record = subInfo(existing, 0)
	return res, true
}

func (s *Service) registerPending(ident hub.Identity, req hub.CallbackRegisterRequest, decl hub.CallbackDeclaration, eval urlPolicyResult, existing *persistedSub, sealed string, nowMs int64, res hub.CallbackRegisterResult) (hub.CallbackRegisterResult, *hub.HubError) {
	oldCred, credErr := s.openSubCredential(existing)
	sameConfig := existing.URL == decl.URL && credErr == nil && credentialsEqual(oldCred, *decl.Credential) && sameNotify(existing.Types, existing.Topics, existing.Filters, decl)
	if sameConfig {
		if reused, ok := s.reusePendingChallenge(ident, req, decl, existing, nowMs, res); ok {
			return reused, nil
		}
	}
	allowed, retry := s.consumeChallengeRate(ident.Subject, nowMs)
	if !allowed {
		return res, s.challengeRateDenied(ident, req.ClientID, existing.CallbackID, eval.Host, req.CorrelationID, retry)
	}
	changed := configChangedFields(existing.URL, oldCred, credErr, existing.Types, existing.Topics, existing.Filters, decl)
	var chExp int64
	var subAfter persistedSub
	err := s.st.Update(func(tx *store.Tx) error {
		sub, ok, err := getSubTx(tx, existing.CallbackID)
		if err != nil {
			return err
		}
		if !ok || sub.State != hub.CallbackStateChallengePending {
			return errStateChanged
		}
		sub.URL = decl.URL
		sub.URLHost = eval.Host
		sub.URLPathSHA256 = eval.PathSHA256
		sub.CredentialSealed = sealed
		sub.Types = decl.Notify.Types
		sub.Topics = decl.Notify.Topics
		sub.Filters = decl.Notify.Filters
		sub.Pending = nil
		sub.StateBeforeChallenge = ""
		sub.DeptID = ident.DeptID
		sub.MaxSensitivity = ident.MaxSensitivity
		sub.Roles = append([]string(nil), ident.Roles...)
		_, exp, cerr := s.createChallengeTx(tx, sub, decl.URL, eval.Host, eval.PathSHA256, sealed, nowMs)
		if cerr != nil {
			return cerr
		}
		chExp = exp
		subAfter = *sub
		return putSubTx(tx, sub)
	})
	if err != nil {
		return res, hub.NewError(hub.CodeConflict, "callback state changed during registration")
	}
	decision := "subscribed"
	if len(changed) > 0 {
		decision = "config_changed"
	}
	s.bestEffortAudit(decision, ident.Subject, ident.DeptID, req.ClientID, req.CorrelationID, regAuditDetail(&subAfter, changed, req.CorrelationID))
	s.launchChallenge(subAfter.ChallengeID)
	res.Welcome = hub.CallbackWelcome{
		CallbackID: existing.CallbackID, State: hub.CallbackStateChallengePending,
		ChallengeID: subAfter.ChallengeID, ExpiresAtMs: chExp, Notify: ptrNotify(*decl.Notify),
	}
	res.Record = subInfo(&subAfter, 0)
	return res, nil
}

func configChangedFields(oldURL string, oldCred hub.CallbackCredential, credErr error, oldTypes, oldTopics []string, oldFilters map[string]any, decl hub.CallbackDeclaration) []string {
	changed := []string{}
	if oldURL != decl.URL {
		changed = append(changed, "url")
	}
	if credErr != nil || !credentialsEqual(oldCred, *decl.Credential) {
		changed = append(changed, "credential")
	}
	if !stringSlicesEqual(oldTypes, decl.Notify.Types) || !stringSlicesEqual(oldTopics, decl.Notify.Topics) || !filtersEqual(oldFilters, decl.Notify.Filters) {
		changed = append(changed, "notify")
	}
	return changed
}

func (s *Service) registerRechallenge(ident hub.Identity, req hub.CallbackRegisterRequest, decl hub.CallbackDeclaration, eval urlPolicyResult, existing *persistedSub, sealed string, nowMs int64, res hub.CallbackRegisterResult) (hub.CallbackRegisterResult, *hub.HubError) {
	allowed, retry := s.consumeChallengeRate(ident.Subject, nowMs)
	if !allowed {
		return res, s.challengeRateDenied(ident, req.ClientID, existing.CallbackID, eval.Host, req.CorrelationID, retry)
	}
	oldCred, credErr := s.openSubCredential(existing)
	changed := configChangedFields(existing.URL, oldCred, credErr, existing.Types, existing.Topics, existing.Filters, decl)
	var chExp int64
	var subAfter persistedSub
	err := s.st.Update(func(tx *store.Tx) error {
		sub, ok, err := getSubTx(tx, existing.CallbackID)
		if err != nil {
			return err
		}
		if !ok || sub.State == hub.CallbackStateActive || sub.State == hub.CallbackStateRevoked {
			return errStateChanged
		}
		prev := sub.State
		sub.URL = decl.URL
		sub.URLHost = eval.Host
		sub.URLPathSHA256 = eval.PathSHA256
		sub.CredentialSealed = sealed
		sub.Types = decl.Notify.Types
		sub.Topics = decl.Notify.Topics
		sub.Filters = decl.Notify.Filters
		sub.State = hub.CallbackStateChallengePending
		sub.StateBeforeChallenge = ""
		if prev == hub.CallbackStateDegraded || prev == hub.CallbackStateExpired {
			sub.StateBeforeChallenge = prev
		}
		sub.Pending = nil
		sub.DeptID = ident.DeptID
		sub.MaxSensitivity = ident.MaxSensitivity
		sub.Roles = append([]string(nil), ident.Roles...)
		sub.LastErrorClass = ""
		_, exp, cerr := s.createChallengeTx(tx, sub, decl.URL, eval.Host, eval.PathSHA256, sealed, nowMs)
		if cerr != nil {
			return cerr
		}
		chExp = exp
		subAfter = *sub
		return putSubTx(tx, sub)
	})
	if err != nil {
		return res, hub.NewError(hub.CodeConflict, "callback state changed during registration")
	}
	decision := "subscribed"
	if len(changed) > 0 {
		decision = "config_changed"
	}
	s.bestEffortAudit(decision, ident.Subject, ident.DeptID, req.ClientID, req.CorrelationID, regAuditDetail(&subAfter, changed, req.CorrelationID))
	s.launchChallenge(subAfter.ChallengeID)
	res.Welcome = hub.CallbackWelcome{
		CallbackID: existing.CallbackID, State: hub.CallbackStateChallengePending,
		ChallengeID: subAfter.ChallengeID, ExpiresAtMs: chExp, Notify: ptrNotify(*decl.Notify),
	}
	res.Record = subInfo(&subAfter, 0)
	return res, nil
}
