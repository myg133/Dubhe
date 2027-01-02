package touchpoint

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agentos/shared/obs"
)

const (
	MCPProtocolVersion = "2026-07-28"
	mcpClientName      = "agentos-touchpoint"
	mcpClientVersion   = "0.1.0"
	mcpResponseLimit   = 1 << 20
)

var errMCPRedirect = errors.New("mcp redirect not allowed")

type mcpProtocolError struct {
	msg string
}

func (e *mcpProtocolError) Error() string { return e.msg }

func protocolError(format string, args ...any) error {
	return &mcpProtocolError{msg: fmt.Sprintf(format, args...)}
}

type mcpRPCError struct {
	Code int
}

func (e *mcpRPCError) Error() string {
	return fmt.Sprintf("mcp error %d", e.Code)
}

type mcpStatusError struct {
	Status int
	Code   int
}

func (e *mcpStatusError) Error() string {
	if e.Code != 0 {
		return fmt.Sprintf("mcp server returned HTTP %d: mcp error %d", e.Status, e.Code)
	}
	return fmt.Sprintf("mcp server returned HTTP %d", e.Status)
}

type mcpUnavailableError struct {
	Status int
}

func (e *mcpUnavailableError) Error() string {
	return fmt.Sprintf("mcp upstream unavailable: HTTP %d", e.Status)
}

type MCPClient struct {
	URL            string
	hc             *http.Client
	id             atomic.Int64
	modern         atomic.Bool
	headerProvider func(ctx context.Context) (map[string]string, error)
}

func NewMCPClient(url string, timeoutMs int) *MCPClient {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	if timeoutMs > maxToolTimeoutMs {
		timeoutMs = maxToolTimeoutMs
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	hc := &http.Client{
		Timeout:   time.Duration(timeoutMs) * time.Millisecond,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return errMCPRedirect
		},
	}
	return &MCPClient{URL: url, hc: hc}
}

func (c *MCPClient) SetHeaderProvider(fn func(ctx context.Context) (map[string]string, error)) {
	c.headerProvider = fn
}

func isRetryableMCPError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errMCPRedirect) {
		return false
	}
	var uerr *url.Error
	if errors.As(err, &uerr) {
		if errors.Is(uerr.Err, errMCPRedirect) {
			return false
		}
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var unavailable *mcpUnavailableError
	return errors.As(err, &unavailable)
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
		Code int `json:"code"`
	} `json:"error"`
}

func standardMCPMeta() map[string]any {
	return map[string]any{
		"io.modelcontextprotocol/protocolVersion":    MCPProtocolVersion,
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": mcpClientName, "version": mcpClientVersion},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
}

func normalizeMCPParams(params any) (map[string]any, error) {
	out := map[string]any{}
	if params != nil {
		src, ok := params.(map[string]any)
		if !ok {
			return nil, protocolError("mcp params must be an object")
		}
		for k, v := range src {
			out[k] = v
		}
	}
	meta := map[string]any{}
	if existing, ok := out["_meta"]; ok {
		src, ok := existing.(map[string]any)
		if !ok {
			return nil, protocolError("mcp params._meta must be an object")
		}
		for k, v := range src {
			meta[k] = v
		}
	}
	for k, v := range standardMCPMeta() {
		meta[k] = v
	}
	out["_meta"] = meta
	return out, nil
}

func mcpRequestName(method string, params map[string]any) (string, bool) {
	key := ""
	switch method {
	case "tools/call", "prompts/get":
		key = "name"
	case "resources/read":
		key = "uri"
	default:
		return "", false
	}
	v, ok := params[key].(string)
	if !ok || v == "" {
		return "", false
	}
	return v, true
}

func validateMCPMethodParams(method string, params map[string]any) error {
	if method != "tools/call" {
		return nil
	}
	name, ok := params["name"].(string)
	if !ok || strings.TrimSpace(name) == "" {
		return protocolError("mcp tools/call requires params.name")
	}
	return nil
}

func (c *MCPClient) applyRequestHeaders(ctx context.Context, req *http.Request, method string, params map[string]any) error {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", MCPProtocolVersion)
	req.Header.Set("Mcp-Method", method)
	if name, ok := mcpRequestName(method, params); ok {
		if strings.ContainsAny(name, "\r\n") {
			return protocolError("mcp name is not a valid header value")
		}
		req.Header.Set("Mcp-Name", name)
	}
	if c.headerProvider != nil {
		headers, herr := c.headerProvider(ctx)
		if herr != nil {
			return herr
		}
		for k, v := range headers {
			if !validHTTPHeaderName(k) || !validHTTPHeaderValue(v) || isReservedUpstreamHeader(k) {
				return protocolError("mcp header provider returned invalid or reserved header")
			}
			req.Header.Set(k, v)
		}
	}
	obs.InjectTraceparent(ctx, req.Header)
	return nil
}

func classifyMCPTransportError(err error) error {
	if errors.Is(err, errMCPRedirect) {
		return fmt.Errorf("mcp redirect blocked: %w", errMCPRedirect)
	}
	var uerr *url.Error
	if errors.As(err, &uerr) && errors.Is(uerr.Err, errMCPRedirect) {
		return fmt.Errorf("mcp redirect blocked: %w", errMCPRedirect)
	}
	return err
}

func readMCPResponseBody(resp *http.Response) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, mcpResponseLimit+1))
	if err != nil {
		return nil, protocolError("mcp response read failed")
	}
	if len(raw) > mcpResponseLimit {
		return nil, protocolError("mcp response too large")
	}
	return raw, nil
}

func decodeMCPResponse(raw []byte, out any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return protocolError("mcp response empty body")
	}
	var rpc mcpRPCResponse
	if err := json.Unmarshal(raw, &rpc); err != nil {
		return protocolError("mcp response invalid json")
	}
	if rpc.Error != nil {
		return &mcpRPCError{Code: rpc.Error.Code}
	}
	if out != nil && len(rpc.Result) > 0 {
		if err := json.Unmarshal(rpc.Result, out); err != nil {
			return protocolError("mcp result decode failed")
		}
	}
	return nil
}

func classifyMCPHTTPError(status int, raw []byte, readErr error) error {
	if status >= 500 {
		return &mcpUnavailableError{Status: status}
	}
	if status >= 300 {
		if readErr != nil {
			return &mcpStatusError{Status: status}
		}
		return parseMCPStatusError(status, raw)
	}
	if readErr != nil {
		return readErr
	}
	return nil
}

func (c *MCPClient) rpc(ctx context.Context, method string, params any, out any) error {
	norm, err := normalizeMCPParams(params)
	if err != nil {
		return err
	}
	if err := validateMCPMethodParams(method, norm); err != nil {
		return err
	}
	id := c.id.Add(1)
	body, err := json.Marshal(mcpRPCRequest{JSONRPC: "2.0", ID: id, Method: method, Params: norm})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if err := c.applyRequestHeaders(ctx, req, method, norm); err != nil {
		return err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		if resp != nil && resp.StatusCode >= 300 {
			return &mcpStatusError{Status: resp.StatusCode}
		}
		return classifyMCPTransportError(err)
	}
	defer resp.Body.Close()
	raw, readErr := readMCPResponseBody(resp)
	if statusErr := classifyMCPHTTPError(resp.StatusCode, raw, readErr); statusErr != nil {
		return statusErr
	}
	return decodeMCPResponse(raw, out)
}

func parseMCPStatusError(status int, raw []byte) error {
	var rpc mcpRPCResponse
	if len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, &rpc) == nil && rpc.Error != nil {
		return &mcpStatusError{Status: status, Code: rpc.Error.Code}
	}
	return &mcpStatusError{Status: status}
}

func validateModernResultEnvelope(obj map[string]any, label string, requireCapabilities bool) error {
	rt, ok := obj["resultType"].(string)
	if !ok || rt != "complete" {
		return protocolError("mcp %s resultType invalid", label)
	}
	if requireCapabilities {
		if _, ok := obj["capabilities"].(map[string]any); !ok {
			return protocolError("mcp %s capabilities invalid", label)
		}
	}
	ttl, ok := obj["ttlMs"].(float64)
	if !ok || ttl < 0 {
		return protocolError("mcp %s ttlMs invalid", label)
	}
	if _, ok := obj["cacheScope"].(string); !ok {
		return protocolError("mcp %s cacheScope invalid", label)
	}
	return nil
}

func stringSliceFromAny(v any) ([]string, bool) {
	switch arr := v.(type) {
	case []string:
		return append([]string(nil), arr...), true
	case []any:
		out := make([]string, 0, len(arr))
		for _, item := range arr {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	default:
		return nil, false
	}
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func (c *MCPClient) parseDiscoverResult(raw json.RawMessage) (map[string]any, error) {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, protocolError("mcp discover result invalid")
	}
	_, hasSupported := obj["supportedVersions"]
	_, hasResultType := obj["resultType"]
	if hasSupported || hasResultType {
		versionsRaw, ok := obj["supportedVersions"]
		if !ok {
			return nil, protocolError("mcp discover result missing supportedVersions")
		}
		versions, ok := stringSliceFromAny(versionsRaw)
		if !ok || !containsString(versions, MCPProtocolVersion) {
			return nil, protocolError("mcp unsupported protocol version")
		}
		if err := validateModernResultEnvelope(obj, "discover", true); err != nil {
			return nil, err
		}
		c.modern.Store(true)
		return obj, nil
	}
	pv, ok := obj["protocolVersion"].(string)
	if !ok || pv == "" {
		return nil, protocolError("mcp discover result missing protocol version")
	}
	if pv != MCPProtocolVersion {
		return nil, protocolError("mcp unsupported protocol version")
	}
	c.modern.Store(false)
	return obj, nil
}

func (c *MCPClient) Discover(ctx context.Context) (map[string]any, error) {
	var raw json.RawMessage
	if err := c.rpc(ctx, "server/discover", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	return c.parseDiscoverResult(raw)
}

func (c *MCPClient) parseListToolsResult(raw json.RawMessage) ([]MCPTool, error) {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, protocolError("mcp tools/list result invalid")
	}
	toolsRaw, exists := obj["tools"]
	if !exists || toolsRaw == nil {
		return nil, protocolError("mcp tools/list result missing tools")
	}
	if c.modern.Load() {
		if err := validateModernResultEnvelope(obj, "tools/list", false); err != nil {
			return nil, err
		}
	} else if _, ok := obj["resultType"]; ok {
		if err := validateModernResultEnvelope(obj, "tools/list", false); err != nil {
			return nil, err
		}
	}
	b, err := json.Marshal(toolsRaw)
	if err != nil {
		return nil, protocolError("mcp tools/list tools invalid")
	}
	var tools []MCPTool
	if err := json.Unmarshal(b, &tools); err != nil || tools == nil {
		return nil, protocolError("mcp tools/list tools invalid")
	}
	return tools, nil
}

func (c *MCPClient) ListTools(ctx context.Context) ([]MCPTool, error) {
	var raw json.RawMessage
	if err := c.rpc(ctx, "tools/list", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	return c.parseListToolsResult(raw)
}

func validateCallToolResultType(obj map[string]json.RawMessage, modern bool) error {
	rtRaw, hasRT := obj["resultType"]
	if !hasRT {
		if modern {
			return protocolError("mcp tools/call result missing resultType")
		}
		return nil
	}
	var rt string
	if err := json.Unmarshal(rtRaw, &rt); err != nil {
		return protocolError("mcp tools/call resultType invalid")
	}
	if rt == "input_required" {
		return protocolError("mcp input_required not supported")
	}
	if rt != "complete" {
		return protocolError("mcp tools/call resultType invalid")
	}
	return nil
}

func decodeCallToolFields(obj map[string]json.RawMessage, res *MCPToolResult) error {
	if contentRaw, ok := obj["content"]; ok {
		if string(bytes.TrimSpace(contentRaw)) == "null" {
			return protocolError("mcp tools/call content invalid")
		}
		if err := json.Unmarshal(contentRaw, &res.Content); err != nil {
			return protocolError("mcp tools/call content invalid")
		}
	}
	if sc, ok := obj["structuredContent"]; ok {
		if err := json.Unmarshal(sc, &res.StructuredContent); err != nil {
			return protocolError("mcp tools/call structuredContent invalid")
		}
	}
	if isErr, ok := obj["isError"]; ok {
		if err := json.Unmarshal(isErr, &res.IsError); err != nil {
			return protocolError("mcp tools/call isError invalid")
		}
	}
	return nil
}

func (c *MCPClient) parseCallToolResult(raw json.RawMessage) (*MCPToolResult, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, protocolError("mcp tools/call result invalid")
	}
	modern := c.modern.Load()
	if err := validateCallToolResultType(obj, modern); err != nil {
		return nil, err
	}
	if modern {
		if _, ok := obj["content"]; !ok {
			return nil, protocolError("mcp tools/call result missing content")
		}
	}
	res := &MCPToolResult{}
	if err := decodeCallToolFields(obj, res); err != nil {
		return nil, err
	}
	return res, nil
}

func (c *MCPClient) CallTool(ctx context.Context, name string, args map[string]any) (*MCPToolResult, error) {
	return c.CallToolWithMeta(ctx, name, args, nil)
}

func (c *MCPClient) CallToolWithMeta(ctx context.Context, name string, args map[string]any, meta map[string]any) (*MCPToolResult, error) {
	if strings.TrimSpace(name) == "" {
		return nil, protocolError("mcp tools/call requires tool name")
	}
	if args == nil {
		args = map[string]any{}
	}
	start := time.Now()
	ctx, span := obs.StartSpan(ctx, "mcp.call", "touchpoint.mcp", map[string]string{"tool": name})
	params := map[string]any{"name": name, "arguments": args}
	if len(meta) > 0 {
		params["_meta"] = map[string]any{"agentos": meta}
	}
	var raw json.RawMessage
	err := c.rpc(ctx, "tools/call", params, &raw)
	var out *MCPToolResult
	if err == nil {
		out, err = c.parseCallToolResult(raw)
	}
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
	return out, nil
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
