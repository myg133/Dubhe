package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	sys "agentos/demo/system"
	"agentos/shared/obs"
)

const ProtocolVersion = "2026-07-28"

type Server struct {
	baseURL string
	client  *http.Client
}

func New(baseURL string) *Server {
	return &Server{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  &http.Client{Timeout: 5 * time.Second},
	}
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

func (s *Server) Tools() []Tool {
	return []Tool{
		{
			Name:        "alerting.list_alerts",
			Description: "列出当前告警；可按状态过滤（firing/resolved）。只读。",
			InputSchema: objSchema(map[string]any{
				"status": map[string]any{"type": "string", "description": "firing 或 resolved"},
			}, nil),
			Annotations: map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true},
		},
		{
			Name:        "alerting.get_alert",
			Description: "按 alert_id 查询单条告警及其关联工单。只读。",
			InputSchema: objSchema(map[string]any{
				"alert_id": map[string]any{"type": "string"},
			}, []string{"alert_id"}),
			Annotations: map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true},
		},
		{
			Name:        "alerting.get_ticket",
			Description: "按 ticket_id 查询工单详情（状态与已发生的操作）。只读。",
			InputSchema: objSchema(map[string]any{
				"ticket_id": map[string]any{"type": "string"},
			}, []string{"ticket_id"}),
			Annotations: map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true},
		},
		{
			Name:        "alerting.ack_ticket",
			Description: "确认（ack）一张处于 open 状态的工单。可逆写，必须经审批并提供幂等键；重复确认不会重复产生副作用。",
			InputSchema: objSchema(map[string]any{
				"ticket_id": map[string]any{"type": "string"},
				"actor":     map[string]any{"type": "string", "description": "执行人/请求人"},
				"note":      map[string]any{"type": "string"},
			}, []string{"ticket_id"}),
			Annotations: map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true},
		},
		{
			Name:        "alerting.reopen_ticket",
			Description: "将已确认（acknowledged）的工单恢复为 open，作为 ack_ticket 的反向补偿操作。可逆写，必须经审批并提供幂等键。",
			InputSchema: objSchema(map[string]any{
				"ticket_id": map[string]any{"type": "string"},
				"actor":     map[string]any{"type": "string"},
				"note":      map[string]any{"type": "string"},
			}, []string{"ticket_id"}),
			Annotations: map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true},
		},
		{
			Name:        "alerting.close_ticket",
			Description: "关闭一张工单。不可逆写，必须经审批（双人）并提供幂等键。",
			InputSchema: objSchema(map[string]any{
				"ticket_id":  map[string]any{"type": "string"},
				"actor":      map[string]any{"type": "string"},
				"resolution": map[string]any{"type": "string"},
			}, []string{"ticket_id"}),
			Annotations: map[string]any{"readOnlyHint": false, "destructiveHint": true, "idempotentHint": true},
		},
	}
}

func objSchema(props map[string]any, required []string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mcp", s.handleRPC)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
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
			"serverInfo":      map[string]any{"name": "agentos-demo-alerting-mcp", "version": "0.1.0"},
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
	case "alerting.list_alerts":
		status, _ := p.Arguments["status"].(string)
		data, err = s.httpJSON(ctx, http.MethodGet, "/api/alerts", nil)
		if err == nil {
			if status != "" {
				var alerts []any
				if raw, ok := data["alerts"].([]any); ok {
					for _, it := range raw {
						if m, ok := it.(map[string]any); ok && m["status"] == status {
							alerts = append(alerts, it)
						}
					}
				}
				if alerts == nil {
					alerts = []any{}
				}
				data = map[string]any{"alerts": alerts}
			}
		}
	case "alerting.get_alert":
		id := argString(p.Arguments, "alert_id")
		if id == "" {
			return errorResult("alert_id is required"), nil
		}
		data, err = s.httpJSON(ctx, http.MethodGet, "/api/alerts/"+id, nil)
	case "alerting.get_ticket":
		id := argString(p.Arguments, "ticket_id")
		if id == "" {
			return errorResult("ticket_id is required"), nil
		}
		data, err = s.httpJSON(ctx, http.MethodGet, "/api/tickets/"+id, nil)
	case "alerting.ack_ticket":
		id := argString(p.Arguments, "ticket_id")
		if id == "" {
			return errorResult("ticket_id is required"), nil
		}
		data, err = s.httpJSON(ctx, http.MethodPost, "/api/tickets/"+id+"/ack", map[string]any{
			"actor": argString(p.Arguments, "actor"),
			"note":  argString(p.Arguments, "note"),
		})
	case "alerting.reopen_ticket":
		id := argString(p.Arguments, "ticket_id")
		if id == "" {
			return errorResult("ticket_id is required"), nil
		}
		data, err = s.httpJSON(ctx, http.MethodPost, "/api/tickets/"+id+"/reopen", map[string]any{
			"actor": argString(p.Arguments, "actor"),
			"note":  argString(p.Arguments, "note"),
		})
	case "alerting.close_ticket":
		id := argString(p.Arguments, "ticket_id")
		if id == "" {
			return errorResult("ticket_id is required"), nil
		}
		data, err = s.httpJSON(ctx, http.MethodPost, "/api/tickets/"+id+"/close", map[string]any{
			"actor":      argString(p.Arguments, "actor"),
			"resolution": argString(p.Arguments, "resolution"),
		})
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
			return s
		}
	}
	return ""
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

func (s *Server) httpJSON(ctx context.Context, method, path string, body any) (map[string]any, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.baseURL+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	obs.InjectTraceparent(ctx, req.Header)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if resp.StatusCode >= 300 {
		msg := fmt.Sprintf("demo system returned HTTP %d", resp.StatusCode)
		if m != nil {
			if e, ok := m["message"].(string); ok && e != "" {
				msg = fmt.Sprintf("%s: %s", msg, e)
			}
		}
		return nil, errors.New(msg)
	}
	if m == nil {
		return map[string]any{}, nil
	}
	return m, nil
}

var _ = sys.New
