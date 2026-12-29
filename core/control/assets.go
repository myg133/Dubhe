package control

import (
	"errors"
	"net/http"

	"agentos/core/assets"
	"agentos/core/audit"
	"agentos/core/eval"
)

func writeAssetErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, assets.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, assets.ErrConflict):
		writeErr(w, http.StatusConflict, "asset_conflict", err.Error())
	case errors.Is(err, assets.ErrInvalid):
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
	}
}

func assetRef(rec *assets.Record) []string {
	if rec == nil {
		return nil
	}
	return []string{rec.AssetID + "@" + rec.Version}
}

func (s *Server) handleAssetList(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	if s.assets == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "asset registry unavailable")
		return
	}
	recs, err := s.assets.List()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if recs == nil {
		recs = []assets.Record{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "assets": recs})
}

func (s *Server) handleAssetGet(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	if s.assets == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "asset registry unavailable")
		return
	}
	assetID, version := r.PathValue("asset_id"), r.PathValue("version")
	rec, found, err := s.assets.Get(assetID, version)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "not_found", "asset not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "asset": rec})
}

func (s *Server) handleAssetRegister(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	if s.assets == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "asset registry unavailable")
		return
	}
	var req struct {
		AssetID      string   `json:"asset_id"`
		Type         string   `json:"type"`
		Version      string   `json:"version"`
		Digest       string   `json:"digest"`
		Status       string   `json:"status"`
		Visibility   string   `json:"visibility"`
		OwnerDept    string   `json:"owner_dept"`
		ContentURI   string   `json:"content_uri"`
		Signature    string   `json:"signature"`
		AllowedDepts []string `json:"allowed_depts"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	rec, err := s.assets.Register(assets.Record{
		AssetID: req.AssetID, Type: req.Type, Version: req.Version, Digest: req.Digest,
		Status: req.Status, Visibility: req.Visibility, OwnerDept: req.OwnerDept,
		ContentRef: req.ContentURI, Signature: req.Signature, AllowedDepts: req.AllowedDepts,
	})
	if err != nil {
		writeAssetErr(w, err)
		return
	}
	actor := principalFrom(r).Subject
	s.appendControlAudit(r, audit.Record{
		EventType: audit.TypeAdmin, RequesterID: actor, AssetRefs: assetRef(rec),
		Decision: "asset_register", Detail: "type=" + rec.Type + " status=" + rec.Status + " visibility=" + rec.Visibility,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "asset": rec})
}

func (s *Server) handleAssetSubmit(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	if s.assets == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "asset registry unavailable")
		return
	}
	assetID, version := r.PathValue("asset_id"), r.PathValue("version")
	rec, err := s.assets.Submit(assetID, version)
	if err != nil {
		writeAssetErr(w, err)
		return
	}
	actor := principalFrom(r).Subject
	s.appendControlAudit(r, audit.Record{
		EventType: audit.TypeAdmin, RequesterID: actor, AssetRefs: assetRef(rec),
		Decision: "asset_submit", Detail: "type=" + rec.Type + " status=" + rec.Status,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "asset": rec})
}

func (s *Server) handleAssetRelease(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	if s.assets == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "asset registry unavailable")
		return
	}
	assetID, version := r.PathValue("asset_id"), r.PathValue("version")
	actor := principalFrom(r).Subject
	decision, rec, err := s.assets.Release(r.Context(), s.gate, assetID, version, actor)
	if err != nil {
		if errors.Is(err, assets.ErrNotFound) || errors.Is(err, assets.ErrConflict) || errors.Is(err, assets.ErrInvalid) {
			writeAssetErr(w, err)
			return
		}
		if errors.Is(err, eval.ErrReleaseRejected) || !decision.Allowed {
			summary := summarizeGate(decision)
			extra := map[string]any{}
			if rec != nil {
				extra["asset"] = rec
			}
			s.appendControlAudit(r, audit.Record{
				EventType: audit.TypeAdmin, RequesterID: actor, AssetRefs: assetRef(rec),
				Decision: "asset_release_rejected", Detail: "status=" + recStatus(rec) + " " + summary.detail(),
			})
			writeGateRejected(w, decision, extra)
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	summary := summarizeGate(decision)
	s.appendControlAudit(r, audit.Record{
		EventType: audit.TypeAdmin, RequesterID: actor, AssetRefs: assetRef(rec),
		Decision: "asset_release", Detail: "status=" + recStatus(rec) + " " + summary.detail(),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "asset": rec, "eval": summary})
}

func recStatus(rec *assets.Record) string {
	if rec == nil {
		return "unknown"
	}
	return rec.Status
}
