package northbound

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/core/hub"
)

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := UpgradeWS(w, r, s.maxMsg)
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	first, err := conn.ReadText()
	if err != nil {
		var tooLarge *ErrWSMessageTooLarge
		if errors.As(err, &tooLarge) {
			env := Envelope{V: ProtocolVersion, ID: "msg-" + uuid.NewString(), Type: TypeError, TsMs: s.nowMs()}
			out := EnvelopeError(env, hub.NewError(hub.CodePayloadTooLarge, "message too large"), "", "")
			if raw, merr := MarshalEnvelope(out); merr == nil {
				_ = conn.WriteText(raw)
			}
			_ = conn.WriteClose(1009, "message too large")
		}
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	var env Envelope
	if err := json.Unmarshal(first, &env); err != nil {
		s.wsSendFatal(conn, Envelope{ID: "msg-" + uuid.NewString()}, hub.NewError(hub.CodeUnsupportedType, "invalid JSON frame: "+err.Error()))
		return
	}
	if env.V != ProtocolVersion || env.Type != TypeClientHello {
		s.wsSendFatal(conn, env, hub.NewError(hub.CodeAuthInvalid, "first frame must be client.hello"))
		return
	}
	session, herr := s.authenticateHello(conn, r, env)
	if herr != nil {
		s.wsSendFatal(conn, env, herr)
		return
	}
	defer s.store.DeleteSession(session.ID)
	go s.sessionWriter(session, conn)
	s.sessionReadLoop(session, conn)
}

func (s *Server) wsSendFatal(conn *WSConn, env Envelope, herr *hub.HubError) {
	status := hubErrorStatus(herr)
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		code := ""
		if herr != nil {
			code = herr.Code
		}
		if code == "" {
			if status == http.StatusUnauthorized {
				code = hub.CodeAuthInvalid
			} else {
				code = hub.CodeForbidden
			}
		}
		s.recordWSAuthDenial(hub.Identity{}, env.Type, code, env.TraceID)
	}
	out := EnvelopeError(env, herr, "", env.TraceID)
	if raw, err := MarshalEnvelope(out); err == nil {
		_ = conn.WriteText(raw)
	}
	_ = conn.WriteClose(4401, herr.Code)
}

func (s *Server) authenticateHello(conn *WSConn, r *http.Request, env Envelope) (*Session, *hub.HubError) {
	var payload HelloPayload
	if err := DecodePayload(env, &payload); err != nil {
		return nil, hub.NewError(hub.CodeUnsupportedType, err.Error())
	}
	if strings.TrimSpace(payload.ClientID) == "" {
		return nil, hub.NewError(hub.CodeUnsupportedType, "client_id is required")
	}
	if !validClientType(payload.ClientType) {
		return nil, hub.Errorf(hub.CodeUnsupportedType, "unknown client_type %q", payload.ClientType)
	}
	token := strings.TrimSpace(payload.IdPToken)
	if token == "" {
		authz := r.Header.Get("Authorization")
		if strings.HasPrefix(strings.ToLower(authz), "bearer ") {
			token = strings.TrimSpace(authz[len("Bearer "):])
		}
	}
	ident, herr := s.backend.AuthenticateToken(token)
	if herr != nil {
		if herr.Code == "" || herr.Code == hub.CodeAuthInvalid {
			herr.Code = hub.CodeAuthInvalid
		}
		return nil, herr
	}
	ident.ClientID = payload.ClientID
	caps, degs, limit := Negotiate(payload.Capabilities, s.maxMsg)
	sessID := "sess-" + uuid.NewString()
	sess := &Session{
		ID: sessID, Identity: ident, ClientID: payload.ClientID, ClientType: payload.ClientType,
		Locale: payload.Locale, Caps: caps, TraceID: env.TraceID,
		CreatedAtMs: s.nowMs(), LastSeenMs: s.nowMs(), ExpiresAtMs: s.nowMs() + s.store.TTLMs(),
		Subscriptions: map[string]Subscription{}, PushAvailable: caps.Push, Out: make(chan []byte, 256),
	}
	s.store.PutSession(sess)
	cbWelcome, herr := s.registerHelloCallback(ident, payload, env.TraceID)
	if herr != nil {
		s.store.DeleteSession(sess.ID)
		return nil, herr
	}
	serverCaps := Capabilities{
		Streaming: true, ApprovalUI: true, RichMedia: true, Push: true, Async: true, MaxMessageBytes: s.maxMsg,
	}
	welcome := WelcomePayload{
		SessionID: sessID, ServerTimeMs: s.nowMs(), Capabilities: caps, ServerCapabilities: serverCaps,
		Limits:       Limits{MaxMessageBytes: limit, MaxSubscriptions: s.maxSubs, MaxPullEvents: 200, HeartbeatIntervalMs: 0, RateLimitPerMinute: 0},
		Degradations: degs,
		Identity: IdentityView{
			Subject: ident.Subject, DeptID: ident.DeptID, Roles: ident.Roles, Scope: ident.Scope,
			MaxSensitivity: ident.MaxSensitivity, JTI: ident.JTI,
		},
		Callback: cbWelcome,
	}
	if cb, ok := s.backend.(hub.ConsoleBackend); ok {
		perms := cb.Permissions(ident)
		welcome.Permissions = &perms
	}
	reply, err := NewEnvelope(TypeServerWelcome, sessID, env.TraceID, env.ID, welcome)
	if err != nil {
		s.store.DeleteSession(sess.ID)
		return nil, hub.NewError(hub.CodeInternal, err.Error())
	}
	raw, err := MarshalEnvelope(reply)
	if err != nil {
		s.store.DeleteSession(sess.ID)
		return nil, hub.NewError(hub.CodeInternal, err.Error())
	}
	if err := conn.WriteText(raw); err != nil {
		s.store.DeleteSession(sess.ID)
		return nil, hub.NewError(hub.CodeStreamUnavailable, "write welcome: "+err.Error())
	}
	for _, d := range degs {
		_ = s.backend.RecordDegradation(s.ctx, ident, hub.DegradationRecord{
			Capability: d.Capability, From: d.From, To: d.To, Reason: d.Reason,
			ClientID: payload.ClientID, SessionID: sessID, TraceID: env.TraceID,
		})
	}
	return sess, nil
}

func (s *Server) sessionWriter(sess *Session, conn *WSConn) {
	for {
		select {
		case <-s.ctx.Done():
			return
		case msg, ok := <-sess.Out:
			if !ok {
				return
			}
			if err := conn.WriteText(msg); err != nil {
				s.handlePushFailure(sess, "write_failed")
				return
			}
		}
	}
}

func (s *Server) handlePushFailure(sess *Session, reason string) {
	was := sess.MarkPushUnavailable()
	if !was {
		return
	}
	_ = s.backend.RecordDegradation(s.ctx, sess.Identity, hub.DegradationRecord{
		Capability: "push_mode", From: "push", To: "pull", Reason: reason,
		ClientID: sess.ClientID, SessionID: sess.ID, TraceID: sess.TraceID,
	})
}

func (s *Server) deliverToSession(sess *Session, env Envelope, topic string) {
	if sess.PushAvailableState() {
		raw, err := MarshalEnvelope(env)
		if err == nil {
			select {
			case sess.Out <- raw:
				return
			default:
				s.handlePushFailure(sess, "queue_full")
			}
		}
	}
	sess.AppendPull(PullEvent{
		Type: env.Type, Topic: topic, TsMs: env.TsMs, SessionID: sess.ID,
		TraceID: env.TraceID, ReplyTo: env.ReplyTo, Payload: env.Payload,
	})
}

func (s *Server) sessionReadLoop(sess *Session, conn *WSConn) {
	for {
		raw, err := conn.ReadText()
		if err != nil {
			var tooLarge *ErrWSMessageTooLarge
			if errors.As(err, &tooLarge) {
				env := Envelope{V: ProtocolVersion, ID: "msg-" + uuid.NewString(), Type: TypeError, TsMs: s.nowMs(), SessionID: sess.ID}
				out := EnvelopeError(env, hub.NewError(hub.CodePayloadTooLarge, "message exceeds max_message_bytes"), sess.ID, sess.TraceID)
				if b, merr := MarshalEnvelope(out); merr == nil {
					_ = conn.WriteText(b)
				}
				_ = conn.WriteClose(1009, "message too large")
			}
			return
		}
		sess.Touch(s.nowMs(), s.store.TTLMs())
		var env Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			s.replyError(conn, sess, Envelope{ID: "msg-" + uuid.NewString()}, hub.NewError(hub.CodeUnsupportedType, "invalid JSON frame: "+err.Error()))
			_ = conn.WriteClose(1008, "invalid frame")
			return
		}
		if env.V != ProtocolVersion {
			s.replyError(conn, sess, env, hub.Errorf(hub.CodeUnsupportedType, "unsupported envelope version %q", env.V))
			_ = conn.WriteClose(1008, "unsupported version")
			return
		}
		if strings.TrimSpace(env.ID) == "" {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, "envelope id is required"))
			_ = conn.WriteClose(1008, "missing id")
			return
		}
		sess.TraceID = env.TraceID
		s.handleInbound(sess, conn, env)
	}
}

func (s *Server) replyEnvelope(conn *WSConn, sess *Session, req Envelope, typ string, payload any) {
	reply, err := NewEnvelope(typ, sess.ID, req.TraceID, req.ID, payload)
	if err != nil {
		s.replyError(conn, sess, req, hub.NewError(hub.CodeInternal, err.Error()))
		return
	}
	raw, err := MarshalEnvelope(reply)
	if err != nil {
		return
	}
	if err := conn.WriteText(raw); err != nil {
		s.handlePushFailure(sess, "write_failed")
	}
}

func (s *Server) replyError(conn *WSConn, sess *Session, req Envelope, herr *hub.HubError) {
	trace := req.TraceID
	sid := ""
	if sess != nil {
		trace = sess.TraceID
		sid = sess.ID
	}
	status := hubErrorStatus(herr)
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		ident := hub.Identity{}
		if sess != nil {
			ident = sess.Identity
		}
		code := ""
		if herr != nil {
			code = herr.Code
		}
		if code == "" {
			if status == http.StatusUnauthorized {
				code = hub.CodeAuthInvalid
			} else {
				code = hub.CodeForbidden
			}
		}
		s.recordWSAuthDenial(ident, req.Type, code, trace)
	}
	out := EnvelopeError(req, herr, sid, trace)
	raw, err := MarshalEnvelope(out)
	if err != nil {
		return
	}
	if conn != nil {
		if err := conn.WriteText(raw); err != nil && sess != nil {
			s.handlePushFailure(sess, "write_failed")
		}
	}
}

func (s *Server) handleInbound(sess *Session, conn *WSConn, env Envelope) {
	if !InboundTypes[env.Type] {
		s.replyError(conn, sess, env, hub.Errorf(hub.CodeUnsupportedType, "unknown message type %q", env.Type))
		return
	}
	switch env.Type {
	case TypeClientHello:
		s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, "session already established"))
	case TypeIntentSubmit:
		var req hub.IntentRequest
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		if herr := s.validateAttachments(req.Attachments); herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		if req.TraceID == "" {
			req.TraceID = env.TraceID
		}
		res, herr := s.backend.SubmitIntent(s.ctx, sess.Identity, req)
		if herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		s.replyEnvelope(conn, sess, env, TypeTaskAccepted, res)
	case TypeSensoryInput:
		var req hub.SensoryInputRequest
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		res, herr := s.backend.SensoryInput(s.ctx, sess.Identity, req)
		if herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		s.replyEnvelope(conn, sess, env, TypeSensoryAccepted, res)
	case TypeApprovalDecision:
		var req hub.ApprovalDecisionRequest
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		req.TraceID = env.TraceID
		res, herr := s.backend.DecideApproval(s.ctx, sess.Identity, req)
		if herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		s.replyEnvelope(conn, sess, env, TypeApprovalDecided, res)
	case TypeTaskCancel:
		var req struct {
			TaskID string `json:"task_id"`
			Reason string `json:"reason"`
		}
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		res, herr := s.backend.CancelTask(s.ctx, sess.Identity, req.TaskID, req.Reason)
		if herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		s.replyEnvelope(conn, sess, env, TypeTaskCancelAck, res)
	case TypeTakeoverRequest, TypeTakeoverRelease:
		var req struct {
			Scope  string `json:"scope"`
			Target string `json:"target"`
			Reason string `json:"reason"`
		}
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		var res hub.TakeoverResult
		var herr *hub.HubError
		if env.Type == TypeTakeoverRelease {
			res, herr = s.backend.ReleaseTakeover(s.ctx, sess.Identity, req.Scope, req.Target)
		} else {
			res, herr = s.backend.RequestTakeover(s.ctx, sess.Identity, req.Scope, req.Target, req.Reason)
		}
		if herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		s.replyEnvelope(conn, sess, env, TypeTakeoverAccepted, res)
	case TypeEstopEngage, TypeEstopRelease:
		var req struct {
			Scope  string `json:"scope"`
			Target string `json:"target"`
			Reason string `json:"reason"`
		}
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		var res hub.EstopResult
		var herr *hub.HubError
		if env.Type == TypeEstopRelease {
			res, herr = s.backend.ReleaseEstop(s.ctx, sess.Identity, req.Scope, req.Target)
		} else {
			res, herr = s.backend.EngageEstop(s.ctx, sess.Identity, req.Scope, req.Target, req.Reason)
		}
		if herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		s.replyEnvelope(conn, sess, env, TypeEstopAccepted, res)
	case TypeSubscriptionSet:
		var req struct {
			Topics  []string       `json:"topics"`
			Filters map[string]any `json:"filters"`
		}
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		topics := SplitTopics(req.Topics)
		if len(topics) == 0 {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, "topics must contain at least one subscription topic"))
			return
		}
		for _, t := range topics {
			if !ValidTopic(t) {
				s.replyError(conn, sess, env, hub.Errorf(hub.CodeUnsupportedType, "unknown subscription topic %q", t))
				return
			}
		}
		sigRaw, _ := json.Marshal(map[string]any{"topics": topics, "filters": req.Filters})
		sig := string(sigRaw)
		existing := sess.ListSubscriptions()
		subID := ""
		for _, sub := range existing {
			raw, _ := json.Marshal(map[string]any{"topics": sub.Topics, "filters": sub.Filters})
			if string(raw) == sig {
				subID = sub.ID
				break
			}
		}
		if subID == "" {
			if len(existing) >= s.maxSubs {
				s.replyError(conn, sess, env, hub.NewError(hub.CodeSubscriptionLimit, fmt.Sprintf("subscription limit %d reached", s.maxSubs)))
				return
			}
			subID = "sub-" + uuid.NewString()[:12]
			sub := Subscription{ID: subID, Topics: topics, Filters: req.Filters, CreatedAtMs: s.nowMs()}
			_, _ = sess.SetSubscription(sub)
		}
		s.replyEnvelope(conn, sess, env, TypeSubscriptionUpd, map[string]any{
			"subscription_id": subID, "topics": topics, "filters": req.Filters,
		})
	case TypeSubscriptionPull:
		s.handleSubscriptionPull(sess, conn, env)
	}
}

func (s *Server) handleSubscriptionPull(sess *Session, conn *WSConn, env Envelope) {
	var req struct {
		SinceSeq   int64  `json:"since_seq"`
		AfterSeq   int64  `json:"after_seq"`
		CallbackID string `json:"callback_id"`
	}
	if err := DecodePayload(env, &req); err != nil {
		s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
		return
	}
	since := req.SinceSeq
	if since == 0 && req.AfterSeq != 0 {
		since = req.AfterSeq
	}
	if req.CallbackID != "" {
		cb := s.callbackBackend()
		if cb == nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeNotFound, "callback not found"))
			return
		}
		page, herr := cb.CallbackPull(sess.Identity, req.CallbackID, since, 200)
		if herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		s.replyEnvelope(conn, sess, env, TypeSubscriptionRes, page)
		return
	}
	events, latest := sess.ReadPull(since, 200)
	s.replyEnvelope(conn, sess, env, TypeSubscriptionRes, map[string]any{
		"events": events, "next_seq": latest, "latest_seq": latest,
	})
}

func (s *Server) sessionSubscribed(sess *Session, topic string, ev hub.Event) bool {
	for _, sub := range sess.ListSubscriptions() {
		found := false
		for _, t := range sub.Topics {
			if t == topic {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		if !filterMatches(sub.Filters, ev) {
			continue
		}
		return true
	}
	return false
}

func filterMatches(filters map[string]any, ev hub.Event) bool {
	if len(filters) == 0 {
		return true
	}
	for k, v := range filters {
		switch k {
		case "dept_id":
			if fmt.Sprint(v) != ev.DeptID {
				return false
			}
		case "task_id":
			if fmt.Sprint(v) != ev.TaskID {
				return false
			}
		case "requester":
			if fmt.Sprint(v) != ev.Requester {
				return false
			}
		}
	}
	return true
}

func hasPrivilege(roles []string) bool {
	for _, r := range roles {
		switch r {
		case "*", "platform_ops", "oncall", "security_oncall", "domain_owner":
			return true
		}
	}
	return false
}

func canSeeTopicEvent(ident hub.Identity, ev hub.Event) bool {
	switch ev.Topic {
	case "tasks", "approvals":
		if ident.Subject == ev.Requester {
			return true
		}
		if ev.DeptID != "" && ev.DeptID == ident.DeptID {
			return true
		}
		if hasPrivilege(ident.Roles) {
			return true
		}
		if ev.Topic == "approvals" {
			return false
		}
		return false
	case "audit":
		if ident.Subject == ev.Requester {
			return true
		}
		return hasPrivilege(ident.Roles)
	case "funnel", "situation":
		return true
	case "notices":
		if ident.Subject == ev.Requester {
			return true
		}
		return true
	}
	return false
}
