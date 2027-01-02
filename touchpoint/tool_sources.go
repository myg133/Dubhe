package touchpoint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"agentos/tool"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type upstreamSource struct {
	Name       string
	Legacy     bool
	TimeoutMs  int
	HeadersRef string
	client     *MCPClient
}

func (u upstreamSource) mcpClient(t *Touchpoint) *MCPClient {
	if u.Legacy {
		return t.mcp
	}
	return u.client
}

func newLegacyMCPClient(cfg *Config) *MCPClient {
	if cfg.MCPServerURL == "" {
		return nil
	}
	return NewMCPClient(cfg.MCPServerURL, cfg.MCPTimeoutMs)
}

func (t *Touchpoint) buildUpstreamSources() []upstreamSource {
	cfg := t.cfg
	if cfg.MCPServerURL != "" {
		return []upstreamSource{{Name: cfg.MCPServerName, Legacy: true, TimeoutMs: cfg.MCPTimeoutMs}}
	}
	out := make([]upstreamSource, 0, len(cfg.MCPUpstreams))
	for _, u := range cfg.MCPUpstreams {
		if !u.EffectiveEnabled() {
			continue
		}
		timeout := u.TimeoutMs
		if timeout <= 0 {
			timeout = cfg.MCPTimeoutMs
		}
		if timeout <= 0 {
			timeout = 5000
		}
		if timeout > maxToolTimeoutMs {
			timeout = maxToolTimeoutMs
		}
		client := NewMCPClient(u.URL, timeout)
		if u.HeadersRef != "" {
			up := u
			client.SetHeaderProvider(func(ctx context.Context) (map[string]string, error) {
				return t.resolveUpstreamHeaders(ctx, up.Name, up.HeadersRef)
			})
		}
		out = append(out, upstreamSource{Name: u.Name, TimeoutMs: timeout, HeadersRef: u.HeadersRef, client: client})
	}
	return out
}

var reservedUpstreamHeaders = map[string]bool{
	"host": true, "content-length": true, "connection": true, "transfer-encoding": true,
	"upgrade": true, "accept": true, "content-type": true, "traceparent": true,
	"te": true, "trailer": true, "proxy-connection": true, "keep-alive": true,
}

func isReservedUpstreamHeader(name string) bool {
	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, "mcp-") {
		return true
	}
	return reservedUpstreamHeaders[lower]
}

func validHTTPHeaderName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		switch c {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
			continue
		}
		return false
	}
	return true
}

func validHTTPHeaderValue(v string) bool {
	if v == "" || len(v) > 8192 {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 || v[i] == 0x7f {
			return false
		}
	}
	return true
}

func parseUpstreamHeaders(raw string) (map[string]string, error) {
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil || obj == nil || len(obj) == 0 {
		return nil, errors.New("invalid headers credential")
	}
	out := map[string]string{}
	seen := map[string]bool{}
	for k, v := range obj {
		s, ok := v.(string)
		if !ok || !validHTTPHeaderName(k) || !validHTTPHeaderValue(s) {
			return nil, errors.New("invalid headers credential")
		}
		lower := strings.ToLower(k)
		if isReservedUpstreamHeader(k) || seen[lower] {
			return nil, errors.New("invalid headers credential")
		}
		seen[lower] = true
		out[k] = s
	}
	return out, nil
}

func (t *Touchpoint) resolveUpstreamHeaders(ctx context.Context, upstream, ref string) (map[string]string, error) {
	cred, err := t.ResolveCredential(ctx, CredentialRequest{
		DeptID: t.cfg.OwnerDept, Connection: upstream, Name: ref,
	})
	if err != nil || cred == nil || strings.TrimSpace(cred.Value) == "" {
		return nil, toolSourceKindError(toolSourceKindCredentialUnavailable, "mcp_upstreams.%s.headers_ref credential unavailable", upstream)
	}
	headers, perr := parseUpstreamHeaders(cred.Value)
	if perr != nil {
		return nil, toolSourceKindError(toolSourceKindCredentialInvalid, "mcp_upstreams.%s.headers_ref credential invalid", upstream)
	}
	return headers, nil
}

func toolResultFromMCP(res *MCPToolResult) *tool.Result {
	if res == nil {
		return &tool.Result{}
	}
	return &tool.Result{
		Content:           res.Content,
		StructuredContent: res.StructuredContent,
		IsError:           res.IsError,
	}
}

func sideEffectLabel(se pb.ToolContract_SideEffect) string {
	switch se {
	case pb.ToolContract_READ_ONLY:
		return tool.SideEffectReadOnly
	case pb.ToolContract_REVERSIBLE_WRITE:
		return tool.SideEffectReversibleWrite
	case pb.ToolContract_IRREVERSIBLE_WRITE:
		return tool.SideEffectIrreversibleWrite
	default:
		return se.String()
	}
}

func toolEntryFromContract(src tool.Source, c *pb.ToolContract, handler tool.Handler, timeoutMs int) tool.Entry {
	return tool.Entry{
		Name:             c.Name,
		Source:           src,
		Description:      c.Description,
		InputSchema:      c.InputSchema,
		OutputSchema:     c.OutputSchema,
		SideEffect:       sideEffectLabel(c.SideEffect),
		Permissions:      append([]string(nil), c.Permissions...),
		Sensitivity:      c.Sensitivity,
		Idempotent:       c.Idempotent,
		Rollback:         c.Rollback,
		CompensationTool: c.CompensationTool,
		ToolVersion:      c.ToolVersion,
		Tags:             append([]string(nil), c.Tags...),
		TimeoutMs:        timeoutMs,
		Handler:          handler,
	}
}

func (t *Touchpoint) upstreamHandler(src upstreamSource) tool.Handler {
	return func(ctx context.Context, req tool.Request) (*tool.Result, error) {
		client := src.mcpClient(t)
		if client == nil {
			return nil, errors.New("mcp client not configured")
		}
		res, err := client.CallToolWithMeta(ctx, req.ToolName, req.Args, req.Meta)
		if err != nil {
			return nil, err
		}
		return toolResultFromMCP(res), nil
	}
}

func (t *Touchpoint) isNewUpstreamTool(name string) bool {
	entry, ok := t.registryEntry(name)
	return ok && entry.Source.Kind == tool.SourceUpstream && t.cfg.MCPServerURL == ""
}

func (t *Touchpoint) registryEntry(name string) (tool.Entry, bool) {
	if t == nil {
		return tool.Entry{}, false
	}
	t.manifestMu.RLock()
	defer t.manifestMu.RUnlock()
	if t.registry == nil {
		return tool.Entry{}, false
	}
	return t.registry.Get(name)
}

func (t *Touchpoint) registryLoaded() bool {
	if t == nil {
		return false
	}
	t.manifestMu.RLock()
	defer t.manifestMu.RUnlock()
	return t.registry != nil && t.registry.Len() > 0
}

func (t *Touchpoint) toolTimeoutMs(name string) int {
	if e, ok := t.registryEntry(name); ok && e.TimeoutMs > 0 {
		return clampToolTimeoutMs(e.TimeoutMs)
	}
	return clampToolTimeoutMs(t.cfg.MCPTimeoutMs)
}

func clampToolTimeoutMs(v int) int {
	if v <= 0 {
		return 5000
	}
	if v > maxToolTimeoutMs {
		return maxToolTimeoutMs
	}
	return v
}

func (t *Touchpoint) invokeTool(ctx context.Context, cmd *pb.Command, args map[string]any) (*tool.Result, error) {
	meta := toolCallMeta(cmd)
	if entry, ok := t.registryEntry(cmd.ToolName); ok && entry.Handler != nil {
		return invokeHandlerSafe(entry.Handler, ctx, tool.Request{ToolName: cmd.ToolName, Args: args, Meta: meta})
	}
	if t.mcp == nil {
		return nil, errors.New("mcp client not configured")
	}
	res, err := t.mcp.CallToolWithMeta(ctx, cmd.ToolName, args, meta)
	if err != nil {
		return nil, err
	}
	return toolResultFromMCP(res), nil
}

var errToolPanic = errors.New("tool_panic: handler panic")

func invokeHandlerSafe(handler tool.Handler, ctx context.Context, req tool.Request) (res *tool.Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			res = nil
			err = errToolPanic
		}
	}()
	return handler(ctx, req)
}

func (t *Touchpoint) probeUpstreams(ctx context.Context) error {
	for _, u := range t.upstreams {
		client := u.mcpClient(t)
		if client == nil {
			return fmt.Errorf("mcp upstream %s client not configured", u.Name)
		}
		if err := client.Probe(ctx); err != nil {
			return fmt.Errorf("mcp upstream %s: %w", u.Name, err)
		}
	}
	return nil
}

func (t *Touchpoint) toolsReady(probeErr error) bool {
	if !t.registryLoaded() {
		return false
	}
	return len(t.upstreams) == 0 || probeErr == nil
}

type mcpUpstreamTool struct {
	source upstreamSource
	tool   MCPTool
}
