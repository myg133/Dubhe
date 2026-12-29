package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/core/config"
	"agentos/scripts/e2e/harness"
	"agentos/shared/identity"
	"agentos/shared/obs"
	"agentos/shared/sign"
	"agentos/shared/temporalcli"
	"agentos/touchpoint"
)

type proc struct {
	name    string
	cmd     *exec.Cmd
	logPath string
}

type demo struct {
	root        string
	runDir      string
	binDir      string
	temporalBin string
	adminToken  string

	demoAddr     string
	mcpAddr      string
	grpcAddr     string
	controlAddr  string
	northAddr    string
	temporalAddr string
	idpSigner    *identity.Signer
	collector    *localCollector

	procs []*proc
	hc    *http.Client
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "\n[demo] FAILED: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(root, "docs", "architecture-v3.md")); err != nil {
		return fmt.Errorf("请在项目根目录 D:\\Projects\\agent_OS 运行（go run ./scripts/run-demo）: %w", err)
	}
	temporalBin, err := temporalcli.Locate(root)
	if err != nil {
		return err
	}
	varDir := filepath.Join(root, "var")
	if err := os.MkdirAll(varDir, 0o755); err != nil {
		return err
	}
	runDir, err := os.MkdirTemp(varDir, "demo-run-")
	if err != nil {
		return err
	}
	d := &demo{
		root:        root,
		runDir:      runDir,
		binDir:      filepath.Join(root, "bin"),
		temporalBin: temporalBin,
		hc:          &http.Client{Timeout: 15 * time.Second},
	}
	d.adminToken = "adm-" + uuid.NewString()
	if err := os.MkdirAll(d.binDir, 0o755); err != nil {
		return err
	}
	for _, sub := range []string{"logs", "core", "touchpoint", "temporal"} {
		if err := os.MkdirAll(filepath.Join(d.runDir, sub), 0o755); err != nil {
			return err
		}
	}
	collector, err := newLocalCollector()
	if err != nil {
		return fmt.Errorf("start local OTLP collector: %w", err)
	}
	d.collector = collector
	defer collector.close()
	defer d.stopAll()

	step("1/10 构建二进制（go build）")
	if err := d.build(); err != nil {
		return err
	}

	step("2/10 生成配置、密钥（本地生成，不进代码）与空闲端口")
	if err := d.prepare(); err != nil {
		return err
	}

	step("3/10 启动：本地 OTLP collector → 演示系统 → MCP server → Temporal dev server → 星核 → 触点")
	if err := d.startAll(); err != nil {
		return err
	}

	if err := d.scenario(); err != nil {
		d.dumpLogs()
		return err
	}

	fmt.Println()
	fmt.Println("============================================================")
	fmt.Println("[demo] DEMO PASS：v0.1 主链路与协议场景全部通过")
	fmt.Println("============================================================")
	return nil
}

func step(format string, args ...any) {
	fmt.Printf("\n[demo] "+format+"\n", args...)
}

func info(format string, args ...any) {
	fmt.Printf("       "+format+"\n", args...)
}

func binaryName(name string) string {
	return harness.BinaryName(name)
}

func (d *demo) build() error {
	if err := harness.Build(d.root, d.binDir, harness.Targets()); err != nil {
		return err
	}
	info("二进制输出目录：%s", d.binDir)
	return nil
}

func freeAddr() (string, int, error) {
	return harness.FreeAddr()
}

func (d *demo) prepare() error {
	var err error
	if d.demoAddr, _, err = freeAddr(); err != nil {
		return err
	}
	if d.mcpAddr, _, err = freeAddr(); err != nil {
		return err
	}
	if d.grpcAddr, _, err = freeAddr(); err != nil {
		return err
	}
	if d.controlAddr, _, err = freeAddr(); err != nil {
		return err
	}
	if d.northAddr, _, err = freeAddr(); err != nil {
		return err
	}
	if d.temporalAddr, _, err = freeAddr(); err != nil {
		return err
	}
	mcpPort := portOf(d.mcpAddr)
	demoPort := portOf(d.demoAddr)

	tpKeyPath := filepath.Join(d.runDir, "touchpoint", "touchpoint.key")
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		return err
	}
	if err := tpKeys.Save(tpKeyPath); err != nil {
		return err
	}
	coreKeyPath := filepath.Join(d.runDir, "core", "core.key")
	coreKeys, err := sign.GenerateKeyPair()
	if err != nil {
		return err
	}
	if err := coreKeys.Save(coreKeyPath); err != nil {
		return err
	}
	idpKeyPath := filepath.Join(d.runDir, "core", "idp.key")
	idpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		return err
	}
	if err := idpKeys.Save(idpKeyPath); err != nil {
		return err
	}
	d.idpSigner = identity.NewLocalSigner("agentos-local-idp", "local-idp-1", idpKeys)

	coreCfg := config.Config{
		CoreID:        "core-demo",
		GRPCListen:    d.grpcAddr,
		ControlListen: d.controlAddr,
		DataDir:       filepath.Join(d.runDir, "core"),
		KeyFile:       coreKeyPath,
		Temporal:      config.TemporalConfig{Address: d.temporalAddr, Namespace: "default", TaskQueue: "agent-os-core"},
		ColdStart:     config.ColdStartConfig{ExpectedTouchpoints: []string{"tp-demo"}, MaxWaitMs: 15000},
		ExpectedTouchpoints: []config.ExpectedTouchpoint{{
			TouchpointID: "tp-demo", OwnerDept: "it-ops", Scope: "dept-private",
			PublicKey: sign.EncodePublicKey(tpKeys.Public),
		}},
		Inference:     config.InferenceConfig{Provider: "mock", ModelProfile: "mock-deterministic-v1"},
		Eval:          config.EvalConfig{SetPath: filepath.Join(d.root, "eval", "sets", "minimal-v1.json")},
		Credit:        config.CreditConfig{Window: 6, LowWatermark: 3, HighWatermark: 4, RetryAfterMs: 30},
		Heartbeat:     config.HeartbeatConfig{IntervalMs: 300, TimeoutMs: 3000},
		DedupWindowMs: 60000,
		Funnel: config.FunnelConfig{
			Rules: []config.FunnelRule{
				{ID: "alerting-alert-raised", Source: "alerting", EventType: "alert.raised"},
			},
			Storm: config.StormConfig{WindowMs: 60000, MaxPerWindow: 200},
		},
		Triggers: []config.TriggerConfig{{
			TriggerID: "trg-alert-p1", Enabled: true, DeptID: "it-ops",
			Requester: "oncall-sre", RequesterScope: []string{"alerting.read", "alerting.ticket.ack"},
			MaxSensitivity: "S1", SourceTouchpoint: "tp-demo", Source: "alerting", EventType: "alert.raised",
			Conditions:  []config.Condition{{Field: "payload.severity", Op: "lte", Value: 2}},
			TargetSkill: "alert-triage", ModelTier: "mock",
			IntentTemplate:    "处理告警 {{payload.alert_id}}: {{payload.title}}（工单 {{payload.ticket_id}}）",
			Budget:            config.BudgetConfig{MaxToolCalls: 8, MaxWallTimeMs: 120000, MaxTokens: 4096, MaxCostUsd: 0.05, MaxWakeups: 120},
			WakeupQuotaPerMin: 120, PolicyVersion: "trg-alert-p1@v1",
		}},
		Budgets:          config.BudgetsConfig{Default: config.BudgetConfig{MaxToolCalls: 8, MaxWallTimeMs: 120000}, WakeupQuotaPerMin: 120},
		Approvers:        config.ApproversConfig{Allowed: []string{"oncall-lead", "sre-manager"}, CredentialTTLMs: 300000, ApprovalTTLMs: 600000},
		Command:          config.CommandConfig{TimeoutMs: 8000, MaxAttempts: 3, ReconcileAttempts: 2, TokenTTLMs: 60000},
		Reconcile:        config.ReconcileConfig{Enabled: true},
		AdminTokenEnv:    "AGENTOS_ADMIN_TOKEN",
		NorthboundListen: d.northAddr,
		Observability: config.ObservabilityConfig{
			ServiceName: "agentos-core", OTLPEndpoint: d.collector.url(),
			ExportIntervalMs: 100, ExportTimeoutMs: 2000, TraceSampleRate: 1,
			LogFile: filepath.Join(d.runDir, "logs", "observability-core.jsonl"),
		},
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
	coreCfgPath := filepath.Join(d.runDir, "core.json")
	if err := os.WriteFile(coreCfgPath, coreBytes, 0o644); err != nil {
		return err
	}

	tpCfg := touchpoint.Config{
		TouchpointID: "tp-demo", OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: d.grpcAddr, DataDir: filepath.Join(d.runDir, "touchpoint"), KeyFile: tpKeyPath,
		MCPServerURL: fmt.Sprintf("http://%s/mcp", d.mcpAddr), MCPServerName: "alerting-demo",
		MCPTimeoutMs: 5000, HeartbeatIntervalMs: 300, PollIntervalMs: 150,
		ReconnectMinMs: 600, ReconnectMaxMs: 1200, MaxUnackedQueue: 256,
		PEPPolicyVersion: "pep.v1", EventLogMaxEvents: 1000,
		Sources: []touchpoint.SourceConfig{{
			Source: "alerting", Kind: "alert-poll", URL: fmt.Sprintf("http://%s", d.demoAddr),
			SchemaID: "alerting.alert", SchemaVersion: "1",
			PriorityDefault: "NORMAL", Sensitivity: "S1", QuotaPerMin: 300,
		}},
		Skills: touchpoint.SkillConfig{
			SourceDir: filepath.Join(d.root, "demo", "skills"),
			StoreDir:  filepath.Join(d.runDir, "touchpoint", "skills"),
			Current:   map[string]string{"alert-triage": "1.0.0"},
		},
		ToolContracts: map[string]touchpoint.ToolContractConfig{
			"alerting.list_alerts":  {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none（只读）"},
			"alerting.get_alert":    {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none（只读）"},
			"alerting.get_ticket":   {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none（只读）"},
			"alerting.ack_ticket":   {Permissions: []string{"alerting.ticket.ack"}, Sensitivity: "S1", Rollback: "演示系统无反向接口；人工重新打开（v0.1 占位）"},
			"alerting.close_ticket": {Permissions: []string{"alerting.ticket.close"}, Sensitivity: "S1", Rollback: "none（不可逆）"},
		},
		Transport: touchpoint.TransportConfig{Mode: "dev_plaintext"},
		Observability: obs.Config{
			ServiceName: "agentos-touchpoint", OTLPEndpoint: d.collector.url(),
			ExportIntervalMs: 100, ExportTimeoutMs: 2000, TraceSampleRate: 1,
			LogFile: filepath.Join(d.runDir, "logs", "observability-touchpoint.jsonl"),
		},
	}
	tpBytes, _ := json.MarshalIndent(tpCfg, "", "  ")
	tpCfgPath := filepath.Join(d.runDir, "touchpoint.json")
	if err := os.WriteFile(tpCfgPath, tpBytes, 0o644); err != nil {
		return err
	}
	_ = mcpPort
	_ = demoPort
	info("星核 gRPC=%s 控制面=%s 北向=%s；Temporal=%s；演示系统=%s；MCP=%s；OTLP collector=%s", d.grpcAddr, d.controlAddr, d.northAddr, d.temporalAddr, d.demoAddr, d.mcpAddr, d.collector.url())
	info("管理员令牌经环境变量 AGENTOS_ADMIN_TOKEN 传入星核（写入配置的是变量名，不是令牌）")
	return nil
}

func portOf(addr string) int {
	return harness.PortOf(addr)
}

func (d *demo) startProc(name, exe string, args []string, dir string, extraEnv []string) error {
	logPath := filepath.Join(d.runDir, "logs", name+".log")
	lf, err := os.Create(logPath)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Stdout = lf
	cmd.Stderr = lf
	cmd.Env = append(os.Environ(), extraEnv...)
	if err := cmd.Start(); err != nil {
		_ = lf.Close()
		return fmt.Errorf("start %s: %w", name, err)
	}
	d.procs = append(d.procs, &proc{name: name, cmd: cmd, logPath: logPath})
	return nil
}

func (d *demo) stopAll() {
	for i := len(d.procs) - 1; i >= 0; i-- {
		p := d.procs[i]
		if p.cmd.Process == nil {
			continue
		}
		_ = p.cmd.Process.Kill()
		_, _ = p.cmd.Process.Wait()
	}
	d.procs = nil
}

func (d *demo) dumpLogs() {
	fmt.Println("\n[demo] ---- 失败时各组件日志末尾 ----")
	for _, p := range d.procs {
		b, err := os.ReadFile(p.logPath)
		if err != nil {
			continue
		}
		lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		start := 0
		if len(lines) > 25 {
			start = len(lines) - 25
		}
		fmt.Printf("--- %s (%s) ---\n%s\n", p.name, p.logPath, strings.Join(lines[start:], "\n"))
	}
}

func (d *demo) startAll() error {

	if err := d.startProc("demo-system", filepath.Join(d.binDir, binaryName("demo-system")), []string{"-addr", d.demoAddr}, d.runDir, nil); err != nil {
		return err
	}
	if err := waitHTTP("http://"+d.demoAddr+"/healthz", 10*time.Second); err != nil {
		return fmt.Errorf("demo-system not ready: %w", err)
	}

	if err := d.startProc("mcp-server", filepath.Join(d.binDir, binaryName("mcp-server")), []string{"-addr", d.mcpAddr, "-demo-url", "http://" + d.demoAddr}, d.runDir, []string{
		"AGENTOS_OBSERVABILITY_OTLP_ENDPOINT=" + d.collector.url(),
		"AGENTOS_OBSERVABILITY_LOG_FILE=" + filepath.Join(d.runDir, "logs", "observability-mcp.jsonl"),
	}); err != nil {
		return err
	}
	if err := waitHTTP("http://"+d.mcpAddr+"/healthz", 10*time.Second); err != nil {
		return fmt.Errorf("mcp-server not ready: %w", err)
	}

	tArgs := []string{
		"server", "start-dev", "--headless", "--ip", "127.0.0.1",
		"--port", fmt.Sprint(portOf(d.temporalAddr)),
		"--db-filename", filepath.Join(d.runDir, "temporal", "temporal.db"),
	}
	if err := d.startProc("temporal", d.temporalBin, tArgs, d.runDir, nil); err != nil {
		return err
	}
	if err := waitTCP(d.temporalAddr, 40*time.Second); err != nil {
		return fmt.Errorf("temporal dev server not ready: %w", err)
	}

	coreCfg := filepath.Join(d.runDir, "core.json")
	if err := d.startProc("agentd", filepath.Join(d.binDir, binaryName("agentd")), []string{"-config", coreCfg}, d.runDir, []string{"AGENTOS_ADMIN_TOKEN=" + d.adminToken}); err != nil {
		return err
	}
	if err := waitHTTP("http://"+d.controlAddr+"/healthz", 20*time.Second); err != nil {
		return fmt.Errorf("core not ready: %w", err)
	}
	st, err := d.status()
	if err != nil {
		return err
	}
	if cold, _ := st["cold_start"].(bool); !cold {
		return errors.New("core should start in cold-start window after restart (expected cold_start=true)")
	}
	info("星核启动：cold_start=true（等待触点重连并注册；期间事件只进缓冲、不做决策、不下发命令）")

	tpCfg := filepath.Join(d.runDir, "touchpoint.json")
	if err := d.startProc("touchpointd", filepath.Join(d.binDir, binaryName("touchpointd")), []string{"-config", tpCfg}, d.runDir, nil); err != nil {
		return err
	}
	if err := waitFor(25*time.Second, 150*time.Millisecond, "touchpoint tp-demo active & cold start ended", func() (bool, error) {
		st, err := d.status()
		if err != nil {
			return false, nil
		}
		if cold, _ := st["cold_start"].(bool); cold {
			return false, nil
		}
		reg := asList(st["registry"])
		for _, r := range reg {
			rm := asMap(r)
			if asStr(rm["touchpoint_id"]) == "tp-demo" && asBool(rm["connected"]) && len(asList(rm["skills"])) > 0 {
				return true, nil
			}
		}
		return false, nil
	}); err != nil {
		return err
	}
	st, _ = d.status()
	if reg := asList(st["registry"]); len(reg) > 0 {
		rm := asMap(reg[0])
		tools := asList(rm["tools"])
		skills := asList(rm["skills"])
		if len(skills) > 0 {
			sk := asMap(skills[0])
			info("触点注册成功：manifest=%s tools=%d skills=%d（skill=%s@%s digest=%s… history=%v）cold_start=false",
				short(asStr(rm["manifest_version"])), len(tools), len(skills), asStr(sk["skill_id"]), asStr(sk["version"]), short(asStr(sk["digest"])), sk["history_versions"])
		}
	}
	return nil
}

func waitHTTP(url string, timeout time.Duration) error {
	return harness.WaitHTTP(url, timeout, 120*time.Millisecond)
}

func waitTCP(addr string, timeout time.Duration) error {
	return harness.WaitTCP(addr, timeout, 200*time.Millisecond)
}

func waitFor(timeout, interval time.Duration, desc string, fn func() (bool, error)) error {
	return harness.WaitFor(timeout, interval, desc, fn)
}

func (d *demo) api(method, path string, body any) (map[string]any, int, error) {
	return harness.API(d.hc, d.controlAddr, d.adminToken, method, path, body, 14)
}

func (d *demo) apiAs(subject string, roles []string, method, path string, body any) (map[string]any, int, error) {
	return harness.APIAs(d.hc, d.controlAddr, d.adminToken, d.idpSigner, subject, roles, method, path, body, 14)
}

func (d *demo) demoAPI(method, path string, body any) (map[string]any, int, error) {
	return harness.DemoAPI(d.hc, d.demoAddr, method, path, body, 14)
}

func (d *demo) doJSON(method, url string, body any, headers map[string]string) (map[string]any, int, error) {
	return harness.DoJSON(d.hc, method, url, body, headers, 14)
}

func (d *demo) status() (map[string]any, error) {
	return harness.Status(d.hc, d.controlAddr, d.adminToken, 14)
}

func (d *demo) waitTask(timeout time.Duration, pred func(t map[string]any) bool) (map[string]any, error) {
	var found map[string]any
	err := waitFor(timeout, 120*time.Millisecond, "task predicate", func() (bool, error) {
		m, code, err := d.api("GET", "/api/tasks", nil)
		if err != nil || code != 200 {
			return false, nil
		}
		for _, it := range asList(m["tasks"]) {
			t := asMap(it)
			if pred(t) {
				found = t
				return true, nil
			}
		}
		return false, nil
	})
	return found, err
}
