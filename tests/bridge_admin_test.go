package tests

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/shared/sign"
)

func TestR20BridgePeerAdminHotReloadPersistenceAudit(t *testing.T) {
	env := r20StartEnv(t)
	if again := r20PeerIDs(env.a); len(again) != 0 {
		t.Fatalf("hub-a should start with zero peers: %v", again)
	}
	if ids := r20PeerIDs(env.b); len(ids) != 0 {
		t.Fatalf("hub-b should start with zero peers: %v", ids)
	}
	code, idn := r20Control(t, http.MethodGet, env.a.ControlAddr(), "/api/admin/bridge/identity", "test-admin-token", nil)
	if code != http.StatusOK || idn["bridge_id"] != "hub-a" {
		t.Fatalf("identity unexpected: %d %v", code, idn)
	}
	if idn["public_key"] != sign.EncodePublicKey(env.kpA.Public) {
		t.Fatalf("identity public key mismatch: %v", idn["public_key"])
	}
	if fp, _ := idn["fingerprint"].(string); !strings.HasPrefix(fp, "SHA256:") {
		t.Fatalf("identity fingerprint missing: %v", idn)
	}
	if code, _ := r20Control(t, http.MethodGet, env.a.ControlAddr(), "/api/admin/bridge/identity", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("identity without token should be 401, got %d", code)
	}
	if code, _ := r20Control(t, http.MethodGet, env.a.ControlAddr(), "/api/admin/bridge/peers", "wrong-token", nil); code != http.StatusUnauthorized {
		t.Fatalf("peers with wrong token should be 401, got %d", code)
	}

	addBody := map[string]any{
		"peer_id": "hub-b", "core_id": "hub-b", "endpoint": env.baseB,
		"public_key": sign.EncodePublicKey(env.kpB.Public), "allowed_depts": []string{"it-ops"},
		"max_sensitivity": "S1", "note": "R-20 manual pin",
	}
	if code, resp := r20Control(t, http.MethodPost, env.a.ControlAddr(), "/api/admin/bridge/peers", "test-admin-token", addBody); code != http.StatusBadRequest || resp["error"] != "confirmation_required" {
		t.Fatalf("add without confirm should be 400 confirmation_required: %d %v", code, resp)
	}
	addBody["confirm"] = true
	if code, resp := r20Control(t, http.MethodPost, env.a.ControlAddr(), "/api/admin/bridge/peers", "test-admin-token", addBody); code != http.StatusCreated {
		t.Fatalf("add hub-b peer failed: %d %v", code, resp)
	}
	addBodyB := map[string]any{
		"peer_id": "hub-a", "core_id": "hub-a", "endpoint": env.baseA,
		"public_key": sign.EncodePublicKey(env.kpA.Public), "allowed_depts": []string{"it-ops"},
		"max_sensitivity": "S1", "confirm": true,
	}
	if code, resp := r20Control(t, http.MethodPost, env.b.ControlAddr(), "/api/admin/bridge/peers", "test-admin-token", addBodyB); code != http.StatusCreated {
		t.Fatalf("add hub-a peer on B failed: %d %v", code, resp)
	}
	r20WaitConnected(t, env.a, "hub-b", true)
	r20WaitConnected(t, env.b, "hub-a", true)
	if ids := r20PeerIDs(env.a); len(ids) != 1 || ids[0] != "hub-b" {
		t.Fatalf("hub-a peers after hot add unexpected: %v", ids)
	}
	detail := r20AuditDetail(env.a, "bridge_peer_added", "peer_id=hub-b")
	if detail == "" || !strings.Contains(detail, "origin=manual") || !strings.Contains(detail, "public_key_fingerprint=SHA256:") || !strings.Contains(detail, "allowed_depts=it-ops") {
		t.Fatalf("bridge_peer_added audit missing structured fields: %q", detail)
	}
	if detail := r20AuditDetail(env.b, "bridge_peer_added", "peer_id=hub-a"); detail == "" || !strings.Contains(detail, "origin=manual") {
		t.Fatalf("hub-b bridge_peer_added audit missing: %q", detail)
	}

	patch := map[string]any{"allowed_depts": []string{"it-ops", "sec-ops"}, "max_sensitivity": "S2", "note": "updated note", "confirm": true}
	if code, resp := r20Control(t, http.MethodPatch, env.a.ControlAddr(), "/api/admin/bridge/peers/hub-b", "test-admin-token", patch); code != http.StatusOK {
		t.Fatalf("update peer failed: %d %v", code, resp)
	}
	p := r19PeerStatus(env.a, "hub-b")
	if p == nil || p["max_sensitivity"] != "S2" || p["note"] != "updated note" {
		t.Fatalf("updated peer status unexpected: %v", p)
	}
	if depts, _ := p["allowed_depts"].([]string); len(depts) != 2 || depts[1] != "sec-ops" {
		t.Fatalf("updated peer depts unexpected: %v", p["allowed_depts"])
	}
	upd := r20AuditDetail(env.a, "bridge_peer_updated", "peer_id=hub-b")
	if upd == "" || !strings.Contains(upd, "allowed_depts") || !strings.Contains(upd, "max_sensitivity") || !strings.Contains(upd, "note") {
		t.Fatalf("bridge_peer_updated audit unexpected: %q", upd)
	}
	if code, resp := r20Control(t, http.MethodPatch, env.a.ControlAddr(), "/api/admin/bridge/peers/hub-b", "test-admin-token", map[string]any{"note": "no confirm"}); code != http.StatusBadRequest || resp["error"] != "confirmation_required" {
		t.Fatalf("update without confirm should be 400: %d %v", code, resp)
	}

	if code, resp := r20Control(t, http.MethodPost, env.a.ControlAddr(), "/api/admin/bridge/peers/hub-b/disable", "test-admin-token", map[string]any{"confirm": true}); code != http.StatusOK {
		t.Fatalf("disable peer failed: %d %v", code, resp)
	}
	p = r19PeerStatus(env.a, "hub-b")
	if p == nil || p["enabled"] != false || p["connected"] != false {
		t.Fatalf("disabled peer status unexpected: %v", p)
	}
	r20WaitConnected(t, env.b, "hub-a", false)
	if code, resp := r20Control(t, http.MethodPost, env.a.ControlAddr(), "/api/admin/bridge/peers/hub-b/enable", "test-admin-token", map[string]any{"confirm": true}); code != http.StatusOK {
		t.Fatalf("enable peer failed: %d %v", code, resp)
	}
	r20WaitConnected(t, env.a, "hub-b", true)
	r20WaitConnected(t, env.b, "hub-a", true)

	env.a.Stop()
	cfgA2 := *env.cfgA
	cfgA2.GRPCListen = freeAddr(t)
	cfgA2.ControlListen = "127.0.0.1:0"
	cfgA2.NorthboundListen = freeAddr(t)
	cfgA2.NorthboundBaseURL = "http://" + cfgA2.NorthboundListen
	a2, err := app.New(&cfgA2, app.Options{TemporalDisabled: false, ControlDisabled: false})
	if err != nil {
		t.Fatalf("restart hub-a: %v", err)
	}
	t.Cleanup(a2.Stop)
	env.a = a2
	waitUntil(t, 10*time.Second, "persisted peer present after restart", func() bool {
		p := r19PeerStatus(a2, "hub-b")
		return p != nil && p["note"] == "updated note" && p["max_sensitivity"] == "S2"
	})
	r20WaitConnected(t, a2, "hub-b", true)
	if depts, _ := r19PeerStatus(a2, "hub-b")["allowed_depts"].([]string); len(depts) != 2 {
		t.Fatalf("persisted depts lost after restart: %v", depts)
	}

	if code, _ := r20Control(t, http.MethodDelete, a2.ControlAddr(), "/api/admin/bridge/peers/hub-b?confirm=wrong", "test-admin-token", nil); code != http.StatusBadRequest {
		t.Fatalf("delete with wrong confirm should be 400, got %d", code)
	}
	if code, resp := r20Control(t, http.MethodDelete, a2.ControlAddr(), "/api/admin/bridge/peers/hub-b?confirm=hub-b", "test-admin-token", nil); code != http.StatusOK {
		t.Fatalf("delete peer failed: %d %v", code, resp)
	}
	if r20HasPeer(a2, "hub-b") {
		t.Fatal("deleted peer still present")
	}
	if detail := r20AuditDetail(a2, "bridge_peer_removed", "peer_id=hub-b"); detail == "" || !strings.Contains(detail, "core_id=hub-b") {
		t.Fatalf("bridge_peer_removed audit missing: %q", detail)
	}
	r20WaitConnected(t, env.b, "hub-a", false)
	if v, verr := env.a.Audit.Verify(); verr != nil || !v.Valid {
		t.Fatalf("hub-a audit invalid after admin ops: %+v err=%v", v, verr)
	}
	if v, verr := env.b.Audit.Verify(); verr != nil || !v.Valid {
		t.Fatalf("hub-b audit invalid after admin ops: %+v err=%v", v, verr)
	}
}
