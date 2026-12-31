package tests

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/bridge"
	"agentos/core/config"
	"agentos/core/hub"
	"agentos/core/store"
	"agentos/shared/sign"
)

func r23StartEnv(t *testing.T) *r20Env {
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
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpKeyPath := filepath.Join(dirB, "tp.key")
	if err := tpKeys.Save(tpKeyPath); err != nil {
		t.Fatal(err)
	}
	cfgA := r19BridgeBase(t, "hub-a", "r23-hub-a", temporalAddr, grpcA, northA, dirA)
	cfgA.NorthboundBaseURL = "http://" + northA
	cfgA.ConsoleDir = filepath.Join("..", "web", "console")
	cfgA.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-local-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: filepath.Join(dirA, "idp.key"), LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local"},
	}
	cfgA.Security.Control.Tokens = []config.ControlTokenSecurity{{Env: "AGENTOS_TEST_APPROVER_A_TOKEN", Subject: "approver-a", Roles: []string{"approver"}}}
	bridgeA := r20BridgeCfg("hub-a", filepath.Join(dirA, "bridge.key"), false)
	bridgeA.Federation = config.BridgeFederationConfig{Enabled: true}
	bridgeA.Peers = []config.BridgePeerConfig{{
		PeerID: "hub-b", CoreID: "hub-b", Endpoint: "http://" + northB,
		PublicKey: base64.StdEncoding.EncodeToString(kpB.Public), AllowedDepts: []string{"it-ops"}, MaxSensitivity: "S1",
	}}
	cfgA.Bridge = bridgeA
	cfgB := r19BridgeBase(t, "hub-b", "r23-hub-b", temporalAddr, grpcB, northB, dirB)
	cfgB.NorthboundBaseURL = "http://" + northB
	cfgB.ConsoleDir = filepath.Join("..", "web", "console")
	cfgB.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-b", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	cfgB.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "hub-b.agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-hub-b-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: filepath.Join(dirB, "idp.key"), LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local"},
	}
	cfgB.Security.Control.Tokens = []config.ControlTokenSecurity{
		{Env: "AGENTOS_TEST_APPROVER_B_TOKEN", Subject: "approver-b", Roles: []string{"approver"}},
		{Env: "AGENTOS_TEST_AUDITOR_B_TOKEN", Subject: "auditor-li", Roles: []string{"auditor"}},
	}
	bridgeB := r20BridgeCfg("hub-b", filepath.Join(dirB, "bridge.key"), true)
	bridgeB.Federation = config.BridgeFederationConfig{Enabled: true}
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
	t.Setenv("AGENTOS_TEST_AUDITOR_B_TOKEN", "auditor-token-b")
	bApp, err := app.New(cfgB, app.Options{TemporalDisabled: false, ControlDisabled: false})
	if err != nil {
		t.Fatalf("start hub-b: %v", err)
	}
	t.Cleanup(bApp.Stop)
	demoURL, mcpURL, demoSystem := startDemoEnv(t)
	tp := startRealTouchpoint(t, "tp-b", bApp.GRPCAddr(), demoURL, mcpURL, tpKeyPath, nil)
	waitTouchpointActive(t, bApp, "tp-b")
	aApp, err := app.New(cfgA, app.Options{TemporalDisabled: false, ControlDisabled: false})
	if err != nil {
		t.Fatalf("start hub-a: %v", err)
	}
	t.Cleanup(aApp.Stop)
	waitUntil(t, 12*time.Second, "r23 bridge peers connected", func() bool {
		return r19ConnectedPeers(aApp) == 1 && r19ConnectedPeers(bApp) == 1
	})
	return &r20Env{
		temporalAddr: temporalAddr, a: aApp, b: bApp, cfgA: cfgA, cfgB: cfgB,
		demo: demoSystem, tp: tp, dirA: dirA, dirB: dirB, northA: northA, northB: northB,
		baseA: "http://" + northA, baseB: "http://" + northB, kpA: kpA, kpB: kpB, idpA: idpA, idpB: idpB,
	}
}

func r23GrantList(t *testing.T, addr, token, peerID string) []map[string]any {
	t.Helper()
	code, resp := r20Control(t, http.MethodGet, addr, "/api/admin/bridge/peers/"+peerID+"/capability-grants", token, nil)
	if code != http.StatusOK {
		t.Fatalf("list grants status=%d resp=%v", code, resp)
	}
	return r23AnyToMaps(resp["grants"])
}

func r23AnyToMaps(v any) []map[string]any {
	raw, _ := v.([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, it := range raw {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func r23FindGrant(grants []map[string]any, id string) map[string]any {
	for _, g := range grants {
		if g["grant_id"] == id {
			return g
		}
	}
	return nil
}

func r23FindGrantBySkill(grants []map[string]any, skill string) map[string]any {
	for _, g := range grants {
		if g["skill_id"] == skill {
			return g
		}
	}
	return nil
}

func r23GrantBucketCount(t *testing.T, a *app.App) int {
	t.Helper()
	count := 0
	if err := a.Store.View(func(tx *store.Tx) error {
		bk := tx.Bucket([]byte(store.BBridgeGrants))
		if bk == nil {
			return nil
		}
		return bk.ForEach(func(k, v []byte) error {
			count++
			return nil
		})
	}); err != nil {
		t.Fatalf("read grants bucket: %v", err)
	}
	return count
}

func r23HasDelegInRecord(a *app.App, peerID, skill string) bool {
	found := false
	_ = a.Store.View(func(tx *store.Tx) error {
		bk := tx.Bucket([]byte(store.BKv))
		if bk == nil {
			return nil
		}
		prefix := "bridge:deleg_in:" + peerID + ":"
		return bk.ForEach(func(k, v []byte) error {
			if !strings.HasPrefix(string(k), prefix) {
				return nil
			}
			var rec struct {
				Skill string `json:"skill"`
			}
			if json.Unmarshal(v, &rec) == nil && rec.Skill == skill {
				found = true
			}
			return nil
		})
	})
	return found
}

func TestR23CapabilityGrantLifecycleApprovalAndAudit(t *testing.T) {
	env := r23StartEnv(t)
	opsToken := "test-admin-token"
	approverToken := "approver-token-b"
	peerPath := "/api/admin/bridge/peers/hub-a/capability-grants"

	if st := r19PeerStatus(env.b, "hub-a"); st == nil || st["federation_mode"] != "legacy" || st["federation_enabled"] != true {
		t.Fatalf("default peer federation mode unexpected: %v", st)
	}
	outItem := map[string]any{
		"direction": "outbound_expose", "domain": "custom", "skill_id": "custom.report",
		"version_constraint": ">=1.0.0 <2.0.0", "max_sensitivity": "S1",
	}
	inItem := map[string]any{
		"direction": "inbound_use", "domain": "remote", "skill_id": "remote.analyze",
		"version_constraint": "=2.1.0", "max_sensitivity": "S1",
		"budget": map[string]any{"owner": "target_core", "max_steps": 3},
	}
	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath, opsToken, map[string]any{"items": []any{outItem}}); code != http.StatusBadRequest || resp["error"] != "confirmation_required" {
		t.Fatalf("create without confirm should be 400 confirmation_required: %d %v", code, resp)
	}
	badCases := []map[string]any{
		{"direction": "outbound_expose", "domain": "custom", "skill_id": "*", "version_constraint": "=1.0.0", "max_sensitivity": "S1"},
		{"direction": "outbound_expose", "domain": "*", "skill_id": "custom.report", "version_constraint": "=1.0.0", "max_sensitivity": "S1"},
		{"direction": "outbound_expose", "domain": "custom", "skill_id": "custom.report", "version_constraint": "*", "max_sensitivity": "S1"},
		{"direction": "outbound_expose", "domain": "custom", "skill_id": "custom.report", "version_constraint": "=1.0.0", "max_sensitivity": "S2"},
	}
	for i, item := range badCases {
		code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath, opsToken, map[string]any{"confirm": true, "items": []any{item}})
		if code != http.StatusBadRequest || resp["error"] != "bad_request" {
			t.Fatalf("invalid item %d should be 400 bad_request: %d %v", i, code, resp)
		}
	}
	code, created := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath, opsToken, map[string]any{"confirm": true, "items": []any{outItem, inItem}})
	if code != http.StatusCreated {
		t.Fatalf("valid batch create failed: %d %v", code, created)
	}
	grants := r23AnyToMaps(created["grants"])
	if len(grants) != 2 {
		t.Fatalf("batch create should return 2 grants: %v", created)
	}
	gOut := r23FindGrantBySkill(grants, "custom.report")
	gIn := r23FindGrantBySkill(grants, "remote.analyze")
	if gOut == nil || gIn == nil {
		t.Fatalf("created grants missing: %v", grants)
	}
	gOutID := gOut["grant_id"].(string)
	gInID := gIn["grant_id"].(string)
	if gOut["state"] != "pending_approval" || gOut["local_dept"] != "it-ops" || gOut["requested_by"] != "admin" {
		t.Fatalf("outbound grant request fields unexpected: %v", gOut)
	}
	if depts, _ := gOut["allowed_requester_depts"].([]any); len(depts) != 1 || depts[0] != "it-ops" {
		t.Fatalf("outbound requester depts unexpected: %v", gOut["allowed_requester_depts"])
	}
	if gIn["state"] != "pending_approval" || gIn["max_hops"] != float64(1) {
		t.Fatalf("inbound grant request fields unexpected: %v", gIn)
	}
	if budget, _ := gIn["budget"].(map[string]any); budget == nil || budget["owner"] != "target_core" || budget["max_steps"] != float64(3) {
		t.Fatalf("inbound budget unexpected: %v", gIn["budget"])
	}
	if code, _ := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath, opsToken, map[string]any{"confirm": true, "items": []any{outItem}}); code != http.StatusConflict {
		t.Fatalf("duplicate key should be 409, got %d", code)
	}

	selfTok := env.mint("b", "self-approver", []string{"platform_ops", "oncall", "approver"}, []string{"*"}, "S1")
	selfItem := map[string]any{"direction": "outbound_expose", "domain": "custom", "skill_id": "self.check", "version_constraint": "=1.0.0", "max_sensitivity": "S1"}
	code, selfResp := r20Hub(t, http.MethodPost, env.baseB, "/hub/v1/bridge-admin/peers/hub-a/capability-grants", selfTok, map[string]any{"confirm": true, "items": []any{selfItem}})
	if code != http.StatusCreated {
		t.Fatalf("northbound create failed: %d %v", code, selfResp)
	}
	selfGrants := r23AnyToMaps(selfResp["grants"])
	if len(selfGrants) != 1 || selfGrants[0]["requested_by"] != "self-approver" {
		t.Fatalf("northbound created grant unexpected: %v", selfResp)
	}
	selfID := selfGrants[0]["grant_id"].(string)
	if code, _ := r20Hub(t, http.MethodPost, env.baseB, "/hub/v1/bridge-admin/peers/hub-a/capability-grants/"+selfID+"/approve", selfTok, map[string]any{"confirm": true}); code != http.StatusForbidden {
		t.Fatalf("self approval should be 403, got %d", code)
	}

	approvePath := peerPath + "/" + gOutID + "/approve"
	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), approvePath, approverToken, map[string]any{}); code != http.StatusBadRequest || resp["error"] != "confirmation_required" {
		t.Fatalf("approve without confirm should be 400: %d %v", code, resp)
	}
	code, apprResp := r20Control(t, http.MethodPost, env.b.ControlAddr(), approvePath, approverToken, map[string]any{"confirm": true})
	if code != http.StatusOK {
		t.Fatalf("approve grant failed: %d %v", code, apprResp)
	}
	apprGrant, _ := apprResp["grant"].(map[string]any)
	if apprGrant["state"] != "active" || apprGrant["effective_at_ms"] == float64(0) || apprGrant["revision"] != float64(1) {
		t.Fatalf("approved grant unexpected: %v", apprGrant)
	}
	approvals, _ := apprGrant["approvals"].([]any)
	if len(approvals) != 1 {
		t.Fatalf("approval entries unexpected: %v", apprGrant["approvals"])
	}
	if first, _ := approvals[0].(map[string]any); first["subject"] != "approver-b" || first["decision"] != "approved" {
		t.Fatalf("approval entry unexpected: %v", approvals[0])
	}
	rejectPath := peerPath + "/" + gInID + "/reject"
	if code, _ := r20Control(t, http.MethodPost, env.b.ControlAddr(), rejectPath, approverToken, map[string]any{"confirm": true}); code != http.StatusBadRequest {
		t.Fatalf("reject without reason should be 400, got %d", code)
	}
	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), rejectPath, approverToken, map[string]any{"confirm": true, "reason": "not needed"}); code != http.StatusOK {
		t.Fatalf("reject grant failed: %d %v", code, resp)
	} else if g, _ := resp["grant"].(map[string]any); g["state"] != "rejected" {
		t.Fatalf("rejected grant state unexpected: %v", resp)
	}
	if code, _ := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath+"/"+gInID+"/approve", approverToken, map[string]any{"confirm": true}); code != http.StatusConflict {
		t.Fatalf("approve rejected grant should be 409, got %d", code)
	}

	reqDetail := r20AuditDetail(env.b, "bridge_capability_grant_requested", "grant_id="+gOutID)
	if reqDetail == "" || !strings.Contains(reqDetail, "peer_id=hub-a") || !strings.Contains(reqDetail, "direction=outbound_expose") || !strings.Contains(reqDetail, "state=pending_approval") || !strings.Contains(reqDetail, "requested_by=") {
		t.Fatalf("requested audit detail unexpected: %q", reqDetail)
	}
	apprDetail := r20AuditDetail(env.b, "bridge_capability_grant_approved", "grant_id="+gOutID)
	if apprDetail == "" || !strings.Contains(apprDetail, "approver=approver-b") || !strings.Contains(apprDetail, "state=active") {
		t.Fatalf("approved audit detail unexpected: %q", apprDetail)
	}
	rejDetail := r20AuditDetail(env.b, "bridge_capability_grant_rejected", "grant_id="+gInID)
	if rejDetail == "" || !strings.Contains(rejDetail, "state=rejected") || !strings.Contains(rejDetail, "reason=not_needed") {
		t.Fatalf("rejected audit detail unexpected: %q", rejDetail)
	}

	patchPath := peerPath + "/" + gOutID
	code, patchResp := r20Control(t, http.MethodPatch, env.b.ControlAddr(), patchPath, opsToken, map[string]any{"confirm": true, "version_constraint": ">=1.0.0 <1.5.0", "max_sensitivity": "S0"})
	if code != http.StatusOK {
		t.Fatalf("patch grant failed: %d %v", code, patchResp)
	}
	patched, _ := patchResp["grant"].(map[string]any)
	if patched["state"] != "pending_approval" || patched["revision"] != float64(2) || patched["max_sensitivity"] != "S0" || len(r23AnyToMaps(patched["approvals"])) != 1 {
		t.Fatalf("patched grant unexpected: %v", patched)
	}
	if detail := r20AuditDetail(env.b, "bridge_capability_grant_updated", "grant_id="+gOutID); detail == "" || !strings.Contains(detail, "version_constraint") || !strings.Contains(detail, "max_sensitivity") {
		t.Fatalf("updated audit detail unexpected: %q", detail)
	}
	code, apprResp2 := r20Control(t, http.MethodPost, env.b.ControlAddr(), approvePath, approverToken, map[string]any{"confirm": true})
	if code != http.StatusOK {
		t.Fatalf("re-approve patched grant failed: %d %v", code, apprResp2)
	}
	if g, _ := apprResp2["grant"].(map[string]any); g["state"] != "active" || g["revision"] != float64(2) || len(r23AnyToMaps(g["approvals"])) != 2 {
		t.Fatalf("re-approved grant unexpected: %v", apprResp2)
	}

	if code, _ := r20Control(t, http.MethodPost, env.b.ControlAddr(), patchPath+"/suspend", opsToken, map[string]any{"confirm": true}); code != http.StatusBadRequest {
		t.Fatalf("suspend without reason should be 400, got %d", code)
	}
	code, suspResp := r20Control(t, http.MethodPost, env.b.ControlAddr(), patchPath+"/suspend", opsToken, map[string]any{"confirm": true, "reason": "drill"})
	if code != http.StatusOK {
		t.Fatalf("suspend grant failed: %d %v", code, suspResp)
	}
	if g, _ := suspResp["grant"].(map[string]any); g["state"] != "suspended" {
		t.Fatalf("suspended grant unexpected: %v", suspResp)
	}
	if detail := r20AuditDetail(env.b, "bridge_capability_grant_suspended", "grant_id="+gOutID); detail == "" || !strings.Contains(detail, "reason=drill") {
		t.Fatalf("suspended audit detail unexpected: %q", detail)
	}
	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), patchPath+"/resume", opsToken, map[string]any{"confirm": true}); code != http.StatusOK {
		t.Fatalf("resume grant failed: %d %v", code, resp)
	} else if g, _ := resp["grant"].(map[string]any); g["state"] != "active" {
		t.Fatalf("resumed grant unexpected: %v", resp)
	}
	if code, _ := r20Control(t, http.MethodPost, env.b.ControlAddr(), patchPath+"/revoke", opsToken, map[string]any{"confirm": true}); code != http.StatusBadRequest {
		t.Fatalf("revoke without reason should be 400, got %d", code)
	}
	code, revokeResp := r20Control(t, http.MethodPost, env.b.ControlAddr(), patchPath+"/revoke", opsToken, map[string]any{"confirm": true, "reason": "cleanup"})
	if code != http.StatusOK {
		t.Fatalf("revoke grant failed: %d %v", code, revokeResp)
	}
	revoked, _ := revokeResp["grant"].(map[string]any)
	if revoked["state"] != "revoked" || revoked["revoked_at_ms"] == float64(0) || revoked["revoke_reason"] != "cleanup" {
		t.Fatalf("revoked grant unexpected: %v", revoked)
	}
	if code, _ := r20Control(t, http.MethodPatch, env.b.ControlAddr(), patchPath, opsToken, map[string]any{"confirm": true, "max_sensitivity": "S1"}); code != http.StatusConflict {
		t.Fatalf("patch revoked grant should be 409, got %d", code)
	}
	code, recreated := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath, opsToken, map[string]any{"confirm": true, "items": []any{outItem}})
	if code != http.StatusCreated {
		t.Fatalf("recreate after revoke failed: %d %v", code, recreated)
	}
	reGrants := r23AnyToMaps(recreated["grants"])
	if len(reGrants) != 1 || reGrants[0]["grant_id"] == gOutID {
		t.Fatalf("recreated grant should have new id: %v", reGrants)
	}

	viewer := r20ViewerToken(env, "b")
	if code, _ := r20Hub(t, http.MethodGet, env.baseB, "/hub/v1/bridge-admin/peers/hub-a/capability-grants", viewer, nil); code != http.StatusForbidden {
		t.Fatalf("viewer list grants should be 403, got %d", code)
	}
	opsHub := r20OpsToken(env, "b")
	apprHub := r20ApproverToken(env, "b")
	if code, resp := r20Hub(t, http.MethodGet, env.baseB, "/hub/v1/bridge-admin/peers/hub-a/capability-grants", opsHub, nil); code != http.StatusOK {
		t.Fatalf("northbound list grants failed: %d %v", code, resp)
	} else if r23FindGrant(r23AnyToMaps(resp["grants"]), gOutID) == nil {
		t.Fatalf("northbound list missing revoked grant %s", gOutID)
	}
	if code, resp := r20Hub(t, http.MethodGet, env.baseB, "/hub/v1/bridge-admin/capability-grants?peer_id=hub-a&state=revoked", opsHub, nil); code != http.StatusOK {
		t.Fatalf("northbound global grant list failed: %d %v", code, resp)
	} else if len(r23AnyToMaps(resp["grants"])) == 0 {
		t.Fatalf("northbound global revoked list empty")
	}
	northItem := map[string]any{"direction": "inbound_use", "domain": "north", "skill_id": "north.skill", "version_constraint": "=1.0.0", "max_sensitivity": "S1"}
	code, northCreate := r20Hub(t, http.MethodPost, env.baseB, "/hub/v1/bridge-admin/peers/hub-a/capability-grants", opsHub, map[string]any{"confirm": true, "items": []any{northItem}})
	if code != http.StatusCreated {
		t.Fatalf("northbound create grant failed: %d %v", code, northCreate)
	}
	northGrants := r23AnyToMaps(northCreate["grants"])
	northID := northGrants[0]["grant_id"].(string)
	if code, resp := r20Hub(t, http.MethodPost, env.baseB, "/hub/v1/bridge-admin/peers/hub-a/capability-grants/"+northID+"/approve", apprHub, map[string]any{"confirm": true}); code != http.StatusOK {
		t.Fatalf("northbound approve failed: %d %v", code, resp)
	}

	bucketCount := r23GrantBucketCount(t, env.b)
	if bucketCount < 5 {
		t.Fatalf("bbridge grants bucket rows too few: %d", bucketCount)
	}

	env.b.Stop()
	cfgB2 := *env.cfgB
	cfgB2.GRPCListen = freeAddr(t)
	cfgB2.ControlListen = "127.0.0.1:0"
	cfgB2.NorthboundListen = freeAddr(t)
	cfgB2.NorthboundBaseURL = "http://" + cfgB2.NorthboundListen
	b2, err := app.New(&cfgB2, app.Options{TemporalDisabled: false, ControlDisabled: false})
	if err != nil {
		t.Fatalf("restart hub-b: %v", err)
	}
	t.Cleanup(b2.Stop)
	reloaded := r23GrantList(t, b2.ControlAddr(), "test-admin-token", "hub-a")
	if r23FindGrant(reloaded, gOutID) == nil || r23FindGrant(reloaded, northID) == nil {
		t.Fatalf("grants not reloaded from bucket after restart: %v", reloaded)
	}
	if g := r23FindGrant(reloaded, gOutID); g["state"] != "revoked" {
		t.Fatalf("reloaded grant state unexpected: %v", g)
	}
	if v, verr := b2.Audit.Verify(); verr != nil || !v.Valid {
		t.Fatalf("hub-b audit chain invalid after grant lifecycle: %+v err=%v", v, verr)
	}
}

func TestR23GrantImportModeANDRevocationAndLegacy(t *testing.T) {
	env := r23StartEnv(t)
	opsToken := "test-admin-token"
	approverToken := "approver-token-b"
	peerPath := "/api/admin/bridge/peers/hub-a/capability-grants"

	alice := hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, Scope: []string{"bridge.delegate"}, MaxSensitivity: "S1"}
	res := r19SubmitDelegationIntent(t, env.a, alice, "r23-inflight-1", "hub-b", "alert-triage", "处理告警 ALT-1（跨核委托）", map[string]any{"alert_id": "ALT-1", "ticket_id": "TKT-1"})
	apA := r19PendingApproval(t, env.a, res.TaskID)
	r19Approve(t, env.a, "approver-a", apA, "approved")
	bTask := r19FindTaskByRequester(t, env.b, "bridge:hub-a")
	if bTask == nil || bTask.IsTerminal() {
		t.Fatalf("expected non-terminal inbound task on hub-b: %+v", bTask)
	}
	waitUntil(t, 5*time.Second, "inbound delegation record persisted", func() bool {
		return r23HasDelegInRecord(env.b, "hub-a", "alert-triage")
	})

	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath+"/import", opsToken, map[string]any{}); code != http.StatusBadRequest || resp["error"] != "confirmation_required" {
		t.Fatalf("import without confirm should be 400: %d %v", code, resp)
	}
	code, imp := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath+"/import", opsToken, map[string]any{"confirm": true})
	if code != http.StatusOK {
		t.Fatalf("import failed: %d %v", code, imp)
	}
	if imported, _ := imp["imported"].(float64); imported < 1 {
		t.Fatalf("import should create at least one grant: %v", imp)
	}
	if detail := r20AuditDetail(env.b, "bridge_capability_grants_imported", "peer_id=hub-a"); detail == "" || !strings.Contains(detail, "imported=") {
		t.Fatalf("import audit detail missing: %q", detail)
	}
	impGrants := r23AnyToMaps(imp["grants"])
	gImp := r23FindGrantBySkill(impGrants, "alert-triage")
	if gImp == nil {
		t.Fatalf("imported grant for alert-triage missing: %v", impGrants)
	}
	impID := gImp["grant_id"].(string)
	if gImp["direction"] != "outbound_expose" || gImp["state"] != "pending_approval" {
		t.Fatalf("imported grant fields unexpected: %v", gImp)
	}
	vc := gImp["version_constraint"].(string)
	if !strings.HasPrefix(vc, "=") {
		t.Fatalf("imported version_constraint unexpected: %q", vc)
	}
	domain := gImp["domain"].(string)
	version := strings.TrimPrefix(vc, "=")
	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath+"/import", opsToken, map[string]any{"confirm": true}); code != http.StatusOK {
		t.Fatalf("second import failed: %d %v", code, resp)
	} else if imported, _ := resp["imported"].(float64); imported != 0 {
		t.Fatalf("second import should not duplicate: %v", resp)
	}
	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath+"/"+impID+"/approve", approverToken, map[string]any{"confirm": true}); code != http.StatusOK {
		t.Fatalf("approve imported grant failed: %d %v", code, resp)
	}
	legacyDec := env.b.Bridge.EvaluateFederationGrants("hub-a", bridge.GrantDirectionOutbound, domain, "alert-triage", version, "it-ops", "S1")
	if !legacyDec.Allowed || legacyDec.Mode != "legacy" {
		t.Fatalf("peer in legacy mode should pass through decision: %+v", legacyDec)
	}

	code, rev := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath+"/"+impID+"/revoke", opsToken, map[string]any{"confirm": true, "reason": "drill"})
	if code != http.StatusOK {
		t.Fatalf("revoke imported grant failed: %d %v", code, rev)
	}
	if detail := r20AuditDetail(env.b, "bridge_capability_grant_revoked", "grant_id="+impID); detail == "" || !strings.Contains(detail, "canceled_tasks=1") {
		t.Fatalf("revoke audit should report one canceled task: %q", detail)
	}
	term := r19WaitTaskTerminal(t, env.b, bTask.TaskID, 10*time.Second)
	if term.Status != "canceled" {
		t.Fatalf("inbound task should be canceled on grant revoke: %+v", term)
	}
	if !r19HasAudit(env.b, "bridge_task_capability_revoked_canceled", "skill=alert-triage") {
		t.Fatal("missing task capability revoked canceled audit")
	}

	code, reImp := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath+"/import", opsToken, map[string]any{"confirm": true})
	if code != http.StatusOK {
		t.Fatalf("re-import after revoke failed: %d %v", code, reImp)
	}
	reImpGrants := r23AnyToMaps(reImp["grants"])
	gImp2 := r23FindGrantBySkill(reImpGrants, "alert-triage")
	if gImp2 == nil || gImp2["grant_id"] == impID {
		t.Fatalf("re-import should create a new grant: %v", reImpGrants)
	}
	imp2ID := gImp2["grant_id"].(string)
	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath+"/"+imp2ID+"/approve", approverToken, map[string]any{"confirm": true}); code != http.StatusOK {
		t.Fatalf("approve re-imported grant failed: %d %v", code, resp)
	}

	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), "/api/admin/bridge/peers/hub-a/federation-mode", opsToken, map[string]any{"mode": "grants"}); code != http.StatusBadRequest || resp["error"] != "confirmation_required" {
		t.Fatalf("mode switch without confirm should be 400: %d %v", code, resp)
	}
	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), "/api/admin/bridge/peers/hub-a/federation-mode", opsToken, map[string]any{"confirm": true, "mode": "grants"}); code != http.StatusOK {
		t.Fatalf("mode switch failed: %d %v", code, resp)
	}
	if st := r19PeerStatus(env.b, "hub-a"); st == nil || st["federation_mode"] != "grants" {
		t.Fatalf("peer federation_mode should be grants: %v", st)
	}
	denyMissing := env.b.Bridge.EvaluateFederationGrants("hub-a", bridge.GrantDirectionOutbound, domain, "alert-triage", version, "it-ops", "S1")
	if denyMissing.Allowed || !strings.Contains(denyMissing.Reason, "peer_declaration_missing") {
		t.Fatalf("AND should deny without peer declaration: %+v", denyMissing)
	}
	decl := []bridge.CapabilityGrant{{
		GrantID: "decl-in-1", PeerID: "hub-a", Direction: bridge.GrantDirectionInbound, Domain: domain,
		SkillID: "alert-triage", VersionConstraint: "=" + version, MaxSensitivity: "S1", State: bridge.GrantStateActive,
	}}
	env.b.Bridge.SetPeerDeclaredGrants("hub-a", decl)
	allow := env.b.Bridge.EvaluateFederationGrants("hub-a", bridge.GrantDirectionOutbound, domain, "alert-triage", version, "it-ops", "S1")
	if !allow.Allowed || allow.Mode != "grants" || allow.LocalGrantID != imp2ID || allow.PeerGrantID != "decl-in-1" {
		t.Fatalf("AND should allow with both active: %+v", allow)
	}
	suspDecl := []bridge.CapabilityGrant{decl[0]}
	suspDecl[0].State = bridge.GrantStateSuspended
	env.b.Bridge.SetPeerDeclaredGrants("hub-a", suspDecl)
	if dec := env.b.Bridge.EvaluateFederationGrants("hub-a", bridge.GrantDirectionOutbound, domain, "alert-triage", version, "it-ops", "S1"); dec.Allowed || !strings.Contains(dec.Reason, "peer_capability_suspended") {
		t.Fatalf("AND should deny suspended peer declaration: %+v", dec)
	}
	env.b.Bridge.SetPeerDeclaredGrants("hub-a", decl)
	if dec := env.b.Bridge.EvaluateFederationGrants("hub-a", bridge.GrantDirectionOutbound, domain, "alert-triage", version, "it-ops", "S2"); dec.Allowed || !strings.Contains(dec.Reason, "sensitivity_exceeded") {
		t.Fatalf("sensitivity cap should deny: %+v", dec)
	}
	if dec := env.b.Bridge.EvaluateFederationGrants("hub-a", bridge.GrantDirectionOutbound, domain, "alert-triage", version, "sales", "S1"); dec.Allowed || !strings.Contains(dec.Reason, "requester_dept_not_allowed") {
		t.Fatalf("requester dept should deny: %+v", dec)
	}
	if dec := env.b.Bridge.EvaluateFederationGrants("hub-a", bridge.GrantDirectionOutbound, domain, "alert-triage", "9.9.9", "it-ops", "S1"); dec.Allowed || !strings.Contains(dec.Reason, "version_not_allowed") {
		t.Fatalf("version constraint should deny: %+v", dec)
	}

	tok, terr := bridge.IssueToken(env.kpA, bridge.NewTokenClaims("hub-a", "hub-a", "hub-b", time.Now().UnixMilli()))
	if terr != nil {
		t.Fatal(terr)
	}
	v1Body := map[string]any{
		"delegation_id": "dlg-r23v1check", "origin_core_id": "hub-a", "origin_bridge_id": "hub-a",
		"target_skill": "alert-triage", "intent": "v1 request in grants mode", "requester_subject": "alice",
		"requester_dept": "it-ops", "max_sensitivity": "S1",
	}
	code, v1Resp := r20DoJSON(t, http.MethodPost, env.baseB+"/hub/v1/bridge/delegations", map[string]string{"Authorization": "Bearer " + tok}, v1Body)
	if code != http.StatusForbidden || v1Resp["code"] != "ERR_BRIDGE_CAPABILITY_REQUIRED" {
		t.Fatalf("v1 delegation in grants mode should be 403 capability required: %d %v", code, v1Resp)
	}

	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath+"/"+imp2ID+"/suspend", opsToken, map[string]any{"confirm": true, "reason": "drill"}); code != http.StatusOK {
		t.Fatalf("suspend re-imported grant failed: %d %v", code, resp)
	}
	if dec := env.b.Bridge.EvaluateFederationGrants("hub-a", bridge.GrantDirectionOutbound, domain, "alert-triage", version, "it-ops", "S1"); dec.Allowed || !strings.Contains(dec.Reason, "capability_suspended") {
		t.Fatalf("suspend should deny immediately: %+v", dec)
	}
	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), peerPath+"/"+imp2ID+"/resume", opsToken, map[string]any{"confirm": true}); code != http.StatusOK {
		t.Fatalf("resume re-imported grant failed: %d %v", code, resp)
	}
	if dec := env.b.Bridge.EvaluateFederationGrants("hub-a", bridge.GrantDirectionOutbound, domain, "alert-triage", version, "it-ops", "S1"); !dec.Allowed {
		t.Fatalf("resume should allow again: %+v", dec)
	}
	if v, verr := env.b.Audit.Verify(); verr != nil || !v.Valid {
		t.Fatalf("hub-b audit invalid: %+v err=%v", v, verr)
	}
}

func TestR23FederationDisabledLegacyUnchanged(t *testing.T) {
	env := r20StartEnv(t)
	if env.b.Bridge.FederationEnabled() {
		t.Fatal("federation must default to disabled")
	}
	code, resp := r20Control(t, http.MethodGet, env.b.ControlAddr(), "/api/admin/bridge/peers/hub-a/capability-grants", "test-admin-token", nil)
	if code != http.StatusBadRequest || resp["error"] != "bad_request" {
		t.Fatalf("disabled federation grant endpoint should be 400: %d %v", code, resp)
	}
	code, resp = r20Control(t, http.MethodPost, env.b.ControlAddr(), "/api/admin/bridge/peers/hub-a/capability-grants", "test-admin-token", map[string]any{"confirm": true, "items": []any{map[string]any{"direction": "outbound_expose", "domain": "default", "skill_id": "alert-triage", "version_constraint": "=1.0.0"}}})
	if code != http.StatusBadRequest {
		t.Fatalf("disabled federation create should be 400: %d %v", code, resp)
	}
	dec := env.b.Bridge.EvaluateFederationGrants("hub-a", bridge.GrantDirectionOutbound, "default", "alert-triage", "1.0.0", "it-ops", "S1")
	if !dec.Allowed || dec.Mode != "legacy" || dec.Reason != "federation_disabled" {
		t.Fatalf("disabled federation must stay legacy pass-through: %+v", dec)
	}
	if n := r23GrantBucketCount(t, env.b); n != 0 {
		t.Fatalf("disabled federation should not write grant rows: %d", n)
	}
	if v, verr := env.b.Audit.Verify(); verr != nil || !v.Valid {
		t.Fatalf("hub-b audit invalid: %+v err=%v", v, verr)
	}
}
