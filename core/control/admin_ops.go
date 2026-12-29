package control

import (
	"context"
	"net/http"
	"strings"
	"time"

	"agentos/core/pipeline"
	"agentos/shared/identity"
)

func (s *Server) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	var req struct {
		TouchpointID string `json:"touchpoint_id"`
	}
	if err := decodeBody(r, &req); err != nil || req.TouchpointID == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "touchpoint_id is required")
		return
	}
	ok := s.d.GW.DisconnectTouchpoint(req.TouchpointID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok})
}

func (s *Server) handleReplay(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Replay) {
		return
	}
	var req struct {
		TouchpointID string `json:"touchpoint_id"`
		Source       string `json:"source"`
		FromCursor   int64  `json:"from_cursor"`
		ToCursor     int64  `json:"to_cursor"`
		Actor        string `json:"actor"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.TouchpointID == "" || req.Source == "" || req.FromCursor <= 0 || req.ToCursor < req.FromCursor {
		writeErr(w, http.StatusBadRequest, "bad_request", "touchpoint_id, source, from_cursor (>0) and to_cursor (>=from_cursor) are required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	receipt, err := s.d.GW.Replay(ctx, req.TouchpointID, req.Source, req.FromCursor, req.ToCursor, principalFrom(r).Subject)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "replay_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"receipt_id": receipt.ReceiptId, "outcome": receipt.Outcome, "decision": receipt.Decision,
		"kind": receipt.Kind, "result_json": receipt.ResultJson, "reason": receipt.Reason,
	})
}

func (s *Server) handlePause(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	name := r.PathValue("name")
	if !s.knownConsumer(name) {
		writeErr(w, http.StatusNotFound, "not_found", "unknown consumer: "+name)
		return
	}
	s.d.Disp.Pause(name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "consumer": name, "paused": true, "backlog": s.d.Disp.Backlog()})
}

func (s *Server) handleResume(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	name := r.PathValue("name")
	if !s.knownConsumer(name) {
		writeErr(w, http.StatusNotFound, "not_found", "unknown consumer: "+name)
		return
	}
	s.d.Disp.Resume(name)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "consumer": name, "paused": false, "backlog": s.d.Disp.Backlog()})
}

func (s *Server) knownConsumer(name string) bool {
	switch name {
	case pipeline.ConsumerFunnel, pipeline.ConsumerSituation, pipeline.ConsumerAudit, pipeline.ConsumerReplay:
		return true
	}
	return false
}

func (s *Server) handleDrain(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	var req struct {
		TouchpointID string `json:"touchpoint_id"`
	}
	if err := decodeBody(r, &req); err != nil || req.TouchpointID == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "touchpoint_id is required")
		return
	}
	state, ok := s.d.GW.DrainTouchpoint(req.TouchpointID)
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "touchpoint not connected")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "touchpoint_id": req.TouchpointID, "state": state})
}

func (s *Server) handleRetire(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	var req struct {
		TouchpointID string `json:"touchpoint_id"`
	}
	if err := decodeBody(r, &req); err != nil || req.TouchpointID == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "touchpoint_id is required")
		return
	}
	if !s.d.GW.RetireTouchpoint(req.TouchpointID) {
		writeErr(w, http.StatusNotFound, "not_found", "touchpoint not connected")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "touchpoint_id": req.TouchpointID, "state": "retired"})
}

func (s *Server) handleUnquarantine(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	tpID := r.PathValue("id")
	var req struct {
		Reason string `json:"reason"`
	}
	_ = decodeBody(r, &req)
	actor := principalFrom(r).Subject
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "operator release after credential recovery"
	}
	released, err := s.d.GW.UnquarantineTouchpoint(tpID, actor, reason)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "touchpoint_id": tpID, "released": released})
}

func (s *Server) handleListQuarantine(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"quarantined": s.d.GW.QuarantinedTouchpoints()})
}

func (s *Server) handleRevokeCert(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	var req struct {
		Serial       string `json:"serial"`
		TouchpointID string `json:"touchpoint_id"`
		Reason       string `json:"reason"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Serial == "" && req.TouchpointID == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "serial or touchpoint_id is required")
		return
	}
	actor := principalFrom(r).Subject
	serial := req.Serial
	if serial == "" {
		var err error
		serial, err = s.d.GW.RevokeTouchpointCertificate(req.TouchpointID, actor, req.Reason)
		if err != nil {
			if strings.Contains(err.Error(), "not connected") || strings.Contains(err.Error(), "not found") {
				writeErr(w, http.StatusNotFound, "not_found", err.Error())
				return
			}
			writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	} else if err := s.d.GW.RevokeCertificate(serial, actor, req.Reason); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if tpID := strings.TrimSpace(req.TouchpointID); tpID != "" {
		qReason := strings.TrimSpace(req.Reason)
		if qReason == "" {
			qReason = "certificate_revoked"
		}
		if err := s.d.GW.QuarantineTouchpoint(tpID, serial, qReason, actor); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "serial": identity.NormalizeSerial(serial), "revoked_certs": s.d.GW.RevokedCertCount()})
}

func (s *Server) handleQuarantine(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	tpID := r.PathValue("id")
	var req struct {
		Serial string `json:"serial"`
		Reason string `json:"reason"`
	}
	_ = decodeBody(r, &req)
	actor := principalFrom(r).Subject
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "operator_quarantine"
	}
	if err := s.d.GW.QuarantineTouchpoint(tpID, req.Serial, reason, actor); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "touchpoint_id": tpID, "quarantined": true})
}
