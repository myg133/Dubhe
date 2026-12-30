package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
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

func objSchema(props map[string]any, required []string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func (s *Server) Tools() []Tool {
	ro := map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true}
	return []Tool{
		{
			Name:        "armops.host_status",
			Description: "只读查询 chroot/容器主机的运行态：/proc/loadavg 负载、/proc/uptime 运行时长、CPU 数、进程总数与 /proc/meminfo 内存水位（含可用/已用/swap）。不依赖 systemd/journal。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{}, nil),
			Annotations: ro,
		},
		{
			Name:        "armops.mem_disk_status",
			Description: "只读查询内存水位（/proc/meminfo）、根分区磁盘（df -kP /）与 RSS 占用最高的进程（默认 5 条，上限 10）。不依赖 systemd。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{
				"top": map[string]any{"type": "integer", "description": "返回的 RSS Top 进程数，默认 5，上限 10"},
			}, nil),
			Annotations: ro,
		},
		{
			Name:        "armops.proc_list",
			Description: "只读枚举 /proc 中当前 uid 可见的进程（pid、ppid、comm、state、rss_kib），按 rss 或 pid 排序返回有界列表（默认 50，上限 200）；不返回命令行参数，避免泄露凭证。Android 内核 /proc 以 hidepid=2 挂载时，非 root 账号仅能看到本 uid 的进程。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{
				"limit": map[string]any{"type": "integer", "description": "返回条数，默认 50，上限 200"},
				"sort":  map[string]any{"type": "string", "enum": []string{"rss", "pid"}, "description": "排序字段，默认 rss（RSS 降序）"},
			}, nil),
			Annotations: ro,
		},
		{
			Name:        "armops.service_status",
			Description: "只读查询白名单服务的运行状态（可见进程 comm 匹配 + /etc/init.d 脚本存在性 + pid 文件提示；白名单：cron、ssh、rsyslog、easytier-core、xray），不启停任何服务；非 root 账号在 hidepid=2 的 /proc 下无法看到 root 进程时，state=pid_file_present_unverified，仅作提示。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{
				"name": map[string]any{"type": "string", "enum": []string{"cron", "ssh", "rsyslog", "easytier-core", "xray"}, "description": "可选：单个白名单服务名；省略则返回全部白名单服务"},
			}, nil),
			Annotations: ro,
		},
		{
			Name:        "armops.log_tail",
			Description: "只读读取白名单日志文件的尾部有界内容（syslog、auth、daemon、charge、ddns、aria2），最多 200 行、64KiB，逐行脱敏 token/password/authorization/JWT 等模式，拒绝白名单外路径与符号链接。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{
				"name":  map[string]any{"type": "string", "enum": []string{"syslog", "auth", "daemon", "charge", "ddns", "aria2"}, "description": "白名单日志名"},
				"lines": map[string]any{"type": "integer", "description": "返回尾部行数，默认 50，上限 200"},
			}, []string{"name"}),
			Annotations: ro,
		},
		{
			Name:        "armops.power_net_status",
			Description: "只读查询电池状态（/sys/class/power_supply/battery 容量/状态/温度，dc/usb 在线）与网络接口状态（/sys/class/net wlan0/tun0 operstate 与 /proc/net/dev 收发字节）。不修改任何网络配置。只读（READ_ONLY，S1）。",
			InputSchema: objSchema(map[string]any{}, nil),
			Annotations: ro,
		},
	}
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
	case "armops.host_status":
		data, err = s.hostStatus(p.Arguments)
	case "armops.mem_disk_status":
		data, err = s.memDiskStatus(p.Arguments)
	case "armops.proc_list":
		data, err = s.procList(p.Arguments)
	case "armops.service_status":
		data, err = s.serviceStatus(p.Arguments)
	case "armops.log_tail":
		data, err = s.logTail(p.Arguments)
	case "armops.power_net_status":
		data, err = s.powerNetStatus(p.Arguments)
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

func rejectUnknown(args map[string]any, allowed ...string) error {
	if len(args) == 0 {
		return nil
	}
	allowedSet := map[string]bool{}
	for _, k := range allowed {
		allowedSet[k] = true
	}
	for k := range args {
		if !allowedSet[k] {
			return fmt.Errorf("invalid_params: unknown argument %q", k)
		}
	}
	return nil
}

func (s *Server) hostStatus(args map[string]any) (map[string]any, error) {
	if err := rejectUnknown(args); err != nil {
		return nil, err
	}
	mem, _ := armops.ReadMemStatus(s.fs)
	load, _ := armops.ReadLoadAvg(s.fs)
	procs := armops.CollectProcs(s.fs, armops.ProcRoot)
	return map[string]any{
		"load":       load,
		"uptime_sec": armops.ReadUptimeSec(s.fs),
		"cpu_count":  armops.ReadCPUs(s.fs),
		"proc_count": len(procs),
		"memory":     mem,
	}, nil
}

func (s *Server) memDiskStatus(args map[string]any) (map[string]any, error) {
	if err := rejectUnknown(args, "top"); err != nil {
		return nil, err
	}
	top := capLimit(args, "top", armops.DefaultTopProcesses, armops.MaxTopProcessLimit)
	mem, _ := armops.ReadMemStatus(s.fs)
	disk, derr := armops.CollectDisk(s.runner, "/")
	procs := armops.CollectProcs(s.fs, armops.ProcRoot)
	out := map[string]any{
		"memory":        mem,
		"top_processes": armops.TopProcs(procs, top),
		"top_limit":     top,
		"proc_count":    len(procs),
	}
	if derr != nil {
		out["disk_error"] = derr.Error()
	} else {
		out["disk"] = disk
	}
	return out, nil
}

func (s *Server) procList(args map[string]any) (map[string]any, error) {
	if err := rejectUnknown(args, "limit", "sort"); err != nil {
		return nil, err
	}
	limit := capLimit(args, "limit", armops.DefaultProcListLimit, armops.MaxProcListLimit)
	sortBy := argString(args, "sort")
	if sortBy == "" {
		sortBy = "rss"
	}
	if sortBy != "rss" && sortBy != "pid" {
		return nil, fmt.Errorf("invalid_params: sort must be rss or pid")
	}
	procs := armops.CollectProcs(s.fs, armops.ProcRoot)
	sorted := armops.SortProcs(procs, sortBy)
	total := len(sorted)
	if len(sorted) > limit {
		sorted = sorted[:limit]
	}
	return map[string]any{
		"total": total, "count": len(sorted), "truncated": total > len(sorted),
		"limit": limit, "sort": sortBy, "processes": sorted,
	}, nil
}

func (s *Server) serviceStatus(args map[string]any) (map[string]any, error) {
	if err := rejectUnknown(args, "name"); err != nil {
		return nil, err
	}
	name := argString(args, "name")
	procs := armops.CollectProcs(s.fs, armops.ProcRoot)
	units, err := armops.CollectServiceStatus(s.fs, procs, name)
	if err != nil {
		return nil, err
	}
	return map[string]any{"count": len(units), "units": units, "source": "proc-comm+init.d"}, nil
}

func (s *Server) logTail(args map[string]any) (map[string]any, error) {
	if err := rejectUnknown(args, "name", "lines"); err != nil {
		return nil, err
	}
	name := argString(args, "name")
	if name == "" {
		return nil, fmt.Errorf("invalid_params: name is required")
	}
	lines := capLimit(args, "lines", armops.DefaultLogLines, armops.MaxLogLines)
	res, err := armops.ReadLogTail(s.fs, name, lines)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"name": res.Name, "path": res.Path, "size_bytes": res.SizeBytes,
		"count": res.Count, "total_lines": res.TotalInFile, "truncated": res.Truncated,
		"redacted_lines": res.Redacted, "lines": res.Lines,
	}, nil
}

func (s *Server) powerNetStatus(args map[string]any) (map[string]any, error) {
	if err := rejectUnknown(args); err != nil {
		return nil, err
	}
	return map[string]any{
		"battery": armops.CollectBattery(s.fs, armops.SysRoot),
		"power":   armops.CollectPowerState(s.fs, armops.SysRoot),
		"net":     armops.CollectNetState(s.fs, armops.SysRoot, armops.NetDevPath),
		"ts_ms":   s.now().UnixMilli(),
	}, nil
}
