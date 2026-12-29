package northbound

import (
	"net/http"
	"strconv"
	"strings"

	"agentos/core/hub"
)

func (s *Server) handleEstopREST(w http.ResponseWriter, r *http.Request, release bool) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var req struct {
		Scope  string `json:"scope"`
		Target string `json:"target"`
		Reason string `json:"reason"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var res hub.EstopResult
	if release {
		res, herr = s.backend.ReleaseEstop(r.Context(), ident, req.Scope, req.Target)
	} else {
		res, herr = s.backend.EngageEstop(r.Context(), ident, req.Scope, req.Target, req.Reason)
	}
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetEstopREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := s.backend.GetEstop(r.Context(), ident)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"estop": res})
}

func (s *Server) handleTakeoverREST(w http.ResponseWriter, r *http.Request, release bool) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var req struct {
		Scope  string `json:"scope"`
		Target string `json:"target"`
		Reason string `json:"reason"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var res hub.TakeoverResult
	if release {
		res, herr = s.backend.ReleaseTakeover(r.Context(), ident, req.Scope, req.Target)
	} else {
		res, herr = s.backend.RequestTakeover(r.Context(), ident, req.Scope, req.Target, req.Reason)
	}
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleListTakeoverREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	list, herr := s.backend.ListTakeovers(r.Context(), ident)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"takeovers": list})
}

func (s *Server) handleTopologyREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	type topologySession struct {
		Ref         string   `json:"ref"`
		Subject     string   `json:"subject"`
		DeptID      string   `json:"dept_id"`
		ClientID    string   `json:"client_id"`
		ClientType  string   `json:"client_type"`
		Roles       []string `json:"roles"`
		CreatedAtMs int64    `json:"created_at_ms"`
		LastSeenMs  int64    `json:"last_seen_ms"`
		Topics      int      `json:"topics"`
	}
	priv := hasPrivilege(ident.Roles)
	nowMs := s.nowMs()
	sessions := make([]topologySession, 0, 8)
	total := 0
	for _, sess := range s.store.ListSessions() {
		if sess == nil {
			continue
		}
		if !priv && sess.Identity.Subject != ident.Subject {
			continue
		}
		if sess.ExpiresAtMs > 0 && sess.ExpiresAtMs < nowMs {
			continue
		}
		total++
		ref := sess.ID
		if len(ref) > 10 {
			ref = ref[:10]
		}
		roles := append([]string{}, sess.Identity.Roles...)
		topics := 0
		for _, sub := range sess.ListSubscriptions() {
			topics += len(sub.Topics)
		}
		sessions = append(sessions, topologySession{
			Ref: ref, Subject: sess.Identity.Subject, DeptID: sess.Identity.DeptID,
			ClientID: sess.ClientID, ClientType: sess.ClientType, Roles: roles,
			CreatedAtMs: sess.CreatedAtMs, LastSeenMs: sess.LastSeenMs, Topics: topics,
		})
	}
	for i := 1; i < len(sessions); i++ {
		for j := i; j > 0 && sessions[j].LastSeenMs > sessions[j-1].LastSeenMs; j-- {
			sessions[j], sessions[j-1] = sessions[j-1], sessions[j]
		}
	}
	if len(sessions) > 8 {
		sessions = sessions[:8]
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"sessions": sessions, "total": total})
}

func (s *Server) findSessionForIdentity(ident hub.Identity, sessionID string) (*Session, bool) {
	if sessionID != "" {
		sess, ok := s.store.GetSession(sessionID)
		if ok && sess.Identity.Subject == ident.Subject {
			return sess, true
		}
	}
	var latest *Session
	for _, sess := range s.store.ListSessions() {
		if sess.Identity.Subject != ident.Subject {
			continue
		}
		if latest == nil || sess.CreatedAtMs > latest.CreatedAtMs {
			latest = sess
		}
	}
	return latest, latest != nil
}

func (s *Server) handleNotificationsREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	if callbackID := strings.TrimSpace(r.URL.Query().Get("callback_id")); callbackID != "" {
		s.handleCallbackNotificationsREST(w, r, ident, callbackID)
		return
	}
	sess, ok := s.findSessionForIdentity(ident, r.URL.Query().Get("session_id"))
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "session not found"))
		return
	}
	since := int64(0)
	if v := strings.TrimSpace(r.URL.Query().Get("since_seq")); v != "" {
		n, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid since_seq"))
			return
		}
		since = n
	} else if v := strings.TrimSpace(r.URL.Query().Get("after_seq")); v != "" {
		n, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid after_seq"))
			return
		}
		since = n
	} else if v := strings.TrimSpace(r.Header.Get("Last-Event-ID")); v != "" {
		n, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid Last-Event-ID"))
			return
		}
		since = n
	}
	events, latest := sess.ReadPull(since, 200)
	s.serveJSON(w, http.StatusOK, map[string]any{"events": events, "next_seq": latest, "latest_seq": latest})
}
