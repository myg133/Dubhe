package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/google/uuid"

	"agentos/core/config"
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
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func (d *demo) build() error {
	targets := []struct{ out, pkg string }{
		{binaryName("demo-system"), "./demo/cmd/demo-system"},
		{binaryName("mcp-server"), "./demo/cmd/mcp-server"},
		{binaryName("agentd"), "./core/cmd/agentd"},
		{binaryName("touchpointd"), "./touchpoint/cmd/touchpointd"},
	}
	for _, t := range targets {
		cmd := exec.Command("go", "build", "-o", filepath.Join(d.binDir, t.out), t.pkg)
		cmd.Dir = d.root
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("build %s: %v\n%s", t.pkg, err, string(out))
		}
	}
	info("二进制输出目录：%s", d.binDir)
	return nil
}

func freeAddr() (string, int, error) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", 0, err
	}
	defer lis.Close()
	addr := lis.Addr().String()
	_, portStr, _ := net.SplitHostPort(addr)
	port := 0
	_, _ = fmt.Sscanf(portStr, "%d", &port)
	return addr, port, nil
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
	_, p, _ := net.SplitHostPort(addr)
	n := 0
	_, _ = fmt.Sscanf(p, "%d", &n)
	return n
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

func (d *demo) scenario() error {

	step("4/10 主闭环：注入告警 → 事件上行 → 漏斗 → 触发 → 任务 → 审批挂起 → 批准 → 命令 → 回执 → 对账")
	resp, _, err := d.demoAPI("POST", "/api/alerts", map[string]any{
		"title": "Checkout API 5xx 激增", "severity": 1, "service": "checkout-api",
	})
	if err != nil {
		return fmt.Errorf("inject alert: %w", err)
	}
	alert := asMap(resp["alert"])
	ticket := asMap(resp["ticket"])
	alertID, ticketID := asStr(alert["id"]), asStr(ticket["id"])
	info("注入 P1 告警：%s（%s，service=%s），生成工单 %s（open）", alertID, asStr(alert["title"]), asStr(alert["service"]), ticketID)

	task, err := d.waitTask(20*time.Second, func(t map[string]any) bool {
		return asStr(t["status"]) == "waiting_approval"
	})
	if err != nil {
		return err
	}
	taskID := asStr(task["task_id"])
	steps := asList(task["steps"])
	if len(steps) != 3 {
		return fmt.Errorf("expected 3 planned steps, got %d", len(steps))
	}
	info("任务 %s：3 个步骤（read→read→write）；step-1/step-2 只读已自动执行，step-3 写操作被治理挂起等待审批", taskID)

	tk, _, _ := d.demoAPI("GET", "/api/tickets/"+ticketID, nil)
	if asStr(tk["status"]) != "open" {
		return fmt.Errorf("ticket %s should still be open before approval, got %s", ticketID, asStr(tk["status"]))
	}
	var apr map[string]any
	if err := waitFor(10*time.Second, 100*time.Millisecond, "pending approval created", func() (bool, error) {
		approvals, _, err := d.api("GET", "/api/approvals?status=pending", nil)
		if err != nil {
			return false, nil
		}
		for _, it := range asList(approvals["approvals"]) {
			a := asMap(it)
			if asStr(a["task_id"]) == taskID {
				apr = a
				return true, nil
			}
		}
		return false, nil
	}); err != nil {
		return err
	}
	approvalID := asStr(apr["approval_id"])
	info("待审批 %s：tool=%s risk=%s required_approvals=%v args_digest=%s…", approvalID, asStr(apr["tool_name"]), asStr(apr["risk"]), apr["required_approvals"], short(asStr(apr["args_digest"])))
	info("审批摘要：%s", asStr(apr["request_summary"]))
	info("审批挂起期间工单状态 = %s（未批准的命令在触点 PEP 也不会执行）", asStr(tk["status"]))

	dec, code, err := d.apiAs("oncall-lead", []string{"approver"}, "POST", "/api/approvals/"+approvalID+"/decision", map[string]any{
		"decision": "approved", "approver": "oncall-lead", "comment": "demo: 同意确认工单",
	})
	if err != nil || code != 200 {
		return fmt.Errorf("approve failed (code=%d): %v %v", code, err, dec)
	}
	info("审批通过：approver=oncall-lead（IdP 角色 approver），审批凭证绑定 args_digest 与幂等键（Temporal 工作流从挂起恢复）")

	task, err = d.waitTask(25*time.Second, func(t map[string]any) bool {
		return asStr(t["task_id"]) == taskID && (asStr(t["status"]) == "succeeded" || asStr(t["status"]) == "failed" || asStr(t["status"]) == "canceled")
	})
	if err != nil {
		return err
	}
	if asStr(task["status"]) != "succeeded" {
		return fmt.Errorf("task ended with status=%s reason=%s", asStr(task["status"]), asStr(task["reason"]))
	}
	if !asBool(task["reconciled"]) {
		return errors.New("task succeeded but not marked reconciled")
	}
	info("任务终态：status=succeeded reconciled=true skill_ref=%s manifest=%s", short(asStr(task["skill_ref"])), manifestIDOf(task))
	for _, st := range asList(task["steps"]) {
		sm := asMap(st)
		info("  %s tool=%-22s status=%-9s decision=%-7s outcome=%-9s receipt=%s idempotent_replay=%v",
			asStr(sm["step_id"]), asStr(sm["tool_name"]), asStr(sm["status"]), asStr(sm["decision"]), asStr(sm["outcome"]), short(asStr(sm["receipt_id"])), asBool(sm["idempotent_replay"]))
	}
	tk, _, _ = d.demoAPI("GET", "/api/tickets/"+ticketID, nil)
	actions := asList(tk["actions"])
	if asStr(tk["status"]) != "acknowledged" || len(actions) != 1 {
		return fmt.Errorf("ticket after approval: status=%s actions=%d (want acknowledged/1)", asStr(tk["status"]), len(actions))
	}
	info("演示系统工单 %s：status=%s，副作用动作 %d 次（ack_ticket 经 MCP 工具执行；回执验签 + args_digest/result_digest + 幂等键绑定对账通过）", ticketID, asStr(tk["status"]), len(actions))

	step("5/10 断线续传：断开触点连接 → 断线期间注入 3 条告警 → 重连续传（不丢不重）")
	stBefore, err := d.status()
	if err != nil {
		return err
	}
	acceptedBefore := statNum(stBefore, "events_accepted")
	dupBefore := statNum(stBefore, "events_duplicate_cursor") + statNum(stBefore, "events_duplicate_dedup_key")
	cursorBefore := ackedCursorOf(stBefore, "alerting")
	tasksBefore := tasksTotal(stBefore)
	if _, code, err := d.api("POST", "/api/admin/disconnect", map[string]any{"touchpoint_id": "tp-demo"}); err != nil || code != 200 {
		return fmt.Errorf("disconnect failed: %v code=%d", err, code)
	}
	for i := 1; i <= 3; i++ {
		if _, _, err := d.demoAPI("POST", "/api/alerts", map[string]any{
			"title": fmt.Sprintf("断线期间告警 #%d", i), "severity": 3, "service": "search-api",
		}); err != nil {
			return err
		}
	}
	info("已断开 tp-demo 并注入 3 条 P3 告警（重连退避 600ms，事件在断线期间写入触点本地未确认队列）")
	if err := waitFor(20*time.Second, 150*time.Millisecond, "touchpoint reconnected and resumed 3 events", func() (bool, error) {
		st, err := d.status()
		if err != nil {
			return false, nil
		}
		if statNum(st, "events_accepted") < acceptedBefore+3 {
			return false, nil
		}
		if ackedCursorOf(st, "alerting") < cursorBefore+3 {
			return false, nil
		}
		gw := asMap(st["gateway"])
		for _, c := range asList(gw["connections"]) {
			cm := asMap(c)
			if asStr(cm["touchpoint_id"]) == "tp-demo" && asStr(cm["state"]) == "active" {
				return true, nil
			}
		}
		return false, nil
	}); err != nil {
		return err
	}
	stAfter, _ := d.status()
	acceptedAfter := statNum(stAfter, "events_accepted")
	dupAfter := statNum(stAfter, "events_duplicate_cursor") + statNum(stAfter, "events_duplicate_dedup_key")
	cursorAfter := ackedCursorOf(stAfter, "alerting")
	if acceptedAfter != acceptedBefore+3 || dupAfter != dupBefore || cursorAfter != cursorBefore+3 {
		return fmt.Errorf("resume check failed: accepted %d→%d dup %d→%d cursor %d→%d", acceptedBefore, acceptedAfter, dupBefore, dupAfter, cursorBefore, cursorAfter)
	}
	if tasksTotal(stAfter) != tasksBefore {
		return fmt.Errorf("resume generated unexpected tasks: %d → %d", tasksBefore, tasksTotal(stAfter))
	}
	info("断线续传结果：acked_cursor %d → %d，events_accepted +%d，重复 +%d，丢失 0，新增任务 0（P3 告警触发策略不匹配）", cursorBefore, cursorAfter, acceptedAfter-acceptedBefore, dupAfter-dupBefore)

	step("6/10 去重：请求触点按游标重放已发事件 → 星核按 (source,cursor) + dedup_key 丢弃重复")
	totalProduced := cursorAfter
	beforeReplay, _ := d.status()
	dupCurBefore := statNum(beforeReplay, "events_duplicate_cursor")
	tasksBeforeReplay := tasksTotal(beforeReplay)
	replayResp, code, err := d.api("POST", "/api/admin/replay", map[string]any{
		"touchpoint_id": "tp-demo", "source": "alerting", "from_cursor": 1, "to_cursor": totalProduced, "actor": "demo-operator",
	})
	if err != nil || code != 200 {
		return fmt.Errorf("replay command failed (code=%d): %v %v", code, err, replayResp)
	}
	if asStr(replayResp["outcome"]) != "succeeded" {
		return fmt.Errorf("replay receipt outcome=%s reason=%s", asStr(replayResp["outcome"]), asStr(replayResp["reason"]))
	}
	info("重放命令回执：%s  result=%s", short(asStr(replayResp["receipt_id"])), asStr(replayResp["result_json"]))
	if err := waitFor(10*time.Second, 100*time.Millisecond, "replayed events deduplicated", func() (bool, error) {
		st, err := d.status()
		if err != nil {
			return false, nil
		}
		return statNum(st, "events_duplicate_cursor") >= dupCurBefore+totalProduced && tasksTotal(st) == tasksBeforeReplay, nil
	}); err != nil {
		return err
	}
	afterReplay, _ := d.status()
	info("重放 %d 条重复事件：duplicate_cursor +%d，新增任务 0，events_accepted 不变（%d）——重放复用 cursor 与 dedup_key，幂等消费", totalProduced, statNum(afterReplay, "events_duplicate_cursor")-dupCurBefore, statNum(afterReplay, "events_accepted"))

	step("7/10 信用背压：暂停漏斗消费者制造积压 → 星核收紧 credit → 触点暂停发送 → 恢复后全部送达")
	if _, code, err := d.api("POST", "/api/admin/consumers/consumer_funnel/pause", nil); err != nil || code != 200 {
		return fmt.Errorf("pause consumer failed: %v code=%d", err, code)
	}

	const burstCount = 24
	cursorBeforeBurst := ackedCursorOf(afterReplay, "alerting")
	producedTotal := cursorBeforeBurst + burstCount
	for i := 1; i <= burstCount; i++ {
		if _, _, err := d.demoAPI("POST", "/api/alerts", map[string]any{
			"title": fmt.Sprintf("背压演示告警 #%d", i), "severity": 3, "service": "gateway",
		}); err != nil {
			return err
		}
	}
	var pausedStatus map[string]any
	if err := waitFor(12*time.Second, 100*time.Millisecond, "credit tightened to pause", func() (bool, error) {
		st, err := d.status()
		if err != nil {
			return false, nil
		}
		gw := asMap(st["gateway"])
		if asStr(gw["credit_action"]) == "pause" && asNum(gw["credit"]) == 0 && asNum(gw["backlog"]) >= 4 {
			pausedStatus = st
			return true, nil
		}
		return false, nil
	}); err != nil {
		return err
	}
	ackedAtPause := ackedCursorOf(pausedStatus, "alerting")
	if ackedAtPause >= producedTotal {
		return fmt.Errorf("backpressure did not slow touchpoint: acked %d of %d", ackedAtPause, producedTotal)
	}
	pausedGW := asMap(pausedStatus["gateway"])
	info("注入 %d 条告警后：backlog=%v，credit=%v，action=%s；已确认游标 %d / 已产生事件 %d → 触点减速/暂停，剩余 %d 条留在触点本地未确认队列",
		burstCount, pausedGW["backlog"], pausedGW["credit"], asStr(pausedGW["credit_action"]), ackedAtPause, producedTotal, producedTotal-ackedAtPause)
	if _, code, err := d.api("POST", "/api/admin/consumers/consumer_funnel/resume", nil); err != nil || code != 200 {
		return fmt.Errorf("resume consumer failed: %v code=%d", err, code)
	}
	if err := waitFor(20*time.Second, 100*time.Millisecond, "backlog drained and credits restored", func() (bool, error) {
		st, err := d.status()
		if err != nil {
			return false, nil
		}
		gw := asMap(st["gateway"])
		return ackedCursorOf(st, "alerting") == producedTotal && asNum(gw["backlog"]) == 0 && asStr(gw["credit_action"]) == "normal", nil
	}); err != nil {
		return err
	}
	stDrained, _ := d.status()
	if tasksTotal(stDrained) != tasksBeforeReplay {
		return fmt.Errorf("backpressure burst created unexpected tasks: %d → %d", tasksBeforeReplay, tasksTotal(stDrained))
	}
	info("恢复消费者后：backlog=0，credit_action=normal，acked_cursor=%d（%d 条全部送达），新增任务 0", ackedCursorOf(stDrained, "alerting"), burstCount)

	step("8/10 急停：在途任务挂起审批时触发全局急停 → 任务取消、审批中止、新事件被阻断、不下发任何命令")
	if _, _, err := d.demoAPI("POST", "/api/alerts", map[string]any{
		"title": "急停演示 P1 告警", "severity": 1, "service": "payments",
	}); err != nil {
		return err
	}
	estopTask, err := d.waitTask(20*time.Second, func(t map[string]any) bool {
		return asStr(t["status"]) == "waiting_approval"
	})
	if err != nil {
		return err
	}
	estopTaskID := asStr(estopTask["task_id"])
	estopApprovalID := ""
	if err := waitFor(10*time.Second, 100*time.Millisecond, "estop task pending approval created", func() (bool, error) {
		approvals, _, err := d.api("GET", "/api/approvals?status=pending", nil)
		if err != nil {
			return false, nil
		}
		for _, it := range asList(approvals["approvals"]) {
			a := asMap(it)
			if asStr(a["task_id"]) == estopTaskID {
				estopApprovalID = asStr(a["approval_id"])
				return true, nil
			}
		}
		return false, nil
	}); err != nil {
		return err
	}
	stE, _ := d.status()
	ticketOfEstopTask := ""

	if st := asMap(estopTask); st != nil {
		for _, s := range asList(estopTask["steps"]) {
			params := asMap(asMap(s)["params"])
			if tid := asStr(params["ticket_id"]); tid != "" && asStr(asMap(s)["tool_name"]) == "alerting.ack_ticket" {
				ticketOfEstopTask = tid
			}
		}
	}
	estopResp, code, err := d.api("POST", "/api/admin/estop", map[string]any{
		"scope": "global", "actor": "demo-operator", "reason": "演示全局急停",
	})
	if err != nil || code != 200 {
		return fmt.Errorf("estop failed: %v code=%d", err, code)
	}
	info("全局急停已触发（signaled_tasks=%v）；任务 %s 处于 waiting_approval", estopResp["signaled_tasks"], estopTaskID)
	if err := waitFor(8*time.Second, 100*time.Millisecond, "task canceled by estop", func() (bool, error) {
		t, _, err := d.api("GET", "/api/tasks/"+estopTaskID, nil)
		if err != nil {
			return false, nil
		}
		return asStr(t["status"]) == "canceled", nil
	}); err != nil {
		return err
	}

	decResp, decCode, _ := d.apiAs("oncall-lead", []string{"approver"}, "POST", "/api/approvals/"+estopApprovalID+"/decision", map[string]any{
		"decision": "approved", "approver": "oncall-lead", "comment": "estop demo: late approval attempt",
	})
	if decCode == 200 {

		info("注意：迟到批准返回 200（final=%v），由治理关口兜底拦截", decResp["final"])
	} else {
		info("急停后对已取消审批点击批准：被拒绝（HTTP %d：%s）", decCode, short(asStr(decResp["message"])))
	}
	if ticketOfEstopTask != "" {
		tk, _, _ := d.demoAPI("GET", "/api/tickets/"+ticketOfEstopTask, nil)
		if len(asList(tk["actions"])) != 0 {
			return fmt.Errorf("estop task ticket %s had side effects: %v", ticketOfEstopTask, tk["actions"])
		}
	}
	estopTask, _, _ = d.api("GET", "/api/tasks/"+estopTaskID, nil)
	if asStr(estopTask["status"]) != "canceled" {
		return fmt.Errorf("estop task status=%s reason=%s, want canceled", asStr(estopTask["status"]), asStr(estopTask["reason"]))
	}
	info("在途任务 %s：status=%s（reason=%s），工单 %s 未被确认（副作用 0 次）", estopTaskID, asStr(estopTask["status"]), asStr(estopTask["reason"]), ticketOfEstopTask)

	estopBlockedBefore := funnelNum(stE, "estop_blocked")
	respNew, _, err := d.demoAPI("POST", "/api/alerts", map[string]any{
		"title": "急停期间新告警（应被阻断）", "severity": 1, "service": "payments",
	})
	if err != nil {
		return err
	}
	blockedTicket := asStr(asMap(respNew["ticket"])["id"])
	time.Sleep(1200 * time.Millisecond)
	stAfterEstop, _ := d.status()
	if tasksTotal(stAfterEstop) != tasksTotal(stE) {
		return fmt.Errorf("estop did not block new trigger: tasks %d → %d", tasksTotal(stE), tasksTotal(stAfterEstop))
	}
	if funnelNum(stAfterEstop, "estop_blocked") <= estopBlockedBefore {
		return fmt.Errorf("estop_blocked counter did not increase")
	}
	tkb, _, _ := d.demoAPI("GET", "/api/tickets/"+blockedTicket, nil)
	if len(asList(tkb["actions"])) != 0 {
		return fmt.Errorf("estop-blocked ticket %s has side effects", blockedTicket)
	}
	info("急停期间注入 P1 告警：触发被阻断（funnel.estop_blocked +1），任务总数不变（%d），新工单 %s 保持 open、副作用 0", tasksTotal(stAfterEstop), blockedTicket)
	if _, code, err := d.api("POST", "/api/admin/estop/release", map[string]any{"scope": "global", "actor": "demo-operator"}); err != nil || code != 200 {
		return fmt.Errorf("estop release failed: %v code=%d", err, code)
	}
	info("急停已解除")

	step("9/10 北向意图、全链路 trace（北向→星核→Command→触点→MCP）、核心指标与 OTLP 导出")
	traceID, err := d.northboundTrace()
	if err != nil {
		return err
	}
	info("北向意图任务完成：trace_id=%s（traceparent 全链路透传）", traceID)
	requiredSpans := []struct{ service, component string }{
		{"agentos-core", "northbound"},
		{"agentos-core", "core.hub"},
		{"agentos-core", "core.orchestration"},
		{"agentos-core", "core.gateway"},
		{"agentos-touchpoint", "touchpoint"},
		{"agentos-touchpoint", "touchpoint.mcp"},
		{"agentos-mcp-server", "mcp-server"},
	}
	for _, rs := range requiredSpans {
		if !waitCollectorSpan(d.collector, traceID, rs.service, rs.component, 8*time.Second) {
			return fmt.Errorf("trace %s missing span service=%s component=%s", traceID, rs.service, rs.component)
		}
	}
	spans := d.collector.traceSpans(traceID)
	seenSpan := map[string]bool{}
	spanSummary := []string{}
	for _, sp := range spans {
		key := sp.Service + "/" + sp.Component + "/" + sp.Name
		if !seenSpan[key] {
			seenSpan[key] = true
			spanSummary = append(spanSummary, key)
		}
	}
	info("全链路 trace 贯通：trace_id=%s spans=%d %v", traceID, len(spans), spanSummary)
	if err := waitFor(10*time.Second, 120*time.Millisecond, "OTLP collector received metrics/traces/logs", func() (bool, error) {
		s := d.collector.summary()
		return asNum(s["metrics_requests"]) > 0 && asNum(s["traces_requests"]) > 0 && asNum(s["logs_requests"]) > 0 && asNum(s["span_count"]) >= float64(len(requiredSpans)), nil
	}); err != nil {
		return err
	}
	cs := d.collector.summary()
	info("本地 OTLP collector 收到导出：metrics_requests=%v traces_requests=%v logs_requests=%v log_records=%v spans=%v services=%v metric_names=%v",
		cs["metrics_requests"], cs["traces_requests"], cs["logs_requests"], cs["log_records"], cs["span_count"], cs["services"], cs["metric_names"])
	if _, _, verr := d.api("GET", "/api/audit/verify", nil); verr != nil {
		return fmt.Errorf("audit verify before observability snapshot failed: %w", verr)
	}
	obsSnap, code, err := d.api("GET", "/api/observability", nil)
	if err != nil || code != 200 {
		return fmt.Errorf("fetch observability snapshot failed (code=%d): %v", code, err)
	}
	ov := asMap(obsSnap["overview"])
	hists := asMap(obsSnap["histograms"])
	approvalWait := asMap(asMap(hists["agentos.approval.wait_ms"]))
	approvalWaitCount := 0.0
	for _, series := range approvalWait {
		approvalWaitCount += asNum(asMap(series)["count"])
	}
	if asNum(ov["events_total"]) <= 0 || asNum(ov["funnel_entered"]) <= 0 || asNum(ov["funnel_pass_rate"]) <= 0 ||
		asNum(ov["wakeups"]) <= 0 || asNum(ov["tasks_created"]) < 2 || asNum(ov["task_success_rate"]) <= 0 ||
		asNum(ov["approvals_decided"]) < 2 || asNum(ov["reconcile_total"]) <= 0 || approvalWaitCount <= 0 ||
		asNum(ov["audit_records"]) <= 0 || asNum(ov["audit_chain_valid"]) != 1 || asNum(ov["tokens_total"]) <= 0 ||
		asNum(ov["traces"]) <= 0 || asNum(ov["spans"]) <= 0 {
		return fmt.Errorf("observability overview missing core metrics: %v", ov)
	}
	info("核心指标：事件量=%v 漏斗进入=%v 通过率=%.1f%% 唤醒=%v 任务创建=%v 任务成功=%v 成功率=%.1f%% 审批决定=%v 审批平均耗时=%.2fms 审批P95=%.2fms 对账=%v unknown=%v 命令P99=%.2fms 步骤P99=%.2fms 任务P99=%.2fms 审计记录=%v 审计链valid=%v tokens=%v cost=%.6f traces=%v spans=%v",
		ov["events_total"], ov["funnel_entered"], asNum(ov["funnel_pass_rate"])*100, ov["wakeups"], ov["tasks_created"],
		ov["tasks_succeeded"], asNum(ov["task_success_rate"])*100, ov["approvals_decided"], asNum(ov["approval_wait_ms_avg"]),
		asNum(ov["approval_wait_ms_p95"]), ov["reconcile_total"], ov["unknown_total"], asNum(ov["command_latency_p99_ms"]),
		asNum(ov["step_latency_p99_ms"]), asNum(ov["task_latency_p99_ms"]), ov["audit_records"], ov["audit_chain_valid"],
		ov["tokens_total"], asNum(ov["cost_usd_total"]), ov["traces"], ov["spans"])
	for _, lf := range []string{"observability-core.jsonl", "observability-touchpoint.jsonl", "observability-mcp.jsonl"} {
		path := filepath.Join(d.runDir, "logs", lf)
		raw, rerr := os.ReadFile(path)
		if rerr != nil || len(strings.TrimSpace(string(raw))) == 0 {
			return fmt.Errorf("structured log file missing or empty: %s (%v)", path, rerr)
		}
		for _, ln := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var entry map[string]any
			if jerr := json.Unmarshal([]byte(ln), &entry); jerr != nil {
				return fmt.Errorf("structured log %s has non-JSON line: %v", path, jerr)
			}
			if asStr(entry["msg"]) == "" || asStr(entry["component"]) == "" {
				return fmt.Errorf("structured log %s missing msg/component: %s", path, short(ln))
			}
		}
	}
	info("结构化日志导出（JSON Lines）：observability-core.jsonl / observability-touchpoint.jsonl / observability-mcp.jsonl")

	step("10/10 审计哈希链校验、审计补齐字段抽查与收尾")
	verify, _, err := d.api("GET", "/api/audit/verify", nil)
	if err != nil {
		return err
	}
	if !asBool(verify["valid"]) {
		return fmt.Errorf("audit chain invalid: %v", verify)
	}
	auditRec, _, err := d.api("GET", "/api/audit?limit=500", nil)
	if err != nil {
		return err
	}
	typeCount := map[string]int{}
	assemblyWithModel := 0
	commandWithTrace := 0
	auditIDCount := 0
	principalCount := 0
	total := 0
	for _, r := range asList(auditRec["records"]) {
		rm := asMap(r)
		et := asStr(rm["event_type"])
		typeCount[et]++
		total++
		if asStr(rm["audit_id"]) != "" {
			auditIDCount++
		}
		if len(asMap(rm["principal"])) > 0 {
			principalCount++
		}
		if et == "assembly" && asStr(rm["model_profile"]) != "" && asNum(rm["token_usage"]) > 0 {
			assemblyWithModel++
		}
		if et == "command" && asStr(rm["trace_id"]) != "" {
			commandWithTrace++
		}
	}
	if assemblyWithModel == 0 {
		return fmt.Errorf("audit records missing assembly model_profile/token_usage fields")
	}
	if commandWithTrace == 0 {
		return fmt.Errorf("audit records missing command trace_id fields")
	}
	if auditIDCount != total || principalCount == 0 {
		return fmt.Errorf("audit records missing audit_id/principal fields: audit_id=%d/%d principal=%d", auditIDCount, total, principalCount)
	}
	info("审计补齐字段抽查：records=%d audit_id=%d/%d principal=%d assembly(model_profile+token_usage)=%d command(trace_id)=%d", total, auditIDCount, total, principalCount, assemblyWithModel, commandWithTrace)
	info("审计哈希链校验：valid=%v records=%v；记录类型分布=%v", verify["valid"], verify["count"], typeCount)
	info("本次运行目录（每次隔离）：%s", d.runDir)
	info("日志目录：%s（agentd.log / touchpointd.log / demo-system.log / mcp-server.log / temporal.log）", filepath.Join(d.runDir, "logs"))
	return nil
}

func (d *demo) northboundTrace() (string, error) {
	if d.idpSigner == nil {
		return "", errors.New("local idp signer unavailable")
	}
	resp, code, err := d.demoAPI("POST", "/api/alerts", map[string]any{
		"title": "北向意图演示工单", "severity": 4, "service": "checkout-api",
	})
	if err != nil || (code != 200 && code != 201) {
		return "", fmt.Errorf("create P4 alert for northbound intent failed (code=%d): %v", code, err)
	}
	alertID := asStr(asMap(resp["alert"])["id"])
	ticketID := asStr(asMap(resp["ticket"])["id"])
	traceID := strings.ReplaceAll(uuid.NewString(), "-", "")
	spanID := strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	traceparent := "00-" + traceID + "-" + spanID + "-01"
	mint := func(subject, dept string, roles, scope []string, maxSens string) (string, error) {
		return d.idpSigner.Sign(identity.Claims{
			Issuer: "agentos-local-idp", Subject: subject, Audience: []string{"agentos"},
			ExpiresAt: time.Now().Add(10 * time.Minute).Unix(),
			DeptID:    dept, Roles: roles, Scope: scope, MaxSensitivity: maxSens,
			JTI: "jti-north-" + subject + "-" + uuid.NewString()[:8],
		})
	}
	reqToken, err := mint("north-alice", "it-ops", []string{"requester"}, []string{"alerting.read", "alerting.ticket.ack"}, "S1")
	if err != nil {
		return traceID, err
	}
	intentBody := map[string]any{
		"text":            "处置北向意图：确认工单 " + ticketID,
		"idempotency_key": "north-" + uuid.NewString()[:8],
		"task_hint": map[string]any{
			"skill_id": "alert-triage", "touchpoint_id": "tp-demo",
			"context": map[string]any{"alert_id": alertID, "ticket_id": ticketID},
		},
	}
	intentResp, intentCode, err := d.doJSON("POST", "http://"+d.northAddr+"/hub/v1/intents", intentBody, map[string]string{
		"Authorization": "Bearer " + reqToken, "traceparent": traceparent,
	})
	if err != nil || intentCode != 200 {
		return traceID, fmt.Errorf("northbound intent failed (code=%d): %v %v", intentCode, err, intentResp)
	}
	taskID := asStr(intentResp["task_id"])
	if taskID == "" {
		return traceID, fmt.Errorf("northbound intent returned empty task_id: %v", intentResp)
	}
	if err := waitFor(20*time.Second, 150*time.Millisecond, "northbound task waiting approval", func() (bool, error) {
		m, c, e := d.api("GET", "/api/tasks/"+taskID, nil)
		if e != nil || c != 200 {
			return false, nil
		}
		if asStr(m["status"]) == "waiting_approval" {
			return true, nil
		}
		if asStr(m["status"]) == "failed" {
			return false, fmt.Errorf("northbound task failed early: %s", asStr(m["reason"]))
		}
		return false, nil
	}); err != nil {
		return traceID, err
	}
	var approval map[string]any
	if err := waitFor(10*time.Second, 100*time.Millisecond, "northbound task approval pending", func() (bool, error) {
		approvals, c, e := d.api("GET", "/api/approvals?status=pending", nil)
		if e != nil || c != 200 {
			return false, nil
		}
		for _, it := range asList(approvals["approvals"]) {
			am := asMap(it)
			if asStr(am["task_id"]) == taskID {
				approval = am
				return true, nil
			}
		}
		return false, nil
	}); err != nil {
		return traceID, err
	}
	approvalID := asStr(approval["approval_id"])
	argsDigest := asStr(approval["args_digest"])
	approverToken, err := mint("oncall-lead", "it-ops", []string{"approver"}, []string{"alerting.read", "alerting.ticket.ack"}, "S1")
	if err != nil {
		return traceID, err
	}
	decResp, decCode, err := d.doJSON("POST", "http://"+d.northAddr+"/hub/v1/approvals/"+approvalID+"/decision", map[string]any{
		"args_digest": argsDigest, "decision": "approved", "comment": "北向演示审批",
	}, map[string]string{
		"Authorization": "Bearer " + approverToken, "traceparent": traceparent,
	})
	if err != nil || decCode != 200 || asStr(decResp["status"]) != "approved" {
		return traceID, fmt.Errorf("northbound approval failed (code=%d): %v %v", decCode, err, decResp)
	}
	if err := waitFor(25*time.Second, 150*time.Millisecond, "northbound task succeeded", func() (bool, error) {
		m, c, e := d.api("GET", "/api/tasks/"+taskID, nil)
		if e != nil || c != 200 {
			return false, nil
		}
		if asStr(m["status"]) == "succeeded" {
			return true, nil
		}
		if asStr(m["status"]) == "failed" {
			return false, fmt.Errorf("northbound task failed: %s", asStr(m["reason"]))
		}
		return false, nil
	}); err != nil {
		return traceID, err
	}
	tk, _, _ := d.demoAPI("GET", "/api/tickets/"+ticketID, nil)
	if asStr(tk["status"]) != "acknowledged" || len(asList(tk["actions"])) != 1 {
		return traceID, fmt.Errorf("northbound ticket %s unexpected: status=%s actions=%d", ticketID, asStr(tk["status"]), len(asList(tk["actions"])))
	}
	info("北向入口 POST /hub/v1/intents（Bearer IdP 令牌，traceparent 头）→ 任务 %s → 北向审批 %s → 工单 %s status=%s actions=%d",
		taskID, approvalID, ticketID, asStr(tk["status"]), len(asList(tk["actions"])))
	return traceID, nil
}

func waitHTTP(url string, timeout time.Duration) error {
	hc := &http.Client{Timeout: 1 * time.Second}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := hc.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				return nil
			}
		}
		time.Sleep(120 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for %s", url)
}

func waitTCP(addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for tcp %s", addr)
}

func waitFor(timeout, interval time.Duration, desc string, fn func() (bool, error)) error {
	deadline := time.Now().Add(timeout)
	for {
		ok, err := fn()
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timeout waiting for: %s", desc)
		}
		time.Sleep(interval)
	}
}

func (d *demo) api(method, path string, body any) (map[string]any, int, error) {
	return d.doJSON(method, "http://"+d.controlAddr+path, body, map[string]string{"X-Admin-Token": d.adminToken})
}

func (d *demo) apiAs(subject string, roles []string, method, path string, body any) (map[string]any, int, error) {
	headers := map[string]string{"X-Admin-Token": d.adminToken}
	if d.idpSigner != nil {
		tok, err := d.idpSigner.Sign(identity.Claims{
			Issuer:    "agentos-local-idp",
			Subject:   subject,
			Audience:  []string{"agentos-control"},
			ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
			DeptID:    "it-ops",
			Roles:     roles,
			JTI:       "jti-" + subject + "-" + uuid.NewString()[:8],
		})
		if err != nil {
			return nil, 0, err
		}
		headers["Authorization"] = "Bearer " + tok
	}
	return d.doJSON(method, "http://"+d.controlAddr+path, body, headers)
}

func (d *demo) demoAPI(method, path string, body any) (map[string]any, int, error) {
	return d.doJSON(method, "http://"+d.demoAddr+path, body, nil)
}

func (d *demo) doJSON(method, url string, body any, headers map[string]string) (map[string]any, int, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := d.hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("decode %s %s: %w (body=%s)", method, url, err, short(string(raw)))
	}
	return m, resp.StatusCode, nil
}

func (d *demo) status() (map[string]any, error) {
	m, code, err := d.api("GET", "/api/status", nil)
	if err != nil {
		return nil, err
	}
	if code != 200 {
		return nil, fmt.Errorf("status HTTP %d: %v", code, m)
	}
	return m, nil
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

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func asList(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return nil
}

func asStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func asNum(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}

func asBool(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

func short(s string) string {
	if len(s) <= 14 {
		return s
	}
	return s[:14] + "…"
}

func statNum(st map[string]any, key string) int64 {
	gw := asMap(st["gateway"])
	stats := asMap(gw["stats"])
	return int64(asNum(stats[key]))
}

func funnelNum(st map[string]any, key string) int64 {
	f := asMap(st["funnel"])
	return int64(asNum(f[key]))
}

func tasksTotal(st map[string]any) int64 {
	t := asMap(st["tasks"])
	return int64(asNum(t["total"]))
}

func ackedCursorOf(st map[string]any, source string) int64 {
	gw := asMap(st["gateway"])
	for _, c := range asList(gw["connections"]) {
		cm := asMap(c)
		acked := asMap(cm["acked_cursors"])
		if v, ok := acked[source]; ok {
			return int64(asNum(v))
		}
	}
	return 0
}

func manifestIDOf(task map[string]any) string {
	m := asMap(task["manifest"])
	return asStr(m["manifest_id"])
}
