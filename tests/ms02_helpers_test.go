package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"google.golang.org/grpc"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type fakeCore struct {
	pb.UnimplementedTouchpointCoreServer
	coreKP       *sign.KeyPair
	source       string
	initial      int32
	registerCred int32
	ready        chan struct{}
	readyOnce    sync.Once
	sendCh       chan *pb.CoreMessage
	mu           sync.Mutex
	msgs         []*pb.TouchpointMessage
}

func startFakeCore(t *testing.T, coreKP *sign.KeyPair, source string, initial, registerCred int32) (*fakeCore, string) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeCore{
		coreKP: coreKP, source: source, initial: initial, registerCred: registerCred,
		ready: make(chan struct{}), sendCh: make(chan *pb.CoreMessage, 128),
	}
	srv := grpc.NewServer()
	pb.RegisterTouchpointCoreServer(srv, f)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() {
		srv.Stop()
		_ = lis.Close()
	})
	return f, lis.Addr().String()
}

func (f *fakeCore) Channel(stream pb.TouchpointCore_ChannelServer) error {
	first, err := stream.Recv()
	if err != nil {
		return nil
	}
	hello := first.GetHello()
	if hello == nil {
		return nil
	}
	now := time.Now().UnixMilli()
	welcome := &pb.Welcome{
		Accepted: true, ConnectionId: "conn-fake-core", AcceptedProtocolVersion: "tp.v1",
		CorePublicKey: append([]byte(nil), f.coreKP.Public...), InitialCredit: f.initial,
		CreditWindow: f.initial, HeartbeatIntervalMs: 1000, ConnectionState: "registering", ServerTimeMs: now,
	}
	if err := stream.Send(&pb.CoreMessage{ProtocolVersion: "tp.v1", Body: &pb.CoreMessage_Welcome{Welcome: welcome}}); err != nil {
		return nil
	}
	reg, err := stream.Recv()
	if err != nil {
		return nil
	}
	mv := ""
	if r := reg.GetRegister(); r != nil && r.GetManifest() != nil {
		mv = r.GetManifest().GetManifestVersion()
	}
	ack := &pb.RegisterAck{
		Accepted: true, ManifestVersion: mv, Credit: f.registerCred, AcceptedProtocolVersion: "tp.v1",
		Subscriptions: []*pb.SubscriptionGrant{{SubscriptionId: "sub-" + hello.TouchpointId + "-" + f.source, Source: f.source}},
	}
	if err := stream.Send(&pb.CoreMessage{ProtocolVersion: "tp.v1", Body: &pb.CoreMessage_RegisterAck{RegisterAck: ack}}); err != nil {
		return nil
	}
	f.readyOnce.Do(func() { close(f.ready) })
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			msg, err := stream.Recv()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.msgs = append(f.msgs, msg)
			f.mu.Unlock()
		}
	}()
	for {
		select {
		case <-done:
			return nil
		case msg := <-f.sendCh:
			if err := stream.Send(msg); err != nil {
				return nil
			}
		}
	}
}

func (f *fakeCore) waitReady(t *testing.T) {
	t.Helper()
	select {
	case <-f.ready:
	case <-time.After(5 * time.Second):
		t.Fatal("fake core not ready")
	}
}

func (f *fakeCore) send(msg *pb.CoreMessage) {
	f.sendCh <- msg
}

func (f *fakeCore) snapshot() []*pb.TouchpointMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*pb.TouchpointMessage(nil), f.msgs...)
}

func (f *fakeCore) waitMsg(t *testing.T, timeout time.Duration, desc string, pred func(*pb.TouchpointMessage) bool) *pb.TouchpointMessage {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		for _, m := range f.snapshot() {
			if pred(m) {
				return m
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", desc)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type scriptedProvider struct {
	mu     sync.Mutex
	calls  int
	first  *inference.Decision
	second *inference.Decision
}

func (p *scriptedProvider) Name() string         { return "scripted" }
func (p *scriptedProvider) ModelProfile() string { return "scripted-v1" }

func (p *scriptedProvider) Decide(ctx context.Context, req *inference.Request) (*inference.Decision, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.calls == 1 && p.first != nil {
		cp := *p.first
		return &cp, nil
	}
	if p.second != nil {
		cp := *p.second
		return &cp, nil
	}
	return nil, errors.New("scripted provider: no decision configured")
}

func (p *scriptedProvider) Calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func newScriptedDecision(steps []inference.PlannedStep) *inference.Decision {
	return &inference.Decision{Summary: "scripted decision", Steps: steps, ModelProfile: "scripted-v1"}
}

type timeoutGateway struct {
	state         *orchestration.StateStore
	taskID        string
	stepID        string
	ackedObserved bool
	mu            sync.Mutex
}

func (g *timeoutGateway) DescribeSkill(ctx context.Context, tpID, skillID, version, traceID string) (*pb.SkillSummary, error) {
	return nil, errors.New("unused")
}

func (g *timeoutGateway) FetchSkill(ctx context.Context, tpID, skillID, version, expectedDigest, traceID string) (*pb.SkillDocument, error) {
	return nil, errors.New("unused")
}

func (g *timeoutGateway) SendCommandAndWaitReceipt(ctx context.Context, cmd *pb.Command) (*pb.Receipt, error) {
	return g.SendCommandAndWaitReceiptWithAck(ctx, cmd, nil)
}

func (g *timeoutGateway) SendCommandAndWaitReceiptWithAck(ctx context.Context, cmd *pb.Command, onAck func()) (*pb.Receipt, error) {
	if onAck != nil {
		onAck()
		task, ok, _ := g.state.GetTask(g.taskID)
		if ok {
			if st := task.FindStep(g.stepID); st != nil && st.Status == orchestration.StepAcked {
				g.mu.Lock()
				g.ackedObserved = true
				g.mu.Unlock()
			}
		}
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func approvePendingForTask(t *testing.T, gov *governance.Governance, env *testsuite.TestWorkflowEnvironment, taskID string, wantApprovers int) bool {
	t.Helper()
	pending, err := gov.ListApprovals(governance.ApprovalPending)
	if err != nil {
		t.Errorf("list approvals: %v", err)
		return false
	}
	for _, rec := range pending {
		if rec.TaskID != taskID {
			continue
		}
		approvers := []string{"approver-a"}
		if wantApprovers >= 2 {
			approvers = []string{"approver-a", "approver-b"}
		}
		var cred *pb.ApprovalCredential
		var approved *governance.ApprovalRecord
		for _, ap := range approvers {
			a, c, final, err := gov.DecideApproval(rec.ApprovalID, "approved", ap, "approved in test")
			if err != nil {
				t.Errorf("decide approval by %s: %v", ap, err)
				return false
			}
			if final {
				cred = c
				approved = a
			}
		}
		if cred == nil || approved == nil {
			t.Errorf("approval %s did not finalize", rec.ApprovalID)
			return false
		}
		raw, err := signCredentialJSON(cred)
		if err != nil {
			t.Errorf("marshal credential: %v", err)
			return false
		}
		env.SignalWorkflow(orchestration.SignalApproval, orchestration.ApprovalSignal{
			ApprovalID: rec.ApprovalID, Decision: "approved", Approvers: approved.Approvers,
			CredentialJSON: raw, ArgsDigest: rec.ArgsDigest,
		})
		return true
	}
	return false
}

func signCredentialJSON(cred *pb.ApprovalCredential) ([]byte, error) {
	return store.MarshalProto(cred)
}

func postControlJSON(t *testing.T, addr, path string, body any) (map[string]any, int) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if tok := os.Getenv("AGENTOS_TEST_ADMIN_TOKEN"); tok != "" {
		req.Header.Set("X-Admin-Token", tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out, resp.StatusCode
}

func makeTaskState(t *testing.T, taskID, runID, sourceTP string, budget config.BudgetConfig, scope []string) *orchestration.TaskState {
	t.Helper()
	now := time.Now().UnixMilli()
	return &orchestration.TaskState{
		TaskID: taskID, RunID: runID, WorkflowID: "wf-" + taskID, Status: orchestration.TaskReceived,
		TriggerID: "trg-alert", PolicyVersion: "trg-alert@v1", DeptID: "it-ops",
		Requester: "requester", RequesterScope: append([]string(nil), scope...), MaxSensitivity: "S1",
		IntentSummary: "handle alert", Source: "alerting", SourceTouchpoint: sourceTP,
		TraceID: "trace-" + taskID, Budget: budget, Steps: []*orchestration.StepState{},
		ApprovalIDs: []string{}, ReceiptIDs: []string{}, CreatedAtMs: now, UpdatedAtMs: now,
	}
}

func taskWorkflowInput(taskID, runID, sourceTP string, alertID, ticketID string, budget config.BudgetConfig, scope []string) orchestration.TaskWorkflowInput {
	return orchestration.TaskWorkflowInput{
		TaskID: taskID, RunID: runID,
		Trigger: orchestration.TriggerInput{
			TriggerID: "trg-alert", PolicyVersion: "trg-alert@v1", DeptID: "it-ops", Requester: "requester",
			RequesterScope: append([]string(nil), scope...), MaxSensitivity: "S1",
			SourceTouchpoint: sourceTP, Source: "alerting", EventID: "evt-" + taskID, EventType: "alert.raised",
			IntentSummary: "handle alert", TargetSkill: "alert-triage", ModelTier: "mock", Budget: budget,
			EventContext: map[string]any{
				"source": "alerting", "event_type": "alert.raised",
				"payload": map[string]any{"alert_id": alertID, "ticket_id": ticketID, "severity": 1},
			},
		},
		Opts: orchestration.WorkflowOpts{
			CommandTimeoutMs: 2500, CommandMaxAttempts: 2,
			ReconcileTimeoutMs: 2500, ReconcileMaxAttempts: 2, ApprovalTimeoutMs: 120000,
		},
	}
}

func auditDecisions(t *testing.T, au *audit.Logger) []string {
	t.Helper()
	recs, err := au.List(0)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(recs))
	for _, r := range recs {
		out = append(out, r.Decision)
	}
	return out
}

func indexOf(list []string, want string) int {
	for i, v := range list {
		if v == want {
			return i
		}
	}
	return -1
}

var _ = fmt.Sprintf
var _ = registry.New
