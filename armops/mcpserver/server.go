package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"agentos/armops"
	"agentos/shared/obs"
)

const ProtocolVersion = "2026-07-28"
const ServerName = "agentos-mcp-armops"

type Server struct {
	fs     armops.FS
	runner armops.Runner
	now    func() time.Time
}

func New(fs armops.FS, runner armops.Runner) *Server {
	if fs == nil {
		fs = armops.OSFS{}
	}
	if runner == nil {
		runner = armops.ExecRunner
	}
	return &Server{fs: fs, runner: runner, now: time.Now}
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

type toolResult struct {
	Content           []map[string]any `json:"content"`
	StructuredContent any              `json:"structuredContent,omitempty"`
	IsError           bool             `json:"isError,omitempty"`
}

func (s *Server) Tools() []Tool {
	specs := armops.ToolSpecs()
	out := make([]Tool, 0, len(specs))
	for _, spec := range specs {
		out = append(out, Tool{Name: spec.Name, Description: spec.Description, InputSchema: spec.InputSchema, Annotations: spec.Annotations})
	}
	return out
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mcp", s.handleRPC)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","server":"` + ServerName + `"}`))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := s.fs.ReadFile(armops.LoadAvgPath); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"unavailable","server":"` + ServerName + `"}`))
			return
		}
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

func successResult(data any) *toolResult {
	raw, _ := json.Marshal(data)
	return &toolResult{Content: []map[string]any{{"type": "text", "text": string(raw)}}, StructuredContent: data}
}

func errorResult(msg string) *toolResult {
	return &toolResult{Content: []map[string]any{{"type": "text", "text": msg}}, IsError: true}
}

func (s *Server) runtime() armops.Runtime {
	return armops.Runtime{
		FS: s.fs,
		CollectDisk: func(mount string) (armops.DiskStatus, error) {
			return armops.CollectDisk(s.runner, mount)
		},
		Now:   func() time.Time { return s.now() },
		Logs:  armops.LogWhitelist,
		Units: armops.UnitWhitelist,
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
	data, err := s.runtime().Invoke(p.Name, p.Arguments)
	if err != nil {
		if strings.HasPrefix(err.Error(), "unknown tool: ") {
			return nil, &rpcError{Code: -32602, Message: err.Error()}
		}
		return errorResult(err.Error()), nil
	}
	return successResult(data), nil
}
