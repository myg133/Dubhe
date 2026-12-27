package tests

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/core/store"
	"agentos/northbound"
	"agentos/shared/identity"
	"agentos/shared/sign"
)

func envPayloadMap(env northbound.Envelope) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(env.Payload, &out)
	return out
}

func TestMS06NativeEndToEndAndOOBApprovals(t *testing.T) {
	_, _, stub, tlsCfg, base := newTestHubServer(t, nil)
	seedStubTokens(stub)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	alice := mustDialClient(t, base, tlsCfg, "alice-token", fullCaps())
	bob := mustDialClient(t, base, tlsCfg, "bob-token", fullCaps())
	carol := mustDialClient(t, base, tlsCfg, "carol-token", fullCaps())

	res, herr := alice.SubmitIntent(ctx, hub.IntentRequest{Text: "triage alert e2e", IdempotencyKey: "e2e-1"})
	if herr != nil {
		t.Fatalf("submit intent: %v", herr)
	}
	_, prog := waitForEnvelopeType(t, alice, 3*time.Second, northbound.TypeTaskProgress, func(data map[string]any) bool {
		return asStr(data["task_id"]) == res.TaskID && asStr(data["state"]) == "waiting_approval"
	})
	if prog["task_id"] != res.TaskID {
		t.Fatalf("unexpected task.progress payload: %v", prog)
	}
	if steps := asList(prog["steps"]); len(steps) < 2 {
		t.Fatalf("task.progress steps missing: %v", prog)
	}
	_, apr := waitForEnvelopeType(t, bob, 3*time.Second, northbound.TypeApprovalRequest, func(data map[string]any) bool {
		return asStr(data["task_id"]) == res.TaskID
	})
	for _, key := range []string{"approval_id", "task_id", "step_id", "tool_name", "risk", "args_digest", "summary", "impact", "rollback", "required_approvals", "expires_at_ms", "ticket"} {
		if apr[key] == nil || asStr(apr[key]) == "" {
			t.Fatalf("approval.request missing field %s: %v", key, apr)
		}
	}
	if asStr(apr["approval_id"]) == "" || asStr(apr["args_digest"]) == "" {
		t.Fatalf("approval id/digest empty: %v", apr)
	}
	approvalID := asStr(apr["approval_id"])
	argsDigest := asStr(apr["args_digest"])
	if apr["out_of_band_url"] != nil {
		t.Fatalf("approval_ui client should not get out_of_band_url: %v", apr)
	}
	if _, herr := bob.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: "sha256:wrong", Decision: "approved"}); herr == nil || herr.Code != hub.CodeApprovalArgsMismatch || herr.Status != 409 {
		t.Fatalf("wrong args_digest must be rejected 409, got %v", herr)
	}
	if _, herr := carol.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: argsDigest, Decision: "approved"}); herr == nil || herr.Code != hub.CodeApprovalForbidden || herr.Status != 403 {
		t.Fatalf("non-approver must be rejected 403, got %v", herr)
	}
	if _, herr := alice.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: argsDigest, Decision: "approved"}); herr == nil || herr.Code != hub.CodeApprovalForbidden || herr.Status != 403 {
		t.Fatalf("requester self-approval must be rejected 403, got %v", herr)
	}
	dec, herr := bob.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: argsDigest, Decision: "approved", Comment: "looks good"})
	if herr != nil || !dec.Final || dec.Status != "approved" {
		t.Fatalf("approval failed: %+v %v", dec, herr)
	}
	if _, herr := bob.DecideApproval(ctx, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: argsDigest, Decision: "approved"}); herr == nil || herr.Code != hub.CodeApprovalNotPending || herr.Status != 409 {
		t.Fatalf("duplicate approval must be rejected 409, got %v", herr)
	}
	_, term := waitForEnvelopeType(t, alice, 3*time.Second, northbound.TypeTaskTerminal, func(data map[string]any) bool {
		return asStr(data["task_id"]) == res.TaskID
	})
	if asStr(term["status"]) != "succeeded" || asStr(term["manifest_id"]) == "" || term["audit_receipt"] == nil {
		t.Fatalf("unexpected terminal payload: %v", term)
	}
	if arts := asList(term["artifacts"]); len(arts) == 0 {
		t.Fatalf("terminal artifacts missing: %v", term)
	}

	beforeDeg := len(stub.degradationList())
	oobCaps := &northbound.HelloCapabilities{
		Streaming: boolPtr(true), ApprovalUI: boolPtr(false), RichMedia: boolPtr(true), Push: boolPtr(true), Async: boolPtr(true),
	}
	bobOOB := mustDialClient(t, base, tlsCfg, "bob-token", oobCaps)
	afterDeg := stub.degradationList()
	if len(afterDeg) <= beforeDeg {
		t.Fatalf("missing approval UI must write a degradation audit")
	}
	var oobDeg *hub.DegradationRecord
	for i := range afterDeg {
		if afterDeg[i].Capability == "approval_mode" && afterDeg[i].SessionID == bobOOB.SessionID {
			oobDeg = &afterDeg[i]
		}
	}
	if oobDeg == nil || oobDeg.From != "ui" || oobDeg.To != "out_of_band_link" || oobDeg.Reason == "" {
		t.Fatalf("approval_mode degradation audit not recorded: %+v", afterDeg)
	}

	res2, herr := alice.SubmitIntent(ctx, hub.IntentRequest{Text: "oob approval flow", IdempotencyKey: "e2e-oob-1"})
	if herr != nil {
		t.Fatalf("submit oob intent: %v", herr)
	}
	_, oobApr := waitForEnvelopeType(t, bobOOB, 3*time.Second, northbound.TypeApprovalRequest, func(data map[string]any) bool {
		return asStr(data["task_id"]) == res2.TaskID
	})
	oobURL := asStr(oobApr["out_of_band_url"])
	if oobURL == "" || !strings.Contains(oobURL, "/hub/v1/oob/approval/") || !strings.Contains(oobURL, "ticket=") {
		t.Fatalf("missing out_of_band_url: %v", oobApr)
	}
	ticket := asStr(oobApr["ticket"])
	oobApprovalID := asStr(oobApr["approval_id"])
	oobDigest := asStr(oobApr["args_digest"])
	parsed, err := url.Parse(oobURL)
	if err != nil || parsed.Path == "" {
		t.Fatalf("invalid out_of_band_url %q: %v", oobURL, err)
	}
	httpClient := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	pageResp, err := httpClient.Get(oobURL)
	if err != nil {
		t.Fatalf("get oob url: %v", err)
	}
	pageRaw, _ := io.ReadAll(pageResp.Body)
	_ = pageResp.Body.Close()
	if pageResp.StatusCode != 200 || !strings.Contains(string(pageRaw), oobApprovalID) || !strings.Contains(string(pageRaw), oobDigest) {
		t.Fatalf("oob page unexpected: status=%d body=%s", pageResp.StatusCode, string(pageRaw))
	}
	_, badTicketStatus := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/oob/approval/"+oobApprovalID+"?ticket=bad-ticket", "bob-token", map[string]any{
		"decision": "approved", "args_digest": oobDigest,
	})
	if badTicketStatus != 403 {
		t.Fatalf("bad oob ticket must be 403, got %d", badTicketStatus)
	}
	oobRes, oobStatus := restCall(t, base, tlsCfg, http.MethodPost, "/hub/v1/oob/approval/"+oobApprovalID+"?ticket="+url.QueryEscape(ticket), "bob-token", map[string]any{
		"decision": "approved", "args_digest": oobDigest, "comment": "approved via out-of-band link",
	})
	if oobStatus != 200 || oobRes["status"] != "approved" || oobRes["final"] != true {
		t.Fatalf("oob approval failed: %d %v", oobStatus, oobRes)
	}
	_, term2 := waitForEnvelopeType(t, alice, 3*time.Second, northbound.TypeTaskTerminal, func(data map[string]any) bool {
		return asStr(data["task_id"]) == res2.TaskID
	})
	if asStr(term2["status"]) != "succeeded" {
		t.Fatalf("oob approved task did not succeed: %v", term2)
	}

	allOff := &northbound.HelloCapabilities{
		Streaming: boolPtr(false), ApprovalUI: boolPtr(false), RichMedia: boolPtr(false), Push: boolPtr(false), Async: boolPtr(true),
	}
	bobPull := mustDialClient(t, base, tlsCfg, "bob-token", allOff)
	res3, herr := alice.SubmitIntent(ctx, hub.IntentRequest{Text: "default caps pull flow", IdempotencyKey: "e2e-pull-1"})
	if herr != nil {
		t.Fatalf("submit pull intent: %v", herr)
	}
	var pulledApproval map[string]any
	deadline := time.Now().Add(3 * time.Second)
	var since int64
	for time.Now().Before(deadline) && pulledApproval == nil {
		events, next, perr := bobPull.Pull(ctx, since)
		if perr != nil {
			t.Fatalf("pull notifications: %v", perr)
		}
		since = next
		for _, ev := range events {
			if ev.Type == northbound.TypeApprovalRequest {
				pm := map[string]any{}
				_ = json.Unmarshal(ev.Payload, &pm)
				if asStr(pm["task_id"]) == res3.TaskID {
					pulledApproval = pm
					break
				}
			}
		}
		if pulledApproval == nil {
			time.Sleep(30 * time.Millisecond)
		}
	}
	if pulledApproval == nil {
		t.Fatalf("push-unavailable client did not receive approval.request via pull")
	}
	if asStr(pulledApproval["out_of_band_url"]) == "" {
		t.Fatalf("pull approval.request missing out_of_band_url: %v", pulledApproval)
	}
	pullURL := asStr(pulledApproval["out_of_band_url"])
	pullParsed, _ := url.Parse(pullURL)
	pullRes, pullStatus := restCall(t, base, tlsCfg, http.MethodPost, pullParsed.RequestURI(), "bob-token", map[string]any{
		"decision": "approved", "args_digest": asStr(pulledApproval["args_digest"]),
	})
	if pullStatus != 200 || pullRes["status"] != "approved" {
		t.Fatalf("pull oob approval failed: %d %v", pullStatus, pullRes)
	}
	_, term3 := waitForEnvelopeType(t, alice, 3*time.Second, northbound.TypeTaskTerminal, func(data map[string]any) bool {
		return asStr(data["task_id"]) == res3.TaskID
	})
	if asStr(term3["status"]) != "succeeded" {
		t.Fatalf("pull approved task did not succeed: %v", term3)
	}
	dep := stub.degradationList()
	foundPushDeg := false
	for _, d := range dep {
		if d.Capability == "push_mode" && d.SessionID == bobPull.SessionID && d.From == "push" && d.To == "pull" {
			foundPushDeg = true
		}
	}
	if !foundPushDeg {
		t.Fatalf("push_mode degradation audit missing for push-unavailable session")
	}
}

func TestMS06SubscriptionsProactiveAndSensitivityFiltering(t *testing.T) {
	_, _, stub, tlsCfg, base := newTestHubServer(t, nil)
	seedStubTokens(stub)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	expires := time.Now().Add(10 * time.Minute).UnixMilli()

	alice := mustDialClient(t, base, tlsCfg, "alice-token", fullCaps())
	bob := mustDialClient(t, base, tlsCfg, "bob-token", fullCaps())
	carol := mustDialClient(t, base, tlsCfg, "carol-token", fullCaps())
	low := mustDialClient(t, base, tlsCfg, "low-token", fullCaps())
	for name, c := range map[string]*northbound.Client{"alice": alice, "bob": bob, "carol": carol, "low": low} {
		if _, herr := c.SetSubscription(ctx, []string{"funnel", "tasks", "approvals", "audit", "situation"}, nil); herr != nil {
			t.Fatalf("%s subscribe: %v", name, herr)
		}
	}

	stub.AppendEvent("funnel", "S1", "", "", "", "", map[string]any{"name": "triggered", "value": 1, "delta": 1})
	_, fd := waitForEnvelopeType(t, alice, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "funnel"
	})
	inner := asMap(fd["data"])
	if inner["name"] != "triggered" || inner["delta"] != float64(1) {
		t.Fatalf("funnel push payload unexpected: %v", fd)
	}
	stub.AppendEvent("funnel", "S0", "", "", "", "", map[string]any{"name": "marker", "value": 1, "delta": 1})
	_, lowFD := waitForEnvelopeType(t, low, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "funnel"
	})
	if asStr(asMap(lowFD["data"])["name"]) != "marker" {
		t.Fatalf("S1 funnel event must be filtered for S0 ceiling: %v", lowFD)
	}
	_, carolFD := waitForEnvelopeType(t, carol, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "funnel"
	})
	if asStr(asMap(carolFD["data"])["name"]) != "triggered" {
		t.Fatalf("carol should see S1 funnel, got %v", carolFD)
	}

	stub.AppendEvent("tasks", "S1", "alice", "it-ops", "task-sub-alice", "", map[string]any{
		"task_id": "task-sub-alice", "state": "running", "status": "running", "terminal": false,
		"steps": []any{}, "requester": "alice", "dept_id": "it-ops",
	})
	_, tdA := waitForEnvelopeType(t, bob, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "tasks" && asStr(asMap(data["data"])["task_id"]) == "task-sub-alice"
	})
	if tdA["topic"] != "tasks" {
		t.Fatalf("bob same dept should receive task push: %v", tdA)
	}
	stub.AppendEvent("tasks", "S1", "carol", "other-dept", "task-sub-carol", "", map[string]any{
		"task_id": "task-sub-carol", "state": "running", "status": "running", "terminal": false,
		"steps": []any{}, "requester": "carol", "dept_id": "other-dept",
	})
	_, tdC := waitForEnvelopeType(t, carol, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "tasks"
	})
	if asStr(asMap(tdC["data"])["task_id"]) != "task-sub-carol" {
		t.Fatalf("other-dept task event must be filtered for carol: %v", tdC)
	}

	approvalData := func(id, taskID, requester, dept, status, digest string) map[string]any {
		return map[string]any{
			"approval_id": id, "task_id": taskID, "run_id": "run-1", "step_id": "step-2",
			"tool_name": "svc.write_item", "risk": "reversible_write", "args_digest": digest,
			"summary": "approval summary", "impact": "impact", "rollback": "revert",
			"required_approvals": 1, "expires_at_ms": expires, "status": status,
			"approvers": []any{}, "requester": requester, "dept_id": dept,
		}
	}
	stub.AppendEvent("approvals", "S1", "alice", "it-ops", "task-sub-alice", "apr-sub-alice", approvalData("apr-sub-alice", "task-sub-alice", "alice", "it-ops", "pending", "sha256:a1"))
	stub.AppendEvent("notices", "S1", "alice", "it-ops", "task-sub-alice", "apr-sub-alice", map[string]any{
		"notice_id": "notice-approval-apr-sub-alice", "severity": "high", "title": "Approval required: svc.write_item",
		"body": "approval summary", "refs": []string{"approval:apr-sub-alice"}, "approval_id": "apr-sub-alice",
		"task_id": "task-sub-alice", "args_digest": "sha256:a1", "requester": "alice",
		"actions": []map[string]any{{"kind": "approve", "approval_id": "apr-sub-alice", "args_digest": "sha256:a1"}},
	})
	_, bobApr := waitForEnvelopeType(t, bob, 2*time.Second, northbound.TypeApprovalRequest, func(data map[string]any) bool {
		return asStr(data["approval_id"]) == "apr-sub-alice"
	})
	if asStr(bobApr["args_digest"]) != "sha256:a1" || asStr(bobApr["ticket"]) == "" {
		t.Fatalf("bob approval.request unexpected: %v", bobApr)
	}
	_, bobNotice := waitForEnvelopeType(t, bob, 2*time.Second, northbound.TypeNoticeProactive, func(data map[string]any) bool {
		return asStr(data["approval_id"]) == "apr-sub-alice"
	})
	if asStr(bobNotice["title"]) == "" || len(asList(bobNotice["actions"])) == 0 {
		t.Fatalf("proactive notice unexpected: %v", bobNotice)
	}
	stub.AppendEvent("approvals", "S1", "carol", "other-dept", "task-sub-carol", "apr-sub-carol", approvalData("apr-sub-carol", "task-sub-carol", "carol", "other-dept", "pending", "sha256:c1"))
	_, carolApr := waitForEnvelopeType(t, carol, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "approvals"
	})
	if asStr(asMap(carolApr["data"])["approval_id"]) != "apr-sub-carol" {
		t.Fatalf("carol must only see own approval event, got %v", carolApr)
	}

	now := time.Now().UnixMilli()
	sit := map[string]any{
		"source": "src", "entity_id": "ent-1", "last_event_type": "created", "last_cursor": 5,
		"sensitivity": "S2", "last_seen_ms": now, "event_count": 3,
	}
	stub.addSituationRecord("src/ent-1", sit)
	stub.AppendEvent("situation", "S2", "", "", "", "", sit)
	_, aliceSit := waitForEnvelopeType(t, alice, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "situation"
	})
	aliceInner := asMap(aliceSit["data"])
	if aliceInner["trimmed"] != true || aliceInner["entity_id"] != "ent-1" || aliceInner["source"] != nil {
		t.Fatalf("S2 situation must be trimmed for S1 ceiling: %v", aliceInner)
	}
	_, bobSit := waitForEnvelopeType(t, bob, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "situation"
	})
	bobInner := asMap(bobSit["data"])
	if bobInner["trimmed"] == true || bobInner["source"] != "src" || bobInner["event_count"] != float64(3) {
		t.Fatalf("S2 situation should be visible to S2 ceiling: %v", bobInner)
	}

	stub.AppendEvent("audit", "S1", "alice", "it-ops", "task-sub-alice", "", map[string]any{
		"event_type": "intent", "decision": "task_created", "requester_id": "alice", "dept_id": "it-ops",
	})
	_, aliceAudit := waitForEnvelopeType(t, alice, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "audit"
	})
	if asStr(asMap(aliceAudit["data"])["decision"]) != "task_created" {
		t.Fatalf("alice audit push unexpected: %v", aliceAudit)
	}
	stub.AppendEvent("audit", "S1", "carol", "other-dept", "task-sub-carol", "", map[string]any{
		"event_type": "intent", "decision": "carol_created", "requester_id": "carol", "dept_id": "other-dept",
	})
	_, carolAudit := waitForEnvelopeType(t, carol, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "audit"
	})
	if asStr(asMap(carolAudit["data"])["decision"]) != "carol_created" {
		t.Fatalf("carol audit filtering failed: %v", carolAudit)
	}
	_, lowSitTrimmed := waitForEnvelopeType(t, low, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "situation"
	})
	lowTrim := asMap(lowSitTrimmed["data"])
	if lowTrim["trimmed"] != true || lowTrim["entity_id"] != "ent-1" || lowTrim["source"] != nil {
		t.Fatalf("low ceiling should receive trimmed S2 situation: %v", lowSitTrimmed)
	}
	stub.AppendEvent("situation", "S0", "", "", "", "", map[string]any{"entity_id": "ent-0", "sensitivity": "S0", "event_count": 1})
	_, lowSit := waitForEnvelopeType(t, low, 2*time.Second, northbound.TypeSubscriptionPush, func(data map[string]any) bool {
		return asStr(data["topic"]) == "situation" && asStr(asMap(data["data"])["entity_id"]) == "ent-0"
	})
	lowInner := asMap(lowSit["data"])
	if lowInner["entity_id"] != "ent-0" || lowInner["trimmed"] == true {
		t.Fatalf("low ceiling should receive non-sensitive situation after filtering S1/S2: %v", lowSit)
	}

	pullCaps := &northbound.HelloCapabilities{
		Streaming: boolPtr(true), ApprovalUI: boolPtr(true), RichMedia: boolPtr(true), Push: boolPtr(false), Async: boolPtr(true),
	}
	puller := mustDialClient(t, base, tlsCfg, "alice-token", pullCaps)
	if _, herr := puller.SetSubscription(ctx, []string{"funnel"}, nil); herr != nil {
		t.Fatalf("puller subscribe: %v", herr)
	}
	stub.AppendEvent("funnel", "S1", "", "", "", "", map[string]any{"name": "pull-marker", "value": 2, "delta": 1})
	select {
	case env := <-puller.Events():
		t.Fatalf("push-unavailable client should not receive pushed message, got %s", env.Type)
	case <-time.After(150 * time.Millisecond):
	}
	var foundPull bool
	since := int64(0)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !foundPull {
		events, next, herr := puller.Pull(ctx, since)
		if herr != nil {
			t.Fatalf("pull: %v", herr)
		}
		since = next
		for _, ev := range events {
			if ev.Type == northbound.TypeSubscriptionPush {
				pm := map[string]any{}
				_ = json.Unmarshal(ev.Payload, &pm)
				if asStr(pm["topic"]) == "funnel" {
					foundPull = true
				}
			}
		}
		if !foundPull {
			time.Sleep(25 * time.Millisecond)
		}
	}
	if !foundPull {
		t.Fatalf("push-unavailable client did not get funnel event via pull")
	}
	foundDeg := false
	for _, d := range stub.degradationList() {
		if d.SessionID == puller.SessionID && d.Capability == "push_mode" && d.To == "pull" {
			foundDeg = true
		}
	}
	if !foundDeg {
		t.Fatalf("push_mode degradation audit missing for puller session")
	}
}

func TestMS06HubServiceQueriesEscalationAndApproval(t *testing.T) {
	dir := t.TempDir()
	idpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	idpKeyPath := filepath.Join(dir, "idp.key")
	if err := idpKeys.Save(idpKeyPath); err != nil {
		t.Fatal(err)
	}
	signer := identity.NewLocalSigner("agentos-local-idp", "local-idp-1", idpKeys)
	signToken := func(sub, dept string, roles, scope []string, maxSens, jti string) string {
		tok, serr := signer.Sign(identity.Claims{
			Subject: sub, Audience: []string{"agentos"}, ExpiresAt: time.Now().Add(10 * time.Minute).Unix(),
			DeptID: dept, Roles: roles, Scope: scope, MaxSensitivity: maxSens, JTI: jti,
			ActChain: []string{sub, "agentos-core"},
		})
		if serr != nil {
			t.Fatal(serr)
		}
		return tok
	}
	cfg := baseCoreConfig(t)
	cfg.NorthboundListen = "127.0.0.1:0"
	cfg.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-local-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: idpKeyPath, LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local"},
	}
	cfg.Approvers = config.ApproversConfig{Allowed: []string{"bob"}, Roles: []string{"approver"}, CredentialTTLMs: 60000, ApprovalTTLMs: 120000}
	a, err := app.New(cfg, app.Options{TemporalDisabled: true, ControlDisabled: true})
	if err != nil {
		t.Fatalf("start app with northbound: %v", err)
	}
	t.Cleanup(a.Stop)
	base := "http://" + a.NorthboundAddr()
	aliceTok := signToken("alice", "it-ops", []string{"requester"}, []string{"svc.read", "svc.write"}, "S1", "jti-alice")
	bobTok := signToken("bob", "it-ops", []string{"approver"}, []string{"svc.read", "svc.write"}, "S2", "jti-bob-req")
	carolTok := signToken("carol", "other-dept", []string{"viewer"}, []string{"svc.read"}, "S1", "jti-carol")
	daveTok := signToken("dave", "it-ops", []string{"viewer"}, []string{"svc.read"}, "S1", "jti-dave")
	ownerTok := signToken("owner", "it-ops", []string{"domain_owner", "oncall"}, []string{"*"}, "S3", "jti-owner")
	opsTok := signToken("ops", "it-ops", []string{"platform_ops", "oncall"}, []string{"*"}, "S3", "jti-ops")

	now := time.Now().UnixMilli()
	mkTask := func(id, status string) {
		task := &orchestration.TaskState{
			TaskID: id, RunID: "run-1", WorkflowID: "wf-" + id, Status: status,
			TriggerID: "northbound", PolicyVersion: "northbound-v1", DeptID: "it-ops", Requester: "alice",
			RequesterScope: []string{"svc.read", "svc.write"}, MaxSensitivity: "S1", IntentSummary: "real task " + id,
			Steps:       []*orchestration.StepState{{StepID: "step-1", Index: 1, ToolName: "svc.write_item", Status: orchestration.StepWaitingApproval, TouchpointID: "tp-x"}},
			ApprovalIDs: []string{}, ReceiptIDs: []string{}, CreatedAtMs: now, UpdatedAtMs: now,
		}
		if err := a.State.CreateTask(task); err != nil {
			t.Fatal(err)
		}
	}
	mkApproval := func(taskID, digest string) string {
		rec, err := a.Gov.CreateApproval(taskID, "run-1", "step-1", "tp-x", "alice", "it-ops", "northbound-v1", "trace-real", &governance.ApprovalRequirement{
			ToolName: "svc.write_item", ArgsDigest: digest, IdempotencyKey: "idem-" + taskID,
			SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "real approval " + taskID, Rollback: "revert",
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = a.State.UpdateTask(taskID, func(t *orchestration.TaskState) error {
			t.ApprovalIDs = append(t.ApprovalIDs, rec.ApprovalID)
			if st := t.FindStep("step-1"); st != nil {
				st.ApprovalID = rec.ApprovalID
				st.ArgsDigest = digest
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return rec.ApprovalID
	}
	mkTask("task-real-1", orchestration.TaskWaitingApproval)
	apr1 := mkApproval("task-real-1", "sha256:real-1")
	mkTask("task-real-2", orchestration.TaskWaitingApproval)
	apr2 := mkApproval("task-real-2", "sha256:real-1")
	_ = apr2

	if err := a.Store.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BSituation)), "src/ent-1", map[string]any{
			"source": "src", "entity_id": "ent-1", "last_event_type": "created", "last_cursor": 3,
			"sensitivity": "S2", "last_seen_ms": now, "event_count": 4,
		})
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.State.PutUnknown(&orchestration.UnknownRecord{
		TaskID: "task-real-2", RunID: "run-1", StepID: "step-1", ToolName: "svc.write_item",
		TouchpointID: "tp-x", IdempotencyKey: "idem-step", ArgsDigest: "sha256:real-1",
		Reason: "test unknown", Status: "pending_manual_reconciliation", CreatedAtMs: now,
	}); err != nil {
		t.Fatal(err)
	}

	taskResp, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/tasks/task-real-1", aliceTok, nil)
	if status != 200 || taskResp["task_id"] != "task-real-1" || taskResp["status"] != "waiting_approval" {
		t.Fatalf("query task failed: %d %v", status, taskResp)
	}
	if _, s := restCall(t, base, nil, http.MethodGet, "/hub/v1/tasks/task-real-1", carolTok, nil); s != 404 {
		t.Fatalf("cross-dept task query must be 404, got %d", s)
	}
	listResp, s := restCall(t, base, nil, http.MethodGet, "/hub/v1/tasks", aliceTok, nil)
	if s != 200 || len(asList(listResp["tasks"])) < 2 {
		t.Fatalf("list tasks failed: %d %v", s, listResp)
	}
	appsResp, s := restCall(t, base, nil, http.MethodGet, "/hub/v1/approvals?status=pending", bobTok, nil)
	if s != 200 || len(asList(appsResp["approvals"])) < 2 {
		t.Fatalf("list approvals failed: %d %v", s, appsResp)
	}
	regResp, s := restCall(t, base, nil, http.MethodGet, "/hub/v1/registry", aliceTok, nil)
	if s != 200 || regResp["touchpoints"] == nil {
		t.Fatalf("query registry failed: %d %v", s, regResp)
	}
	sitAlice, s := restCall(t, base, nil, http.MethodGet, "/hub/v1/situation", aliceTok, nil)
	if s != 200 {
		t.Fatalf("query situation failed: %d", s)
	}
	sitA := asMap(asMap(sitAlice["situation"])["src/ent-1"])
	if sitA["trimmed"] != true || sitA["source"] != nil {
		t.Fatalf("situation should be trimmed for S1 ceiling: %v", sitA)
	}
	sitBob, s := restCall(t, base, nil, http.MethodGet, "/hub/v1/situation", bobTok, nil)
	if s != 200 {
		t.Fatalf("query situation bob failed: %d", s)
	}
	sitB := asMap(asMap(sitBob["situation"])["src/ent-1"])
	if sitB["trimmed"] == true || sitB["source"] != "src" {
		t.Fatalf("situation should be full for S2 ceiling: %v", sitB)
	}
	unkResp, s := restCall(t, base, nil, http.MethodGet, "/hub/v1/unknown", opsTok, nil)
	if s != 200 || len(asList(unkResp["unknown_queue"])) != 1 {
		t.Fatalf("query unknown failed: %d %v", s, unkResp)
	}
	if _, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/unknown/resolve", aliceTok, map[string]any{
		"task_id": "task-real-2", "run_id": "run-1", "step_id": "step-1", "resolution": "executed",
	}); s != 403 {
		t.Fatalf("non-ops resolve unknown must be 403, got %d", s)
	}
	resolved, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/unknown/resolve", opsTok, map[string]any{
		"task_id": "task-real-2", "run_id": "run-1", "step_id": "step-1", "resolution": "executed",
	})
	if s != 200 || resolved["status"] != "resolved_executed" {
		t.Fatalf("resolve unknown failed: %d %v", s, resolved)
	}
	if _, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/unknown/resolve", opsTok, map[string]any{
		"task_id": "task-real-2", "run_id": "run-1", "step_id": "step-1", "resolution": "not_executed",
	}); s != 409 {
		t.Fatalf("conflicting unknown resolution must be 409, got %d", s)
	}

	if _, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+apr1+"/decision", bobTok, map[string]any{
		"args_digest": "sha256:wrong", "decision": "approved",
	}); s != 409 {
		t.Fatalf("wrong args_digest must be 409, got %d", s)
	}
	if _, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+apr1+"/decision", daveTok, map[string]any{
		"args_digest": "sha256:real-1", "decision": "approved",
	}); s != 403 {
		t.Fatalf("non-approver must be 403, got %d", s)
	}
	if _, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+apr1+"/decision", aliceTok, map[string]any{
		"args_digest": "sha256:real-1", "decision": "approved",
	}); s != 403 {
		t.Fatalf("requester self approval must be 403, got %d", s)
	}
	decResp, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+apr1+"/decision", bobTok, map[string]any{
		"args_digest": "sha256:real-1", "decision": "approved", "comment": "ok via hub",
	})
	if s != 200 || decResp["status"] != "approved" || decResp["final"] != true {
		t.Fatalf("real approval decision failed: %d %v", s, decResp)
	}
	if _, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/approvals/"+apr1+"/decision", bobTok, map[string]any{
		"args_digest": "sha256:real-1", "decision": "approved",
	}); s != 409 {
		t.Fatalf("duplicate approval must be 409, got %d", s)
	}
	recs, _ := a.Audit.List(500)
	decAudit := findAudit(recs, func(r audit.Record) bool {
		return r.EventType == audit.TypeApproval && r.Decision == "approved" && r.TaskID == "task-real-1"
	})
	if decAudit == nil || decAudit.TokenID != "jti-bob-req" || len(decAudit.ActChain) < 2 || decAudit.ActChain[len(decAudit.ActChain)-1] != "agentos-core" {
		t.Fatalf("approval audit must carry jti/act_chain: %+v", decAudit)
	}

	if _, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-real-2/cancel", carolTok, map[string]any{"reason": "x"}); s != 404 {
		t.Fatalf("cross-dept cancel must be 404, got %d", s)
	}
	if _, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-real-2/cancel", daveTok, map[string]any{"reason": "x"}); s != 403 {
		t.Fatalf("same-dept non-owner cancel must be 403, got %d", s)
	}
	cancelResp, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/tasks/task-real-2/cancel", aliceTok, map[string]any{"reason": "no longer needed"})
	if s != 200 || cancelResp["status"] != orchestration.TaskCanceling {
		t.Fatalf("cancel task failed: %d %v", s, cancelResp)
	}
	apAfter, ok, _ := a.Gov.GetApproval(apr2)
	if !ok || apAfter.Status != governance.ApprovalCanceled {
		t.Fatalf("approval of canceled task must be canceled: %+v", apAfter)
	}
	if t2, _, _ := a.State.GetTask("task-real-2"); t2.Status != orchestration.TaskCanceling {
		t.Fatalf("task status after cancel = %s, want canceling", t2.Status)
	}

	if _, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/takeover", aliceTok, map[string]any{"scope": "task", "target": "task-real-1", "reason": "x"}); s != 403 {
		t.Fatalf("takeover without role must be 403, got %d", s)
	}
	tkResp, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/takeover", ownerTok, map[string]any{"scope": "task", "target": "task-real-1", "reason": "bridge"})
	if s != 200 || tkResp["active"] != true {
		t.Fatalf("takeover failed: %d %v", s, tkResp)
	}
	tkTask, _, _ := a.State.GetTask("task-real-1")
	if !tkTask.TakenOver || tkTask.TakenOverBy != "owner" {
		t.Fatalf("task state should reflect takeover: %+v", tkTask)
	}
	tkList, s := restCall(t, base, nil, http.MethodGet, "/hub/v1/takeover", aliceTok, nil)
	if s != 200 || len(asList(tkList["takeovers"])) != 1 {
		t.Fatalf("list takeover failed: %d %v", s, tkList)
	}
	relResp, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/takeover/release", ownerTok, map[string]any{"scope": "task", "target": "task-real-1"})
	if s != 200 || relResp["active"] != false {
		t.Fatalf("release takeover failed: %d %v", s, relResp)
	}
	if _, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/takeover/release", ownerTok, map[string]any{"scope": "task", "target": "task-real-1"}); s != 404 {
		t.Fatalf("release missing takeover must be 404, got %d", s)
	}

	if _, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/estop", aliceTok, map[string]any{"scope": "task", "target": "task-real-2", "reason": "x"}); s != 403 {
		t.Fatalf("estop without role must be 403, got %d", s)
	}
	if _, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/estop", daveTok, map[string]any{"scope": "global", "reason": "x"}); s != 403 {
		t.Fatalf("global estop without role must be 403, got %d", s)
	}
	esResp, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/estop", ownerTok, map[string]any{"scope": "task", "target": "task-real-2", "reason": "drill"})
	if s != 200 || esResp["active"] != true || esResp["signaled_tasks"] != float64(1) {
		t.Fatalf("estop engage failed: %d %v", s, esResp)
	}
	esTask, _, _ := a.State.GetTask("task-real-2")
	if esTask.Status != orchestration.TaskCanceled || !strings.Contains(esTask.Reason, "estop") {
		t.Fatalf("task after estop = %+v", esTask)
	}
	if apAfter, _, _ := a.Gov.GetApproval(apr2); apAfter.Status != governance.ApprovalCanceled {
		t.Fatalf("approval after estop must be canceled: %+v", apAfter)
	}
	esList, s := restCall(t, base, nil, http.MethodGet, "/hub/v1/estop", aliceTok, nil)
	if s != 200 || len(asList(esList["estop"])) != 1 {
		t.Fatalf("get estop failed: %d %v", s, esList)
	}
	if _, s := restCall(t, base, nil, http.MethodPost, "/hub/v1/estop/release", ownerTok, map[string]any{"scope": "task", "target": "task-real-2"}); s != 200 {
		t.Fatalf("estop release failed: %d", s)
	}
	auditResp, s := restCall(t, base, nil, http.MethodGet, "/hub/v1/audit?limit=50", opsTok, nil)
	if s != 200 || auditResp["chain"] == nil {
		t.Fatalf("query audit failed: %d %v", s, auditResp)
	}
	if verify, _ := a.Audit.Verify(); !verify.Valid {
		t.Fatalf("audit chain must stay valid after hub actions: %+v", verify)
	}
}
