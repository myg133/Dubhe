package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/contextasm"
	"agentos/core/inference"
	"agentos/core/orchestration"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func r06BoolPtr(v bool) *bool { return &v }

type r06ScriptedProvider struct {
	mu       sync.Mutex
	profile  string
	calls    int
	lastReq  *inference.Request
	lastTool []string
	fn       func(*inference.Request) (*inference.Decision, error)
}

func (p *r06ScriptedProvider) Name() string         { return "r06-scripted" }
func (p *r06ScriptedProvider) ModelProfile() string { return p.profile }

func (p *r06ScriptedProvider) Decide(ctx context.Context, req *inference.Request) (*inference.Decision, error) {
	p.mu.Lock()
	p.calls++
	if req != nil {
		cp := *req
		p.lastReq = &cp
		p.lastTool = nil
		for _, tc := range req.Tools {
			p.lastTool = append(p.lastTool, tc.Name)
		}
	}
	fn := p.fn
	p.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	return &inference.Decision{Summary: "scripted", ModelProfile: p.profile, TokenUsage: 1}, nil
}

func (p *r06ScriptedProvider) snapshot() (int, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls, append([]string(nil), p.lastTool...)
}

func r06PreparePlan(t *testing.T, f *ms08ContextFixture, taskID, triggerID string) (*orchestration.TaskState, error) {
	t.Helper()
	now := ms08NowMs()
	task := &orchestration.TaskState{
		TaskID: taskID, RunID: "run-1", WorkflowID: "wf-" + taskID, Status: orchestration.TaskReceived,
		TriggerID: triggerID, PolicyVersion: triggerID + "@v1", DeptID: "it-ops", Requester: "alice",
		RequesterScope: []string{"svc.read", "svc.write"}, MaxSensitivity: "S1",
		IntentSummary: "triage P1 incident", Source: "src", EventType: "src.created", TraceID: "trace-" + taskID,
		Budget:      config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxTokens: 4096},
		CreatedAtMs: now, UpdatedAtMs: now,
	}
	if err := f.state.CreateTask(task); err != nil {
		t.Fatalf("create task %s: %v", taskID, err)
	}
	in := orchestration.TaskWorkflowInput{
		TaskID: taskID, RunID: "run-1",
		Trigger: orchestration.TriggerInput{
			TriggerID: triggerID, PolicyVersion: triggerID + "@v1", DeptID: "it-ops", Requester: "alice",
			RequesterScope: []string{"svc.read", "svc.write"}, MaxSensitivity: "S1",
			SourceTouchpoint: "tp-1", Source: "src", EventID: "r06-evt-" + taskID, EventType: "src.created",
			IntentSummary: "triage P1 incident", TargetSkill: "skill-1", ModelTier: "mock",
			Budget:       config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxTokens: 4096},
			EventContext: map[string]any{"source": "src", "event_type": "src.created", "payload": map[string]any{"id": "ent-1"}},
		},
	}
	_, err := f.acts.PreparePlan(context.Background(), in)
	stored, ok, gerr := f.state.GetTask(taskID)
	if gerr != nil {
		t.Fatalf("get task %s: %v", taskID, gerr)
	}
	if !ok {
		t.Fatalf("task %s vanished", taskID)
	}
	return stored, err
}

func TestR06StrictSchemaAliasesAndFeedbackRetry(t *testing.T) {
	var _ inference.Decision = inference.PlanProposal{}
	var _ inference.Decision = inference.Answer{}
	var _ inference.Decision = inference.ActionProposal{}
	valid := `{"summary":"ok","steps":[{"tool_name":"svc.read_item","params":{"id":"1"},"reason":"r","expected_impact":"i"}]}`
	dec, err := inference.ParseDecision(valid)
	if err != nil || dec == nil || dec.Summary != "ok" || len(dec.Steps) != 1 {
		t.Fatalf("valid strict decision rejected: dec=%+v err=%v", dec, err)
	}
	bad := []string{
		`{"summary":"x","steps":[],"extra":true}`,
		`{"summary":"x","steps":[{"tool_name":"svc.read_item","params":{},"unexpected":1}]}`,
		`{"steps":[]}`,
		`{"summary":"x"}`,
		`{"summary":"x","steps":[]}`,
		valid + ` {"x":1}`,
		`[]`,
		``,
	}
	for _, raw := range bad {
		if _, err := inference.ParseDecision(raw); err == nil || !strings.Contains(err.Error(), inference.ErrorInvalidOutput) {
			t.Fatalf("strict schema accepted invalid output %q: %v", raw, err)
		}
	}

	var mu sync.Mutex
	var bodies []string
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		mu.Lock()
		bodies = append(bodies, string(raw))
		hits++
		n := hits
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "req-r06")
		if n == 1 {
			_, _ = w.Write([]byte(ms09bDecisionResponse("bad", []map[string]any{{"tool_name": "svc.read_item", "params": map[string]any{}, "oops": 1}}, 10, 5, 15, "m")))
			return
		}
		_, _ = w.Write([]byte(ms09bDecisionResponse("fixed", ms09bSteps("svc.read_item"), 20, 10, 30, "m")))
	}))
	defer srv.Close()
	t.Setenv("R06_ANSPIRE_BASE", srv.URL+"/v6")
	t.Setenv("R06_ANSPIRE_KEY", "fake-key")
	t.Setenv("R06_ANSPIRE_MODEL", "m")
	cfg := config.AnspireConf{
		BaseURLEnv: "R06_ANSPIRE_BASE", APIKeyEnv: "R06_ANSPIRE_KEY", ModelEnv: "R06_ANSPIRE_MODEL",
		TimeoutMs: 2000, MaxSensitivity: "S1",
	}
	provider := inference.NewWithRetry(inference.NewAnspire(cfg), inference.RetryOptions{MaxAttempts: 3, Backoff: 0, Timeout: 3 * time.Second})
	req := &inference.Request{
		TaskID: "t-r06", RunID: "r-r06", Requester: "alice", DeptID: "it-ops", MaxSensitivity: "S1",
		Budget: config.BudgetConfig{MaxTokens: 100},
		Skill:  &inference.SkillContext{SkillID: "s", Version: "1.0.0", Content: "skill-content"},
	}
	got, err := provider.Decide(context.Background(), req)
	if err != nil {
		t.Fatalf("feedback retry failed: %v", err)
	}
	if got.Summary != "fixed" || got.TokenUsage != 45 || got.ProviderRequestID != "req-r06" {
		t.Fatalf("feedback retry decision unexpected: %+v", got)
	}
	if req.ValidationFeedback != "" {
		t.Fatalf("feedback retry mutated caller request: %q", req.ValidationFeedback)
	}
	mu.Lock()
	gotHits := hits
	bs := append([]string(nil), bodies...)
	mu.Unlock()
	if gotHits != 2 {
		t.Fatalf("expected initial + one feedback retry, hits=%d", gotHits)
	}
	if strings.Contains(bs[0], "严格 JSON Schema 校验") {
		t.Fatalf("first attempt must not contain validation feedback")
	}
	if !strings.Contains(bs[1], "严格 JSON Schema 校验") || !strings.Contains(bs[1], "unknown field") {
		t.Fatalf("second attempt missing validation feedback: %s", bs[1])
	}

	var againMu sync.Mutex
	againHits := 0
	againSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		againMu.Lock()
		againHits++
		againMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-ID", "req-r06-bad")
		_, _ = w.Write([]byte(ms09bDecisionResponse("bad", []map[string]any{{"tool_name": "svc.read_item", "params": map[string]any{}, "oops": 1}}, 10, 5, 15, "m")))
	}))
	defer againSrv.Close()
	t.Setenv("R06_ANSPIRE_BASE", againSrv.URL+"/v6")
	againProvider := inference.NewWithRetry(inference.NewAnspire(cfg), inference.RetryOptions{MaxAttempts: 3, Backoff: 0, Timeout: 3 * time.Second})
	_, ierr := againProvider.Decide(context.Background(), &inference.Request{
		TaskID: "t-r06-bad", RunID: "r-r06", Requester: "alice", DeptID: "it-ops", MaxSensitivity: "S1",
		Skill: &inference.SkillContext{SkillID: "s", Version: "1.0.0", Content: "skill-content"},
	})
	pe, ok := inference.AsProviderError(ierr)
	if !ok || pe.Kind != inference.ErrorInvalidOutput || pe.Attempts != 2 || pe.Retryable || pe.TokenUsage != 30 || pe.RequestID != "req-r06-bad" {
		t.Fatalf("second validation failure must stay invalid_output after one feedback retry: %+v err=%v", pe, ierr)
	}
	againMu.Lock()
	if againHits != 2 {
		t.Fatalf("max_attempts=3 must not exceed one feedback retry: hits=%d", againHits)
	}
	againHits = 0
	againMu.Unlock()

	_, berr := againProvider.Decide(context.Background(), &inference.Request{
		TaskID: "t-r06-budget", RunID: "r-r06", Requester: "alice", DeptID: "it-ops", MaxSensitivity: "S1",
		Budget: config.BudgetConfig{MaxTokens: 10},
		Skill:  &inference.SkillContext{SkillID: "s", Version: "1.0.0", Content: "skill-content"},
	})
	bpe, ok := inference.AsProviderError(berr)
	if !ok || bpe.Kind != inference.ErrorInvalidOutput || bpe.Attempts != 1 || bpe.Retryable {
		t.Fatalf("budget exhausted retry unexpected: %+v err=%v", bpe, berr)
	}
	againMu.Lock()
	if againHits != 1 {
		t.Fatalf("budget must block feedback retry: hits=%d", againHits)
	}
	againHits = 0
	againMu.Unlock()

	oneProvider := inference.NewWithRetry(inference.NewAnspire(cfg), inference.RetryOptions{MaxAttempts: 1, Backoff: 0, Timeout: 3 * time.Second})
	_, oerr := oneProvider.Decide(context.Background(), &inference.Request{
		TaskID: "t-r06-one", RunID: "r-r06", Requester: "alice", DeptID: "it-ops", MaxSensitivity: "S1",
		Skill: &inference.SkillContext{SkillID: "s", Version: "1.0.0", Content: "skill-content"},
	})
	ope, ok := inference.AsProviderError(oerr)
	if !ok || ope.Kind != inference.ErrorInvalidOutput || ope.Attempts != 1 {
		t.Fatalf("max_attempts=1 unexpected: %+v err=%v", ope, oerr)
	}
	againMu.Lock()
	if againHits != 1 {
		t.Fatalf("max_attempts=1 must not retry: hits=%d", againHits)
	}
	againMu.Unlock()

	var oaMu sync.Mutex
	var oaBodies []string
	oaHits := 0
	oaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		oaMu.Lock()
		oaBodies = append(oaBodies, string(raw))
		oaHits++
		n := oaHits
		oaMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{"model":"test-model","choices":[{"message":{"content":"{\"summary\":\"x\",\"steps\":[],\"bogus\":1}"}}],"usage":{"total_tokens":9}}`))
			return
		}
		content, _ := json.Marshal(map[string]any{"summary": "fixed-openai", "steps": []map[string]any{{"tool_name": "svc.read_item", "params": map[string]any{"id": "1"}}}})
		body, _ := json.Marshal(map[string]any{"model": "test-model", "choices": []map[string]any{{"message": map[string]any{"content": string(content)}}}, "usage": map[string]any{"total_tokens": 11}})
		_, _ = w.Write(body)
	}))
	defer oaSrv.Close()
	t.Setenv("R06_OPENAI_BASE", oaSrv.URL)
	t.Setenv("R06_OPENAI_KEY", "fake-key")
	t.Setenv("R06_OPENAI_MODEL", "test-model")
	oaCfg := config.OpenAICompatConf{BaseURLEnv: "R06_OPENAI_BASE", APIKeyEnv: "R06_OPENAI_KEY", ModelEnv: "R06_OPENAI_MODEL", TimeoutMs: 2000}
	oaProvider := inference.NewWithRetry(inference.NewOpenAICompat(oaCfg), inference.RetryOptions{MaxAttempts: 3, Backoff: 0, Timeout: 3 * time.Second})
	oaDec, oaErr := oaProvider.Decide(context.Background(), &inference.Request{
		TaskID: "t-r06-oa", RunID: "r-r06", Skill: &inference.SkillContext{SkillID: "s", Version: "1.0.0"},
	})
	if oaErr != nil || oaDec.Summary != "fixed-openai" || oaDec.TokenUsage != 20 {
		t.Fatalf("openai feedback retry unexpected: dec=%+v err=%v", oaDec, oaErr)
	}
	oaMu.Lock()
	if oaHits != 2 || !strings.Contains(oaBodies[1], "严格 JSON Schema 校验") {
		t.Fatalf("openai feedback retry hits=%d body2=%s", oaHits, oaBodies[1])
	}
	oaMu.Unlock()
}

func r06StreamServer(t *testing.T, marker string) (*httptest.Server, *[]string, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		mu.Lock()
		bodies = append(bodies, string(raw))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-ID", "req-r06-stream")
		flusher, _ := w.(http.Flusher)
		writeDelta := func(delta map[string]any, usage map[string]any) {
			obj := map[string]any{"id": "chatcmpl-r06", "model": "m-stream", "choices": []map[string]any{{"index": 0, "delta": delta}}}
			if usage != nil {
				obj["usage"] = usage
			}
			rawObj, _ := json.Marshal(obj)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", rawObj)
			if flusher != nil {
				flusher.Flush()
			}
		}
		writeDelta(map[string]any{"reasoning_content": marker}, nil)
		writeDelta(map[string]any{"content": `{"summary":"streamed decision","steps":[{"tool_name":"svc.read_item",`}, nil)
		writeDelta(map[string]any{"content": `"params":{"id":"e1"},"reason":"r","expected_impact":"i"}]}`}, nil)
		writeDelta(map[string]any{}, map[string]any{"prompt_tokens": 7, "completion_tokens": 5, "total_tokens": 12})
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	return srv, &bodies, &mu
}

func TestR06StreamingDisplayOnlyNoTokenPersistence(t *testing.T) {
	marker := "R06_STREAM_REASONING_MARKER"
	srv, bodies, bodiesMu := r06StreamServer(t, marker)
	defer srv.Close()
	t.Setenv("R06_STREAM_BASE", srv.URL+"/v6")
	t.Setenv("R06_STREAM_KEY", "fake-key")
	t.Setenv("R06_STREAM_MODEL", "m-stream")
	cfg := config.AnspireConf{
		BaseURLEnv: "R06_STREAM_BASE", APIKeyEnv: "R06_STREAM_KEY", ModelEnv: "R06_STREAM_MODEL",
		TimeoutMs: 3000, MaxSensitivity: "S1",
	}
	var deltas []string
	var deltaMu sync.Mutex
	display := func(delta string) {
		deltaMu.Lock()
		deltas = append(deltas, delta)
		deltaMu.Unlock()
	}
	provider := inference.NewAnspire(cfg)
	dec, err := provider.Decide(context.Background(), &inference.Request{
		TaskID: "t-r06-stream", RunID: "r-r06", Requester: "alice", DeptID: "it-ops", MaxSensitivity: "S1",
		Skill:         &inference.SkillContext{SkillID: "s", Version: "1.0.0", Content: "skill-content"},
		StreamDisplay: display,
	})
	if err != nil || dec == nil || dec.Summary != "streamed decision" || dec.TokenUsage != 12 || dec.ProviderRequestID != "req-r06-stream" {
		t.Fatalf("anspire streaming decision unexpected: dec=%+v err=%v", dec, err)
	}
	deltaMu.Lock()
	joined := strings.Join(deltas, "")
	deltaMu.Unlock()
	if !strings.Contains(joined, marker) || !strings.Contains(joined, `"streamed decision"`) {
		t.Fatalf("stream deltas not delivered to display: %q", joined)
	}
	bodiesMu.Lock()
	if len(*bodies) != 1 || !strings.Contains((*bodies)[0], `"stream":true`) {
		t.Fatalf("stream request flag missing: %v", *bodies)
	}
	bodiesMu.Unlock()

	f := newMS08ContextFixture(t)
	f.acts.Inf = inference.NewWithRetry(provider, inference.RetryOptions{MaxAttempts: 1, Timeout: 3 * time.Second})
	var e2e []string
	var e2eMu sync.Mutex
	f.acts.StreamDisplay = func(taskID, delta string) {
		e2eMu.Lock()
		e2e = append(e2e, taskID+":"+delta)
		e2eMu.Unlock()
	}
	stored, err := r06PreparePlan(t, f, "task-r06-stream-plan", "trg-ctx")
	if err != nil {
		t.Fatalf("streaming prepare plan failed: %v", err)
	}
	if stored.Manifest == nil || stored.ModelSummary != "streamed decision" || stored.TokenUsage != 12 {
		t.Fatalf("streaming plan state unexpected: %+v", stored)
	}
	e2eMu.Lock()
	e2eJoined := strings.Join(e2e, "|")
	e2eMu.Unlock()
	if !strings.Contains(e2eJoined, "task-r06-stream-plan:"+marker) {
		t.Fatalf("orchestration display hook missing reasoning delta: %q", e2eJoined)
	}
	assertNoMarker := func(name, raw string) {
		t.Helper()
		if strings.Contains(raw, marker) {
			t.Fatalf("%s persisted stream reasoning marker: %s", name, raw)
		}
	}
	assertNoMarker("task", mustJSON(t, stored))
	assertNoMarker("manifest", mustJSON(t, stored.Manifest))
	recs, err := f.acts.Audit.List(0)
	if err != nil {
		t.Fatal(err)
	}
	assertNoMarker("audit", mustJSON(t, recs))
	for _, rec := range recs {
		if rec.Decision == "assembled" && !strings.Contains(rec.Detail, "tokens=12") {
			t.Fatalf("assembled audit missing token summary: %s", rec.Detail)
		}
	}
	verify, err := f.acts.Audit.Verify()
	if err != nil || !verify.Valid {
		t.Fatalf("audit chain invalid after streaming plan: %+v err=%v", verify, err)
	}

	var oaDeltas []string
	var oaMu sync.Mutex
	oaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"model\":\"test-stream\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"{\\\"summary\\\":\\\"oa stream\\\",\\\"steps\\\":[{\\\"tool_name\\\":\\\"svc.read_item\\\",\\\"params\\\":{}}]}\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{}}],\"usage\":{\"total_tokens\":4}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer oaSrv.Close()
	t.Setenv("AGENTOS_MODEL_BASE_URL", oaSrv.URL)
	t.Setenv("AGENTOS_MODEL_NAME", "test-stream")
	oaProvider := inference.NewOpenAICompat(config.OpenAICompatConf{})
	oaDec, oaErr := oaProvider.Decide(context.Background(), &inference.Request{
		TaskID: "t-r06-oa-stream", RunID: "r", Skill: &inference.SkillContext{SkillID: "s"},
		StreamDisplay: func(d string) {
			oaMu.Lock()
			oaDeltas = append(oaDeltas, d)
			oaMu.Unlock()
		},
	})
	if oaErr != nil || oaDec.Summary != "oa stream" || oaDec.TokenUsage != 4 {
		t.Fatalf("openai streaming decision unexpected: dec=%+v err=%v", oaDec, oaErr)
	}
	oaMu.Lock()
	if !strings.Contains(strings.Join(oaDeltas, ""), `"summary":"oa stream"`) {
		t.Fatalf("openai stream display missing content: %v", oaDeltas)
	}
	oaMu.Unlock()
}

func TestR06OutboundBoundaryAndPoolNoAffinity(t *testing.T) {
	base := baseCoreConfig(t)
	prod := *base
	prod.DeploymentMode = "production"
	prod.Inference.Provider = "openai-compatible"
	if err := prod.ValidateInference(); err == nil || !strings.Contains(err.Error(), "forbidden in production") {
		t.Fatalf("production openai-compatible must be rejected: %v", err)
	}
	if _, err := inference.New(&config.Config{DeploymentMode: "production", Inference: config.InferenceConfig{Provider: "mock"}}); err == nil || !strings.Contains(err.Error(), "requires provider \"anspire\"") {
		t.Fatalf("inference.New production mock must be rejected: %v", err)
	}
	if _, err := inference.New(&config.Config{DeploymentMode: "production", Inference: config.InferenceConfig{Provider: "openai-compatible"}}); err == nil {
		t.Fatal("inference.New production openai-compatible must be rejected")
	}
	if _, err := inference.New(&config.Config{DeploymentMode: "production", Inference: config.InferenceConfig{Provider: "anspire", OpenAI: config.OpenAICompatConf{BaseURLEnv: "X"}}}); err == nil || !strings.Contains(err.Error(), "forbidden in production") {
		t.Fatalf("inference.New production direct endpoint config must be rejected: %v", err)
	}
	t.Setenv("AGENTOS_ANSPIRE_BASE_URL", "https://open-gateway.anspire.cn/v6")
	t.Setenv("AGENTOS_ANSPIRE_API_KEY", "fake-key")
	t.Setenv("AGENTOS_ANSPIRE_MODEL", "deepseek-v4.1-flash")
	validProd := *base
	validProd.DeploymentMode = "production"
	validProd.Inference.Provider = "anspire"
	validProd.Inference.OpenAI = config.OpenAICompatConf{}
	if err := validProd.ValidateInference(); err != nil {
		t.Fatalf("production anspire validation failed: %v", err)
	}
	if p, err := inference.New(&validProd); err != nil || p.Name() != "anspire" {
		t.Fatalf("production anspire provider construction unexpected: p=%v err=%v", p, err)
	}

	var otherHits int
	var otherMu sync.Mutex
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherMu.Lock()
		otherHits++
		otherMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(ms09bDecisionResponse("should-not-hit", ms09bSteps("svc.read_item"), 1, 1, 2, "m")))
	}))
	defer other.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
	}))
	defer redirector.Close()
	t.Setenv("R06_REDIRECT_BASE", redirector.URL+"/v6")
	t.Setenv("R06_REDIRECT_KEY", "fake-key")
	t.Setenv("R06_REDIRECT_MODEL", "m")
	redirectProvider := inference.NewAnspire(config.AnspireConf{
		BaseURLEnv: "R06_REDIRECT_BASE", APIKeyEnv: "R06_REDIRECT_KEY", ModelEnv: "R06_REDIRECT_MODEL",
		TimeoutMs: 2000, MaxSensitivity: "S1",
	})
	_, rerr := redirectProvider.Decide(context.Background(), &inference.Request{
		TaskID: "t-r06-redirect", RunID: "r", Requester: "alice", DeptID: "it-ops", MaxSensitivity: "S1",
		Skill: &inference.SkillContext{SkillID: "s", Version: "1.0.0", Content: "skill-content"},
	})
	rpe, ok := inference.AsProviderError(rerr)
	if !ok || rpe.Kind != inference.ErrorInvalidRequest || rpe.Retryable {
		t.Fatalf("cross-host redirect must be non-retryable invalid_request: %+v err=%v", rpe, rerr)
	}
	otherMu.Lock()
	if otherHits != 0 {
		t.Fatalf("inference reached non-gateway host: hits=%d", otherHits)
	}
	otherMu.Unlock()

	t.Setenv("R06_UNSET_BASE", "")
	t.Setenv("R06_UNSET_KEY", "")
	t.Setenv("R06_UNSET_MODEL", "")
	unset := inference.NewAnspire(config.AnspireConf{BaseURLEnv: "R06_UNSET_BASE", APIKeyEnv: "R06_UNSET_KEY", ModelEnv: "R06_UNSET_MODEL"})
	if _, err := unset.Decide(context.Background(), &inference.Request{Skill: &inference.SkillContext{SkillID: "s", Content: "c"}}); err == nil || !strings.Contains(err.Error(), inference.ErrorNotConfigured) {
		t.Fatalf("unconfigured anspire must stay not_configured: %v", err)
	}

	poolSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		taskID := r.Header.Get("X-AgentOS-Task-Id")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(ms09bDecisionResponse("echo-"+taskID, ms09bSteps("svc.read_item"), 1, 1, 2, "m-pool")))
	}))
	defer poolSrv.Close()
	t.Setenv("R06_POOL_BASE", poolSrv.URL+"/v6")
	t.Setenv("R06_POOL_KEY", "fake-key")
	t.Setenv("R06_POOL_MODEL", "m-pool")
	poolCfg := config.AnspireConf{
		BaseURLEnv: "R06_POOL_BASE", APIKeyEnv: "R06_POOL_KEY", ModelEnv: "R06_POOL_MODEL",
		TimeoutMs: 3000, MaxSensitivity: "S1",
	}
	runWave := func(provider inference.Provider, prefix string) {
		t.Helper()
		const workers = 12
		var wg sync.WaitGroup
		errCh := make(chan error, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				taskID := fmt.Sprintf("%s-%02d", prefix, i)
				req := &inference.Request{
					TaskID: taskID, RunID: "run-" + taskID, Requester: "alice", DeptID: "it-ops", MaxSensitivity: "S1",
					Skill: &inference.SkillContext{SkillID: "s", Version: "1.0.0", Content: "skill-content"},
				}
				dec, err := provider.Decide(context.Background(), req)
				if err != nil {
					errCh <- fmt.Errorf("%s: %w", taskID, err)
					return
				}
				if dec.Summary != "echo-"+taskID || dec.ModelProfile != "anspire:m-pool" || dec.TokenUsage != 2 {
					errCh <- fmt.Errorf("%s got unexpected decision %+v", taskID, dec)
					return
				}
				if req.ValidationFeedback != "" {
					errCh <- fmt.Errorf("%s request mutated", taskID)
					return
				}
			}(i)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatal(err)
		}
	}
	pool := inference.NewWithRetry(inference.NewAnspire(poolCfg), inference.RetryOptions{MaxAttempts: 2, Backoff: 0, Timeout: 3 * time.Second})
	runWave(pool, "task-pool-a")
	runWave(pool, "task-pool-b")
	fresh := inference.NewWithRetry(inference.NewAnspire(poolCfg), inference.RetryOptions{MaxAttempts: 2, Backoff: 0, Timeout: 3 * time.Second})
	runWave(fresh, "task-pool-c")
}

type r06LegacyManifest struct {
	ManifestID     string `json:"manifest_id"`
	TaskID         string `json:"task_id"`
	RunID          string `json:"run_id"`
	ActiveSkillRef string `json:"active_skill_ref"`
	ModelProfile   string `json:"model_profile"`
	PolicyVersion  string `json:"policy_version"`
	ManifestHash   string `json:"manifest_hash"`
}

func TestR06PinnedVersionsAndLegacyManifestDecode(t *testing.T) {
	f := newMS08ContextFixture(t)
	info, ok := f.acts.Reg.Get("tp-1")
	if !ok || info == nil {
		t.Fatal("fixture touchpoint missing")
	}
	info.Tools["svc.read_item"].ToolVersion = "1.2.3"
	info.Tools["svc.write_item"].ToolVersion = "2.0.0"
	if err := f.acts.Reg.Register(info); err != nil {
		t.Fatalf("re-register touchpoint with tool_version: %v", err)
	}
	stored, err := r06PreparePlan(t, f, "task-r06-pinned", "trg-ctx")
	if err != nil {
		t.Fatalf("prepare plan pinned: %v", err)
	}
	m := stored.Manifest
	if m == nil || m.PinnedVersions == nil {
		t.Fatalf("manifest pinned_versions missing: %+v", m)
	}
	if m.PlanningMode != "skill" {
		t.Fatalf("normal skill plan planning_mode=%q", m.PlanningMode)
	}
	pv := m.PinnedVersions
	if pv.SkillID != "skill-1" || pv.SkillVersion != "1.0.0" || pv.SkillDigest == "" || !strings.Contains(pv.SkillRef, "skill-1@1.0.0#") {
		t.Fatalf("pinned skill snapshot unexpected: %+v", pv)
	}
	if pv.ModelProfile != m.ModelProfile || pv.ModelTier != m.ModelTier || pv.PolicyVersion != "trg-ctx@v1" {
		t.Fatalf("pinned model/policy snapshot unexpected: pv=%+v manifest=%q/%q", pv, m.ModelProfile, m.ModelTier)
	}
	seen := map[string]contextasm.PinnedToolVersion{}
	for _, tool := range pv.Tools {
		seen[tool.Name] = tool
	}
	if seen["svc.read_item"].ToolVersion != "1.2.3" || seen["svc.write_item"].ToolVersion != "2.0.0" || seen["svc.read_item"].SchemaDigest == "" {
		t.Fatalf("pinned tool versions unexpected: %+v", pv.Tools)
	}
	if m.Context == nil || m.Context.PinnedVersions == nil || m.Context.CandidateToolCount != 2 || m.Context.CandidateToolLimit != 20 || m.Context.CandidateToolsTrimmed != 0 {
		t.Fatalf("context pinned/candidate fields unexpected: %+v", m.Context)
	}
	if m.CandidateToolCount != 2 || m.CandidateToolLimit != 20 || m.CandidateToolsTrimmed != 0 {
		t.Fatalf("manifest candidate fields unexpected: count=%d limit=%d trimmed=%d", m.CandidateToolCount, m.CandidateToolLimit, m.CandidateToolsTrimmed)
	}
	rawNew := mustJSON(t, m)
	for _, key := range []string{`"pinned_versions"`, `"planning_mode"`, `"candidate_tool_count"`} {
		if !strings.Contains(rawNew, key) {
			t.Fatalf("new manifest JSON missing %s: %s", key, rawNew)
		}
	}
	var oldReader r06LegacyManifest
	if err := json.Unmarshal([]byte(rawNew), &oldReader); err != nil {
		t.Fatalf("legacy manifest reader rejected new manifest: %v", err)
	}
	if oldReader.ManifestID != m.ManifestID || oldReader.ActiveSkillRef != m.ActiveSkillRef || oldReader.PolicyVersion != m.PolicyVersion || oldReader.ManifestHash != m.ManifestHash {
		t.Fatalf("legacy manifest reader lost old fields: %+v", oldReader)
	}

	legacyJSON := `{"manifest_id":"man-legacy","task_id":"task-legacy","run_id":"run-legacy","dept_id":"it-ops","requester":"alice","created_at_ms":1700000000000,"trigger_source":"trigger:legacy@v1","intent_summary":"old intent","active_skill_ref":"tp-1/skill-1@1.0.0#sha256:old","refs":[],"tool_schema_digests":{},"model_profile":"mock","model_tier":"mock","policy_decision":"allowed","policy_version":"legacy@v1","approval_tickets":[],"budget":{"max_tool_calls":5},"step_ids":["step-1"],"context":{"cache_key":"k","generated_at":1,"situation_ref":"sha256:x","situation_snapshot":{},"memory_refs":[],"memory_usage":[],"evidence":[]},"manifest_hash":"sha256:legacy"}`
	var legacy orchestration.Manifest
	if err := json.Unmarshal([]byte(legacyJSON), &legacy); err != nil {
		t.Fatalf("new reader rejected legacy manifest: %v", err)
	}
	if legacy.ManifestID != "man-legacy" || legacy.ActiveSkillRef != "tp-1/skill-1@1.0.0#sha256:old" || legacy.PolicyVersion != "legacy@v1" || legacy.ManifestHash != "sha256:legacy" {
		t.Fatalf("legacy manifest decode lost fields: %+v", legacy)
	}
	if legacy.PinnedVersions != nil || legacy.PlanningMode != "" {
		t.Fatalf("legacy manifest optional fields must stay zero: %+v", legacy)
	}
	legacyTaskJSON := `{"task_id":"task-legacy","run_id":"run-legacy","workflow_id":"wf-legacy","status":"running","trigger_id":"trg-legacy","policy_version":"legacy@v1","dept_id":"it-ops","requester":"alice","requester_scope":[],"max_sensitivity":"S1","intent_summary":"old intent","source":"src","source_touchpoint":"tp-1","event_id":"e1","event_type":"src.created","event_cursor":1,"dedup_key":"d1","trace_id":"t1","budget":{"max_tool_calls":5},"used_tool_calls":0,"steps":[],"approval_ids":[],"receipt_ids":[],"manifest":` + legacyJSON + `,"reconciled":false,"created_at_ms":1,"updated_at_ms":1}`
	var legacyTask orchestration.TaskState
	if err := json.Unmarshal([]byte(legacyTaskJSON), &legacyTask); err != nil {
		t.Fatalf("legacy task with old manifest failed decode: %v", err)
	}
	if legacyTask.Manifest == nil || legacyTask.Manifest.ManifestID != "man-legacy" || legacyTask.Manifest.PinnedVersions != nil || legacyTask.Manifest.PlanningMode != "" {
		t.Fatalf("legacy task manifest unexpected: %+v", legacyTask.Manifest)
	}
}

func TestR06TemporaryPlanningGuardrailsAndConfig(t *testing.T) {
	cfg := baseCoreConfig(t)
	if cfg.Planning.MaxSteps != config.DefaultMaxPlanSteps || cfg.Planning.MaxCandidateTools != config.DefaultMaxCandidateTools {
		t.Fatalf("planning defaults unexpected: %+v", cfg.Planning)
	}
	if cfg.EffectiveMaxPlanSteps() != 12 || cfg.EffectiveMaxCandidateTools() != 20 {
		t.Fatalf("effective planning limits unexpected: %d/%d", cfg.EffectiveMaxPlanSteps(), cfg.EffectiveMaxCandidateTools())
	}
	disabledCfg := *cfg
	disabledCfg.Planning.Disabled = true
	if disabledCfg.EffectiveMaxPlanSteps() != 0 || disabledCfg.EffectiveMaxCandidateTools() != 0 {
		t.Fatalf("disabled planning limits must be off: %d/%d", disabledCfg.EffectiveMaxPlanSteps(), disabledCfg.EffectiveMaxCandidateTools())
	}
	negCfg := *cfg
	negCfg.Planning.MaxSteps = -1
	if err := negCfg.Validate(); err == nil || !strings.Contains(err.Error(), "planning max_steps") {
		t.Fatalf("negative planning limit must be rejected: %v", err)
	}

	f := newMS08ContextFixture(t)
	tooManySteps := make([]inference.PlannedStep, 0, 13)
	for i := 0; i < 13; i++ {
		tooManySteps = append(tooManySteps, inference.PlannedStep{
			ToolName: "svc.read_item", Params: map[string]any{"id": fmt.Sprintf("e-%d", i)}, Reason: "r", ExpectedImpact: "i",
		})
	}
	stepProvider := &r06ScriptedProvider{
		profile: "r06-scripted-profile",
		fn: func(req *inference.Request) (*inference.Decision, error) {
			return &inference.Decision{Summary: "thirteen steps", ModelProfile: "r06-scripted-profile", TokenUsage: 3, Steps: append([]inference.PlannedStep(nil), tooManySteps...)}, nil
		},
	}
	f.acts.Inf = stepProvider
	_, err := r06PreparePlan(t, f, "task-r06-steps-over", "trg-ctx")
	if err == nil || !strings.Contains(err.Error(), "plan_guardrail_exceeded") || !strings.Contains(err.Error(), "steps=13 max_steps=12") {
		t.Fatalf("steps guardrail did not reject 13 steps: %v", err)
	}
	recs, err := f.acts.Audit.List(0)
	if err != nil {
		t.Fatal(err)
	}
	foundRejected := false
	for _, rec := range recs {
		if rec.Decision == "plan_rejected" && strings.Contains(rec.Detail, "steps=13 max_steps=12") {
			foundRejected = true
		}
	}
	if !foundRejected {
		t.Fatalf("plan_rejected audit missing for steps guardrail: %+v", recs)
	}

	f.acts.Cfg.Planning.Disabled = true
	stored, err := r06PreparePlan(t, f, "task-r06-steps-off", "trg-ctx")
	if err != nil {
		t.Fatalf("disabled planning guardrail still rejected: %v", err)
	}
	if len(stored.Steps) != 13 || stored.Manifest == nil || stored.Manifest.PlanningMode != "skill" {
		t.Fatalf("disabled steps guardrail plan unexpected: steps=%d manifest=%+v", len(stored.Steps), stored.Manifest)
	}
	f.acts.Cfg.Planning.Disabled = false

	info, ok := f.acts.Reg.Get("tp-1")
	if !ok || info == nil {
		t.Fatal("fixture touchpoint missing")
	}
	for i := 0; i < 25; i++ {
		name := fmt.Sprintf("svc.extra_%02d", i)
		info.Tools[name] = &pb.ToolContract{
			Name: name, Description: "extra tool " + name, InputSchema: `{"type":"object"}`,
			SideEffect: pb.ToolContract_READ_ONLY, Permissions: []string{"svc.read"}, Sensitivity: "S1",
			Idempotent: true, Rollback: "none", ToolVersion: "1.2.3",
		}
	}
	if err := f.acts.Reg.Register(info); err != nil {
		t.Fatalf("register extra tools: %v", err)
	}
	f.acts.Gov.SetTriggerPolicyRules("trg-ctx", &config.PolicyRulesConfig{RequireBoundTools: r06BoolPtr(false)})
	adhocProvider := &r06ScriptedProvider{
		profile: "r06-adhoc-profile",
		fn: func(req *inference.Request) (*inference.Decision, error) {
			return &inference.Decision{
				Summary: "adhoc plan", ModelProfile: "r06-adhoc-profile", TokenUsage: 2,
				Steps: []inference.PlannedStep{{ToolName: "svc.extra_00", Params: map[string]any{"id": "e1"}, Reason: "adhoc", ExpectedImpact: "read"}},
			}, nil
		},
	}
	f.acts.Inf = adhocProvider
	stored, err = r06PreparePlan(t, f, "task-r06-adhoc", "trg-ctx")
	if err != nil {
		t.Fatalf("adhoc prepare plan failed: %v", err)
	}
	calls, toolNames := adhocProvider.snapshot()
	if calls != 1 || len(toolNames) != 20 {
		t.Fatalf("candidate tool top-K not enforced: calls=%d tools=%d %v", calls, len(toolNames), toolNames)
	}
	m := stored.Manifest
	if m == nil || m.PlanningMode != "adhoc" || m.Context == nil {
		t.Fatalf("adhoc manifest unexpected: %+v", m)
	}
	if m.Context.CandidateToolCount != 27 || m.Context.CandidateToolLimit != 20 || m.Context.CandidateToolsTrimmed != 7 {
		t.Fatalf("adhoc candidate counts unexpected: %+v", m.Context)
	}
	if m.CandidateToolCount != 27 || m.CandidateToolLimit != 20 || m.CandidateToolsTrimmed != 7 {
		t.Fatalf("adhoc manifest candidate counts unexpected: %+v", m)
	}
	if m.PinnedVersions == nil || len(m.PinnedVersions.Tools) != 20 {
		t.Fatalf("adhoc pinned tools unexpected: %+v", m.PinnedVersions)
	}
	recs, err = f.acts.Audit.List(0)
	if err != nil {
		t.Fatal(err)
	}
	foundAdhocAudit := false
	for _, rec := range recs {
		if rec.Decision == "assembled" && strings.Contains(rec.Detail, "planning_mode=adhoc") && strings.Contains(rec.Detail, "candidate_tools=27") && strings.Contains(rec.Detail, "candidate_tools_trimmed=7") {
			foundAdhocAudit = true
		}
	}
	if !foundAdhocAudit {
		t.Fatalf("assembled audit missing planning_mode=adhoc/candidate counts")
	}

	f.acts.Cfg.Planning.Disabled = true
	stored, err = r06PreparePlan(t, f, "task-r06-adhoc-off", "trg-ctx")
	if err != nil {
		t.Fatalf("adhoc plan with disabled guardrails failed: %v", err)
	}
	_, toolNames = adhocProvider.snapshot()
	if len(toolNames) != 27 {
		t.Fatalf("disabled candidate limit must pass all tools, got %d", len(toolNames))
	}
	if stored.Manifest == nil || stored.Manifest.PlanningMode != "adhoc" || stored.Manifest.Context == nil ||
		stored.Manifest.Context.CandidateToolCount != 27 || stored.Manifest.Context.CandidateToolLimit != 0 || stored.Manifest.Context.CandidateToolsTrimmed != 0 {
		t.Fatalf("disabled adhoc manifest unexpected: %+v", stored.Manifest)
	}
}
