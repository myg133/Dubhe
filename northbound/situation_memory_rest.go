package northbound

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"agentos/core/hub"
	"agentos/core/situation"
)

func (s *Server) handleSituationREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	filter := hub.SituationFilter{
		SystemID: r.URL.Query().Get("system_id"), EntityID: r.URL.Query().Get("entity_id"),
		EntityType: r.URL.Query().Get("entity_type"), AnomalyID: r.URL.Query().Get("anomaly_id"),
		AnomalyStatus: r.URL.Query().Get("anomaly_status"), EdgeFrom: r.URL.Query().Get("edge_from"),
		EdgeTo: r.URL.Query().Get("edge_to"), EdgeType: r.URL.Query().Get("edge_type"),
	}
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("dependency"))) {
	case "1", "true", "yes":
		filter.DependencyOnly = true
	}
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("capabilities"))) {
	case "1", "true", "yes":
		filter.IncludeCapabilities = true
	}
	if hasFilter := filter != (hub.SituationFilter{}); hasFilter {
		if sb, ok := s.backend.(hub.SituationBackend); ok {
			res, herr := sb.QuerySituationFiltered(r.Context(), ident, filter)
			if herr != nil {
				s.writeHubError(w, herr)
				return
			}
			s.serveJSON(w, http.StatusOK, res)
			return
		}
	}
	res, herr := s.backend.QuerySituation(r.Context(), ident)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleSituationCorrectREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	cb, ok := s.backend.(interface {
		CorrectSituation(ctx context.Context, ident hub.Identity, in situation.CorrectionInput) (map[string]any, *hub.HubError)
	})
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "situation correction unavailable"))
		return
	}
	var req struct {
		Kind       string         `json:"kind"`
		Key        string         `json:"key"`
		SystemID   string         `json:"system_id"`
		EntityType string         `json:"entity_type"`
		EntityID   string         `json:"entity_id"`
		AnomalyID  string         `json:"anomaly_id"`
		FromRef    string         `json:"from_ref"`
		ToRef      string         `json:"to_ref"`
		EdgeType   string         `json:"edge_type"`
		Changes    map[string]any `json:"changes"`
		Reason     string         `json:"reason"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := cb.CorrectSituation(r.Context(), ident, situation.CorrectionInput{
		Kind: req.Kind, Key: req.Key, SystemID: req.SystemID, EntityType: req.EntityType,
		EntityID: req.EntityID, AnomalyID: req.AnomalyID, FromRef: req.FromRef, ToRef: req.ToRef,
		EdgeType: req.EdgeType, Changes: req.Changes, Reason: req.Reason,
	})
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) memoryBackend(w http.ResponseWriter) (hub.MemoryBackend, bool) {
	mb, ok := s.backend.(hub.MemoryBackend)
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "memory backend unavailable"))
		return nil, false
	}
	return mb, true
}

func (s *Server) handleMemoriesREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	mb, ok := s.memoryBackend(w)
	if !ok {
		return
	}
	q := hub.MemoryQuery{
		Kind: r.URL.Query().Get("kind"), Category: r.URL.Query().Get("category"),
		Scope: r.URL.Query().Get("scope"), Keyword: r.URL.Query().Get("keyword"),
		SystemID: r.URL.Query().Get("system_id"), EntityID: r.URL.Query().Get("entity_id"),
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &q.Limit); err != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid limit"))
			return
		}
	}
	for key, target := range map[string]*bool{
		"include_superseded": &q.IncludeSuperseded,
		"include_expired":    &q.IncludeExpired,
	} {
		switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get(key))) {
		case "1", "true", "yes":
			*target = true
		}
	}
	res, herr := mb.QueryMemories(r.Context(), ident, q)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleMemorySemanticREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	mb, ok := s.memoryBackend(w)
	if !ok {
		return
	}
	var req hub.SemanticMemoryRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := mb.AddSemanticMemory(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleMemoryProceduralREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	mb, ok := s.memoryBackend(w)
	if !ok {
		return
	}
	var req hub.ProceduralMemoryRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := mb.AddProceduralMemory(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleMemoryReviewREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	mb, ok := s.memoryBackend(w)
	if !ok {
		return
	}
	var req hub.MemoryReviewRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := mb.ReviewMemory(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleMemoryCorrectREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	mb, ok := s.memoryBackend(w)
	if !ok {
		return
	}
	var req hub.MemoryCorrectRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := mb.CorrectMemory(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleMemoryFlowREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	mb, ok := s.memoryBackend(w)
	if !ok {
		return
	}
	var req hub.FlowPackageRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := mb.RegisterFlowPackage(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}
