package northbound

import (
	"context"
	"encoding/json"
	"net/http"

	"agentos/core/hub"
)

func (s *Server) handleListApprovalsREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	list, herr := s.backend.ListApprovals(r.Context(), ident, r.URL.Query().Get("status"))
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"approvals": list})
}

func (s *Server) handleGetApprovalREST(w http.ResponseWriter, r *http.Request, id string) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	v, herr := s.backend.GetApproval(r.Context(), ident, id)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, s.enrichApproval(v))
}

func (s *Server) enrichApproval(v hub.ApprovalView) map[string]any {
	raw, _ := json.Marshal(v)
	m := map[string]any{}
	_ = json.Unmarshal(raw, &m)
	if ticket, err := s.backend.SignTicket(v.ApprovalID, v.ArgsDigest, v.ExpiresAtMs); err == nil {
		m["ticket"] = ticket
		m["out_of_band_url"] = s.oobURL(v.ApprovalID, ticket)
	}
	return m
}

func (s *Server) handleApprovalBatchREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var req hub.ApprovalBatchRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	req.TraceID = traceIDFromRequest(r)
	bb, ok := s.backend.(hub.ApprovalBatchBackend)
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "approvals batch unavailable"))
		return
	}
	res, herr := bb.DecideApprovalBatch(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	corr := w.Header().Get("X-Correlation-Id")
	for i := range res.Results {
		if res.Results[i].Error != nil && res.Results[i].Error.CorrelationID == "" {
			res.Results[i].Error.CorrelationID = corr
		}
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleApprovalDecisionREST(w http.ResponseWriter, r *http.Request, id string) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var req hub.ApprovalDecisionRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	req.ApprovalID = id
	req.TraceID = traceIDFromRequest(r)
	res, herr := s.backend.DecideApproval(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleApprovalBreakGlassREST(w http.ResponseWriter, r *http.Request, id string) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	bb, ok := s.backend.(interface {
		BreakGlassApproval(ctx context.Context, ident hub.Identity, approvalID, reason string) (map[string]any, *hub.HubError)
	})
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "approval break-glass unavailable"))
		return
	}
	res, herr := bb.BreakGlassApproval(r.Context(), ident, id, req.Reason)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}
