package northbound

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"agentos/core/hub"
	"agentos/shared/obs"
)

type Options struct {
	Backend                     hub.Backend
	Callback                    hub.CallbackBackend
	MaxMessageBytes             int
	MaxUploadBytes              int
	MaxSubscriptions            int
	SessionTTL                  time.Duration
	BaseURL                     string
	PollInterval                time.Duration
	UploadDir                   string
	Now                         func() time.Time
	ConsoleReadAuditSampleEvery int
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
	callback  hub.CallbackBackend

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

	readAuditMu      sync.Mutex
	readAuditSeen    map[string]uint64
	consoleReadEvery int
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
	if opts.ConsoleReadAuditSampleEvery <= 0 {
		opts.ConsoleReadAuditSampleEvery = defaultConsoleReadAuditEvery
	}
	ctx, cancel := context.WithCancel(context.Background())
	callback := opts.Callback
	if callback == nil {
		if cb, ok := opts.Backend.(hub.CallbackBackend); ok {
			callback = cb
		}
	}
	s := &Server{
		backend: opts.Backend, maxMsg: opts.MaxMessageBytes, maxUpload: opts.MaxUploadBytes,
		maxSubs: opts.MaxSubscriptions, store: NewMemoryStore(opts.SessionTTL), now: opts.Now,
		baseURL: strings.TrimRight(opts.BaseURL, "/"), uploadDir: opts.UploadDir, pollEvery: opts.PollInterval,
		callback: callback, uploads: map[string]UploadRecord{}, ctx: ctx, cancel: cancel,
		readAuditSeen: map[string]uint64{}, consoleReadEvery: opts.ConsoleReadAuditSampleEvery,
	}
	if notifier, ok := callback.(hub.CallbackStatusNotifier); ok {
		notifier.SetCallbackStatusSink(s.onCallbackStatus)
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

type statusWriter struct {
	http.ResponseWriter
	status int
	code   string
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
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
	slot := &requestIdentitySlot{}
	r = r.WithContext(context.WithValue(r.Context(), requestIdentityKey{}, slot))
	if isBridgeGrantAdminPath(r.URL.Path) {
		s.handleBridgeGrantAdmin(sw, r)
	} else {
		s.serveHTTP(sw, r)
	}
	status := sw.status
	s.recordRESTAuthDenial(r, sw, status)
	if slot.ok {
		s.recordRESTRead(r, slot.ident, status, sw.bytes)
	}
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
		if s.routeMemories(w, r, parts) {
			return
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
	case "callbacks":
		if len(parts) == 1 && r.Method == http.MethodGet {
			s.handleCallbacksREST(w, r)
			return
		}
		if len(parts) == 2 && r.Method == http.MethodDelete {
			s.handleDeleteCallbackREST(w, r, parts[1])
			return
		}
	}
	s.writeHubError(w, hub.NewError(hub.CodeNotFound, "route not found: "+path))
}

func (s *Server) routeMemories(w http.ResponseWriter, r *http.Request, parts []string) bool {
	if len(parts) == 1 && r.Method == http.MethodGet {
		s.handleMemoriesREST(w, r)
		return true
	}
	if len(parts) != 2 || r.Method != http.MethodPost {
		return false
	}
	switch parts[1] {
	case "semantic":
		s.handleMemorySemanticREST(w, r)
	case "procedural":
		s.handleMemoryProceduralREST(w, r)
	case "review":
		s.handleMemoryReviewREST(w, r)
	case "correct":
		s.handleMemoryCorrectREST(w, r)
	case "flows":
		s.handleMemoryFlowREST(w, r)
	default:
		return false
	}
	return true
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
