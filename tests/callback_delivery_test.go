package tests

import (
	"crypto/tls"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentos/core/hub"
	"agentos/northbound"
)

func registerActiveCallback(t *testing.T, recv *cbReceiver, base string, tlsCfg *tls.Config, token, clientID string, types, topics []string, filters map[string]any) (*northbound.WSConn, string) {
	t.Helper()
	decl := callbackTestDecl(recv.hookURL(), types, topics, filters)
	conn, callbackID, _ := registerCallbackFlow(t, recv, base, tlsCfg, token, clientID, decl)
	return conn, callbackID
}

func waitAuditDecision(t *testing.T, env *cbTestEnv, want string, minCount int, timeout time.Duration) {
	t.Helper()
	waitUntil(t, timeout, "audit decision "+want, func() bool {
		return countDecision(callbackAuditDecisions(env.au), want) >= minCount
	})
}

func notifyPayloadOf(t *testing.T, rec cbReceived) map[string]any {
	t.Helper()
	p, _ := rec.JSON["payload"].(map[string]any)
	if p == nil {
		t.Fatalf("notification payload missing: %v", rec.JSON)
	}
	return p
}

func findAuditDetail(env *cbTestEnv, t *testing.T, decision string, pred func(map[string]any) bool) map[string]any {
	t.Helper()
	for _, d := range callbackAuditDetails(t, env.au) {
		if d["_decision"] == decision && (pred == nil || pred(d)) {
			return d
		}
	}
	return nil
}

func TestCallbackDeliveryVerifyPullAndAudit(t *testing.T) {
	recv := newCallbackReceiver(t)
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	stub.registerToken("tok-bob", hub.Identity{Subject: "bob", DeptID: "it-ops", Roles: []string{"approver"}, MaxSensitivity: "S1"})
	aliceConn, aliceCB := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-alice", []string{"event", "task.terminal", "approval.request"}, []string{"tasks", "approvals"}, nil)
	defer aliceConn.Close()
	challengeCount, _ := recv.counts()

	triggerTaskTerminal(stub, "alice", "it-ops", "task-1", "S1")
	rec := recv.waitNotify(t, 3*time.Second)
	if rec.Path != "/hooks/dubhe" || !rec.SigValid || rec.Bearer != cbTestBearer {
		t.Fatalf("notification transport unexpected: path=%s sig=%v bearer=%q", rec.Path, rec.SigValid, rec.Bearer)
	}
	if rec.CallbackID != aliceCB || rec.DeliveryID != "dlv-"+rec.DeliveryID[4:] || !strings.HasPrefix(rec.DeliveryID, "dlv-") {
		t.Fatalf("delivery headers unexpected: %+v", rec)
	}
	if rec.NotificationType != "task.terminal" || rec.Seq != "1" || rec.Attempt != "1" {
		t.Fatalf("notification headers unexpected: %+v", rec)
	}
	tsVal, _ := rec.JSON["ts_ms"].(float64)
	if rec.Timestamp != fmt.Sprintf("%d", int64(tsVal)) || rec.Headers.Get("X-Dubhe-Timestamp") != rec.Timestamp {
		t.Fatalf("timestamp mismatch header=%q body=%v", rec.Timestamp, rec.JSON["ts_ms"])
	}
	if rec.JSON["v"] != "callback.v1" || rec.JSON["kind"] != "notification" || rec.JSON["callback_id"] != aliceCB {
		t.Fatalf("notification envelope unexpected: %v", rec.JSON)
	}
	if rec.JSON["delivery_id"] != rec.DeliveryID || rec.JSON["notification_type"] != "task.terminal" || rec.JSON["topic"] != "tasks" {
		t.Fatalf("notification envelope fields unexpected: %v", rec.JSON)
	}
	sender, _ := rec.JSON["sender"].(map[string]any)
	if sender == nil || sender["core_id"] != "hub-a" || rec.JSON["sensitivity"] != "S1" {
		t.Fatalf("sender/sensitivity unexpected: %v", rec.JSON)
	}
	payload := notifyPayloadOf(t, rec)
	if payload["task_id"] != "task-1" || payload["state"] != "succeeded" || payload["terminal"] != true || payload["summary"] != "done" {
		t.Fatalf("task.terminal payload unexpected: %v", payload)
	}
	if payload["manifest_id"] != "mf-1" || payload["manifest_hash"] != "sha256:mf1" {
		t.Fatalf("manifest fields missing: %v", payload)
	}
	if _, ok := payload["steps"]; ok {
		t.Fatalf("task.terminal payload must not include raw steps: %v", payload)
	}
	if strings.Contains(string(rec.Body), "secret_arg") || strings.Contains(string(rec.Body), "steps") {
		t.Fatalf("notification body leaked raw args/steps: %s", string(rec.Body))
	}

	waitAuditDecision(t, env, "delivered", 1, 3*time.Second)
	waitPullState(t, base, tlsCfg, "tok-alice", aliceCB, 1, "delivered", 3*time.Second)
	detail := findAuditDetail(env, t, "delivered", func(d map[string]any) bool { return d["seq"] == float64(1) })
	if detail == nil {
		t.Fatal("delivered audit detail missing")
	}
	for _, key := range []string{"callback_id", "delivery_id", "seq", "notification_type", "topic", "attempt", "host", "http_status", "outcome", "elapsed_ms"} {
		if _, ok := detail[key]; !ok {
			t.Fatalf("delivery audit detail missing %q: %v", key, detail)
		}
	}
	if detail["host"] != "127.0.0.1" || detail["outcome"] != "delivered" || detail["http_status"] != float64(200) {
		t.Fatalf("delivery audit detail unexpected: %v", detail)
	}
	rawDetail := asJSON(detail)
	if strings.Contains(rawDetail, cbTestBearer) || strings.Contains(rawDetail, cbTestSecretB64()) || strings.Contains(rawDetail, "task-1") || strings.Contains(rawDetail, "/hooks") {
		t.Fatalf("delivery audit leaked sensitive data: %s", rawDetail)
	}

	pullResp, status := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+aliceCB+"&since_seq=0&limit=50", "tok-alice", nil)
	if status != 200 {
		t.Fatalf("callback pull status=%d body=%v", status, pullResp)
	}
	events := asList(pullResp["events"])
	if len(events) != 1 || pullResp["callback_id"] != aliceCB || pullResp["latest_seq"] != float64(1) || pullResp["next_seq"] != float64(1) {
		t.Fatalf("callback pull page unexpected: %v", pullResp)
	}
	ev, _ := events[0].(map[string]any)
	if ev["seq"] != float64(1) || ev["notification_type"] != "task.terminal" || ev["delivery_id"] != rec.DeliveryID || ev["delivery_state"] != "delivered" {
		t.Fatalf("pulled entry unexpected: %v", ev)
	}
	evPayload, _ := ev["payload"].(map[string]any)
	if evPayload["task_id"] != "task-1" {
		t.Fatalf("pulled payload unexpected: %v", evPayload)
	}
	pullAgain, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+aliceCB+"&since_seq=0&limit=50", "tok-alice", nil)
	if len(asList(pullAgain["events"])) != 1 {
		t.Fatalf("repeat pull changed result: %v", pullAgain)
	}
	pullAfter, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+aliceCB+"&since_seq=1", "tok-alice", nil)
	if len(asList(pullAfter["events"])) != 0 || pullAfter["next_seq"] != float64(1) || pullAfter["latest_seq"] != float64(1) {
		t.Fatalf("pull after cursor unexpected: %v", pullAfter)
	}
	_, status = restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+aliceCB, "tok-bob", nil)
	if status != http.StatusForbidden {
		t.Fatalf("cross-subject pull status=%d want 403", status)
	}
	_, status = restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id=cb-missing", "tok-alice", nil)
	if status != http.StatusNotFound {
		t.Fatalf("missing callback pull status=%d want 404", status)
	}
	_, status = restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+aliceCB+"&limit=999", "tok-alice", nil)
	if status != http.StatusBadRequest {
		t.Fatalf("invalid limit status=%d want 400", status)
	}
	recv.expectNoNotify(t, 80*time.Millisecond)

	stub.AppendEvent("tasks", "S1", "alice", "it-ops", "task-1", "", map[string]any{
		"task_id": "task-1", "state": "running", "status": "running", "terminal": false, "summary": "partial",
		"steps": []map[string]any{{"step_id": "s1", "status": "succeeded"}},
	})
	rec2 := recv.waitNotify(t, 3*time.Second)
	if rec2.NotificationType != "event" || rec2.Seq != "2" || rec2.Attempt != "1" || !rec2.SigValid {
		t.Fatalf("event notification unexpected: %+v", rec2)
	}
	p2 := notifyPayloadOf(t, rec2)
	if p2["task_id"] != "task-1" || p2["status"] != "running" {
		t.Fatalf("event payload unexpected: %v", p2)
	}

	bobConn, bobCB := registerActiveCallback(t, recv, base, tlsCfg, "tok-bob", "cb-bob", []string{"approval.request"}, []string{"approvals"}, nil)
	defer bobConn.Close()
	triggerApprovalPending(stub, "alice", "it-ops", "task-1", "apr-1", "S1")
	rec3 := recv.waitNotify(t, 3*time.Second)
	if rec3.CallbackID != bobCB || rec3.NotificationType != "approval.request" || rec3.Seq != "1" {
		t.Fatalf("approval notification unexpected: %+v", rec3)
	}
	p3 := notifyPayloadOf(t, rec3)
	if p3["approval_id"] != "apr-1" || p3["status"] != "pending" || p3["tool_name"] != "svc.write_item" {
		t.Fatalf("approval payload unexpected: %v", p3)
	}
	body3 := string(rec3.Body)
	if strings.Contains(body3, "TICKET-SHOULD-NOT-LEAK") || strings.Contains(body3, "out_of_band_url") || strings.Contains(body3, "ticket") {
		t.Fatalf("approval callback payload leaked ticket/oob: %s", body3)
	}
	recv.expectNoNotify(t, 60*time.Millisecond)

	stub.AppendEvent("approvals", "S2", "alice", "it-ops", "task-1", "apr-2", map[string]any{
		"approval_id": "apr-2", "task_id": "task-1", "status": "pending", "tool_name": "svc.write_item", "requester": "alice",
	})
	triggerTaskTerminal(stub, "alice", "it-ops", "task-2", "S2")
	recv.expectNoNotify(t, 120*time.Millisecond)

	verify, verr := env.au.Verify()
	if verr != nil || !verify.Valid {
		t.Fatalf("audit chain invalid: %+v err=%v", verify, verr)
	}
	if ch, _ := recv.counts(); ch != challengeCount+1 {
		t.Fatalf("challenge count unexpected: got %d want %d", ch, challengeCount+1)
	}
	pullFinal, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+aliceCB+"&since_seq=0", "tok-alice", nil)
	if len(asList(pullFinal["events"])) != 2 {
		t.Fatalf("alice pull should contain 2 entries: %v", pullFinal)
	}
}

func TestCallbackDeliveryRetriesSameDeliveryID(t *testing.T) {
	recv := newCallbackReceiver(t)
	recv.setNotifyStatusFn(func(n int, rec cbReceived) int {
		if n <= 2 {
			return 500
		}
		return 200
	})
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	conn, cbID := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-retry", []string{"task.terminal"}, []string{"tasks"}, nil)
	defer conn.Close()
	triggerTaskTerminal(stub, "alice", "it-ops", "task-retry", "S1")
	var recs []cbReceived
	for i := 0; i < 3; i++ {
		recs = append(recs, recv.waitNotify(t, 3*time.Second))
	}
	if recs[0].DeliveryID != recs[1].DeliveryID || recs[1].DeliveryID != recs[2].DeliveryID {
		t.Fatalf("delivery_id changed across retries: %v %v %v", recs[0].DeliveryID, recs[1].DeliveryID, recs[2].DeliveryID)
	}
	if recs[0].Seq != "1" || recs[1].Seq != "1" || recs[2].Seq != "1" {
		t.Fatalf("seq changed across retries: %v %v %v", recs[0].Seq, recs[1].Seq, recs[2].Seq)
	}
	if recs[0].Attempt != "1" || recs[1].Attempt != "2" || recs[2].Attempt != "3" {
		t.Fatalf("attempts unexpected: %v %v %v", recs[0].Attempt, recs[1].Attempt, recs[2].Attempt)
	}
	ts0, _ := recs[0].JSON["ts_ms"].(float64)
	ts1, _ := recs[1].JSON["ts_ms"].(float64)
	ts2, _ := recs[2].JSON["ts_ms"].(float64)
	if ts1 < ts0 || ts2 < ts1 || ts1 == ts0 {
		t.Fatalf("retry timestamps must refresh: %v %v %v", ts0, ts1, ts2)
	}
	if !recs[0].SigValid || !recs[1].SigValid || !recs[2].SigValid {
		t.Fatal("retry signature invalid")
	}
	waitAuditDecision(t, env, "delivered", 1, 3*time.Second)
	waitPullState(t, base, tlsCfg, "tok-alice", cbID, 1, "delivered", 3*time.Second)
	decisions := callbackAuditDecisions(env.au)
	if countDecision(decisions, "retry") != 2 || countDecision(decisions, "delivered") != 1 {
		t.Fatalf("audit decisions unexpected: %v", decisions)
	}
	retryDetail := findAuditDetail(env, t, "retry", func(d map[string]any) bool { return d["attempt"] == float64(2) })
	if retryDetail == nil || retryDetail["http_status"] != float64(500) || retryDetail["outcome"] != "retry" {
		t.Fatalf("retry audit detail unexpected: %v", retryDetail)
	}
	resp, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", "tok-alice", nil)
	evs := asList(resp["events"])
	if len(evs) != 1 {
		t.Fatalf("pull events=%v", evs)
	}
	evm, _ := evs[0].(map[string]any)
	if evm["delivery_state"] != "delivered" || evm["attempts"] != float64(3) {
		t.Fatalf("pulled state unexpected: %v", evm)
	}
}

func TestCallbackDeliveryNonRetryableAndUnauthorizedDegrade(t *testing.T) {
	recv := newCallbackReceiver(t)
	recv.setNotifyStatusFn(func(n int, rec cbReceived) int {
		if n == 1 {
			return 400
		}
		return 401
	})
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	conn, cbID := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-401", []string{"task.terminal"}, []string{"tasks"}, nil)
	defer conn.Close()
	triggerTaskTerminal(stub, "alice", "it-ops", "task-400", "S1")
	rec1 := recv.waitNotify(t, 3*time.Second)
	if rec1.Attempt != "1" {
		t.Fatalf("non-retryable item was retried: %+v", rec1)
	}
	waitAuditDecision(t, env, "dead_letter", 1, 3*time.Second)
	waitPullState(t, base, tlsCfg, "tok-alice", cbID, 1, "dead_letter", 3*time.Second)
	recv.expectNoNotify(t, 100*time.Millisecond)
	state, info := callbackState(t, base, tlsCfg, "tok-alice", cbID)
	if state != hub.CallbackStateActive || info["dead_letter_count"] != float64(1) {
		t.Fatalf("state after 400 unexpected: state=%s info=%v", state, info)
	}
	resp, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", "tok-alice", nil)
	evs := asList(resp["events"])
	if len(evs) != 1 {
		t.Fatalf("dead letter must stay readable by pull: %v", resp)
	}
	evm, _ := evs[0].(map[string]any)
	if evm["delivery_state"] != "dead_letter" {
		t.Fatalf("dead letter pull state=%v", evm["delivery_state"])
	}

	triggerTaskTerminal(stub, "alice", "it-ops", "task-401", "S1")
	rec2 := recv.waitNotify(t, 3*time.Second)
	if rec2.Seq != "2" || rec2.Attempt != "1" {
		t.Fatalf("second item unexpected: %+v", rec2)
	}
	waitCallbackState(t, base, tlsCfg, "tok-alice", cbID, hub.CallbackStateDegraded, 3*time.Second)
	waitAuditDecision(t, env, "degraded", 1, 3*time.Second)
	dd := findAuditDetail(env, t, "degraded", func(d map[string]any) bool { return d["reason"] == "unauthorized" })
	if dd == nil {
		t.Fatalf("degraded audit missing: %v", callbackAuditDecisions(env.au))
	}
	recv.expectNoNotify(t, 100*time.Millisecond)
	triggerTaskTerminal(stub, "alice", "it-ops", "task-degraded", "S1")
	recv.expectNoNotify(t, 120*time.Millisecond)

	decl := callbackTestDecl(recv.hookURL(), []string{"task.terminal"}, []string{"tasks"}, nil)
	conn2, welcome2 := wsHelloCallback(t, base, tlsCfg, "tok-alice", "cb-401", &decl, fullCaps())
	defer conn2.Close()
	cbw2 := callbackWelcomeOf(welcome2)
	if cbw2["state"] != hub.CallbackStateChallengePending {
		t.Fatalf("degraded re-hello must rechallenge: %v", cbw2)
	}
	recv.waitChallenge(t, 3*time.Second)
	wsWaitType(t, conn2, 3*time.Second, northbound.TypeCallbackStatus, func(p map[string]any) bool {
		return strAny(p["callback_id"]) == cbID && strAny(p["state"]) == hub.CallbackStateActive
	})
	if findAuditDetail(env, t, "recovered", nil) == nil {
		t.Fatalf("recovered audit missing: %v", callbackAuditDecisions(env.au))
	}
	triggerTaskTerminal(stub, "alice", "it-ops", "task-after-recover", "S1")
	rec3 := recv.waitNotify(t, 3*time.Second)
	if rec3.Seq != "3" || rec3.NotificationType != "task.terminal" {
		t.Fatalf("post-recovery notification unexpected: %+v", rec3)
	}
	if recs := callbackAuditRecords(env.au); len(recs) == 0 {
		t.Fatal("no callback audit records")
	}
}

func TestCallbackDeliveryDeadLetterThresholdDegrades(t *testing.T) {
	recv := newCallbackReceiver(t)
	recv.setNotifyStatusFn(func(n int, rec cbReceived) int { return 400 })
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	conn, cbID := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-thresh", []string{"task.terminal"}, []string{"tasks"}, nil)
	defer conn.Close()
	triggerTaskTerminal(stub, "alice", "it-ops", "task-d1", "S1")
	recv.waitNotify(t, 3*time.Second)
	triggerTaskTerminal(stub, "alice", "it-ops", "task-d2", "S1")
	recv.waitNotify(t, 3*time.Second)
	triggerTaskTerminal(stub, "alice", "it-ops", "task-d3", "S1")
	recv.waitNotify(t, 3*time.Second)
	waitCallbackState(t, base, tlsCfg, "tok-alice", cbID, hub.CallbackStateDegraded, 3*time.Second)
	waitAuditDecision(t, env, "degraded", 1, 3*time.Second)
	dd := findAuditDetail(env, t, "degraded", func(d map[string]any) bool { return d["reason"] == "dead_letter_threshold" })
	if dd == nil {
		t.Fatalf("threshold degraded audit missing: %v", callbackAuditDetails(t, env.au))
	}
	if dd["dead_letter_count"] != float64(3) {
		t.Fatalf("degraded detail dead_letter_count=%v", dd["dead_letter_count"])
	}
	triggerTaskTerminal(stub, "alice", "it-ops", "task-d4", "S1")
	recv.expectNoNotify(t, 120*time.Millisecond)
	recv2, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", "tok-alice", nil)
	if len(asList(recv2["events"])) != 3 {
		t.Fatalf("degraded pull should still have 3 items: %v", recv2)
	}
}

func TestCallbackDeliveryMaxAttemptsDeadLetter(t *testing.T) {
	recv := newCallbackReceiver(t)
	recv.setNotifyStatusFn(func(n int, rec cbReceived) int { return 500 })
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	conn, cbID := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-max", []string{"task.terminal"}, []string{"tasks"}, nil)
	defer conn.Close()
	triggerTaskTerminal(stub, "alice", "it-ops", "task-max", "S1")
	var recs []cbReceived
	for i := 0; i < 3; i++ {
		recs = append(recs, recv.waitNotify(t, 3*time.Second))
	}
	if recs[2].Attempt != "3" || recs[0].DeliveryID != recs[2].DeliveryID {
		t.Fatalf("max attempts sequence unexpected: %+v", recs)
	}
	waitAuditDecision(t, env, "dead_letter", 1, 3*time.Second)
	waitPullState(t, base, tlsCfg, "tok-alice", cbID, 1, "dead_letter", 3*time.Second)
	recv.expectNoNotify(t, 120*time.Millisecond)
	decisions := callbackAuditDecisions(env.au)
	if countDecision(decisions, "retry") != 2 || countDecision(decisions, "dead_letter") != 1 {
		t.Fatalf("audit decisions unexpected: %v", decisions)
	}
	state, info := callbackState(t, base, tlsCfg, "tok-alice", cbID)
	if state != hub.CallbackStateActive || info["dead_letter_count"] != float64(1) {
		t.Fatalf("state after max attempts unexpected: state=%s info=%v", state, info)
	}
	resp, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", "tok-alice", nil)
	evs := asList(resp["events"])
	evm, _ := evs[0].(map[string]any)
	if evm["delivery_state"] != "dead_letter" || evm["attempts"] != float64(3) {
		t.Fatalf("dead letter pull state unexpected: %v", evm)
	}
}

func TestCallbackDeliveryRetryAfterCappedBehaviour(t *testing.T) {
	recv := newCallbackReceiver(t)
	recv.setNotifyStatusFn(func(n int, rec cbReceived) int {
		if n == 1 {
			return 429
		}
		return 200
	})
	recv.setRetryAfter("1")
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	conn, _ := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-ra", []string{"task.terminal"}, []string{"tasks"}, nil)
	defer conn.Close()
	triggerTaskTerminal(stub, "alice", "it-ops", "task-ra", "S1")
	first := recv.waitNotify(t, 3*time.Second)
	second := recv.waitNotify(t, 3*time.Second)
	if second.Attempt != "2" || !second.SigValid {
		t.Fatalf("retry-after retry unexpected: %+v", second)
	}
	if second.ReceivedAt.Sub(first.ReceivedAt) < 35*time.Millisecond {
		t.Fatalf("retry-after wait too short: %v", second.ReceivedAt.Sub(first.ReceivedAt))
	}
	dd := findAuditDetail(env, t, "retry", func(d map[string]any) bool { return d["http_status"] == float64(429) })
	if dd == nil || dd["outcome"] != "retry" {
		t.Fatalf("429 retry audit missing: %v", callbackAuditDecisions(env.au))
	}
}
