package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/shared/obs"
)

func TestR05NotifyWebhookHMACRetryRedaction(t *testing.T) {
	secret := "notify-test-secret"
	var mu sync.Mutex
	var bodies [][]byte
	var sigs []string
	var stamps []string
	attempts := 0
	done := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		attempts++
		n := attempts
		bodies = append(bodies, raw)
		sigs = append(sigs, r.Header.Get("X-AgentOS-Signature"))
		stamps = append(stamps, r.Header.Get("X-AgentOS-Timestamp"))
		mu.Unlock()
		if n < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		select {
		case done <- struct{}{}:
		default:
		}
	}))
	defer srv.Close()
	svc := New(Options{WebhookURL: srv.URL, WebhookSecret: secret, MaxAttempts: 4, BackoffMs: 5, TimeoutMs: 1000})
	defer svc.Close()
	oob := "https://hub.example/hub/v1/oob/approval/apr-1?ticket=opaque-ticket"
	notice := BuildNotice(EventApprovalPending, Input{
		ApprovalID: "apr-1", TaskID: "task-1", StepID: "step-1", ToolName: "svc.write",
		Risk: "reversible_write", SideEffect: "REVERSIBLE_WRITE", DeptID: "it-ops",
		RequiredApprovals: 1, ExpiresAtMs: 1730000000000, OutOfBandURL: oob,
	})
	notice.Summary = "raw password=fixpass token=fixtok"
	if !svc.Notify(notice) {
		t.Fatal("enqueue failed")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting webhook")
	}
	mu.Lock()
	defer mu.Unlock()
	if attempts != 3 {
		t.Fatalf("attempts=%d want 3", attempts)
	}
	for i := range bodies {
		if !VerifySignature([]byte(secret), stamps[i], bodies[i], sigs[i]) {
			t.Fatalf("attempt %d signature invalid", i)
		}
		if VerifySignature([]byte(secret), stamps[i], append(append([]byte(nil), bodies[i]...), 'x'), sigs[i]) {
			t.Fatalf("tampered body must not verify")
		}
	}
	body := string(bodies[2])
	for _, leaked := range []string{"fixpass", "fixtok", "password"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("webhook body leaked %q: %s", leaked, body)
		}
	}
	var payload map[string]any
	if err := json.Unmarshal(bodies[2], &payload); err != nil {
		t.Fatal(err)
	}
	if payload["event"] != EventApprovalPending || payload["approval_id"] != "apr-1" || payload["out_of_band_url"] != oob {
		t.Fatalf("payload unexpected: %v", payload)
	}
	summary, _ := payload["summary"].(string)
	if !strings.Contains(summary, "approval_id=apr-1") || !strings.Contains(summary, "required_approvals=1") {
		t.Fatalf("summary unexpected: %q", summary)
	}
	snap := obs.SnapshotNow()
	for _, l := range snap.RecentLogs {
		raw, _ := json.Marshal(l)
		if strings.Contains(string(raw), "fixpass") || strings.Contains(string(raw), secret) {
			t.Fatalf("notify log leaked sensitive data: %s", raw)
		}
	}
	bad := Notice{Event: EventApprovalPending, ApprovalID: "apr-bad", OutOfBandURL: "javascript:alert(1)"}
	if prepared := Prepare(bad); prepared.OutOfBandURL != "" {
		t.Fatalf("non-http oob url must be dropped: %q", prepared.OutOfBandURL)
	}
	if VerifySignature([]byte(secret), stamps[0], bodies[0], "sha256=deadbeef") {
		t.Fatal("invalid signature must not verify")
	}
}

func TestR05NotifyRetryExhaustedBackoff(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	var times []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		times = append(times, time.Now())
		mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	svc := New(Options{WebhookURL: srv.URL, WebhookSecret: "s", MaxAttempts: 3, BackoffMs: 25, TimeoutMs: 1000})
	defer svc.Close()
	start := time.Now()
	if !svc.Notify(BuildNotice(EventApprovalPending, Input{ApprovalID: "apr-retry", TaskID: "task-r", ToolName: "svc.write", RequiredApprovals: 1, ExpiresAtMs: 1})) {
		t.Fatal("enqueue failed")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n := attempts
		mu.Unlock()
		if n >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting retries attempts=%d", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if attempts != 3 {
		t.Fatalf("attempts=%d want 3", attempts)
	}
	if elapsed := times[2].Sub(start); elapsed < 50*time.Millisecond {
		t.Fatalf("backoff too fast: %v", elapsed)
	}
}

type fakeIMSender struct {
	mu    sync.Mutex
	calls map[string]int
	texts []string
}

func (f *fakeIMSender) SendText(ctx context.Context, chatID, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[chatID]++
	f.texts = append(f.texts, chatID+"|"+text)
	if chatID == "chat-1" && f.calls[chatID] == 1 {
		return "", errors.New("temporary failure")
	}
	return "msg-1", nil
}

func TestR05NotifyIMReuseRetry(t *testing.T) {
	fake := &fakeIMSender{calls: map[string]int{}}
	svc := New(Options{IMTargets: []string{"chat-1", "chat-2"}, IMSender: fake, MaxAttempts: 2, BackoffMs: 5, TimeoutMs: 1000})
	defer svc.Close()
	oob := "https://hub.example/hub/v1/oob/approval/apr-im?ticket=tk"
	notice := BuildNotice(EventApprovalReminder, Input{
		ApprovalID: "apr-im", TaskID: "task-im", ToolName: "svc.write", Risk: "reversible_write",
		SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, ApprovedCount: 0, ExpiresAtMs: 123, OutOfBandURL: oob,
	})
	notice.Summary = "raw secret=fixsec1"
	if !svc.Notify(notice) {
		t.Fatal("enqueue failed")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		fake.mu.Lock()
		done := fake.calls["chat-1"] >= 2 && fake.calls["chat-2"] >= 1
		fake.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timeout waiting im delivery")
		}
		time.Sleep(10 * time.Millisecond)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.calls["chat-1"] != 2 || fake.calls["chat-2"] != 1 {
		t.Fatalf("calls unexpected: %v", fake.calls)
	}
	for _, txt := range fake.texts {
		if strings.Contains(txt, "fixsec1") || strings.Contains(txt, "secret=") {
			t.Fatalf("im text leaked: %s", txt)
		}
		if !strings.Contains(txt, "approval_id=apr-im") || !strings.Contains(txt, oob) {
			t.Fatalf("im text missing fields: %s", txt)
		}
	}
}

func TestR05NotifyNonBlockingEnqueue(t *testing.T) {
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	arrived := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case arrived <- struct{}{}:
		default:
		}
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	svc := New(Options{WebhookURL: srv.URL, WebhookSecret: "s", MaxAttempts: 1, TimeoutMs: 5000, QueueSize: 2})
	defer svc.Close()
	start := time.Now()
	if !svc.Notify(BuildNotice(EventApprovalPending, Input{ApprovalID: "apr-nb", TaskID: "task-nb", ToolName: "svc.write", RequiredApprovals: 1, ExpiresAtMs: 1})) {
		t.Fatal("enqueue failed")
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Fatalf("enqueue blocked: %v", time.Since(start))
	}
	select {
	case <-arrived:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not reach webhook")
	}
	start2 := time.Now()
	for i := 0; i < 2; i++ {
		if !svc.Notify(BuildNotice(EventApprovalPending, Input{ApprovalID: fmt.Sprintf("apr-nb-%d", i), TaskID: "task-nb", ToolName: "svc.write", RequiredApprovals: 1, ExpiresAtMs: 1})) {
			t.Fatalf("enqueue %d failed", i)
		}
	}
	if time.Since(start2) > 200*time.Millisecond {
		t.Fatalf("enqueue while worker blocked took too long: %v", time.Since(start2))
	}
	if svc.Notify(BuildNotice(EventApprovalPending, Input{ApprovalID: "apr-nb-drop", TaskID: "task-nb", ToolName: "svc.write", RequiredApprovals: 1, ExpiresAtMs: 1})) {
		t.Fatal("expected queue-full drop to return false")
	}
	unblock()
}
