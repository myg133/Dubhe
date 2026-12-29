package callback

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"sort"
	"strings"

	"agentos/core/hub"
	"agentos/core/store"
)

var validCallbackTopics = map[string]bool{
	"funnel": true, "tasks": true, "approvals": true, "audit": true, "situation": true, "notices": true,
}

var validCallbackTypes = map[string]bool{
	hub.CallbackTypeEvent: true, hub.CallbackTypeTaskTerminal: true, hub.CallbackTypeApprovalRequest: true,
}

func normalizeDeclaration(ident hub.Identity, decl hub.CallbackDeclaration) (hub.CallbackDeclaration, *hub.HubError) {
	var out hub.CallbackDeclaration
	raw := decl.URL
	if raw == "" || strings.TrimSpace(raw) != raw {
		return out, hub.NewError(hub.CodeUnsupportedType, "callback.url is required")
	}
	if decl.Credential == nil {
		return out, hub.NewError(hub.CodeUnsupportedType, "callback.credential is required")
	}
	if herr := validateCredentialFields(decl.Credential); herr != nil {
		return out, herr
	}
	if decl.Notify == nil {
		return out, hub.NewError(hub.CodeUnsupportedType, "callback.notify is required")
	}
	notify, herr := normalizeNotify(ident, decl.Notify)
	if herr != nil {
		return out, herr
	}
	out.URL = raw
	out.Credential = &hub.CallbackCredential{HMACSecret: decl.Credential.HMACSecret, BearerToken: decl.Credential.BearerToken}
	out.Notify = &notify
	return out, nil
}

func validateCredentialFields(c *hub.CallbackCredential) *hub.HubError {
	raw, err := base64.RawURLEncoding.DecodeString(c.HMACSecret)
	if err != nil || len(raw) < 32 || len(raw) > 64 {
		return hub.NewError(hub.CodeUnsupportedType, "callback.credential.hmac_secret must be base64url of 32-64 bytes")
	}
	if c.BearerToken != "" {
		if len(c.BearerToken) > 4096 || hasControlChars(c.BearerToken) {
			return hub.NewError(hub.CodeUnsupportedType, "callback.credential.bearer_token is invalid")
		}
	}
	return nil
}

func normalizeNotify(ident hub.Identity, n *hub.CallbackNotify) (hub.CallbackNotify, *hub.HubError) {
	var out hub.CallbackNotify
	types, herr := normalizeCallbackTypes(n.Types)
	if herr != nil {
		return out, herr
	}
	topics, herr := normalizeCallbackTopics(n.Topics)
	if herr != nil {
		return out, herr
	}
	if containsString(types, hub.CallbackTypeTaskTerminal) && !containsString(topics, "tasks") {
		return out, hub.NewError(hub.CodeUnsupportedType, "callback.notify.topics must include tasks for task.terminal")
	}
	if containsString(types, hub.CallbackTypeApprovalRequest) && !containsString(topics, "approvals") {
		return out, hub.NewError(hub.CodeUnsupportedType, "callback.notify.topics must include approvals for approval.request")
	}
	filters, herr := normalizeCallbackFilters(ident, n.Filters)
	if herr != nil {
		return out, herr
	}
	out.Types = types
	out.Topics = topics
	out.Filters = filters
	return out, nil
}

func normalizeCallbackTypes(in []string) ([]string, *hub.HubError) {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range in {
		t := strings.ToLower(strings.TrimSpace(v))
		if t == "" || seen[t] {
			continue
		}
		if !validCallbackTypes[t] {
			return nil, hub.NewError(hub.CodeUnsupportedType, "unknown callback notification type")
		}
		seen[t] = true
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, hub.NewError(hub.CodeUnsupportedType, "callback.notify.types must contain at least one type")
	}
	sort.Strings(out)
	return out, nil
}

func normalizeCallbackTopics(in []string) ([]string, *hub.HubError) {
	if len(in) == 0 {
		return []string{"approvals", "tasks"}, nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, v := range in {
		t := strings.ToLower(strings.TrimSpace(v))
		if t == "" || seen[t] {
			continue
		}
		if !validCallbackTopics[t] {
			return nil, hub.NewError(hub.CodeUnsupportedType, "unknown callback notify topic")
		}
		seen[t] = true
		out = append(out, t)
	}
	if len(out) == 0 {
		return []string{"approvals", "tasks"}, nil
	}
	sort.Strings(out)
	return out, nil
}

func normalizeCallbackFilters(ident hub.Identity, in map[string]any) (map[string]any, *hub.HubError) {
	if len(in) == 0 {
		return nil, nil
	}
	out := map[string]any{}
	for k, v := range in {
		switch k {
		case "dept_id", "task_id", "requester":
		default:
			return nil, hub.NewError(hub.CodeUnsupportedType, "unknown callback notify filter key")
		}
		s, ok := v.(string)
		if !ok || strings.TrimSpace(s) == "" || len(s) > 128 {
			return nil, hub.NewError(hub.CodeUnsupportedType, "callback notify filter value is invalid")
		}
		if k == "requester" && s != ident.Subject {
			return nil, hub.NewError(hub.CodeForbidden, "callback notify filter requester must equal authenticated subject")
		}
		out[k] = s
	}
	return out, nil
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func filtersEqual(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	ra, _ := json.Marshal(a)
	rb, _ := json.Marshal(b)
	return string(ra) == string(rb)
}

func credentialsEqual(a, b hub.CallbackCredential) bool {
	return a.HMACSecret == b.HMACSecret && a.BearerToken == b.BearerToken
}

func sameNotify(typesA, topicsA []string, filtersA map[string]any, decl hub.CallbackDeclaration) bool {
	if decl.Notify == nil {
		return false
	}
	return stringSlicesEqual(typesA, decl.Notify.Types) && stringSlicesEqual(topicsA, decl.Notify.Topics) && filtersEqual(filtersA, decl.Notify.Filters)
}

func (s *Service) openSubCredential(sub *persistedSub) (hub.CallbackCredential, error) {
	return s.open(sub.CallbackID, sub.CredentialSealed)
}

func (s *Service) sameConfigFull(sub *persistedSub, decl hub.CallbackDeclaration) bool {
	if sub.URL != decl.URL || decl.Credential == nil {
		return false
	}
	cred, err := s.openSubCredential(sub)
	if err != nil || !credentialsEqual(cred, *decl.Credential) {
		return false
	}
	return sameNotify(sub.Types, sub.Topics, sub.Filters, decl)
}

func validRequestedCallbackID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '_' || ch == '-' {
			continue
		}
		return false
	}
	return true
}

func findA2ASubTx(tx *store.Tx, ident hub.Identity, req hub.CallbackRegisterRequest) (*persistedSub, *hub.HubError) {
	if req.RequestedID == "" {
		return nil, nil
	}
	sub, ok, err := getSubTx(tx, req.RequestedID)
	if err != nil {
		return nil, hub.NewError(hub.CodeInternal, err.Error())
	}
	if !ok {
		return nil, nil
	}
	if sub.Subject != ident.Subject || sub.Source != hub.CallbackSourceA2A || sub.TaskID != req.TaskID || sub.State == hub.CallbackStateRevoked {
		return nil, hub.NewError(hub.CodeConflict, "callback id already in use")
	}
	return sub, nil
}

func findNativeSubTx(tx *store.Tx, ident hub.Identity, clientID string) *persistedSub {
	subs, err := listSubsTx(tx)
	if err != nil {
		return nil
	}
	var found *persistedSub
	for _, sub := range subs {
		if sub.Subject != ident.Subject || sub.Source != hub.CallbackSourceNative || sub.ClientID != clientID {
			continue
		}
		if sub.State == hub.CallbackStateRevoked {
			continue
		}
		if found == nil || sub.UpdatedAtMs > found.UpdatedAtMs {
			found = sub
		}
	}
	return found
}

func (s *Service) findExistingSub(ident hub.Identity, req hub.CallbackRegisterRequest) (*persistedSub, *hub.HubError) {
	var found *persistedSub
	var herr *hub.HubError
	err := s.st.View(func(tx *store.Tx) error {
		if req.Source == hub.CallbackSourceA2A {
			found, herr = findA2ASubTx(tx, ident, req)
			return nil
		}
		if req.Source == hub.CallbackSourceNative {
			found = findNativeSubTx(tx, ident, req.ClientID)
		}
		return nil
	})
	if err != nil {
		return nil, hub.NewError(hub.CodeInternal, err.Error())
	}
	return found, herr
}

func (s *Service) countSubjectSubs(ident hub.Identity) int {
	n := 0
	_ = s.st.View(func(tx *store.Tx) error {
		subs, err := listSubsTx(tx)
		if err != nil {
			return err
		}
		for _, sub := range subs {
			if sub.Subject == ident.Subject && sub.State != hub.CallbackStateRevoked {
				n++
			}
		}
		return nil
	})
	return n
}

func (s *Service) consumeChallengeRate(subject string, nowMs int64) (bool, int64) {
	ok, retry := s.challengeLimit.allow(subject, nowMs)
	if !ok {
		return false, retry
	}
	ok, retry = s.challengeGlob.allow("global", nowMs)
	if !ok {
		return false, retry
	}
	return true, 0
}

func (s *Service) reuseA2ASecret(req hub.CallbackRegisterRequest, existing *persistedSub, decl *hub.CallbackDeclaration, res *hub.CallbackRegisterResult) *hub.HubError {
	if req.Source != hub.CallbackSourceA2A || !req.GenerateSecret || existing == nil {
		return nil
	}
	res.SigningSecret = ""
	cred, err := s.openSubCredential(existing)
	if err != nil {
		return hub.NewError(hub.CodeConflict, "existing callback credential cannot be reused")
	}
	if existing.URL != decl.URL || cred.BearerToken != decl.Credential.BearerToken || !sameNotify(existing.Types, existing.Topics, existing.Filters, *decl) {
		return hub.NewError(hub.CodeConflict, "callback id exists with different config")
	}
	decl.Credential.HMACSecret = cred.HMACSecret
	return nil
}

func applyGeneratedA2ASecret(req *hub.CallbackRegisterRequest, res *hub.CallbackRegisterResult) {
	if req.Source != hub.CallbackSourceA2A || !req.GenerateSecret {
		return
	}
	if req.Declaration.Credential == nil || req.Declaration.Credential.HMACSecret != "" {
		return
	}
	secret := randomToken(32)
	req.Declaration.Credential.HMACSecret = secret
	res.SigningSecret = secret
}

func defaultProfileForSource(source string) string {
	if source == hub.CallbackSourceA2A {
		return hub.CallbackProfileA2A
	}
	return hub.CallbackProfileNative
}

func resolveRegistrationID(req hub.CallbackRegisterRequest, existing *persistedSub) (string, *hub.HubError) {
	if existing != nil {
		return existing.CallbackID, nil
	}
	if req.RequestedID != "" {
		if !validRequestedCallbackID(req.RequestedID) {
			return "", hub.NewError(hub.CodeUnsupportedType, "pushNotificationConfig.id is invalid")
		}
		return req.RequestedID, nil
	}
	return "cb-" + randomHex(6), nil
}

func (s *Service) checkSubscriptionQuota(ident hub.Identity, req hub.CallbackRegisterRequest, existing *persistedSub, callbackID, host string) *hub.HubError {
	if existing != nil {
		return nil
	}
	observed := s.countSubjectSubs(ident)
	if observed < s.cfg.MaxSubscriptionsPerSubject {
		return nil
	}
	s.bestEffortAudit("rate_limited", ident.Subject, ident.DeptID, req.ClientID, req.CorrelationID, map[string]any{
		"callback_id": callbackID, "host": host, "reason": "subscription_quota",
		"limit": s.cfg.MaxSubscriptionsPerSubject, "observed": observed + 1,
	})
	e := hub.NewError(hub.CodeRateLimited, "callback subscription quota exceeded")
	e.RetryAfterMs = 60000
	return e
}

func prepareRegisterRequest(ident hub.Identity, req hub.CallbackRegisterRequest) (hub.CallbackRegisterRequest, hub.CallbackDeclaration, *hub.HubError) {
	decl, herr := normalizeDeclaration(ident, req.Declaration)
	if herr != nil {
		return req, decl, herr
	}
	if req.Source == "" {
		req.Source = hub.CallbackSourceNative
	}
	if req.WireProfile == "" {
		req.WireProfile = defaultProfileForSource(req.Source)
	}
	if req.Source == hub.CallbackSourceNative && strings.TrimSpace(req.ClientID) == "" {
		return req, decl, hub.NewError(hub.CodeUnsupportedType, "client_id is required")
	}
	return req, decl, nil
}

func (s *Service) CallbackRegister(ctx context.Context, ident hub.Identity, req hub.CallbackRegisterRequest) (hub.CallbackRegisterResult, *hub.HubError) {
	var res hub.CallbackRegisterResult
	applyGeneratedA2ASecret(&req, &res)
	req, decl, herr := prepareRegisterRequest(ident, req)
	if herr != nil {
		return res, herr
	}
	if !s.cfg.Enabled {
		return s.rejectDisabled(ident, req, decl)
	}
	nowMs := s.nowMs()
	eval := evaluateCallbackURL(ctx, s.cfg, decl.URL, s.lookupWithTimeout)
	if !eval.Allowed {
		return s.rejectBlocked(ident, req, decl, eval, nowMs)
	}
	existing, herr := s.findExistingSub(ident, req)
	if herr != nil {
		return res, herr
	}
	if herr := s.reuseA2ASecret(req, existing, &decl, &res); herr != nil {
		return res, herr
	}
	if existing != nil && req.Source == hub.CallbackSourceA2A && !s.sameConfigFull(existing, decl) {
		return res, hub.NewError(hub.CodeConflict, "callback id exists with different config")
	}
	callbackID, herr := resolveRegistrationID(req, existing)
	if herr != nil {
		return res, herr
	}
	if herr := s.checkSubscriptionQuota(ident, req, existing, callbackID, eval.Host); herr != nil {
		return res, herr
	}
	sealed, serr := s.seal(callbackID, *decl.Credential)
	if serr != nil {
		return res, hub.NewError(hub.CodeInternal, serr.Error())
	}
	if existing == nil {
		return s.registerNew(ident, req, decl, eval, callbackID, sealed, nowMs, res)
	}
	return s.registerExisting(ident, req, decl, eval, existing, sealed, nowMs, res)
}
