package northbound

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"agentos/core/hub"
)

func (s *Server) handleRegistryREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := s.backend.QueryRegistry(r.Context(), ident)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleCapabilitiesREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	cb, ok := s.backend.(hub.CapabilityBackend)
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "capabilities backend unavailable"))
		return
	}
	filter := hub.CapabilityFilter{Query: r.URL.Query().Get("q"), Type: r.URL.Query().Get("type")}
	res, herr := cb.QueryCapabilities(r.Context(), ident, filter)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleAuditREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil && n > 0 {
			limit = n
		}
	}
	res, herr := s.backend.QueryAudit(r.Context(), ident, limit, strings.TrimSpace(r.URL.Query().Get("correlation_id")))
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) consoleBackend(w http.ResponseWriter) (hub.ConsoleBackend, bool) {
	cb, ok := s.backend.(hub.ConsoleBackend)
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "console backend unavailable"))
		return nil, false
	}
	return cb, true
}

func (s *Server) handleEventsREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	cb, ok := s.consoleBackend(w)
	if !ok {
		return
	}
	afterSeq := int64(0)
	cursorSet := false
	if v := strings.TrimSpace(r.URL.Query().Get("after_seq")); v != "" {
		n, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid after_seq"))
			return
		}
		afterSeq = n
		cursorSet = true
	}
	if !cursorSet {
		if v := strings.TrimSpace(r.Header.Get("Last-Event-ID")); v != "" {
			n, perr := strconv.ParseInt(v, 10, 64)
			if perr != nil {
				s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid Last-Event-ID"))
				return
			}
			afterSeq = n
		}
	}
	limit := 0
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		n, perr := strconv.Atoi(v)
		if perr != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid limit"))
			return
		}
		limit = n
	}
	res, herr := cb.QueryEvents(r.Context(), ident, afterSeq, limit)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handlePipelineREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	cb, ok := s.consoleBackend(w)
	if !ok {
		return
	}
	res, herr := cb.QueryPipeline(r.Context(), ident)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleReceiptsREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	cb, ok := s.consoleBackend(w)
	if !ok {
		return
	}
	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &limit); err != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid limit"))
			return
		}
	}
	res, herr := cb.QueryReceipts(r.Context(), ident, r.URL.Query().Get("task_id"), limit)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleUnknownREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := s.backend.QueryUnknown(r.Context(), ident)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"unknown_queue": res})
}

func (s *Server) handleResolveUnknownREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var req hub.ResolveUnknownRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := s.backend.ResolveUnknown(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}
