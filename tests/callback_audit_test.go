package tests

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/hub"
	"agentos/northbound"
)

func TestCallbackAuditOutboxMode(t *testing.T) {
	recv := newCallbackReceiver(t)
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	conn, cbID := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-outbox", []string{"task.terminal"}, []string{"tasks"}, nil)
	defer conn.Close()
	env.au.SetFailureMode(audit.FailureOutbox)
	env.au.SetFailHook(func(rec audit.Record) error {
		if rec.EventType == audit.TypeCallback {
			return errors.New("audit backend down")
		}
		return nil
	})
	triggerTaskTerminal(stub, "alice", "it-ops", "task-outbox", "S1")
	rec := recv.waitNotify(t, 3*time.Second)
	if !rec.SigValid {
		t.Fatal("delivery signature invalid in outbox mode")
	}
	waitUntil(t, 3*time.Second, "delivery recorded despite outbox", func() bool {
		body, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", "tok-alice", nil)
		evs := asList(body["events"])
		if len(evs) != 1 {
			return false
		}
		m, _ := evs[0].(map[string]any)
		return m["delivery_state"] == "delivered"
	})
	if env.au.PendingOutbox() == 0 {
		t.Fatal("outbox must hold failed callback audit record")
	}
	env.au.SetFailHook(nil)
	if n, err := env.au.FlushOutbox(); err != nil || n == 0 {
		t.Fatalf("outbox flush failed: n=%d err=%v", n, err)
	}
	if env.au.PendingOutbox() != 0 {
		t.Fatalf("outbox pending=%d after flush", env.au.PendingOutbox())
	}
	verify, verr := env.au.Verify()
	if verr != nil || !verify.Valid {
		t.Fatalf("audit chain invalid after outbox flush: %+v err=%v", verify, verr)
	}
	if !hasDecision(callbackAuditDecisions(env.au), "delivered") {
		t.Fatal("delivered audit missing after flush")
	}
}

func TestCallbackAuditBlockModeStopsDelivery(t *testing.T) {
	recv := newCallbackReceiver(t)
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	conn, cbID := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-block", []string{"task.terminal"}, []string{"tasks"}, nil)
	defer conn.Close()
	env.au.SetFailureMode(audit.FailureBlock)
	blockErr := errors.New("audit down")
	env.au.SetFailHook(func(rec audit.Record) error {
		if rec.EventType == audit.TypeCallback {
			return blockErr
		}
		return nil
	})
	triggerTaskTerminal(stub, "alice", "it-ops", "task-block", "S1")
	rec := recv.waitNotify(t, 3*time.Second)
	if !rec.SigValid {
		t.Fatal("signature invalid")
	}
	info := waitCallbackState(t, base, tlsCfg, "tok-alice", cbID, hub.CallbackStateDegraded, 3*time.Second)
	if info["last_error_class"] != "audit_unavailable" {
		t.Fatalf("degraded reason=%v want audit_unavailable", info["last_error_class"])
	}
	body, _ := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+cbID+"&since_seq=0", "tok-alice", nil)
	evs := asList(body["events"])
	evm, _ := evs[0].(map[string]any)
	if evm["delivery_state"] != "dead_letter" {
		t.Fatalf("blocked audit delivery must be dead_letter: %v", evm)
	}
	env.au.SetFailHook(nil)
	decl := callbackTestDecl(recv.hookURL(), []string{"task.terminal"}, []string{"tasks"}, nil)
	conn2, welcome2 := wsHelloCallback(t, base, tlsCfg, "tok-alice", "cb-block", &decl, fullCaps())
	defer conn2.Close()
	cbw := callbackWelcomeOf(welcome2)
	if cbw["state"] != hub.CallbackStateChallengePending {
		t.Fatalf("re-hello after audit block degrade=%v", cbw)
	}
	recv.waitChallenge(t, 3*time.Second)
	wsWaitType(t, conn2, 3*time.Second, northbound.TypeCallbackStatus, func(p map[string]any) bool {
		return strAny(p["callback_id"]) == cbID && strAny(p["state"]) == hub.CallbackStateActive
	})
	if findAuditDetail(env, t, "recovered", nil) == nil {
		t.Fatalf("recovered audit missing after audit recovery: %v", callbackAuditDecisions(env.au))
	}
	verify, verr := env.au.Verify()
	if verr != nil || !verify.Valid {
		t.Fatalf("audit chain invalid: %+v err=%v", verify, verr)
	}
}

func TestCallbackAuditDetailSchemaNoSecrets(t *testing.T) {
	recv := newCallbackReceiver(t)
	recv.setNotifyStatusFn(func(n int, rec cbReceived) int {
		if n == 1 {
			return 400
		}
		return 200
	})
	env, stub, tlsCfg, base := setupCallbackHub(t, recv, nil)
	stub.registerToken("tok-alice", hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"})
	conn, cbID := registerActiveCallback(t, recv, base, tlsCfg, "tok-alice", "cb-schema", []string{"task.terminal"}, []string{"tasks"}, nil)
	defer conn.Close()
	triggerTaskTerminal(stub, "alice", "it-ops", "task-schema", "S1")
	recv.waitNotify(t, 3*time.Second)
	waitAuditDecision(t, env, "dead_letter", 1, 3*time.Second)
	restCall(t, base, tlsCfg, http.MethodDelete, "/hub/v1/callbacks/"+cbID, "tok-alice", nil)

	details := callbackAuditDetails(t, env.au)
	if len(details) < 4 {
		t.Fatalf("expected several callback audits, got %v", callbackAuditDecisions(env.au))
	}
	required := map[string][]string{
		"subscribed":          {"callback_id", "client_id", "host", "path_sha256", "types", "topics", "state", "changed", "correlation_id"},
		"challenge_sent":      {"callback_id", "challenge_id", "attempt", "outcome", "elapsed_ms"},
		"challenge_succeeded": {"callback_id", "challenge_id", "attempt", "outcome", "elapsed_ms"},
		"dead_letter":         {"callback_id", "delivery_id", "seq", "notification_type", "topic", "attempt", "host", "outcome", "elapsed_ms"},
		"revoked":             {"callback_id", "previous_state", "state", "reason", "dead_letter_count", "queue_depth"},
	}
	seen := map[string]bool{}
	for _, d := range details {
		dec, _ := d["_decision"].(string)
		seen[dec] = true
		keys, ok := required[dec]
		if !ok {
			continue
		}
		for _, k := range keys {
			if _, present := d[k]; !present {
				t.Fatalf("audit %s missing field %q: %v", dec, k, d)
			}
		}
	}
	for dec := range required {
		if !seen[dec] {
			t.Fatalf("missing audit decision %s: %v", dec, callbackAuditDecisions(env.au))
		}
	}
	for _, rec := range callbackAuditRecords(env.au) {
		bad := []string{cbTestBearer, cbTestSecretB64(), "/hooks/dubhe", "task-schema", "TICKET-"}
		for _, needle := range bad {
			if strings.Contains(rec.Detail, needle) {
				t.Fatalf("callback audit detail leaked %q: %s", needle, rec.Detail)
			}
		}
		if rec.EventType != audit.TypeCallback {
			t.Fatalf("unexpected event type in callback records: %s", rec.EventType)
		}
	}
	verify, verr := env.au.Verify()
	if verr != nil || !verify.Valid {
		t.Fatalf("audit chain invalid: %+v err=%v", verify, verr)
	}
}
