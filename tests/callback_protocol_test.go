package tests

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/hub"
	"agentos/northbound"
)

func TestCallbackHelloBackwardCompatibility(t *testing.T) {
	recv := newCallbackReceiver(t)
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-legacy", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"approver"}, MaxSensitivity: "S1"})
	conn, welcome := wsHelloCallback(t, base, tlsCfg, "tok-legacy", "legacy-client", nil, fullCaps())
	if _, ok := welcome["callback"]; ok {
		t.Fatalf("welcome must not include callback without declaration: %v", welcome)
	}
	caps, _ := welcome["capabilities"].(map[string]any)
	if caps == nil || caps["push"] != true {
		t.Fatalf("capabilities.push negotiation changed: %v", welcome["capabilities"])
	}
	rawSendEnv(t, conn, northbound.TypeClientHello, "hello-2", map[string]any{"client_id": "legacy-client", "client_type": "other", "idp_token": "tok-legacy"})
	reply := rawReadEnv(t, conn, 3*time.Second)
	if reply["type"] != northbound.TypeError {
		t.Fatalf("duplicate hello reply=%v", reply)
	}
	payload, _ := reply["payload"].(map[string]any)
	if strAny(payload["code"]) != hub.CodeUnsupportedType {
		t.Fatalf("duplicate hello code=%v", payload["code"])
	}
	recv.expectNoNotify(t, 50*time.Millisecond)

	aliceCaps := &northbound.HelloCapabilities{Streaming: boolPtr(true), Push: boolPtr(false)}
	_, welcome2 := wsHelloCallback(t, base, tlsCfg, "tok-legacy", "legacy-nopush", nil, aliceCaps)
	if _, ok := welcome2["callback"]; ok {
		t.Fatal("welcome2 must not include callback")
	}
	caps2, _ := welcome2["capabilities"].(map[string]any)
	if caps2 == nil || caps2["push"] != false {
		t.Fatalf("capabilities.push false negotiation changed: %v", welcome2["capabilities"])
	}
	_ = env
}

func TestCallbackHelloDeclarationValidation(t *testing.T) {
	recv := newCallbackReceiver(t)
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"approver"}, MaxSensitivity: "S1"})
	valid := callbackTestDecl(recv.hookURL(), []string{"event", "task.terminal"}, []string{"tasks"}, nil)
	badSecret := valid
	badSecret.Credential = &hub.CallbackCredential{HMACSecret: "c2hvcnQ"}
	badBearer := valid
	badBearer.Credential = &hub.CallbackCredential{HMACSecret: cbTestSecretB64(), BearerToken: "line1\nline2"}
	badType := valid
	badType.Notify = &hub.CallbackNotify{Types: []string{"bogus"}, Topics: []string{"tasks"}}
	noTypes := valid
	noTypes.Notify = &hub.CallbackNotify{Types: []string{}, Topics: []string{"tasks"}}
	badTopic := valid
	badTopic.Notify = &hub.CallbackNotify{Types: []string{"event"}, Topics: []string{"bogus"}}
	terminalWithoutTasks := valid
	terminalWithoutTasks.Notify = &hub.CallbackNotify{Types: []string{"task.terminal"}, Topics: []string{"approvals"}}
	approvalWithoutApprovals := valid
	approvalWithoutApprovals.Notify = &hub.CallbackNotify{Types: []string{"approval.request"}, Topics: []string{"tasks"}}
	badFilter := valid
	badFilter.Notify = &hub.CallbackNotify{Types: []string{"event"}, Topics: []string{"tasks"}, Filters: map[string]any{"unknown": "x"}}
	badRequester := valid
	badRequester.Notify = &hub.CallbackNotify{Types: []string{"event"}, Topics: []string{"tasks"}, Filters: map[string]any{"requester": "bob"}}
	cases := []struct {
		name string
		decl hub.CallbackDeclaration
		code string
	}{
		{"missing url", hub.CallbackDeclaration{URL: "", Credential: valid.Credential, Notify: valid.Notify}, hub.CodeUnsupportedType},
		{"missing credential", hub.CallbackDeclaration{URL: recv.hookURL(), Notify: valid.Notify}, hub.CodeUnsupportedType},
		{"missing notify", hub.CallbackDeclaration{URL: recv.hookURL(), Credential: valid.Credential}, hub.CodeUnsupportedType},
		{"short secret", badSecret, hub.CodeUnsupportedType},
		{"control bearer", badBearer, hub.CodeUnsupportedType},
		{"unknown type", badType, hub.CodeUnsupportedType},
		{"empty types", noTypes, hub.CodeUnsupportedType},
		{"unknown topic", badTopic, hub.CodeUnsupportedType},
		{"terminal requires tasks", terminalWithoutTasks, hub.CodeUnsupportedType},
		{"approval requires approvals", approvalWithoutApprovals, hub.CodeUnsupportedType},
		{"unknown filter", badFilter, hub.CodeUnsupportedType},
		{"filter requester mismatch", badRequester, hub.CodeForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := rawWSCall(t, base, tlsCfg, "tok-alice")
			decl := tc.decl
			rawSendEnv(t, conn, northbound.TypeClientHello, "hello-bad", map[string]any{
				"client_id": "cb-invalid", "client_type": "other", "idp_token": "tok-alice", "callback": decl,
			})
			reply := rawReadEnv(t, conn, 3*time.Second)
			if reply["type"] != northbound.TypeError {
				t.Fatalf("expected error envelope, got %v", reply)
			}
			payload, _ := reply["payload"].(map[string]any)
			if strAny(payload["code"]) != tc.code {
				t.Fatalf("code=%v want %s payload=%v", payload["code"], tc.code, payload)
			}
		})
	}
	recv.expectNoNotify(t, 50*time.Millisecond)
	_ = env
}

func TestCallbackDisabledIsRejectedButHelloSucceeds(t *testing.T) {
	recv := newCallbackReceiver(t)
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, func(cp *config.CallbackPushConfig) { cp.Enabled = false })
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S1"})
	decl := callbackTestDecl(recv.hookURL(), []string{"event"}, []string{"tasks"}, nil)
	conn, welcome := wsHelloCallback(t, base, tlsCfg, "tok-alice", "cb-disabled", &decl, nil)
	cbw := callbackWelcomeOf(welcome)
	if cbw["state"] != hub.CallbackStateRejected || cbw["reason"] != "disabled" {
		t.Fatalf("disabled callback welcome=%v", cbw)
	}
	if _, ok := cbw["challenge_id"]; ok {
		t.Fatalf("rejected welcome must not have challenge_id: %v", cbw)
	}
	rawSendEnv(t, conn, northbound.TypeSubscriptionSet, "sub-1", map[string]any{"topics": []string{"tasks"}})
	reply := rawReadEnv(t, conn, 3*time.Second)
	if reply["type"] != northbound.TypeSubscriptionUpd {
		t.Fatalf("ws should remain usable when callback disabled: %v", reply)
	}
	recv.expectNoNotify(t, 60*time.Millisecond)
	if ch, _ := recv.counts(); ch != 0 {
		t.Fatalf("challenge sent while disabled: %d", ch)
	}
	body, status := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/callbacks", "tok-alice", nil)
	if status != 200 || len(asList(body["callbacks"])) != 0 {
		t.Fatalf("callbacks list unexpected: %d %v", status, body)
	}
	decisions := callbackAuditDecisions(env.au)
	if !hasDecision(decisions, "subscribed") {
		t.Fatalf("disabled registration not audited: %v", decisions)
	}
}

func TestCallbackRegistrationChallengeAndRevoke(t *testing.T) {
	recv := newCallbackReceiver(t)
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"approver"}, MaxSensitivity: "S1"})
	decl := callbackTestDecl(recv.hookURL(), []string{"approval.request", "event", "task.terminal"}, []string{"approvals", "tasks"}, map[string]any{"dept_id": "it-ops"})
	conn, callbackID, _ := registerCallbackFlow(t, recv, base, tlsCfg, "tok-alice", "cb-client-1", decl)
	defer conn.Close()
	if !strings.HasPrefix(callbackID, "cb-") || len(callbackID) != 15 {
		t.Fatalf("callback_id format unexpected: %q", callbackID)
	}
	state, info := callbackState(t, base, tlsCfg, "tok-alice", callbackID)
	if state != hub.CallbackStateActive {
		t.Fatalf("callback state=%q", state)
	}
	if info["url_host"] != "127.0.0.1" || !strings.HasPrefix(strAny(info["url_path_sha256"]), "sha256:") {
		t.Fatalf("callbacks summary unexpected: %v", info)
	}
	if strings.Contains(asJSON(info), "127.0.0.1:") || strings.Contains(asJSON(info), cbTestBearer) || strings.Contains(asJSON(info), cbTestSecretB64()) {
		t.Fatalf("callbacks summary leaked url/credential: %v", info)
	}
	chReq := recv.received()[0]
	if chReq.JSON["v"] != "callback.v1" || chReq.JSON["kind"] != "challenge" || chReq.CallbackID != callbackID {
		t.Fatalf("challenge envelope unexpected: %+v", chReq.JSON)
	}
	tsVal, _ := chReq.JSON["ts_ms"].(float64)
	if chReq.Headers.Get("X-Dubhe-Timestamp") != fmt.Sprintf("%d", int64(tsVal)) {
		t.Fatalf("challenge timestamp header mismatch: %v body=%v", chReq.Headers, chReq.JSON)
	}
	if len(chReq.Headers.Get("X-Dubhe-Signature")) != len("sha256=")+64 || chReq.Bearer != cbTestBearer {
		t.Fatalf("challenge signature/bearer unexpected: %v", chReq.Headers)
	}
	decisions := callbackAuditDecisions(env.au)
	if !hasDecision(decisions, "subscribed") || !hasDecision(decisions, "challenge_succeeded") || !hasDecision(decisions, "challenge_sent") {
		t.Fatalf("audit decisions incomplete: %v", decisions)
	}
	ok, status := restCall(t, base, tlsCfg, http.MethodDelete, "/hub/v1/callbacks/"+callbackID, "tok-alice", nil)
	if status != 200 || ok["revoked"] != true {
		t.Fatalf("revoke failed: %d %v", status, ok)
	}
	state, _ = callbackState(t, base, tlsCfg, "tok-alice", callbackID)
	if state != hub.CallbackStateRevoked {
		t.Fatalf("state after revoke=%q", state)
	}
	again, status := restCall(t, base, tlsCfg, http.MethodDelete, "/hub/v1/callbacks/"+callbackID, "tok-alice", nil)
	if status != 200 || again["revoked"] != true {
		t.Fatalf("idempotent revoke failed: %d %v", status, again)
	}
	_, status = restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+callbackID, "tok-alice", nil)
	if status != http.StatusNotFound {
		t.Fatalf("pull after revoke status=%d", status)
	}
	body, status := restCall(t, base, tlsCfg, http.MethodDelete, "/hub/v1/callbacks/"+callbackID, "bob-unknown", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated revoke status=%d body=%v", status, body)
	}
	if !hasDecision(callbackAuditDecisions(env.au), "revoked") {
		t.Fatal("revoke not audited")
	}
	_ = recv
}

func TestCallbackURLBlockedRejectedAndAudited(t *testing.T) {
	recv := newCallbackReceiver(t)
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, func(cp *config.CallbackPushConfig) {
		cp.AllowPrivate = false
		cp.AllowedPrivateHosts = nil
	})
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S1"})
	decl := callbackTestDecl(recv.hookURL(), []string{"event"}, []string{"tasks"}, nil)
	_, welcome := wsHelloCallback(t, base, tlsCfg, "tok-alice", "cb-blocked", &decl, nil)
	cbw := callbackWelcomeOf(welcome)
	if cbw["state"] != hub.CallbackStateRejected || cbw["reason"] != "url_blocked" {
		t.Fatalf("blocked welcome=%v", cbw)
	}
	raw, _ := json.Marshal(cbw)
	if strings.Contains(string(raw), "private_target") || strings.Contains(string(raw), "port_not_allowed") {
		t.Fatalf("welcome leaks detailed block reason: %s", string(raw))
	}
	recv.expectNoNotify(t, 60*time.Millisecond)
	details := callbackAuditDetails(t, env.au)
	found := false
	for _, d := range details {
		if d["_decision"] == "blocked_ssrf" && d["reason"] == "private_target" && d["host"] == "127.0.0.1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("blocked_ssrf audit with detailed reason missing: %v", details)
	}
}

func asJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
