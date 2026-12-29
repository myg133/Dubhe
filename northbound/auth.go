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

const (
	consoleWebClientID                = "console-web"
	defaultConsoleReadAuditEvery      = 300
	maxConsoleReadAuditSamplerEntries = 4096
)

type requestIdentitySlot struct {
	ident hub.Identity
	ok    bool
}

type requestIdentityKey struct{}

func rememberRequestIdentity(r *http.Request, ident hub.Identity) {
	slot, ok := r.Context().Value(requestIdentityKey{}).(*requestIdentitySlot)
	if !ok || slot == nil {
		return
	}
	slot.ident = ident
	slot.ok = true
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
	rememberRequestIdentity(r, ident)
	return ident, nil
}

func (s *Server) shouldAuditRead(ident hub.Identity, path string) bool {
	if ident.ClientID != consoleWebClientID {
		return true
	}
	every := s.consoleReadEvery
	if every <= 0 {
		every = defaultConsoleReadAuditEvery
	}
	key := ident.Subject + "\x00" + path
	s.readAuditMu.Lock()
	defer s.readAuditMu.Unlock()
	if s.readAuditSeen == nil {
		s.readAuditSeen = map[string]uint64{}
	}
	if _, seen := s.readAuditSeen[key]; !seen && len(s.readAuditSeen) >= maxConsoleReadAuditSamplerEntries {
		return true
	}
	s.readAuditSeen[key]++
	n := s.readAuditSeen[key]
	return n == 1 || n%uint64(every) == 0
}

func (s *Server) recordRESTRead(r *http.Request, ident hub.Identity, status int, bytes int64) {
	if r.Method != http.MethodGet {
		return
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return
	}
	if !s.shouldAuditRead(ident, r.URL.Path) {
		return
	}
	auditor, ok := s.backend.(hub.AuthReadAuditor)
	if !ok {
		return
	}
	path := r.URL.Path
	if len(path) > 256 {
		path = path[:256]
	}
	correlationID := traceIDFromRequest(r)
	if len(correlationID) > 128 {
		correlationID = correlationID[:128]
	}
	auditor.RecordAuthRead(ident, hub.AuthReadRecord{
		Principal: ident.Subject, DeptID: ident.DeptID,
		Method: normalizeHTTPMethodForAudit(r.Method), Path: path,
		Query: hub.SummarizeReadQuery(r.URL.RawQuery), Status: status,
		CorrelationID: correlationID, Bytes: bytes,
	})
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
