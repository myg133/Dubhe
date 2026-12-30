package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"agentos/shared/obs"
	"agentos/simcloud"
)

const ProtocolVersion = "2026-07-28"
const ServerName = "agentos-mcp-simcloud"

type Server struct {
	cloud *simcloud.Cloud
}

func New(cloud *simcloud.Cloud) *Server {
	if cloud == nil {
		cloud, _ = simcloud.New("")
	}
	return &Server{cloud: cloud}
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

func objSchema(props map[string]any, required []string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func (s *Server) Tools() []Tool {
	readOnlyAnnotations := map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true}
	return []Tool{
		{
			Name:        "simcloud.instance_create",
			Description: "在 simcloud 模拟云中创建运行中的实例（cpu/memory_gb/purpose/environment）。可逆写（REVERSIBLE_WRITE，S1），必须经审批并提供幂等键；仅写本地模拟状态文件/内存，不触碰真实云资源。",
			InputSchema: objSchema(map[string]any{
				"cpu":         map[string]any{"type": "integer", "minimum": 1, "maximum": simcloud.MaxCPU, "description": "CPU 核数"},
				"memory_gb":   map[string]any{"type": "integer", "minimum": 1, "maximum": simcloud.MaxMemoryGB, "description": "内存 GB"},
				"purpose":     map[string]any{"type": "string", "minLength": 1, "maxLength": simcloud.MaxPurposeRunes, "description": "实例用途"},
				"environment": map[string]any{"type": "string", "enum": []string{"dev", "test", "staging", "prod"}, "description": "部署环境"},
				"actor":       map[string]any{"type": "string", "description": "可选执行人/请求人"},
			}, []string{"cpu", "memory_gb", "purpose", "environment"}),
			Annotations: map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true},
		},
		{
			Name:        "simcloud.instance_list",
			Description: "列出 simcloud 模拟云实例（可按 running/terminated 过滤）。只读（READ_ONLY，S0），无副作用。",
			InputSchema: objSchema(map[string]any{
				"status": map[string]any{"type": "string", "enum": []string{simcloud.StatusRunning, simcloud.StatusTerminated}, "description": "可选状态过滤"},
			}, nil),
			Annotations: readOnlyAnnotations,
		},
		{
			Name:        "simcloud.instance_terminate",
			Description: "终止 simcloud 模拟云实例（running→terminated）。不可逆写（IRREVERSIBLE_WRITE，S2），必须经双人审批、强确认 confirm=true 并提供幂等键。",
			InputSchema: objSchema(map[string]any{
				"instance_id": map[string]any{"type": "string", "description": "实例 ID，格式 simcloud-i-xxxx"},
				"confirm":     map[string]any{"type": "boolean", "const": true, "description": "强确认：必须显式为 true 才执行终止"},
				"reason":      map[string]any{"type": "string", "maxLength": simcloud.MaxReasonRunes, "description": "可选终止原因"},
				"actor":       map[string]any{"type": "string", "description": "可选执行人/请求人"},
			}, []string{"instance_id", "confirm"}),
			Annotations: map[string]any{"readOnlyHint": false, "destructiveHint": true, "idempotentHint": true},
		},
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mcp", s.handleRPC)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","server":"` + ServerName + `","backend":"` + s.cloud.Backend() + `"}`))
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
	var (
		data map[string]any
		err  error
	)
	switch p.Name {
	case "simcloud.instance_create":
		data, err = s.createInstance(p.Arguments)
	case "simcloud.instance_list":
		data, err = s.listInstances(p.Arguments)
	case "simcloud.instance_terminate":
		data, err = s.terminateInstance(p.Arguments)
	default:
		return nil, &rpcError{Code: -32602, Message: "unknown tool: " + p.Name}
	}
	if err != nil {
		return errorResult(err.Error()), nil
	}
	return successResult(data), nil
}

func argString(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func argInt(m map[string]any, key string) (int, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		if n != float64(int(n)) {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	}
	return 0, false
}

func (s *Server) createInstance(args map[string]any) (map[string]any, error) {
	cpu, ok := argInt(args, "cpu")
	if !ok {
		return nil, errors.New("cpu is required and must be an integer")
	}
	memoryGB, ok := argInt(args, "memory_gb")
	if !ok {
		return nil, errors.New("memory_gb is required and must be an integer")
	}
	inst, err := s.cloud.Create(simcloud.Spec{
		CPU: cpu, MemoryGB: memoryGB,
		Purpose: argString(args, "purpose"), Environment: argString(args, "environment"),
	}, argString(args, "actor"))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"simulated": true,
		"backend":   s.cloud.Backend(),
		"operation": "instance.create",
		"instance":  inst,
		"evidence": map[string]any{
			"operation": "instance.create", "instance_id": inst.ID, "status": inst.Status,
			"spec": map[string]any{
				"cpu": inst.CPU, "memory_gb": inst.MemoryGB, "purpose": inst.Purpose, "environment": inst.Environment,
			},
			"created_at_ms": inst.CreatedAtMs, "simulated": true, "backend": s.cloud.Backend(),
		},
	}, nil
}

func (s *Server) listInstances(args map[string]any) (map[string]any, error) {
	statusFilter := argString(args, "status")
	list, err := s.cloud.List(statusFilter)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"simulated": true,
		"backend":   s.cloud.Backend(),
		"operation": "instance.list",
		"count":     len(list),
		"instances": list,
		"evidence": map[string]any{
			"operation": "instance.list", "status_filter": statusFilter, "count": len(list),
			"simulated": true, "backend": s.cloud.Backend(),
		},
	}, nil
}

func (s *Server) terminateInstance(args map[string]any) (map[string]any, error) {
	confirm, ok := args["confirm"].(bool)
	if !ok || !confirm {
		return nil, errors.New("strong_confirmation_required: confirm must be true to terminate an instance")
	}
	id := argString(args, "instance_id")
	if id == "" {
		return nil, errors.New("instance_id is required")
	}
	inst, err := s.cloud.Terminate(id, argString(args, "actor"), argString(args, "reason"))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"simulated":  true,
		"backend":    s.cloud.Backend(),
		"operation":  "instance.terminate",
		"instance":   inst,
		"terminated": true,
		"evidence": map[string]any{
			"operation": "instance.terminate", "instance_id": inst.ID,
			"status_before": simcloud.StatusRunning, "status_after": inst.Status,
			"confirmed": true, "terminated_at_ms": inst.TerminatedAtMs,
			"reason": inst.TerminateReason, "simulated": true, "backend": s.cloud.Backend(),
		},
	}, nil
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
