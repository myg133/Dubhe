package tests

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"agentos/core/hub"
	"agentos/northbound"
)

func wsCollectUntil(t *testing.T, conn *northbound.WSConn, dur time.Duration) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(dur)
	out := []map[string]any{}
	for {
		_ = conn.SetReadDeadline(deadline)
		raw, err := conn.ReadText()
		if err != nil {
			return out
		}
		var env map[string]any
		if json.Unmarshal(raw, &env) == nil {
			out = append(out, env)
		}
	}
}

func TestCallbackChannelSuppressionAndWSFallback(t *testing.T) {
	recv := newCallbackReceiver(t)
	_, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	stub.registerToken("tok-bob", hub.Identity{Subject: "bob", DeptID: "it-ops", Roles: []string{"approver"}, MaxSensitivity: "S1"})
	decl := callbackTestDecl(recv.hookURL(), []string{"task.terminal"}, []string{"tasks"}, nil)
	aliceConn, welcome := wsHelloCallback(t, base, tlsCfg, "tok-alice", "cb-chan-alice", &decl, fullCaps())
	defer aliceConn.Close()
	cbID := strAny(callbackWelcomeOf(welcome)["callback_id"])
	recv.waitChallenge(t, 3*time.Second)
	wsWaitType(t, aliceConn, 3*time.Second, northbound.TypeCallbackStatus, func(p map[string]any) bool {
		return strAny(p["callback_id"]) == cbID && strAny(p["state"]) == hub.CallbackStateActive
	})
	rawSendEnv(t, aliceConn, northbound.TypeSubscriptionSet, "sub-1", map[string]any{"topics": []string{"tasks", "funnel"}})
	wsWaitType(t, aliceConn, 3*time.Second, northbound.TypeSubscriptionUpd, nil)

	triggerTaskTerminal(stub, "alice", "it-ops", "task-chan-1", "S1")
	rec := recv.waitNotify(t, 3*time.Second)
	if rec.NotificationType != "task.terminal" || rec.CallbackID != cbID {
		t.Fatalf("callback notification unexpected: %+v", rec)
	}
	msgs := wsCollectUntil(t, aliceConn, 150*time.Millisecond)
	for _, m := range msgs {
		if m["type"] == northbound.TypeTaskTerminal || m["type"] == northbound.TypeSubscriptionPush {
			t.Fatalf("matching event must be suppressed on WS: %v", m)
		}
	}
	stub.AppendEvent("funnel", "S1", "", "", "", "", map[string]any{"name": "f1", "value": 3, "delta": 1})
	push := wsWaitType(t, aliceConn, 3*time.Second, northbound.TypeSubscriptionPush, func(p map[string]any) bool {
		return strAny(p["topic"]) == "funnel"
	})
	if push["topic"] != "funnel" {
		t.Fatalf("non-callback topic must still use WS: %v", push)
	}
	recv.expectNoNotify(t, 80*time.Millisecond)

	declBob := callbackTestDecl(recv.hookURL(), []string{"task.terminal"}, []string{"tasks"}, nil)
	bobConn, welcomeBob := wsHelloCallback(t, base, tlsCfg, "tok-bob", "cb-chan-bob", &declBob, fullCaps())
	defer bobConn.Close()
	bobCB := strAny(callbackWelcomeOf(welcomeBob)["callback_id"])
	recv.waitChallenge(t, 3*time.Second)
	wsWaitType(t, bobConn, 3*time.Second, northbound.TypeCallbackStatus, func(p map[string]any) bool {
		return strAny(p["callback_id"]) == bobCB && strAny(p["state"]) == hub.CallbackStateActive
	})
	rawSendEnv(t, bobConn, northbound.TypeSubscriptionSet, "sub-bob", map[string]any{"topics": []string{"approvals"}})
	wsWaitType(t, bobConn, 3*time.Second, northbound.TypeSubscriptionUpd, nil)
	triggerApprovalPending(stub, "alice", "it-ops", "task-chan-1", "apr-chan-1", "S1")
	ap := wsWaitType(t, bobConn, 3*time.Second, northbound.TypeApprovalRequest, nil)
	if strAny(ap["approval_id"]) != "apr-chan-1" {
		t.Fatalf("WS approval.request payload unexpected: %v", ap)
	}
	recv.expectNoNotify(t, 100*time.Millisecond)

	recv.setNotifyStatusFn(func(n int, rec cbReceived) int { return 401 })
	triggerTaskTerminal(stub, "alice", "it-ops", "task-chan-deg1", "S1")
	recv.waitNotify(t, 3*time.Second)
	waitCallbackState(t, base, tlsCfg, "tok-alice", cbID, hub.CallbackStateDegraded, 3*time.Second)
	triggerTaskTerminal(stub, "alice", "it-ops", "task-chan-deg2", "S1")
	wsTerm := wsWaitType(t, aliceConn, 3*time.Second, northbound.TypeTaskTerminal, func(p map[string]any) bool {
		return strAny(p["task_id"]) == "task-chan-deg2"
	})
	if strAny(wsTerm["task_id"]) != "task-chan-deg2" {
		t.Fatalf("degraded WS fallback payload unexpected: %v", wsTerm)
	}
	recv.expectNoNotify(t, 120*time.Millisecond)
}

func TestCallbackPullCoexistenceAndSessionPullIsolation(t *testing.T) {
	recv := newCallbackReceiver(t)
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	decl := callbackTestDecl(recv.hookURL(), []string{"task.terminal"}, []string{"tasks"}, nil)
	conn, welcome := wsHelloCallback(t, base, tlsCfg, "tok-alice", "cb-pull", &decl, fullCaps())
	defer conn.Close()
	cbID := strAny(callbackWelcomeOf(welcome)["callback_id"])
	sessionID := strAny(welcome["session_id"])
	recv.waitChallenge(t, 3*time.Second)
	wsWaitType(t, conn, 3*time.Second, northbound.TypeCallbackStatus, func(p map[string]any) bool {
		return strAny(p["callback_id"]) == cbID && strAny(p["state"]) == hub.CallbackStateActive
	})
	triggerTaskTerminal(stub, "alice", "it-ops", "task-pull-1", "S1")
	rec := recv.waitNotify(t, 3*time.Second)
	waitAuditDecision(t, env, "delivered", 1, 3*time.Second)
	waitPullState(t, base, tlsCfg, "tok-alice", cbID, 1, "delivered", 3*time.Second)
	rest1, status := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", "tok-alice", nil)
	if status != 200 || len(asList(rest1["events"])) != 1 {
		t.Fatalf("pull 1 unexpected: %d %v", status, rest1)
	}
	rawSendEnv(t, conn, northbound.TypeSubscriptionPull, "pull-ws-1", map[string]any{"callback_id": cbID, "since_seq": 0})
	wsPull := wsWaitType(t, conn, 3*time.Second, northbound.TypeSubscriptionRes, nil)
	wsEvents := asList(wsPull["events"])
	if len(wsEvents) != 1 || wsPull["callback_id"] != cbID {
		t.Fatalf("ws callback pull unexpected: %v", wsPull)
	}
	evm, _ := wsEvents[0].(map[string]any)
	if evm["seq"] != float64(1) || evm["delivery_id"] != rec.DeliveryID || evm["delivery_state"] != "delivered" {
		t.Fatalf("ws pulled item unexpected: %v", evm)
	}
	rest2, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", "tok-alice", nil)
	if len(asList(rest2["events"])) != 1 {
		t.Fatalf("repeat pull changed entries: %v", rest2)
	}
	recv.expectNoNotify(t, 100*time.Millisecond)
	oldPath, status := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?session_id="+sessionID, "tok-alice", nil)
	if status != 200 || len(asList(oldPath["events"])) != 0 || toFloat(oldPath["latest_seq"]) != 0 {
		t.Fatalf("session pull must stay isolated from callback inbox: %d %v", status, oldPath)
	}
	triggerTaskTerminal(stub, "alice", "it-ops", "task-pull-2", "S1")
	rec2 := recv.waitNotify(t, 3*time.Second)
	if rec2.Seq != "2" || rec2.DeliveryID == rec.DeliveryID {
		t.Fatalf("second notification unexpected: %+v", rec2)
	}
	rest3, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=1", "tok-alice", nil)
	evs3 := asList(rest3["events"])
	if len(evs3) != 1 {
		t.Fatalf("pull from cursor 1 unexpected: %v", rest3)
	}
	ev3, _ := evs3[0].(map[string]any)
	if ev3["seq"] != float64(2) {
		t.Fatalf("pull from cursor returned wrong seq: %v", ev3)
	}
	rawSendEnv(t, conn, northbound.TypeSubscriptionPull, "pull-ws-2", map[string]any{"callback_id": cbID, "since_seq": 1})
	wsPull2 := wsWaitType(t, conn, 3*time.Second, northbound.TypeSubscriptionRes, nil)
	if len(asList(wsPull2["events"])) != 1 {
		t.Fatalf("ws pull since 1 unexpected: %v", wsPull2)
	}
}
