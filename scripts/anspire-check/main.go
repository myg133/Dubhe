package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type staticGateway struct {
	summary *pb.SkillSummary
	doc     *pb.SkillDocument
}

func (g *staticGateway) DescribeSkill(ctx context.Context, tpID, skillID, version, traceID string) (*pb.SkillSummary, error) {
	return proto.Clone(g.summary).(*pb.SkillSummary), nil
}

func (g *staticGateway) FetchSkill(ctx context.Context, tpID, skillID, version, expectedDigest, traceID string) (*pb.SkillDocument, error) {
	return proto.Clone(g.doc).(*pb.SkillDocument), nil
}

func (g *staticGateway) SendCommandAndWaitReceipt(ctx context.Context, cmd *pb.Command) (*pb.Receipt, error) {
	return nil, fmt.Errorf("unexpected command in prepare plan check")
}

func loadEnvFile(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	mapping := map[string]string{
		"base_url": "AGENTOS_ANSPIRE_BASE_URL",
		"api-key":  "AGENTOS_ANSPIRE_API_KEY",
		"api_key":  "AGENTOS_ANSPIRE_API_KEY",
		"model":    "AGENTOS_ANSPIRE_MODEL",
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		i := strings.Index(line, "=")
		if i <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:i])
		val := strings.Trim(strings.TrimSpace(line[i+1:]), "\"'")
		target, ok := mapping[key]
		if !ok || val == "" {
			continue
		}
		if os.Getenv(target) == "" {
			if err := os.Setenv(target, val); err != nil {
				return "", fmt.Errorf("set %s failed", target)
			}
		}
	}
	if os.Getenv("AGENTOS_ANSPIRE_BASE_URL") == "" || os.Getenv("AGENTOS_ANSPIRE_API_KEY") == "" || os.Getenv("AGENTOS_ANSPIRE_MODEL") == "" {
		return "", fmt.Errorf("env file missing base_url/model/api-key")
	}
	return os.Getenv("AGENTOS_ANSPIRE_API_KEY"), nil
}

func redact(s, secret string) string {
	if secret != "" {
		s = strings.ReplaceAll(s, secret, "sk-****")
	}
	return s
}

func main() {
	os.Exit(run())
}

func run() int {
	envFile := flag.String("env-file", "", "optional env file mapping base_url/model/api-key to AGENTOS_ANSPIRE_*")
	outPath := flag.String("out", "", "write sanitized evidence JSON to path")
	dataDir := flag.String("data-dir", filepath.Join("var", "ms09b-evidence", "real-run-data"), "data dir for the check store")
	skillFile := flag.String("skill-file", filepath.Join("demo", "skills", "alert-triage", "1.0.0", "SKILL.md"), "SKILL.md used for the skill package")
	modelTier := flag.String("model-tier", "tier-a", "requested model tier")
	flag.Parse()

	secret := ""
	if strings.TrimSpace(*envFile) != "" {
		s, err := loadEnvFile(*envFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "[anspire-check] env file failed:", err)
			return 2
		}
		secret = s
	}
	baseURLEnv := os.Getenv("AGENTOS_ANSPIRE_BASE_URL")
	apiKey := os.Getenv("AGENTOS_ANSPIRE_API_KEY")
	model := os.Getenv("AGENTOS_ANSPIRE_MODEL")
	if baseURLEnv == "" || apiKey == "" || model == "" {
		fmt.Fprintln(os.Stderr, "[anspire-check] requires AGENTOS_ANSPIRE_BASE_URL, AGENTOS_ANSPIRE_API_KEY and AGENTOS_ANSPIRE_MODEL (or -env-file secrets/keys.env)")
		return 2
	}
	if secret == "" {
		secret = apiKey
	}
	skillBytes, err := os.ReadFile(*skillFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[anspire-check] read skill file failed:", err)
		return 2
	}
	if err := os.MkdirAll(*dataDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "[anspire-check] mkdir failed:", err)
		return 2
	}

	cfg := &config.Config{
		CoreID:         "anspire-check",
		DeploymentMode: "production",
		GRPCListen:     "127.0.0.1:0",
		ControlListen:  "127.0.0.1:0",
		DataDir:        *dataDir,
		Temporal:       config.TemporalConfig{Address: "127.0.0.1:1"},
		Credit:         config.CreditConfig{Window: 12, LowWatermark: 3, HighWatermark: 6, RetryAfterMs: 20},
		Inference: config.InferenceConfig{
			Provider: "anspire", TimeoutMs: 60000, MaxAttempts: 2, BackoffMs: 200,
		},
		AdminTokenEnv: "AGENTOS_ADMIN_TOKEN",
		Security:      config.SecurityConfig{Transport: config.TransportSecurity{Mode: "dev_plaintext"}},
	}
	cfg.ApplyDefaults()
	if err := cfg.ValidateInference(); err != nil {
		fmt.Fprintln(os.Stderr, "[anspire-check] config validation failed:", err)
		return 2
	}

	st, err := store.Open(filepath.Join(*dataDir, "core.db"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "[anspire-check] open store failed:", err)
		return 2
	}
	defer st.Close()
	au := audit.New(st)
	coreKP, err := sign.GenerateKeyPair()
	if err != nil {
		fmt.Fprintln(os.Stderr, "[anspire-check] key generation failed:", err)
		return 2
	}
	tpKP, err := sign.GenerateKeyPair()
	if err != nil {
		fmt.Fprintln(os.Stderr, "[anspire-check] key generation failed:", err)
		return 2
	}
	reg := registry.New()
	gov := governance.New(cfg, coreKP, st, au, reg)
	state := orchestration.NewStateStore(st)

	const (
		tpID      = "tp-anspire-check"
		skillID   = "alert-triage"
		version   = "1.0.0"
		eventType = "alert.raised"
	)
	boundTools := []string{"alerting.get_alert", "alerting.get_ticket", "alerting.ack_ticket"}
	toolContracts := map[string]*pb.ToolContract{
		"alerting.get_alert": {
			Name: "alerting.get_alert", Description: "读取告警", InputSchema: `{"type":"object"}`,
			OutputSchema: `{"type":"object"}`, SideEffect: pb.ToolContract_READ_ONLY,
			Permissions: []string{"alerting.read"}, Sensitivity: "S1", Idempotent: true, Rollback: "none",
			McpServer: "alerting-demo", McpToolName: "get_alert",
		},
		"alerting.get_ticket": {
			Name: "alerting.get_ticket", Description: "读取工单", InputSchema: `{"type":"object"}`,
			OutputSchema: `{"type":"object"}`, SideEffect: pb.ToolContract_READ_ONLY,
			Permissions: []string{"alerting.read"}, Sensitivity: "S1", Idempotent: true, Rollback: "none",
			McpServer: "alerting-demo", McpToolName: "get_ticket",
		},
		"alerting.ack_ticket": {
			Name: "alerting.ack_ticket", Description: "确认工单", InputSchema: `{"type":"object"}`,
			OutputSchema: `{"type":"object"}`, SideEffect: pb.ToolContract_REVERSIBLE_WRITE,
			Permissions: []string{"alerting.ticket.ack"}, Sensitivity: "S1", Idempotent: true,
			Rollback: "manual reopen", McpServer: "alerting-demo", McpToolName: "ack_ticket",
		},
	}
	files := []*pb.FileDigest{{Path: "SKILL.md", Sha256: sign.FileSHA256Hex(skillBytes), Size: int64(len(skillBytes))}}
	digest := sign.PackageDigest(files)
	toolSchemas := make([]*pb.ToolSchema, 0, len(boundTools))
	for _, name := range boundTools {
		toolSchemas = append(toolSchemas, &pb.ToolSchema{Name: name, SideEffect: toolContracts[name].SideEffect.String(), Sensitivity: "S1", Permissions: append([]string(nil), toolContracts[name].Permissions...), Idempotent: true, Rollback: toolContracts[name].Rollback})
	}
	summary := &pb.SkillSummary{
		Found: true, SkillId: skillID, Version: version, Digest: digest,
		BoundTools: append([]string(nil), boundTools...), Summary: "SKILL.md driven triage",
		System: "alerting", Sensitivity: "S1", Permissions: []string{"alerting.read", "alerting.ticket.ack"},
	}
	if err := sign.SignSkillSummary(tpKP, summary); err != nil {
		fmt.Fprintln(os.Stderr, "[anspire-check] sign summary failed:", err)
		return 2
	}
	doc := &pb.SkillDocument{
		Found: true, SkillId: skillID, Version: version, Content: string(skillBytes),
		Tools: toolSchemas, FileDigests: files, Digest: digest,
	}
	if err := sign.SignSkillDocument(tpKP, doc); err != nil {
		fmt.Fprintln(os.Stderr, "[anspire-check] sign document failed:", err)
		return 2
	}
	protoTools := make([]*pb.ToolContract, 0, len(toolContracts))
	for _, name := range boundTools {
		protoTools = append(protoTools, toolContracts[name])
	}
	manifest := &pb.CapabilityManifest{
		TouchpointId: tpID, OwnerDept: "it-ops", Scope: "dept-private", ProtocolVersion: "tp.v1",
		Tools:  protoTools,
		Skills: []*pb.SkillIndex{{SkillId: skillID, Version: version, Digest: digest, BoundTools: append([]string(nil), boundTools...), Permissions: []string{"alerting.read", "alerting.ticket.ack"}, Sensitivity: "S1"}},
		Events: []*pb.EventSource{{Source: "alerting", SensitivityDefault: "S1"}},
	}
	reg.Register(&registry.TouchpointInfo{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private", PublicKey: tpKP.Public,
		Manifest: manifest, ManifestVersion: "sha256:ms09b", Tools: toolContracts,
		Skills: manifest.Skills, EventSources: manifest.Events, Connected: true,
	})

	var observedHeaders map[string]string
	base := inference.NewAnspire(cfg.Inference.Anspire)
	base.RequestObserver = func(h map[string]string) {
		observedHeaders = map[string]string{}
		for k, v := range h {
			observedHeaders[k] = redact(v, secret)
		}
	}
	inf := inference.NewWithRetry(base, inference.RetryOptions{
		MaxAttempts: cfg.Inference.MaxAttempts, Backoff: time.Duration(cfg.Inference.BackoffMs) * time.Millisecond,
		Timeout: time.Duration(cfg.Inference.TimeoutMs) * time.Millisecond, MaxRetryAfter: time.Duration(cfg.Inference.Anspire.MaxRetryAfterMs) * time.Millisecond,
	})
	acts := &orchestration.Activities{Cfg: cfg, State: state, Reg: reg, GW: &staticGateway{summary: summary, doc: doc}, Gov: gov, Inf: inf, Audit: au}

	budget := config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxTokens: 4096, MaxCostUsd: 0.05, MaxWakeups: 5}
	now := time.Now().UnixMilli()
	taskID := "task-anspire-real-1"
	traceID := "09b00000000000000000000000000001"
	scope := []string{"alerting.read", "alerting.ticket.ack"}
	task := &orchestration.TaskState{
		TaskID: taskID, RunID: "run-1", WorkflowID: "wf-" + taskID, Status: orchestration.TaskReceived,
		TriggerID: "trg-anspire-check", PolicyVersion: "trg-anspire-check@v1", DeptID: "it-ops", Requester: "alice",
		RequesterScope: append([]string(nil), scope...), MaxSensitivity: "S1",
		IntentSummary: "处置告警 A-100 并确认工单 T-100", Source: "alerting", SourceTouchpoint: tpID,
		EventID: "evt-anspire-check-1", EventType: eventType, TraceID: traceID, Budget: budget,
		ApprovalIDs: []string{}, ReceiptIDs: []string{}, CreatedAtMs: now, UpdatedAtMs: now,
	}
	if err := state.CreateTask(task); err != nil {
		fmt.Fprintln(os.Stderr, "[anspire-check] create task failed:", err)
		return 2
	}
	in := orchestration.TaskWorkflowInput{
		TaskID: taskID, RunID: "run-1",
		Trigger: orchestration.TriggerInput{
			TriggerID: "trg-anspire-check", PolicyVersion: "trg-anspire-check@v1", DeptID: "it-ops", Requester: "alice",
			RequesterScope: scope, MaxSensitivity: "S1", SourceTouchpoint: tpID, Source: "alerting",
			EventID: "evt-anspire-check-1", EventType: eventType, IntentSummary: task.IntentSummary,
			TargetSkill: skillID, SkillVersion: version, ModelTier: *modelTier, Budget: budget,
			EventContext: map[string]any{
				"source": "alerting", "event_type": eventType, "priority": "NORMAL", "sensitivity": "S1",
				"event_id": "evt-anspire-check-1", "occurred_at_ms": now,
				"payload": map[string]any{"alert_id": "A-100", "ticket_id": "T-100", "severity": 1},
			},
			OccurredAtMs: now,
		},
	}
	plan, planErr := acts.PreparePlan(context.Background(), in)

	stored, _, _ := state.GetTask(taskID)
	verify, _ := au.Verify()
	records, _ := au.List(0)
	ev := map[string]any{
		"command":            "scripts/anspire-check",
		"deployment_mode":    cfg.DeploymentMode,
		"provider":           "anspire",
		"chat_path":          cfg.Inference.Anspire.ChatPath,
		"response_format":    cfg.Inference.Anspire.ResponseFormat,
		"model_tier":         *modelTier,
		"resolved_model":     base.ResolveModel(*modelTier),
		"model_profile":      base.ProfileForModel(base.ResolveModel(*modelTier)),
		"skill_package":      map[string]any{"skill_id": skillID, "version": version, "files": []string{"SKILL.md"}, "procedure_json_present": false},
		"configured_headers": []string{"X-AgentOS-Requester", "X-AgentOS-Dept-Id", "X-AgentOS-Task-Id", "X-AgentOS-Run-Id", "X-AgentOS-Model-Profile", "X-AgentOS-Model-Tier", "X-AgentOS-Max-Sensitivity", "X-AgentOS-Budget-Max-Tool-Calls", "X-AgentOS-Budget-Max-Tokens", "X-AgentOS-Budget-Max-Cost-Usd", "X-AgentOS-Trigger-Id", "X-Trace-Id", "traceparent"},
		"observed_headers":   observedHeaders,
		"auth_scheme":        "Bearer",
		"plan_error":         "",
		"decision":           nil,
		"audit_verify":       map[string]any{"valid": verify.Valid, "count": verify.Count},
		"audit_records":      records,
		"task":               map[string]any{"task_id": taskID, "model_profile": stored.ModelProfile, "model_tier": stored.ModelTier, "token_usage": stored.TokenUsage, "cost_usd": stored.CostUsd},
	}
	if planErr != nil {
		ev["plan_error"] = redact(planErr.Error(), secret)
	} else {
		steps := make([]map[string]any, 0, len(plan.Steps))
		for _, s := range plan.Steps {
			var params any
			_ = json.Unmarshal(s.ParamsJSON, &params)
			steps = append(steps, map[string]any{"step_id": s.StepID, "tool_name": s.ToolName, "params": params, "reason": s.Reason, "expected_impact": s.ExpectedImpact})
		}
		ev["decision"] = map[string]any{"skill_ref": plan.SkillRef, "model_profile": plan.ModelProfile, "summary": plan.Summary, "steps": steps}
	}
	raw, _ := json.MarshalIndent(ev, "", "  ")
	raw = []byte(redact(string(raw), secret))
	if strings.TrimSpace(*outPath) != "" {
		if dir := filepath.Dir(*outPath); dir != "" && dir != "." {
			_ = os.MkdirAll(dir, 0o755)
		}
		if err := os.WriteFile(*outPath, append(raw, '\n'), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "[anspire-check] write evidence failed:", err)
			return 2
		}
	}
	fmt.Printf("[anspire-check] mode=%s provider=anspire model_profile=%s model_tier=%s skill_files=SKILL.md procedure_json_present=false\n", cfg.DeploymentMode, base.ProfileForModel(base.ResolveModel(*modelTier)), *modelTier)
	if len(observedHeaders) > 0 {
		fmt.Printf("[anspire-check] observed_headers=%d requester=%v dept=%v task=%v run=%v model_profile=%v max_sensitivity=%v budget_tokens=%v\n",
			len(observedHeaders), observedHeaders["X-Agentos-Requester"] != "", observedHeaders["X-Agentos-Dept-Id"] != "",
			observedHeaders["X-Agentos-Task-Id"] != "", observedHeaders["X-Agentos-Run-Id"] != "",
			observedHeaders["X-Agentos-Model-Profile"] != "", observedHeaders["X-Agentos-Max-Sensitivity"] != "",
			observedHeaders["X-Agentos-Budget-Max-Tokens"] != "")
	}
	if planErr != nil {
		fmt.Printf("[anspire-check] plan_failed error=%s\n", redact(planErr.Error(), secret))
		fmt.Println("[anspire-check] REAL PREPARE PLAN FAIL")
		return 1
	}
	fmt.Printf("[anspire-check] decision steps=%d tokens=%d cost_usd=%.6f audit_valid=%v audit_count=%d task_model_profile=%s task_tokens=%d task_cost_usd=%.6f\n",
		len(plan.Steps), stored.TokenUsage, stored.CostUsd, verify.Valid, verify.Count, stored.ModelProfile, stored.TokenUsage, stored.CostUsd)
	if !verify.Valid || stored.TokenUsage <= 0 {
		fmt.Println("[anspire-check] REAL PREPARE PLAN FAIL")
		return 1
	}
	fmt.Println("[anspire-check] REAL PREPARE PLAN PASS")
	return 0
}
