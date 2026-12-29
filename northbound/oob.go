package northbound

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"agentos/core/hub"
)

func (s *Server) oobURL(approvalID, ticket string) string {
	base := s.baseURL
	if base == "" {
		base = "https://hub.local"
	}
	return base + "/hub/v1/oob/approval/" + url.PathEscape(approvalID) + "?ticket=" + url.QueryEscape(ticket)
}

func (s *Server) ticketFromRequest(r *http.Request) string {
	t := r.URL.Query().Get("ticket")
	if t != "" {
		return t
	}
	var body struct {
		Ticket string `json:"ticket"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, int64(s.maxMsg)))
	if err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
		if body.Ticket != "" {
			return body.Ticket
		}
		r.Body = io.NopCloser(strings.NewReader(string(raw)))
	}
	return ""
}

func (s *Server) handleOOBGet(w http.ResponseWriter, r *http.Request, id string) {
	ticket := s.ticketFromRequest(r)
	if ticket == "" {
		s.writeHubError(w, hub.NewError(hub.CodeAuthInvalid, "approval ticket is required"))
		return
	}
	valid, why := s.backend.VerifyTicket(ticket, id, "")
	if !valid {
		s.writeHubError(w, hub.NewError(hub.CodeApprovalForbidden, "invalid approval ticket: "+why))
		return
	}
	rec, ok, err := s.findApprovalByID(id)
	if err != nil || !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "approval not found"))
		return
	}
	if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "application/json") {
		s.serveJSON(w, http.StatusOK, rec)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(http.StatusOK)
	esc := func(v any) string {
		return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;").Replace(fmt.Sprint(v))
	}
	body := "<!DOCTYPE html><html><head><meta charset=\"utf-8\"><title>天枢 · Dubhe Approval</title></head><body>" +
		"<h1>Approval " + esc(id) + "</h1>" +
		"<p id=\"tool\">Tool: " + esc(rec["tool_name"]) + "</p>" +
		"<p id=\"summary\">" + esc(rec["request_summary"]) + "</p>" +
		"<p id=\"risk\">Risk: " + esc(rec["risk"]) + " Impact: " + esc(rec["impact"]) + "</p>" +
		"<p id=\"rollback\">Rollback: " + esc(rec["rollback"]) + "</p>" +
		"<p id=\"args\">Args digest: " + esc(rec["args_digest"]) + "</p>" +
		"<p id=\"ticket\">Ticket: " + esc(ticket) + "</p>" +
		"<p>Submit approval decision with Bearer IdP token and args_digest bound to this ticket via POST /hub/v1/oob/approval/" + esc(id) + "?ticket=...</p>" +
		"</body></html>"
	_, _ = w.Write([]byte(body))
}

func (s *Server) findApprovalByID(id string) (map[string]any, bool, error) {
	ident := hub.Identity{Subject: "oob-host", DeptID: "", Roles: []string{"*"}, MaxSensitivity: "S3"}
	v, herr := s.backend.GetApproval(s.ctx, ident, id)
	if herr != nil {
		if herr.Code == hub.CodeNotFound {
			return nil, false, nil
		}
		return nil, false, errors.New(herr.Message)
	}
	return s.enrichApproval(v), true, nil
}

func (s *Server) handleOOBPost(w http.ResponseWriter, r *http.Request, id string) {
	ticket := r.URL.Query().Get("ticket")
	raw, err := io.ReadAll(io.LimitReader(r.Body, int64(s.maxMsg)+1))
	_ = r.Body.Close()
	if err != nil {
		s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "read body: "+err.Error()))
		return
	}
	if len(raw) > s.maxMsg {
		s.writeHubError(w, hub.NewError(hub.CodePayloadTooLarge, "request body too large"))
		return
	}
	var req hub.ApprovalDecisionRequest
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid JSON body: "+err.Error()))
			return
		}
	}
	if ticket == "" {
		ticket = req.Ticket
	}
	if ticket == "" {
		s.writeHubError(w, hub.NewError(hub.CodeAuthInvalid, "approval ticket is required"))
		return
	}
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	valid, why := s.backend.VerifyTicket(ticket, id, "")
	if !valid {
		s.writeHubError(w, hub.NewError(hub.CodeApprovalForbidden, "invalid approval ticket: "+why))
		return
	}
	verifiedApprovalID := id
	rec, ok, _ := s.findApprovalByID(verifiedApprovalID)
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "approval not found"))
		return
	}
	if req.ArgsDigest == "" {
		if d, ok := rec["args_digest"].(string); ok {
			req.ArgsDigest = d
		}
	}
	req.ApprovalID = id
	req.Ticket = ""
	res, herr := s.backend.DecideApproval(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}
