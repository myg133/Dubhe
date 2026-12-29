package northbound

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"agentos/core/hub"
)

func (s *Server) handleIntentREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var req hub.IntentRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	if herr := s.validateAttachments(req.Attachments); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	req.TraceID = traceIDFromRequest(r)
	res, herr := s.backend.SubmitIntent(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleListTasksREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	q := r.URL.Query()
	filter := hub.TaskFilter{Status: q.Get("status")}
	if v := strings.TrimSpace(q.Get("limit")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid limit"))
			return
		}
		filter.Limit = n
	}
	if v := strings.TrimSpace(q.Get("offset")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid offset"))
			return
		}
		filter.Offset = n
	}
	list, herr := s.backend.ListTasks(r.Context(), ident, filter)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"tasks": list})
}

func (s *Server) handleGetTaskREST(w http.ResponseWriter, r *http.Request, id string) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	t, herr := s.backend.QueryTask(r.Context(), ident, id)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, t)
}

func (s *Server) handleCancelREST(w http.ResponseWriter, r *http.Request, id string) {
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
	res, herr := s.backend.CancelTask(r.Context(), ident, id, req.Reason)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleTaskInputREST(w http.ResponseWriter, r *http.Request, id string) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var req hub.SensoryInputRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	req.Ref = id
	res, herr := s.backend.SensoryInput(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleTaskReadonlyCheckREST(w http.ResponseWriter, r *http.Request, id string) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var req struct {
		ToolName string `json:"tool_name"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	rb, ok := s.backend.(interface {
		ReadonlyCheck(ctx context.Context, ident hub.Identity, taskID, toolName string) (map[string]any, *hub.HubError)
	})
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "readonly check unavailable"))
		return
	}
	res, herr := rb.ReadonlyCheck(r.Context(), ident, id, req.ToolName)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}
