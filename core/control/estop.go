package control

import (
	"fmt"
	"net/http"

	"agentos/core/config"
	"agentos/core/governance"
)

func (s *Server) estopRoles(scope string) []string {
	rp := s.rolePolicy()
	if scope == "global" {
		return rp.EstopGlobal
	}
	return rp.EstopLocal
}

func (s *Server) handleEngageEstop(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scope  string `json:"scope"`
		Target string `json:"target"`
		Actor  string `json:"actor"`
		Reason string `json:"reason"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Scope != "global" && req.Scope != "touchpoint" && req.Scope != "task" {
		writeErr(w, http.StatusBadRequest, "estop_error", fmt.Sprintf("invalid estop scope %q", req.Scope))
		return
	}
	if !s.requireRoles(w, r, s.estopRoles(req.Scope)) {
		return
	}
	if err := config.ValidateCredential(req.Reason); err != nil {
		writeErr(w, http.StatusBadRequest, "estop_error", "estop reason rejected by content policy: "+err.Error())
		return
	}
	actor := principalFrom(r).Subject
	if err := s.d.Gov.EngageEstop(req.Scope, req.Target, actor, req.Reason); err != nil {
		writeErr(w, http.StatusBadRequest, "estop_error", err.Error())
		return
	}
	signaled := 0
	if s.d.Orch != nil {
		signaled = s.d.Orch.NotifyEstop(r.Context(), req.Scope, req.Target, req.Reason)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "signaled_tasks": signaled, "actor": actor})
}

func (s *Server) handleReleaseEstop(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scope  string `json:"scope"`
		Target string `json:"target"`
		Actor  string `json:"actor"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Scope != "global" && req.Scope != "touchpoint" && req.Scope != "task" {
		writeErr(w, http.StatusBadRequest, "estop_error", fmt.Sprintf("invalid estop scope %q", req.Scope))
		return
	}
	if !s.requireRoles(w, r, s.estopRoles(req.Scope)) {
		return
	}
	actor := principalFrom(r).Subject
	if err := s.d.Gov.ReleaseEstop(req.Scope, req.Target, actor); err != nil {
		writeErr(w, http.StatusBadRequest, "estop_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "actor": actor})
}

func (s *Server) handleGetEstop(w http.ResponseWriter, r *http.Request) {
	recs, err := s.d.Gov.EstopState()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if recs == nil {
		recs = []governance.EstopRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"estop": recs})
}
