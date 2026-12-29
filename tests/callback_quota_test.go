package tests

import (
	"net/http"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/hub"
	"agentos/northbound"
)

func TestCallbackQueueOverflowEvictsOldestEvent(t *testing.T) {
	recv := newCallbackReceiver(t)
	recv.setNotifyStatusFn(func(n int, rec cbReceived) int { return 500 })
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, func(cp *config.CallbackPushConfig) {
		cp.MaxQueueDepth = 2
		cp.BackoffBaseMs = 60000
		cp.BackoffMaxMs = 60000
		cp.MaxAttempts = 3
	})
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	conn, cbID := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-eject", []string{"event", "task.terminal"}, []string{"tasks", "funnel"}, nil)
	defer conn.Close()
	triggerTaskTerminal(stub, "alice", "it-ops", "task-p1", "S1")
	recv.waitNotify(t, 3*time.Second)
	stub.AppendEvent("funnel", "S1", "", "", "", "", map[string]any{"name": "e1", "value": 1, "delta": 1})
	waitUntil(t, 3*time.Second, "second item enqueued", func() bool {
		body, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", "tok-alice", nil)
		return len(asList(body["events"])) == 2
	})
	stub.AppendEvent("funnel", "S1", "", "", "", "", map[string]any{"name": "e2", "value": 2, "delta": 1})
	waitAuditDecision(t, env, "queue_dropped", 1, 3*time.Second)
	body, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", "tok-alice", nil)
	events := asList(body["events"])
	if len(events) != 2 {
		t.Fatalf("queue depth after eviction unexpected: %v", events)
	}
	first, _ := events[0].(map[string]any)
	second, _ := events[1].(map[string]any)
	if first["seq"] != float64(1) || first["notification_type"] != "task.terminal" {
		t.Fatalf("protected head item lost: %v", first)
	}
	if second["seq"] != float64(3) || second["notification_type"] != "event" {
		t.Fatalf("oldest event not evicted: %v", second)
	}
	dd := findAuditDetail(env, t, "queue_dropped", nil)
	if dd == nil || dd["reason"] != "queue_overflow" || dd["limit"] != float64(2) || dd["callback_id"] != cbID {
		t.Fatalf("queue_dropped audit detail unexpected: %v", dd)
	}
	state, _ := callbackState(t, base, tlsCfg, "tok-alice", cbID)
	if state != hub.CallbackStateActive {
		t.Fatalf("state after event eviction=%s", state)
	}
}

func TestCallbackQueueOverflowProtectedDegrades(t *testing.T) {
	recv := newCallbackReceiver(t)
	recv.setNotifyStatusFn(func(n int, rec cbReceived) int { return 500 })
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, func(cp *config.CallbackPushConfig) {
		cp.MaxQueueDepth = 2
		cp.BackoffBaseMs = 60000
		cp.BackoffMaxMs = 60000
	})
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	conn, cbID := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-protect", []string{"task.terminal"}, []string{"tasks"}, nil)
	defer conn.Close()
	triggerTaskTerminal(stub, "alice", "it-ops", "task-q1", "S1")
	recv.waitNotify(t, 3*time.Second)
	triggerTaskTerminal(stub, "alice", "it-ops", "task-q2", "S1")
	waitUntil(t, 3*time.Second, "queue depth 2", func() bool {
		st, info := callbackState(t, base, tlsCfg, "tok-alice", cbID)
		return st == hub.CallbackStateActive && info["queue_depth"] == float64(2)
	})
	triggerTaskTerminal(stub, "alice", "it-ops", "task-q3", "S1")
	waitCallbackState(t, base, tlsCfg, "tok-alice", cbID, hub.CallbackStateDegraded, 3*time.Second)
	waitAuditDecision(t, env, "degraded", 1, 3*time.Second)
	dd := findAuditDetail(env, t, "degraded", func(d map[string]any) bool { return d["reason"] == "queue_overflow" })
	if dd == nil || dd["queue_depth"] != float64(2) {
		t.Fatalf("queue_overflow degraded audit unexpected: %v", dd)
	}
	recv.expectNoNotify(t, 120*time.Millisecond)
	body, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", "tok-alice", nil)
	if len(asList(body["events"])) != 2 || toFloat(body["latest_seq"]) != 2 {
		t.Fatalf("protected items must remain readable: %v", body)
	}
}

func TestCallbackRateLimitPerSubscription(t *testing.T) {
	recv := newCallbackReceiver(t)
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, func(cp *config.CallbackPushConfig) {
		cp.RateLimitPerMin = 2
		cp.GlobalRateLimitPerMin = 6000
	})
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	conn, cbID := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-rate", []string{"task.terminal"}, []string{"tasks"}, nil)
	defer conn.Close()
	stub.AppendEvent("tasks", "S1", "alice", "it-ops", "task-r1", "", map[string]any{"task_id": "task-r1", "terminal": true, "state": "succeeded", "status": "succeeded"})
	stub.AppendEvent("tasks", "S1", "alice", "it-ops", "task-r2", "", map[string]any{"task_id": "task-r2", "terminal": true, "state": "succeeded", "status": "succeeded"})
	stub.AppendEvent("tasks", "S1", "alice", "it-ops", "task-r3", "", map[string]any{"task_id": "task-r3", "terminal": true, "state": "succeeded", "status": "succeeded"})
	recv.waitNotify(t, 3*time.Second)
	recv.waitNotify(t, 3*time.Second)
	recv.expectNoNotify(t, 200*time.Millisecond)
	if _, count := recv.counts(); count != 2 {
		t.Fatalf("rate limited notifications=%d want 2", count)
	}
	waitUntil(t, 2*time.Second, "third item deferred", func() bool {
		body, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", "tok-alice", nil)
		events := asList(body["events"])
		if len(events) != 3 {
			return false
		}
		third, _ := events[2].(map[string]any)
		return third["delivery_state"] == "retry_wait"
	})
	body, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", "tok-alice", nil)
	events := asList(body["events"])
	if len(events) != 3 {
		t.Fatalf("expected third item queued: %v", events)
	}
	third, _ := events[2].(map[string]any)
	if third["delivery_state"] != "retry_wait" {
		t.Fatalf("rate limited item state=%v want retry_wait", third["delivery_state"])
	}
	_ = env
}

func TestCallbackChallengeRateLimitAndSubscriptionQuota(t *testing.T) {
	recv := newCallbackReceiver(t)
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, func(cp *config.CallbackPushConfig) {
		cp.ChallengeRateLimitPer10Min = 1
	})
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S1"})
	conn, _ := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-rl-1", []string{"event"}, []string{"tasks"}, nil)
	defer conn.Close()
	decl := callbackTestDecl(recv.hookURL(), []string{"event"}, []string{"tasks"}, nil)
	conn2 := rawWSCall(t, base, tlsCfg, "tok-alice")
	rawSendEnv(t, conn2, northbound.TypeClientHello, "hello-rl", map[string]any{
		"client_id": "cb-rl-2", "client_type": "other", "idp_token": "tok-alice", "callback": decl,
	})
	reply := rawReadEnv(t, conn2, 3*time.Second)
	if reply["type"] != northbound.TypeError {
		t.Fatalf("expected 429 error envelope, got %v", reply)
	}
	payload, _ := reply["payload"].(map[string]any)
	if strAny(payload["code"]) != hub.CodeRateLimited {
		t.Fatalf("challenge rate limit code=%v", payload["code"])
	}
	rl := findAuditDetail(env, t, "rate_limited", func(d map[string]any) bool { return d["reason"] == "challenge_rate_limit" })
	if rl == nil || rl["limit"] != float64(1) || rl["host"] != "127.0.0.1" {
		t.Fatalf("challenge rate_limited audit unexpected: %v", rl)
	}

	recv2 := newCallbackReceiver(t)
	env2, stub2, tls2, base2 := setupCallbackHub(t, recv2, func(cp *config.CallbackPushConfig) {
		cp.MaxSubscriptionsPerSubject = 1
	})
	stub2.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S1"})
	connA, _ := registerActiveCallback(t, recv2, base2, tls2, "tok-alice", "cb-quota-1", []string{"event"}, []string{"tasks"}, nil)
	defer connA.Close()
	decl2 := callbackTestDecl(recv2.hookURL(), []string{"event"}, []string{"tasks"}, nil)
	connB := rawWSCall(t, base2, tls2, "tok-alice")
	rawSendEnv(t, connB, northbound.TypeClientHello, "hello-quota", map[string]any{
		"client_id": "cb-quota-2", "client_type": "other", "idp_token": "tok-alice", "callback": decl2,
	})
	reply2 := rawReadEnv(t, connB, 3*time.Second)
	payload2, _ := reply2["payload"].(map[string]any)
	if reply2["type"] != northbound.TypeError || strAny(payload2["code"]) != hub.CodeRateLimited {
		t.Fatalf("subscription quota reply unexpected: %v", reply2)
	}
	qd := findAuditDetail(env2, t, "rate_limited", func(d map[string]any) bool { return d["reason"] == "subscription_quota" })
	if qd == nil || qd["limit"] != float64(1) {
		t.Fatalf("subscription quota audit unexpected: %v", qd)
	}
}
