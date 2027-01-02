package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"agentos/osops"
	"agentos/shared/obs"
)

const ProtocolVersion = "2026-07-28"
const ServerName = "agentos-mcp-osops"

type Server struct {
	runner   osops.Runner
	now      func() time.Time
	idemMu   sync.Mutex
	idem     map[string]idemEntry
	readOnly bool
}

type idemEntry struct {
	unit      string
	createdMs int64
	result    map[string]any
}

func New(runner osops.Runner) *Server {
	if runner == nil {
		runner = osops.ExecRunner
	}
	return &Server{
		runner: runner,
		now:    time.Now,
		idem:   map[string]idemEntry{},
	}
}

func NewReadOnly(runner osops.Runner) *Server {
	s := New(runner)
	s.readOnly = true
	return s
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations,omitempty"`
}

func toolFromSpec(spec osops.ToolSpec) Tool {
	return Tool{Name: spec.Name, Description: spec.Description, InputSchema: spec.InputSchema, Annotations: spec.Annotations}
}

func (s *Server) Tools() []Tool {
	specs := osops.ReadOnlyToolSpecs()
	if !s.readOnly {
		specs = append(specs, osops.RestartToolSpec())
	}
	tools := make([]Tool, 0, len(specs))
	for _, spec := range specs {
		tools = append(tools, toolFromSpec(spec))
	}
	return tools
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mcp", s.handleRPC)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","server":"` + ServerName + `"}`))
	})
	return mux
}

func (s *Server) handleRPC(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "read body: "+err.Error(), http.StatusBadRequest)
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeRPC(w, rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: -32700, Message: "parse error: " + err.Error()}})
		return
	}
	tc, ok := obs.ParseTraceparent(r.Header.Get("traceparent"))
	if !ok {
		tc = obs.TraceContext{TraceID: obs.NewTraceID(), Flags: "01"}
	}
	ctx := obs.ContextWithTrace(r.Context(), tc)
	ctx, span := obs.StartSpan(ctx, "mcp.server", "mcp-server", map[string]string{
		"http.method": r.Method, "mcp.method": req.Method,
	})
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	outcome := "ok"
	status := "ok"
	switch req.Method {
	case "server/discover":
		resp.Result = map[string]any{
			"protocolVersion": ProtocolVersion,
			"serverInfo":      map[string]any{"name": ServerName, "version": "0.1.0"},
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		}
	case "tools/list":
		resp.Result = map[string]any{"tools": s.Tools()}
	case "tools/call":
		toolName := mcpToolName(req.Params)
		if toolName != "" {
			span.SetAttr("tool_name", toolName)
		}
		result, rpcErr := s.callTool(ctx, req.Params)
		if rpcErr != nil {
			resp.Error = rpcErr
			outcome = "error"
			status = "error"
		} else {
			resp.Result = result
			if result != nil && result.IsError {
				outcome = "tool_error"
				status = "error"
			}
		}
		obs.Default().LogWithContext(ctx, "info", "mcp-server", "mcp_tools_call", map[string]any{
			"tool": toolName, "method": req.Method, "outcome": outcome,
		})
	default:
		resp.Error = &rpcError{Code: -32601, Message: "method not found: " + req.Method}
		outcome = "error"
		status = "error"
	}
	obs.Default().Counter("agentos.mcp.server.requests", map[string]string{"method": req.Method, "outcome": outcome}, 1)
	obs.Default().Observe("agentos.mcp.server.latency_ms", map[string]string{"method": req.Method}, float64(time.Since(start).Microseconds())/1000.0)
	span.SetAttr("outcome", outcome)
	span.End(status)
	writeRPC(w, resp)
}

func mcpToolName(rawParams json.RawMessage) string {
	var p struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return ""
	}
	return p.Name
}

func writeRPC(w http.ResponseWriter, resp rpcResponse) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(resp)
}

type toolResult struct {
	Content           []map[string]any `json:"content"`
	StructuredContent any              `json:"structuredContent,omitempty"`
	IsError           bool             `json:"isError,omitempty"`
}

func (s *Server) readService() osops.Service {
	return osops.Service{
		Sys: osops.CommandSystem{Runner: s.runner},
		Now: func() time.Time { return s.now() },
	}
}

func (s *Server) callTool(ctx context.Context, rawParams json.RawMessage) (*toolResult, *rpcError) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(rawParams, &p); err != nil {
		return nil, &rpcError{Code: -32602, Message: "invalid params: " + err.Error()}
	}
	if p.Arguments == nil {
		p.Arguments = map[string]any{}
	}
	if p.Name == "osops.restart_unit" {
		if s.readOnly {
			return nil, &rpcError{Code: -32602, Message: "unknown tool: " + p.Name}
		}
		data, err := s.restartUnit(ctx, p.Arguments)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return successResult(data), nil
	}
	data, err := s.readService().Invoke(ctx, p.Name, p.Arguments)
	if err != nil {
		if strings.HasPrefix(err.Error(), "unknown tool: ") {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		return errorResult(err.Error()), nil
	}
	return successResult(data), nil
}

func argString(m map[string]any, key string) string {
	return osops.ArgString(m, key)
}

func cloneResult(in map[string]any) map[string]any {
	out := make(map[string]any, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (s *Server) restartUnit(ctx context.Context, args map[string]any) (map[string]any, error) {
	unit := argString(args, "unit")
	if unit == "" {
		return nil, fmt.Errorf("unit is required")
	}
	if !osops.IsRestartAllowed(unit) {
		return nil, fmt.Errorf("rejected: unit %q is not in the hard-coded restart whitelist (%s); this is a compiled-in hard whitelist, not configuration", unit, strings.Join(osops.RestartWhitelist(), ", "))
	}
	idemKey := argString(args, "idempotency_key")
	if idemKey != "" && !osops.ValidIdempotencyKey(idemKey) {
		return nil, fmt.Errorf("idempotency_key must be 1-128 chars of [A-Za-z0-9_.:@-]")
	}
	nowMs := s.now().UnixMilli()
	if idemKey != "" {
		s.idemMu.Lock()
		if entry, ok := s.idem[idemKey]; ok {
			if entry.unit != unit {
				s.idemMu.Unlock()
				return nil, fmt.Errorf("idempotency_key already used for a different unit")
			}
			if nowMs-entry.createdMs <= osops.RestartIdempotencyTTLMs {
				replayed := cloneResult(entry.result)
				replayed["replayed"] = true
				s.idemMu.Unlock()
				return replayed, nil
			}
			delete(s.idem, idemKey)
		}
		s.idemMu.Unlock()
	}
	preRes := s.runner(ctx, osops.PathSystemctl, "is-active", unit)
	preState := strings.TrimSpace(strings.Split(preRes.Stdout, "\n")[0])
	if preState == "" {
		preState = "unknown"
	}
	restartRes := s.runner(ctx, osops.PathSudo, "-n", osops.PathSystemctl, "restart", unit)
	if restartRes.Failed() {
		return nil, fmt.Errorf("systemctl restart %s failed: %s", unit, restartRes.ErrorText())
	}
	postRes := s.runner(ctx, osops.PathSystemctl, "is-active", unit)
	postState := strings.TrimSpace(strings.Split(postRes.Stdout, "\n")[0])
	if postState == "" {
		postState = "unknown"
	}
	result := map[string]any{
		"unit":         unit,
		"restarted":    true,
		"state_before": preState,
		"state_after":  postState,
		"active":       postState == "active",
		"idempotent":   true,
		"replayed":     false,
		"whitelist":    "hard-coded",
		"rollback":     "reversible restart; repeated execution converges to active",
	}
	if idemKey != "" {
		s.idemMu.Lock()
		if len(s.idem) >= osops.MaxRestartIdempotencyEntries {
			oldestKey := ""
			oldestMs := int64(0)
			for k, e := range s.idem {
				if oldestKey == "" || e.createdMs < oldestMs {
					oldestKey = k
					oldestMs = e.createdMs
				}
			}
			if oldestKey != "" {
				delete(s.idem, oldestKey)
			}
		}
		s.idem[idemKey] = idemEntry{unit: unit, createdMs: nowMs, result: cloneResult(result)}
		s.idemMu.Unlock()
	}
	return result, nil
}

func successResult(data any) *toolResult {
	b, _ := json.Marshal(data)
	return &toolResult{
		Content:           []map[string]any{{"type": "text", "text": string(b)}},
		StructuredContent: data,
	}
}

func errorResult(msg string) *toolResult {
	return &toolResult{
		Content: []map[string]any{{"type": "text", "text": msg}},
		IsError: true,
	}
}
