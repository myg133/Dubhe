package northbound

import (
	"net/http"
	"strconv"
	"strings"

	"agentos/core/hub"
)

func (s *Server) handleCallbacksREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	cb := s.callbackBackend()
	if cb == nil {
		s.serveJSON(w, http.StatusOK, map[string]any{"callbacks": []hub.CallbackSubInfo{}})
		return
	}
	list := cb.CallbackList(ident)
	if list == nil {
		list = []hub.CallbackSubInfo{}
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"callbacks": list})
}

func (s *Server) handleDeleteCallbackREST(w http.ResponseWriter, r *http.Request, callbackID string) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	cb := s.callbackBackend()
	if cb == nil {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "callback not found"))
		return
	}
	if herr := cb.CallbackRevoke(ident, callbackID, traceIDFromRequest(r)); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

func parseSinceSeqQuery(r *http.Request) (int64, *hub.HubError) {
	q := r.URL.Query()
	if v := strings.TrimSpace(q.Get("since_seq")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return 0, hub.NewError(hub.CodeUnsupportedType, "invalid since_seq")
		}
		return n, nil
	}
	if v := strings.TrimSpace(q.Get("after_seq")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return 0, hub.NewError(hub.CodeUnsupportedType, "invalid after_seq")
		}
		return n, nil
	}
	if v := strings.TrimSpace(r.Header.Get("Last-Event-ID")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return 0, hub.NewError(hub.CodeUnsupportedType, "invalid Last-Event-ID")
		}
		return n, nil
	}
	return 0, nil
}

func parseCallbackPullLimit(r *http.Request) (int, *hub.HubError) {
	v := strings.TrimSpace(r.URL.Query().Get("limit"))
	if v == "" {
		return 200, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 200 {
		return 0, hub.NewError(hub.CodeUnsupportedType, "invalid limit")
	}
	return n, nil
}

func (s *Server) handleCallbackNotificationsREST(w http.ResponseWriter, r *http.Request, ident hub.Identity, callbackID string) {
	cb := s.callbackBackend()
	if cb == nil {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "callback not found"))
		return
	}
	since, herr := parseSinceSeqQuery(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	limit, herr := parseCallbackPullLimit(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	page, herr := cb.CallbackPull(ident, callbackID, since, limit)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, page)
}
