package tests

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/hub"
	"agentos/northbound"
)

func wsWaitRejected(t *testing.T, conn *northbound.WSConn, callbackID string) {
	t.Helper()
	p := wsWaitType(t, conn, 3*time.Second, northbound.TypeCallbackStatus, func(m map[string]any) bool {
		return strAny(m["callback_id"]) == callbackID && strAny(m["state"]) == hub.CallbackStateRejected
	})
	if p["reason"] != "challenge_failed" {
		t.Fatalf("rejected status reason=%v", p["reason"])
	}
}

func TestCallbackChallengeRetryThenSuccess(t *testing.T) {
	recv := newCallbackReceiver(t)
	recv.setChallengeStatusFn(func(n int) int {
		if n <= 2 {
			return 500
		}
		return 200
	})
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S1"})
	decl := callbackTestDecl(recv.hookURL(), []string{"event"}, []string{"tasks"}, nil)
	conn, welcome := wsHelloCallback(t, base, tlsCfg, "tok-alice", "cb-chal-retry", &decl, nil)
	defer conn.Close()
	cbw := callbackWelcomeOf(welcome)
	cbID := strAny(cbw["callback_id"])
	wsWaitType(t, conn, 4*time.Second, northbound.TypeCallbackStatus, func(p map[string]any) bool {
		return strAny(p["callback_id"]) == cbID && strAny(p["state"]) == hub.CallbackStateActive
	})
	reqs := recv.received()
	challenges := []cbReceived{}
	for _, r := range reqs {
		if r.NotificationType == "challenge" {
			challenges = append(challenges, r)
		}
	}
	if len(challenges) != 3 {
		t.Fatalf("challenge attempts=%d want 3", len(challenges))
	}
	first := challenges[0]
	for i, ch := range challenges {
		if ch.JSON["challenge_id"] != first.JSON["challenge_id"] || ch.JSON["nonce"] != first.JSON["nonce"] {
			t.Fatalf("challenge identity changed on retry %d: %v vs %v", i+1, ch.JSON, first.JSON)
		}
		if ch.Attempt != strInt(i+1) || ch.ChallengeID != strAny(first.JSON["challenge_id"]) || !ch.SigValid {
			t.Fatalf("challenge attempt %d headers unexpected: %+v", i+1, ch)
		}
	}
	decisions := callbackAuditDecisions(env.au)
	if countDecision(decisions, "challenge_sent") != 3 || countDecision(decisions, "challenge_succeeded") != 1 {
		t.Fatalf("challenge audit decisions unexpected: %v", decisions)
	}
}

func strInt(v int) string {
	return strconv.Itoa(v)
}

func TestCallbackChallengeFailures(t *testing.T) {
	cases := []struct {
		name      string
		mode      string
		wantClass string
		attempts  int
	}{
		{"wrong nonce", "wrong_nonce", "challenge_mismatch", 1},
		{"bad json", "bad_json", "challenge_bad_response", 1},
		{"http 400", "http400", "http_client", 1},
		{"http 500 exhausted", "http500", "http_retryable", 3},
		{"redirect blocked", "redirect", "redirect", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recv := newCallbackReceiver(t)
			recv.setChallengeMode(tc.mode)
			env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
			stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S1"})
			decl := callbackTestDecl(recv.hookURL(), []string{"event"}, []string{"tasks"}, nil)
			conn, welcome := wsHelloCallback(t, base, tlsCfg, "tok-alice", "cb-chal-bad", &decl, nil)
			defer conn.Close()
			cbw := callbackWelcomeOf(welcome)
			cbID := strAny(cbw["callback_id"])
			wsWaitRejected(t, conn, cbID)
			state, _ := callbackState(t, base, tlsCfg, "tok-alice", cbID)
			if state != hub.CallbackStateRejected {
				t.Fatalf("state=%q want rejected", state)
			}
			chCount, _ := recv.counts()
			if chCount != tc.attempts {
				t.Fatalf("challenge attempts=%d want %d", chCount, tc.attempts)
			}
			fd := findAuditDetail(env, t, "challenge_failed", nil)
			if fd == nil || fd["error_class"] != tc.wantClass || fd["outcome"] != "failed" {
				t.Fatalf("challenge_failed audit unexpected: %v decisions=%v", fd, callbackAuditDecisions(env.au))
			}
			raw := asJSON(fd)
			if containsAny(raw, "nonce", cbTestBearer, cbTestSecretB64()) {
				t.Fatalf("challenge audit leaked sensitive values: %s", raw)
			}
		})
	}
}

func TestCallbackChallengeExpires(t *testing.T) {
	recv := newCallbackReceiver(t)
	recv.setChallengeMode("slow")
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, func(cp *config.CallbackPushConfig) {
		cp.ChallengeTTLMs = 120
	})
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S1"})
	decl := callbackTestDecl(recv.hookURL(), []string{"event"}, []string{"tasks"}, nil)
	conn, welcome := wsHelloCallback(t, base, tlsCfg, "tok-alice", "cb-chal-expire", &decl, nil)
	defer conn.Close()
	cbw := callbackWelcomeOf(welcome)
	cbID := strAny(cbw["callback_id"])
	wsWaitRejected(t, conn, cbID)
	fd := findAuditDetail(env, t, "challenge_failed", nil)
	if fd == nil || fd["error_class"] != "expired" {
		t.Fatalf("expired challenge audit unexpected: %v decisions=%v", fd, callbackAuditDecisions(env.au))
	}
	state, _ := callbackState(t, base, tlsCfg, "tok-alice", cbID)
	if state != hub.CallbackStateRejected {
		t.Fatalf("state=%q", state)
	}
}

func TestCallbackRechallengeChangeURLAtomicSwitch(t *testing.T) {
	recv := newCallbackReceiver(t)
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	conn, cbID := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-change", []string{"task.terminal"}, []string{"tasks"}, nil)
	defer conn.Close()
	declV2 := callbackTestDecl(recv.server.URL+"/hooks/v2", []string{"task.terminal"}, []string{"tasks"}, nil)
	conn2, welcome2 := wsHelloCallback(t, base, tlsCfg, "tok-alice", "cb-change", &declV2, nil)
	defer conn2.Close()
	cbw2 := callbackWelcomeOf(welcome2)
	if cbw2["callback_id"] != cbID || cbw2["state"] != hub.CallbackStateChallengePending || cbw2["challenge_id"] == "" {
		t.Fatalf("rechallenge welcome unexpected: %v", cbw2)
	}
	chReq := recv.waitChallenge(t, 3*time.Second)
	if !chReq.SigValid {
		t.Fatal("rechallenge signature invalid")
	}
	wsWaitType(t, conn2, 3*time.Second, northbound.TypeCallbackStatus, func(p map[string]any) bool {
		return strAny(p["callback_id"]) == cbID && strAny(p["state"]) == hub.CallbackStateActive && strAny(p["reason"]) == "challenge_verified"
	})
	chg := findAuditDetail(env, t, "config_changed", func(d map[string]any) bool { return containsAny(asJSON(d["changed"]), "url") })
	if chg == nil {
		t.Fatalf("config_changed url audit missing: %v", callbackAuditDecisions(env.au))
	}
	triggerTaskTerminal(stub, "alice", "it-ops", "task-v2", "S1")
	rec := recv.waitNotify(t, 3*time.Second)
	if rec.Path != "/hooks/v2" || rec.Seq != "1" || rec.CallbackID != cbID {
		t.Fatalf("notification after switch unexpected: path=%s seq=%s", rec.Path, rec.Seq)
	}
	triggerTaskTerminal(stub, "alice", "it-ops", "task-v2b", "S1")
	rec2 := recv.waitNotify(t, 3*time.Second)
	if rec2.Path != "/hooks/v2" || rec2.Seq != "2" {
		t.Fatalf("seq must continue after switch: path=%s seq=%s", rec2.Path, rec2.Seq)
	}
}

func TestCallbackRechallengeFailureKeepsOldActive(t *testing.T) {
	recv := newCallbackReceiver(t)
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	conn, cbID := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-keep", []string{"task.terminal"}, []string{"tasks"}, nil)
	defer conn.Close()
	recv.setChallengeMode("wrong_nonce")
	declV3 := callbackTestDecl(recv.server.URL+"/hooks/v3", []string{"task.terminal"}, []string{"tasks"}, nil)
	conn2, welcome2 := wsHelloCallback(t, base, tlsCfg, "tok-alice", "cb-keep", &declV3, nil)
	defer conn2.Close()
	cbw := callbackWelcomeOf(welcome2)
	if cbw["state"] != hub.CallbackStateChallengePending {
		t.Fatalf("change welcome=%v", cbw)
	}
	recv.waitChallenge(t, 3*time.Second)
	wsWaitType(t, conn2, 3*time.Second, northbound.TypeCallbackStatus, func(p map[string]any) bool {
		return strAny(p["callback_id"]) == cbID && strAny(p["state"]) == hub.CallbackStateActive && strAny(p["reason"]) == "challenge_failed"
	})
	state, info := callbackState(t, base, tlsCfg, "tok-alice", cbID)
	if state != hub.CallbackStateActive {
		t.Fatalf("old active must survive failed challenge: state=%s info=%v", state, info)
	}
	if findAuditDetail(env, t, "challenge_failed", nil) == nil {
		t.Fatal("challenge_failed audit missing")
	}
	recv.setChallengeMode("ok")
	triggerTaskTerminal(stub, "alice", "it-ops", "task-keep", "S1")
	rec := recv.waitNotify(t, 3*time.Second)
	if rec.Path != "/hooks/dubhe" {
		t.Fatalf("failed switch must keep old url, got path=%s", rec.Path)
	}
}

func TestCallbackRenewAndNotifyOnlyChange(t *testing.T) {
	recv := newCallbackReceiver(t)
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	conn, cbID := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-renew", []string{"task.terminal"}, []string{"tasks"}, nil)
	defer conn.Close()
	_, infoBefore := callbackState(t, base, tlsCfg, "tok-alice", cbID)
	decl := callbackTestDecl(recv.hookURL(), []string{"task.terminal"}, []string{"tasks"}, nil)
	conn2, welcome2 := wsHelloCallback(t, base, tlsCfg, "tok-alice", "cb-renew", &decl, nil)
	defer conn2.Close()
	cbw := callbackWelcomeOf(welcome2)
	if cbw["state"] != hub.CallbackStateActive || cbw["callback_id"] != cbID || cbw["challenge_id"] != nil {
		t.Fatalf("renewal welcome unexpected: %v", cbw)
	}
	if chCount, _ := recv.counts(); chCount != 1 {
		t.Fatalf("renewal must not re-challenge: challenges=%d", chCount)
	}
	_, infoAfter := callbackState(t, base, tlsCfg, "tok-alice", cbID)
	if toFloat(infoAfter["expires_at_ms"]) < toFloat(infoBefore["expires_at_ms"]) {
		t.Fatalf("expires_at_ms not renewed: %v -> %v", infoBefore["expires_at_ms"], infoAfter["expires_at_ms"])
	}

	declNotify := callbackTestDecl(recv.hookURL(), []string{"event", "task.terminal"}, []string{"tasks"}, map[string]any{"dept_id": "it-ops"})
	conn3, welcome3 := wsHelloCallback(t, base, tlsCfg, "tok-alice", "cb-renew", &declNotify, nil)
	defer conn3.Close()
	cbw3 := callbackWelcomeOf(welcome3)
	if cbw3["state"] != hub.CallbackStateActive || cbw3["callback_id"] != cbID {
		t.Fatalf("notify-only change welcome unexpected: %v", cbw3)
	}
	if chCount, _ := recv.counts(); chCount != 1 {
		t.Fatalf("notify-only change must not re-challenge: challenges=%d", chCount)
	}
	if findAuditDetail(env, t, "config_changed", func(d map[string]any) bool { return containsAny(asJSON(d["changed"]), "notify") }) == nil {
		t.Fatalf("notify config_changed audit missing: %v", callbackAuditDecisions(env.au))
	}
	stub.AppendEvent("tasks", "S1", "alice", "it-ops", "task-n", "", map[string]any{"task_id": "task-n", "state": "running", "terminal": false, "status": "running"})
	recN := recv.waitNotify(t, 3*time.Second)
	if recN.NotificationType != "event" || !recN.SigValid {
		t.Fatalf("notify-only new type not delivered: %+v", recN)
	}
}

func containsAny(s string, needles ...string) bool {
	for _, n := range needles {
		if n != "" && strings.Contains(s, n) {
			return true
		}
	}
	return false
}

func toFloat(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case int64:
		return float64(t)
	case int:
		return float64(t)
	}
	return 0
}
