package control

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"agentos/core/audit"
	"agentos/core/store"
)

type TakeoverRecord struct {
	Scope  string `json:"scope"`
	Target string `json:"target"`
	Actor  string `json:"actor"`
	Reason string `json:"reason,omitempty"`
	AtMs   int64  `json:"at_ms"`
}

func takeoverKey(scope, target string) string {
	return "takeover:" + scope + ":" + target
}

func (s *Server) handleTakeover(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Takeover) {
		return
	}
	var req struct {
		Scope  string `json:"scope"`
		Target string `json:"target"`
		Reason string `json:"reason"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if (req.Scope != "task" && req.Scope != "touchpoint") || strings.TrimSpace(req.Target) == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "scope must be task or touchpoint and target is required")
		return
	}
	actor := principalFrom(r).Subject
	rec := TakeoverRecord{Scope: req.Scope, Target: req.Target, Actor: actor, Reason: req.Reason, AtMs: time.Now().UnixMilli()}
	if err := s.d.Store.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BKv)), takeoverKey(req.Scope, req.Target), rec)
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if _, err := s.d.Audit.Append(audit.Record{
		EventType:    audit.TypeTakeover,
		RequesterID:  actor,
		Principal:    &audit.Principal{UserID: actor, AgentID: "star-core"},
		TaskID:       taskIDIfScope(req.Scope, req.Target),
		TouchpointID: touchpointIfScope(req.Scope, req.Target),
		Decision:     "taken_over",
		Detail:       "scope=" + req.Scope + " target=" + req.Target + " reason=" + req.Reason,
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "takeover": rec})
}

func taskIDIfScope(scope, target string) string {
	if scope == "task" {
		return target
	}
	return ""
}

func touchpointIfScope(scope, target string) string {
	if scope == "touchpoint" {
		return target
	}
	return ""
}

func (s *Server) handleReleaseTakeover(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Takeover) {
		return
	}
	var req struct {
		Scope  string `json:"scope"`
		Target string `json:"target"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if (req.Scope != "task" && req.Scope != "touchpoint") || strings.TrimSpace(req.Target) == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "scope must be task or touchpoint and target is required")
		return
	}
	key := takeoverKey(req.Scope, req.Target)
	found := false
	if err := s.d.Store.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BKv))
		if b.Get([]byte(key)) == nil {
			return nil
		}
		found = true
		return b.Delete([]byte(key))
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "not_found", "takeover not active")
		return
	}
	actor := principalFrom(r).Subject
	_, _ = s.d.Audit.Append(audit.Record{
		EventType:    audit.TypeTakeover,
		RequesterID:  actor,
		Principal:    &audit.Principal{UserID: actor, AgentID: "star-core"},
		TaskID:       taskIDIfScope(req.Scope, req.Target),
		TouchpointID: touchpointIfScope(req.Scope, req.Target),
		Decision:     "released",
		Detail:       "scope=" + req.Scope + " target=" + req.Target,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListTakeover(w http.ResponseWriter, r *http.Request) {
	out := []TakeoverRecord{}
	err := s.d.Store.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).ForEach(func(k, v []byte) error {
			if !strings.HasPrefix(string(k), "takeover:") {
				return nil
			}
			var rec TakeoverRecord
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			out = append(out, rec)
			return nil
		})
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"takeovers": out})
}
