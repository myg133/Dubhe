package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"agentos/core/config"
	e2e "agentos/scripts/e2e/harness"
	"agentos/shared/identity"
	"agentos/shared/sign"
	"agentos/shared/temporalcli"
	"agentos/touchpoint"
)

type managedProc struct {
	name string
	cmd  *exec.Cmd
	log  string
}

type harness struct {
	root        string
	runDir      string
	binDir      string
	temporalBin string
	adminToken  string

	demoAddr     string
	mcpAddr      string
	proxyAddr    string
	grpcAddr     string
	controlAddr  string
	temporalAddr string

	coreCfgPath string
	tpCfgPath   string

	approvalTTLMs  int64
	expectedAlerts int64
	idpSigner      *identity.Signer

	mu    sync.Mutex
	procs map[string]*managedProc

	proxy *slowProxy
	hc    *http.Client
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "\n[restart-e2e] FAILED: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(root, "docs", "architecture-v3.md")); err != nil {
		return fmt.Errorf("请在项目根目录运行（go run ./scripts/restart-e2e）: %w", err)
	}
	temporalBin, err := temporalcli.Locate(root)
	if err != nil {
		return err
	}
	varDir := filepath.Join(root, "var")
	if err := os.MkdirAll(varDir, 0o755); err != nil {
		return err
	}
	runDir, err := os.MkdirTemp(varDir, "restart-e2e-")
	if err != nil {
		return err
	}
	for _, sub := range []string{"logs", "core", "touchpoint", "temporal"} {
		if err := os.MkdirAll(filepath.Join(runDir, sub), 0o755); err != nil {
			return err
		}
	}
	h := &harness{
		root: root, runDir: runDir, binDir: filepath.Join(root, "bin"),
		temporalBin: temporalBin, adminToken: "adm-" + uuid.NewString(),
		approvalTTLMs: 600000,
		procs:         map[string]*managedProc{},
		hc:            &http.Client{Timeout: 15 * time.Second},
	}
	defer h.stopAll()

	step("1/6 构建二进制（go build）")
	if err := h.build(); err != nil {
		return err
	}
	step("2/6 生成配置、密钥与空闲端口（本次运行目录独立）")
	if err := h.prepare(); err != nil {
		return err
	}
	info("运行目录：%s", h.runDir)
	info("Temporal CLI：%s", h.temporalBin)
	info("星核 gRPC=%s 控制面=%s；Temporal=%s；演示系统=%s；MCP=%s；慢代理=%s",
		h.grpcAddr, h.controlAddr, h.temporalAddr, h.demoAddr, h.mcpAddr, h.proxyAddr)
	step("3/6 启动基础设施与初始进程：演示系统 → MCP → 慢代理 → Temporal dev server → 星核 → 触点")
	if err := h.startInfra(); err != nil {
		h.dumpLogs()
		return err
	}
	if err := h.startCore(); err != nil {
		h.dumpLogs()
		return err
	}
	if err := h.startTouchpoint(); err != nil {
		h.dumpLogs()
		return err
	}
	if err := h.waitReady(30 * time.Second); err != nil {
		h.dumpLogs()
		return err
	}
	info("初始就绪：tp-demo 注册并连接，cold_start=false，Temporal dev server db=%s", filepath.Join(h.runDir, "temporal", "temporal.db"))

	if err := h.runScenarios(); err != nil {
		h.dumpLogs()
		return err
	}
	return nil
}

func step(format string, args ...any) {
	fmt.Printf("\n[restart-e2e] "+format+"\n", args...)
}

func info(format string, args ...any) {
	fmt.Printf("       "+format+"\n", args...)
}

func binaryName(name string) string {
	return e2e.BinaryName(name)
}

func (h *harness) build() error {
	return e2e.Build(h.root, h.binDir, e2e.Targets())
}

func freeAddr() (string, error) {
	addr, _, err := e2e.FreeAddr()
	return addr, err
}

func portOf(addr string) int {
	return e2e.PortOf(addr)
}

func (h *harness) prepare() error {
	var err error
	if h.demoAddr, err = freeAddr(); err != nil {
		return err
	}
	if h.mcpAddr, err = freeAddr(); err != nil {
		return err
	}
	if h.proxyAddr, err = freeAddr(); err != nil {
		return err
	}
	if h.grpcAddr, err = freeAddr(); err != nil {
		return err
	}
	if h.controlAddr, err = freeAddr(); err != nil {
		return err
	}
	if h.temporalAddr, err = freeAddr(); err != nil {
		return err
	}
	tpKeyPath := filepath.Join(h.runDir, "touchpoint", "touchpoint.key")
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		return err
	}
	if err := tpKeys.Save(tpKeyPath); err != nil {
		return err
	}
	coreKeyPath := filepath.Join(h.runDir, "core", "core.key")
	coreKeys, err := sign.GenerateKeyPair()
	if err != nil {
		return err
	}
	if err := coreKeys.Save(coreKeyPath); err != nil {
		return err
	}
	idpKeyPath := filepath.Join(h.runDir, "core", "idp.key")
	idpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		return err
	}
	if err := idpKeys.Save(idpKeyPath); err != nil {
		return err
	}
	h.idpSigner = identity.NewLocalSigner("agentos-local-idp", "local-idp-1", idpKeys)

	coreCfg := config.Config{
		CoreID:        "core-restart-e2e",
		GRPCListen:    h.grpcAddr,
		ControlListen: h.controlAddr,
		DataDir:       filepath.Join(h.runDir, "core"),
		KeyFile:       coreKeyPath,
		Temporal:      config.TemporalConfig{Address: h.temporalAddr, Namespace: "default", TaskQueue: "agent-os-core-restart-e2e"},
		ColdStart:     config.ColdStartConfig{ExpectedTouchpoints: []string{"tp-demo"}, MaxWaitMs: 15000},
		ExpectedTouchpoints: []config.ExpectedTouchpoint{{
			TouchpointID: "tp-demo", OwnerDept: "it-ops", Scope: "dept-private",
			PublicKey: sign.EncodePublicKey(tpKeys.Public),
		}},
		Inference:     config.InferenceConfig{Provider: "mock", ModelProfile: "mock-deterministic-v1"},
		Credit:        config.CreditConfig{Window: 6, LowWatermark: 3, HighWatermark: 4, RetryAfterMs: 30},
		Heartbeat:     config.HeartbeatConfig{IntervalMs: 300, TimeoutMs: 3000},
		Health:        config.HealthConfig{DegradedLagMs: 60000, DegradedQueueDepth: 200, DegradedErrorRate: 0.5, DegradedMinEvents: 100, RecoverLagMs: 30000, RecoverQueueDepth: 100},
		DedupWindowMs: 60000,
		Funnel: config.FunnelConfig{
			Rules: []config.FunnelRule{{ID: "alerting-alert-raised", Source: "alerting", EventType: "alert.raised"}},
			Storm: config.StormConfig{WindowMs: 60000, MaxPerWindow: 200},
		},
		Triggers: []config.TriggerConfig{{
			TriggerID: "trg-alert-p1", Enabled: true, DeptID: "it-ops",
			Requester: "oncall-sre", RequesterScope: []string{"alerting.read", "alerting.ticket.ack"},
			MaxSensitivity: "S1", SourceTouchpoint: "tp-demo", Source: "alerting", EventType: "alert.raised",
			Conditions:        []config.Condition{{Field: "payload.severity", Op: "lte", Value: 2}},
			TargetSkill:       "alert-triage",
			ModelTier:         "mock",
			IntentTemplate:    "处理告警 {{payload.alert_id}}: {{payload.title}}（工单 {{payload.ticket_id}}）",
			Budget:            config.BudgetConfig{MaxToolCalls: 8, MaxWallTimeMs: 120000},
			WakeupQuotaPerMin: 120, PolicyVersion: "trg-alert-p1@v1",
		}},
		Budgets:       config.BudgetsConfig{Default: config.BudgetConfig{MaxToolCalls: 8, MaxWallTimeMs: 120000}, WakeupQuotaPerMin: 120},
		Approvers:     config.ApproversConfig{Allowed: []string{"oncall-lead", "sre-manager"}, CredentialTTLMs: 300000, ApprovalTTLMs: h.approvalTTLMs},
		Command:       config.CommandConfig{TimeoutMs: 4000, MaxAttempts: 3, ReconcileAttempts: 2, TokenTTLMs: 60000},
		Reconcile:     config.ReconcileConfig{Enabled: true, InProgressMaxWaitMs: 10000, PollIntervalMs: 100},
		AdminTokenEnv: "AGENTOS_ADMIN_TOKEN",
		Security: config.SecurityConfig{
			Transport: config.TransportSecurity{Mode: "dev_plaintext"},
			Identity: config.IdentitySecurity{
				Provider: "local", TrustDomain: "agentos.local",
				IdP: config.IdPSecurity{
					Issuer: "agentos-local-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
					LocalKeyFile: idpKeyPath, LocalKeyID: "local-idp-1",
				},
				TokenExchange: config.TokenExchangeSecurity{Mode: "local", TTLMs: 60000, MaxTTLMs: 300000},
			},
		},
	}
	coreBytes, _ := json.MarshalIndent(coreCfg, "", "  ")
	h.coreCfgPath = filepath.Join(h.runDir, "core.json")
	if err := os.WriteFile(h.coreCfgPath, coreBytes, 0o644); err != nil {
		return err
	}

	tpCfg := touchpoint.Config{
		TouchpointID: "tp-demo", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: h.grpcAddr, DataDir: filepath.Join(h.runDir, "touchpoint"), KeyFile: tpKeyPath,
		MCPServerURL: fmt.Sprintf("http://%s/mcp", h.proxyAddr), MCPServerName: "alerting-demo",
		MCPTimeoutMs: 8000, HeartbeatIntervalMs: 300, PollIntervalMs: 100,
		ReconnectMinMs: 300, ReconnectMaxMs: 800, MaxUnackedQueue: 256,
		PEPPolicyVersion: "pep.v1", EventLogMaxEvents: 1000,
		Sources: []touchpoint.SourceConfig{{
			Source: "alerting", Kind: "alert-poll", URL: fmt.Sprintf("http://%s", h.demoAddr),
			SchemaID: "alerting.alert", SchemaVersion: "1",
			PriorityDefault: "NORMAL", Sensitivity: "S1", QuotaPerMin: 300,
		}},
		Skills: touchpoint.SkillConfig{
			SourceDir: filepath.Join(h.root, "demo", "skills"),
			StoreDir:  filepath.Join(h.runDir, "touchpoint", "skills"),
			Current:   map[string]string{"alert-triage": "1.0.0"},
		},
		ToolContracts: map[string]touchpoint.ToolContractConfig{
			"alerting.list_alerts":  {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.get_alert":    {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.get_ticket":   {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.ack_ticket":   {Permissions: []string{"alerting.ticket.ack"}, Sensitivity: "S1", Rollback: "manual reopen"},
			"alerting.close_ticket": {Permissions: []string{"alerting.ticket.close"}, Sensitivity: "S1", Rollback: "none"},
		},
		Transport: touchpoint.TransportConfig{Mode: "dev_plaintext"},
	}
	tpBytes, _ := json.MarshalIndent(tpCfg, "", "  ")
	h.tpCfgPath = filepath.Join(h.runDir, "touchpoint.json")
	if err := os.WriteFile(h.tpCfgPath, tpBytes, 0o644); err != nil {
		return err
	}
	proxy, err := newSlowProxy(h.proxyAddr, h.mcpAddr)
	if err != nil {
		return fmt.Errorf("slow proxy listen %s: %w", h.proxyAddr, err)
	}
	h.proxy = proxy
	return nil
}

func (h *harness) startProc(name, exe string, args []string, dir string, env []string) error {
	logPath := filepath.Join(h.runDir, "logs", name+".log")
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Stdout = lf
	cmd.Stderr = lf
	cmd.Env = append(os.Environ(), env...)
	if err := cmd.Start(); err != nil {
		_ = lf.Close()
		return fmt.Errorf("start %s: %w", name, err)
	}
	_ = lf.Close()
	h.mu.Lock()
	h.procs[name] = &managedProc{name: name, cmd: cmd, log: logPath}
	h.mu.Unlock()
	info("%s 已启动 pid=%d", name, cmd.Process.Pid)
	return nil
}

func (h *harness) killProc(name string) error {
	h.mu.Lock()
	p := h.procs[name]
	delete(h.procs, name)
	h.mu.Unlock()
	if p == nil || p.cmd.Process == nil {
		return fmt.Errorf("%s not running", name)
	}
	pid := p.cmd.Process.Pid
	if err := p.cmd.Process.Kill(); err != nil {
		return fmt.Errorf("force kill %s (pid=%d): %w", name, pid, err)
	}
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		return fmt.Errorf("wait for %s after force kill timed out", name)
	}
	info("%s 已强制终止 pid=%d（SIGKILL / kill -9 等价）", name, pid)
	return nil
}

func (h *harness) stopAll() {
	if h.proxy != nil {
		h.proxy.Close()
	}
	h.mu.Lock()
	names := make([]string, 0, len(h.procs))
	for n := range h.procs {
		names = append(names, n)
	}
	procs := h.procs
	h.procs = map[string]*managedProc{}
	h.mu.Unlock()
	for i := len(names) - 1; i >= 0; i-- {
		p := procs[names[i]]
		if p == nil || p.cmd.Process == nil {
			continue
		}
		_ = p.cmd.Process.Kill()
		_, _ = p.cmd.Process.Wait()
	}
}

func (h *harness) dumpLogs() {
	fmt.Println("\n[restart-e2e] ---- 失败时各组件日志末尾 ----")
	entries, err := os.ReadDir(filepath.Join(h.runDir, "logs"))
	if err != nil {
		return
	}
	for _, e := range entries {
		full := filepath.Join(h.runDir, "logs", e.Name())
		raw, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
		start := 0
		if len(lines) > 20 {
			start = len(lines) - 20
		}
		fmt.Printf("--- %s ---\n%s\n", e.Name(), strings.Join(lines[start:], "\n"))
	}
}

func (h *harness) startInfra() error {
	if err := h.startProc("demo-system", filepath.Join(h.binDir, binaryName("demo-system")), []string{"-addr", h.demoAddr}, h.runDir, nil); err != nil {
		return err
	}
	if err := waitHTTP("http://"+h.demoAddr+"/healthz", 10*time.Second); err != nil {
		return fmt.Errorf("demo-system not ready: %w", err)
	}
	if err := h.startProc("mcp-server", filepath.Join(h.binDir, binaryName("mcp-server")), []string{"-addr", h.mcpAddr, "-demo-url", "http://" + h.demoAddr}, h.runDir, nil); err != nil {
		return err
	}
	if err := waitHTTP("http://"+h.mcpAddr+"/healthz", 10*time.Second); err != nil {
		return fmt.Errorf("mcp-server not ready: %w", err)
	}
	tArgs := []string{
		"server", "start-dev", "--headless", "--ip", "127.0.0.1",
		"--port", fmt.Sprint(portOf(h.temporalAddr)),
		"--db-filename", filepath.Join(h.runDir, "temporal", "temporal.db"),
	}
	if err := h.startProc("temporal", h.temporalBin, tArgs, filepath.Join(h.runDir, "temporal"), nil); err != nil {
		return err
	}
	if err := waitTCP(h.temporalAddr, 40*time.Second); err != nil {
		return fmt.Errorf("temporal dev server not ready: %w", err)
	}
	return nil
}

func (h *harness) startCore() error {
	if err := h.startProc("agentd", filepath.Join(h.binDir, binaryName("agentd")), []string{"-config", h.coreCfgPath}, h.runDir, []string{"AGENTOS_ADMIN_TOKEN=" + h.adminToken}); err != nil {
		return err
	}
	if err := waitHTTP("http://"+h.controlAddr+"/healthz", 20*time.Second); err != nil {
		return fmt.Errorf("core not ready: %w", err)
	}
	return nil
}

func (h *harness) startTouchpoint() error {
	return h.startProc("touchpointd", filepath.Join(h.binDir, binaryName("touchpointd")), []string{"-config", h.tpCfgPath}, h.runDir, nil)
}

func (h *harness) waitReady(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	last := ""
	for time.Now().Before(deadline) {
		st, err := h.status()
		if err == nil {
			cold, _ := st["cold_start"].(bool)
			if !cold && registryHasActive(st, "tp-demo") && gatewayConnActive(st, "tp-demo") {
				return nil
			}
			last = fmt.Sprintf("cold_start=%v registry=%v gateway=%v", cold, registryHasActive(st, "tp-demo"), gatewayConnActive(st, "tp-demo"))
		} else {
			last = err.Error()
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting core+touchpoint ready: %s", last)
}

func registryHasActive(st map[string]any, tpID string) bool {
	for _, it := range asList(st["registry"]) {
		m := asMap(it)
		if asStr(m["touchpoint_id"]) == tpID && asBool(m["connected"]) && len(asList(m["skills"])) > 0 {
			return true
		}
	}
	return false
}

func gatewayConnActive(st map[string]any, tpID string) bool {
	gw := asMap(st["gateway"])
	for _, it := range asList(gw["connections"]) {
		c := asMap(it)
		if asStr(c["touchpoint_id"]) == tpID && asStr(c["state"]) == "active" {
			return true
		}
	}
	return false
}

func waitHTTP(url string, timeout time.Duration) error {
	return e2e.WaitHTTP(url, timeout, 100*time.Millisecond)
}

func waitTCP(addr string, timeout time.Duration) error {
	return e2e.WaitTCP(addr, timeout, 150*time.Millisecond)
}

func waitFor(timeout, interval time.Duration, desc string, fn func() (bool, error)) error {
	return e2e.WaitFor(timeout, interval, desc, fn)
}

func waitChan(ch <-chan struct{}, timeout time.Duration, desc string) error {
	select {
	case <-ch:
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("timeout waiting for %s", desc)
	}
}

func (h *harness) api(method, path string, body any) (map[string]any, int, error) {
	return e2e.API(h.hc, h.controlAddr, h.adminToken, method, path, body, 16)
}

func (h *harness) apiAs(subject string, roles []string, method, path string, body any) (map[string]any, int, error) {
	return e2e.APIAs(h.hc, h.controlAddr, h.adminToken, h.idpSigner, subject, roles, method, path, body, 16)
}

func (h *harness) demoAPI(method, path string, body any) (map[string]any, int, error) {
	return e2e.DemoAPI(h.hc, h.demoAddr, method, path, body, 16)
}

func (h *harness) doJSON(method, url string, body any, headers map[string]string) (map[string]any, int, error) {
	return e2e.DoJSON(h.hc, method, url, body, headers, 16)
}

func (h *harness) status() (map[string]any, error) {
	return e2e.Status(h.hc, h.controlAddr, h.adminToken, 16)
}

func asMap(v any) map[string]any {
	return e2e.AsMap(v)
}

func asList(v any) []any {
	return e2e.AsList(v)
}

func asStr(v any) string {
	return e2e.AsStr(v)
}

func asNum(v any) float64 {
	return e2e.AsNum(v)
}

func asBool(v any) bool {
	return e2e.AsBool(v)
}

func short(s string) string {
	return e2e.Short(s, 16)
}

func statNum(st map[string]any, key string) int64 {
	return e2e.StatNum(st, key)
}

func ackedCursorOf(st map[string]any, source string) int64 {
	return e2e.AckedCursorOf(st, source)
}

func connOf(st map[string]any, tpID string) map[string]any {
	gw := asMap(st["gateway"])
	for _, c := range asList(gw["connections"]) {
		cm := asMap(c)
		if asStr(cm["touchpoint_id"]) == tpID {
			return cm
		}
	}
	return map[string]any{}
}
