package northbound

import (
	"net/http"
	"strings"

	"agentos/core/hub"
)

func tokenFromRequest(r *http.Request) string {
	token := ""
	authz := r.Header.Get("Authorization")
	if strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		token = strings.TrimSpace(authz[len("Bearer "):])
	}
	if token == "" {
		token = strings.TrimSpace(r.Header.Get("X-IdP-Token"))
	}
	if token == "" {
		token = strings.TrimSpace(r.URL.Query().Get("idp_token"))
	}
	return token
}

func (s *Server) authenticateHTTP(r *http.Request) (hub.Identity, *hub.HubError) {
	token := tokenFromRequest(r)
	if token == "" {
		return hub.Identity{}, hub.NewError(hub.CodeAuthInvalid, "missing bearer idp token")
	}
	ident, herr := s.backend.AuthenticateToken(token)
	if herr != nil {
		if herr.Code == "" {
			herr.Code = hub.CodeAuthInvalid
		}
		return hub.Identity{}, herr
	}
	ident.ClientID = r.Header.Get("X-Client-Id")
	return ident, nil
}

func (s *Server) recordAuthDenied(ident hub.Identity, method, path, code, correlationID string) {
	auditor, ok := s.backend.(hub.AuthDenialAuditor)
	if !ok {
		return
	}
	if len(path) > 256 {
		path = path[:256]
	}
	if len(code) > 64 {
		code = code[:64]
	}
	if len(correlationID) > 128 {
		correlationID = correlationID[:128]
	}
	auditor.RecordAuthDenied(ident, hub.AuthDeniedRecord{
		Principal: ident.Subject, DeptID: ident.DeptID, Method: method, Path: path,
		Code: code, CorrelationID: correlationID,
	})
}

func (s *Server) recordRESTAuthDenial(r *http.Request, sw *statusWriter, status int) {
	if status != http.StatusUnauthorized && status != http.StatusForbidden {
		return
	}
	code := sw.code
	if code == "" {
		if status == http.StatusUnauthorized {
			code = hub.CodeAuthInvalid
		} else {
			code = hub.CodeForbidden
		}
	}
	ident := hub.Identity{}
	if token := tokenFromRequest(r); token != "" {
		if id, herr := s.backend.AuthenticateToken(token); herr == nil {
			ident = id
		}
	}
	s.recordAuthDenied(ident, normalizeHTTPMethodForAudit(r.Method), r.URL.Path, code, traceIDFromRequest(r))
}

func (s *Server) recordWSAuthDenial(ident hub.Identity, typ, code, correlationID string) {
	s.recordAuthDenied(ident, normalizeWSMethodForAudit(typ), "/hub/v1/ws", code, correlationID)
}
