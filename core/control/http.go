package control

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"

	"agentos/core/assets"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/eval"
	"agentos/core/evidence"
	"agentos/core/funnel"
	"agentos/core/gateway"
	"agentos/core/governance"
	"agentos/core/orchestration"
	"agentos/core/pipeline"
	"agentos/core/registry"
	"agentos/core/retention"
	"agentos/core/store"
	"agentos/shared/identity"
	"agentos/shared/obs"
)

type Deps struct {
	Cfg            *config.Config
	GW             *gateway.Gateway
	Gov            *governance.Governance
	Disp           *pipeline.Dispatcher
	State          *orchestration.StateStore
	Orch           *orchestration.Orchestrator
	Audit          *audit.Logger
	Funnel         *funnel.Evaluator
	Reg            *registry.Registry
	Store          *store.Store
	Triggers       *funnel.TriggerEngine
	CancelTask     func(ctx context.Context, taskID, actor, reason string) (string, error)
	SignalBudget   func(ctx context.Context, taskID string, sig orchestration.BudgetSignal) error
	ResolveUnknown func(ctx context.Context, in orchestration.ResolveUnknownInput) (*orchestration.UnknownRecord, error)
	CompensateTask func(ctx context.Context, in orchestration.CompensateTaskInput) (orchestration.CompensateTaskResult, error)
	Cleanup        func(ctx context.Context, dryRun bool) (retention.Stats, error)
	Bridge         BridgeController
	BridgeAdmin    BridgeAdminController
	Evidence       *evidence.Service
}

type Principal struct {
	Subject    string
	Roles      []string
	Method     string
	CertSerial string
}

type ctxKeyPrincipal struct{}

type Server struct {
	d                 Deps
	mux               *http.ServeMux
	tokens            map[string]Principal
	mtlsEnabled       bool
	requireClientCert bool
	roleBindings      map[string][]string
	defaultRoles      []string
	wi                identity.WorkloadIdentity
	tlsConfig         *tls.Config
	gate              *eval.Gate
	assets            *assets.Registry
	runtimePolicyMu   sync.Mutex
}

func New(d Deps) (*Server, error) {
	s := &Server{d: d, mux: http.NewServeMux(), tokens: map[string]Principal{}, roleBindings: map[string][]string{}}
	var sec config.ControlSecurity
	var adminEnv string
	trustDomain := "agentos.local"
	if d.Cfg != nil {
		sec = d.Cfg.Security.Control
		adminEnv = d.Cfg.AdminTokenEnv
		if d.Cfg.Security.Identity.TrustDomain != "" {
			trustDomain = d.Cfg.Security.Identity.TrustDomain
		}
	}
	if adminEnv != "" {
		if v := os.Getenv(adminEnv); v != "" {
			roles := append([]string(nil), sec.TokenRoles...)
			subject := sec.TokenSubject
			if subject == "" {
				subject = "admin"
			}
			s.tokens[v] = Principal{Subject: subject, Roles: roles, Method: "token"}
		}
	}
	for _, tc := range sec.Tokens {
		if tc.Env == "" {
			continue
		}
		v := os.Getenv(tc.Env)
		if v == "" {
			continue
		}
		subject := tc.Subject
		if subject == "" {
			subject = "token"
		}
		roles := append([]string(nil), tc.Roles...)
		if len(roles) == 0 {
			roles = append([]string(nil), sec.TokenRoles...)
		}
		s.tokens[v] = Principal{Subject: subject, Roles: roles, Method: "token"}
	}
	s.mtlsEnabled = sec.MTLS.Enabled
	s.requireClientCert = sec.MTLS.RequireClientCert
	s.defaultRoles = append([]string(nil), sec.MTLS.DefaultRoles...)
	for _, b := range sec.MTLS.RoleBindings {
		if b.Subject != "" {
			s.roleBindings[b.Subject] = append([]string(nil), b.Roles...)
		}
	}
	wi, err := identity.NewWorkloadIdentity(d.Cfg.Security.Identity.Provider, trustDomain)
	if err != nil {
		return nil, err
	}
	s.wi = wi
	if s.mtlsEnabled {
		cert, err := identity.LoadTLSCertificate(sec.MTLS.ServerCertFile, sec.MTLS.ServerKeyFile)
		if err != nil {
			return nil, fmt.Errorf("control: load server certificate: %w", err)
		}
		pool, err := identity.LoadCertPool(sec.MTLS.ClientCAFile)
		if err != nil {
			return nil, fmt.Errorf("control: load client ca: %w", err)
		}
		clientAuth := tls.VerifyClientCertIfGiven
		if s.requireClientCert {
			clientAuth = tls.RequireAndVerifyClientCert
		}
		s.tlsConfig = &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
			ClientAuth:   clientAuth,
			ClientCAs:    pool,
		}
	}
	if len(s.tokens) == 0 && !s.mtlsEnabled {
		return nil, fmt.Errorf("control: admin token env is empty and control mtls is disabled")
	}
	setPath := ""
	modelTiers := map[string]string(nil)
	var budgetLimits config.BudgetConfig
	allowedPermissions := []string(nil)
	maxSensitivity := ""
	assetRoot := ""
	if d.Cfg != nil {
		setPath = d.Cfg.Eval.SetPath
		modelTiers = d.Cfg.Eval.ModelTiers
		budgetLimits = d.Cfg.Eval.BudgetLimits
		allowedPermissions = d.Cfg.Eval.AllowedPermissions
		maxSensitivity = d.Cfg.Eval.MaxSensitivity
		assetRoot = d.Cfg.Assets.ContentRoot
	}
	s.gate = eval.NewGate(eval.GateConfig{
		SetPath: setPath, ModelTiers: modelTiers, BudgetLimits: budgetLimits,
		AllowedPermissions: allowedPermissions, MaxSensitivity: maxSensitivity,
		AssetRoot: assetRoot,
	})
	if d.Store != nil {
		s.assets = assets.NewWithRoot(d.Store, assetRoot)
	}
	s.routes()
	return s, nil
}

func (s *Server) TLSConfig() *tls.Config { return s.tlsConfig }

func remoteIsLoopback(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) authenticate(r *http.Request) (Principal, int, string, string) {
	if tok := r.Header.Get("X-Admin-Token"); tok != "" {
		for val, p := range s.tokens {
			if subtle.ConstantTimeCompare([]byte(tok), []byte(val)) == 1 {
				return p, 0, "", ""
			}
		}
		return Principal{}, http.StatusUnauthorized, identity.CodeControlTokenInvalid, "invalid X-Admin-Token"
	}
	if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 {
		pe, err := s.wi.MapCertificate(r.TLS.PeerCertificates[0])
		if err != nil {
			return Principal{}, http.StatusUnauthorized, identity.CodeAdminMTLSRequired, "invalid client certificate identity: " + err.Error()
		}
		roles := append([]string(nil), pe.Roles...)
		if b, ok := s.roleBindings[pe.ID]; ok {
			roles = append(roles, b...)
		}
		if len(roles) == 0 {
			roles = append(roles, s.defaultRoles...)
		}
		return Principal{Subject: pe.ID, Roles: roles, Method: "mtls", CertSerial: pe.SerialHex}, 0, "", ""
	}
	if s.mtlsEnabled {
		return Principal{}, http.StatusUnauthorized, identity.CodeAdminMTLSRequired, "control plane requires mTLS client certificate"
	}
	return Principal{}, http.StatusUnauthorized, identity.CodeControlTokenInvalid, "missing X-Admin-Token"
}

func principalFrom(r *http.Request) Principal {
	if p, ok := r.Context().Value(ctxKeyPrincipal{}).(Principal); ok {
		return p
	}
	return Principal{}
}

func hasAnyRole(roles []string, want []string) bool {
	for _, have := range roles {
		if have == "*" {
			return true
		}
		for _, w := range want {
			if have == w {
				return true
			}
		}
	}
	return false
}

func (s *Server) requireRoles(w http.ResponseWriter, r *http.Request, roles []string) bool {
	p := principalFrom(r)
	if hasAnyRole(p.Roles, roles) {
		return true
	}
	writeErr(w, http.StatusForbidden, identity.CodeRoleForbidden, fmt.Sprintf("principal %q lacks required role (need one of %s)", p.Subject, strings.Join(roles, ",")))
	return false
}

func (s *Server) rolePolicy() config.RolePolicySecurity {
	if s.d.Cfg == nil {
		return config.RolePolicySecurity{}
	}
	return s.d.Cfg.Security.Control.Roles
}

func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !remoteIsLoopback(r.RemoteAddr) {
			writeErr(w, http.StatusForbidden, identity.CodeRoleForbidden, "control plane is loopback only")
			return
		}
		if r.URL.Path == "/healthz" {
			s.mux.ServeHTTP(w, r)
			return
		}
		p, status, code, msg := s.authenticate(r)
		if status != 0 {
			writeErr(w, status, code, msg)
			return
		}
		ctx := context.WithValue(r.Context(), ctxKeyPrincipal{}, p)
		tc := obs.ExtractTraceparent(r)
		if tc.TraceID == "" {
			tc = obs.TraceContext{TraceID: obs.NewTraceID(), Flags: "01"}
		}
		ctx = obs.ContextWithTrace(ctx, tc)
		if tc.SpanID != "" {
			w.Header().Set("traceparent", obs.FormatTraceparent(tc.TraceID, tc.SpanID))
		}
		w.Header().Set("X-Trace-Id", tc.TraceID)
		s.mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
	s.mux.HandleFunc("GET /api/status", s.handleStatus)
	s.mux.HandleFunc("GET /api/observability", s.handleObservability)
	s.mux.HandleFunc("GET /api/registry", s.handleRegistry)
	s.mux.HandleFunc("GET /api/tasks", s.handleListTasks)
	s.mux.HandleFunc("GET /api/tasks/{id}", s.handleGetTask)
	s.mux.HandleFunc("GET /api/manifest/{task_id}", s.handleGetManifest)
	s.mux.HandleFunc("GET /api/approvals", s.handleListApprovals)
	s.mux.HandleFunc("GET /api/approvals/{id}", s.handleGetApproval)
	s.mux.HandleFunc("POST /api/approvals/{id}/decision", s.handleApprovalDecision)
	s.mux.HandleFunc("POST /api/admin/estop", s.handleEngageEstop)
	s.mux.HandleFunc("POST /api/admin/estop/release", s.handleReleaseEstop)
	s.mux.HandleFunc("GET /api/estop", s.handleGetEstop)
	s.mux.HandleFunc("POST /api/admin/disconnect", s.handleDisconnect)
	s.mux.HandleFunc("POST /api/admin/replay", s.handleReplay)
	s.mux.HandleFunc("POST /api/admin/consumers/{name}/pause", s.handlePause)
	s.mux.HandleFunc("POST /api/admin/consumers/{name}/resume", s.handleResume)
	s.mux.HandleFunc("GET /api/audit", s.handleAudit)
	s.mux.HandleFunc("GET /api/audit/verify", s.handleAuditVerify)
	s.mux.HandleFunc("GET /api/evidence/{id}", s.handleGetEvidence)
	s.mux.HandleFunc("GET /api/situation", s.handleSituation)
	s.mux.HandleFunc("GET /api/unknown", s.handleUnknown)
	s.mux.HandleFunc("POST /api/admin/tasks/{id}/cancel", s.handleCancelTask)
	s.mux.HandleFunc("POST /api/admin/drain", s.handleDrain)
	s.mux.HandleFunc("POST /api/admin/retire", s.handleRetire)
	s.mux.HandleFunc("POST /api/admin/policies/trigger", s.handleTriggerPolicyUpdate)
	s.mux.HandleFunc("POST /api/admin/policies/budget", s.handleBudgetUpdate)
	s.mux.HandleFunc("GET /api/admin/model/profile", s.handleGetModelProfile)
	s.mux.HandleFunc("POST /api/admin/model/profile", s.handleModelProfileUpdate)
	s.mux.HandleFunc("GET /api/admin/assets", s.handleAssetList)
	s.mux.HandleFunc("GET /api/admin/assets/{asset_id}/{version}", s.handleAssetGet)
	s.mux.HandleFunc("POST /api/admin/assets", s.handleAssetRegister)
	s.mux.HandleFunc("POST /api/admin/assets/{asset_id}/{version}/submit", s.handleAssetSubmit)
	s.mux.HandleFunc("POST /api/admin/assets/{asset_id}/{version}/release", s.handleAssetRelease)
	s.mux.HandleFunc("POST /api/admin/tasks/{id}/budget", s.handleTaskBudget)
	s.mux.HandleFunc("POST /api/admin/tasks/{id}/compensate", s.handleTaskCompensate)
	s.mux.HandleFunc("POST /api/admin/unknown/resolve", s.handleResolveUnknown)
	s.mux.HandleFunc("POST /api/admin/retention/cleanup", s.handleRetentionCleanup)
	s.mux.HandleFunc("GET /api/admin/storage/stats", s.handleStorageStats)
	s.mux.HandleFunc("POST /api/admin/audit/archive", s.handleAuditArchive)
	s.mux.HandleFunc("POST /api/admin/audit/flush", s.handleAuditFlush)
	s.mux.HandleFunc("POST /api/admin/certs/revoke", s.handleRevokeCert)
	s.mux.HandleFunc("POST /api/admin/touchpoints/{id}/quarantine", s.handleQuarantine)
	s.mux.HandleFunc("POST /api/admin/touchpoints/{id}/unquarantine", s.handleUnquarantine)
	s.mux.HandleFunc("GET /api/admin/quarantine", s.handleListQuarantine)
	s.mux.HandleFunc("GET /api/admin/bridge", s.handleBridgeStatus)
	s.mux.HandleFunc("GET /api/admin/bridge/identity", s.handleBridgeIdentity)
	s.mux.HandleFunc("GET /api/admin/bridge/peers", s.handleBridgePeerList)
	s.mux.HandleFunc("POST /api/admin/bridge/peers", s.handleBridgePeerAdd)
	s.mux.HandleFunc("GET /api/admin/bridge/peers/{id}", s.handleBridgePeerGet)
	s.mux.HandleFunc("PATCH /api/admin/bridge/peers/{id}", s.handleBridgePeerUpdate)
	s.mux.HandleFunc("DELETE /api/admin/bridge/peers/{id}", s.handleBridgePeerDelete)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/enable", s.handleBridgePeerEnable)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/disable", s.handleBridgePeerDisable)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/quarantine", s.handleBridgeQuarantine)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/unquarantine", s.handleBridgeUnquarantine)
	s.mux.HandleFunc("POST /api/admin/bridge/invitations", s.handleBridgeInviteCreate)
	s.mux.HandleFunc("GET /api/admin/bridge/invitations", s.handleBridgeInviteList)
	s.mux.HandleFunc("GET /api/admin/bridge/requests", s.handleBridgeRequestList)
	s.mux.HandleFunc("POST /api/admin/bridge/requests/{id}/decision", s.handleBridgeRequestDecision)
	s.mux.HandleFunc("POST /api/admin/bridge/join", s.handleBridgeJoinStart)
	s.mux.HandleFunc("GET /api/admin/bridge/join", s.handleBridgeJoinList)
	s.mux.HandleFunc("GET /api/admin/bridge/capability-grants", s.handleBridgeGrantListAll)
	s.mux.HandleFunc("POST /api/admin/bridge/capability-grants/batch-decision", s.handleBridgeGrantBatchDecision)
	s.mux.HandleFunc("GET /api/admin/bridge/peers/{id}/capability-grants", s.handleBridgeGrantListPeer)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/capability-grants", s.handleBridgeGrantCreate)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/capability-grants/import", s.handleBridgeGrantImport)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/capability-manifests/pull", s.handleBridgeManifestPull)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/capability-card/renew", s.handleBridgeCapabilityCardRenew)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/capability-card/refresh", s.handleBridgeCapabilityCardRefresh)
	s.mux.HandleFunc("GET /api/admin/bridge/key-rotation", s.handleBridgeKeyRotationGet)
	s.mux.HandleFunc("POST /api/admin/bridge/key-rotation", s.handleBridgeKeyRotationRequest)
	s.mux.HandleFunc("POST /api/admin/bridge/key-rotation/{rotation_id}/decision", s.handleBridgeKeyRotationDecision)
	s.mux.HandleFunc("PATCH /api/admin/bridge/peers/{id}/capability-grants/{grant_id}", s.handleBridgeGrantUpdate)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/capability-grants/{grant_id}/approve", s.handleBridgeGrantApprove)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/capability-grants/{grant_id}/reject", s.handleBridgeGrantReject)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/capability-grants/{grant_id}/suspend", s.handleBridgeGrantSuspend)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/capability-grants/{grant_id}/resume", s.handleBridgeGrantResume)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/capability-grants/{grant_id}/revoke", s.handleBridgeGrantRevoke)
	s.mux.HandleFunc("POST /api/admin/bridge/peers/{id}/federation-mode", s.handleBridgeGrantMode)
	s.mux.HandleFunc("POST /api/admin/takeover", s.handleTakeover)
	s.mux.HandleFunc("POST /api/admin/takeover/release", s.handleReleaseTakeover)
	s.mux.HandleFunc("GET /api/takeover", s.handleListTakeover)
	s.mux.HandleFunc("POST /api/auth/token", s.handleTokenExchange)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": code, "message": msg})
}

func decodeBody(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(v); err != nil && err.Error() != "EOF" {
		return err
	}
	return nil
}

func readBodyBytes(r *http.Request) ([]byte, error) {
	defer r.Body.Close()
	return io.ReadAll(http.MaxBytesReader(nil, r.Body, 1<<20))
}

func (s *Server) appendControlAudit(r *http.Request, rec audit.Record) {
	if s.d.Audit == nil {
		return
	}
	p := principalFrom(r)
	if rec.RequesterID == "" {
		rec.RequesterID = p.Subject
	}
	rec.Principal = &audit.Principal{UserID: p.Subject, ClientID: p.Method, AgentID: "control"}
	if rec.TraceID == "" {
		rec.TraceID = obs.TraceIDFromContext(r.Context())
	}
	_, _ = s.d.Audit.Append(rec)
}
