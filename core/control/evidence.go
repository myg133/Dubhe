package control

import (
	"encoding/json"
	"net/http"
	"strings"

	"agentos/core/audit"
)

func (s *Server) evidenceReadRoles() []string {
	roles := s.rolePolicy()
	out := []string{}
	out = append(out, roles.Auditor...)
	out = append(out, roles.Ops...)
	if len(out) == 0 {
		out = []string{"auditor", "platform_ops", "oncall", "security_oncall", "domain_owner"}
	}
	return out
}

func (s *Server) handleGetEvidence(w http.ResponseWriter, r *http.Request) {
	if s.d.Evidence == nil {
		writeErr(w, http.StatusServiceUnavailable, "evidence_unavailable", "evidence service not configured")
		return
	}
	if !s.requireRoles(w, r, s.evidenceReadRoles()) {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	rec, ok, err := s.d.Evidence.Get(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "evidence not found")
		return
	}
	var bundle map[string]any
	if err := json.Unmarshal([]byte(rec.BundleJSON), &bundle); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "stored evidence bundle unreadable")
		return
	}
	s.appendControlAudit(r, audit.Record{
		EventType: audit.TypeEvidence, TaskID: rec.TaskID, TouchpointID: rec.TouchpointID,
		Decision: "evidence_accessed", EvidenceID: rec.EvidenceID,
		Detail: "evidence_id=" + rec.EvidenceID,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"evidence_id": rec.EvidenceID, "task_id": rec.TaskID, "touchpoint_id": rec.TouchpointID,
		"created_at_ms": rec.CreatedAtMs, "expires_at_ms": rec.ExpiresAtMs, "bundle": bundle,
	})
}
