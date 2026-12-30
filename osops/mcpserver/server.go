package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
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

func objSchema(props map[string]any, required []string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func (s *Server) Tools() []Tool {
	readOnlyAnnotations := map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true}
	tools := []Tool{
		{
			Name:        "osops.query_journal",
			Description: "只读查询 systemd journal 条目；按单元、时间窗（毫秒）与条数过滤，时间窗上限 24 小时、条数上限 200。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{
				"unit":     map[string]any{"type": "string", "description": "systemd 单元名，如 cron.service"},
				"since_ms": map[string]any{"type": "integer", "description": "起始时间（Unix 毫秒）；默认 now-15m；窗口上限 24h"},
				"until_ms": map[string]any{"type": "integer", "description": "结束时间（Unix 毫秒）；默认当前时间"},
				"limit":    map[string]any{"type": "integer", "description": "返回条数，默认 50，上限 200"},
			}, []string{"unit"}),
			Annotations: readOnlyAnnotations,
		},
		{
			Name:        "osops.unit_status",
			Description: "只读查询单个 systemd 单元状态（systemctl show/is-active/status）。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{
				"unit": map[string]any{"type": "string", "description": "systemd 单元名，如 cron.service"},
			}, []string{"unit"}),
			Annotations: readOnlyAnnotations,
		},
		{
			Name:        "osops.failed_units",
			Description: "只读列出 systemd 失败单元（systemctl list-units --state=failed）。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{}, nil),
			Annotations: readOnlyAnnotations,
		},
		{
			Name:        "osops.host_status",
			Description: "只读查询主机磁盘（df -h /）与内存（free）。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{}, nil),
			Annotations: readOnlyAnnotations,
		},
		{
			Name:        "osops.service_list",
			Description: "只读列出 systemd 服务单元（systemctl list-units --type=service --all）；返回总数与有界单元列表（默认 100 条，上限 200）。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{
				"limit": map[string]any{"type": "integer", "description": "返回条数，默认 100，上限 200"},
			}, nil),
			Annotations: readOnlyAnnotations,
		},
		{
			Name:        "osops.disk_mem_status",
			Description: "只读查询主机根分区磁盘（df -h /）、内存与 swap（free -k，含 used_pct/available_pct 水位）以及 RSS 占用最高的进程（默认 5 条，上限 10）。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{
				"top": map[string]any{"type": "integer", "description": "返回的 RSS Top 进程数，默认 5，上限 10"},
			}, nil),
			Annotations: readOnlyAnnotations,
		},
		{
			Name:        "osops.pacman_query",
			Description: "只读查询 pacman 本地包数据库：installed（已安装清单，pacman -Q）、info（单包详情，pacman -Qi）、search（在已安装包中搜索，pacman -Qs）、upgradable（可升级，pacman -Qu）；仅本地只读查询，不联网、不改数据库。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{
				"action":  map[string]any{"type": "string", "enum": []string{"installed", "info", "search", "upgradable"}, "description": "查询类型"},
				"package": map[string]any{"type": "string", "description": "info 必填：包名"},
				"query":   map[string]any{"type": "string", "description": "search 必填：已安装包搜索词"},
				"limit":   map[string]any{"type": "integer", "description": "installed/search 返回条数，默认 50，上限 200"},
			}, []string{"action"}),
			Annotations: readOnlyAnnotations,
		},
		{
			Name:        "osops.restart_unit",
			Description: "受控重启 systemd 服务；仅接受硬编码白名单 cron.service 与 rsyslog.service，其他单元名一律拒绝（硬白名单不可配置）。可逆写（REVERSIBLE_WRITE，S1），幂等键重复调用返回重放结果，重复重启收敛到 active；必须经审批并提供幂等键。",
			InputSchema: objSchema(map[string]any{
				"unit":            map[string]any{"type": "string", "enum": osops.RestartWhitelist(), "description": "仅允许 cron.service 或 rsyslog.service"},
				"idempotency_key": map[string]any{"type": "string", "description": "可选幂等键；重复键在 10 分钟内返回缓存结果不重复重启"},
			}, []string{"unit"}),
			Annotations: map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": true},
		},
	}
	if s.readOnly {
		filtered := make([]Tool, 0, len(tools))
		for _, tool := range tools {
			if tool.Name != "osops.restart_unit" {
				filtered = append(filtered, tool)
			}
		}
		return filtered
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
	case "osops.query_journal":
		data, err = s.queryJournal(ctx, p.Arguments)
	case "osops.unit_status":
		data, err = s.unitStatus(ctx, p.Arguments)
	case "osops.failed_units":
		data, err = s.failedUnits(ctx)
	case "osops.host_status":
		data, err = s.hostStatus(ctx)
	case "osops.service_list":
		data, err = s.serviceList(ctx, p.Arguments)
	case "osops.disk_mem_status":
		data, err = s.diskMemStatus(ctx, p.Arguments)
	case "osops.pacman_query":
		data, err = s.pacmanQuery(ctx, p.Arguments)
	case "osops.restart_unit":
		if s.readOnly {
			return nil, &rpcError{Code: -32602, Message: "unknown tool: " + p.Name}
		}
		data, err = s.restartUnit(ctx, p.Arguments)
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

func argInt64(m map[string]any, key string) (int64, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case string:
		i, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return i, err == nil
	}
	return 0, false
}

func (s *Server) queryJournal(ctx context.Context, args map[string]any) (map[string]any, error) {
	unit := argString(args, "unit")
	if !osops.ValidUnitName(unit) {
		return nil, fmt.Errorf("unit is required and must be a valid systemd unit name")
	}
	nowMs := s.now().UnixMilli()
	untilMs, ok := argInt64(args, "until_ms")
	if !ok || untilMs <= 0 {
		untilMs = nowMs
	}
	if untilMs > nowMs {
		untilMs = nowMs
	}
	sinceMs, ok := argInt64(args, "since_ms")
	if !ok || sinceMs <= 0 {
		sinceMs = untilMs - osops.DefaultJournalWindowMs
	}
	if sinceMs >= untilMs {
		return nil, fmt.Errorf("since_ms must be earlier than until_ms")
	}
	if untilMs-sinceMs > osops.MaxJournalWindowMs {
		sinceMs = untilMs - osops.MaxJournalWindowMs
	}
	limit := osops.DefaultJournalLimit
	if n, ok := argInt64(args, "limit"); ok {
		if n > 0 {
			limit = int(n)
		}
	}
	if limit > osops.MaxJournalLimit {
		limit = osops.MaxJournalLimit
	}
	sinceSec := sinceMs / 1000
	untilSec := (untilMs + 999) / 1000
	argsOut := []string{
		"--no-pager", "--output=json",
		"--unit", unit,
		"--since", "@" + strconv.FormatInt(sinceSec, 10),
		"--until", "@" + strconv.FormatInt(untilSec, 10),
		"--lines", strconv.Itoa(limit),
	}
	res := s.runner(ctx, osops.PathJournalctl, argsOut...)
	if res.Failed() && strings.TrimSpace(res.Stdout) == "" {
		return nil, fmt.Errorf("journalctl failed: %s", res.ErrorText())
	}
	records := osops.ParseJournalRecords(res.Stdout)
	entries := make([]osops.JournalEntry, 0, len(records))
	for _, rec := range records {
		if rec.TimestampMs < sinceMs || rec.TimestampMs > untilMs {
			continue
		}
		entries = append(entries, osops.ToJournalEntry(rec))
	}
	if len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	return map[string]any{
		"unit": unit, "since_ms": sinceMs, "until_ms": untilMs, "limit": limit,
		"count": len(entries), "entries": entries,
	}, nil
}

func (s *Server) unitStatus(ctx context.Context, args map[string]any) (map[string]any, error) {
	unit := argString(args, "unit")
	if !osops.ValidUnitName(unit) {
		return nil, fmt.Errorf("unit is required and must be a valid systemd unit name")
	}
	show := s.runner(ctx, osops.PathSystemctl,
		"show", unit, "--no-pager",
		"-p", "Id", "-p", "LoadState", "-p", "ActiveState", "-p", "SubState",
		"-p", "UnitFileState", "-p", "NRestarts", "-p", "ExecMainPID",
		"-p", "ActiveEnterTimestamp", "-p", "InactiveEnterTimestamp")
	if show.Failed() {
		return nil, fmt.Errorf("systemctl show failed: %s", show.ErrorText())
	}
	props := osops.ParseShowOutput(show.Stdout)
	isActiveRes := s.runner(ctx, osops.PathSystemctl, "is-active", unit)
	isActive := strings.TrimSpace(strings.Split(isActiveRes.Stdout, "\n")[0])
	if isActive == "" {
		isActive = props["ActiveState"]
	}
	statusRes := s.runner(ctx, osops.PathSystemctl, "status", unit, "--no-pager", "--lines=0")
	statusLine := ""
	for _, line := range strings.Split(statusRes.Stdout, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			statusLine = osops.TruncateText(line, osops.MaxJournalMessageRunes)
			break
		}
	}
	return map[string]any{
		"unit":                     unit,
		"is_active":                isActive,
		"load_state":               props["LoadState"],
		"active_state":             props["ActiveState"],
		"sub_state":                props["SubState"],
		"unit_file_state":          props["UnitFileState"],
		"n_restarts":               props["NRestarts"],
		"main_pid":                 props["ExecMainPID"],
		"active_enter_timestamp":   props["ActiveEnterTimestamp"],
		"inactive_enter_timestamp": props["InactiveEnterTimestamp"],
		"status_line":              statusLine,
	}, nil
}

func (s *Server) failedUnits(ctx context.Context) (map[string]any, error) {
	res := s.runner(ctx, osops.PathSystemctl, "list-units", "--state=failed", "--no-legend", "--plain", "--no-pager")
	if res.Failed() && strings.TrimSpace(res.Stdout) == "" {
		return nil, fmt.Errorf("systemctl list-units failed: %s", res.ErrorText())
	}
	units := osops.ParseFailedUnits(res.Stdout)
	return map[string]any{"count": len(units), "units": units}, nil
}

func (s *Server) hostStatus(ctx context.Context) (map[string]any, error) {
	dfRes := s.runner(ctx, osops.PathDF, "-h", "/")
	if dfRes.Failed() {
		return nil, fmt.Errorf("df failed: %s", dfRes.ErrorText())
	}
	freeRes := s.runner(ctx, osops.PathFree)
	if freeRes.Failed() {
		return nil, fmt.Errorf("free failed: %s", freeRes.ErrorText())
	}
	return map[string]any{
		"disk":   osops.ParseDFRoot(dfRes.Stdout),
		"memory": osops.ParseFreeOutput(freeRes.Stdout),
	}, nil
}

func capLimit(args map[string]any, key string, def, max int) int {
	limit := def
	if n, ok := argInt64(args, key); ok && n > 0 {
		limit = int(n)
	}
	if limit > max {
		limit = max
	}
	return limit
}

func parseKiB(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func boundedPackages(packages []osops.PacmanPackage, limit int) ([]osops.PacmanPackage, int) {
	total := len(packages)
	if total > limit {
		packages = packages[:limit]
	}
	return packages, total
}

func (s *Server) serviceList(ctx context.Context, args map[string]any) (map[string]any, error) {
	limit := capLimit(args, "limit", osops.DefaultServiceListLimit, osops.MaxServiceListUnits)
	res := s.runner(ctx, osops.PathSystemctl, "list-units", "--type=service", "--all", "--no-legend", "--plain", "--no-pager")
	if res.Failed() && strings.TrimSpace(res.Stdout) == "" {
		return nil, fmt.Errorf("systemctl list-units failed: %s", res.ErrorText())
	}
	units := osops.ParseServiceUnits(res.Stdout)
	total := len(units)
	if total > limit {
		units = units[:limit]
	}
	return map[string]any{"total": total, "count": len(units), "truncated": total > len(units), "limit": limit, "units": units}, nil
}

func (s *Server) diskMemStatus(ctx context.Context, args map[string]any) (map[string]any, error) {
	top := capLimit(args, "top", osops.DefaultTopProcesses, osops.MaxTopProcessLimit)
	dfRes := s.runner(ctx, osops.PathDF, "-h", "/")
	if dfRes.Failed() {
		return nil, fmt.Errorf("df failed: %s", dfRes.ErrorText())
	}
	freeRes := s.runner(ctx, osops.PathFree, "-k")
	if freeRes.Failed() {
		return nil, fmt.Errorf("free failed: %s", freeRes.ErrorText())
	}
	psRes := s.runner(ctx, osops.PathPS, "-eo", "pid,user,rss,pmem,comm", "--sort=-rss", "--no-headers")
	if psRes.Failed() {
		return nil, fmt.Errorf("ps failed: %s", psRes.ErrorText())
	}
	raw := osops.ParseFreeOutput(freeRes.Stdout)
	totalKiB := parseKiB(raw["total_kib"])
	availKiB := parseKiB(raw["available_kib"])
	swapTotalKiB := parseKiB(raw["swap_total_kib"])
	swapUsedKiB := parseKiB(raw["swap_used_kib"])
	memory := map[string]any{
		"total_kib": totalKiB, "available_kib": availKiB, "used_kib": parseKiB(raw["used_kib"]),
		"free_kib": parseKiB(raw["free_kib"]), "buff_cache_kib": parseKiB(raw["buff_cache_kib"]), "shared_kib": parseKiB(raw["shared_kib"]),
		"used_pct": osops.UsedPct(totalKiB, availKiB), "available_pct": osops.PercentOf(availKiB, totalKiB),
		"swap_total_kib": swapTotalKiB, "swap_used_kib": swapUsedKiB, "swap_free_kib": parseKiB(raw["swap_free_kib"]),
		"swap_used_pct": osops.PercentOf(swapUsedKiB, swapTotalKiB),
	}
	return map[string]any{
		"disk":          osops.ParseDFRoot(dfRes.Stdout),
		"memory":        memory,
		"top_processes": osops.ParseTopProcesses(psRes.Stdout, top),
		"top_limit":     top,
	}, nil
}

func (s *Server) pacmanQuery(ctx context.Context, args map[string]any) (map[string]any, error) {
	action := argString(args, "action")
	limit := capLimit(args, "limit", osops.DefaultPacmanLimit, osops.MaxPacmanLimit)
	switch action {
	case "installed":
		return s.pacmanInstalled(ctx, limit)
	case "info":
		return s.pacmanInfo(ctx, argString(args, "package"))
	case "search":
		return s.pacmanSearch(ctx, argString(args, "query"), limit)
	case "upgradable":
		return s.pacmanUpgradable(ctx, limit)
	default:
		return nil, fmt.Errorf("action must be one of installed, info, search, upgradable")
	}
}

func (s *Server) pacmanInstalled(ctx context.Context, limit int) (map[string]any, error) {
	res := s.runner(ctx, osops.PathPacman, "-Q")
	if res.Failed() {
		return nil, fmt.Errorf("pacman -Q failed: %s", res.ErrorText())
	}
	packages, total := boundedPackages(osops.ParsePacmanInstalled(res.Stdout), limit)
	return map[string]any{"action": "installed", "total": total, "count": len(packages), "truncated": total > len(packages), "limit": limit, "packages": packages}, nil
}

func (s *Server) pacmanInfo(ctx context.Context, pkg string) (map[string]any, error) {
	if !osops.ValidPackageName(pkg) {
		return nil, fmt.Errorf("package is required and must be a valid package name")
	}
	res := s.runner(ctx, osops.PathPacman, "-Qi", pkg)
	if res.Failed() && res.ExitCode != 1 {
		return nil, fmt.Errorf("pacman -Qi failed: %s", res.ErrorText())
	}
	info := osops.ParsePacmanInfo(res.Stdout)
	return map[string]any{"action": "info", "package": pkg, "found": len(info) > 0, "info": info}, nil
}

func (s *Server) pacmanSearch(ctx context.Context, query string, limit int) (map[string]any, error) {
	if !osops.ValidPackageQuery(query) {
		return nil, fmt.Errorf("query is required and must be a valid package search term")
	}
	res := s.runner(ctx, osops.PathPacman, "-Qs", query)
	if res.Failed() && res.ExitCode != 1 {
		return nil, fmt.Errorf("pacman -Qs failed: %s", res.ErrorText())
	}
	packages, total := boundedPackages(osops.ParsePacmanSearch(res.Stdout), limit)
	return map[string]any{"action": "search", "query": query, "total": total, "count": len(packages), "truncated": total > len(packages), "limit": limit, "packages": packages}, nil
}

func (s *Server) pacmanUpgradable(ctx context.Context, limit int) (map[string]any, error) {
	res := s.runner(ctx, osops.PathPacman, "-Qu")
	if res.Failed() && res.ExitCode != 1 {
		return nil, fmt.Errorf("pacman -Qu failed: %s", res.ErrorText())
	}
	upgrades := osops.ParsePacmanUpgrades(res.Stdout)
	total := len(upgrades)
	if total > limit {
		upgrades = upgrades[:limit]
	}
	return map[string]any{"action": "upgradable", "total": total, "count": len(upgrades), "truncated": total > len(upgrades), "limit": limit, "upgrades": upgrades}, nil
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
