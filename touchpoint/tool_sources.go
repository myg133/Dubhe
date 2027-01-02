package touchpoint

import (
	"context"
	"errors"

	"agentos/tool"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type upstreamSource struct {
	Name      string
	Legacy    bool
	TimeoutMs int
	client    *MCPClient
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

func buildUpstreamSources(cfg *Config) []upstreamSource {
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
		out = append(out, upstreamSource{Name: u.Name, TimeoutMs: timeout, client: NewMCPClient(u.URL, timeout)})
	}
	return out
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
		return e.TimeoutMs
	}
	return t.cfg.MCPTimeoutMs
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

func invokeHandlerSafe(handler tool.Handler, ctx context.Context, req tool.Request) (res *tool.Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			res = nil
			err = errors.New("tool_panic: handler panic")
		}
	}()
	return handler(ctx, req)
}

func (t *Touchpoint) probeUpstreams(ctx context.Context) error {
	for _, u := range t.upstreams {
		client := u.mcpClient(t)
		if client == nil {
			return errors.New("mcp client not configured")
		}
		if err := client.Probe(ctx); err != nil {
			return err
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
