package northbound

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"agentos/core/hub"
	"agentos/core/situation"
	"agentos/shared/obs"
)

type Options struct {
	Backend          hub.Backend
	MaxMessageBytes  int
	MaxUploadBytes   int
	MaxSubscriptions int
	SessionTTL       time.Duration
	BaseURL          string
	PollInterval     time.Duration
	UploadDir        string
	Now              func() time.Time
}

type UploadRecord struct {
	Ref         string `json:"attachment_ref"`
	Name        string `json:"name"`
	Digest      string `json:"digest"`
	Size        int    `json:"size"`
	Path        string `json:"-"`
	CreatedAtMs int64  `json:"created_at_ms"`
	Owner       string `json:"-"`
}

type Server struct {
	backend   hub.Backend
	maxMsg    int
	maxUpload int
	maxSubs   int
	store     *MemoryStore
	now       func() time.Time
	baseURL   string
	uploadDir string
	pollEvery time.Duration

	upMu    sync.Mutex
	uploads map[string]UploadRecord

	extMu       sync.RWMutex
	imWebhook   http.Handler
	a2a         http.Handler
	bridge      http.Handler
	bridgeAdmin BridgeAdmin
	testPage    http.Handler
	console     http.Handler
	onboarding  http.Handler

	ctx     context.Context
	cancel  context.CancelFunc
	started bool
	feedMu  sync.Mutex
	feedSeq int64
}

func NewServer(opts Options) *Server {
	if opts.MaxMessageBytes <= 0 {
		opts.MaxMessageBytes = 1 << 20
	}
	if opts.MaxUploadBytes <= 0 {
		opts.MaxUploadBytes = 4 << 20
	}
	if opts.MaxSubscriptions <= 0 {
		opts.MaxSubscriptions = 4
	}
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = 30 * time.Minute
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 40 * time.Millisecond
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.UploadDir == "" {
		opts.UploadDir = filepath.Join(os.TempDir(), "agentos-hub-uploads-"+uuid.NewString()[:8])
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		backend: opts.Backend, maxMsg: opts.MaxMessageBytes, maxUpload: opts.MaxUploadBytes,
		maxSubs: opts.MaxSubscriptions, store: NewMemoryStore(opts.SessionTTL), now: opts.Now,
		baseURL: strings.TrimRight(opts.BaseURL, "/"), uploadDir: opts.UploadDir, pollEvery: opts.PollInterval,
		uploads: map[string]UploadRecord{}, ctx: ctx, cancel: cancel,
	}
	s.started = true
	go s.pollLoop()
	return s
}

func (s *Server) Backend() hub.Backend { return s.backend }

func (s *Server) WriteJSON(w http.ResponseWriter, status int, v any) {
	s.serveJSON(w, status, v)
}

func (s *Server) AuthenticateHTTP(r *http.Request) (hub.Identity, *hub.HubError) {
	return s.authenticateHTTP(r)
}

func (s *Server) WriteHubError(w http.ResponseWriter, herr *hub.HubError) {
	s.writeHubError(w, herr)
}

func (s *Server) MaxMessageBytes() int { return s.maxMsg }

func (s *Server) Store() Store { return s.store }

func (s *Server) SetBaseURL(u string) {
	s.baseURL = strings.TrimRight(u, "/")
}

func (s *Server) SetIMWebhook(h http.Handler) {
	s.extMu.Lock()
	s.imWebhook = h
	s.extMu.Unlock()
}

func (s *Server) SetA2A(h http.Handler) {
	s.extMu.Lock()
	s.a2a = h
	s.extMu.Unlock()
}

func (s *Server) SetBridge(h http.Handler) {
	s.extMu.Lock()
	s.bridge = h
	s.extMu.Unlock()
}

func (s *Server) SetBridgeAdmin(admin BridgeAdmin) {
	s.extMu.Lock()
	s.bridgeAdmin = admin
	s.extMu.Unlock()
}

func (s *Server) SetTestPage(h http.Handler) {
	s.extMu.Lock()
	s.testPage = h
	s.extMu.Unlock()
}

func (s *Server) SetConsole(h http.Handler) {
	s.extMu.Lock()
	s.console = h
	s.extMu.Unlock()
}

func (s *Server) SetOnboarding(h http.Handler) {
	s.extMu.Lock()
	s.onboarding = h
	s.extMu.Unlock()
}

func (s *Server) Uploads() map[string]UploadRecord {
	s.upMu.Lock()
	defer s.upMu.Unlock()
	out := make(map[string]UploadRecord, len(s.uploads))
	for k, v := range s.uploads {
		out[k] = v
	}
	return out
}

func (s *Server) Stop() {
	s.cancel()
}

func (s *Server) pollLoop() {
	ticker := time.NewTicker(s.pollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			s.pollOnce()
			s.store.PurgeExpired(s.now().UnixMilli())
		}
	}
}

func (s *Server) pollOnce() {
	s.feedMu.Lock()
	after := s.feedSeq
	s.feedMu.Unlock()
	events, err := s.backend.PollEvents(s.ctx, after)
	if err != nil {
		return
	}
	for _, ev := range events {
		s.dispatchEvent(ev)
		s.feedMu.Lock()
		if ev.Seq > s.feedSeq {
			s.feedSeq = ev.Seq
		}
		s.feedMu.Unlock()
	}
}

func (s *Server) nowMs() int64 { return s.now().UnixMilli() }

func (s *Server) serveJSON(w http.ResponseWriter, status int, v any) {
	s.serveJSONWithHeaders(w, status, v, nil)
}

func (s *Server) serveJSONWithHeaders(w http.ResponseWriter, status int, v any, headers map[string]string) {
	for k, val := range headers {
		w.Header().Set(k, val)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	_ = enc.Encode(v)
}

func (s *Server) writeHubError(w http.ResponseWriter, herr *hub.HubError) {
	if herr == nil {
		herr = hub.NewError(hub.CodeInternal, "internal error")
	}
	if sw, ok := w.(*statusWriter); ok {
		sw.code = herr.Code
	}
	status := herr.Status
	if status == 0 {
		status = hub.ErrorStatus(herr.Code)
	}
	corrID := w.Header().Get("X-Correlation-Id")
	if corrID == "" {
		corrID = herr.CorrelationID
	}
	body := map[string]any{
		"error": herr.Code, "code": herr.Code, "message": herr.Message,
		"http_status": status, "retryable": herr.Retryable, "correlation_id": corrID,
	}
	if herr.RetryAfterMs > 0 {
		body["retry_after_ms"] = herr.RetryAfterMs
		status := status
		_ = status
	}
	if herr.Approval != nil {
		body["approval"] = herr.Approval
	}
	if status == 429 {
		ra := herr.RetryAfterMs
		if ra <= 0 {
			ra = 1000
		}
		body["retry_after_ms"] = ra
		w.Header().Set("Retry-After", fmt.Sprintf("%d", (ra+999)/1000))
	}
	s.serveJSON(w, status, body)
}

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

type statusWriter struct {
	http.ResponseWriter
	status int
	code   string
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("hijack not supported")
	}
	return h.Hijack()
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func traceIDFromRequest(r *http.Request) string {
	if tc := obs.TraceFromContext(r.Context()); tc.TraceID != "" {
		return tc.TraceID
	}
	return strings.TrimSpace(r.Header.Get("X-Trace-Id"))
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	tc := obs.ExtractTraceparent(r)
	if tc.TraceID == "" {
		tc = obs.TraceContext{TraceID: obs.NewTraceID(), Flags: "01"}
	}
	r = r.WithContext(obs.ContextWithTrace(r.Context(), tc))
	ctx, span := obs.StartSpan(r.Context(), "northbound.request", "northbound", map[string]string{
		"http.method": r.Method, "http.route": r.URL.Path,
	})
	r = r.WithContext(ctx)
	tc = obs.TraceFromContext(ctx)
	w.Header().Set("traceparent", obs.FormatTraceparent(tc.TraceID, tc.SpanID))
	w.Header().Set("X-Trace-Id", tc.TraceID)
	w.Header().Set("X-Correlation-Id", tc.TraceID)
	sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
	s.serveHTTP(sw, r)
	status := sw.status
	s.recordRESTAuthDenial(r, sw, status)
	labels := map[string]string{"method": r.Method, "status": strconv.Itoa(status)}
	rec := obs.Default()
	rec.Counter("agentos.northbound.requests", labels, 1)
	rec.Observe("agentos.northbound.latency_ms", map[string]string{"method": r.Method}, float64(time.Since(start).Microseconds())/1000.0)
	span.SetAttr("http.status_code", strconv.Itoa(status))
	if status >= 500 {
		span.End("error")
	} else {
		span.End("ok")
	}
}

func normalizeHTTPMethodForAudit(method string) string {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions:
		return method
	}
	return "OTHER"
}

func normalizeWSMethodForAudit(typ string) string {
	switch typ {
	case TypeClientHello, TypeIntentSubmit, TypeSensoryInput, TypeApprovalDecision, TypeSubscriptionSet, TypeSubscriptionPull, TypeTaskCancel, TypeTakeoverRequest, TypeTakeoverRelease, TypeEstopEngage, TypeEstopRelease:
		return typ
	}
	return "unknown"
}

func hubErrorStatus(herr *hub.HubError) int {
	if herr == nil {
		return http.StatusInternalServerError
	}
	if herr.Status != 0 {
		return herr.Status
	}
	return hub.ErrorStatus(herr.Code)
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

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case path == "/" && r.Method == http.MethodGet:
		s.handleDiscoveryIndex(w, r)
		return
	case path == "/hub/v1/healthz" && r.Method == http.MethodGet:
		s.serveJSON(w, http.StatusOK, map[string]any{"status": "ok", "protocol": ProtocolVersion, "server_time_ms": s.nowMs()})
		return
	case path == "/.well-known/agent-card.json" && r.Method == http.MethodGet:
		s.handleAgentCard(w, r)
		return
	case path == "/hub/v1/ws" && r.Method == http.MethodGet:
		s.handleWS(w, r)
		return
	case path == "/hub/v1/uploads" && r.Method == http.MethodPost:
		s.handleUpload(w, r)
		return
	case path == "/hub/v1/intents" && r.Method == http.MethodPost:
		s.handleIntentREST(w, r)
		return
	case path == "/hub/v1/notifications" && r.Method == http.MethodGet:
		s.handleNotificationsREST(w, r)
		return
	case path == "/hub/v1/capabilities" && r.Method == http.MethodGet:
		s.handleCapabilitiesREST(w, r)
		return
	case path == "/hub/v1/adapters/im/webhook":
		s.extMu.RLock()
		h := s.imWebhook
		s.extMu.RUnlock()
		if h != nil {
			h.ServeHTTP(w, r)
			return
		}
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "im adapter is not enabled"))
		return
	case path == "/hub/v1/a2a" || path == "/a2a/v1":
		s.extMu.RLock()
		h := s.a2a
		s.extMu.RUnlock()
		if h != nil {
			h.ServeHTTP(w, r)
			return
		}
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "a2a adapter is not enabled"))
		return
	case path == "/hub/v1/test" || path == "/hub/v1/test-page":
		s.extMu.RLock()
		h := s.testPage
		s.extMu.RUnlock()
		if h != nil {
			h.ServeHTTP(w, r)
			return
		}
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "test page is not enabled"))
		return
	case path == "/console" || strings.HasPrefix(path, "/console/"):
		s.extMu.RLock()
		h := s.console
		s.extMu.RUnlock()
		if h != nil {
			h.ServeHTTP(w, r)
			return
		}
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "console is not enabled"))
		return
	case strings.HasPrefix(path, "/hub/v1/docs/"):
		s.extMu.RLock()
		h := s.onboarding
		s.extMu.RUnlock()
		if h != nil {
			h.ServeHTTP(w, r)
			return
		}
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "onboarding docs are not enabled"))
		return
	case strings.HasPrefix(path, "/hub/v1/bridge-admin/"):
		s.handleBridgeAdminREST(w, r)
		return
	case strings.HasPrefix(path, "/hub/v1/bridge/"):
		s.extMu.RLock()
		h := s.bridge
		s.extMu.RUnlock()
		if h != nil {
			h.ServeHTTP(w, r)
			return
		}
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "bridge is not enabled"))
		return
	}
	rest := strings.TrimPrefix(path, "/hub/v1/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "route not found"))
		return
	}
	switch parts[0] {
	case "tasks":
		if len(parts) == 1 && r.Method == http.MethodGet {
			s.handleListTasksREST(w, r)
			return
		}
		if len(parts) == 2 && r.Method == http.MethodGet {
			s.handleGetTaskREST(w, r, parts[1])
			return
		}
		if len(parts) == 3 && parts[2] == "cancel" && r.Method == http.MethodPost {
			s.handleCancelREST(w, r, parts[1])
			return
		}
		if len(parts) == 3 && parts[2] == "input" && r.Method == http.MethodPost {
			s.handleTaskInputREST(w, r, parts[1])
			return
		}
		if len(parts) == 3 && parts[2] == "readonly-check" && r.Method == http.MethodPost {
			s.handleTaskReadonlyCheckREST(w, r, parts[1])
			return
		}
	case "approvals":
		if len(parts) == 2 && parts[1] == "batch" && r.Method == http.MethodPost {
			s.handleApprovalBatchREST(w, r)
			return
		}
		if len(parts) == 1 && r.Method == http.MethodGet {
			s.handleListApprovalsREST(w, r)
			return
		}
		if len(parts) == 2 && r.Method == http.MethodGet {
			s.handleGetApprovalREST(w, r, parts[1])
			return
		}
		if len(parts) == 3 && parts[2] == "decision" && r.Method == http.MethodPost {
			s.handleApprovalDecisionREST(w, r, parts[1])
			return
		}
		if len(parts) == 3 && parts[2] == "break_glass" && r.Method == http.MethodPost {
			s.handleApprovalBreakGlassREST(w, r, parts[1])
			return
		}
	case "situation":
		if len(parts) == 1 && r.Method == http.MethodGet {
			s.handleSituationREST(w, r)
			return
		}
		if len(parts) == 2 && parts[1] == "correct" && r.Method == http.MethodPost {
			s.handleSituationCorrectREST(w, r)
			return
		}
	case "memories":
		if len(parts) == 1 && r.Method == http.MethodGet {
			s.handleMemoriesREST(w, r)
			return
		}
		if len(parts) == 2 && r.Method == http.MethodPost {
			switch parts[1] {
			case "semantic":
				s.handleMemorySemanticREST(w, r)
				return
			case "procedural":
				s.handleMemoryProceduralREST(w, r)
				return
			case "review":
				s.handleMemoryReviewREST(w, r)
				return
			case "correct":
				s.handleMemoryCorrectREST(w, r)
				return
			case "flows":
				s.handleMemoryFlowREST(w, r)
				return
			}
		}
	case "registry":
		if r.Method == http.MethodGet {
			s.handleRegistryREST(w, r)
			return
		}
	case "audit":
		if r.Method == http.MethodGet {
			s.handleAuditREST(w, r)
			return
		}
	case "events":
		if len(parts) == 1 && r.Method == http.MethodGet {
			s.handleEventsREST(w, r)
			return
		}
	case "pipeline":
		if len(parts) == 1 && r.Method == http.MethodGet {
			s.handlePipelineREST(w, r)
			return
		}
	case "topology":
		if len(parts) == 1 && r.Method == http.MethodGet {
			s.handleTopologyREST(w, r)
			return
		}
	case "receipts":
		if len(parts) == 1 && r.Method == http.MethodGet {
			s.handleReceiptsREST(w, r)
			return
		}
	case "unknown":
		if len(parts) == 1 && r.Method == http.MethodGet {
			s.handleUnknownREST(w, r)
			return
		}
		if len(parts) == 2 && parts[1] == "resolve" && r.Method == http.MethodPost {
			s.handleResolveUnknownREST(w, r)
			return
		}
	case "estop":
		if len(parts) == 1 && r.Method == http.MethodPost {
			s.handleEstopREST(w, r, false)
			return
		}
		if len(parts) == 2 && parts[1] == "release" && r.Method == http.MethodPost {
			s.handleEstopREST(w, r, true)
			return
		}
		if len(parts) == 1 && r.Method == http.MethodGet {
			s.handleGetEstopREST(w, r)
			return
		}
	case "takeover":
		if len(parts) == 1 && r.Method == http.MethodPost {
			s.handleTakeoverREST(w, r, false)
			return
		}
		if len(parts) == 2 && parts[1] == "release" && r.Method == http.MethodPost {
			s.handleTakeoverREST(w, r, true)
			return
		}
		if len(parts) == 1 && r.Method == http.MethodGet {
			s.handleListTakeoverREST(w, r)
			return
		}
	case "oob":
		if len(parts) == 3 && parts[1] == "approval" && parts[2] != "" {
			if r.Method == http.MethodGet {
				s.handleOOBGet(w, r, parts[2])
				return
			}
			if r.Method == http.MethodPost {
				s.handleOOBPost(w, r, parts[2])
				return
			}
		}
	}
	s.writeHubError(w, hub.NewError(hub.CodeNotFound, "route not found: "+path))
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int, v any) *hub.HubError {
	defer r.Body.Close()
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	limited := http.MaxBytesReader(w, r.Body, int64(maxBytes))
	raw, err := io.ReadAll(limited)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return hub.NewError(hub.CodePayloadTooLarge, "request body exceeds max_message_bytes")
		}
		return hub.NewError(hub.CodeUnsupportedType, "read request body: "+err.Error())
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return hub.NewError(hub.CodeUnsupportedType, "invalid JSON body: "+err.Error())
	}
	return nil
}

func (s *Server) handleDiscoveryIndex(w http.ResponseWriter, r *http.Request) {
	s.serveJSON(w, http.StatusOK, map[string]any{
		"name":        "天枢 · Dubhe Hub",
		"protocol":    ProtocolVersion,
		"description": "Discovery index for the 天枢 · Dubhe northbound gateway (hub.v1); links are relative to this origin.",
		"links": map[string]any{
			"agent_card": map[string]any{
				"url": "/.well-known/agent-card.json", "method": "GET", "auth": "none",
				"description": "A2A Agent Card: identity, capabilities, endpoints and docs_url.",
			},
			"onboarding_md": map[string]any{
				"url": "/hub/v1/docs/hub-onboarding.md", "method": "GET", "auth": "none",
				"description": "Onboarding manual (Markdown): auth, protocols, endpoints and minimal JSON examples.",
			},
			"onboarding_json": map[string]any{
				"url": "/hub/v1/docs/hub-onboarding.json", "method": "GET", "auth": "none",
				"description": "Onboarding manual (JSON): machine-readable version of the same content.",
			},
			"console": map[string]any{
				"url": "/console/", "method": "GET", "auth": "none",
				"description": "Web console for tasks, approvals, situation and audit.",
			},
			"healthz": map[string]any{
				"url": "/hub/v1/healthz", "method": "GET", "auth": "none",
				"description": "Public health check.",
			},
			"a2a": map[string]any{
				"url": "/hub/v1/a2a", "method": "POST", "auth": "bearer",
				"description": "A2A JSON-RPC endpoint (message/send, tasks/get, tasks/list); alias /a2a/v1.",
			},
		},
	})
}

func (s *Server) handleAgentCard(w http.ResponseWriter, r *http.Request) {
	base := s.baseURL
	if base == "" {
		scheme := "https"
		if r.TLS == nil {
			scheme = "http"
		}
		base = scheme + "://" + r.Host
	}
	skills := []map[string]any{}
	ident := hub.Identity{Subject: "agent-card", Roles: []string{"*"}, MaxSensitivity: "S3"}
	if reg, herr := s.backend.QueryRegistry(r.Context(), ident); herr == nil {
		if tps, ok := reg["touchpoints"].([]any); ok {
			for _, tp := range tps {
				tm, _ := tp.(map[string]any)
				list, _ := tm["skills"].([]any)
				for _, sk := range list {
					sm, _ := sk.(map[string]any)
					skills = append(skills, map[string]any{
						"id": fmt.Sprint(sm["skill_id"]), "name": fmt.Sprint(sm["name"]),
						"description": fmt.Sprint(sm["purpose"]), "tags": []string{"agentos"},
					})
				}
			}
		}
	}
	card := map[string]any{
		"name":            "天枢 · Dubhe Hub",
		"description":     "天枢 · Dubhe northbound hub (hub.v1): intent submission, approvals, task status and subscriptions.",
		"url":             base + "/hub/v1/a2a",
		"version":         ProtocolVersion,
		"docs_url":        base + "/hub/v1/docs/hub-onboarding.md",
		"protocolVersion": "0.3.0",
		"provider":        map[string]any{"organization": "天枢 · Dubhe", "url": base},
		"capabilities": map[string]any{
			"streaming": true, "pushNotifications": false, "stateTransitionHistory": false,
		},
		"defaultInputModes":  []string{"text/plain", "application/json"},
		"defaultOutputModes": []string{"application/json"},
		"skills":             skills,
		"authentication":     map[string]any{"schemes": []string{"bearer"}, "idp_token": "OAuth2/OIDC access token"},
		"endpoints": map[string]any{
			"websocket": "/hub/v1/ws", "rest": "/hub/v1", "uploads": "/hub/v1/uploads",
			"healthz": "/hub/v1/healthz", "a2a": "/hub/v1/a2a",
		},
	}
	s.serveJSON(w, http.StatusOK, card)
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	name := strings.TrimSpace(r.Header.Get("X-File-Name"))
	if name == "" {
		name = strings.TrimSpace(r.URL.Query().Get("name"))
	}
	var content []byte
	wantDigest := ""
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, int64(s.maxUpload)+65536)
		if perr := r.ParseMultipartForm(int64(s.maxUpload)); perr != nil {
			var mbe *http.MaxBytesError
			if errors.As(perr, &mbe) || strings.Contains(strings.ToLower(perr.Error()), "too large") {
				s.writeHubError(w, hub.NewError(hub.CodePayloadTooLarge, "upload exceeds max upload size"))
				return
			}
			s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "invalid multipart upload: "+perr.Error()))
			return
		}
		if r.MultipartForm != nil {
			if v := r.MultipartForm.Value["name"]; len(v) > 0 && v[0] != "" {
				name = v[0]
			}
			for _, fhs := range r.MultipartForm.File {
				if len(fhs) == 0 {
					continue
				}
				hdr := fhs[0]
				f, ferr := hdr.Open()
				if ferr != nil {
					s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "open upload file: "+ferr.Error()))
					return
				}
				data, rerr := io.ReadAll(io.LimitReader(f, int64(s.maxUpload)+1))
				_ = f.Close()
				if rerr != nil {
					s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "read upload file: "+rerr.Error()))
					return
				}
				content = data
				if name == "" || name == strings.TrimSpace(r.Header.Get("X-File-Name")) {
					name = hdr.Filename
				}
				break
			}
		}
		if len(content) == 0 {
			s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "multipart upload file is required"))
			return
		}
		if len(content) > s.maxUpload {
			s.writeHubError(w, hub.NewError(hub.CodePayloadTooLarge, "upload exceeds max upload size"))
			return
		}
	} else {
		limited := http.MaxBytesReader(w, r.Body, int64(s.maxUpload)+1)
		raw, err := io.ReadAll(limited)
		_ = r.Body.Close()
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) || len(raw) > s.maxUpload {
				s.writeHubError(w, hub.NewError(hub.CodePayloadTooLarge, "upload exceeds max upload size"))
				return
			}
			s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "read upload: "+err.Error()))
			return
		}
		if len(raw) > s.maxUpload {
			s.writeHubError(w, hub.NewError(hub.CodePayloadTooLarge, "upload exceeds max upload size"))
			return
		}
		if strings.HasPrefix(ct, "application/json") || (len(raw) > 0 && raw[0] == '{') {
			var body struct {
				Name          string `json:"name"`
				FileName      string `json:"filename"`
				ContentBase64 string `json:"content_base64"`
				DataBase64    string `json:"data_base64"`
				Digest        string `json:"digest"`
			}
			if jerr := json.Unmarshal(raw, &body); jerr != nil {
				s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "invalid upload JSON: "+jerr.Error()))
				return
			}
			if body.Name != "" {
				name = body.Name
			} else if body.FileName != "" {
				name = body.FileName
			}
			b64 := body.ContentBase64
			if b64 == "" {
				b64 = body.DataBase64
			}
			if b64 == "" {
				s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "content_base64 is required"))
				return
			}
			decoded, derr := base64.StdEncoding.DecodeString(b64)
			if derr != nil {
				s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "invalid base64 content: "+derr.Error()))
				return
			}
			content = decoded
			wantDigest = body.Digest
		} else {
			content = raw
		}
	}
	if name == "" {
		name = "upload.bin"
	}
	if len(content) == 0 {
		s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "upload content is empty"))
		return
	}
	if len(content) > s.maxUpload {
		s.writeHubError(w, hub.NewError(hub.CodePayloadTooLarge, "upload exceeds max upload size"))
		return
	}
	sum := sha256.Sum256(content)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	if wantDigest != "" && wantDigest != digest {
		s.writeHubError(w, hub.NewError(hub.CodeAttachmentInvalid, "attachment digest mismatch"))
		return
	}
	ref := "att-" + uuid.NewString()[:12]
	if err := os.MkdirAll(s.uploadDir, 0o755); err != nil {
		s.writeHubError(w, hub.NewError(hub.CodeInternal, err.Error()))
		return
	}
	fpath := filepath.Join(s.uploadDir, ref+".bin")
	if err := os.WriteFile(fpath, content, 0o600); err != nil {
		s.writeHubError(w, hub.NewError(hub.CodeInternal, err.Error()))
		return
	}
	rec := UploadRecord{Ref: ref, Name: name, Digest: digest, Size: len(content), Path: fpath, CreatedAtMs: s.nowMs(), Owner: ident.Subject}
	s.upMu.Lock()
	s.uploads[ref] = rec
	s.upMu.Unlock()
	s.serveJSON(w, http.StatusOK, rec)
}

func (s *Server) validateAttachments(atts []hub.Attachment) *hub.HubError {
	if len(atts) == 0 {
		return nil
	}
	s.upMu.Lock()
	defer s.upMu.Unlock()
	for _, a := range atts {
		if a.Ref == "" {
			return hub.NewError(hub.CodeAttachmentInvalid, "attachment ref is required")
		}
		rec, ok := s.uploads[a.Ref]
		if !ok {
			return hub.Errorf(hub.CodeAttachmentInvalid, "attachment %q not found", a.Ref)
		}
		if a.Digest != "" && a.Digest != rec.Digest {
			return hub.Errorf(hub.CodeAttachmentInvalid, "attachment %q digest mismatch", a.Ref)
		}
	}
	return nil
}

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

func (s *Server) handleListApprovalsREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	list, herr := s.backend.ListApprovals(r.Context(), ident, r.URL.Query().Get("status"))
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"approvals": list})
}

func (s *Server) handleGetApprovalREST(w http.ResponseWriter, r *http.Request, id string) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	v, herr := s.backend.GetApproval(r.Context(), ident, id)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, s.enrichApproval(v))
}

func (s *Server) enrichApproval(v hub.ApprovalView) map[string]any {
	raw, _ := json.Marshal(v)
	m := map[string]any{}
	_ = json.Unmarshal(raw, &m)
	if ticket, err := s.backend.SignTicket(v.ApprovalID, v.ArgsDigest, v.ExpiresAtMs); err == nil {
		m["ticket"] = ticket
		m["out_of_band_url"] = s.oobURL(v.ApprovalID, ticket)
	}
	return m
}

func (s *Server) oobURL(approvalID, ticket string) string {
	base := s.baseURL
	if base == "" {
		base = "https://hub.local"
	}
	return base + "/hub/v1/oob/approval/" + url.PathEscape(approvalID) + "?ticket=" + url.QueryEscape(ticket)
}

func (s *Server) handleApprovalBatchREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var req hub.ApprovalBatchRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	req.TraceID = traceIDFromRequest(r)
	bb, ok := s.backend.(hub.ApprovalBatchBackend)
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "approvals batch unavailable"))
		return
	}
	res, herr := bb.DecideApprovalBatch(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	corr := w.Header().Get("X-Correlation-Id")
	for i := range res.Results {
		if res.Results[i].Error != nil && res.Results[i].Error.CorrelationID == "" {
			res.Results[i].Error.CorrelationID = corr
		}
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleApprovalDecisionREST(w http.ResponseWriter, r *http.Request, id string) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var req hub.ApprovalDecisionRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	req.ApprovalID = id
	req.TraceID = traceIDFromRequest(r)
	res, herr := s.backend.DecideApproval(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleApprovalBreakGlassREST(w http.ResponseWriter, r *http.Request, id string) {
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
	bb, ok := s.backend.(interface {
		BreakGlassApproval(ctx context.Context, ident hub.Identity, approvalID, reason string) (map[string]any, *hub.HubError)
	})
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "approval break-glass unavailable"))
		return
	}
	res, herr := bb.BreakGlassApproval(r.Context(), ident, id, req.Reason)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleSituationREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	filter := hub.SituationFilter{
		SystemID: r.URL.Query().Get("system_id"), EntityID: r.URL.Query().Get("entity_id"),
		EntityType: r.URL.Query().Get("entity_type"), AnomalyID: r.URL.Query().Get("anomaly_id"),
		AnomalyStatus: r.URL.Query().Get("anomaly_status"), EdgeFrom: r.URL.Query().Get("edge_from"),
		EdgeTo: r.URL.Query().Get("edge_to"), EdgeType: r.URL.Query().Get("edge_type"),
	}
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("dependency"))) {
	case "1", "true", "yes":
		filter.DependencyOnly = true
	}
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("capabilities"))) {
	case "1", "true", "yes":
		filter.IncludeCapabilities = true
	}
	if hasFilter := filter != (hub.SituationFilter{}); hasFilter {
		if sb, ok := s.backend.(hub.SituationBackend); ok {
			res, herr := sb.QuerySituationFiltered(r.Context(), ident, filter)
			if herr != nil {
				s.writeHubError(w, herr)
				return
			}
			s.serveJSON(w, http.StatusOK, res)
			return
		}
	}
	res, herr := s.backend.QuerySituation(r.Context(), ident)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleSituationCorrectREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	cb, ok := s.backend.(interface {
		CorrectSituation(ctx context.Context, ident hub.Identity, in situation.CorrectionInput) (map[string]any, *hub.HubError)
	})
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "situation correction unavailable"))
		return
	}
	var req struct {
		Kind       string         `json:"kind"`
		Key        string         `json:"key"`
		SystemID   string         `json:"system_id"`
		EntityType string         `json:"entity_type"`
		EntityID   string         `json:"entity_id"`
		AnomalyID  string         `json:"anomaly_id"`
		FromRef    string         `json:"from_ref"`
		ToRef      string         `json:"to_ref"`
		EdgeType   string         `json:"edge_type"`
		Changes    map[string]any `json:"changes"`
		Reason     string         `json:"reason"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := cb.CorrectSituation(r.Context(), ident, situation.CorrectionInput{
		Kind: req.Kind, Key: req.Key, SystemID: req.SystemID, EntityType: req.EntityType,
		EntityID: req.EntityID, AnomalyID: req.AnomalyID, FromRef: req.FromRef, ToRef: req.ToRef,
		EdgeType: req.EdgeType, Changes: req.Changes, Reason: req.Reason,
	})
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) memoryBackend(w http.ResponseWriter) (hub.MemoryBackend, bool) {
	mb, ok := s.backend.(hub.MemoryBackend)
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "memory backend unavailable"))
		return nil, false
	}
	return mb, true
}

func (s *Server) handleMemoriesREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	mb, ok := s.memoryBackend(w)
	if !ok {
		return
	}
	q := hub.MemoryQuery{
		Kind: r.URL.Query().Get("kind"), Category: r.URL.Query().Get("category"),
		Scope: r.URL.Query().Get("scope"), Keyword: r.URL.Query().Get("keyword"),
		SystemID: r.URL.Query().Get("system_id"), EntityID: r.URL.Query().Get("entity_id"),
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &q.Limit); err != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid limit"))
			return
		}
	}
	for key, target := range map[string]*bool{
		"include_superseded": &q.IncludeSuperseded,
		"include_expired":    &q.IncludeExpired,
	} {
		switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get(key))) {
		case "1", "true", "yes":
			*target = true
		}
	}
	res, herr := mb.QueryMemories(r.Context(), ident, q)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleMemorySemanticREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	mb, ok := s.memoryBackend(w)
	if !ok {
		return
	}
	var req hub.SemanticMemoryRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := mb.AddSemanticMemory(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleMemoryProceduralREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	mb, ok := s.memoryBackend(w)
	if !ok {
		return
	}
	var req hub.ProceduralMemoryRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := mb.AddProceduralMemory(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleMemoryReviewREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	mb, ok := s.memoryBackend(w)
	if !ok {
		return
	}
	var req hub.MemoryReviewRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := mb.ReviewMemory(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleMemoryCorrectREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	mb, ok := s.memoryBackend(w)
	if !ok {
		return
	}
	var req hub.MemoryCorrectRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := mb.CorrectMemory(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleMemoryFlowREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	mb, ok := s.memoryBackend(w)
	if !ok {
		return
	}
	var req hub.FlowPackageRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := mb.RegisterFlowPackage(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleRegistryREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := s.backend.QueryRegistry(r.Context(), ident)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleCapabilitiesREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	cb, ok := s.backend.(hub.CapabilityBackend)
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "capabilities backend unavailable"))
		return
	}
	filter := hub.CapabilityFilter{Query: r.URL.Query().Get("q"), Type: r.URL.Query().Get("type")}
	res, herr := cb.QueryCapabilities(r.Context(), ident, filter)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleAuditREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil && n > 0 {
			limit = n
		}
	}
	res, herr := s.backend.QueryAudit(r.Context(), ident, limit)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) consoleBackend(w http.ResponseWriter) (hub.ConsoleBackend, bool) {
	cb, ok := s.backend.(hub.ConsoleBackend)
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "console backend unavailable"))
		return nil, false
	}
	return cb, true
}

func (s *Server) handleEventsREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	cb, ok := s.consoleBackend(w)
	if !ok {
		return
	}
	afterSeq := int64(0)
	cursorSet := false
	if v := strings.TrimSpace(r.URL.Query().Get("after_seq")); v != "" {
		n, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid after_seq"))
			return
		}
		afterSeq = n
		cursorSet = true
	}
	if !cursorSet {
		if v := strings.TrimSpace(r.Header.Get("Last-Event-ID")); v != "" {
			n, perr := strconv.ParseInt(v, 10, 64)
			if perr != nil {
				s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid Last-Event-ID"))
				return
			}
			afterSeq = n
		}
	}
	limit := 0
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		n, perr := strconv.Atoi(v)
		if perr != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid limit"))
			return
		}
		limit = n
	}
	res, herr := cb.QueryEvents(r.Context(), ident, afterSeq, limit)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handlePipelineREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	cb, ok := s.consoleBackend(w)
	if !ok {
		return
	}
	res, herr := cb.QueryPipeline(r.Context(), ident)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleReceiptsREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	cb, ok := s.consoleBackend(w)
	if !ok {
		return
	}
	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &limit); err != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid limit"))
			return
		}
	}
	res, herr := cb.QueryReceipts(r.Context(), ident, r.URL.Query().Get("task_id"), limit)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleUnknownREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := s.backend.QueryUnknown(r.Context(), ident)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"unknown_queue": res})
}

func (s *Server) handleResolveUnknownREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var req hub.ResolveUnknownRequest
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := s.backend.ResolveUnknown(r.Context(), ident, req)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleEstopREST(w http.ResponseWriter, r *http.Request, release bool) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var req struct {
		Scope  string `json:"scope"`
		Target string `json:"target"`
		Reason string `json:"reason"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var res hub.EstopResult
	if release {
		res, herr = s.backend.ReleaseEstop(r.Context(), ident, req.Scope, req.Target)
	} else {
		res, herr = s.backend.EngageEstop(r.Context(), ident, req.Scope, req.Target, req.Reason)
	}
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetEstopREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	res, herr := s.backend.GetEstop(r.Context(), ident)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"estop": res})
}

func (s *Server) handleTakeoverREST(w http.ResponseWriter, r *http.Request, release bool) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var req struct {
		Scope  string `json:"scope"`
		Target string `json:"target"`
		Reason string `json:"reason"`
	}
	if herr := decodeJSONBody(w, r, s.maxMsg, &req); herr != nil {
		s.writeHubError(w, herr)
		return
	}
	var res hub.TakeoverResult
	if release {
		res, herr = s.backend.ReleaseTakeover(r.Context(), ident, req.Scope, req.Target)
	} else {
		res, herr = s.backend.RequestTakeover(r.Context(), ident, req.Scope, req.Target, req.Reason)
	}
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, res)
}

func (s *Server) handleListTakeoverREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	list, herr := s.backend.ListTakeovers(r.Context(), ident)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"takeovers": list})
}

func (s *Server) handleTopologyREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	type topologySession struct {
		Ref         string   `json:"ref"`
		Subject     string   `json:"subject"`
		DeptID      string   `json:"dept_id"`
		ClientID    string   `json:"client_id"`
		ClientType  string   `json:"client_type"`
		Roles       []string `json:"roles"`
		CreatedAtMs int64    `json:"created_at_ms"`
		LastSeenMs  int64    `json:"last_seen_ms"`
		Topics      int      `json:"topics"`
	}
	priv := hasPrivilege(ident.Roles)
	nowMs := s.nowMs()
	sessions := make([]topologySession, 0, 8)
	total := 0
	for _, sess := range s.store.ListSessions() {
		if sess == nil {
			continue
		}
		if !priv && sess.Identity.Subject != ident.Subject {
			continue
		}
		if sess.ExpiresAtMs > 0 && sess.ExpiresAtMs < nowMs {
			continue
		}
		total++
		ref := sess.ID
		if len(ref) > 10 {
			ref = ref[:10]
		}
		roles := append([]string{}, sess.Identity.Roles...)
		topics := 0
		for _, sub := range sess.ListSubscriptions() {
			topics += len(sub.Topics)
		}
		sessions = append(sessions, topologySession{
			Ref: ref, Subject: sess.Identity.Subject, DeptID: sess.Identity.DeptID,
			ClientID: sess.ClientID, ClientType: sess.ClientType, Roles: roles,
			CreatedAtMs: sess.CreatedAtMs, LastSeenMs: sess.LastSeenMs, Topics: topics,
		})
	}
	for i := 1; i < len(sessions); i++ {
		for j := i; j > 0 && sessions[j].LastSeenMs > sessions[j-1].LastSeenMs; j-- {
			sessions[j], sessions[j-1] = sessions[j-1], sessions[j]
		}
	}
	if len(sessions) > 8 {
		sessions = sessions[:8]
	}
	s.serveJSON(w, http.StatusOK, map[string]any{"sessions": sessions, "total": total})
}

func (s *Server) findSessionForIdentity(ident hub.Identity, sessionID string) (*Session, bool) {
	if sessionID != "" {
		sess, ok := s.store.GetSession(sessionID)
		if ok && sess.Identity.Subject == ident.Subject {
			return sess, true
		}
	}
	var latest *Session
	for _, sess := range s.store.ListSessions() {
		if sess.Identity.Subject != ident.Subject {
			continue
		}
		if latest == nil || sess.CreatedAtMs > latest.CreatedAtMs {
			latest = sess
		}
	}
	return latest, latest != nil
}

func (s *Server) handleNotificationsREST(w http.ResponseWriter, r *http.Request) {
	ident, herr := s.authenticateHTTP(r)
	if herr != nil {
		s.writeHubError(w, herr)
		return
	}
	sess, ok := s.findSessionForIdentity(ident, r.URL.Query().Get("session_id"))
	if !ok {
		s.writeHubError(w, hub.NewError(hub.CodeNotFound, "session not found"))
		return
	}
	since := int64(0)
	if v := strings.TrimSpace(r.URL.Query().Get("since_seq")); v != "" {
		n, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid since_seq"))
			return
		}
		since = n
	} else if v := strings.TrimSpace(r.URL.Query().Get("after_seq")); v != "" {
		n, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid after_seq"))
			return
		}
		since = n
	} else if v := strings.TrimSpace(r.Header.Get("Last-Event-ID")); v != "" {
		n, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil {
			s.writeHubError(w, hub.NewError(hub.CodeUnsupportedType, "invalid Last-Event-ID"))
			return
		}
		since = n
	}
	events, latest := sess.ReadPull(since, 200)
	s.serveJSON(w, http.StatusOK, map[string]any{"events": events, "next_seq": latest, "latest_seq": latest})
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

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := UpgradeWS(w, r, s.maxMsg)
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	first, err := conn.ReadText()
	if err != nil {
		var tooLarge *ErrWSMessageTooLarge
		if errors.As(err, &tooLarge) {
			env := Envelope{V: ProtocolVersion, ID: "msg-" + uuid.NewString(), Type: TypeError, TsMs: s.nowMs()}
			out := EnvelopeError(env, hub.NewError(hub.CodePayloadTooLarge, "message too large"), "", "")
			if raw, merr := MarshalEnvelope(out); merr == nil {
				_ = conn.WriteText(raw)
			}
			_ = conn.WriteClose(1009, "message too large")
		}
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	var env Envelope
	if err := json.Unmarshal(first, &env); err != nil {
		s.wsSendFatal(conn, Envelope{ID: "msg-" + uuid.NewString()}, hub.NewError(hub.CodeUnsupportedType, "invalid JSON frame: "+err.Error()))
		return
	}
	if env.V != ProtocolVersion || env.Type != TypeClientHello {
		s.wsSendFatal(conn, env, hub.NewError(hub.CodeAuthInvalid, "first frame must be client.hello"))
		return
	}
	session, herr := s.authenticateHello(conn, r, env)
	if herr != nil {
		s.wsSendFatal(conn, env, herr)
		return
	}
	defer s.store.DeleteSession(session.ID)
	go s.sessionWriter(session, conn)
	s.sessionReadLoop(session, conn)
}

func (s *Server) wsSendFatal(conn *WSConn, env Envelope, herr *hub.HubError) {
	status := hubErrorStatus(herr)
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		code := ""
		if herr != nil {
			code = herr.Code
		}
		if code == "" {
			if status == http.StatusUnauthorized {
				code = hub.CodeAuthInvalid
			} else {
				code = hub.CodeForbidden
			}
		}
		s.recordWSAuthDenial(hub.Identity{}, env.Type, code, env.TraceID)
	}
	out := EnvelopeError(env, herr, "", env.TraceID)
	if raw, err := MarshalEnvelope(out); err == nil {
		_ = conn.WriteText(raw)
	}
	_ = conn.WriteClose(4401, herr.Code)
}

func (s *Server) authenticateHello(conn *WSConn, r *http.Request, env Envelope) (*Session, *hub.HubError) {
	var payload HelloPayload
	if err := DecodePayload(env, &payload); err != nil {
		return nil, hub.NewError(hub.CodeUnsupportedType, err.Error())
	}
	if strings.TrimSpace(payload.ClientID) == "" {
		return nil, hub.NewError(hub.CodeUnsupportedType, "client_id is required")
	}
	if !validClientType(payload.ClientType) {
		return nil, hub.Errorf(hub.CodeUnsupportedType, "unknown client_type %q", payload.ClientType)
	}
	token := strings.TrimSpace(payload.IdPToken)
	if token == "" {
		authz := r.Header.Get("Authorization")
		if strings.HasPrefix(strings.ToLower(authz), "bearer ") {
			token = strings.TrimSpace(authz[len("Bearer "):])
		}
	}
	ident, herr := s.backend.AuthenticateToken(token)
	if herr != nil {
		if herr.Code == "" || herr.Code == hub.CodeAuthInvalid {
			herr.Code = hub.CodeAuthInvalid
		}
		return nil, herr
	}
	ident.ClientID = payload.ClientID
	caps, degs, limit := Negotiate(payload.Capabilities, s.maxMsg)
	sessID := "sess-" + uuid.NewString()
	sess := &Session{
		ID: sessID, Identity: ident, ClientID: payload.ClientID, ClientType: payload.ClientType,
		Locale: payload.Locale, Caps: caps, TraceID: env.TraceID,
		CreatedAtMs: s.nowMs(), LastSeenMs: s.nowMs(), ExpiresAtMs: s.nowMs() + s.store.TTLMs(),
		Subscriptions: map[string]Subscription{}, PushAvailable: caps.Push, Out: make(chan []byte, 256),
	}
	serverCaps := Capabilities{
		Streaming: true, ApprovalUI: true, RichMedia: true, Push: true, Async: true, MaxMessageBytes: s.maxMsg,
	}
	welcome := WelcomePayload{
		SessionID: sessID, ServerTimeMs: s.nowMs(), Capabilities: caps, ServerCapabilities: serverCaps,
		Limits:       Limits{MaxMessageBytes: limit, MaxSubscriptions: s.maxSubs, MaxPullEvents: 200, HeartbeatIntervalMs: 0, RateLimitPerMinute: 0},
		Degradations: degs,
		Identity: IdentityView{
			Subject: ident.Subject, DeptID: ident.DeptID, Roles: ident.Roles, Scope: ident.Scope,
			MaxSensitivity: ident.MaxSensitivity, JTI: ident.JTI,
		},
	}
	if cb, ok := s.backend.(hub.ConsoleBackend); ok {
		perms := cb.Permissions(ident)
		welcome.Permissions = &perms
	}
	reply, err := NewEnvelope(TypeServerWelcome, sessID, env.TraceID, env.ID, welcome)
	if err != nil {
		return nil, hub.NewError(hub.CodeInternal, err.Error())
	}
	raw, err := MarshalEnvelope(reply)
	if err != nil {
		return nil, hub.NewError(hub.CodeInternal, err.Error())
	}
	if err := conn.WriteText(raw); err != nil {
		return nil, hub.NewError(hub.CodeStreamUnavailable, "write welcome: "+err.Error())
	}
	for _, d := range degs {
		_ = s.backend.RecordDegradation(s.ctx, ident, hub.DegradationRecord{
			Capability: d.Capability, From: d.From, To: d.To, Reason: d.Reason,
			ClientID: payload.ClientID, SessionID: sessID, TraceID: env.TraceID,
		})
	}
	s.store.PutSession(sess)
	return sess, nil
}

func (s *Server) sessionWriter(sess *Session, conn *WSConn) {
	for {
		select {
		case <-s.ctx.Done():
			return
		case msg, ok := <-sess.Out:
			if !ok {
				return
			}
			if err := conn.WriteText(msg); err != nil {
				s.handlePushFailure(sess, "write_failed")
				return
			}
		}
	}
}

func (s *Server) handlePushFailure(sess *Session, reason string) {
	was := sess.MarkPushUnavailable()
	if !was {
		return
	}
	_ = s.backend.RecordDegradation(s.ctx, sess.Identity, hub.DegradationRecord{
		Capability: "push_mode", From: "push", To: "pull", Reason: reason,
		ClientID: sess.ClientID, SessionID: sess.ID, TraceID: sess.TraceID,
	})
}

func (s *Server) deliverToSession(sess *Session, env Envelope, topic string) {
	if sess.PushAvailableState() {
		raw, err := MarshalEnvelope(env)
		if err == nil {
			select {
			case sess.Out <- raw:
				return
			default:
				s.handlePushFailure(sess, "queue_full")
			}
		}
	}
	sess.AppendPull(PullEvent{
		Type: env.Type, Topic: topic, TsMs: env.TsMs, SessionID: sess.ID,
		TraceID: env.TraceID, ReplyTo: env.ReplyTo, Payload: env.Payload,
	})
}

func (s *Server) sessionReadLoop(sess *Session, conn *WSConn) {
	for {
		raw, err := conn.ReadText()
		if err != nil {
			var tooLarge *ErrWSMessageTooLarge
			if errors.As(err, &tooLarge) {
				env := Envelope{V: ProtocolVersion, ID: "msg-" + uuid.NewString(), Type: TypeError, TsMs: s.nowMs(), SessionID: sess.ID}
				out := EnvelopeError(env, hub.NewError(hub.CodePayloadTooLarge, "message exceeds max_message_bytes"), sess.ID, sess.TraceID)
				if b, merr := MarshalEnvelope(out); merr == nil {
					_ = conn.WriteText(b)
				}
				_ = conn.WriteClose(1009, "message too large")
			}
			return
		}
		sess.Touch(s.nowMs(), s.store.TTLMs())
		var env Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			s.replyError(conn, sess, Envelope{ID: "msg-" + uuid.NewString()}, hub.NewError(hub.CodeUnsupportedType, "invalid JSON frame: "+err.Error()))
			_ = conn.WriteClose(1008, "invalid frame")
			return
		}
		if env.V != ProtocolVersion {
			s.replyError(conn, sess, env, hub.Errorf(hub.CodeUnsupportedType, "unsupported envelope version %q", env.V))
			_ = conn.WriteClose(1008, "unsupported version")
			return
		}
		if strings.TrimSpace(env.ID) == "" {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, "envelope id is required"))
			_ = conn.WriteClose(1008, "missing id")
			return
		}
		sess.TraceID = env.TraceID
		s.handleInbound(sess, conn, env)
	}
}

func (s *Server) replyEnvelope(conn *WSConn, sess *Session, req Envelope, typ string, payload any) {
	reply, err := NewEnvelope(typ, sess.ID, req.TraceID, req.ID, payload)
	if err != nil {
		s.replyError(conn, sess, req, hub.NewError(hub.CodeInternal, err.Error()))
		return
	}
	raw, err := MarshalEnvelope(reply)
	if err != nil {
		return
	}
	if err := conn.WriteText(raw); err != nil {
		s.handlePushFailure(sess, "write_failed")
	}
}

func (s *Server) replyError(conn *WSConn, sess *Session, req Envelope, herr *hub.HubError) {
	trace := req.TraceID
	sid := ""
	if sess != nil {
		trace = sess.TraceID
		sid = sess.ID
	}
	status := hubErrorStatus(herr)
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		ident := hub.Identity{}
		if sess != nil {
			ident = sess.Identity
		}
		code := ""
		if herr != nil {
			code = herr.Code
		}
		if code == "" {
			if status == http.StatusUnauthorized {
				code = hub.CodeAuthInvalid
			} else {
				code = hub.CodeForbidden
			}
		}
		s.recordWSAuthDenial(ident, req.Type, code, trace)
	}
	out := EnvelopeError(req, herr, sid, trace)
	raw, err := MarshalEnvelope(out)
	if err != nil {
		return
	}
	if conn != nil {
		if err := conn.WriteText(raw); err != nil && sess != nil {
			s.handlePushFailure(sess, "write_failed")
		}
	}
}

func (s *Server) handleInbound(sess *Session, conn *WSConn, env Envelope) {
	if !InboundTypes[env.Type] {
		s.replyError(conn, sess, env, hub.Errorf(hub.CodeUnsupportedType, "unknown message type %q", env.Type))
		return
	}
	switch env.Type {
	case TypeClientHello:
		s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, "session already established"))
	case TypeIntentSubmit:
		var req hub.IntentRequest
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		if herr := s.validateAttachments(req.Attachments); herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		if req.TraceID == "" {
			req.TraceID = env.TraceID
		}
		res, herr := s.backend.SubmitIntent(s.ctx, sess.Identity, req)
		if herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		s.replyEnvelope(conn, sess, env, TypeTaskAccepted, res)
	case TypeSensoryInput:
		var req hub.SensoryInputRequest
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		res, herr := s.backend.SensoryInput(s.ctx, sess.Identity, req)
		if herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		s.replyEnvelope(conn, sess, env, TypeSensoryAccepted, res)
	case TypeApprovalDecision:
		var req hub.ApprovalDecisionRequest
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		req.TraceID = env.TraceID
		res, herr := s.backend.DecideApproval(s.ctx, sess.Identity, req)
		if herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		s.replyEnvelope(conn, sess, env, TypeApprovalDecided, res)
	case TypeTaskCancel:
		var req struct {
			TaskID string `json:"task_id"`
			Reason string `json:"reason"`
		}
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		res, herr := s.backend.CancelTask(s.ctx, sess.Identity, req.TaskID, req.Reason)
		if herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		s.replyEnvelope(conn, sess, env, TypeTaskCancelAck, res)
	case TypeTakeoverRequest, TypeTakeoverRelease:
		var req struct {
			Scope  string `json:"scope"`
			Target string `json:"target"`
			Reason string `json:"reason"`
		}
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		var res hub.TakeoverResult
		var herr *hub.HubError
		if env.Type == TypeTakeoverRelease {
			res, herr = s.backend.ReleaseTakeover(s.ctx, sess.Identity, req.Scope, req.Target)
		} else {
			res, herr = s.backend.RequestTakeover(s.ctx, sess.Identity, req.Scope, req.Target, req.Reason)
		}
		if herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		s.replyEnvelope(conn, sess, env, TypeTakeoverAccepted, res)
	case TypeEstopEngage, TypeEstopRelease:
		var req struct {
			Scope  string `json:"scope"`
			Target string `json:"target"`
			Reason string `json:"reason"`
		}
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		var res hub.EstopResult
		var herr *hub.HubError
		if env.Type == TypeEstopRelease {
			res, herr = s.backend.ReleaseEstop(s.ctx, sess.Identity, req.Scope, req.Target)
		} else {
			res, herr = s.backend.EngageEstop(s.ctx, sess.Identity, req.Scope, req.Target, req.Reason)
		}
		if herr != nil {
			s.replyError(conn, sess, env, herr)
			return
		}
		s.replyEnvelope(conn, sess, env, TypeEstopAccepted, res)
	case TypeSubscriptionSet:
		var req struct {
			Topics  []string       `json:"topics"`
			Filters map[string]any `json:"filters"`
		}
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		topics := SplitTopics(req.Topics)
		if len(topics) == 0 {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, "topics must contain at least one subscription topic"))
			return
		}
		for _, t := range topics {
			if !ValidTopic(t) {
				s.replyError(conn, sess, env, hub.Errorf(hub.CodeUnsupportedType, "unknown subscription topic %q", t))
				return
			}
		}
		sigRaw, _ := json.Marshal(map[string]any{"topics": topics, "filters": req.Filters})
		sig := string(sigRaw)
		existing := sess.ListSubscriptions()
		subID := ""
		for _, sub := range existing {
			raw, _ := json.Marshal(map[string]any{"topics": sub.Topics, "filters": sub.Filters})
			if string(raw) == sig {
				subID = sub.ID
				break
			}
		}
		if subID == "" {
			if len(existing) >= s.maxSubs {
				s.replyError(conn, sess, env, hub.NewError(hub.CodeSubscriptionLimit, fmt.Sprintf("subscription limit %d reached", s.maxSubs)))
				return
			}
			subID = "sub-" + uuid.NewString()[:12]
			sub := Subscription{ID: subID, Topics: topics, Filters: req.Filters, CreatedAtMs: s.nowMs()}
			_, _ = sess.SetSubscription(sub)
		}
		s.replyEnvelope(conn, sess, env, TypeSubscriptionUpd, map[string]any{
			"subscription_id": subID, "topics": topics, "filters": req.Filters,
		})
	case TypeSubscriptionPull:
		var req struct {
			SinceSeq int64 `json:"since_seq"`
			AfterSeq int64 `json:"after_seq"`
		}
		if err := DecodePayload(env, &req); err != nil {
			s.replyError(conn, sess, env, hub.NewError(hub.CodeUnsupportedType, err.Error()))
			return
		}
		since := req.SinceSeq
		if since == 0 && req.AfterSeq != 0 {
			since = req.AfterSeq
		}
		events, latest := sess.ReadPull(since, 200)
		s.replyEnvelope(conn, sess, env, TypeSubscriptionRes, map[string]any{
			"events": events, "next_seq": latest, "latest_seq": latest,
		})
	}
}

func (s *Server) sessionSubscribed(sess *Session, topic string, ev hub.Event) bool {
	for _, sub := range sess.ListSubscriptions() {
		found := false
		for _, t := range sub.Topics {
			if t == topic {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		if !filterMatches(sub.Filters, ev) {
			continue
		}
		return true
	}
	return false
}

func filterMatches(filters map[string]any, ev hub.Event) bool {
	if len(filters) == 0 {
		return true
	}
	for k, v := range filters {
		switch k {
		case "dept_id":
			if fmt.Sprint(v) != ev.DeptID {
				return false
			}
		case "task_id":
			if fmt.Sprint(v) != ev.TaskID {
				return false
			}
		case "requester":
			if fmt.Sprint(v) != ev.Requester {
				return false
			}
		}
	}
	return true
}

func hasPrivilege(roles []string) bool {
	for _, r := range roles {
		switch r {
		case "*", "platform_ops", "oncall", "security_oncall", "domain_owner":
			return true
		}
	}
	return false
}

func canSeeTopicEvent(ident hub.Identity, ev hub.Event) bool {
	switch ev.Topic {
	case "tasks", "approvals":
		if ident.Subject == ev.Requester {
			return true
		}
		if ev.DeptID != "" && ev.DeptID == ident.DeptID {
			return true
		}
		if hasPrivilege(ident.Roles) {
			return true
		}
		if ev.Topic == "approvals" {
			return false
		}
		return false
	case "audit":
		if ident.Subject == ev.Requester {
			return true
		}
		return hasPrivilege(ident.Roles)
	case "funnel", "situation":
		return true
	case "notices":
		if ident.Subject == ev.Requester {
			return true
		}
		return true
	}
	return false
}

func trimSituationData(data map[string]any) map[string]any {
	return map[string]any{
		"entity_id": data["entity_id"], "last_seen_ms": data["last_seen_ms"],
		"event_count": data["event_count"], "sensitivity": data["sensitivity"], "trimmed": true,
	}
}

func copyMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in)+2)
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (s *Server) dispatchEvent(ev hub.Event) {
	sessions := s.store.ListSessions()
	for _, sess := range sessions {
		ident := sess.Identity
		switch ev.Topic {
		case "tasks":
			if ident.Subject == ev.Requester {
				if !allowedForCeiling(ident.MaxSensitivity, ev.Sensitivity) {
					continue
				}
				typ := TypeTaskProgress
				if terminal, _ := ev.Data["terminal"].(bool); terminal {
					typ = TypeTaskTerminal
				}
				env, err := NewEnvelope(typ, sess.ID, "", "", copyMap(ev.Data))
				if err == nil {
					s.deliverToSession(sess, env, "tasks")
				}
			}
		case "approvals":
			status, _ := ev.Data["status"].(string)
			if status == "pending" && s.backend.ApproverEligible(ident) && ident.Subject != ev.Requester && allowedForCeiling(ident.MaxSensitivity, ev.Sensitivity) {
				payload := copyMap(ev.Data)
				argsDigest, _ := payload["args_digest"].(string)
				expires := int64(0)
				if v, ok := payload["expires_at_ms"].(float64); ok {
					expires = int64(v)
				} else if v, ok := payload["expires_at_ms"].(int64); ok {
					expires = v
				}
				if ticket, terr := s.backend.SignTicket(ev.ApprovalID, argsDigest, expires); terr == nil {
					payload["ticket"] = ticket
					if !sess.Caps.ApprovalUI {
						payload["out_of_band_url"] = s.oobURL(ev.ApprovalID, ticket)
						payload["approval_url"] = payload["out_of_band_url"]
						payload["approval_mode"] = "out_of_band_link"
					}
				}
				env, err := NewEnvelope(TypeApprovalRequest, sess.ID, "", "", payload)
				if err == nil {
					s.deliverToSession(sess, env, "approvals")
				}
			}
		case "notices":
			if s.backend.ApproverEligible(ident) && ident.Subject != ev.Requester && allowedForCeiling(ident.MaxSensitivity, ev.Sensitivity) {
				payload := copyMap(ev.Data)
				if !sess.Caps.ApprovalUI {
					if argsDigest, ok := payload["args_digest"].(string); ok {
						if id, ok2 := payload["approval_id"].(string); ok2 {
							if ticket, terr := s.backend.SignTicket(id, argsDigest, 0); terr == nil {
								payload["out_of_band_url"] = s.oobURL(id, ticket)
								payload["ticket"] = ticket
							}
						}
					}
				}
				env, err := NewEnvelope(TypeNoticeProactive, sess.ID, "", "", payload)
				if err == nil {
					s.deliverToSession(sess, env, "notices")
				}
			}
			continue
		}
		if !s.sessionSubscribed(sess, ev.Topic, ev) {
			continue
		}
		if ev.Topic == "situation" {
			data, ok := situationEventFor(ident, ev)
			if !ok {
				continue
			}
			env, err := NewEnvelope(TypeSubscriptionPush, sess.ID, "", "", map[string]any{
				"topic": ev.Topic, "seq": ev.Seq, "data": data, "sensitivity": ev.Sensitivity,
			})
			if err == nil {
				s.deliverToSession(sess, env, ev.Topic)
			}
			continue
		}
		if !canSeeTopicEvent(ident, ev) {
			continue
		}
		data := ev.Data
		if !allowedForCeiling(ident.MaxSensitivity, ev.Sensitivity) {
			continue
		}
		env, err := NewEnvelope(TypeSubscriptionPush, sess.ID, "", "", map[string]any{
			"topic": ev.Topic, "seq": ev.Seq, "data": data, "sensitivity": ev.Sensitivity,
		})
		if err == nil {
			s.deliverToSession(sess, env, ev.Topic)
		}
	}
}

func situationEventFor(ident hub.Identity, ev hub.Event) (map[string]any, bool) {
	data := ev.Data
	if data == nil {
		data = map[string]any{}
	}
	if structured, ok := data["structured"].(bool); ok && structured {
		hint := map[string]any{"structured": true}
		if rev, ok := data["revision"]; ok {
			hint["revision"] = rev
		}
		return hint, true
	}
	deptID, _ := data["dept_id"].(string)
	deptHash, _ := data["dept_hash"].(string)
	if !eventDeptAllowed(ident.DeptID, deptID, deptHash) {
		return nil, false
	}
	sens, _ := data["sensitivity"].(string)
	if strings.TrimSpace(sens) == "" {
		sens = ev.Sensitivity
	}
	if !allowedForCeiling(ident.MaxSensitivity, sens) {
		return trimSituationData(data), true
	}
	return data, true
}

func eventDeptAllowed(callerDept, deptID, deptHash string) bool {
	plain := strings.TrimSpace(deptID)
	hash := strings.TrimSpace(deptHash)
	callerDept = strings.TrimSpace(callerDept)
	if plain == "" && hash == "" {
		return true
	}
	if plain != "" {
		return callerDept != "" && plain == callerDept
	}
	if callerDept == "" {
		return false
	}
	raw, _ := json.Marshal(callerDept)
	sum := sha256.Sum256(raw)
	return hash == "sha256:"+hex.EncodeToString(sum[:])
}

func allowedForCeiling(ceiling, required string) bool {
	req := strings.ToUpper(strings.TrimSpace(required))
	if req == "" {
		req = "S3"
	}
	reqRank := 3
	switch req {
	case "S0":
		reqRank = 0
	case "S1":
		reqRank = 1
	case "S2":
		reqRank = 2
	case "S3":
		reqRank = 3
	default:
		reqRank = 3
	}
	ceilRank := 0
	switch strings.ToUpper(strings.TrimSpace(ceiling)) {
	case "S0":
		ceilRank = 0
	case "S1":
		ceilRank = 1
	case "S2":
		ceilRank = 2
	case "S3":
		ceilRank = 3
	default:
		ceilRank = 0
	}
	return reqRank <= ceilRank
}
