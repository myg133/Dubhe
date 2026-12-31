package tests

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/bridge"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/orchestration"
	"agentos/core/store"
	sys "agentos/demo/system"
	"agentos/shared/sign"
	"agentos/touchpoint"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type r19Env struct {
	temporalAddr string
	a, b         *app.App
	demo         *sys.System
	tp           *touchpoint.Touchpoint
	dirA, dirB   string
	northA       string
	northB       string
}

func r19BridgeBase(t *testing.T, coreID, queue, temporalAddr, grpcAddr, northAddr, dir string) *config.Config {
	t.Helper()
	cfg := baseCoreConfig(t)
	cfg.CoreID = coreID
	cfg.GRPCListen = grpcAddr
	cfg.ControlListen = "127.0.0.1:0"
	cfg.NorthboundListen = northAddr
	cfg.DataDir = dir
	cfg.KeyFile = filepath.Join(dir, "core.key")
	cfg.Temporal = config.TemporalConfig{Address: temporalAddr, Namespace: "default", TaskQueue: queue}
	cfg.Command = config.CommandConfig{TimeoutMs: 20000, MaxAttempts: 2, ReconcileAttempts: 1, TokenTTLMs: 30000}
	cfg.Reconcile = config.ReconcileConfig{Enabled: true, InProgressMaxWaitMs: 3000, PollIntervalMs: 20}
	cfg.Approvers = config.ApproversConfig{
		Allowed: []string{"approver-a", "approver-b"}, Roles: []string{"approver"},
		CredentialTTLMs: 60000, ApprovalTTLMs: 120000,
	}
	cfg.Triggers = nil
	return cfg
}

type r19Opts struct {
	aPeerEndpoint func(defaultEndpoint string) string
	bPeerEndpoint func(defaultEndpoint string) string
}

func r19StartEnv(t *testing.T) *r19Env {
	t.Helper()
	return r19StartEnvWith(t, r19Opts{})
}

func r19StartEnvWith(t *testing.T, opt r19Opts) *r19Env {
	t.Helper()
	temporalAddr := startTestTemporal(t)
	dirA := t.TempDir()
	dirB := t.TempDir()
	northA := freeAddr(t)
	northB := freeAddr(t)
	grpcA := freeAddr(t)
	grpcB := freeAddr(t)

	kpA, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := kpA.Save(filepath.Join(dirA, "bridge.key")); err != nil {
		t.Fatal(err)
	}
	kpB, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := kpB.Save(filepath.Join(dirB, "bridge.key")); err != nil {
		t.Fatal(err)
	}
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpKeyPath := filepath.Join(dirB, "tp.key")
	if err := tpKeys.Save(tpKeyPath); err != nil {
		t.Fatal(err)
	}

	cfgA := r19BridgeBase(t, "hub-a", "r19-hub-a", temporalAddr, grpcA, northA, dirA)
	cfgA.Bridge = config.BridgeConfig{
		Enabled: true, BridgeID: "hub-a", KeyFile: filepath.Join(dirA, "bridge.key"),
		HeartbeatIntervalMs: 100, ReconnectMinMs: 40, ReconnectMaxMs: 300, RequestTimeoutMs: 1500,
		PollIntervalMs: 25, DelegationTimeoutMs: 15000, CrossIntervalMs: 80,
		MaxSensitivity: "S1", DelegateMaxSensitivity: "S1",
		Peers: []config.BridgePeerConfig{{
			PeerID: "hub-b", CoreID: "hub-b", Endpoint: func() string {
				ep := "http://" + northB
				if opt.aPeerEndpoint != nil {
					return opt.aPeerEndpoint(ep)
				}
				return ep
			}(),
			PublicKey:    base64.StdEncoding.EncodeToString(kpB.Public),
			AllowedDepts: []string{"it-ops"}, MaxSensitivity: "S1",
		}},
	}
	cfgB := r19BridgeBase(t, "hub-b", "r19-hub-b", temporalAddr, grpcB, northB, dirB)
	cfgB.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: "tp-b", OwnerDept: "it-ops", Scope: "dept-private",
		PublicKey: sign.EncodePublicKey(tpKeys.Public),
	}}
	cfgB.Bridge = config.BridgeConfig{
		Enabled: true, BridgeID: "hub-b", KeyFile: filepath.Join(dirB, "bridge.key"),
		HeartbeatIntervalMs: 100, ReconnectMinMs: 40, ReconnectMaxMs: 300, RequestTimeoutMs: 1500,
		PollIntervalMs: 25, DelegationTimeoutMs: 15000, CrossIntervalMs: 80,
		MaxSensitivity: "S1", DelegateAllowedSkills: []string{"alert-triage"},
		DelegateDept: "it-ops", DelegateScope: []string{"alerting.read", "alerting.ticket.ack"},
		DelegateMaxSensitivity: "S1",
		Peers: []config.BridgePeerConfig{{
			PeerID: "hub-a", CoreID: "hub-a", Endpoint: func() string {
				ep := "http://" + northA
				if opt.bPeerEndpoint != nil {
					return opt.bPeerEndpoint(ep)
				}
				return ep
			}(),
			PublicKey:    base64.StdEncoding.EncodeToString(kpA.Public),
			AllowedDepts: []string{"it-ops"}, MaxSensitivity: "S1",
		}},
	}
	cfgA.ApplyDefaults()
	cfgB.ApplyDefaults()
	if err := cfgA.Validate(); err != nil {
		t.Fatalf("config A validate: %v", err)
	}
	if err := cfgB.Validate(); err != nil {
		t.Fatalf("config B validate: %v", err)
	}
	bApp, err := app.New(cfgB, app.Options{TemporalDisabled: false, ControlDisabled: false})
	if err != nil {
		t.Fatalf("start hub-b: %v", err)
	}
	t.Cleanup(bApp.Stop)
	demoURL, mcpURL, demoSystem := startDemoEnv(t)
	tp := startRealTouchpoint(t, "tp-b", bApp.GRPCAddr(), demoURL, mcpURL, tpKeyPath, nil)
	waitTouchpointActive(t, bApp, "tp-b")
	aApp, err := app.New(cfgA, app.Options{TemporalDisabled: false, ControlDisabled: false})
	if err != nil {
		t.Fatalf("start hub-a: %v", err)
	}
	t.Cleanup(aApp.Stop)
	env := &r19Env{temporalAddr: temporalAddr, a: aApp, b: bApp, demo: demoSystem, tp: tp, dirA: dirA, dirB: dirB, northA: northA, northB: northB}
	waitUntil(t, 12*time.Second, "bridge peers connected both sides", func() bool {
		return r19ConnectedPeers(aApp) == 1 && r19ConnectedPeers(bApp) == 1
	})
	return env
}

func r19ConnectedPeers(a *app.App) int {
	if a == nil || a.Bridge == nil {
		return -1
	}
	st := a.Bridge.Status()
	n, _ := st["connected_peers"].(int)
	return n
}

func r19PeerStatus(a *app.App, peerID string) map[string]any {
	if a == nil || a.Bridge == nil {
		return nil
	}
	st := a.Bridge.Status()
	peers, _ := st["peers"].([]map[string]any)
	for _, p := range peers {
		if id, _ := p["peer_id"].(string); id == peerID {
			return p
		}
	}
	return nil
}

func r19PendingApproval(t *testing.T, a *app.App, taskID string) *governance.ApprovalRecord {
	t.Helper()
	var found *governance.ApprovalRecord
	waitUntil(t, 12*time.Second, "pending approval for task "+taskID, func() bool {
		list, err := a.Gov.ListApprovals(governance.ApprovalPending)
		if err != nil {
			return false
		}
		for _, ap := range list {
			if ap != nil && ap.TaskID == taskID {
				cp := *ap
				found = &cp
				return true
			}
		}
		return false
	})
	return found
}

func r19Approve(t *testing.T, a *app.App, approver string, ap *governance.ApprovalRecord, comment string) {
	t.Helper()
	ident := hub.Identity{
		Subject: approver, DeptID: "it-ops", Roles: []string{"approver"},
		Scope: []string{"*"}, MaxSensitivity: "S1",
	}
	res, herr := a.Hub.DecideApproval(context.Background(), ident, hub.ApprovalDecisionRequest{
		ApprovalID: ap.ApprovalID, ArgsDigest: ap.ArgsDigest, Decision: "approved", Comment: comment,
	})
	if herr != nil {
		t.Fatalf("approve %s by %s failed: %v", ap.ApprovalID, approver, herr)
	}
	if !res.Final || res.Status != "approved" {
		t.Fatalf("approval result unexpected: %+v", res)
	}
}

func r19WaitTaskTerminal(t *testing.T, a *app.App, taskID string, timeout time.Duration) *orchestration.TaskState {
	t.Helper()
	var out *orchestration.TaskState
	waitUntil(t, timeout, "task "+taskID+" terminal", func() bool {
		task, ok, err := a.State.GetTask(taskID)
		if err != nil || !ok || task == nil || !task.IsTerminal() {
			return false
		}
		cp := *task
		out = &cp
		return true
	})
	return out
}

func r19FindTaskByRequester(t *testing.T, a *app.App, requester string) *orchestration.TaskState {
	t.Helper()
	var found *orchestration.TaskState
	waitUntil(t, 12*time.Second, "task by requester "+requester, func() bool {
		list, err := a.State.ListTasks()
		if err != nil {
			return false
		}
		for _, task := range list {
			if task != nil && task.Requester == requester {
				cp := *task
				found = &cp
				return true
			}
		}
		return false
	})
	return found
}

func r19HasAudit(a *app.App, decision, detailPart string) bool {
	recs, err := a.Audit.List(0)
	if err != nil {
		return false
	}
	for _, r := range recs {
		if r.Decision == decision && (detailPart == "" || strings.Contains(r.Detail, detailPart)) {
			return true
		}
	}
	return false
}

func r19AuditDecisions(a *app.App) map[string]int {
	out := map[string]int{}
	recs, err := a.Audit.List(0)
	if err != nil {
		return out
	}
	for _, r := range recs {
		out[r.Decision]++
	}
	return out
}

func r19SubmitDelegationIntent(t *testing.T, a *app.App, alice hub.Identity, idem, peerID, targetSkill, intent string, ctxData map[string]any) hub.IntentResult {
	t.Helper()
	ctxMap := map[string]any{"peer_id": peerID, "target_skill": targetSkill, "intent": intent}
	for k, v := range ctxData {
		ctxMap[k] = v
	}
	res, herr := a.Hub.SubmitIntent(context.Background(), alice, hub.IntentRequest{
		Text: "经星桥委派任务：" + intent, IdempotencyKey: idem,
		TaskHint: &hub.TaskHint{SkillID: "bridge-delegate", SkillVersion: "1.0.0", TouchpointID: "bridge", Context: ctxMap},
	})
	if herr != nil {
		t.Fatalf("submit delegation intent failed: code=%s msg=%s", herr.Code, herr.Message)
	}
	return res
}

func r19ControlPost(t *testing.T, addr, path, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "http://"+addr+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Admin-Token", "test-admin-token")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("control post %s: %v", path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func r19FindTaskByRequesterExcept(t *testing.T, a *app.App, requester, excludeTaskID string) *orchestration.TaskState {
	t.Helper()
	var found *orchestration.TaskState
	waitUntil(t, 12*time.Second, "task by requester "+requester+" excluding "+excludeTaskID, func() bool {
		list, err := a.State.ListTasks()
		if err != nil {
			return false
		}
		for _, task := range list {
			if task != nil && task.Requester == requester && task.TaskID != excludeTaskID {
				cp := *task
				found = &cp
				return true
			}
		}
		return false
	})
	return found
}

func r19DecodeResultJSON(s string) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal([]byte(s), &out)
	return out
}

type r19InboxRecord struct {
	PeerID string `json:"peer_id"`
	Seq    uint64 `json:"seq"`
	Event  struct {
		Seq       uint64 `json:"seq"`
		EventType string `json:"event_type"`
		DeptID    string `json:"dept_id"`
		Sens      string `json:"sensitivity"`
		Payload   any    `json:"payload"`
	} `json:"event"`
}

func r19Inbox(t *testing.T, a *app.App, peerID string) []r19InboxRecord {
	t.Helper()
	out := []r19InboxRecord{}
	prefix := "bridge:inbox:" + peerID + ":"
	err := a.Store.View(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BKv))
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error {
			if !strings.HasPrefix(string(k), prefix) {
				return nil
			}
			var rec r19InboxRecord
			if json.Unmarshal(v, &rec) == nil {
				out = append(out, rec)
			}
			return nil
		})
	})
	if err != nil {
		t.Fatalf("read inbox: %v", err)
	}
	return out
}

func r19AppendEvent(t *testing.T, a *app.App, source string, cursor int64, tpID, eventType, sens string, payload map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(payload)
	nowMs := time.Now().UnixMilli()
	ev := &pb.Event{
		EventId: fmt.Sprintf("evt-r19-%s-%d", source, cursor), TouchpointId: tpID, Source: source,
		SchemaId: eventType, SchemaVersion: "1", Cursor: cursor,
		DedupKey: fmt.Sprintf("dk-r19-%s-%d", source, cursor), Priority: pb.Event_NORMAL,
		Sensitivity: sens, OccurredAtMs: nowMs, Payload: raw, TraceId: "trace-r19-" + source,
		EntityId: "ent-r19", EventType: eventType,
	}
	if _, err := a.Store.AppendEvent(tpID, ev, nowMs, 60000); err != nil {
		t.Fatalf("append event: %v", err)
	}
}

func r19InboxPayload(rec r19InboxRecord) map[string]any {
	m, _ := rec.Event.Payload.(map[string]any)
	return m
}

type r19Proxy struct {
	target  *url.URL
	ln      net.Listener
	srv     *http.Server
	client  *http.Client
	down    atomic.Bool
	dropMu  sync.Mutex
	dropURI string
}

func newR19Proxy(t *testing.T, targetEndpoint string) *r19Proxy {
	t.Helper()
	u, err := url.Parse(targetEndpoint)
	if err != nil {
		t.Fatalf("proxy target: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("proxy listen: %v", err)
	}
	p := &r19Proxy{target: u, ln: ln, client: &http.Client{Timeout: 5 * time.Second}}
	p.srv = &http.Server{Handler: http.HandlerFunc(p.serve)}
	go func() { _ = p.srv.Serve(ln) }()
	t.Cleanup(func() {
		p.srv.Close()
		_ = ln.Close()
	})
	return p
}

func (p *r19Proxy) URL() string { return "http://" + p.ln.Addr().String() }

func (p *r19Proxy) SetDown(v bool) { p.down.Store(v) }

func (p *r19Proxy) DropNext(method, uriPath string) {
	p.dropMu.Lock()
	p.dropURI = method + " " + uriPath
	p.dropMu.Unlock()
}

func (p *r19Proxy) serve(w http.ResponseWriter, r *http.Request) {
	if p.down.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"code":"ERR_BRIDGE_INTERNAL","message":"proxy_down"}`))
		return
	}
	body, _ := io.ReadAll(r.Body)
	_ = r.Body.Close()
	url := p.target.Scheme + "://" + p.target.Host + r.URL.RequestURI()
	req, err := http.NewRequestWithContext(r.Context(), r.Method, url, strings.NewReader(string(body)))
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	req.Header = r.Header.Clone()
	resp, err := p.client.Do(req)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	respBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	drop := false
	p.dropMu.Lock()
	if p.dropURI != "" && p.dropURI == r.Method+" "+r.URL.Path {
		p.dropURI = ""
		drop = true
	}
	p.dropMu.Unlock()
	if drop {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"code":"ERR_BRIDGE_INTERNAL","message":"response_dropped"}`))
		return
	}
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(respBody)
}

func r19PeerSituation(a *app.App, peerID string) *bridge.SituationSummary {
	if a == nil || a.Bridge == nil {
		return nil
	}
	st := a.Bridge.Status()
	peers, _ := st["peers"].([]map[string]any)
	for _, p := range peers {
		if id, _ := p["peer_id"].(string); id == peerID {
			if s, ok := p["situation_summary"].(*bridge.SituationSummary); ok {
				return s
			}
		}
	}
	return nil
}
