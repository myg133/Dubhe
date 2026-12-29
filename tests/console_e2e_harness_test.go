package tests

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/config"
	sys "agentos/demo/system"
	"agentos/shared/identity"
	"agentos/shared/sign"
	"agentos/touchpoint"
)

type ms07Env struct {
	App       *app.App
	Base      string
	Demo      *sys.System
	DemoURL   string
	MCPURL    string
	TPID      string
	Tokens    map[string]string
	IDPKeys   *sign.KeyPair
	SkillsDir string
}

func copyMS07Tree(t *testing.T, src, dst string) {
	t.Helper()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		srcPath := filepath.Join(src, ent.Name())
		dstPath := filepath.Join(dst, ent.Name())
		if ent.IsDir() {
			copyMS07Tree(t, srcPath, dstPath)
			continue
		}
		raw, rerr := os.ReadFile(srcPath)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if werr := os.WriteFile(dstPath, raw, 0o644); werr != nil {
			t.Fatal(werr)
		}
	}
}

func writeMS07File(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func ms07SkillsDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "skills")
	copyMS07Tree(t, filepath.Join("..", "demo", "skills"), dir)
	base := filepath.Join(dir, "ticket-close", "1.0.0")
	writeMS07File(t, filepath.Join(base, "manifest.json"), `{
  "skill_id": "ticket-close",
  "version": "1.0.0",
  "name": "工单关闭（不可逆）",
  "purpose": "对已确认的工单执行不可逆关闭",
  "summary": "不可逆写：关闭工单，必须双人审批与幂等键保护。",
  "inputs": "event.payload.ticket_id",
  "outputs": "工单状态变为 closed",
  "side_effects": "不可逆写：关闭工单（alerting.close_ticket，需双人审批 + 幂等键）",
  "system": "alerting",
  "permissions": ["alerting.ticket.close"],
  "sensitivity": "S1",
  "bound_mcp_server": "alerting-demo",
  "bound_tools": ["alerting.close_ticket"],
  "procedure_file": "procedure.json"
}`)
	writeMS07File(t, filepath.Join(base, "SKILL.md"), "# Skill: ticket-close@1.0.0\n\n关闭工单，不可逆写，必须双人审批。\n")
	writeMS07File(t, filepath.Join(base, "procedure.json"), `{
  "steps": [
    {
      "tool": "alerting.close_ticket",
      "params": {"ticket_id": "{{event.payload.ticket_id}}", "actor": "{{requester.sub}}", "resolution": "closed after manual review"},
      "reason": "关闭工单",
      "expected_impact": "工单关闭（不可逆写，需要双人审批）"
    }
  ]
}`)
	return dir
}

func startMS07RealEnv(t *testing.T) *ms07Env {
	t.Helper()
	temporalAddr := startTestTemporal(t)
	dir := t.TempDir()
	idpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	idpKeyPath := filepath.Join(dir, "idp.key")
	if err := idpKeys.Save(idpKeyPath); err != nil {
		t.Fatal(err)
	}
	signer := identity.NewLocalSigner("agentos-local-idp", "local-idp-1", idpKeys)
	tokens := map[string]string{}
	mint := func(name, subject, dept string, roles, scope []string, maxSens string) {
		tok, serr := signer.Sign(identity.Claims{
			Issuer: "agentos-local-idp", Subject: subject, Audience: []string{"agentos"},
			ExpiresAt: time.Now().Add(30 * time.Minute).Unix(),
			DeptID:    dept, Roles: roles, Scope: scope, MaxSensitivity: maxSens, JTI: "jti-ms07-" + name + "-" + time.Now().Format("150405.000"),
			ActChain: []string{subject, "agentos-core"},
		})
		if serr != nil {
			t.Fatal(serr)
		}
		tokens[name] = tok
	}
	mint("alice", "alice", "it-ops", []string{"requester"}, []string{"alerting.read", "alerting.ticket.ack", "alerting.ticket.close"}, "S1")
	mint("bob", "bob", "it-ops", []string{"approver"}, []string{"alerting.read", "alerting.ticket.ack", "alerting.ticket.close"}, "S1")
	mint("dave", "dave", "it-ops", []string{"approver"}, []string{"alerting.read", "alerting.ticket.ack", "alerting.ticket.close"}, "S1")
	mint("owner", "owner", "it-ops", []string{"domain_owner", "oncall"}, []string{"*", "alerting.read", "alerting.ticket.ack", "alerting.ticket.close"}, "S3")
	mint("ops", "ops", "it-ops", []string{"platform_ops", "oncall"}, []string{"*", "alerting.read", "alerting.ticket.ack", "alerting.ticket.close"}, "S3")
	mint("carol", "carol", "other-dept", []string{"viewer"}, []string{"alerting.read"}, "S0")

	tpID := "tp-ui"
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpKeyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(tpKeyPath); err != nil {
		t.Fatal(err)
	}
	skillsDir := ms07SkillsDir(t)
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator(tpID)(cfg)
	cfg.Temporal = config.TemporalConfig{Address: temporalAddr, Namespace: "default", TaskQueue: "agent-os-core"}
	cfg.ColdStart = config.ColdStartConfig{ExpectedTouchpoints: []string{tpID}, MaxWaitMs: 15000}
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	cfg.NorthboundListen = "127.0.0.1:0"
	cfg.ConsoleDir = ms07ConsoleDir(t)
	cfg.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-local-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: idpKeyPath, LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local"},
	}
	cfg.Approvers = config.ApproversConfig{Allowed: []string{"bob", "dave"}, Roles: []string{"approver"}, CredentialTTLMs: 300000, ApprovalTTLMs: 300000}
	cfg.Reconcile = config.ReconcileConfig{Enabled: true}
	a, err := app.New(cfg, app.Options{TemporalDisabled: false, ControlDisabled: true})
	if err != nil {
		t.Fatalf("start core with temporal+northbound+console: %v", err)
	}
	t.Cleanup(a.Stop)
	demoURL, mcpURL, demoSys := startDemoEnv(t)
	_ = startRealTouchpoint(t, tpID, a.GRPCAddr(), demoURL, mcpURL, tpKeyPath, func(tc *touchpoint.Config) {
		tc.Skills = touchpoint.SkillConfig{
			SourceDir: skillsDir, StoreDir: filepath.Join(dir, "tp-skills"),
			Current: map[string]string{"alert-triage": "1.0.0", "ticket-close": "1.0.0"},
		}
		tc.ToolContracts["alerting.close_ticket"] = touchpoint.ToolContractConfig{
			Permissions: []string{"alerting.ticket.close"}, Sensitivity: "S1", Rollback: "none", SideEffect: "IRREVERSIBLE_WRITE",
		}
	})
	waitTouchpointActive(t, a, tpID)
	waitUntil(t, 15*time.Second, "gateway cold start ended", func() bool {
		return !a.Gateway.Status().ColdStart
	})
	return &ms07Env{
		App: a, Base: "http://" + a.NorthboundAddr(), Demo: demoSys, DemoURL: demoURL, MCPURL: mcpURL,
		TPID: tpID, Tokens: tokens, IDPKeys: idpKeys, SkillsDir: skillsDir,
	}
}
