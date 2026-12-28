package control

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentos/core/assets"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/eval"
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

type BridgeController interface {
	QuarantinePeer(peerID, actor, reason string) (int, int, error)
	UnquarantinePeer(peerID, actor, reason string) (bool, error)
	Status() map[string]any
}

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

type registryToolView struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	SideEffect  string   `json:"side_effect"`
	Sensitivity string   `json:"sensitivity"`
	Permissions []string `json:"permissions"`
	Idempotent  bool     `json:"idempotent"`
	Rollback    string   `json:"rollback"`
	InputSchema string   `json:"input_schema"`
}

type registrySkillView struct {
	SkillID         string   `json:"skill_id"`
	Name            string   `json:"name"`
	Version         string   `json:"version"`
	Purpose         string   `json:"purpose"`
	System          string   `json:"system"`
	Permissions     []string `json:"permissions"`
	Sensitivity     string   `json:"sensitivity"`
	BoundMCP        string   `json:"bound_mcp_server"`
	BoundTools      []string `json:"bound_tools"`
	Digest          string   `json:"digest"`
	HistoryVersions []string `json:"history_versions"`
}

type registryView struct {
	TouchpointID     string              `json:"touchpoint_id"`
	ManifestVersion  string              `json:"manifest_version"`
	OwnerDept        string              `json:"owner_dept"`
	Scope            string              `json:"scope"`
	Kind             string              `json:"kind,omitempty"`
	Builtin          bool                `json:"builtin"`
	Connected        bool                `json:"connected"`
	Quarantined      bool                `json:"quarantined"`
	QuarantineReason string              `json:"quarantine_reason,omitempty"`
	QuarantinedAtMs  int64               `json:"quarantined_at_ms,omitempty"`
	ConnectionID     string              `json:"connection_id,omitempty"`
	Warnings         []string            `json:"warnings,omitempty"`
	Tools            []registryToolView  `json:"tools"`
	Skills           []registrySkillView `json:"skills"`
	EventSources     []string            `json:"event_sources"`
}

func (s *Server) registryViews() []registryView {
	out := []registryView{}
	for _, info := range s.d.Reg.All() {
		v := registryView{
			TouchpointID: info.TouchpointID, ManifestVersion: info.ManifestVersion,
			OwnerDept: info.OwnerDept, Scope: info.Scope, Kind: info.Kind, Builtin: info.Builtin,
			Connected: info.Connected, Quarantined: info.Quarantined,
			QuarantineReason: info.QuarantineReason, QuarantinedAtMs: info.QuarantinedAtMs,
			ConnectionID: info.ConnectionID, Warnings: info.Warnings,
		}
		for _, t := range info.Manifest.GetTools() {
			v.Tools = append(v.Tools, registryToolView{
				Name: t.Name, Description: t.Description, SideEffect: t.SideEffect.String(),
				Sensitivity: t.Sensitivity, Permissions: t.Permissions, Idempotent: t.Idempotent,
				Rollback: t.Rollback, InputSchema: t.InputSchema,
			})
		}
		sort.Slice(v.Tools, func(i, j int) bool { return v.Tools[i].Name < v.Tools[j].Name })
		for _, sk := range info.Skills {
			v.Skills = append(v.Skills, registrySkillView{
				SkillID: sk.SkillId, Name: sk.Name, Version: sk.Version, Purpose: sk.Purpose,
				System: sk.System, Permissions: sk.Permissions, Sensitivity: sk.Sensitivity,
				BoundMCP: sk.BoundMcpServer, BoundTools: sk.BoundTools, Digest: sk.Digest,
				HistoryVersions: sk.HistoryVersions,
			})
		}
		for _, es := range info.EventSources {
			v.EventSources = append(v.EventSources, es.Source)
		}
		out = append(out, v)
	}
	return out
}

func (s *Server) handleRegistry(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"touchpoints": s.registryViews()})
}

func (s *Server) handleObservability(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, obs.Default().Snapshot())
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	gwStatus := s.d.GW.Status()
	estop, _ := s.d.Gov.EstopState()
	lastSeq, _ := s.d.Store.LastEventSeq()
	dedupCount, _ := s.d.Store.DedupCount()
	unknown, _ := s.d.State.ListUnknown()
	tasks, _ := s.d.State.ListTasks()
	byStatus := map[string]int{}
	for _, t := range tasks {
		byStatus[t.Status]++
	}
	funnelSnap := s.d.Funnel.Snapshot()
	resp := map[string]any{
		"core_id":          s.d.Cfg.CoreID,
		"cold_start":       gwStatus.ColdStart,
		"gateway":          gwStatus,
		"estop":            estop,
		"funnel":           funnelSnap,
		"consumer_cursors": s.d.Disp.Cursors(),
		"backlog":          s.d.Disp.Backlog(),
		"credit":           gwStatus.Credit,
		"credit_action":    gwStatus.CreditAction,
		"last_event_seq":   lastSeq,
		"dedup_count":      dedupCount,
		"tasks": map[string]any{
			"total":     len(tasks),
			"by_status": byStatus,
		},
		"registry":      s.registryViews(),
		"unknown_queue": unknown,
	}
	if s.d.Bridge != nil {
		resp["bridge"] = s.d.Bridge.Status()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	tasks, err := s.d.State.ListTasks()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if tasks == nil {
		tasks = []*orchestration.TaskState{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, ok, err := s.d.State.GetTask(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "task not found")
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleGetManifest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("task_id")
	t, ok, err := s.d.State.GetTask(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if !ok || t.Manifest == nil {
		writeErr(w, http.StatusNotFound, "not_found", "manifest not found")
		return
	}
	writeJSON(w, http.StatusOK, t.Manifest)
}

func (s *Server) handleSituation(w http.ResponseWriter, r *http.Request) {
	items := map[string]json.RawMessage{}
	err := s.d.Store.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BSituation)).ForEach(func(k, v []byte) error {
			items[string(k)] = append(json.RawMessage(nil), v...)
			return nil
		})
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"situation": items})
}

func (s *Server) handleUnknown(w http.ResponseWriter, r *http.Request) {
	recs, err := s.d.State.ListUnknown()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if recs == nil {
		recs = []*orchestration.UnknownRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"unknown_queue": recs})
}

func (s *Server) handleListApprovals(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	list, err := s.d.Gov.ListApprovals(status)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []*governance.ApprovalRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"approvals": list})
}

func (s *Server) handleGetApproval(w http.ResponseWriter, r *http.Request) {
	rec, ok, err := s.d.Gov.GetApproval(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "approval not found")
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) resolveApproverIdentity(r *http.Request, bodyApprover string) (governance.ApproverIdentity, int, string, string) {
	if authz := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		raw := strings.TrimSpace(authz[len("Bearer "):])
		claims, err := s.d.Gov.Identity().VerifyControlToken(raw)
		if err != nil {
			return governance.ApproverIdentity{}, http.StatusUnauthorized, identity.CodeControlTokenInvalid, "invalid IdP bearer token: " + err.Error()
		}
		if bodyApprover != "" && bodyApprover != claims.Subject {
			return governance.ApproverIdentity{}, http.StatusForbidden, "approval_error", "approver does not match IdP token subject"
		}
		chain := claims.EffectiveActChain()
		if len(chain) == 0 {
			chain = []string{claims.Subject}
		}
		if chain[len(chain)-1] != identity.CoreActor {
			chain = append(chain, identity.CoreActor)
		}
		return governance.ApproverIdentity{
			Subject: claims.Subject, Roles: append([]string(nil), claims.Roles...), DeptID: claims.DeptID,
			TokenID: claims.JTI, ActChain: chain, Source: "idp",
		}, 0, "", ""
	}
	p := principalFrom(r)
	if bodyApprover != "" && bodyApprover != p.Subject {
		return governance.ApproverIdentity{}, http.StatusForbidden, "approval_error", "approver must match authenticated principal or present an IdP bearer token"
	}
	return governance.ApproverIdentity{Subject: p.Subject, Roles: append([]string(nil), p.Roles...), Source: p.Method}, 0, "", ""
}

func (s *Server) handleApprovalDecision(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Decision string `json:"decision"`
		Approver string `json:"approver"`
		Comment  string `json:"comment"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	ident, status, code, msg := s.resolveApproverIdentity(r, req.Approver)
	if status != 0 {
		writeErr(w, status, code, msg)
		return
	}
	rec, cred, final, err := s.d.Gov.DecideApprovalAs(id, req.Decision, ident, req.Comment)
	if err != nil {
		msg := err.Error()
		status := http.StatusBadRequest
		switch {
		case strings.Contains(msg, "not found"):
			status = http.StatusNotFound
		case strings.Contains(msg, "not in the allowed"), strings.Contains(msg, "cannot approve"), strings.Contains(msg, "lacks approver role"), strings.Contains(msg, "quarantined"):
			status = http.StatusForbidden
		case strings.Contains(msg, "not pending"), strings.Contains(msg, "expired"), strings.Contains(msg, "already approved"):
			status = http.StatusConflict
		}

		if rec != nil {
			writeJSON(w, status, map[string]any{"error": "approval_error", "message": msg, "approval": rec})
			return
		}
		writeErr(w, status, "approval_error", msg)
		return
	}
	resp := map[string]any{"approval": rec, "final": final}
	if final && s.d.Orch != nil {
		sig := orchestration.ApprovalSignal{
			ApprovalID: rec.ApprovalID,
			Decision:   rec.Status,
			Approvers:  rec.Approvers,
			ArgsDigest: rec.ArgsDigest,
		}
		if rec.Status == governance.ApprovalApproved {
			sig.Decision = "approved"
			if cred == nil {
				c, err := rec.CredentialPB()
				if err == nil {
					cred = c
				}
			}
			if cred != nil {
				raw, err := store.MarshalProto(cred)
				if err == nil {
					sig.CredentialJSON = raw
				}
			}
		} else {
			sig.Decision = "rejected"
		}
		if err := s.d.Orch.SignalApproval(r.Context(), rec.TaskID, sig); err != nil {
			resp["signal_error"] = err.Error()
		} else {
			resp["signaled"] = true
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) estopRoles(scope string) []string {
	rp := s.rolePolicy()
	if scope == "global" {
		return rp.EstopGlobal
	}
	return rp.EstopLocal
}

func (s *Server) handleEngageEstop(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scope  string `json:"scope"`
		Target string `json:"target"`
		Actor  string `json:"actor"`
		Reason string `json:"reason"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Scope != "global" && req.Scope != "touchpoint" && req.Scope != "task" {
		writeErr(w, http.StatusBadRequest, "estop_error", fmt.Sprintf("invalid estop scope %q", req.Scope))
		return
	}
	if !s.requireRoles(w, r, s.estopRoles(req.Scope)) {
		return
	}
	if err := config.ValidateCredential(req.Reason); err != nil {
		writeErr(w, http.StatusBadRequest, "estop_error", "estop reason rejected by content policy: "+err.Error())
		return
	}
	actor := principalFrom(r).Subject
	if err := s.d.Gov.EngageEstop(req.Scope, req.Target, actor, req.Reason); err != nil {
		writeErr(w, http.StatusBadRequest, "estop_error", err.Error())
		return
	}
	signaled := 0
	if s.d.Orch != nil {
		signaled = s.d.Orch.NotifyEstop(r.Context(), req.Scope, req.Target, req.Reason)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "signaled_tasks": signaled, "actor": actor})
}

func (s *Server) handleReleaseEstop(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Scope  string `json:"scope"`
		Target string `json:"target"`
		Actor  string `json:"actor"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Scope != "global" && req.Scope != "touchpoint" && req.Scope != "task" {
		writeErr(w, http.StatusBadRequest, "estop_error", fmt.Sprintf("invalid estop scope %q", req.Scope))
		return
	}
	if !s.requireRoles(w, r, s.estopRoles(req.Scope)) {
		return
	}
	actor := principalFrom(r).Subject
	if err := s.d.Gov.ReleaseEstop(req.Scope, req.Target, actor); err != nil {
		writeErr(w, http.StatusBadRequest, "estop_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "actor": actor})
}

func (s *Server) handleGetEstop(w http.ResponseWriter, r *http.Request) {
	recs, err := s.d.Gov.EstopState()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if recs == nil {
		recs = []governance.EstopRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"estop": recs})
}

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

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	recs, err := s.d.Audit.List(limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	verify, _ := s.d.Audit.Verify()
	writeJSON(w, http.StatusOK, map[string]any{"records": recs, "count": len(recs), "chain": verify})
}

func (s *Server) handleAuditVerify(w http.ResponseWriter, r *http.Request) {
	res, err := s.d.Audit.Verify()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	id := r.PathValue("id")
	var req struct {
		Actor  string `json:"actor"`
		Reason string `json:"reason"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := config.ValidateCredential(req.Reason); err != nil {
		writeErr(w, http.StatusBadRequest, "cancel_failed", "cancel reason rejected by content policy: "+err.Error())
		return
	}
	if s.d.CancelTask == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "cancel task unavailable")
		return
	}
	status, err := s.d.CancelTask(r.Context(), id, principalFrom(r).Subject, req.Reason)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeErr(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		writeErr(w, http.StatusBadRequest, "cancel_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task_id": id, "status": status})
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

type evalGateSummary struct {
	Allowed             bool     `json:"allowed"`
	Reason              string   `json:"reason"`
	ReportID            string   `json:"report_id,omitempty"`
	CandidateDigest     string   `json:"candidate_digest,omitempty"`
	ModelTier           string   `json:"model_tier,omitempty"`
	SetID               string   `json:"set_id,omitempty"`
	SetVersion          string   `json:"set_version,omitempty"`
	Cases               int      `json:"cases"`
	Passed              int      `json:"passed"`
	Failed              int      `json:"failed"`
	PassRate            float64  `json:"pass_rate"`
	ZeroToleranceFailed int      `json:"zero_tolerance_failed"`
	Violations          []string `json:"violations,omitempty"`
	DecidedAtMs         int64    `json:"decided_at_ms"`
}

func summarizeGate(dec eval.ReleaseDecision) evalGateSummary {
	reportID := dec.ReportID
	if reportID == "" {
		reportID = dec.Report.ReportID
	}
	violations := append([]string(nil), dec.Violations...)
	return evalGateSummary{
		Allowed: dec.Allowed, Reason: dec.Reason, ReportID: reportID,
		CandidateDigest: dec.CandidateDigest, ModelTier: dec.ModelTier,
		SetID: dec.Report.SetID, SetVersion: dec.Report.Version,
		Cases: dec.Report.Total, Passed: dec.Report.Passed, Failed: dec.Report.Failed,
		PassRate: dec.PassRate, ZeroToleranceFailed: dec.ZeroToleranceFailed,
		Violations: violations, DecidedAtMs: dec.DecidedAtMs,
	}
}

func (g evalGateSummary) detail() string {
	out := fmt.Sprintf("eval_report_id=%s eval_set=%s@%s eval_cases=%d eval_passed=%d eval_failed=%d eval_pass_rate=%.4f zero_tolerance_failed=%d gate_reason=%s",
		g.ReportID, g.SetID, g.SetVersion, g.Cases, g.Passed, g.Failed, g.PassRate, g.ZeroToleranceFailed, g.Reason)
	if g.CandidateDigest != "" {
		out += " eval_candidate_digest=" + g.CandidateDigest
	}
	if g.ModelTier != "" {
		out += " model_tier=" + g.ModelTier
	}
	if len(g.Violations) > 0 {
		out += " violations=" + strings.Join(g.Violations, " | ")
	}
	return out
}

func (s *Server) evaluateGate(ctx context.Context, change eval.ReleaseChange) (eval.ReleaseDecision, error) {
	if s.gate == nil {
		return eval.ReleaseDecision{
			Kind: change.Kind, Allowed: false, Reason: "eval_set_unavailable",
			Violations: []string{"eval gate is not configured"}, DecidedAtMs: time.Now().UnixMilli(),
		}, eval.ErrReleaseRejected
	}
	return s.gate.Evaluate(ctx, change)
}

func writeGateRejected(w http.ResponseWriter, dec eval.ReleaseDecision, extra map[string]any) {
	summary := summarizeGate(dec)
	msg := "release gate rejected: " + dec.Reason
	if len(summary.Violations) > 0 {
		msg += " (" + strings.Join(summary.Violations, "; ") + ")"
	}
	body := map[string]any{
		"error": "eval_gate_rejected", "message": msg, "gate": summary, "violations": summary.Violations,
	}
	for k, v := range extra {
		body[k] = v
	}
	writeJSON(w, http.StatusConflict, body)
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

func (s *Server) handleTriggerPolicyUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	var tr config.TriggerConfig
	rawBody, err := readBodyBytes(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if len(strings.TrimSpace(string(rawBody))) > 0 {
		if err := json.Unmarshal(rawBody, &tr); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}
	budgetProvided := false
	wakeupLimitProvided := false
	if len(strings.TrimSpace(string(rawBody))) > 0 {
		var top map[string]json.RawMessage
		if err := json.Unmarshal(rawBody, &top); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		_, budgetProvided = top["budget"]
		_, wakeupLimitProvided = top["wakeup_total_limit"]
	}
	if tr.TriggerID == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "trigger_id is required")
		return
	}
	if err := funnel.ValidateTriggerConfig(tr); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if tr.PolicyVersion == "" {
		tr.PolicyVersion = "trigger-dynamic-v1"
	}
	if tr.MaxSensitivity == "" {
		tr.MaxSensitivity = "S1"
	}
	if !budgetProvided {
		inherited := false
		if s.d.Triggers != nil {
			if cur, ok := s.d.Triggers.Get(tr.TriggerID); ok {
				tr.Budget = cur.Budget
				inherited = true
			}
		}
		if !inherited && s.d.Cfg != nil {
			tr.Budget = s.d.Cfg.Budgets.Default
		}
		if s.d.Cfg != nil {
			def := s.d.Cfg.Budgets.Default
			if tr.Budget.MaxToolCalls == 0 {
				tr.Budget.MaxToolCalls = def.MaxToolCalls
			}
			if tr.Budget.MaxWallTimeMs == 0 {
				tr.Budget.MaxWallTimeMs = def.MaxWallTimeMs
			}
			if tr.Budget.MaxTokens == 0 {
				tr.Budget.MaxTokens = def.MaxTokens
			}
			if tr.Budget.MaxCostUsd == 0 {
				tr.Budget.MaxCostUsd = def.MaxCostUsd
			}
			if tr.Budget.MaxWakeups == 0 {
				tr.Budget.MaxWakeups = def.MaxWakeups
			}
		}
	}
	if !wakeupLimitProvided {
		if !budgetProvided && s.d.Triggers != nil {
			if cur, ok := s.d.Triggers.Get(tr.TriggerID); ok && cur.WakeupTotalLimit != nil {
				v := *cur.WakeupTotalLimit
				tr.WakeupTotalLimit = &v
			}
		}
		tr.ApplyWakeupTotalLimitDefault()
	}
	if tr.WakeupQuotaPerMin == 0 {
		tr.WakeupQuotaPerMin = s.d.Cfg.Budgets.WakeupQuotaPerMin
	}
	if strings.TrimSpace(tr.WakeupExhaustedMode) == "" {
		tr.WakeupExhaustedMode = "stop"
		if s.d.Triggers != nil {
			if cur, ok := s.d.Triggers.Get(tr.TriggerID); ok && strings.TrimSpace(cur.WakeupExhaustedMode) != "" {
				tr.WakeupExhaustedMode = cur.WakeupExhaustedMode
			}
		}
	}
	if strings.TrimSpace(tr.ModelTier) == "" {
		if s.d.Triggers != nil {
			if cur, ok := s.d.Triggers.Get(tr.TriggerID); ok && strings.TrimSpace(cur.ModelTier) != "" {
				tr.ModelTier = cur.ModelTier
			}
		}
		if strings.TrimSpace(tr.ModelTier) == "" {
			tr.ModelTier = "mock"
		}
	}
	actor := principalFrom(r).Subject
	baseDetail := fmt.Sprintf("trigger=%s enabled=%s local_prefilter=%s model_tier=%s max_tool_calls=%d max_wall_time_ms=%d max_tokens=%d max_cost_usd=%g max_wakeups=%d wakeup_total_limit=%d",
		tr.TriggerID, strconv.FormatBool(tr.Enabled), strconv.FormatBool(tr.LocalPrefilter), tr.ModelTier,
		tr.Budget.MaxToolCalls, tr.Budget.MaxWallTimeMs, tr.Budget.MaxTokens, tr.Budget.MaxCostUsd, tr.Budget.MaxWakeups, tr.EffectiveWakeupTotalLimit())
	rules := config.PolicyRulesConfig{}
	if tr.PolicyRules != nil {
		rules = *tr.PolicyRules
	}
	policyCandidate := eval.PolicyCandidate{
		Enabled: tr.Enabled, Permissions: append([]string(nil), tr.RequesterScope...),
		MaxSensitivity: tr.MaxSensitivity, ModelTier: tr.ModelTier,
		Budget: &tr.Budget, Rules: rules,
	}
	triggerContent, err := json.Marshal(tr)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	decision, gateErr := s.evaluateGate(r.Context(), eval.ReleaseChange{
		Kind: "policy", AssetID: tr.TriggerID, AssetType: "trigger_policy",
		Version: tr.PolicyVersion, PolicyVersion: tr.PolicyVersion, Actor: actor,
		ModelTier: tr.ModelTier, Policy: &policyCandidate, TriggerContent: triggerContent,
	})
	summary := summarizeGate(decision)
	if gateErr != nil || !decision.Allowed {
		s.appendControlAudit(r, audit.Record{
			EventType: audit.TypeAdmin, RequesterID: actor, PolicyIDVersion: tr.PolicyVersion,
			Decision: "policy_update_rejected", Detail: baseDetail + " " + summary.detail(),
		})
		writeGateRejected(w, decision, nil)
		return
	}
	if s.d.Triggers != nil {
		if err := s.d.Triggers.Upsert(tr); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}
	if err := s.persistTriggerPolicy(tr); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	pushed := s.d.GW.PushTriggerPolicyUpdate("", tr)
	s.appendControlAudit(r, audit.Record{
		EventType: audit.TypeAdmin, RequesterID: actor, PolicyIDVersion: tr.PolicyVersion,
		Decision: "policy_update", Detail: baseDetail + " " + summary.detail(),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "trigger_id": tr.TriggerID, "policy_version": tr.PolicyVersion,
		"pushed": pushed, "eval": summary,
	})
}

func (s *Server) handleBudgetUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	var req struct {
		TouchpointID  string              `json:"touchpoint_id"`
		PolicyVersion string              `json:"policy_version"`
		Budget        config.BudgetConfig `json:"budget"`
		EffectiveAtMs int64               `json:"effective_at_ms"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.PolicyVersion == "" {
		req.PolicyVersion = "budget-dynamic-v1"
	}
	actor := principalFrom(r).Subject
	assetID := req.TouchpointID
	if assetID == "" {
		assetID = "all-touchpoints"
	}
	baseDetail := fmt.Sprintf("max_tool_calls=%d max_wall_time_ms=%d max_tokens=%d max_cost_usd=%g max_wakeups=%d",
		req.Budget.MaxToolCalls, req.Budget.MaxWallTimeMs, req.Budget.MaxTokens, req.Budget.MaxCostUsd, req.Budget.MaxWakeups)
	budgetCandidate := req.Budget
	decision, gateErr := s.evaluateGate(r.Context(), eval.ReleaseChange{
		Kind: "budget", AssetID: assetID, AssetType: "budget_policy",
		Version: req.PolicyVersion, PolicyVersion: req.PolicyVersion, Actor: actor,
		Budget: &budgetCandidate,
	})
	summary := summarizeGate(decision)
	if gateErr != nil || !decision.Allowed {
		s.appendControlAudit(r, audit.Record{
			EventType: audit.TypeAdmin, RequesterID: actor, TouchpointID: req.TouchpointID,
			PolicyIDVersion: req.PolicyVersion, Decision: "budget_update_rejected",
			Detail: baseDetail + " " + summary.detail(),
		})
		writeGateRejected(w, decision, nil)
		return
	}
	if err := s.persistBudgetPolicy(config.RuntimeBudgetPolicy{
		TouchpointID: strings.TrimSpace(req.TouchpointID), PolicyVersion: req.PolicyVersion,
		Budget: req.Budget, EffectiveAtMs: req.EffectiveAtMs,
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	pushed := s.d.GW.PushBudgetUpdate(req.TouchpointID, req.PolicyVersion, req.Budget, req.EffectiveAtMs)
	s.appendControlAudit(r, audit.Record{
		EventType: audit.TypeAdmin, RequesterID: actor, TouchpointID: req.TouchpointID,
		PolicyIDVersion: req.PolicyVersion, Decision: "budget_update",
		Detail: baseDetail + " " + summary.detail(),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "policy_version": req.PolicyVersion, "pushed": pushed, "eval": summary,
	})
}

func validModelToken(v string) bool {
	if len(v) == 0 || len(v) > 128 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-' || c == ':' || c == '/' {
			continue
		}
		return false
	}
	return true
}

func (s *Server) runtimeModelValues() (string, string, bool, bool) {
	profile := ""
	profileOverridden := false
	tier := ""
	tierOverridden := false
	if s.d.State != nil {
		if v, ok, err := s.d.State.GetKVValue(orchestration.KVModelProfile); err == nil && ok && strings.TrimSpace(v) != "" {
			profile = strings.TrimSpace(v)
			profileOverridden = true
		}
		if v, ok, err := s.d.State.GetKVValue(orchestration.KVModelTier); err == nil && ok && strings.TrimSpace(v) != "" {
			tier = strings.TrimSpace(v)
			tierOverridden = true
		}
	}
	if profile == "" && s.d.Cfg != nil {
		profile = strings.TrimSpace(s.d.Cfg.Inference.ModelProfile)
	}
	return profile, tier, profileOverridden, tierOverridden
}

func (s *Server) handleGetModelProfile(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	profile, tier, profileOverridden, tierOverridden := s.runtimeModelValues()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "model_profile": profile, "model_tier": tier,
		"profile_overridden": profileOverridden, "tier_overridden": tierOverridden,
	})
}

func (s *Server) handleModelProfileUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	if s.d.State == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "runtime state unavailable")
		return
	}
	var req struct {
		ModelProfile string `json:"model_profile"`
		ModelTier    string `json:"model_tier"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	profile := strings.TrimSpace(req.ModelProfile)
	tier := strings.TrimSpace(req.ModelTier)
	if profile == "" && tier == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "model_profile or model_tier is required")
		return
	}
	if profile != "" && !validModelToken(profile) {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid model_profile")
		return
	}
	if tier != "" && !validModelToken(tier) {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid model_tier")
		return
	}
	actor := principalFrom(r).Subject
	effectiveProfile, currentTier, _, _ := s.runtimeModelValues()
	if profile != "" {
		effectiveProfile = profile
	}
	effectiveTier := currentTier
	if tier != "" {
		effectiveTier = tier
	}
	version := tier
	if version == "" {
		version = effectiveTier
	}
	if version == "" {
		version = effectiveProfile
	}
	if version == "" {
		version = "runtime-default"
	}
	baseDetail := "model_profile=" + effectiveProfile + " model_tier=" + effectiveTier
	decision, gateErr := s.evaluateGate(r.Context(), eval.ReleaseChange{
		Kind: "model_profile", AssetID: "runtime-model-profile", AssetType: "model_profile",
		Version: version, ModelProfile: effectiveProfile, ModelTier: effectiveTier, Actor: actor,
	})
	summary := summarizeGate(decision)
	if gateErr != nil || !decision.Allowed {
		s.appendControlAudit(r, audit.Record{
			EventType: audit.TypeAdmin, RequesterID: actor, ModelProfile: effectiveProfile,
			Decision: "model_profile_update_rejected", Detail: baseDetail + " " + summary.detail(),
		})
		writeGateRejected(w, decision, nil)
		return
	}
	if profile != "" {
		if err := s.d.State.PutKVValue(orchestration.KVModelProfile, profile); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	if tier != "" {
		if err := s.d.State.PutKVValue(orchestration.KVModelTier, tier); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	s.appendControlAudit(r, audit.Record{
		EventType: audit.TypeAdmin, RequesterID: actor, ModelProfile: effectiveProfile,
		Decision: "model_profile_update", Detail: baseDetail + " " + summary.detail(),
	})
	profileNow, tierNow, profileOverridden, tierOverridden := s.runtimeModelValues()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "model_profile": profileNow, "model_tier": tierNow,
		"profile_overridden": profileOverridden, "tier_overridden": tierOverridden, "eval": summary,
	})
}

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

func (s *Server) handleTaskBudget(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Decision string              `json:"decision"`
		Approver string              `json:"approver"`
		Comment  string              `json:"comment"`
		Extend   config.BudgetConfig `json:"extend"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Decision != "approved" && req.Decision != "rejected" {
		writeErr(w, http.StatusBadRequest, "bad_request", "decision must be approved or rejected")
		return
	}
	task, ok, err := s.d.State.GetTask(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "not_found", "task not found")
		return
	}
	if task.Status != orchestration.TaskWaitingBudget {
		writeErr(w, http.StatusConflict, "budget_error", "task is not waiting_budget: "+task.Status)
		return
	}
	resultBudget := task.Budget
	if req.Decision == "approved" {
		limits := config.EffectiveBudgetLimits(config.BudgetConfig{})
		if s.d.Cfg != nil {
			limits = config.EffectiveBudgetLimits(s.d.Cfg.Eval.BudgetLimits)
		}
		next, berr := config.ValidateBudgetExtension(task.Budget, req.Extend, limits)
		if berr != nil {
			writeErr(w, http.StatusBadRequest, "budget_error", berr.Error())
			return
		}
		resultBudget = next
	}
	approver := principalFrom(r).Subject
	if req.Decision == "approved" {
		ident, status, code, msg := s.resolveApproverIdentity(r, req.Approver)
		if status != 0 {
			writeErr(w, status, code, msg)
			return
		}
		if ident.Subject == task.Requester {
			writeErr(w, http.StatusForbidden, "budget_error", "requester cannot approve budget extension")
			return
		}
		if !s.d.Gov.ApproverAllowed(ident.Subject, ident.Roles) {
			writeErr(w, http.StatusForbidden, "budget_error", "approver is not in the allowed approver list or lacks approver role")
			return
		}
		approver = ident.Subject
	}
	if s.d.SignalBudget == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "budget signal unavailable")
		return
	}
	sig := orchestration.BudgetSignal{
		Decision: req.Decision, Extend: req.Extend, Approver: approver, Comment: req.Comment,
	}
	if err := s.d.SignalBudget(r.Context(), id, sig); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task_id": id, "decision": req.Decision, "signaled": true, "result_budget": resultBudget})
}

func (s *Server) handleTaskCompensate(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	id := r.PathValue("id")
	var req struct {
		Actor      string `json:"actor"`
		Reason     string `json:"reason"`
		ApprovalID string `json:"approval_id"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if s.d.CompensateTask == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "compensation unavailable")
		return
	}
	res, err := s.d.CompensateTask(r.Context(), orchestration.CompensateTaskInput{
		TaskID: id, Actor: principalFrom(r).Subject, Reason: req.Reason, ApprovalID: req.ApprovalID,
	})
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeErr(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		writeErr(w, http.StatusBadRequest, "compensation_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

func (s *Server) handleResolveUnknown(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	var req orchestration.ResolveUnknownInput
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	req.Actor = principalFrom(r).Subject
	if s.d.ResolveUnknown == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "unknown resolution unavailable")
		return
	}
	rec, err := s.d.ResolveUnknown(r.Context(), req)
	if err != nil {
		msg := err.Error()
		status := http.StatusBadRequest
		if strings.Contains(msg, "not found") {
			status = http.StatusNotFound
		} else if strings.Contains(msg, "already resolved") {
			status = http.StatusConflict
		}
		writeErr(w, status, "unknown_error", msg)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "record": rec})
}

func (s *Server) handleRetentionCleanup(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	if s.d.Cleanup == nil {
		writeErr(w, http.StatusInternalServerError, "internal", "retention cleanup unavailable")
		return
	}
	var req struct {
		DryRun bool `json:"dry_run"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	stats, err := s.d.Cleanup(r.Context(), req.DryRun)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "dry_run": req.DryRun, "stats": stats})
}

func (s *Server) handleStorageStats(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	out := map[string]any{"driver": strings.TrimSpace(s.d.Cfg.Storage.Driver)}
	if out["driver"] == "" {
		out["driver"] = "bbolt"
	}
	if strings.EqualFold(out["driver"].(string), "bbolt") {
		if info, err := os.Stat(filepath.Join(s.d.Cfg.DataDir, "core.db")); err == nil {
			out["db_bytes"] = info.Size()
		}
	}
	buckets := []string{
		store.BEvents, store.BEventSrc, store.BDedup, store.BTasks, store.BApprovals,
		store.BReceipts, store.BUnknown, store.BAudit, store.BArchive, store.BQuota,
		store.BKv, store.BMemories, store.BMemoryUsage, store.BAuditOutbox, store.BRevoked,
		store.BSituation, store.BSystems, store.BSitEntities, store.BSitAnomalies,
		store.BSitEdges, store.BSitCaps, store.BSitCorrections,
	}
	counts, err := s.d.Store.BucketCounts(buckets)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out["buckets"] = counts
	if s.d.Audit != nil {
		if verify, verr := s.d.Audit.Verify(); verr == nil {
			out["audit_chain"] = map[string]any{"valid": verify.Valid, "count": verify.Count, "last_hash": verify.LastHash}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleAuditArchive(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	var req struct {
		CutoffMs int64 `json:"cutoff_ms"`
	}
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	cutoff := req.CutoffMs
	if cutoff == 0 {
		days := s.d.Cfg.Retention.AuditHotRetentionDays
		if days < 0 {
			days = 0
		}
		cutoff = time.Now().UnixMilli() - days*86_400_000
	}
	archived, coldSeq, err := s.d.Audit.ArchiveBefore(cutoff)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "archived": archived, "cold_before_seq": coldSeq})
}

func (s *Server) handleAuditFlush(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	flushed, err := s.d.Audit.FlushOutbox()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "flushed": flushed, "pending": s.d.Audit.PendingOutbox()})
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

func (s *Server) handleBridgeStatus(w http.ResponseWriter, r *http.Request) {
	if s.d.Bridge == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "peers": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, s.d.Bridge.Status())
}

func (s *Server) handleBridgeQuarantine(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	if s.d.Bridge == nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "bridge is not enabled")
		return
	}
	peerID := r.PathValue("id")
	var req struct {
		Reason string `json:"reason"`
	}
	_ = decodeBody(r, &req)
	actor := principalFrom(r).Subject
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "operator_quarantine"
	}
	tasks, approvals, err := s.d.Bridge.QuarantinePeer(peerID, actor, reason)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "peer_id": peerID, "quarantined": true, "canceled_tasks": tasks, "canceled_approvals": approvals})
}

func (s *Server) handleBridgeUnquarantine(w http.ResponseWriter, r *http.Request) {
	if !s.requireRoles(w, r, s.rolePolicy().Ops) {
		return
	}
	if s.d.Bridge == nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "bridge is not enabled")
		return
	}
	peerID := r.PathValue("id")
	var req struct {
		Reason string `json:"reason"`
	}
	_ = decodeBody(r, &req)
	actor := principalFrom(r).Subject
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "operator_unquarantine"
	}
	released, err := s.d.Bridge.UnquarantinePeer(peerID, actor, reason)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "peer_id": peerID, "released": released})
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
