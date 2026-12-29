package tests

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/notify"
	"agentos/shared/obs"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type r05WebhookReq struct {
	header http.Header
	body   []byte
}

type r05Webhook struct {
	mu     sync.Mutex
	reqs   []r05WebhookReq
	signal chan struct{}
	srv    *httptest.Server
}

func newR05Webhook(t *testing.T) *r05Webhook {
	t.Helper()
	w := &r05Webhook{signal: make(chan struct{}, 64)}
	w.srv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		w.mu.Lock()
		w.reqs = append(w.reqs, r05WebhookReq{header: r.Header.Clone(), body: raw})
		w.mu.Unlock()
		select {
		case w.signal <- struct{}{}:
		default:
		}
		rw.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(w.srv.Close)
	return w
}

func (w *r05Webhook) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.reqs)
}

func (w *r05Webhook) waitEvent(t *testing.T, event, approvalID string) r05WebhookReq {
	t.Helper()
	deadline := time.After(4 * time.Second)
	for {
		w.mu.Lock()
		for _, req := range w.reqs {
			var m map[string]any
			if json.Unmarshal(req.body, &m) == nil && asStr(m["event"]) == event && asStr(m["approval_id"]) == approvalID {
				w.mu.Unlock()
				return req
			}
		}
		w.mu.Unlock()
		select {
		case <-w.signal:
		case <-deadline:
			t.Fatalf("timeout waiting webhook event=%s approval=%s", event, approvalID)
		}
	}
}

func (w *r05Webhook) eventsFor(approvalID string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := []string{}
	for _, req := range w.reqs {
		var m map[string]any
		if json.Unmarshal(req.body, &m) == nil && asStr(m["approval_id"]) == approvalID {
			out = append(out, asStr(m["event"]))
		}
	}
	return out
}

func TestR05ApproverMultiLevelResolution(t *testing.T) {
	a, base, sign := r05StartApp(t, func(cfg *config.Config) {
		cfg.Approvers = config.ApproversConfig{
			Allowed: []string{"bob"}, Roles: []string{"approver"}, CredentialTTLMs: 60000, ApprovalTTLMs: 120000,
			Levels: []config.ApproverLevel{
				{ID: "dept-fin", DeptID: "finance", Allowed: []string{"fin-approver", "alice"}},
				{ID: "domain-pay", TouchpointID: "tp-pay", Roles: []string{"pay_approver"}},
				{ID: "tool-close", Tool: "payments.close", Allowed: []string{"tool-approver"}},
				{ID: "risk-irrev", Risk: "irreversible_write", Allowed: []string{"risk-a", "risk-b"}},
			},
		}
	})
	_ = base
	finTok := sign("fin-approver", "finance", []string{"viewer"}, []string{"svc.read"}, "S1", "jti-fin")
	aliceTok := sign("alice", "finance", []string{"requester"}, []string{"svc.read", "svc.write"}, "S1", "jti-alice-fin")
	payTok := sign("payuser", "other", []string{"pay_approver"}, []string{"svc.read"}, "S1", "jti-pay")
	daveTok := sign("dave", "it-ops", []string{"viewer"}, []string{"svc.read"}, "S1", "jti-dave")
	bobTok := sign("bob", "it-ops", []string{"approver"}, []string{"svc.read", "svc.write"}, "S2", "jti-bob")
	toolTok := sign("tool-approver", "other", []string{"viewer"}, []string{"svc.read"}, "S1", "jti-tool")
	riskATok := sign("risk-a", "other", []string{"viewer"}, []string{"svc.read"}, "S1", "jti-riska")
	riskBTok := sign("risk-b", "other", []string{"viewer"}, []string{"svc.read"}, "S1", "jti-riskb")
	fin := r05Ident(t, a, finTok)
	alice := r05Ident(t, a, aliceTok)
	pay := r05Ident(t, a, payTok)
	dave := r05Ident(t, a, daveTok)
	bob := r05Ident(t, a, bobTok)
	tool := r05Ident(t, a, toolTok)
	riskA := r05Ident(t, a, riskATok)
	riskB := r05Ident(t, a, riskBTok)
	ctx := context.Background()
	decide := func(ident hub.Identity, approvalID, digest, decision, comment string) (hub.ApprovalDecisionResult, *hub.HubError) {
		t.Helper()
		return a.Hub.DecideApproval(ctx, ident, hub.ApprovalDecisionRequest{ApprovalID: approvalID, ArgsDigest: digest, Decision: decision, Comment: comment})
	}
	deptApr := r05Approval(t, a, "alice", "finance", "tp-x", "svc.write", "sha256:ml-dept", "REVERSIBLE_WRITE", "reversible_write", 1, "dept")
	if out, herr := decide(fin, deptApr, "sha256:ml-dept", "approved", "dept approver"); herr != nil || !out.Final || out.Status != governance.ApprovalApproved {
		t.Fatalf("dept level approval failed: out=%+v err=%v", out, herr)
	}
	selfApr := r05Approval(t, a, "alice", "finance", "tp-x", "svc.write", "sha256:ml-self", "REVERSIBLE_WRITE", "reversible_write", 1, "self")
	if _, herr := decide(alice, selfApr, "sha256:ml-self", "approved", "self"); herr == nil || herr.Code != hub.CodeApprovalForbidden {
		t.Fatalf("level allowed requester self approval must be forbidden: %v", herr)
	}
	outsideApr := r05Approval(t, a, "alice", "it-ops", "tp-x", "svc.write", "sha256:ml-outside", "REVERSIBLE_WRITE", "reversible_write", 1, "outside")
	if _, herr := decide(fin, outsideApr, "sha256:ml-outside", "approved", "wrong dept"); herr == nil || herr.Code != hub.CodeApprovalForbidden {
		t.Fatalf("dept level must not leak across dept: %v", herr)
	}
	if out, herr := decide(bob, outsideApr, "sha256:ml-outside", "approved", "base approver"); herr != nil || !out.Final || out.Status != governance.ApprovalApproved {
		t.Fatalf("base allowed approver must keep working: out=%+v err=%v", out, herr)
	}
	domainApr := r05Approval(t, a, "alice", "it-ops", "tp-pay", "svc.write", "sha256:ml-domain", "REVERSIBLE_WRITE", "reversible_write", 1, "domain")
	if _, herr := decide(dave, domainApr, "sha256:ml-domain", "approved", "not eligible"); herr == nil || herr.Code != hub.CodeApprovalForbidden {
		t.Fatalf("unmatched identity must be forbidden: %v", herr)
	}
	if out, herr := decide(pay, domainApr, "sha256:ml-domain", "approved", "domain role"); herr != nil || !out.Final || out.Status != governance.ApprovalApproved {
		t.Fatalf("domain level role approver failed: out=%+v err=%v", out, herr)
	}
	toolApr := r05Approval(t, a, "alice", "it-ops", "tp-x", "payments.close", "sha256:ml-tool", "REVERSIBLE_WRITE", "reversible_write", 1, "tool")
	if out, herr := decide(tool, toolApr, "sha256:ml-tool", "approved", "tool approver"); herr != nil || !out.Final || out.Status != governance.ApprovalApproved {
		t.Fatalf("tool level approver failed: out=%+v err=%v", out, herr)
	}
	riskApr := r05Approval(t, a, "alice", "it-ops", "tp-x", "svc.write", "sha256:ml-risk", "IRREVERSIBLE_WRITE", "irreversible_write", 2, "risk")
	if out, herr := decide(riskA, riskApr, "sha256:ml-risk", "approved", "first"); herr != nil || out.Final || out.Status != governance.ApprovalPending || len(out.Approvers) != 1 {
		t.Fatalf("first irreversible approver must stay partial: out=%+v err=%v", out, herr)
	}
	if _, herr := decide(riskA, riskApr, "sha256:ml-risk", "approved", "same again"); herr == nil || herr.Code != hub.CodeApprovalForbidden {
		t.Fatalf("same approver twice must be forbidden: %v", herr)
	}
	if _, herr := decide(riskB, riskApr, "sha256:ml-risk", "rejected", "   "); herr == nil || herr.Code != hub.CodeApprovalReasonNeeded {
		t.Fatalf("blank rejection reason must be rejected: %v", herr)
	}
	if out, herr := decide(riskB, riskApr, "sha256:ml-risk", "approved", "second"); herr != nil || !out.Final || out.Status != governance.ApprovalApproved || len(out.Approvers) != 2 || out.Approvers[0] == out.Approvers[1] {
		t.Fatalf("second distinct approver must finalize irreversible: out=%+v err=%v", out, herr)
	}
	if !a.Hub.ApproverEligible(fin) || !a.Hub.ApproverEligible(pay) || !a.Hub.ApproverEligible(bob) {
		t.Fatal("eligible identities rejected")
	}
	if a.Hub.ApproverEligible(dave) || a.Hub.ApproverEligible(hub.Identity{Subject: "fin-approver", DeptID: "it-ops"}) {
		t.Fatal("ineligible identities accepted")
	}
}

func TestR05SLADefaultAndNotifyEndToEnd(t *testing.T) {
	a0, _, _ := r05StartApp(t, nil)
	recDefault := func() *governance.ApprovalRecord {
		r, err := a0.Gov.CreateApproval("task-sla-default", "run-1", "step-1", "tp-x", "alice", "it-ops", "northbound-v1", "trace-sla", &governance.ApprovalRequirement{
			ToolName: "svc.write", ArgsDigest: "sha256:sla-default", IdempotencyKey: "idem-sla-default",
			SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "default sla", Rollback: "revert",
		})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}()
	if recDefault.ExpiresAtMs-recDefault.CreatedAtMs != a0.Cfg.Approvers.ApprovalTTLMs || a0.Cfg.Approvers.ApprovalTTLMs != 120000 {
		t.Fatalf("default sla changed: created=%d expires=%d ttl=%d", recDefault.CreatedAtMs, recDefault.ExpiresAtMs, a0.Cfg.Approvers.ApprovalTTLMs)
	}
	if a0.Cfg.Approval.SLAMs != 0 || a0.Cfg.Approval.RemindBeforeMs != 0 || a0.Cfg.Approvals.Notify.Enabled {
		t.Fatalf("r05 defaults must stay zero/disabled: %+v %+v", a0.Cfg.Approval, a0.Cfg.Approvals.Notify)
	}
	hook := newR05Webhook(t)
	secret := "fixsecret"
	t.Setenv("AGENTOS_TEST_NOTIFY_SECRET", secret)
	a, base, sign := r05StartApp(t, func(cfg *config.Config) {
		cfg.Approval = config.ApprovalConfig{Mode: "precheck", SLAMs: 30000, RemindBeforeMs: 5000}
		cfg.Approvals = config.ApprovalsConfig{Notify: config.NotifyConfig{
			Enabled: true, WebhookURL: hook.srv.URL, WebhookSecretEnv: "AGENTOS_TEST_NOTIFY_SECRET", ReminderIntervalMs: 600000,
		}}
	})
	_ = base
	apr1 := r05Approval(t, a, "alice", "it-ops", "tp-x", "svc.write", "sha256:notify-1", "REVERSIBLE_WRITE", "reversible_write", 1, "notify raw password=fixpass token=fixtok")
	rec1, _, _ := a.Gov.GetApproval(apr1)
	if rec1.ExpiresAtMs-rec1.CreatedAtMs != 30000 {
		t.Fatalf("configured sla not applied: created=%d expires=%d", rec1.CreatedAtMs, rec1.ExpiresAtMs)
	}
	req1 := hook.waitEvent(t, notify.EventApprovalPending, apr1)
	if asStr(req1.header.Get("X-AgentOS-Event")) != notify.EventApprovalPending {
		t.Fatalf("missing event header: %v", req1.header)
	}
	stamp := req1.header.Get("X-AgentOS-Timestamp")
	sig := req1.header.Get("X-AgentOS-Signature")
	if stamp == "" || !strings.HasPrefix(sig, "sha256=") {
		t.Fatalf("missing signature headers: %v", req1.header)
	}
	if !notify.VerifySignature([]byte(secret), stamp, req1.body, sig) {
		t.Fatal("webhook HMAC signature invalid")
	}
	if notify.VerifySignature([]byte(secret), stamp, append(append([]byte(nil), req1.body...), 'x'), sig) {
		t.Fatal("tampered webhook body must not verify")
	}
	var payload map[string]any
	if err := json.Unmarshal(req1.body, &payload); err != nil {
		t.Fatal(err)
	}
	oob := asStr(payload["out_of_band_url"])
	if asStr(payload["event"]) != notify.EventApprovalPending || asStr(payload["approval_id"]) != apr1 || asStr(payload["task_id"]) == "" || asStr(payload["tool_name"]) != "svc.write" || asStr(payload["side_effect"]) != "REVERSIBLE_WRITE" || asStr(payload["required_approvals"]) != "1" {
		t.Fatalf("webhook payload unexpected: %v", payload)
	}
	if expires, ok := payload["expires_at_ms"].(float64); !ok || int64(expires) != rec1.ExpiresAtMs {
		t.Fatalf("webhook expires_at_ms unexpected: %v want %d", payload["expires_at_ms"], rec1.ExpiresAtMs)
	}
	if !strings.Contains(oob, "/hub/v1/oob/approval/"+apr1+"?ticket=") {
		t.Fatalf("oob url unexpected: %s", oob)
	}
	summary := asStr(payload["summary"])
	if !strings.Contains(summary, "approval_id="+apr1) || !strings.Contains(summary, "required_approvals=1") {
		t.Fatalf("redacted summary unexpected: %s", summary)
	}
	bodyText := string(req1.body)
	for _, leaked := range []string{"fixpass", "fixtok", "password=", "token="} {
		if strings.Contains(bodyText, leaked) {
			t.Fatalf("notification leaked %q: %s", leaked, bodyText)
		}
	}
	resp, err := http.Get(oob)
	if err != nil {
		t.Fatalf("oob link request failed: %v", err)
	}
	oobBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(oobBody), apr1) {
		t.Fatalf("oob link invalid: %d %s", resp.StatusCode, string(oobBody))
	}
	pepReq := &pb.ApprovalRequest{
		ApprovalId: "apr-rem-r05", TaskId: "task-rem-r05", StepId: "step-rem", ToolName: "svc.write",
		ArgsDigest: "sha256:rem-r05", IdempotencyKey: "idem-rem-r05", Risk: "reversible_write",
		ExpiresAtMs: time.Now().Add(3 * time.Second).UnixMilli(),
	}
	if _, err := a.Gov.CreateApprovalFromPEPForTrigger("tp-x", pepReq, "alice", "it-ops", "northbound-v1", "trace-rem", ""); err != nil {
		t.Fatal(err)
	}
	hook.waitEvent(t, notify.EventApprovalPending, "apr-rem-r05")
	if sent := a.Hub.CheckApprovalReminders(); sent != 1 {
		t.Fatalf("reminder sent=%d want 1", sent)
	}
	remReq := hook.waitEvent(t, notify.EventApprovalReminder, "apr-rem-r05")
	var remPayload map[string]any
	if err := json.Unmarshal(remReq.body, &remPayload); err != nil {
		t.Fatal(err)
	}
	if asStr(remPayload["event"]) != notify.EventApprovalReminder || !strings.Contains(asStr(remPayload["out_of_band_url"]), "/hub/v1/oob/approval/apr-rem-r05?ticket=") {
		t.Fatalf("reminder payload unexpected: %v", remPayload)
	}
	if sent := a.Hub.CheckApprovalReminders(); sent != 0 {
		t.Fatalf("reminder must be deduplicated, sent=%d", sent)
	}
	if events := hook.eventsFor("apr-rem-r05"); len(events) != 2 {
		t.Fatalf("reminder dedup mismatch: %v", events)
	}
	snap := obs.SnapshotNow()
	for _, l := range snap.RecentLogs {
		raw, _ := json.Marshal(l)
		if strings.Contains(string(raw), "fixpass") || strings.Contains(string(raw), secret) || strings.Contains(string(raw), "fixtok") {
			t.Fatalf("observability log leaked sensitive data: %s", raw)
		}
	}
	recs, _ := a.Audit.List(500)
	for _, r := range recs {
		if strings.Contains(r.Detail, "fixpass") || strings.Contains(r.Detail, "fixtok") {
			t.Fatalf("audit leaked raw summary: %s", r.Detail)
		}
	}
	_ = sign
}

func TestR05NotifyDisabledNoDelivery(t *testing.T) {
	hook := newR05Webhook(t)
	a, _, _ := r05StartApp(t, func(cfg *config.Config) {
		cfg.Approval = config.ApprovalConfig{Mode: "precheck", SLAMs: 30000, RemindBeforeMs: 5000}
		cfg.Approvals = config.ApprovalsConfig{Notify: config.NotifyConfig{Enabled: false, WebhookURL: hook.srv.URL, WebhookSecretEnv: "AGENTOS_TEST_NOTIFY_SECRET"}}
	})
	apr := r05Approval(t, a, "alice", "it-ops", "tp-x", "svc.write", "sha256:disabled-1", "REVERSIBLE_WRITE", "reversible_write", 1, "disabled notify")
	a.Hub.CheckApprovalReminders()
	time.Sleep(250 * time.Millisecond)
	if hook.count() != 0 {
		t.Fatalf("notify disabled must not deliver anything, got %d", hook.count())
	}
	_ = apr
	t.Setenv("AGENTOS_TEST_MISSING_NOTIFY_SECRET", "")
	cfg, _ := r05ConfigAndSigner(t, func(cfg *config.Config) {
		cfg.Approvals = config.ApprovalsConfig{Notify: config.NotifyConfig{Enabled: true, WebhookURL: hook.srv.URL, WebhookSecretEnv: "AGENTOS_TEST_MISSING_NOTIFY_SECRET"}}
	})
	if _, err := app.New(cfg, app.Options{TemporalDisabled: true, ControlDisabled: true}); err == nil || !strings.Contains(err.Error(), "AGENTOS_TEST_MISSING_NOTIFY_SECRET") {
		t.Fatalf("enabled webhook without secret env must fail closed: %v", err)
	}
}

func TestR05NotifyAsyncBypassDoesNotBlockApproval(t *testing.T) {
	hit := make(chan struct{}, 8)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case hit <- struct{}{}:
		default:
		}
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	defer unblock()
	t.Setenv("AGENTOS_TEST_NOTIFY_SECRET", "async-secret")
	a, _, sign := r05StartApp(t, func(cfg *config.Config) {
		cfg.Approval = config.ApprovalConfig{Mode: "precheck", SLAMs: 30000, RemindBeforeMs: 5000}
		cfg.Approvals = config.ApprovalsConfig{Notify: config.NotifyConfig{Enabled: true, WebhookURL: srv.URL, WebhookSecretEnv: "AGENTOS_TEST_NOTIFY_SECRET", ReminderIntervalMs: 600000}}
	})
	start := time.Now()
	apr1 := r05Approval(t, a, "alice", "it-ops", "tp-x", "svc.write", "sha256:async-1", "REVERSIBLE_WRITE", "reversible_write", 1, "async one")
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("approval creation blocked on notification: %v", d)
	}
	select {
	case <-hit:
	case <-time.After(3 * time.Second):
		t.Fatal("webhook worker never started delivery")
	}
	bobTok := sign("bob", "it-ops", []string{"approver"}, []string{"svc.read", "svc.write"}, "S2", "jti-bob-async")
	bob := r05Ident(t, a, bobTok)
	start = time.Now()
	out, herr := a.Hub.DecideApproval(context.Background(), bob, hub.ApprovalDecisionRequest{
		ApprovalID: apr1, ArgsDigest: "sha256:async-1", Decision: "approved", Comment: "decide while webhook blocked",
	})
	if herr != nil || !out.Final || out.Status != governance.ApprovalApproved {
		t.Fatalf("approval decision failed while webhook blocked: out=%+v err=%v", out, herr)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("approval decision blocked on notification: %v", d)
	}
	start = time.Now()
	_ = r05Approval(t, a, "alice", "it-ops", "tp-x", "svc.write", "sha256:async-2", "REVERSIBLE_WRITE", "reversible_write", 1, "async two")
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("second approval creation blocked on notification: %v", d)
	}
	unblock()
	rec, ok, err := a.Gov.GetApproval(apr1)
	if err != nil || !ok || rec.Status != governance.ApprovalApproved {
		t.Fatalf("approved state lost: %+v %v", rec, err)
	}
}
