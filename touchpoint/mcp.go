package touchpoint

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agentos/shared/obs"
)

type MCPClient struct {
	URL string
	hc  *http.Client
	id  atomic.Int64
}

func NewMCPClient(url string, timeoutMs int) *MCPClient {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	return &MCPClient{URL: url, hc: &http.Client{Timeout: time.Duration(timeoutMs) * time.Millisecond}}
}

type MCPTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations map[string]any  `json:"annotations"`
}

type MCPToolResult struct {
	Content           []map[string]any `json:"content"`
	StructuredContent any              `json:"structuredContent"`
	IsError           bool             `json:"isError"`
}

func (r *MCPToolResult) RawText() string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	for _, c := range r.Content {
		if t, ok := c["text"].(string); ok {
			if b.Len() > 0 {
				b.WriteString(" | ")
			}
			b.WriteString(t)
		}
	}
	return b.String()
}

type mcpRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type mcpRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *MCPClient) rpc(ctx context.Context, method string, params any, out any) error {
	id := c.id.Add(1)
	body, err := json.Marshal(mcpRPCRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	obs.InjectTraceparent(ctx, req.Header)
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("mcp server returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var rpc mcpRPCResponse
	if err := json.Unmarshal(raw, &rpc); err != nil {
		return fmt.Errorf("mcp response invalid json: %w", err)
	}
	if rpc.Error != nil {
		return fmt.Errorf("mcp error %d: %s", rpc.Error.Code, rpc.Error.Message)
	}
	if out != nil && len(rpc.Result) > 0 {
		if err := json.Unmarshal(rpc.Result, out); err != nil {
			return fmt.Errorf("mcp result decode: %w", err)
		}
	}
	return nil
}

func (c *MCPClient) Discover(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	if err := c.rpc(ctx, "server/discover", map[string]any{}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *MCPClient) ListTools(ctx context.Context) ([]MCPTool, error) {
	var out struct {
		Tools []MCPTool `json:"tools"`
	}
	if err := c.rpc(ctx, "tools/list", map[string]any{}, &out); err != nil {
		return nil, err
	}
	return out.Tools, nil
}

func (c *MCPClient) CallTool(ctx context.Context, name string, args map[string]any) (*MCPToolResult, error) {
	return c.CallToolWithMeta(ctx, name, args, nil)
}

func (c *MCPClient) CallToolWithMeta(ctx context.Context, name string, args map[string]any, meta map[string]any) (*MCPToolResult, error) {
	if args == nil {
		args = map[string]any{}
	}
	start := time.Now()
	ctx, span := obs.StartSpan(ctx, "mcp.call", "touchpoint.mcp", map[string]string{"tool": name})
	var out MCPToolResult
	params := map[string]any{"name": name, "arguments": args}
	if len(meta) > 0 {
		params["_meta"] = map[string]any{"agentos": meta}
	}
	err := c.rpc(ctx, "tools/call", params, &out)
	outcome := "ok"
	status := "ok"
	if err != nil {
		outcome = "error"
		status = "error"
	} else if out.IsError {
		outcome = "tool_error"
		status = "error"
	}
	rec := obs.Default()
	rec.Counter("agentos.mcp.calls", map[string]string{"tool": name, "outcome": outcome}, 1)
	rec.Observe("agentos.mcp.latency_ms", map[string]string{"tool": name, "outcome": outcome}, float64(time.Since(start).Microseconds())/1000.0)
	span.SetAttr("outcome", outcome)
	span.End(status)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *MCPClient) Probe(ctx context.Context) error {
	_, err := c.Discover(ctx)
	return err
}

var errCircuitOpen = errors.New("circuit_open")

const (
	tcbStateClosed   = "closed"
	tcbStateOpen     = "open"
	tcbStateHalfOpen = "half_open"
)

type toolBreakerEntry struct {
	failures      int
	state         string
	openUntilMs   int64
	probeInFlight bool
}

type toolCircuitBreaker struct {
	touchpointID string
	enabled      bool
	threshold    int
	openMs       int64
	now          func() time.Time
	mu           sync.Mutex
	entries      map[string]*toolBreakerEntry
}

func newToolCircuitBreaker(touchpointID string, cfg CircuitBreakerConfig, now func() time.Time) *toolCircuitBreaker {
	if now == nil {
		now = time.Now
	}
	return &toolCircuitBreaker{
		touchpointID: touchpointID,
		enabled:      cfg.Enabled,
		threshold:    cfg.EffectiveFailureThreshold(),
		openMs:       cfg.EffectiveOpenMs(),
		now:          now,
		entries:      map[string]*toolBreakerEntry{},
	}
}

func (b *toolCircuitBreaker) enabledNow() bool { return b != nil && b.enabled }

type toolBreakerPermit struct {
	b       *toolCircuitBreaker
	tool    string
	tracked bool
	probe   bool
	done    bool
}

func (p *toolBreakerPermit) success() {
	if p == nil || !p.tracked || p.done {
		return
	}
	p.done = true
	p.b.recordSuccess(p.tool)
}

func (p *toolBreakerPermit) failure() {
	if p == nil || !p.tracked || p.done {
		return
	}
	p.done = true
	p.b.recordFailure(p.tool, p.probe)
}

func (p *toolBreakerPermit) release() {
	if p == nil || !p.tracked || p.done {
		return
	}
	p.done = true
	if p.probe {
		p.b.releaseProbe(p.tool)
	}
}

func (b *toolCircuitBreaker) allow(tool string, probeEligible bool) (*toolBreakerPermit, error) {
	if !b.enabledNow() {
		return &toolBreakerPermit{}, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	nowMs := b.now().UnixMilli()
	e := b.entries[tool]
	if e == nil {
		e = &toolBreakerEntry{state: tcbStateClosed}
		b.entries[tool] = e
	}
	switch e.state {
	case tcbStateClosed, "":
		return &toolBreakerPermit{b: b, tool: tool, tracked: true}, nil
	case tcbStateOpen:
		if nowMs < e.openUntilMs || !probeEligible {
			b.event(tool, "rejected")
			return nil, errCircuitOpen
		}
		e.state = tcbStateHalfOpen
		e.probeInFlight = true
		return &toolBreakerPermit{b: b, tool: tool, tracked: true, probe: true}, nil
	case tcbStateHalfOpen:
		if !probeEligible || e.probeInFlight {
			b.event(tool, "rejected")
			return nil, errCircuitOpen
		}
		e.probeInFlight = true
		return &toolBreakerPermit{b: b, tool: tool, tracked: true, probe: true}, nil
	default:
		e.state = tcbStateClosed
		return &toolBreakerPermit{b: b, tool: tool, tracked: true}, nil
	}
}

func (b *toolCircuitBreaker) event(tool, event string) {
	obs.Default().Counter("agentos.touchpoint.circuit_breaker", map[string]string{
		"touchpoint_id": b.touchpointID, "tool": tool, "event": event,
	}, 1)
}

func (b *toolCircuitBreaker) recordSuccess(tool string) {
	b.mu.Lock()
	wasProbe := false
	if e := b.entries[tool]; e != nil && e.state == tcbStateHalfOpen {
		wasProbe = true
	}
	delete(b.entries, tool)
	b.mu.Unlock()
	if wasProbe {
		b.event(tool, "probe_success")
	}
}

func (b *toolCircuitBreaker) recordFailure(tool string, probe bool) {
	b.mu.Lock()
	e := b.entries[tool]
	if e == nil {
		e = &toolBreakerEntry{state: tcbStateClosed}
		b.entries[tool] = e
	}
	nowMs := b.now().UnixMilli()
	opened := false
	if probe || e.state == tcbStateHalfOpen {
		e.state = tcbStateOpen
		e.openUntilMs = nowMs + b.openMs
		e.probeInFlight = false
		opened = true
	} else {
		e.failures++
		if e.failures >= b.threshold {
			e.state = tcbStateOpen
			e.openUntilMs = nowMs + b.openMs
			e.probeInFlight = false
			opened = true
		}
	}
	b.mu.Unlock()
	if opened {
		b.event(tool, "opened")
	}
	if probe {
		if opened {
			b.event(tool, "probe_failure")
		} else {
			b.event(tool, "probe_neutral")
		}
	}
}

func (b *toolCircuitBreaker) releaseProbe(tool string) {
	b.mu.Lock()
	if e := b.entries[tool]; e != nil && e.state == tcbStateHalfOpen {
		e.probeInFlight = false
	}
	b.mu.Unlock()
}

func (b *toolCircuitBreaker) state(tool string) string {
	if !b.enabledNow() {
		return "disabled"
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entries[tool]
	if e == nil || e.state == "" {
		return tcbStateClosed
	}
	return e.state
}

func (b *toolCircuitBreaker) failureCount(tool string) int {
	if !b.enabledNow() {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entries[tool]
	if e == nil {
		return 0
	}
	return e.failures
}
