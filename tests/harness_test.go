package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"agentos/core/app"
	"agentos/core/config"
	"agentos/demo/mcpserver"
	sys "agentos/demo/system"
	"agentos/shared/sign"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("freeAddr: %v", err)
	}
	addr := lis.Addr().String()
	_ = lis.Close()
	return addr
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if fn() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for: %s", desc)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func baseCoreConfig(t *testing.T) *config.Config {
	t.Helper()
	t.Setenv("AGENTOS_TEST_ADMIN_TOKEN", "test-admin-token")
	cfg := &config.Config{
		CoreID:        "core-test",
		GRPCListen:    freeAddr(t),
		ControlListen: "127.0.0.1:0",
		DataDir:       t.TempDir(),
		Temporal:      config.TemporalConfig{Address: "127.0.0.1:1"},
		Credit:        config.CreditConfig{Window: 12, LowWatermark: 3, HighWatermark: 6, RetryAfterMs: 20},
		Heartbeat:     config.HeartbeatConfig{IntervalMs: 200, TimeoutMs: 5000},
		DedupWindowMs: 60000,
		Funnel: config.FunnelConfig{
			Rules: []config.FunnelRule{{ID: "pass-src", Source: "src", EventType: "src.created"}},
			Storm: config.StormConfig{WindowMs: 60000, MaxPerWindow: 1000},
		},
		Triggers: []config.TriggerConfig{{
			TriggerID: "trg-src", Enabled: true, DeptID: "it-ops", Requester: "tester",
			RequesterScope: []string{"svc.read", "svc.write"}, MaxSensitivity: "S2",
			SourceTouchpoint: "tp-fake", Source: "src", EventType: "src.created",
			TargetSkill: "skill-1", ModelTier: "mock", IntentTemplate: "handle {{payload.id}}",
			Budget:            config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxTokens: 4096, MaxCostUsd: 0.05, MaxWakeups: 1000},
			WakeupQuotaPerMin: 1000, PolicyVersion: "trg-src@v1",
		}},
		Budgets:   config.BudgetsConfig{Default: config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000}, WakeupQuotaPerMin: 1000},
		Approvers: config.ApproversConfig{Allowed: []string{"approver-a", "approver-b"}, CredentialTTLMs: 60000, ApprovalTTLMs: 120000},
		Command:   config.CommandConfig{TimeoutMs: 2000, MaxAttempts: 2, ReconcileAttempts: 1, TokenTTLMs: 30000},
		Inference: config.InferenceConfig{Provider: "mock", ModelProfile: "mock-deterministic-v1"},
		Eval:      config.EvalConfig{SetPath: filepath.Join("..", "eval", "sets", "minimal-v1.json")},
		Security: config.SecurityConfig{
			Transport: config.TransportSecurity{Mode: "dev_plaintext"},
			Control: config.ControlSecurity{ReadonlyCheck: config.ReadonlyCheckSecurity{
				Enabled: true, ToolSuffixes: []string{".get_ticket"}, ParamField: "ticket_id",
			}},
		},
		AdminTokenEnv: "AGENTOS_TEST_ADMIN_TOKEN",
	}
	cfg.ApplyDefaults()
	cfg.KeyFile = filepath.Join(cfg.DataDir, "core.key")
	return cfg
}

func startCore(t *testing.T, cfg *config.Config) (*app.App, *app.RecordingStarter) {
	t.Helper()
	a, err := app.New(cfg, app.Options{TemporalDisabled: true, ControlDisabled: true})
	if err != nil {
		t.Fatalf("start core: %v", err)
	}
	t.Cleanup(a.Stop)
	return a, a.Recording
}

func startDemoEnv(t *testing.T) (demoURL, mcpURL string, s *sys.System) {
	t.Helper()
	s = sys.New()
	demoSrv := httptest.NewServer(s.Handler())
	t.Cleanup(demoSrv.Close)
	mcpSrv := httptest.NewServer(mcpserver.New(demoSrv.URL).Handler())
	t.Cleanup(mcpSrv.Close)
	return demoSrv.URL, mcpSrv.URL + "/mcp", s
}

func demoAlertingCoreMutator(tpID string) func(*config.Config) {
	return func(cfg *config.Config) {
		cfg.Funnel.Rules = []config.FunnelRule{{ID: "alerting-alert-raised", Source: "alerting", EventType: "alert.raised"}}
		cfg.Triggers = []config.TriggerConfig{{
			TriggerID: "trg-alert", Enabled: true, DeptID: "it-ops", Requester: "requester",
			RequesterScope: []string{"alerting.read", "alerting.ticket.ack"}, MaxSensitivity: "S1",
			SourceTouchpoint: tpID, Source: "alerting", EventType: "alert.raised",
			Conditions:  []config.Condition{{Field: "payload.severity", Op: "lte", Value: 2}},
			TargetSkill: "alert-triage", ModelTier: "mock", IntentTemplate: "handle {{payload.alert_id}}",
			Budget:            config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000, MaxTokens: 4096, MaxCostUsd: 0.05, MaxWakeups: 1000},
			WakeupQuotaPerMin: 1000, PolicyVersion: "trg-alert@v1",
		}}
	}
}

func startRealTouchpoint(t *testing.T, tpID, coreAddr, demoURL, mcpURL, keyPath string, mutate func(*touchpoint.Config)) *touchpoint.Touchpoint {
	t.Helper()
	dir := t.TempDir()
	cfg := &touchpoint.Config{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private",
		CoreAddr: coreAddr, DataDir: dir, KeyFile: keyPath,
		MCPServerURL: mcpURL, MCPServerName: "alerting-test",
		MCPTimeoutMs: 3000, HeartbeatIntervalMs: 120, PollIntervalMs: 30,
		ReconnectMinMs: 200, ReconnectMaxMs: 400, MaxUnackedQueue: 64,
		PEPPolicyVersion: "pep.v1", EventLogMaxEvents: 200,
		Sources: []touchpoint.SourceConfig{{
			Source: "alerting", Kind: "alert-poll", URL: demoURL,
			SchemaID: "alerting.alert", SchemaVersion: "1", PriorityDefault: "NORMAL", Sensitivity: "S1",
		}},
		Skills: touchpoint.SkillConfig{
			SourceDir: filepath.Join("..", "demo", "skills"),
			StoreDir:  filepath.Join(dir, "skills"),
			Current:   map[string]string{"alert-triage": "1.0.0"},
		},
		ToolContracts: map[string]touchpoint.ToolContractConfig{
			"alerting.list_alerts":  {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.get_alert":    {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.get_ticket":   {Permissions: []string{"alerting.read"}, Sensitivity: "S1", Rollback: "none"},
			"alerting.ack_ticket":   {Permissions: []string{"alerting.ticket.ack"}, Sensitivity: "S1", Rollback: "manual reopen"},
			"alerting.close_ticket": {Permissions: []string{"alerting.ticket.close"}, Sensitivity: "S1", Rollback: "none"},
		},
		Transport: touchpoint.TransportConfig{Mode: "dev_plaintext"},
	}
	cfg.ApplyDefaults()
	if mutate != nil {
		mutate(cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("touchpoint config: %v", err)
	}
	tp, err := touchpoint.New(cfg)
	if err != nil {
		t.Fatalf("new touchpoint: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = tp.Run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
		_ = tp.Close()
	})
	return tp
}

func waitTouchpointActive(t *testing.T, a *app.App, tpID string) {
	t.Helper()
	waitUntil(t, 8*time.Second, "touchpoint "+tpID+" active", func() bool {
		for _, info := range a.Registry.All() {
			if info.TouchpointID == tpID && info.Connected {
				return true
			}
		}
		return false
	})
}

type fakeTP struct {
	t      *testing.T
	id     string
	kp     *sign.KeyPair
	stream pb.TouchpointCore_ChannelClient
	cancel context.CancelFunc
	mu     sync.Mutex
	msgs   []*pb.CoreMessage
	notify chan struct{}
	closed chan struct{}
}

func dialFakeTP(t *testing.T, coreAddr, tpID string, kp *sign.KeyPair) *fakeTP {
	t.Helper()
	conn, err := grpc.NewClient(coreAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial core: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	stream, err := pb.NewTouchpointCoreClient(conn).Channel(ctx)
	if err != nil {
		t.Fatalf("open channel: %v", err)
	}
	f := &fakeTP{t: t, id: tpID, kp: kp, stream: stream, cancel: cancel, notify: make(chan struct{}, 1), closed: make(chan struct{})}
	go func() {
		defer close(f.closed)
		for {
			msg, err := stream.Recv()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.msgs = append(f.msgs, msg)
			f.mu.Unlock()
			select {
			case f.notify <- struct{}{}:
			default:
			}
		}
	}()
	return f
}

func (f *fakeTP) send(msg *pb.TouchpointMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stream.Send(msg)
}

func (f *fakeTP) sendHello(protocolVersion string) *pb.Welcome {
	f.t.Helper()
	ts := time.Now().UnixMilli()
	h := &pb.Hello{
		TouchpointId: f.id, OwnerDept: "it-ops", Scope: "shared",
		ProtocolVersion: protocolVersion, SupportedVersions: []string{protocolVersion},
		PublicKey: append([]byte(nil), f.kp.Public...), TimestampMs: ts,
	}
	h.AuthSignature = f.kp.Sign(sign.HelloSignMessage(f.id, protocolVersion, ts))
	if err := f.send(&pb.TouchpointMessage{ProtocolVersion: protocolVersion, Body: &pb.TouchpointMessage_Hello{Hello: h}}); err != nil {
		f.t.Fatalf("send hello: %v", err)
	}
	msg := f.waitMsg(3*time.Second, func(m *pb.CoreMessage) bool { return m.GetWelcome() != nil })
	if msg == nil {
		f.t.Fatalf("no welcome received")
	}
	return msg.GetWelcome()
}

func (f *fakeTP) waitMsg(timeout time.Duration, pred func(*pb.CoreMessage) bool) *pb.CoreMessage {
	f.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		f.mu.Lock()
		for _, m := range f.msgs {
			if pred(m) {
				f.mu.Unlock()
				return m
			}
		}
		f.mu.Unlock()
		if time.Now().After(deadline) {
			return nil
		}
		select {
		case <-f.notify:
		case <-time.After(15 * time.Millisecond):
		}
	}
}

func (f *fakeTP) countMessages(pred func(*pb.CoreMessage) bool) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, m := range f.msgs {
		if pred(m) {
			n++
		}
	}
	return n
}

func (f *fakeTP) sendEvent(ev *pb.Event) error {
	return f.send(&pb.TouchpointMessage{ProtocolVersion: "tp.v1", Body: &pb.TouchpointMessage_Event{Event: ev}})
}

func (f *fakeTP) sendRegister(manifest *pb.CapabilityManifest) *pb.RegisterAck {
	f.t.Helper()
	if err := f.send(&pb.TouchpointMessage{ProtocolVersion: "tp.v1", Body: &pb.TouchpointMessage_Register{
		Register: &pb.CapabilityManifestRegister{Manifest: manifest},
	}}); err != nil {
		f.t.Fatalf("send register: %v", err)
	}
	msg := f.waitMsg(3*time.Second, func(m *pb.CoreMessage) bool {
		return m.GetRegisterAck() != nil
	})
	if msg == nil {
		f.t.Fatalf("no register ack received")
	}
	return msg.GetRegisterAck()
}

func (f *fakeTP) sendRegisterFrame(manifest *pb.CapabilityManifest) error {
	return f.send(&pb.TouchpointMessage{ProtocolVersion: "tp.v1", Body: &pb.TouchpointMessage_Register{
		Register: &pb.CapabilityManifestRegister{Manifest: manifest},
	}})
}

func (f *fakeTP) waitRegisterAckOrClose(timeout time.Duration) (*pb.RegisterAck, bool) {
	f.t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		f.mu.Lock()
		for _, m := range f.msgs {
			if ack := m.GetRegisterAck(); ack != nil {
				f.mu.Unlock()
				return ack, false
			}
		}
		f.mu.Unlock()
		select {
		case <-f.closed:
			f.mu.Lock()
			defer f.mu.Unlock()
			for _, m := range f.msgs {
				if ack := m.GetRegisterAck(); ack != nil {
					return ack, true
				}
			}
			return nil, true
		case <-f.notify:
		case <-timer.C:
			return nil, false
		}
	}
}

func testManifest(t *testing.T, kp *sign.KeyPair, tpID string) *pb.CapabilityManifest {
	t.Helper()
	m := &pb.CapabilityManifest{
		TouchpointId:    tpID,
		OwnerDept:       "it-ops",
		Scope:           "shared",
		ProtocolVersion: "tp.v1",
		Description:     "fake touchpoint for protocol tests",
		Tools: []*pb.ToolContract{
			{
				Name: "svc.read_item", Description: "read an item", InputSchema: `{"type":"object"}`,
				SideEffect: pb.ToolContract_READ_ONLY, Permissions: []string{"svc.read"},
				Sensitivity: "S1", Idempotent: true, Rollback: "none",
			},
			{
				Name: "svc.write_item", Description: "write an item", InputSchema: `{"type":"object"}`,
				SideEffect: pb.ToolContract_REVERSIBLE_WRITE, Permissions: []string{"svc.write"},
				Sensitivity: "S1", Idempotent: true, Rollback: "revert",
			},
		},
		Skills: []*pb.SkillIndex{{
			SkillId: "skill-1", Name: "Skill One", Version: "1.0.0", Purpose: "test skill",
			System: "svc", Permissions: []string{"svc.read"}, Sensitivity: "S1",
			BoundMcpServer: "svc", BoundTools: []string{"svc.read_item"},
			Digest: "sha256:testskilldigest", HistoryVersions: []string{"0.9.0"},
		}},
		Events:        []*pb.EventSource{{Source: "src", SchemaId: "src.event", SchemaVersion: "1"}},
		Connection:    &pb.ConnectionInfo{Transport: "grpc-bidi-stream"},
		GeneratedAtMs: time.Now().UnixMilli(),
	}
	if err := sign.PrepareManifest(kp, m); err != nil {
		t.Fatalf("prepare manifest: %v", err)
	}
	return m
}

func testEvent(id, dedupKey string, cursor int64) *pb.Event {
	payload, _ := json.Marshal(map[string]any{"id": id, "severity": 1})
	return &pb.Event{
		EventId: id, TouchpointId: "tp-fake", Source: "src", SchemaId: "src.event", SchemaVersion: "1",
		Cursor: cursor, DedupKey: dedupKey, Priority: pb.Event_HIGH, Sensitivity: "S1",
		OccurredAtMs: time.Now().UnixMilli(), Payload: payload, TraceId: "trace-" + id,
		EntityId: id, EventType: "src.created",
	}
}

var _ = io.Discard
var _ = http.StatusOK
var _ = fmt.Sprintf
