package tests

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/callback"
	"agentos/core/config"
	"agentos/core/hub"
	"agentos/core/store"
	"agentos/northbound"
)

var cbTestSecretRaw = bytes.Repeat([]byte{0x42}, 32)
var cbTestBearer = "cb-test-bearer-value"

func cbTestSecretB64() string {
	return base64.RawURLEncoding.EncodeToString(cbTestSecretRaw)
}

type cbReceived struct {
	Kind             string
	Headers          http.Header
	Body             []byte
	JSON             map[string]any
	SigValid         bool
	Bearer           string
	CallbackID       string
	DeliveryID       string
	Seq              string
	Attempt          string
	NotificationType string
	ChallengeID      string
	Timestamp        string
	Path             string
	ReceivedAt       time.Time
}

type cbReceiver struct {
	mu                sync.Mutex
	server            *httptest.Server
	caFile            string
	port              int
	secret            []byte
	challengeMode     string
	challengeStatusFn func(int) int
	notifyStatusFn    func(int, cbReceived) int
	retryAfter        string
	challengeCount    int
	notifyCount       int
	requests          []cbReceived
	challengeCh       chan cbReceived
	notifyCh          chan cbReceived
}

func genCallbackTestCert(t *testing.T) ([]byte, tls.Certificate) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "callback-test-ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, DNSNames: []string{"localhost"},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	return caPEM, tls.Certificate{Certificate: [][]byte{leafDER, caDER}, PrivateKey: leafKey}
}

func newCallbackReceiver(t *testing.T) *cbReceiver {
	t.Helper()
	caPEM, cert := genCallbackTestCert(t)
	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	r := &cbReceiver{
		caFile: caFile, challengeMode: "ok", secret: append([]byte(nil), cbTestSecretRaw...),
		challengeCh: make(chan cbReceived, 32), notifyCh: make(chan cbReceived, 128),
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(r.serve))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	r.server = srv
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	r.port = port
	t.Cleanup(srv.Close)
	return r
}

func (r *cbReceiver) hookURL() string { return r.server.URL + "/hooks/dubhe" }

func (r *cbReceiver) setSecret(raw []byte) {
	r.mu.Lock()
	r.secret = append([]byte(nil), raw...)
	r.mu.Unlock()
}
func (r *cbReceiver) hostPort() string {
	return fmt.Sprintf("127.0.0.1:%d", r.port)
}

func (r *cbReceiver) setChallengeMode(mode string) {
	r.mu.Lock()
	r.challengeMode = mode
	r.mu.Unlock()
}

func (r *cbReceiver) setChallengeStatusFn(fn func(int) int) {
	r.mu.Lock()
	r.challengeStatusFn = fn
	r.mu.Unlock()
}

func (r *cbReceiver) setNotifyStatusFn(fn func(int, cbReceived) int) {
	r.mu.Lock()
	r.notifyStatusFn = fn
	r.mu.Unlock()
}

func (r *cbReceiver) setRetryAfter(v string) {
	r.mu.Lock()
	r.retryAfter = v
	r.mu.Unlock()
}

func (r *cbReceiver) counts() (int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.challengeCount, r.notifyCount
}

func (r *cbReceiver) received() []cbReceived {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]cbReceived(nil), r.requests...)
}

func (r *cbReceiver) verifySig(ts string, body []byte, sig string) bool {
	r.mu.Lock()
	secret := append([]byte(nil), r.secret...)
	r.mu.Unlock()
	if len(secret) == 0 || ts == "" || !strings.HasPrefix(sig, "sha256=") {
		return false
	}
	got, err := hex.DecodeString(strings.TrimPrefix(sig, "sha256="))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	return subtle.ConstantTimeCompare(got, mac.Sum(nil)) == 1
}

func (r *cbReceiver) serve(w http.ResponseWriter, rq *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(rq.Body, 1<<20))
	rec := cbReceived{Headers: rq.Header.Clone(), Body: body, JSON: map[string]any{}, Path: rq.URL.Path, ReceivedAt: time.Now()}
	rec.Bearer = strings.TrimPrefix(rq.Header.Get("Authorization"), "Bearer ")
	_ = json.Unmarshal(body, &rec.JSON)
	rec.Kind, _ = rec.JSON["kind"].(string)
	rec.CallbackID = rq.Header.Get("X-Dubhe-Callback-Id")
	rec.DeliveryID = rq.Header.Get("X-Dubhe-Delivery-Id")
	rec.Seq = rq.Header.Get("X-Dubhe-Seq")
	rec.Attempt = rq.Header.Get("X-Dubhe-Attempt")
	rec.NotificationType = rq.Header.Get("X-Dubhe-Notification-Type")
	rec.ChallengeID = rq.Header.Get("X-Dubhe-Challenge-Id")
	rec.Timestamp = rq.Header.Get("X-Dubhe-Timestamp")
	rec.SigValid = r.verifySig(rec.Timestamp, body, rq.Header.Get("X-Dubhe-Signature"))
	r.mu.Lock()
	r.requests = append(r.requests, rec)
	if rec.NotificationType == "challenge" || rec.Kind == "challenge" {
		r.challengeCount++
		mode := r.challengeMode
		stFn := r.challengeStatusFn
		count := r.challengeCount
		r.mu.Unlock()
		r.serveChallenge(w, rec, mode, stFn, count)
		r.sendCh(r.challengeCh, rec)
		return
	}
	r.notifyCount++
	stFn := r.notifyStatusFn
	retry := r.retryAfter
	count := r.notifyCount
	r.mu.Unlock()
	status := 200
	if stFn != nil {
		status = stFn(count, rec)
	}
	if status == 429 && retry != "" {
		w.Header().Set("Retry-After", retry)
	}
	if status == 302 {
		w.Header().Set("Location", "https://127.0.0.1:1/redirected")
		w.WriteHeader(302)
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte("ok"))
	r.sendCh(r.notifyCh, rec)
}

func (r *cbReceiver) serveChallenge(w http.ResponseWriter, rec cbReceived, mode string, stFn func(int) int, count int) {
	status := 200
	if stFn != nil {
		status = stFn(count)
	}
	switch mode {
	case "slow":
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_ = json.NewEncoder(w).Encode(map[string]any{"challenge_id": rec.JSON["challenge_id"], "nonce": rec.JSON["nonce"]})
	case "wrong_nonce":
		w.WriteHeader(200)
		_ = json.NewEncoder(w).Encode(map[string]any{"challenge_id": rec.JSON["challenge_id"], "nonce": "wrong-nonce"})
	case "bad_json":
		w.WriteHeader(200)
		_, _ = w.Write([]byte("not json"))
	case "http500":
		w.WriteHeader(500)
	case "http400":
		w.WriteHeader(400)
	case "redirect":
		w.Header().Set("Location", "https://127.0.0.1:1/redirect")
		w.WriteHeader(302)
	default:
		if status != 200 {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_ = json.NewEncoder(w).Encode(map[string]any{"challenge_id": rec.JSON["challenge_id"], "nonce": rec.JSON["nonce"]})
	}
}

func (r *cbReceiver) sendCh(ch chan cbReceived, rec cbReceived) {
	select {
	case ch <- rec:
	default:
	}
}

func (r *cbReceiver) waitChallenge(t *testing.T, timeout time.Duration) cbReceived {
	t.Helper()
	select {
	case v := <-r.challengeCh:
		return v
	case <-time.After(timeout):
		t.Fatal("timeout waiting for challenge request")
		return cbReceived{}
	}
}

func (r *cbReceiver) waitNotify(t *testing.T, timeout time.Duration) cbReceived {
	t.Helper()
	select {
	case v := <-r.notifyCh:
		return v
	case <-time.After(timeout):
		t.Fatal("timeout waiting for callback notification")
		return cbReceived{}
	}
}

func (r *cbReceiver) expectNoNotify(t *testing.T, wait time.Duration) {
	t.Helper()
	select {
	case v := <-r.notifyCh:
		t.Fatalf("unexpected callback notification: %+v", v)
	case <-time.After(wait):
	}
}

type cbTestEnv struct {
	cfg *config.Config
	st  *store.Store
	au  *audit.Logger
	svc *callback.Service
}

func newCallbackTestEnv(t *testing.T, recv *cbReceiver, mutate func(*config.CallbackPushConfig)) *cbTestEnv {
	t.Helper()
	cfg := baseCoreConfig(t)
	cp := &cfg.Security.CallbackPush
	cp.Enabled = true
	cp.AllowedPorts = []int{443, recv.port}
	cp.AllowPrivate = true
	cp.AllowedPrivateHosts = []string{recv.hostPort()}
	cp.CAFile = recv.caFile
	cp.ChallengeTTLMs = 5000
	cp.SubscriptionTTLMs = 60000
	cp.ConnectTimeoutMs = 1000
	cp.RequestTimeoutMs = 1500
	cp.MaxAttempts = 3
	cp.BackoffBaseMs = 10
	cp.BackoffMaxMs = 40
	cp.MaxQueueDepth = 8
	cp.MaxQueueAgeMs = 60000
	cp.RateLimitPerMin = 600
	cp.GlobalRateLimitPerMin = 6000
	cp.MaxInFlight = 1
	cp.MaxInFlightGlobal = 16
	cp.MaxSubscriptionsPerSubject = 4
	cp.ChallengeRateLimitPer10Min = 50
	cp.MaxBodyBytes = 262144
	cp.SecretKeyFile = filepath.Join(cfg.DataDir, "callback-push.key")
	if mutate != nil {
		mutate(cp)
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	au := audit.New(st)
	svc, err := callback.New(callback.Options{
		Cfg: *cp, CoreID: "hub-a", Store: st, Audit: au, Tick: 8 * time.Millisecond,
		ChallengeBackoffs: []time.Duration{5 * time.Millisecond, 5 * time.Millisecond},
		Jitter:            func(attempt int, base time.Duration) time.Duration { return base },
	})
	if err != nil {
		_ = st.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		svc.Stop()
		_ = st.Close()
	})
	return &cbTestEnv{cfg: cfg, st: st, au: au, svc: svc}
}

func setupCallbackHub(t *testing.T, recv *cbReceiver, mutate func(*config.CallbackPushConfig)) (*cbTestEnv, *stubBackend, *tls.Config, string) {
	t.Helper()
	env := newCallbackTestEnv(t, recv, mutate)
	_, _, stub, tlsCfg, base := newTestHubServer(t, func(o *northbound.Options) {
		o.Callback = env.svc
		o.PollInterval = 10 * time.Millisecond
	})
	return env, stub, tlsCfg, base
}

func registerCallbackFlow(t *testing.T, recv *cbReceiver, base string, tlsCfg *tls.Config, token, clientID string, decl hub.CallbackDeclaration) (*northbound.WSConn, string, map[string]any) {
	t.Helper()
	conn, welcome := wsHelloCallback(t, base, tlsCfg, token, clientID, &decl, nil)
	cbw := callbackWelcomeOf(welcome)
	if cbw["state"] != hub.CallbackStateChallengePending {
		t.Fatalf("welcome callback state=%v want challenge_pending: %v", cbw["state"], cbw)
	}
	chReq := recv.waitChallenge(t, 3*time.Second)
	if !chReq.SigValid {
		t.Fatal("challenge signature invalid")
	}
	if chReq.Bearer != cbTestBearer || chReq.NotificationType != "challenge" || chReq.ChallengeID == "" {
		t.Fatalf("challenge headers unexpected: %+v", chReq)
	}
	callbackID := strAny(cbw["callback_id"])
	status := wsWaitType(t, conn, 3*time.Second, northbound.TypeCallbackStatus, func(p map[string]any) bool {
		return strAny(p["callback_id"]) == callbackID && strAny(p["state"]) == hub.CallbackStateActive
	})
	if status["reason"] != "challenge_verified" {
		t.Fatalf("callback.status reason=%v", status["reason"])
	}
	return conn, callbackID, cbw
}

func callbackTestDecl(urlStr string, types, topics []string, filters map[string]any) hub.CallbackDeclaration {
	return hub.CallbackDeclaration{
		URL:        urlStr,
		Credential: &hub.CallbackCredential{HMACSecret: cbTestSecretB64(), BearerToken: cbTestBearer},
		Notify:     &hub.CallbackNotify{Types: types, Topics: topics, Filters: filters},
	}
}

func wsHelloCallback(t *testing.T, base string, tlsCfg *tls.Config, token, clientID string, decl *hub.CallbackDeclaration, caps *northbound.HelloCapabilities) (*northbound.WSConn, map[string]any) {
	t.Helper()
	conn := rawWSCall(t, base, tlsCfg, token)
	payload := map[string]any{"client_id": clientID, "client_type": "other", "idp_token": token}
	if caps != nil {
		payload["capabilities"] = caps
	}
	if decl != nil {
		payload["callback"] = decl
	}
	rawSendEnv(t, conn, northbound.TypeClientHello, "hello-1", payload)
	reply := rawReadEnv(t, conn, 5*time.Second)
	if reply["type"] != northbound.TypeServerWelcome {
		t.Fatalf("unexpected hello reply: %v", reply)
	}
	out, _ := reply["payload"].(map[string]any)
	return conn, out
}

func wsWaitType(t *testing.T, conn *northbound.WSConn, timeout time.Duration, typ string, pred func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		_ = conn.SetReadDeadline(deadline)
		raw, err := conn.ReadText()
		if err != nil {
			t.Fatalf("ws wait %s: %v", typ, err)
		}
		var env map[string]any
		if json.Unmarshal(raw, &env) != nil {
			continue
		}
		if env["type"] != typ {
			continue
		}
		payload, _ := env["payload"].(map[string]any)
		if pred != nil && !pred(payload) {
			continue
		}
		return payload
	}
}

func callbackWelcomeOf(welcome map[string]any) map[string]any {
	cb, _ := welcome["callback"].(map[string]any)
	if cb == nil {
		return map[string]any{}
	}
	return cb
}

func callbackState(t *testing.T, base string, tlsCfg *tls.Config, token, callbackID string) (string, map[string]any) {
	t.Helper()
	body, status := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/callbacks", token, nil)
	if status != 200 {
		t.Fatalf("GET /callbacks status=%d body=%v", status, body)
	}
	list, _ := body["callbacks"].([]any)
	for _, raw := range list {
		m, _ := raw.(map[string]any)
		if m != nil && m["callback_id"] == callbackID {
			return strAny(m["state"]), m
		}
	}
	return "", nil
}

func waitCallbackState(t *testing.T, base string, tlsCfg *tls.Config, token, callbackID, want string, timeout time.Duration) map[string]any {
	t.Helper()
	var out map[string]any
	waitUntil(t, timeout, "callback state "+want, func() bool {
		st, m := callbackState(t, base, tlsCfg, token, callbackID)
		if st == want {
			out = m
			return true
		}
		return false
	})
	return out
}

func waitPullState(t *testing.T, base string, tlsCfg *tls.Config, token, callbackID string, seq int64, state string, timeout time.Duration) map[string]any {
	t.Helper()
	var out map[string]any
	waitUntil(t, timeout, "pull state "+state, func() bool {
		body, status := restCall(t, base, tlsCfg, http.MethodGet, "/hub/v1/notifications?callback_id="+callbackID+"&since_seq=0&limit=200", token, nil)
		if status != 200 {
			return false
		}
		for _, raw := range asList(body["events"]) {
			m, _ := raw.(map[string]any)
			if m != nil && toFloat(m["seq"]) == float64(seq) && strAny(m["delivery_state"]) == state {
				out = m
				return true
			}
		}
		return false
	})
	return out
}

func callbackAuditRecords(au *audit.Logger) []audit.Record {
	recs, _ := au.List(0)
	out := []audit.Record{}
	for _, r := range recs {
		if r.EventType == audit.TypeCallback {
			out = append(out, r)
		}
	}
	return out
}

func callbackAuditDecisions(au *audit.Logger) []string {
	out := []string{}
	for _, r := range callbackAuditRecords(au) {
		out = append(out, r.Decision)
	}
	return out
}

func callbackAuditDetails(t *testing.T, au *audit.Logger) []map[string]any {
	t.Helper()
	out := []map[string]any{}
	for _, r := range callbackAuditRecords(au) {
		d := map[string]any{}
		if err := json.Unmarshal([]byte(r.Detail), &d); err != nil {
			t.Fatalf("callback audit detail not JSON: %q err=%v", r.Detail, err)
		}
		d["_decision"] = r.Decision
		out = append(out, d)
	}
	return out
}

func hasDecision(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func countDecision(list []string, want string) int {
	n := 0
	for _, v := range list {
		if v == want {
			n++
		}
	}
	return n
}

func triggerTaskTerminal(stub *stubBackend, requester, dept, taskID, sens string) {
	stub.AppendEvent("tasks", sens, requester, dept, taskID, "", map[string]any{
		"task_id": taskID, "state": "succeeded", "status": "succeeded", "run_id": "run-1",
		"terminal": true, "summary": "done", "manifest_id": "mf-1", "manifest_hash": "sha256:mf1",
		"artifacts": []map[string]any{}, "audit_receipt": map[string]any{"audit_id": "aud-1", "seq": 1, "record_hash": "sha256:x"},
		"steps": []map[string]any{{"step_id": "s1", "tool_name": "tool.raw", "params": map[string]any{"secret_arg": "raw"}}},
	})
}

func triggerApprovalPending(stub *stubBackend, requester, dept, taskID, approvalID, sens string) {
	stub.AppendEvent("approvals", sens, requester, dept, taskID, approvalID, map[string]any{
		"approval_id": approvalID, "task_id": taskID, "run_id": "run-1", "step_id": "step-2",
		"tool_name": "svc.write_item", "risk": "reversible_write", "args_digest": "sha256:args",
		"summary": "approve me", "request_summary": "approve me", "impact": "impact", "rollback": "rollback",
		"required_approvals": 1, "expires_at_ms": int64(1798560000000), "status": "pending",
		"requester": requester, "dept_id": dept, "side_effect": "REVERSIBLE_WRITE",
		"ticket": "TICKET-SHOULD-NOT-LEAK", "out_of_band_url": "https://hub.local/oob?ticket=x",
	})
}
