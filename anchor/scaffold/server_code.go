package scaffold

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

func replaceAll(s string, pairs ...string) string {
	for i := 0; i+1 < len(pairs); i += 2 {
		s = strings.ReplaceAll(s, pairs[i], pairs[i+1])
	}
	return s
}

func generatedMetaGo(p *plan) string {
	return fmt.Sprintf(`package anchor

const AnchorID = %q
const System = %q
const ServerName = %q
const Version = "0.1.0"
const BackendName = %q
const DefaultAddr = "127.0.0.1:%d"
`, p.opts.ID, p.system, p.opts.ID+"-mcp", p.tmpl.ID, p.port)
}

func generatedToolsGenGo(p *plan) (string, error) {
	raw, err := json.Marshal(p.tools)
	if err != nil {
		return "", err
	}
	return "package anchor\n\nconst toolsJSON = " + strconv.Quote(string(raw)) + "\n", nil
}

func generatedMainGo(p *plan) string {
	return replaceAll(`package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"__MODULE__/internal/anchor"
)

func main() {
	addr := flag.String("addr", anchor.DefaultAddr, "listen address")
	policyPath := flag.String("policy", "", "path to anchor policy JSON")
	flag.Parse()
	if os.Geteuid() == 0 {
		log.Fatal("anchor refuses to run as root")
	}
	backend, err := anchor.NewBackend(*policyPath)
	if err != nil {
		log.Fatalf("init backend: %v", err)
	}
	srv := anchor.NewServer(backend)
	httpSrv := &http.Server{Addr: *addr, Handler: srv.Handler()}
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		<-sigCh
		_ = httpSrv.Close()
	}()
	log.Printf("[__ID__-mcp] listening on http://%s/mcp", *addr)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("__ID__-mcp: %v", err)
	}
}
`, "__MODULE__", p.module, "__ID__", p.opts.ID)
}

const generatedPolicyGo = `package anchor

import (
	"encoding/json"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type Policy struct {
	AllowedServices     []string ` + "`json:\"allowed_services\"`" + `
	AllowedPaths        []string ` + "`json:\"allowed_paths\"`" + `
	AllowedCommands     []string ` + "`json:\"allowed_commands\"`" + `
	AllowedTargets      []string ` + "`json:\"allowed_targets\"`" + `
	SQLTemplates        []string ` + "`json:\"sql_templates\"`" + `
	AllowedHosts        []string ` + "`json:\"allowed_hosts\"`" + `
	AllowedCapabilities []string ` + "`json:\"allowed_capabilities\"`" + `
	BaseURL             string   ` + "`json:\"base_url\"`" + `
	EstopFile           string   ` + "`json:\"estop_file\"`" + `
	AuditFile           string   ` + "`json:\"audit_file\"`" + `
	RatePerMinute       int      ` + "`json:\"rate_per_minute\"`" + `
}

func LoadPolicy(path string) (Policy, bool, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		p = strings.TrimSpace(os.Getenv("AGENTOS_ANCHOR_POLICY_FILE"))
	}
	if p == "" {
		p = "deploy/anchor-policy.json"
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return Policy{}, false, nil
		}
		return Policy{}, false, err
	}
	var pol Policy
	if err := json.Unmarshal(raw, &pol); err != nil {
		return Policy{}, false, err
	}
	if strings.TrimSpace(pol.AuditFile) == "" {
		pol.AuditFile = "var/" + AnchorID + "-audit.jsonl"
	}
	if env := strings.TrimSpace(os.Getenv("AGENTOS_ANCHOR_AUDIT_FILE")); env != "" {
		pol.AuditFile = env
	}
	return pol, true, nil
}

func (p Policy) listContains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func (p Policy) HostAllowed(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	for _, allowed := range p.AllowedHosts {
		a := strings.ToLower(strings.TrimSpace(allowed))
		if a == "" {
			continue
		}
		if h == a || strings.HasPrefix(h, a+":") {
			return true
		}
	}
	return false
}

func (p Policy) EstopActive() bool {
	path := strings.TrimSpace(p.EstopFile)
	if env := strings.TrimSpace(os.Getenv("AGENTOS_ANCHOR_ESTOP_FILE")); env != "" {
		path = env
	}
	if path == "" {
		return false
	}
	if _, err := os.Stat(path); err == nil {
		return true
	}
	return false
}

func (p Policy) Territory() map[string]any {
	return map[string]any{
		"allowed_services":     append([]string(nil), p.AllowedServices...),
		"allowed_paths":        append([]string(nil), p.AllowedPaths...),
		"allowed_commands":     append([]string(nil), p.AllowedCommands...),
		"allowed_targets":      append([]string(nil), p.AllowedTargets...),
		"sql_templates":        append([]string(nil), p.SQLTemplates...),
		"allowed_hosts":        append([]string(nil), p.AllowedHosts...),
		"allowed_capabilities": append([]string(nil), p.AllowedCapabilities...),
	}
}

func (p Policy) TerritoryCount() int {
	seen := map[string]bool{}
	for _, list := range [][]string{p.AllowedServices, p.AllowedPaths, p.AllowedCommands, p.AllowedTargets, p.SQLTemplates, p.AllowedHosts, p.AllowedCapabilities} {
		for _, item := range list {
			if strings.TrimSpace(item) != "" {
				seen[item] = true
			}
		}
	}
	return len(seen)
}

func (p Policy) TerritoryNames() []string {
	seen := map[string]bool{}
	for _, list := range [][]string{p.AllowedServices, p.AllowedTargets, p.AllowedCommands, p.SQLTemplates, p.AllowedPaths, p.AllowedCapabilities} {
		for _, item := range list {
			if strings.TrimSpace(item) != "" {
				seen[item] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

type rateLimiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{hits: map[string][]time.Time{}}
}

func (r *rateLimiter) Allow(key string, perMinute int) bool {
	if perMinute <= 0 {
		perMinute = 60
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-time.Minute)
	existing := r.hits[key]
	kept := existing[:0]
	for _, t := range existing {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= perMinute {
		r.hits[key] = kept
		return false
	}
	r.hits[key] = append(kept, now)
	return true
}
`

const generatedToolsGo = `package anchor

import (
	"encoding/json"
	"errors"
)

type ToolDef struct {
	Name             string         ` + "`json:\"name\"`" + `
	Description      string         ` + "`json:\"description\"`" + `
	InputSchema      map[string]any ` + "`json:\"inputSchema\"`" + `
	Annotations      map[string]any ` + "`json:\"annotations,omitempty\"`" + `
	Kind             string         ` + "`json:\"kind\"`" + `
	Method           string         ` + "`json:\"method,omitempty\"`" + `
	Path             string         ` + "`json:\"path,omitempty\"`" + `
	Params           []ParamDef     ` + "`json:\"params,omitempty\"`" + `
	BodyFields       []string       ` + "`json:\"body_fields,omitempty\"`" + `
	RequiredBody     []string       ` + "`json:\"required_body,omitempty\"`" + `
	CredentialEnv    string         ` + "`json:\"credential_env,omitempty\"`" + `
	CredentialHeader string         ` + "`json:\"credential_header,omitempty\"`" + `
	CredentialPrefix string         ` + "`json:\"credential_prefix,omitempty\"`" + `
	ReadOnly         bool           ` + "`json:\"read_only,omitempty\"`" + `
}

type ParamDef struct {
	Name     string   ` + "`json:\"name\"`" + `
	In       string   ` + "`json:\"in\"`" + `
	Required bool     ` + "`json:\"required\"`" + `
	Type     string   ` + "`json:\"type,omitempty\"`" + `
	Enum     []string ` + "`json:\"enum,omitempty\"`" + `
}

func loadToolDefs() ([]ToolDef, error) {
	var defs []ToolDef
	if err := json.Unmarshal([]byte(toolsJSON), &defs); err != nil {
		return nil, err
	}
	if len(defs) == 0 {
		return nil, errors.New("no tools defined")
	}
	return defs, nil
}
`

func generatedBackendGo(p *plan) string {
	src := generatedBackendGoBase
	var cases strings.Builder
	if p.tmpl.ID == "sql" {
		cases.WriteString("\tcase \"sql_template\":\n\t\treturn b.CallSQLTemplate(def, args)\n")
	}
	if p.tmpl.ID == "cli" {
		cases.WriteString("\tcase \"cli_command\":\n\t\treturn b.CallCLICommand(def, args)\n")
	}
	if p.tmpl.ID == "ui" {
		applyUIBackendCases(p, &cases)
	}
	if cases.Len() == 0 {
		return src
	}
	marker := "\tdefault:\n\t\treturn nil, fmt.Errorf(\"unknown tool kind %q\", def.Kind)"
	return strings.Replace(src, marker, cases.String()+marker, 1)
}

const generatedBackendGoBase = `package anchor

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Backend struct {
	Policy       Policy
	PolicyLoaded bool
	limiter      *rateLimiter
	client       *http.Client
	started      time.Time
	audit        *AuditLog
}

func NewBackend(policyPath string) (*Backend, error) {
	pol, loaded, err := LoadPolicy(policyPath)
	if err != nil {
		return nil, err
	}
	auditLog, err := NewAuditLog(pol.AuditFile)
	if err != nil {
		return nil, errors.New("local_audit_failed")
	}
	b := &Backend{
		Policy: pol, PolicyLoaded: loaded, limiter: newRateLimiter(),
		client: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		started: time.Now(), audit: auditLog,
	}
	if _, aerr := b.audit.Append(AuditRecord{
		EventType: "anchor_init", Tool: "anchor.init", Decision: "allowed", Outcome: "started",
		ArgsDigest: auditDigestValue(map[string]any{"policy_loaded": loaded}),
	}); aerr != nil {
		return nil, errors.New("local_audit_failed")
	}
	return b, nil
}

func (b *Backend) Ready() error {
	return nil
}

func (b *Backend) Invoke(def ToolDef, args map[string]any) (map[string]any, error) {
	return b.InvokeWithMeta(def, args, AuditMeta{})
}

func (b *Backend) InvokeWithMeta(def ToolDef, args map[string]any, meta AuditMeta) (map[string]any, error) {
	if aerr := b.auditIntent(def, args, meta); aerr != nil {
		return nil, errors.New("local_audit_failed")
	}
	res, callErr := b.invokeTool(def, args, meta)
	if aerr := b.recordAudit(def, args, res, callErr, meta); aerr != nil {
		return nil, errors.New("local_audit_failed_after_exec")
	}
	return res, callErr
}

func (b *Backend) auditIntent(def ToolDef, args map[string]any, meta AuditMeta) error {
	if b.audit == nil {
		return nil
	}
	_, err := b.audit.Append(AuditRecord{
		EventType: "tool_call", Tool: def.Name, ToolKind: def.Kind,
		Decision: "pending", Outcome: "started",
		ArgsDigest: auditDigestValue(args), CommandRef: meta.CommandRef,
		ApprovalRef: meta.ApprovalRef, SessionRef: meta.SessionRef,
	})
	return err
}

func (b *Backend) invokeTool(def ToolDef, args map[string]any, meta AuditMeta) (map[string]any, error) {
	if b.Policy.EstopActive() {
		return nil, errors.New("local_estop")
	}
	if !b.limiter.Allow(def.Name, b.Policy.RatePerMinute) {
		return nil, errors.New("local_rate_limited")
	}
	switch def.Kind {
	case "health":
		return b.Health(), nil
	case "status":
		return b.Status(), nil
	case "list":
		return b.List(), nil
	case "http":
		return b.CallHTTP(def, args)
	default:
		return nil, fmt.Errorf("unknown tool kind %q", def.Kind)
	}
}

func (b *Backend) recordAudit(def ToolDef, args map[string]any, res map[string]any, callErr error, meta AuditMeta) error {
	if b.audit == nil {
		return nil
	}
	rec := AuditRecord{
		EventType: "tool_call", Tool: def.Name, ToolKind: def.Kind,
		ArgsDigest: auditDigestValue(args), CommandRef: meta.CommandRef,
		ApprovalRef: meta.ApprovalRef, SessionRef: meta.SessionRef,
	}
	if callErr != nil {
		raw := callErr.Error()
		rec.Reason = auditSafeReason(raw)
		rec.Decision = "allowed"
		rec.Outcome = "failed"
		if auditIsDenial(raw) {
			rec.Decision = "denied"
			rec.Outcome = "denied"
		}
	} else {
		rec.Decision = "allowed"
		rec.Outcome = "succeeded"
		rec.ResultDigest = auditDigestValue(res)
	}
	_, err := b.audit.Append(rec)
	return err
}

func (b *Backend) AuditExport(afterSeq uint64, limit int) (AuditExport, error) {
	if b.audit == nil {
		return AuditExport{OK: true, AnchorID: AnchorID, System: System, Records: []AuditRecord{}, Chain: AuditChainInfo{Valid: true, Count: 0, HeadHash: auditGenesisHash()}}, nil
	}
	return b.audit.Export(afterSeq, limit)
}

func (b *Backend) Health() map[string]any {
	status := "ok"
	if !b.PolicyLoaded {
		status = "degraded"
	}
	estop := b.Policy.EstopActive()
	if estop {
		status = "degraded"
	}
	components := map[string]any{
		"policy":   map[string]any{"loaded": b.PolicyLoaded},
		"estop":    map[string]any{"active": estop},
		"mcp":      map[string]any{"ready": true},
		"template": map[string]any{"name": BackendName},
	}
	return map[string]any{
		"status": status, "system": System, "anchor_id": AnchorID, "version": Version,
		"components": components, "checked_at_ms": time.Now().UnixMilli(),
	}
}

func (b *Backend) Status() map[string]any {
	return map[string]any{
		"system": System, "anchor_id": AnchorID, "backend": BackendName,
		"managed_count": b.Policy.TerritoryCount(),
		"targets":       b.Policy.TerritoryNames(),
		"uptime_ms":     time.Since(b.started).Milliseconds(),
		"checked_at_ms": time.Now().UnixMilli(),
	}
}

func (b *Backend) List() map[string]any {
	return map[string]any{
		"system": System, "anchor_id": AnchorID,
		"territory": b.Policy.Territory(), "count": b.Policy.TerritoryCount(),
		"checked_at_ms": time.Now().UnixMilli(),
	}
}

func formatArg(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	default:
		raw, _ := json.Marshal(t)
		return string(raw)
	}
}

func validatePathParam(v string) error {
	if v == "" || len(v) > 256 || strings.Contains(v, "/") || strings.Contains(v, "\\") || strings.Contains(v, "..") {
		return errors.New("invalid_path_parameter")
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return errors.New("invalid_path_parameter")
		}
	}
	return nil
}

func (b *Backend) CallHTTP(def ToolDef, args map[string]any) (map[string]any, error) {
	if strings.TrimSpace(b.Policy.BaseURL) == "" {
		return nil, errors.New("base_url_not_configured")
	}
	base, err := url.Parse(b.Policy.BaseURL)
	if err != nil || base.Host == "" {
		return nil, errors.New("base_url_invalid")
	}
	if !b.Policy.HostAllowed(base.Host) {
		return nil, errors.New("out_of_territory")
	}
	path := def.Path
	query := url.Values{}
	headers := map[string]string{}
	for _, pd := range def.Params {
		raw, ok := args[pd.Name]
		if !ok || raw == nil {
			if pd.Required {
				return nil, fmt.Errorf("missing_required_parameter:%s", pd.Name)
			}
			continue
		}
		val := formatArg(raw)
		switch pd.In {
		case "path":
			if err := validatePathParam(val); err != nil {
				return nil, err
			}
			path = strings.ReplaceAll(path, "{"+pd.Name+"}", val)
		case "query":
			query.Set(pd.Name, val)
		case "header":
			if strings.ContainsAny(val, "\r\n") {
				return nil, errors.New("invalid_header_value")
			}
			headers[pd.Name] = val
		}
	}
	u := *base
	u.Path = strings.TrimRight(base.Path, "/") + path
	u.RawQuery = query.Encode()
	var body io.Reader
	if len(def.BodyFields) > 0 {
		payload := map[string]any{}
		for _, field := range def.BodyFields {
			if v, ok := args[field]; ok {
				payload[field] = v
			}
		}
		for _, req := range def.RequiredBody {
			if _, ok := payload[req]; !ok {
				return nil, fmt.Errorf("missing_required_body_field:%s", req)
			}
		}
		rawBody, merr := json.Marshal(payload)
		if merr != nil {
			return nil, errors.New("invalid_request_body")
		}
		body = bytes.NewReader(rawBody)
	}
	req, err := http.NewRequest(def.Method, u.String(), body)
	if err != nil {
		return nil, errors.New("invalid_request")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if def.CredentialEnv != "" {
		secret := os.Getenv(def.CredentialEnv)
		if secret == "" {
			return nil, errors.New("credential_missing:" + def.CredentialEnv)
		}
		header := def.CredentialHeader
		if header == "" {
			header = "Authorization"
		}
		req.Header.Set(header, def.CredentialPrefix+secret)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, errors.New("upstream_request_failed")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, errors.New("upstream_read_failed")
	}
	sum := sha256.Sum256(raw)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	excerpt := string(raw)
	truncated := false
	if len(excerpt) > 2048 {
		excerpt = excerpt[:2048]
		truncated = true
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("upstream_status_%d", resp.StatusCode)
	}
	return map[string]any{
		"status_code": resp.StatusCode, "content_type": resp.Header.Get("Content-Type"),
		"body_sha256": digest, "body_bytes": len(raw), "truncated": truncated, "body": excerpt,
		"evidence": map[string]any{
			"operation": def.Name, "method": def.Method, "status_code": resp.StatusCode,
			"body_sha256": digest, "body_bytes": len(raw),
		},
	}, nil
}
`

const generatedServerGo = `package anchor

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
)

const ProtocolVersion = "2026-07-28"

type Server struct {
	backend *Backend
	defs    []ToolDef
	byName  map[string]ToolDef
}

func NewServer(backend *Backend) *Server {
	defs, _ := loadToolDefs()
	byName := map[string]ToolDef{}
	for _, d := range defs {
		byName[d.Name] = d
	}
	return &Server{backend: backend, defs: defs, byName: byName}
}

type rpcRequest struct {
	JSONRPC string          ` + "`json:\"jsonrpc\"`" + `
	ID      json.RawMessage ` + "`json:\"id\"`" + `
	Method  string          ` + "`json:\"method\"`" + `
	Params  json.RawMessage ` + "`json:\"params,omitempty\"`" + `
}

type rpcResponse struct {
	JSONRPC string          ` + "`json:\"jsonrpc\"`" + `
	ID      json.RawMessage ` + "`json:\"id\"`" + `
	Result  any             ` + "`json:\"result,omitempty\"`" + `
	Error   *rpcError       ` + "`json:\"error,omitempty\"`" + `
}

type rpcError struct {
	Code    int    ` + "`json:\"code\"`" + `
	Message string ` + "`json:\"message\"`" + `
}

type toolResult struct {
	Content           []map[string]any ` + "`json:\"content\"`" + `
	StructuredContent any              ` + "`json:\"structuredContent,omitempty\"`" + `
	IsError           bool             ` + "`json:\"isError,omitempty\"`" + `
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mcp", s.handleRPC)
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /readyz", s.handleReadyz)
	mux.HandleFunc("GET /audit/export", s.handleAuditExport)
	return mux
}

func auditLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) handleAuditExport(w http.ResponseWriter, r *http.Request) {
	if !auditLoopbackRemote(r.RemoteAddr) {
		w.WriteHeader(http.StatusForbidden)
		writeJSON(w, map[string]any{"ok": false, "error": "loopback_only"})
		return
	}
	afterSeq := uint64(0)
	if raw := r.URL.Query().Get("after_seq"); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			writeJSON(w, map[string]any{"ok": false, "error": "invalid_after_seq"})
			return
		}
		afterSeq = v
	}
	limit := 1000
	if raw := r.URL.Query().Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 5000 {
			w.WriteHeader(http.StatusBadRequest)
			writeJSON(w, map[string]any{"ok": false, "error": "invalid_limit"})
			return
		}
		limit = v
	}
	export, err := s.backend.AuditExport(afterSeq, limit)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		writeJSON(w, map[string]any{"ok": false, "error": "audit_export_failed", "chain": export.Chain})
		return
	}
	writeJSON(w, export)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"status": "ok", "server": ServerName, "backend": BackendName, "version": Version})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if err := s.backend.Ready(); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		writeJSON(w, map[string]any{"status": "unavailable", "server": ServerName})
		return
	}
	writeJSON(w, map[string]any{"status": "ready", "server": ServerName})
}

func (s *Server) handleRPC(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: -32700, Message: "parse error"}})
		return
	}
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "server/discover":
		resp.Result = map[string]any{
			"protocolVersion": ProtocolVersion,
			"serverInfo":      map[string]any{"name": ServerName, "version": Version},
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		}
	case "tools/list":
		resp.Result = map[string]any{"tools": s.publicTools()}
	case "tools/call":
		result, rpcErr := s.callTool(req.Params)
		if rpcErr != nil {
			resp.Error = rpcErr
		} else {
			resp.Result = result
		}
	default:
		resp.Error = &rpcError{Code: -32601, Message: "method not found"}
	}
	writeJSON(w, resp)
}

func (s *Server) publicTools() []map[string]any {
	out := make([]map[string]any, 0, len(s.defs))
	for _, d := range s.defs {
		item := map[string]any{"name": d.Name, "description": d.Description, "inputSchema": d.InputSchema}
		if len(d.Annotations) > 0 {
			item["annotations"] = d.Annotations
		}
		out = append(out, item)
	}
	return out
}

func (s *Server) callTool(raw json.RawMessage) (*toolResult, *rpcError) {
	var params struct {
		Name      string         ` + "`json:\"name\"`" + `
		Arguments map[string]any ` + "`json:\"arguments\"`" + `
		Meta      map[string]any ` + "`json:\"_meta\"`" + `
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, &rpcError{Code: -32602, Message: "invalid params"}
	}
	if params.Arguments == nil {
		params.Arguments = map[string]any{}
	}
	def, ok := s.byName[params.Name]
	if !ok {
		return nil, &rpcError{Code: -32602, Message: "unknown tool: " + params.Name}
	}
	data, err := s.backend.InvokeWithMeta(def, params.Arguments, auditMetaFromRPC(params.Meta))
	if err != nil {
		return errorResult(err.Error()), nil
	}
	return successResult(data), nil
}

func successResult(data any) *toolResult {
	raw, _ := json.Marshal(data)
	return &toolResult{Content: []map[string]any{{"type": "text", "text": string(raw)}}, StructuredContent: data}
}

func errorResult(msg string) *toolResult {
	return &toolResult{Content: []map[string]any{{"type": "text", "text": msg}}, IsError: true}
}
`

const generatedServerTestGo = `package anchor

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func testServer(t *testing.T) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	policy := filepath.Join(dir, "policy.json")
	auditFile := filepath.Join(dir, "audit.jsonl")
	rawPolicy, _ := json.Marshal(map[string]any{"rate_per_minute": 100, "estop_file": "", "audit_file": auditFile})
	if err := os.WriteFile(policy, rawPolicy, 0o644); err != nil {
		t.Fatal(err)
	}
	backend, err := NewBackend(policy)
	if err != nil {
		t.Fatal(err)
	}
	return httptest.NewServer(NewServer(backend).Handler())
}

func rpcCall(t *testing.T, url string, method string, params any, out any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	resp, err := http.Post(url+"/mcp", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverAndToolCall(t *testing.T) {
	srv := testServer(t)
	defer srv.Close()
	var discover struct {
		Result struct {
			ProtocolVersion string ` + "`json:\"protocolVersion\"`" + `
		} ` + "`json:\"result\"`" + `
	}
	rpcCall(t, srv.URL, "server/discover", map[string]any{}, &discover)
	if discover.Result.ProtocolVersion != ProtocolVersion {
		t.Fatalf("protocol version mismatch: %s", discover.Result.ProtocolVersion)
	}
	var list struct {
		Result struct {
			Tools []map[string]any ` + "`json:\"tools\"`" + `
		} ` + "`json:\"result\"`" + `
	}
	rpcCall(t, srv.URL, "tools/list", map[string]any{}, &list)
	if len(list.Result.Tools) < 3 {
		t.Fatalf("expected baseline tools, got %d", len(list.Result.Tools))
	}
	var call struct {
		Result struct {
			StructuredContent map[string]any ` + "`json:\"structuredContent\"`" + `
			IsError           bool           ` + "`json:\"isError\"`" + `
		} ` + "`json:\"result\"`" + `
	}
	rpcCall(t, srv.URL, "tools/call", map[string]any{"name": System + ".health", "arguments": map[string]any{}}, &call)
	if call.Result.IsError || call.Result.StructuredContent["status"] == nil {
		t.Fatalf("health tool call failed: %+v", call.Result)
	}
	var unknown struct {
		Error struct {
			Code int ` + "`json:\"code\"`" + `
		} ` + "`json:\"error\"`" + `
	}
	rpcCall(t, srv.URL, "tools/call", map[string]any{"name": "missing.tool", "arguments": map[string]any{}}, &unknown)
	if unknown.Error.Code != -32602 {
		t.Fatalf("unknown tool must return -32602, got %+v", unknown)
	}
}
`

func generatedResponseWhitelistToolsGo() (string, error) {
	marker := "\tReadOnly         bool           `json:\"read_only,omitempty\"`\n}"
	replacement := "\tReadOnly          bool           `json:\"read_only,omitempty\"`\n\tResponseWhitelist bool           `json:\"response_whitelist,omitempty\"`\n\tResponseFields    []string       `json:\"response_fields,omitempty\"`\n}"
	if !strings.Contains(generatedToolsGo, marker) {
		return "", fmt.Errorf("tools template marker not found")
	}
	return strings.Replace(generatedToolsGo, marker, replacement, 1), nil
}

const responseWhitelistBackendTailOld = `	excerpt := string(raw)
	truncated := false
	if len(excerpt) > 2048 {
		excerpt = excerpt[:2048]
		truncated = true
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("upstream_status_%d", resp.StatusCode)
	}
	return map[string]any{
		"status_code": resp.StatusCode, "content_type": resp.Header.Get("Content-Type"),
		"body_sha256": digest, "body_bytes": len(raw), "truncated": truncated, "body": excerpt,
		"evidence": map[string]any{
			"operation": def.Name, "method": def.Method, "status_code": resp.StatusCode,
			"body_sha256": digest, "body_bytes": len(raw),
		},
	}, nil
}
`

const responseWhitelistBackendTailNew = `	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("upstream_status_%d", resp.StatusCode)
	}
	if def.ResponseWhitelist {
		return map[string]any{
			"status_code": resp.StatusCode, "content_type": resp.Header.Get("Content-Type"),
			"body_sha256": digest, "body_bytes": len(raw),
			"fields": whitelistedResponseFields(raw, def.ResponseFields),
			"evidence": map[string]any{
				"operation": def.Name, "method": def.Method, "status_code": resp.StatusCode,
				"body_sha256": digest, "body_bytes": len(raw),
			},
		}, nil
	}
	excerpt := string(raw)
	truncated := false
	if len(excerpt) > 2048 {
		excerpt = excerpt[:2048]
		truncated = true
	}
	return map[string]any{
		"status_code": resp.StatusCode, "content_type": resp.Header.Get("Content-Type"),
		"body_sha256": digest, "body_bytes": len(raw), "truncated": truncated, "body": excerpt,
		"evidence": map[string]any{
			"operation": def.Name, "method": def.Method, "status_code": resp.StatusCode,
			"body_sha256": digest, "body_bytes": len(raw),
		},
	}, nil
}

func whitelistedResponseFields(raw []byte, allowed []string) map[string]any {
	out := map[string]any{}
	if len(allowed) == 0 || !json.Valid(raw) {
		return out
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil || doc == nil {
		return out
	}
	for _, name := range allowed {
		v, ok := doc[name]
		if !ok {
			continue
		}
		switch v.(type) {
		case string, bool, json.Number:
			out[name] = v
		}
	}
	return out
}
`

func generatedResponseWhitelistBackendGo(p *plan) (string, error) {
	src := generatedBackendGo(p)
	if !strings.Contains(src, responseWhitelistBackendTailOld) {
		return "", fmt.Errorf("backend template marker not found")
	}
	return strings.Replace(src, responseWhitelistBackendTailOld, responseWhitelistBackendTailNew, 1), nil
}

const generatedResponseWhitelistTestGo = `package anchor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResponseWhitelistFiltersBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(` + "`" + `{"id":"A-1","count":3,"secret":"do-not-leak","nested":{"x":1},"list":[1,2]}` + "`" + `))
	}))
	defer srv.Close()
	b := &Backend{
		Policy:  Policy{BaseURL: srv.URL, AllowedHosts: []string{strings.TrimPrefix(srv.URL, "http://")}, RatePerMinute: 100},
		limiter: newRateLimiter(),
		client:  srv.Client(),
	}
	def := ToolDef{Name: "pet.getpet", Method: "GET", Path: "/pets/1", Kind: "http", ResponseWhitelist: true, ResponseFields: []string{"id", "count", "nested", "list"}}
	out, err := b.CallHTTP(def, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if _, hasBody := out["body"]; hasBody {
		t.Fatalf("raw body must not be returned in whitelist mode: %v", out)
	}
	rawFields, err := json.Marshal(out["fields"])
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(rawFields, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["id"] != "A-1" || fields["count"] != float64(3) {
		t.Fatalf("whitelisted scalar fields missing: %v", fields)
	}
	if _, ok := fields["secret"]; ok {
		t.Fatalf("non-whitelisted field leaked: %v", fields)
	}
	if _, ok := fields["nested"]; ok {
		t.Fatalf("nested object must not be included: %v", fields)
	}
	if _, ok := fields["list"]; ok {
		t.Fatalf("array field must not be included: %v", fields)
	}
	strict := ToolDef{Name: "pet.strict", Method: "GET", Path: "/pets/1", Kind: "http", ResponseWhitelist: true}
	out, err = b.CallHTTP(strict, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if _, hasBody := out["body"]; hasBody {
		t.Fatalf("fail-closed whitelist must omit body: %v", out)
	}
	empty, err := json.Marshal(out["fields"])
	if err != nil {
		t.Fatal(err)
	}
	if string(empty) != "{}" {
		t.Fatalf("fail-closed whitelist must return empty fields, got %s", empty)
	}
	trailing := whitelistedResponseFields([]byte(` + "`" + `{"id":"x"} trailing` + "`" + `), []string{"id"})
	if len(trailing) != 0 {
		t.Fatalf("trailing garbage must fail closed, got %v", trailing)
	}
	notJSON := whitelistedResponseFields([]byte("not-json"), []string{"id"})
	if len(notJSON) != 0 {
		t.Fatalf("non-JSON body must fail closed, got %v", notJSON)
	}
}
`
