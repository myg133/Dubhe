package tests

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/config"
	"agentos/core/inference"
	sys "agentos/demo/system"
	"agentos/shared/identity"
	"agentos/shared/obs"
	"agentos/shared/sign"
	"agentos/touchpoint"
)

type ms09Collector struct {
	mu             sync.Mutex
	metricsReqs    int
	tracesReqs     int
	logsReqs       int
	logRecords     int
	metricNames    map[string]bool
	traceIDs       map[string]bool
	spanComponents map[string]bool
	server         *httptest.Server
}

func newMS09Collector(t *testing.T) *ms09Collector {
	t.Helper()
	c := &ms09Collector{
		metricNames: map[string]bool{}, traceIDs: map[string]bool{}, spanComponents: map[string]bool{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/metrics", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
		_ = json.Unmarshal(raw, &body)
		c.mu.Lock()
		c.metricsReqs++
		for _, rm := range asList(body["resourceMetrics"]) {
			for _, sm := range asList(asMap(rm)["scopeMetrics"]) {
				for _, m := range asList(asMap(sm)["metrics"]) {
					if name := asStr(asMap(m)["name"]); name != "" {
						c.metricNames[name] = true
					}
				}
			}
		}
		c.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	})
	mux.HandleFunc("/v1/traces", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
		_ = json.Unmarshal(raw, &body)
		c.mu.Lock()
		c.tracesReqs++
		for _, rs := range asList(body["resourceSpans"]) {
			for _, ss := range asList(asMap(rs)["scopeSpans"]) {
				for _, sp := range asList(asMap(ss)["spans"]) {
					spm := asMap(sp)
					if tid := asStr(spm["traceId"]); tid != "" {
						c.traceIDs[tid] = true
					}
					for _, a := range asList(spm["attributes"]) {
						am := asMap(a)
						if asStr(am["key"]) == "component" {
							if comp := asStr(asMap(am["value"])["stringValue"]); comp != "" {
								c.spanComponents[comp] = true
							}
						}
					}
				}
			}
		}
		c.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	})
	mux.HandleFunc("/v1/logs", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
		_ = json.Unmarshal(raw, &body)
		c.mu.Lock()
		c.logsReqs++
		for _, rl := range asList(body["resourceLogs"]) {
			for _, sl := range asList(asMap(rl)["scopeLogs"]) {
				c.logRecords += len(asList(asMap(sl)["logRecords"]))
			}
		}
		c.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	})
	c.server = httptest.NewServer(mux)
	t.Cleanup(c.server.Close)
	return c
}

func (c *ms09Collector) url() string { return c.server.URL }

func (c *ms09Collector) counts() (int, int, int, int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.metricsReqs, c.tracesReqs, c.logsReqs, c.logRecords, len(c.traceIDs)
}

func (c *ms09Collector) hasTrace(traceID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.traceIDs[traceID]
}

func (c *ms09Collector) hasComponent(comp string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.spanComponents[comp]
}

func (c *ms09Collector) hasMetric(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.metricNames[name]
}

type ms09Env struct {
	App       *app.App
	Base      string
	Demo      *sys.System
	TPID      string
	Tokens    map[string]string
	LogFile   string
	Collector *ms09Collector
}

func startMS09Env(t *testing.T, provider inference.Provider, needNorthbound bool) *ms09Env {
	t.Helper()
	obs.Reset()
	temporalAddr := startTestTemporal(t)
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
	tokens := map[string]string{}
	mint := func(name, subject, dept string, roles, scope []string, maxSens string) {
		tok, serr := signer.Sign(identity.Claims{
			Issuer: "agentos-local-idp", Subject: subject, Audience: []string{"agentos"},
			ExpiresAt: time.Now().Add(30 * time.Minute).Unix(),
			DeptID:    dept, Roles: roles, Scope: scope, MaxSensitivity: maxSens,
			JTI:      "jti-ms09-" + name + "-" + time.Now().Format("150405.000"),
			ActChain: []string{subject, "agentos-core"},
		})
		if serr != nil {
			t.Fatal(serr)
		}
		tokens[name] = tok
	}
	mint("alice", "alice", "it-ops", []string{"requester"}, []string{"alerting.read", "alerting.ticket.ack"}, "S1")
	mint("lead", "oncall-lead", "it-ops", []string{"approver"}, []string{"alerting.read", "alerting.ticket.ack"}, "S1")
	mint("bob", "bob", "it-ops", []string{"approver"}, []string{"alerting.read", "alerting.ticket.ack"}, "S1")

	tpID := "tp-ms09"
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpKeyPath := filepath.Join(t.TempDir(), "tp.key")
	if err := tpKeys.Save(tpKeyPath); err != nil {
		t.Fatal(err)
	}
	collector := newMS09Collector(t)
	logFile := filepath.Join(dir, "observability-ms09.jsonl")
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator(tpID)(cfg)
	cfg.Temporal = config.TemporalConfig{Address: temporalAddr, Namespace: "default", TaskQueue: "agent-os-core"}
	cfg.ColdStart = config.ColdStartConfig{ExpectedTouchpoints: []string{tpID}, MaxWaitMs: 15000}
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	cfg.NorthboundListen = ""
	if needNorthbound {
		cfg.NorthboundListen = "127.0.0.1:0"
	}
	cfg.Security.Identity = config.IdentitySecurity{
		Provider: "local", TrustDomain: "agentos.local",
		IdP: config.IdPSecurity{
			Issuer: "agentos-local-idp", Audience: []string{"agentos"}, ControlAudience: "agentos-control",
			LocalKeyFile: idpKeyPath, LocalKeyID: "local-idp-1",
		},
		TokenExchange: config.TokenExchangeSecurity{Mode: "local"},
	}
	cfg.Approvers = config.ApproversConfig{Allowed: []string{"oncall-lead", "bob"}, Roles: []string{"approver"}, CredentialTTLMs: 300000, ApprovalTTLMs: 300000}
	cfg.Reconcile = config.ReconcileConfig{Enabled: true}
	cfg.Observability = config.ObservabilityConfig{
		ServiceName: "agentos-core", OTLPEndpoint: collector.url(),
		ExportIntervalMs: 50, ExportTimeoutMs: 1000, LogFile: logFile, TraceSampleRate: 1,
	}
	a, err := app.New(cfg, app.Options{TemporalDisabled: false, ControlDisabled: true, Inference: provider})
	if err != nil {
		t.Fatalf("start core: %v", err)
	}
	t.Cleanup(a.Stop)
	demoURL, mcpURL, demoSys := startDemoEnv(t)
	_ = startRealTouchpoint(t, tpID, a.GRPCAddr(), demoURL, mcpURL, tpKeyPath, func(tc *touchpoint.Config) {
		tc.Observability = obs.Config{
			ServiceName: "agentos-touchpoint", OTLPEndpoint: collector.url(),
			ExportIntervalMs: 50, ExportTimeoutMs: 1000, TraceSampleRate: 1, LogFile: logFile,
		}
	})
	waitTouchpointActive(t, a, tpID)
	waitUntil(t, 15*time.Second, "gateway cold start ended", func() bool {
		return !a.Gateway.Status().ColdStart
	})
	return &ms09Env{App: a, Base: "http://" + a.NorthboundAddr(), Demo: demoSys, TPID: tpID, Tokens: tokens, LogFile: logFile, Collector: collector}
}

func ms09HTTP(t *testing.T, method, url, token, traceparent string, body any) (map[string]any, int) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if traceparent != "" {
		req.Header.Set("traceparent", traceparent)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out, resp.StatusCode
}

func ms09WaitTaskStatus(t *testing.T, env *ms09Env, taskID, status string) {
	t.Helper()
	waitUntil(t, 25*time.Second, "task "+taskID+" status="+status, func() bool {
		task, ok, err := env.App.State.GetTask(taskID)
		return err == nil && ok && task.Status == status
	})
}

type ms09ScriptedProvider struct {
	calls       atomic.Int64
	profile     string
	tokensEach  int64
	invalidEach bool
}

func (p *ms09ScriptedProvider) Name() string         { return "mock" }
func (p *ms09ScriptedProvider) ModelProfile() string { return p.profile }

func (p *ms09ScriptedProvider) Decide(ctx context.Context, req *inference.Request) (*inference.Decision, error) {
	p.calls.Add(1)
	if p.invalidEach {
		_, err := inference.ParseDecision(`{"summary":"broken","steps":[`)
		return nil, &inference.ProviderError{
			Kind: inference.ErrorInvalidOutput, Retryable: true, Attempts: 1,
			Provider: p.Name(), ModelProfile: p.profile, TokenUsage: p.tokensEach, Cause: err,
		}
	}
	return &inference.Decision{Summary: "scripted", ModelProfile: p.profile, Steps: []inference.PlannedStep{{ToolName: "alerting.get_ticket", Params: map[string]any{"ticket_id": "T-1"}}}}, nil
}

func ms09FloatPtr(v float64) *float64 { return &v }
func ms09Int64Ptr(v int64) *int64     { return &v }
