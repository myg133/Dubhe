package tests

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentos/core/hub"
	"agentos/northbound"
)

func seedStubTokens(stub *stubBackend) map[string]hub.Identity {
	idents := map[string]hub.Identity{
		"alice-token": {
			Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"},
			Scope: []string{"svc.read", "svc.write"}, MaxSensitivity: "S1", JTI: "jti-alice",
			ActChain: []string{"alice", "agentos-core"},
		},
		"bob-token": {
			Subject: "bob", DeptID: "it-ops", Roles: []string{"approver"},
			Scope: []string{"svc.read", "svc.write"}, MaxSensitivity: "S2", JTI: "jti-bob",
			ActChain: []string{"bob", "agentos-core"},
		},
		"carol-token": {
			Subject: "carol", DeptID: "other-dept", Roles: []string{"viewer"},
			Scope: []string{"svc.read"}, MaxSensitivity: "S1", JTI: "jti-carol",
			ActChain: []string{"carol", "agentos-core"},
		},
		"ops-token": {
			Subject: "ops", DeptID: "it-ops", Roles: []string{"platform_ops", "oncall"},
			Scope: []string{"*"}, MaxSensitivity: "S3", JTI: "jti-ops",
			ActChain: []string{"ops", "agentos-core"},
		},
		"owner-token": {
			Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner", "oncall"},
			Scope: []string{"*"}, MaxSensitivity: "S3", JTI: "jti-owner",
			ActChain: []string{"owner", "agentos-core"},
		},
		"low-token": {
			Subject: "low", DeptID: "other-dept", Roles: []string{"viewer"},
			Scope: []string{"svc.read"}, MaxSensitivity: "S0", JTI: "jti-low",
			ActChain: []string{"low", "agentos-core"},
		},
	}
	for tok, ident := range idents {
		stub.registerToken(tok, ident)
	}
	return idents
}

func TestMS06ProtocolConformance(t *testing.T) {
	_, _, stub, tlsCfg, base := newTestHubServer(t, nil)
	seedStubTokens(stub)

	t.Run("healthz_and_agent_card", func(t *testing.T) {
		resp, status := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/healthz", "", nil)
		if status != 200 || resp["status"] != "ok" || resp["protocol"] != "hub.v1" {
			t.Fatalf("healthz unexpected: %d %v", status, resp)
		}
		card, status := restCall(t, base, tlsCfg, http.MethodGet, "/.well-known/agent-card.json", "", nil)
		if status != 200 || card["name"] == "" || card["url"] == "" {
			t.Fatalf("agent card unexpected: %d %v", status, card)
		}
		caps, _ := card["capabilities"].(map[string]any)
		if caps == nil || caps["streaming"] != true {
			t.Fatalf("agent card capabilities unexpected: %v", card["capabilities"])
		}
		endpoints, _ := card["endpoints"].(map[string]any)
		if endpoints == nil || endpoints["websocket"] != "/hub/v1/ws" {
			t.Fatalf("agent card endpoints unexpected: %v", card["endpoints"])
		}
	})

	t.Run("first_frame_must_be_hello", func(t *testing.T) {
		conn := rawWSCall(t, base, tlsCfg, "")
		rawSendEnv(t, conn, "intent.submit", "req-1", map[string]any{"text": "x", "idempotency_key": "k"})
		env := rawReadEnv(t, conn, 3*time.Second)
		if env["type"] != "error" {
			t.Fatalf("expected error envelope, got %v", env)
		}
		payload, _ := env["payload"].(map[string]any)
		if payload["code"] != hub.CodeAuthInvalid || payload["http_status"] != float64(401) {
			t.Fatalf("expected 401 ERR_CN_AUTH_INVALID, got %v", payload)
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.ReadText(); err == nil {
			t.Fatalf("connection should close after non-hello first frame")
		}
	})

	t.Run("hello_validation_and_bad_token", func(t *testing.T) {
		if _, err := dialTestClient(t, base, tlsCfg, "bad-token", fullCaps()); err == nil {
			t.Fatalf("invalid token must be rejected")
		} else {
			var herr *hub.HubError
			if !errors.As(err, &herr) || herr.Code != hub.CodeAuthInvalid || herr.Status != 401 {
				t.Fatalf("expected ERR_CN_AUTH_INVALID 401, got %v", err)
			}
		}
		conn := rawWSCall(t, base, tlsCfg, "")
		rawSendEnv(t, conn, "client.hello", "hello-bad", map[string]any{"client_type": "web", "idp_token": "alice-token"})
		env := rawReadEnv(t, conn, 3*time.Second)
		payload, _ := env["payload"].(map[string]any)
		if payload["code"] != hub.CodeUnsupportedType || payload["http_status"] != float64(400) {
			t.Fatalf("missing client_id must be 400, got %v", payload)
		}
		conn2 := rawWSCall(t, base, tlsCfg, "")
		rawSendEnv(t, conn2, "client.hello", "hello-bad2", map[string]any{"client_id": "c", "client_type": "unknown", "idp_token": "alice-token"})
		env2 := rawReadEnv(t, conn2, 3*time.Second)
		payload2, _ := env2["payload"].(map[string]any)
		if payload2["code"] != hub.CodeUnsupportedType {
			t.Fatalf("invalid client_type must be 400, got %v", payload2)
		}
	})

	t.Run("capability_negotiation_default_lowest", func(t *testing.T) {
		client := mustDialClient(t, base, tlsCfg, "alice-token", nil)
		w := client.Welcome
		if w.Capabilities.Streaming || w.Capabilities.ApprovalUI || w.Capabilities.RichMedia || w.Capabilities.Push {
			t.Fatalf("missing capability declaration must default to lowest: %+v", w.Capabilities)
		}
		if !w.Capabilities.Async || w.Capabilities.MaxMessageBytes != 4096 {
			t.Fatalf("async default must be true and max bytes clamped: %+v", w.Capabilities)
		}
		if len(w.Degradations) != 4 {
			t.Fatalf("expected 4 degradations, got %+v", w.Degradations)
		}
		wantCaps := map[string]bool{"approval_mode": false, "streaming_mode": false, "media_mode": false, "push_mode": false}
		for _, d := range w.Degradations {
			if _, ok := wantCaps[d.Capability]; !ok {
				t.Fatalf("unexpected degradation capability %q", d.Capability)
			}
			wantCaps[d.Capability] = true
			if d.From == "" || d.To == "" || d.Reason == "" {
				t.Fatalf("degradation missing fields: %+v", d)
			}
		}
		for capName, seen := range wantCaps {
			if !seen {
				t.Fatalf("missing degradation for %s", capName)
			}
			if findStubDegradations(stub.degradationList(), capName) == nil {
				t.Fatalf("degradation audit not written for %s", capName)
			}
		}
		if w.Identity.Subject != "alice" || w.Identity.DeptID != "it-ops" || w.Identity.MaxSensitivity != "S1" {
			t.Fatalf("identity must be rebuilt from IdP token: %+v", w.Identity)
		}
		full := mustDialClient(t, base, tlsCfg, "alice-token", fullCaps())
		if len(full.Welcome.Degradations) != 0 || !full.Welcome.Capabilities.Streaming || !full.Welcome.Capabilities.Push {
			t.Fatalf("full capability client should not degrade: %+v", full.Welcome)
		}
	})

	t.Run("rest_auth_and_error_status_mapping", func(t *testing.T) {
		cases := []struct {
			name   string
			method string
			path   string
			token  string
			body   any
			status int
			code   string
		}{
			{"missing token 401", http.MethodGet, "/hub/v1/tasks", "", nil, 401, hub.CodeAuthInvalid},
			{"bad token 401", http.MethodGet, "/hub/v1/tasks", "nope", nil, 401, hub.CodeAuthInvalid},
			{"upload missing token 401", http.MethodPost, "/hub/v1/uploads", "", []byte(`{}`), 401, hub.CodeAuthInvalid},
			{"intent forbidden 403", http.MethodPost, "/hub/v1/intents", "alice-token", map[string]any{"text": "FAIL:FORBIDDEN", "idempotency_key": "f1"}, 403, hub.CodeForbidden},
			{"task missing 404", http.MethodGet, "/hub/v1/tasks/task-missing", "alice-token", nil, 404, hub.CodeTaskNotFound},
			{"approval missing 404", http.MethodGet, "/hub/v1/approvals/apr-missing", "alice-token", nil, 404, hub.CodeNotFound},
			{"unknown route 404", http.MethodGet, "/hub/v1/does-not-exist", "alice-token", nil, 404, hub.CodeNotFound},
			{"invalid json 400", http.MethodPost, "/hub/v1/intents", "alice-token", []byte(`{bad`), 400, hub.CodeUnsupportedType},
			{"rate limited 429", http.MethodPost, "/hub/v1/intents", "alice-token", map[string]any{"text": "FAIL:RATE", "idempotency_key": "f2"}, 429, hub.CodeRateLimited},
			{"unavailable 503", http.MethodPost, "/hub/v1/intents", "alice-token", map[string]any{"text": "FAIL:UNAVAILABLE", "idempotency_key": "f3"}, 503, hub.CodeStreamUnavailable},
			{"too large intent 413", http.MethodPost, "/hub/v1/intents", "alice-token", map[string]any{"text": strings.Repeat("x", 5000), "idempotency_key": "f4"}, 413, hub.CodePayloadTooLarge},
			{"resolve unknown forbidden 403", http.MethodPost, "/hub/v1/unknown/resolve", "alice-token", map[string]any{"task_id": "t", "run_id": "r", "step_id": "s", "resolution": "executed"}, 403, hub.CodeForbidden},
		}
		for _, tc := range cases {
			resp, status := restCall(t, base, tlsCfg, tc.method, tc.path, tc.token, tc.body)
			if status != tc.status || resp["code"] != tc.code || resp["error"] != tc.code {
				t.Fatalf("%s: got %d %v want %d %s", tc.name, status, resp, tc.status, tc.code)
			}
			if tc.status != 200 && resp["retryable"] == nil {
				t.Fatalf("%s: error body must include retryable: %v", tc.name, resp)
			}
			if tc.name == "rate limited 429" {
				if _, ok := resp["retry_after_ms"]; !ok {
					t.Fatalf("429 must include retry_after_ms: %v", resp)
				}
			}
		}
	})

	t.Run("intent_idempotency_and_attach_uploads", func(t *testing.T) {
		r1, s1 := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/intents", "alice-token", map[string]any{
			"text": "triage alert", "idempotency_key": "proto-rest-1",
		})
		if s1 != 200 || r1["task_id"] == "" {
			t.Fatalf("intent submit failed: %d %v", s1, r1)
		}
		taskID := r1["task_id"].(string)
		r2, s2 := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/intents", "alice-token", map[string]any{
			"text": "triage alert", "idempotency_key": "proto-rest-1",
		})
		if s2 != 200 || r2["task_id"] != taskID {
			t.Fatalf("same key same content must return same task: %d %v", s2, r2)
		}
		r3, s3 := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/intents", "alice-token", map[string]any{
			"text": "different text", "idempotency_key": "proto-rest-1",
		})
		if s3 != 409 || r3["code"] != hub.CodeIdempotencyConflict {
			t.Fatalf("same key different content must be 409: %d %v", s3, r3)
		}
		if _, s := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/intents", "alice-token", map[string]any{"text": "", "idempotency_key": "x"}); s != 400 {
			t.Fatalf("empty intent must be 400, got %d", s)
		}
		if _, s := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/intents", "alice-token", map[string]any{"text": "x"}); s != 400 {
			t.Fatalf("missing idempotency_key must be 400, got %d", s)
		}

		up, su := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/uploads", "alice-token", map[string]any{
			"name": "note.txt", "content_base64": base64.StdEncoding.EncodeToString([]byte("hello attachment")),
		})
		if su != 200 || up["attachment_ref"] == nil || up["digest"] == "" {
			t.Fatalf("upload failed: %d %v", su, up)
		}
		ref := up["attachment_ref"].(string)
		digest := up["digest"].(string)
		ri, si := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/intents", "alice-token", map[string]any{
			"text": "with attachment", "idempotency_key": "proto-att-1",
			"attachments": []map[string]any{{"ref": ref, "name": "note.txt", "digest": digest}},
		})
		if si != 200 || ri["task_id"] == nil {
			t.Fatalf("intent with valid attachment failed: %d %v", si, ri)
		}
		_, sb := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/intents", "alice-token", map[string]any{
			"text": "bad attachment", "idempotency_key": "proto-att-2",
			"attachments": []map[string]any{{"ref": "att-unknown"}},
		})
		if sb != 400 {
			t.Fatalf("unknown attachment ref must be 400, got %d", sb)
		}
		_, sm := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/intents", "alice-token", map[string]any{
			"text": "digest mismatch", "idempotency_key": "proto-att-3",
			"attachments": []map[string]any{{"ref": ref, "digest": "sha256:wrong"}},
		})
		if sm != 400 {
			t.Fatalf("attachment digest mismatch must be 400, got %d", sm)
		}
		_, sb64 := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/uploads", "alice-token", map[string]any{
			"name": "bad", "content_base64": "!!!notbase64",
		})
		if sb64 != 400 {
			t.Fatalf("bad base64 upload must be 400, got %d", sb64)
		}
		big := strings.Repeat("A", 700)
		_, sbig := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/uploads", "alice-token", []byte(big))
		if sbig != 413 {
			t.Fatalf("oversized upload must be 413, got %d", sbig)
		}
		if q, s := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/tasks/"+taskID, "alice-token", nil); s != 200 || q["task_id"] != taskID {
			t.Fatalf("query own task failed: %d %v", s, q)
		}
		if _, s := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/tasks/"+taskID, "carol-token", nil); s != 404 {
			t.Fatalf("cross-dept non-owner task query must be 404, got %d", s)
		}
	})

	t.Run("ws_message_types_pass_and_fail", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		alice := mustDialClient(t, base, tlsCfg, "alice-token", fullCaps())
		_, herr := alice.Request(ctx, "bogus.type", map[string]any{})
		if herr == nil || herr.Code != hub.CodeUnsupportedType || herr.Status != 400 {
			t.Fatalf("unknown message type must be 400 ERR_CN_UNSUPPORTED_TYPE, got %v", herr)
		}
		_, herr = alice.Request(ctx, northbound.TypeClientHello, map[string]any{"client_id": "x", "client_type": "web", "idp_token": "alice-token"})
		if herr == nil || herr.Code != hub.CodeUnsupportedType {
			t.Fatalf("duplicate hello must be 400, got %v", herr)
		}
		reply, herr := alice.Request(ctx, northbound.TypeIntentSubmit, map[string]any{"text": "ws intent", "idempotency_key": "ws-1"})
		if herr != nil || reply.Type != northbound.TypeTaskAccepted || reply.ReplyTo == "" {
			t.Fatalf("intent.submit reply unexpected: %+v %v", reply, herr)
		}
		accepted := map[string]any{}
		_ = json.Unmarshal(reply.Payload, &accepted)
		task1 := accepted["task_id"].(string)

		sr, herr := alice.SensoryInput(ctx, hub.SensoryInputRequest{Ref: task1, Kind: "selection", Data: map[string]any{"text": "yes"}})
		if herr != nil || sr.Status != "accepted" {
			t.Fatalf("sensory.input pass failed: %+v %v", sr, herr)
		}
		_, herr = alice.SensoryInput(ctx, hub.SensoryInputRequest{Ref: task1, Kind: "unknown_kind"})
		if herr == nil || herr.Code != hub.CodeUnsupportedType {
			t.Fatalf("sensory.input unknown kind must fail 400, got %v", herr)
		}
		_, herr = alice.SensoryInput(ctx, hub.SensoryInputRequest{Ref: "", Kind: "selection"})
		if herr == nil || herr.Code != hub.CodeUnsupportedType {
			t.Fatalf("sensory.input empty ref must fail 400, got %v", herr)
		}

		subID, herr := alice.SetSubscription(ctx, []string{"tasks", "approvals"}, nil)
		if herr != nil || subID == "" {
			t.Fatalf("subscription.set pass failed: %q %v", subID, herr)
		}
		subID2, herr := alice.SetSubscription(ctx, []string{"tasks", "approvals"}, nil)
		if herr != nil || subID2 != subID {
			t.Fatalf("subscription.set must be idempotent: %q vs %q err=%v", subID, subID2, herr)
		}
		if _, herr := alice.SetSubscription(ctx, []string{"not-a-topic"}, nil); herr == nil || herr.Code != hub.CodeUnsupportedType {
			t.Fatalf("unknown topic must fail 400, got %v", herr)
		}
		if _, herr := alice.SetSubscription(ctx, []string{}, nil); herr == nil || herr.Code != hub.CodeUnsupportedType {
			t.Fatalf("empty topics must fail 400, got %v", herr)
		}
		if _, herr := alice.SetSubscription(ctx, []string{"funnel"}, nil); herr != nil {
			t.Fatalf("second subscription failed: %v", herr)
		}
		if _, herr := alice.SetSubscription(ctx, []string{"audit"}, nil); herr == nil || herr.Code != hub.CodeSubscriptionLimit || herr.Status != 429 {
			t.Fatalf("third distinct subscription must fail 429 ERR_CN_SUBSCRIPTION_LIMIT, got %v", herr)
		}
		events, latest, herr := alice.Pull(ctx, 0)
		if herr != nil || latest < 0 || events == nil {
			t.Fatalf("subscription.pull pass failed: %v %v", events, herr)
		}
		_, herr = alice.Request(ctx, northbound.TypeSubscriptionPull, map[string]any{"since_seq": "not-an-int"})
		if herr == nil || herr.Code != hub.CodeUnsupportedType {
			t.Fatalf("subscription.pull bad payload must fail 400, got %v", herr)
		}

		bob := mustDialClient(t, base, tlsCfg, "bob-token", fullCaps())
		apps, status := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/approvals?status=pending", "bob-token", nil)
		if status != 200 {
			t.Fatalf("list approvals failed: %d %v", status, apps)
		}
		var approvalID, argsDigest string
		for _, it := range asList(apps["approvals"]) {
			am := asMap(it)
			if asStr(am["task_id"]) == task1 {
				approvalID = asStr(am["approval_id"])
				argsDigest = asStr(am["args_digest"])
			}
		}
		if approvalID == "" {
			t.Fatalf("pending approval for %s not found in %v", task1, apps)
		}
		if _, herr := bob.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: "bad", Decision: "approved"}); herr == nil || herr.Code != hub.CodeApprovalArgsMismatch || herr.Status != 409 {
			t.Fatalf("wrong args_digest must fail 409, got %v", herr)
		}
		if _, herr := bob.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: argsDigest, Decision: "maybe"}); herr == nil || herr.Code != hub.CodeUnsupportedType {
			t.Fatalf("invalid decision must fail 400, got %v", herr)
		}
		if _, herr := alice.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: argsDigest, Decision: "approved"}); herr == nil || herr.Code != hub.CodeApprovalForbidden || herr.Status != 403 {
			t.Fatalf("requester self approval must fail 403, got %v", herr)
		}
		dec, herr := bob.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: argsDigest, Decision: "approved", Comment: "ok"})
		if herr != nil || !dec.Final || dec.Status != "approved" {
			t.Fatalf("approval.decision pass failed: %+v %v", dec, herr)
		}
		if _, herr := bob.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: argsDigest, Decision: "approved"}); herr == nil || herr.Code != hub.CodeApprovalNotPending || herr.Status != 409 {
			t.Fatalf("duplicate approval must fail 409, got %v", herr)
		}

		cr, herr := alice.Request(ctx, northbound.TypeIntentSubmit, map[string]any{"text": "cancel me", "idempotency_key": "ws-cancel-1"})
		if herr != nil {
			t.Fatalf("create cancel task failed: %v", herr)
		}
		var crAccepted map[string]any
		_ = json.Unmarshal(cr.Payload, &crAccepted)
		task2 := crAccepted["task_id"].(string)
		if _, herr := alice.CancelTask(ctx, task2, "no longer needed"); herr != nil {
			t.Fatalf("task.cancel pass failed: %v", herr)
		}
		if _, herr := alice.CancelTask(ctx, task2, "again"); herr == nil || herr.Code != hub.CodeCancelNotAllowed || herr.Status != 409 {
			t.Fatalf("cancel terminal task must fail 409, got %v", herr)
		}
		if _, herr := alice.CancelTask(ctx, "task-missing", "x"); herr == nil || herr.Code != hub.CodeTaskNotFound || herr.Status != 404 {
			t.Fatalf("cancel missing task must fail 404, got %v", herr)
		}
		carol := mustDialClient(t, base, tlsCfg, "carol-token", fullCaps())
		cr2, herr := alice.Request(ctx, northbound.TypeIntentSubmit, map[string]any{"text": "cancel forbidden", "idempotency_key": "ws-cancel-2"})
		if herr != nil {
			t.Fatalf("create task failed: %v", herr)
		}
		var cr2Accepted map[string]any
		_ = json.Unmarshal(cr2.Payload, &cr2Accepted)
		task3 := cr2Accepted["task_id"].(string)
		if _, herr := carol.CancelTask(ctx, task3, "not mine"); herr == nil || herr.Code != hub.CodeForbidden || herr.Status != 403 {
			t.Fatalf("non-owner non-ops cancel must fail 403, got %v", herr)
		}

		owner := mustDialClient(t, base, tlsCfg, "owner-token", fullCaps())
		tk, herr := owner.RequestTakeover(ctx, "task", task3, "incident bridge")
		if herr != nil || !tk.Active {
			t.Fatalf("takeover.request pass failed: %+v %v", tk, herr)
		}
		if _, herr := owner.RequestTakeover(ctx, "bad-scope", task3, "x"); herr == nil || herr.Code != hub.CodeUnsupportedType {
			t.Fatalf("takeover invalid scope must fail 400, got %v", herr)
		}
		if _, herr := alice.RequestTakeover(ctx, "task", task3, "x"); herr == nil || herr.Code != hub.CodeTakeoverForbidden || herr.Status != 403 {
			t.Fatalf("takeover without role must fail 403, got %v", herr)
		}
		if rt, herr := owner.ReleaseTakeover(ctx, "task", task3); herr != nil || rt.Active {
			t.Fatalf("takeover.release pass failed: %+v %v", rt, herr)
		}
		if _, herr := owner.ReleaseTakeover(ctx, "task", task3); herr == nil || herr.Code != hub.CodeNotFound {
			t.Fatalf("release inactive takeover must fail 404, got %v", herr)
		}

		ops := mustDialClient(t, base, tlsCfg, "ops-token", fullCaps())
		es, herr := ops.EngageEstop(ctx, "global", "", "drill")
		if herr != nil || !es.Active || es.Signaled < 1 {
			t.Fatalf("estop.engage pass failed: %+v %v", es, herr)
		}
		if _, herr := ops.EngageEstop(ctx, "global", "", "again"); herr != nil {
			t.Fatalf("estop engage repeat failed: %v", herr)
		}
		if fallback, herr := alice.EngageEstop(ctx, "global", "", "safety fallback"); herr != nil || !fallback.Active {
			t.Fatalf("non-role authenticated principal must be able to engage global estop, got %+v %v", fallback, herr)
		}
		if _, herr := alice.EngageEstop(ctx, "task", task3, "local needs role"); herr == nil || herr.Code != hub.CodeForbidden || herr.Status != 403 {
			t.Fatalf("local estop without role must fail 403, got %v", herr)
		}
		if _, herr := ops.EngageEstop(ctx, "nonsense", "", "bad"); herr == nil || herr.Code != hub.CodeUnsupportedType {
			t.Fatalf("estop invalid scope must fail 400, got %v", herr)
		}
		if rel, herr := ops.ReleaseEstop(ctx, "global", ""); herr != nil || rel.Active {
			t.Fatalf("estop.release pass failed: %+v %v", rel, herr)
		}
		if _, herr := ops.ReleaseEstop(ctx, "global", ""); herr == nil || herr.Code != hub.CodeUnsupportedType {
			t.Fatalf("release unengaged estop must fail 400, got %v", herr)
		}

		q := func(path string) (map[string]any, int) {
			return restCall(t, base, tlsCfg, http.MethodGet, path, "ops-token", nil)
		}
		if _, s := q("/hub/v1/tasks"); s != 200 {
			t.Fatalf("GET tasks failed: %d", s)
		}
		if _, s := q("/hub/v1/registry"); s != 200 {
			t.Fatalf("GET registry failed: %d", s)
		}
		if _, s := q("/hub/v1/situation"); s != 200 {
			t.Fatalf("GET situation failed: %d", s)
		}
		if _, s := q("/hub/v1/audit"); s != 200 {
			t.Fatalf("GET audit failed: %d", s)
		}
		if _, s := q("/hub/v1/unknown"); s != 200 {
			t.Fatalf("GET unknown failed: %d", s)
		}
		if _, s := q("/hub/v1/estop"); s != 200 {
			t.Fatalf("GET estop failed: %d", s)
		}
		if _, s := q("/hub/v1/takeover"); s != 200 {
			t.Fatalf("GET takeover failed: %d", s)
		}
	})

	t.Run("ws_oversize_and_malformed_frames", func(t *testing.T) {
		conn := rawWSCall(t, base, tlsCfg, "")
		rawSendEnv(t, conn, "client.hello", "h1", map[string]any{"client_id": "c", "client_type": "cli", "idp_token": "alice-token"})
		env := rawReadEnv(t, conn, 3*time.Second)
		if env["type"] != "server.welcome" {
			t.Fatalf("expected welcome, got %v", env)
		}
		huge := fmt.Sprintf(`{"v":"hub.v1","id":"big","type":"intent.submit","ts_ms":1,"payload":{"text":"%s","idempotency_key":"k"}}`, strings.Repeat("x", 5000))
		if err := conn.WriteText([]byte(huge)); err != nil {
			t.Fatalf("write huge frame: %v", err)
		}
		errEnv := rawReadEnv(t, conn, 3*time.Second)
		payload, _ := errEnv["payload"].(map[string]any)
		if errEnv["type"] != "error" || payload["code"] != hub.CodePayloadTooLarge || payload["http_status"] != float64(413) {
			t.Fatalf("oversize ws frame must return 413 error, got %v", errEnv)
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.ReadText(); err == nil {
			t.Fatalf("oversize frame should close connection after error")
		}

		conn2 := rawWSCall(t, base, tlsCfg, "")
		rawSendEnv(t, conn2, "client.hello", "h2", map[string]any{"client_id": "c", "client_type": "cli", "idp_token": "alice-token"})
		_ = rawReadEnv(t, conn2, 3*time.Second)
		if err := conn2.WriteText([]byte(`{not json`)); err != nil {
			t.Fatalf("write malformed frame: %v", err)
		}
		errEnv2 := rawReadEnv(t, conn2, 3*time.Second)
		payload2, _ := errEnv2["payload"].(map[string]any)
		if errEnv2["type"] != "error" || payload2["code"] != hub.CodeUnsupportedType {
			t.Fatalf("malformed frame must return 400 error, got %v", errEnv2)
		}

		conn3 := rawWSCall(t, base, tlsCfg, "")
		rawSendEnv(t, conn3, "client.hello", "h3", map[string]any{"client_id": "c", "client_type": "cli", "idp_token": "alice-token"})
		_ = rawReadEnv(t, conn3, 3*time.Second)
		rawSendEnv(t, conn3, "intent.submit", "v2", map[string]any{"text": "x"})
		raw3 := map[string]any{"v": "hub.v2", "id": "old", "type": "intent.submit", "ts_ms": 1}
		b3, _ := json.Marshal(raw3)
		_ = conn3.WriteText(b3)
		errEnv3 := rawReadEnv(t, conn3, 3*time.Second)
		payload3, _ := errEnv3["payload"].(map[string]any)
		if payload3["code"] != hub.CodeUnsupportedType {
			t.Fatalf("unsupported envelope version must be 400, got %v", errEnv3)
		}
	})
}
