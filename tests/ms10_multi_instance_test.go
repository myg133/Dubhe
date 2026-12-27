package tests

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"agentos/core/app"
	"agentos/core/config"
	"agentos/core/orchestration"
	"agentos/shared/sign"
	"agentos/touchpoint"
)

type ms10TCPProxy struct {
	ln     net.Listener
	mu     sync.RWMutex
	target string
	closed bool
	conns  map[net.Conn]struct{}
	wg     sync.WaitGroup
}

func startMS10TCPProxy(t *testing.T, target string) *ms10TCPProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &ms10TCPProxy{ln: ln, target: target, conns: map[net.Conn]struct{}{}}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			if p.closed {
				p.mu.Unlock()
				_ = c.Close()
				return
			}
			p.conns[c] = struct{}{}
			p.mu.Unlock()
			go p.handle(c)
		}
	}()
	t.Cleanup(p.close)
	return p
}

func (p *ms10TCPProxy) addr() string { return p.ln.Addr().String() }

func (p *ms10TCPProxy) setTarget(target string) {
	p.mu.Lock()
	p.target = target
	p.mu.Unlock()
}

func (p *ms10TCPProxy) handle(client net.Conn) {
	p.mu.RLock()
	target := p.target
	p.mu.RUnlock()
	upstream, err := net.DialTimeout("tcp", target, 2*time.Second)
	if err != nil {
		_ = client.Close()
		return
	}
	p.wg.Add(1)
	defer p.wg.Done()
	defer func() {
		_ = client.Close()
		_ = upstream.Close()
		p.mu.Lock()
		delete(p.conns, client)
		delete(p.conns, upstream)
		p.mu.Unlock()
	}()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, client)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, upstream)
		done <- struct{}{}
	}()
	<-done
}

func (p *ms10TCPProxy) close() {
	p.mu.Lock()
	p.closed = true
	_ = p.ln.Close()
	for c := range p.conns {
		_ = c.Close()
	}
	p.mu.Unlock()
	p.wg.Wait()
}

func resetMS10Postgres(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dsn := ms10PGDSN()
	admin, err := pgxpool.New(ctx, dsn)
	if err == nil {
		err = admin.Ping(ctx)
	}
	if err != nil {
		if admin != nil {
			admin.Close()
		}
		t.Skipf("postgres unavailable at %s: %v", ms10DSNLabel(dsn), err)
	}
	if _, err := admin.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		admin.Close()
		t.Fatalf("reset postgres schema: %v", err)
	}
	admin.Close()
	return dsn
}

func ms10CheckRedis(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 800*time.Millisecond)
	if err != nil {
		t.Skipf("redis unavailable at %s: %v", addr, err)
	}
	_ = conn.Close()
}

func ms10MultiCfg(t *testing.T, dir, keyFile, temporalAddr, tpID, tpPub, redisPrefix, taskQueue string) *config.Config {
	t.Helper()
	cfg := baseCoreConfig(t)
	demoAlertingCoreMutator(tpID)(cfg)
	cfg.Temporal = config.TemporalConfig{Address: temporalAddr, Namespace: "default", TaskQueue: taskQueue}
	cfg.ColdStart = config.ColdStartConfig{ExpectedTouchpoints: []string{tpID}, MaxWaitMs: 15000}
	cfg.ExpectedTouchpoints = []config.ExpectedTouchpoint{{
		TouchpointID: tpID, OwnerDept: "it-ops", Scope: "dept-private", PublicKey: tpPub,
	}}
	cfg.DataDir = dir
	cfg.KeyFile = keyFile
	cfg.GRPCListen = freeAddr(t)
	cfg.ControlListen = "127.0.0.1:0"
	cfg.NorthboundListen = ""
	cfg.Storage.Driver = "postgres"
	cfg.Storage.Postgres.DSNEnv = "AGENTOS_POSTGRES_DSN"
	cfg.Storage.ConsumerLeaseTTLMs = 700
	cfg.Registry.Driver = "redis"
	cfg.Registry.Redis.AddrEnv = "AGENTOS_REDIS_ADDR"
	cfg.Registry.Redis.Prefix = redisPrefix
	cfg.Registry.Redis.LeaseTTLMs = 1500
	cfg.ObjectStore.Dir = filepath.Join(dir, "objects")
	cfg.Assets.ContentRoot = filepath.Join(dir, "assets")
	cfg.Eval.SetPath = filepath.Join("..", "eval", "sets", "minimal-v1.json")
	cfg.ApplyDefaults()
	cfg.KeyFile = keyFile
	return cfg
}

func ms10Instances(t *testing.T, mutate func(*config.Config)) (*app.App, *app.App, string, string) {
	t.Helper()
	dsn := resetMS10Postgres(t)
	t.Setenv("AGENTOS_POSTGRES_DSN", dsn)
	redisAddr := "127.0.0.1:6379"
	ms10CheckRedis(t, redisAddr)
	t.Setenv("AGENTOS_REDIS_ADDR", redisAddr)
	t.Setenv("AGENTOS_RELAY_SECRET", "ms10-multi-relay-secret")
	proc := startMS10TemporalProc(t)
	tpID := "tp-ms10-multi"
	tpKeys, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	tpKeyPath := filepath.Join(root, "tp.key")
	if err := tpKeys.Save(tpKeyPath); err != nil {
		t.Fatal(err)
	}
	tpPub := sign.EncodePublicKey(tpKeys.Public)
	keyPath := filepath.Join(root, "core.key")
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if err := kp.Save(keyPath); err != nil {
		t.Fatal(err)
	}
	prefix := "ms10-" + time.Now().Format("150405.000") + ":"
	queue := "agent-os-core-ms10-multi"
	appA, err := app.New(ms10MultiCfg(t, filepath.Join(root, "a"), keyPath, proc.addr, tpID, tpPub, prefix, queue), app.Options{TemporalDisabled: false, ControlDisabled: true})
	if err != nil {
		t.Fatalf("start instance A: %v", err)
	}
	appB, err := app.New(ms10MultiCfg(t, filepath.Join(root, "b"), keyPath, proc.addr, tpID, tpPub, prefix, queue), app.Options{TemporalDisabled: false, ControlDisabled: true})
	if err != nil {
		appA.Stop()
		t.Fatalf("start instance B: %v", err)
	}
	t.Cleanup(appA.Stop)
	t.Cleanup(appB.Stop)
	return appA, appB, tpID, tpKeyPath
}

func TestMS10MultiInstanceSharedStateFailoverSingleConsumer(t *testing.T) {
	a, b, tpID, tpKeyPath := ms10Instances(t, nil)
	if !a.Gateway.Status().ColdStart || !b.Gateway.Status().ColdStart {
		t.Fatalf("both fresh instances should start in cold-start: a=%v b=%v", a.Gateway.Status().ColdStart, b.Gateway.Status().ColdStart)
	}
	proxy := startMS10TCPProxy(t, a.GRPCAddr())
	demoURL, mcpURL, demoSys := startDemoEnv(t)
	startRealTouchpoint(t, tpID, proxy.addr(), demoURL, mcpURL, tpKeyPath, func(tc *touchpoint.Config) {
		tc.HeartbeatIntervalMs = 200
		tc.PollIntervalMs = 40
		tc.ReconnectMinMs = 120
		tc.ReconnectMaxMs = 300
	})
	waitUntil(t, 15*time.Second, "both instances end cold start from shared registry", func() bool {
		return !a.Gateway.Status().ColdStart && !b.Gateway.Status().ColdStart
	})
	infoBefore, ok := a.Registry.Get(tpID)
	if !ok || !infoBefore.Connected || infoBefore.ConnectionID == "" {
		t.Fatalf("shared registry entry missing before failover: ok=%v info=%+v", ok, infoBefore)
	}
	if b.Gateway.TouchpointActive(tpID) {
		t.Fatalf("instance B should not own the touchpoint connection before failover")
	}
	sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
	summary, serr := b.Gateway.DescribeSkill(sctx, tpID, "alert-triage", "", "trace-ms10-relay")
	scancel()
	if serr != nil || !summary.GetFound() {
		t.Fatalf("cross-instance DescribeSkill through relay failed: summary=%+v err=%v", summary, serr)
	}
	alert, ticket := demoSys.CreateAlert("ms10 multi instance", 1, "svc")
	waitUntil(t, 25*time.Second, "event processed once into waiting_approval task", func() bool {
		tasks, err := b.State.ListTasks()
		if err != nil || len(tasks) != 1 {
			return false
		}
		return tasks[0].Status == orchestration.TaskWaitingApproval && len(tasks[0].ApprovalIDs) > 0
	})
	time.Sleep(700 * time.Millisecond)
	tasks, err := b.State.ListTasks()
	if err != nil || len(tasks) != 1 || tasks[0].TriggerID != "trg-alert" {
		t.Fatalf("event must create exactly one task across two consumers: len=%d err=%v", len(tasks), err)
	}
	taskID := tasks[0].TaskID
	proxy.setTarget(b.GRPCAddr())
	a.Stop()
	waitUntil(t, 15*time.Second, "touchpoint reconnects to instance B", func() bool {
		return b.Gateway.TouchpointActive(tpID)
	})
	waitUntil(t, 10*time.Second, "shared registry connection switches to instance B", func() bool {
		info, ok := b.Registry.Get(tpID)
		return ok && info.Connected && info.ConnectionID != infoBefore.ConnectionID
	})
	if err := ms10ApproveAndSignal(t, b, b.Orchestrator, taskID); err != nil {
		t.Fatalf("approve after failover via instance B: %v", err)
	}
	ms10WaitTaskStatus(t, b, taskID, 25*time.Second, orchestration.TaskSucceeded, orchestration.TaskFailed)
	final, ok, err := b.State.GetTask(taskID)
	if err != nil || !ok || final.Status != orchestration.TaskSucceeded {
		t.Fatalf("task after failover status=%v reason=%s err=%v", final, err, err)
	}
	tk, ok := demoSys.GetTicket(ticket.ID)
	if !ok || tk.Status != "acknowledged" {
		t.Fatalf("ticket should be acknowledged after failover: ok=%v status=%s", ok, tk.Status)
	}
	ackActions := 0
	for _, act := range tk.Actions {
		if act.Type == "ack" {
			ackActions++
		}
	}
	if ackActions != 1 {
		t.Fatalf("side effect must execute exactly once after failover: ack_actions=%d", ackActions)
	}
	allTasks, err := b.State.ListTasks()
	if err != nil || len(allTasks) != 1 {
		t.Fatalf("no duplicate tasks after failover: count=%d err=%v", len(allTasks), err)
	}
	eventCount := pgxCount(t, b, `SELECT count(*) FROM events_log WHERE source='alerting' AND event_type='alert.raised' AND payload->>'alert_id' = $1`, alert.ID)
	taskCount := pgxCount(t, b, `SELECT count(*) FROM tasks WHERE task_id = $1`, taskID)
	if eventCount != 1 || taskCount != 1 {
		t.Fatalf("shared PostgreSQL should hold one event and one task: events=%d tasks=%d", eventCount, taskCount)
	}
}

func pgxCount(t *testing.T, a *app.App, query string, args ...any) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool := ms10BackendPool(a)
	var n int
	if err := pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("pg count query failed: %v", err)
	}
	return n
}

func ms10BackendPool(a *app.App) *pgxpool.Pool {
	type pooler interface{ Pool() *pgxpool.Pool }
	if p, ok := a.Store.Backend().(pooler); ok {
		return p.Pool()
	}
	return nil
}
