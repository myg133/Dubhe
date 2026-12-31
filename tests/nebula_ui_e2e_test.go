package tests

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/config"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/shared/sign"
	"agentos/touchpoint"
)

func uiProfileDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "var", "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if mkerr := os.MkdirAll(root, 0o755); mkerr != nil {
		t.Fatal(mkerr)
	}
	dir, err := os.MkdirTemp(root, "ui-profile-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for i := 0; i < 8; i++ {
			if rerr := os.RemoveAll(dir); rerr == nil {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
		_ = os.RemoveAll(dir)
	})
	return dir
}

func nebulaSkillsDir(t *testing.T) string {
	t.Helper()
	dir := ms07SkillsDir(t)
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
  "system": "ticketing",
  "permissions": ["alerting.ticket.close"],
  "sensitivity": "S1",
  "bound_mcp_server": "alerting-demo",
  "bound_tools": ["alerting.close_ticket"],
  "procedure_file": "procedure.json"
}`)
	return dir
}

func nebulaTpMutate(skillsDir string) func(*touchpoint.Config) {
	return func(cfg *touchpoint.Config) {
		cfg.Skills.SourceDir = skillsDir
		cfg.Skills.Current = map[string]string{"alert-triage": "1.0.0", "ticket-close": "1.0.0"}
	}
}

func nebulaStartEnv(t *testing.T) *r20Env {
	t.Helper()
	temporalAddr := startTestTemporal(t)
	dirA := t.TempDir()
	dirB := t.TempDir()
	northA := freeAddr(t)
	northB := freeAddr(t)
	grpcA := freeAddr(t)
	grpcB := freeAddr(t)
	kpA, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := kpA.Save(filepath.Join(dirA, "bridge.key")); err != nil {
		t.Fatal(err)
	}
	kpB, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := kpB.Save(filepath.Join(dirB, "bridge.key")); err != nil {
		t.Fatal(err)
	}
	idpA, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := idpA.Save(filepath.Join(dirA, "idp.key")); err != nil {
		t.Fatal(err)
	}
	idpB, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := idpB.Save(filepath.Join(dirB, "idp.key")); err != nil {
		t.Fatal(err)
	}
	tpKeysA, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpKeyPathA := filepath.Join(dirA, "tp.key")
	if err := tpKeysA.Save(tpKeyPathA); err != nil {
		t.Fatal(err)
	}
	tpKeysB, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpKeyPathB := filepath.Join(dirB, "tp.key")
	if err := tpKeysB.Save(tpKeyPathB); err != nil {
		t.Fatal(err)
	}
	cfgA := r19BridgeBase(t, "hub-a", "nebula-hub-a", temporalAddr, grpcA, northA, dirA)
	cfgA.NorthboundBaseURL = "http://" + northA
	cfgA.ConsoleDir = filepath.Join("..", "web", "console")
	cfgA.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-a", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeysA.Public),
	}}
	cfgA.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-local-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: filepath.Join(dirA, "idp.key"), LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local"},
	}
	cfgA.Security.Control.Tokens = []config.ControlTokenSecurity{{Env: "AGENTOS_TEST_APPROVER_A_TOKEN", Subject: "approver-a", Roles: []string{"approver"}}}
	bridgeA := r20BridgeCfg("hub-a", filepath.Join(dirA, "bridge.key"), true)
	bridgeA.Federation = config.BridgeFederationConfig{Enabled: true, CardTTLMs: 12000}
	bridgeA.Peers = []config.BridgePeerConfig{{
		PeerID: "hub-b", CoreID: "hub-b", Endpoint: "http://" + northB,
		PublicKey: base64.StdEncoding.EncodeToString(kpB.Public), AllowedDepts: []string{"it-ops"}, MaxSensitivity: "S1",
	}}
	cfgA.Bridge = bridgeA
	cfgB := r19BridgeBase(t, "hub-b", "nebula-hub-b", temporalAddr, grpcB, northB, dirB)
	cfgB.NorthboundBaseURL = "http://" + northB
	cfgB.ConsoleDir = filepath.Join("..", "web", "console")
	cfgB.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-b", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeysB.Public),
	}}
	cfgB.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "hub-b.agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-hub-b-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: filepath.Join(dirB, "idp.key"), LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local"},
	}
	cfgB.Security.Control.Tokens = []config.ControlTokenSecurity{{Env: "AGENTOS_TEST_APPROVER_B_TOKEN", Subject: "approver-b", Roles: []string{"approver"}}}
	bridgeB := r20BridgeCfg("hub-b", filepath.Join(dirB, "bridge.key"), true)
	bridgeB.Federation = config.BridgeFederationConfig{Enabled: true, CardTTLMs: 12000}
	bridgeB.Peers = []config.BridgePeerConfig{{
		PeerID: "hub-a", CoreID: "hub-a", Endpoint: "http://" + northA,
		PublicKey: base64.StdEncoding.EncodeToString(kpA.Public), AllowedDepts: []string{"it-ops"}, MaxSensitivity: "S1",
	}}
	cfgB.Bridge = bridgeB
	cfgA.ApplyDefaults()
	cfgB.ApplyDefaults()
	if err := cfgA.Validate(); err != nil {
		t.Fatalf("config A validate: %v", err)
	}
	if err := cfgB.Validate(); err != nil {
		t.Fatalf("config B validate: %v", err)
	}
	t.Setenv("AGENTOS_TEST_APPROVER_A_TOKEN", "approver-token-a")
	t.Setenv("AGENTOS_TEST_APPROVER_B_TOKEN", "approver-token-b")
	skillsDir := nebulaSkillsDir(t)
	bApp, err := app.New(cfgB, app.Options{TemporalDisabled: false, ControlDisabled: false})
	if err != nil {
		t.Fatalf("start hub-b: %v", err)
	}
	t.Cleanup(bApp.Stop)
	demoURL, mcpURL, demoSystem := startDemoEnv(t)
	tpB := startRealTouchpoint(t, "tp-b", bApp.GRPCAddr(), demoURL, mcpURL, tpKeyPathB, nebulaTpMutate(skillsDir))
	waitTouchpointActive(t, bApp, "tp-b")
	aApp, err := app.New(cfgA, app.Options{TemporalDisabled: false, ControlDisabled: false})
	if err != nil {
		t.Fatalf("start hub-a: %v", err)
	}
	t.Cleanup(aApp.Stop)
	startRealTouchpoint(t, "tp-a", aApp.GRPCAddr(), demoURL, mcpURL, tpKeyPathA, nebulaTpMutate(skillsDir))
	waitTouchpointActive(t, aApp, "tp-a")
	waitUntil(t, 15*time.Second, "nebula bridge peers connected", func() bool {
		return r19ConnectedPeers(aApp) == 1 && r19ConnectedPeers(bApp) == 1
	})
	return &r20Env{
		temporalAddr: temporalAddr, a: aApp, b: bApp, cfgA: cfgA, cfgB: cfgB,
		demo: demoSystem, tp: tpB, dirA: dirA, dirB: dirB, northA: northA, northB: northB,
		baseA: "http://" + northA, baseB: "http://" + northB, kpA: kpA, kpB: kpB, idpA: idpA, idpB: idpB,
	}
}

func nebulaWaitCardSynced(t *testing.T, a *app.App, peerID string, minCaps int) {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	var last any
	for time.Now().Before(deadline) {
		st := r19PeerStatus(a, peerID)
		last = st
		if st != nil {
			if cc, _ := st["capability_card"].(map[string]any); cc != nil && cc["verified"] == true {
				if n, ok := cc["capabilities_count"].(int); ok && n >= minCaps {
					return
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("capability card synced with capabilities timeout; last=%+v", last)
}

func TestNebulaConsoleUIInteractionsEndToEnd(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available for headless browser UI test")
	}
	browser := ms07FindBrowser()
	if browser == "" {
		t.Skip("no chromium/edge browser available for headless UI test")
	}
	driver, err := filepath.Abs("nebula_interactions_ui_driver.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if _, serr := os.Stat(driver); serr != nil {
		t.Fatalf("ui driver missing: %v", serr)
	}
	env := nebulaStartEnv(t)
	opsToken := "test-admin-token"
	oldKeyRaw, rerr := os.ReadFile(filepath.Join(env.dirB, "bridge.key"))
	if rerr != nil {
		t.Fatalf("read initial bridge key: %v", rerr)
	}
	initialFp := r24String(env.b.Bridge.Identity()["fingerprint"])
	r24SwitchGrantsMode(t, env.a.ControlAddr(), "hub-b", opsToken)
	r24SwitchGrantsMode(t, env.b.ControlAddr(), "hub-a", opsToken)
	aOut := r24CreateAndApproveGrant(t, env.a.ControlAddr(), opsToken, "approver-token-a", "hub-b", map[string]any{
		"direction": "outbound_expose", "domain": "alerting", "skill_id": "alert-triage",
		"version_constraint": "=1.0.0", "max_sensitivity": "S1",
	})
	_ = aOut
	_ = r24CreateAndApproveGrant(t, env.a.ControlAddr(), opsToken, "approver-token-a", "hub-b", map[string]any{
		"direction": "inbound_use", "domain": "alerting", "skill_id": "alert-triage",
		"version_constraint": "=1.0.0", "max_sensitivity": "S1",
	})
	_ = r24CreateAndApproveGrant(t, env.b.ControlAddr(), opsToken, "approver-token-b", "hub-a", map[string]any{
		"direction": "outbound_expose", "domain": "alerting", "skill_id": "alert-triage",
		"version_constraint": "=1.0.0", "max_sensitivity": "S1",
	})
	alert, ticket := env.demo.CreateAlert("Nebula UI 关联链演练", 2, "checkout-api")
	alice := hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, Scope: []string{"bridge.delegate"}, MaxSensitivity: "S1"}
	res := r19SubmitDelegationIntent(t, env.a, alice, "nebula-ui-deleg-1", "hub-b", "alert-triage",
		"请确认告警 "+alert.ID+" 对应的工单（控制台交互演练）",
		map[string]any{"alert_id": alert.ID, "ticket_id": ticket.ID})
	apA := r19PendingApproval(t, env.a, res.TaskID)
	r19Approve(t, env.a, "approver-a", apA, "发起核审批通过")
	taskB := r19FindTaskByRequester(t, env.b, "bridge:hub-a")
	if taskB == nil || taskB.Federation == nil {
		t.Fatalf("hub-b federation task missing")
	}
	apB := r19PendingApproval(t, env.b, taskB.TaskID)
	r19Approve(t, env.b, "approver-b", apB, "目标核审批通过")
	finalA := r19WaitTaskTerminal(t, env.a, res.TaskID, 25*time.Second)
	finalB := r19WaitTaskTerminal(t, env.b, taskB.TaskID, 25*time.Second)
	if finalA.Status != orchestration.TaskSucceeded || finalB.Status != orchestration.TaskSucceeded {
		t.Fatalf("delegation tasks did not succeed: A=%s B=%s", finalA.Status, finalB.Status)
	}
	corr := taskB.Federation.CorrelationID
	if corr == "" {
		t.Fatalf("correlation id missing on inbound task")
	}
	opsB := env.mint("b", "ops.zhang", []string{"platform_ops", "oncall"}, []string{"*"}, "S3")
	approverB := env.mint("b", "approver-b", []string{"approver"}, []string{"*"}, "S1")
	shotsDir, err := filepath.Abs(filepath.Join("..", "var", "nebula-interactions-evidence", "ui-e2e"))
	if err != nil {
		t.Fatal(err)
	}
	if merr := os.MkdirAll(shotsDir, 0o755); merr != nil {
		t.Fatal(merr)
	}
	evidencePath := filepath.Join(shotsDir, "assertions.json")
	requiredShots := []string{
		"01-manifest-summary.png", "02-batch-apply-modal.png", "03-batch-pending-aggregate.png",
		"04-batch-approve-modal.png", "05-batch-active-aggregate.png", "06-grant-single-revoked.png",
		"07-card-diff-removed.png", "08-card-diff-added.png", "09-card-renewal-warning.png",
		"10-card-renew-modal.png", "11-card-renewed.png", "11b-card-refresh-modal.png", "12-audit-correlation-chain.png",
		"13-correlation-jump-from-timeline.png", "14-key-rotate-request-modal.png",
		"15-key-rotate-pending-ops.png", "16-key-rotate-pending-approver.png",
		"17-key-rotate-approve-modal.png", "18-key-rotate-completed.png",
	}
	for _, s := range append(requiredShots, "assertions.json", "driver.log") {
		_ = os.Remove(filepath.Join(shotsDir, s))
	}
	if card, cerr := env.b.Bridge.FetchCapabilityCard("hub-a"); cerr != nil || card == nil {
		t.Fatalf("initial peer card fetch failed: card=%+v err=%v", card, cerr)
	}
	nebulaWaitCardSynced(t, env.b, "hub-a", 1)
	cdpAddr := freeAddr(t)
	port := cdpAddr[strings.LastIndex(cdpAddr, ":")+1:]
	userData := uiProfileDir(t)
	cmdEnv := append([]string{}, os.Environ()...)
	add := func(k, v string) { cmdEnv = append(cmdEnv, k+"="+v) }
	add("NEBULA_BROWSER", browser)
	add("NEBULA_CDP_PORT", port)
	add("NEBULA_USER_DATA_DIR", userData)
	add("NEBULA_BASE_B", env.baseB)
	add("NEBULA_TOKEN_OPS", opsB)
	add("NEBULA_TOKEN_APPROVER", approverB)
	add("NEBULA_SHOTS_DIR", shotsDir)
	add("NEBULA_EVIDENCE_PATH", evidencePath)
	add("NEBULA_CTRL_A", "http://"+env.a.ControlAddr())
	add("NEBULA_CTRL_TOKEN", opsToken)
	add("NEBULA_CORR", corr)
	add("NEBULA_TASK_B", taskB.TaskID)
	add("NEBULA_INITIAL_FP", initialFp)
	ctx, cancel := context.WithTimeout(context.Background(), 220*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, nodePath, driver)
	cmd.Env = cmdEnv
	cmd.Dir = filepath.Dir(driver)
	outPath := filepath.Join(shotsDir, "driver.log")
	outFile, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = outFile
	cmd.Stderr = outFile
	runErr := cmd.Run()
	_ = outFile.Close()
	rawOut, _ := os.ReadFile(outPath)
	text := string(rawOut)
	t.Logf("nebula ui driver output:\n%s", text)
	if runErr != nil {
		if ctx.Err() == context.DeadlineExceeded {
			t.Fatalf("nebula console UI e2e timed out: %v\n%s", runErr, text)
		}
		t.Fatalf("nebula console UI e2e failed: %v\n%s", runErr, text)
	}
	rawEv, rerr := os.ReadFile(evidencePath)
	if rerr != nil {
		t.Fatalf("ui evidence missing: %v", rerr)
	}
	var ev struct {
		Pass   bool `json:"pass"`
		Checks []struct {
			Name   string `json:"name"`
			Detail string `json:"detail"`
		} `json:"checks"`
	}
	if jerr := json.Unmarshal(rawEv, &ev); jerr != nil || !ev.Pass {
		t.Fatalf("ui evidence not passing: %v %s", jerr, string(rawEv))
	}
	if len(ev.Checks) < 12 {
		t.Fatalf("ui evidence checks too few: %d", len(ev.Checks))
	}
	seen := map[string]string{}
	for _, s := range requiredShots {
		raw, serr := os.ReadFile(filepath.Join(shotsDir, s))
		if serr != nil || len(raw) == 0 {
			t.Fatalf("ui evidence screenshot missing or empty: %s (%v)", s, serr)
		}
		sum := sha256.Sum256(raw)
		key := string(sum[:])
		if prev, dup := seen[key]; dup {
			t.Fatalf("ui screenshots must be distinct: %s equals %s", s, prev)
		}
		seen[key] = s
	}
	grants := r23GrantList(t, env.b.ControlAddr(), opsToken, "hub-a")
	var uiOut, uiTicket map[string]any
	for _, g := range grants {
		if g["direction"] != "inbound_use" || g["requested_by"] != "ops.zhang" {
			continue
		}
		if g["skill_id"] == "alert-triage" {
			uiOut = g
		}
		if g["skill_id"] == "ticket-close" {
			uiTicket = g
		}
	}
	if uiOut == nil || uiOut["state"] != "active" {
		t.Fatalf("UI batch-created alert-triage grant should remain active: %v", uiOut)
	}
	if uiTicket == nil || uiTicket["state"] != "revoked" {
		t.Fatalf("UI batch-created ticket-close grant should be individually revoked: %v", uiTicket)
	}
	for _, dec := range []string{
		"bridge_capability_manifest_pulled",
		"bridge_capability_grant_requested", "bridge_capability_grant_approved",
		"bridge_capability_grant_revoked", "bridge_capability_card_renewed",
		"bridge_capability_card_refreshed",
		"bridge_identity_key_rotation_requested", "bridge_identity_key_rotation_approved",
		"bridge_identity_key_rotated",
	} {
		if !r19HasAudit(env.b, dec, "") {
			t.Fatalf("hub-b UI e2e audit missing %s", dec)
		}
	}
	if detail := r20AuditDetail(env.b, "bridge_capability_manifest_pulled", "skill_id=alert-triage"); detail == "" {
		t.Fatalf("manifest pull audit detail missing")
	}
	if detail := r20AuditDetail(env.b, "bridge_capability_card_refreshed", "peer_id=hub-a"); !strings.Contains(detail, "result=") || strings.Contains(detail, "private") || strings.Contains(detail, "token") {
		t.Fatalf("card refresh audit detail missing result or leaked secret: %q", detail)
	}
	code, ov := r20Control(t, http.MethodGet, env.b.ControlAddr(), "/api/admin/bridge/peers", opsToken, nil)
	if code != http.StatusOK {
		t.Fatalf("hub-b overview failed after UI e2e: %d %v", code, ov)
	}
	if kr, _ := ov["key_rotation"].(map[string]any); kr == nil || kr["pending"] != nil || len(r23AnyToMaps(kr["history"])) < 1 {
		t.Fatalf("key rotation overview after UI e2e unexpected: %v", ov["key_rotation"])
	}
	newFp := r24String(env.b.Bridge.Identity()["fingerprint"])
	if newFp == initialFp {
		t.Fatalf("hub-b identity fingerprint did not change after UI rotation: %s", newFp)
	}
	newKeyRaw, kerr := os.ReadFile(filepath.Join(env.dirB, "bridge.key"))
	if kerr != nil || string(newKeyRaw) == string(oldKeyRaw) {
		t.Fatalf("hub-b bridge key file not rotated after UI e2e: err=%v", kerr)
	}
	if _, perr := os.ReadFile(filepath.Join(env.dirB, "bridge.key.prev")); perr != nil {
		t.Fatalf("hub-b bridge key backup missing after UI rotation: %v", perr)
	}
	aGrants := r23GrantList(t, env.a.ControlAddr(), opsToken, "hub-b")
	foundActive := false
	for _, g := range aGrants {
		if g["direction"] == "outbound_expose" && g["skill_id"] == "alert-triage" && g["state"] == "active" {
			foundActive = true
		}
	}
	if !foundActive {
		t.Fatalf("hub-a alert-triage outbound grant should be resumed active after UI diff drill: %v", aGrants)
	}
	opsB2 := env.mint("b", "user/it-ops", []string{"platform_ops", "oncall"}, []string{"*"}, "S3")
	code, auditResp := r20Hub(t, http.MethodGet, env.baseB, "/hub/v1/audit?limit=200&correlation_id="+corr, opsB2, nil)
	if code != http.StatusOK || auditResp["correlation_id"] != corr {
		t.Fatalf("hub-b correlation audit query failed after UI e2e: %d %v", code, auditResp)
	}
	if r24FindAudit(r23AnyToMaps(auditResp["records"]), "bridge_delegation_accepted") == nil {
		t.Fatalf("hub-b correlation audit records missing bridge_delegation_accepted")
	}
	if len(r23AnyToMaps(auditResp["tasks"])) != 1 {
		t.Fatalf("hub-b correlation audit tasks unexpected: %v", auditResp["tasks"])
	}
	if v, aerr := env.a.Audit.Verify(); aerr != nil || !v.Valid {
		t.Fatalf("hub-a audit invalid after UI e2e: %+v err=%v", v, aerr)
	}
	if v, berr := env.b.Audit.Verify(); berr != nil || !v.Valid {
		t.Fatalf("hub-b audit invalid after UI e2e: %+v err=%v", v, berr)
	}
}
