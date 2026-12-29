package control

import (
	"encoding/json"
	"net/http"
	"strings"

	"agentos/core/store"
	"agentos/shared/identity"
)

func (s *Server) handleTokenExchange(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	if err := r.ParseForm(); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if r.PostForm.Get("grant_type") != identity.GrantTypeTokenExchange {
		writeErr(w, http.StatusBadRequest, identity.CodeTokenExchangeFailed, "grant_type must be "+identity.GrantTypeTokenExchange)
		return
	}
	req := identity.ExchangeRequest{
		SubjectToken:   r.PostForm.Get("subject_token"),
		Audience:       r.PostForm.Get("audience"),
		Scope:          strings.Fields(r.PostForm.Get("scope")),
		Actor:          r.PostForm.Get("actor"),
		TaskID:         r.PostForm.Get("task_id"),
		RunID:          r.PostForm.Get("run_id"),
		MaxSensitivity: r.PostForm.Get("max_sensitivity"),
	}
	tok, ex, err := s.d.Gov.ExchangeRequesterToken(r.Context(), req)
	if err != nil {
		code := identity.ErrorCode(err)
		if code == "" {
			code = identity.CodeTokenExchangeFailed
		}
		status := http.StatusBadRequest
		if code == identity.CodeScopeEscalation || code == identity.CodeAudienceMismatch {
			status = http.StatusForbidden
		}
		writeErr(w, status, code, err.Error())
		return
	}
	rawTok, _ := store.MarshalProto(tok)
	resp := map[string]any{
		"issued_token_type": ex.TokenType,
		"token_type":        "RequesterToken",
		"token_id":          ex.JTI,
		"sub":               ex.Sub,
		"act":               ex.Actor,
		"act_chain":         ex.ActChain,
		"dept_id":           ex.DeptID,
		"roles":             ex.Roles,
		"scope":             ex.Scope,
		"audience":          ex.Audience,
		"max_sensitivity":   ex.MaxSensitivity,
		"issued_at_ms":      ex.IssuedAtMs,
		"expires_at_ms":     ex.ExpiresAtMs,
		"requester_token":   json.RawMessage(rawTok),
	}
	if ex.AccessToken != "" {
		resp["access_token"] = ex.AccessToken
	}
	writeJSON(w, http.StatusOK, resp)
}
