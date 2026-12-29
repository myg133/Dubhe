package tests

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/hub"
	"agentos/northbound"
)

type readAuditCapture struct {
	mu    sync.Mutex
	reads []capturedReadAudit
}

type capturedReadAudit struct {
	ident hub.Identity
	rec   hub.AuthReadRecord
}

type readAuditCaptureBackend struct {
	*stubBackend
	capture *readAuditCapture
}

func (b *readAuditCaptureBackend) RecordAuthRead(ident hub.Identity, rec hub.AuthReadRecord) {
	b.capture.mu.Lock()
	b.capture.reads = append(b.capture.reads, capturedReadAudit{ident: ident, rec: rec})
	b.capture.mu.Unlock()
}

func (c *readAuditCapture) snapshot() []capturedReadAudit {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]capturedReadAudit, len(c.reads))
	copy(out, c.reads)
	return out
}

func newReadAuditServer(t *testing.T, every int) (*httptest.Server, *readAuditCapture) {
	t.Helper()
	stub := newStubBackend()
	stub.tokens["ext-token"] = hub.Identity{
		Subject: "host-agent/arch-ops", DeptID: "it-ops", Roles: []string{"requester"},
		MaxSensitivity: "S1", JTI: "jti-read-ext",
	}
	stub.tokens["console-token"] = hub.Identity{
		Subject: "user/it-ops", DeptID: "it-ops", Roles: []string{"platform_ops"},
		MaxSensitivity: "S1", JTI: "jti-read-console",
	}
	cap := &readAuditCapture{}
	backend := &readAuditCaptureBackend{stubBackend: stub, capture: cap}
	srv := northbound.NewServer(northbound.Options{
		Backend: backend, MaxMessageBytes: 4096, MaxUploadBytes: 512, MaxSubscriptions: 2,
		PollInterval: 15 * time.Millisecond, SessionTTL: 5 * time.Minute, UploadDir: t.TempDir(),
		ConsoleReadAuditSampleEvery: every,
	})
	ts := httptest.NewServer(srv)
	srv.SetBaseURL(ts.URL)
	t.Cleanup(func() {
		ts.Close()
		srv.Stop()
	})
	return ts, cap
}

func readAuditHTTP(t *testing.T, method, url, token, clientID string, body string) (int, http.Header, []byte) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if clientID != "" {
		req.Header.Set("X-Client-Id", clientID)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, raw
}

func TestAuthReadAuditExternalGET(t *testing.T) {
	a, base, mint := startR14App(t)
	extTok := mint("read-ext", "host-agent/arch-ops", "it-ops", []string{"requester"}, []string{"hub.situation.read"}, "S1")
	status, hdr, raw := readAuditHTTP(t, http.MethodGet, base+"/hub/v1/situation?system_id=cabin1-vm&ticket=secret-ticket&idp_token=secret-idp-token&anomaly_status=open", extTok, "", "")
	if status != http.StatusOK {
		t.Fatalf("situation read status=%d body=%s", status, string(raw))
	}
	corr := hdr.Get("X-Correlation-Id")
	if corr == "" || hdr.Get("X-Trace-Id") != corr {
		t.Fatalf("correlation headers unexpected: corr=%q trace=%q", corr, hdr.Get("X-Trace-Id"))
	}
	recs, err := a.Audit.List(0)
	if err != nil {
		t.Fatal(err)
	}
	var found []audit.Record
	for _, rec := range recs {
		if rec.EventType == audit.TypeAuth && rec.Decision == "allowed" && rec.TraceID == corr {
			found = append(found, rec)
		}
	}
	if len(found) != 1 {
		t.Fatalf("external GET must write exactly one auth/allowed record, got %d", len(found))
	}
	rec := found[0]
	if rec.RequesterID != "host-agent/arch-ops" || rec.DeptID != "it-ops" || rec.TokenID != "jti-r14-read-ext" {
		t.Fatalf("read audit identity fields unexpected: %+v", rec)
	}
	if rec.Principal == nil || rec.Principal.UserID != "host-agent/arch-ops" || rec.Principal.ClientID != "" || rec.Principal.AgentID != "northbound" {
		t.Fatalf("read audit principal unexpected: %+v", rec.Principal)
	}
	if len(rec.ActChain) != 2 || rec.ActChain[0] != "host-agent/arch-ops" || rec.ActChain[1] != "agentos-core" {
		t.Fatalf("read audit act_chain unexpected: %v", rec.ActChain)
	}
	detail := map[string]any{}
	if err := json.Unmarshal([]byte(rec.Detail), &detail); err != nil {
		t.Fatalf("read audit detail is not structured JSON: %q err=%v", rec.Detail, err)
	}
	if len(detail) != 8 {
		t.Fatalf("read audit detail must contain exactly eight structured fields, got %v", detail)
	}
	for _, key := range []string{"principal", "dept_id", "method", "path", "query", "status", "correlation_id", "bytes"} {
		if _, ok := detail[key]; !ok {
			t.Fatalf("read audit detail missing field %q: %v", key, detail)
		}
	}
	if detail["principal"] != "host-agent/arch-ops" || detail["dept_id"] != "it-ops" || detail["method"] != http.MethodGet ||
		detail["path"] != "/hub/v1/situation" || detail["status"] != float64(http.StatusOK) || detail["correlation_id"] != corr {
		t.Fatalf("read audit detail mismatch: %v", detail)
	}
	if detail["bytes"] != float64(len(raw)) {
		t.Fatalf("read audit bytes=%v want %d", detail["bytes"], len(raw))
	}
	wantQuery := "anomaly_status=open&idp_token=<redacted>&system_id=cabin1-vm&ticket=<redacted>"
	if detail["query"] != wantQuery {
		t.Fatalf("read audit query summary=%q want %q", detail["query"], wantQuery)
	}
	if strings.Contains(rec.Detail, "secret-ticket") || strings.Contains(rec.Detail, "secret-idp-token") {
		t.Fatalf("read audit detail leaked query secret: %s", rec.Detail)
	}
	verify, err := a.Audit.Verify()
	if err != nil || !verify.Valid || verify.Count != len(recs) {
		t.Fatalf("audit chain invalid after read audit: %+v err=%v", verify, err)
	}

	status, hdr, raw = readAuditHTTP(t, http.MethodGet, base+"/hub/v1/situation", "", "", "")
	if status != http.StatusUnauthorized || !strings.Contains(string(raw), hub.CodeAuthInvalid) {
		t.Fatalf("unauthenticated GET must stay 401: status=%d body=%s", status, string(raw))
	}
	deniedCorr := hdr.Get("X-Correlation-Id")
	after, err := a.Audit.List(0)
	if err != nil {
		t.Fatal(err)
	}
	deniedFound := 0
	for _, rec := range after[len(recs):] {
		if rec.TraceID != deniedCorr {
			if rec.EventType == audit.TypeAuth && rec.Decision == "allowed" {
				t.Fatalf("unexpected read audit for unauthenticated request: %+v", rec)
			}
			continue
		}
		if rec.EventType != audit.TypeAuth || rec.Decision != "denied" {
			t.Fatalf("unauthenticated GET audit record unexpected: %+v", rec)
		}
		detailMap := r14AuthDetail(t, rec)
		if detailMap["principal"] != "" || detailMap["dept_id"] != "" || detailMap["method"] != http.MethodGet ||
			detailMap["path"] != "/hub/v1/situation" || detailMap["code"] != hub.CodeAuthInvalid || detailMap["correlation_id"] != deniedCorr {
			t.Fatalf("unauthenticated GET denial detail unexpected: %v", detailMap)
		}
		deniedFound++
	}
	if deniedFound != 1 {
		t.Fatalf("unauthenticated GET must write exactly one auth/denied record, got %d", deniedFound)
	}
	verify, err = a.Audit.Verify()
	if err != nil || !verify.Valid || verify.Count != len(after) {
		t.Fatalf("audit chain invalid after 401 denial: %+v err=%v", verify, err)
	}
}

func TestAuthReadAuditConsoleSamplingAndNonGET(t *testing.T) {
	ts, cap := newReadAuditServer(t, 3)
	situationURL := ts.URL + "/hub/v1/situation"
	status, hdr, raw := readAuditHTTP(t, http.MethodGet, situationURL+"?entity_id=ent-1", "ext-token", "", "")
	if status != http.StatusOK {
		t.Fatalf("external situation read status=%d body=%s", status, string(raw))
	}
	reads := cap.snapshot()
	if len(reads) != 1 {
		t.Fatalf("external GET must write one read audit, got %d", len(reads))
	}
	extCorr := hdr.Get("X-Correlation-Id")
	if reads[0].rec.Principal != "host-agent/arch-ops" || reads[0].rec.DeptID != "it-ops" ||
		reads[0].rec.Method != http.MethodGet || reads[0].rec.Path != "/hub/v1/situation" ||
		reads[0].rec.Query != "entity_id=ent-1" || reads[0].rec.Status != http.StatusOK ||
		reads[0].rec.CorrelationID != extCorr || reads[0].rec.Bytes != int64(len(raw)) {
		t.Fatalf("external read audit record unexpected: %+v", reads[0].rec)
	}
	if reads[0].ident.ClientID != "" || reads[0].ident.JTI != "jti-read-ext" {
		t.Fatalf("external identity unexpected: %+v", reads[0].ident)
	}

	status, _, raw = readAuditHTTP(t, http.MethodGet, situationURL, "ext-token", "bot-launcher-local-bot", "")
	if status != http.StatusOK {
		t.Fatalf("external client-id read status=%d body=%s", status, string(raw))
	}
	reads = cap.snapshot()
	if len(reads) != 2 || reads[1].ident.ClientID != "bot-launcher-local-bot" || reads[1].rec.CorrelationID == extCorr {
		t.Fatalf("non-console X-Client-Id read must be audited: %+v", reads)
	}

	var consoleCorrs []string
	for i := 0; i < 7; i++ {
		status, hdr, raw = readAuditHTTP(t, http.MethodGet, situationURL, "console-token", "console-web", "")
		if status != http.StatusOK {
			t.Fatalf("console read %d status=%d body=%s", i, status, string(raw))
		}
		consoleCorrs = append(consoleCorrs, hdr.Get("X-Correlation-Id"))
	}
	reads = cap.snapshot()
	if len(reads) != 5 {
		t.Fatalf("console sampling every=3 must add 3 records for 7 reads, total reads=%d", len(reads))
	}
	sampledCorrs := map[string]bool{}
	for _, r := range reads[2:] {
		if r.ident.ClientID != "console-web" || r.ident.Subject != "user/it-ops" {
			t.Fatalf("console sampled identity unexpected: %+v", r.ident)
		}
		if r.rec.Method != http.MethodGet || r.rec.Path != "/hub/v1/situation" || r.rec.Status != http.StatusOK || r.rec.Bytes <= 0 {
			t.Fatalf("console sampled record unexpected: %+v", r.rec)
		}
		sampledCorrs[r.rec.CorrelationID] = true
	}
	for _, idx := range []int{0, 2, 5} {
		if !sampledCorrs[consoleCorrs[idx]] {
			t.Fatalf("console read %d must be sampled (corr=%s)", idx, consoleCorrs[idx])
		}
	}
	for _, idx := range []int{1, 3, 4, 6} {
		if sampledCorrs[consoleCorrs[idx]] {
			t.Fatalf("console read %d must be suppressed by sampling (corr=%s)", idx, consoleCorrs[idx])
		}
	}

	status, _, _ = readAuditHTTP(t, http.MethodGet, ts.URL+"/hub/v1/registry", "console-token", "console-web", "")
	if status != http.StatusOK {
		t.Fatalf("console registry read status=%d", status)
	}
	if len(cap.snapshot()) != 6 {
		t.Fatalf("first console read of a new path must be audited, got %d", len(cap.snapshot()))
	}

	readAuditHTTP(t, http.MethodPost, ts.URL+"/hub/v1/unknown/resolve", "ext-token", "", `{"task_id":"task-x"}`)
	if len(cap.snapshot()) != 6 {
		t.Fatalf("non-GET request must not write read audit, got %d", len(cap.snapshot()))
	}

	status, _, raw = readAuditHTTP(t, http.MethodGet, situationURL, "", "", "")
	if status != http.StatusUnauthorized || !strings.Contains(string(raw), hub.CodeAuthInvalid) {
		t.Fatalf("unauthenticated GET must stay 401: status=%d body=%s", status, string(raw))
	}
	if len(cap.snapshot()) != 6 {
		t.Fatalf("unauthenticated GET must not write read audit, got %d", len(cap.snapshot()))
	}
}

func TestSummarizeReadQuery(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"", ""},
		{"limit=120&after_seq=7", "after_seq=7&limit=120"},
		{"idp_token=secret-value&q=unit", "idp_token=<redacted>&q=unit"},
		{"q=Bearer abcdef0123456789", "redacted"},
		{"limit=1&limit=2", "limit=1(+1)"},
		{"entity_id=" + strings.Repeat("a", 40), "entity_id=" + strings.Repeat("a", 32)},
	}
	for _, tc := range cases {
		if got := hub.SummarizeReadQuery(tc.raw); got != tc.want {
			t.Fatalf("SummarizeReadQuery(%q)=%q want %q", tc.raw, got, tc.want)
		}
	}
}
