package tests

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/gateway"
	"agentos/core/governance"
	"agentos/core/pipeline"
	"agentos/core/registry"
	"agentos/core/store"
	pgstore "agentos/core/store/postgres"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
	"github.com/jackc/pgx/v5/pgxpool"
)

func ms10BasePGDSN() string {
	if dsn := os.Getenv("AGENTOS_TEST_POSTGRES_DSN"); dsn != "" {
		return dsn
	}
	return "postgres://postgres@127.0.0.1:5432/agentos_test?sslmode=disable"
}

func ms10DSNWithDBName(base, dbName string) (string, error) {
	trimmed := strings.TrimSpace(base)
	if strings.HasPrefix(trimmed, "postgres://") || strings.HasPrefix(trimmed, "postgresql://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return "", err
		}
		u.Path = "/" + dbName
		return u.String(), nil
	}
	fields := strings.Fields(trimmed)
	out := make([]string, 0, len(fields)+1)
	replaced := false
	for _, field := range fields {
		if strings.HasPrefix(field, "dbname=") {
			out = append(out, "dbname="+dbName)
			replaced = true
		} else {
			out = append(out, field)
		}
	}
	if !replaced {
		out = append(out, "dbname="+dbName)
	}
	return strings.Join(out, " "), nil
}

func ms10RandHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func TestMain(m *testing.M) {
	base := ms10BasePGDSN()
	adminDSN, dsnErr := ms10DSNWithDBName(base, "postgres")
	var createdDB string
	if dsnErr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		admin, err := pgxpool.New(ctx, adminDSN)
		if err == nil {
			err = admin.Ping(ctx)
		}
		if err == nil {
			name := fmt.Sprintf("agentos_test_%d_%s", os.Getpid(), ms10RandHex(4))
			if _, execErr := admin.Exec(ctx, `CREATE DATABASE `+name); execErr == nil {
				if testDSN, derr := ms10DSNWithDBName(base, name); derr == nil {
					_ = os.Setenv("AGENTOS_TEST_POSTGRES_DSN", testDSN)
					createdDB = name
				}
			}
		}
		if admin != nil {
			admin.Close()
		}
		cancel()
	}
	code := m.Run()
	if createdDB != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		admin, err := pgxpool.New(ctx, adminDSN)
		if err == nil {
			_, _ = admin.Exec(ctx, `DROP DATABASE IF EXISTS `+createdDB+` WITH (FORCE)`)
			admin.Close()
		}
		cancel()
	}
	os.Exit(code)
}

type ms10GovPair struct {
	a   *governance.Governance
	b   *governance.Governance
	auA *audit.Logger
	auB *audit.Logger
	kp  *sign.KeyPair
}

func ms10OpenGovPair(t *testing.T, mutate func(*config.Config)) ms10GovPair {
	t.Helper()
	dsn := resetMS10Postgres(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stA, err := pgstore.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres store A: %v", err)
	}
	t.Cleanup(func() { _ = stA.Close() })
	stB, err := pgstore.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres store B: %v", err)
	}
	t.Cleanup(func() { _ = stB.Close() })
	cfg := baseCoreConfig(t)
	cfg.Approvers.Allowed = []string{"approver-a", "approver-b", "approver-c"}
	if mutate != nil {
		mutate(cfg)
	}
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	reg := registry.New()
	auA := audit.New(stA)
	auB := audit.New(stB)
	return ms10GovPair{
		a:   governance.New(cfg, kp, stA, auA, reg),
		b:   governance.New(cfg, kp, stB, auB, reg),
		auA: auA,
		auB: auB,
		kp:  kp,
	}
}

func ms10ApprovalReq(tool string, required int) *governance.ApprovalRequirement {
	return &governance.ApprovalRequirement{
		ToolName: tool, ArgsDigest: "sha256:" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		IdempotencyKey: "idem-" + tool, SideEffect: "IRREVERSIBLE_WRITE", RequiredApprovals: required,
		Risk: "high", Summary: "rework approval test", Rollback: "none",
	}
}

func ms10AuditDecisionCount(t *testing.T, au *audit.Logger, ticketID, decision string) int {
	t.Helper()
	recs, err := au.List(0)
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	n := 0
	for _, r := range recs {
		if r.ApprovalTicketID == ticketID && r.Decision == decision {
			n++
		}
	}
	return n
}

type ms10TestConsumer struct {
	name      string
	mu        sync.Mutex
	calls     int
	firstSeq  chan uint64
	release   chan struct{}
	failAfter bool
}

func (c *ms10TestConsumer) Name() string { return c.name }

func (c *ms10TestConsumer) Handle(ctx context.Context, rec *store.EventRecord, ev *pb.Event) error {
	c.mu.Lock()
	c.calls++
	n := c.calls
	c.mu.Unlock()
	if n == 1 && c.firstSeq != nil {
		select {
		case c.firstSeq <- rec.Seq:
		default:
		}
	}
	if n == 1 && c.release != nil {
		<-c.release
	}
	if c.failAfter && n > 1 {
		return errors.New("stale batch continuation")
	}
	return nil
}

func (c *ms10TestConsumer) Calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func ms10OpenTwoPGStores(t *testing.T) (*store.Store, *store.Store) {
	t.Helper()
	dsn := resetMS10Postgres(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stA, err := pgstore.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres store A: %v", err)
	}
	t.Cleanup(func() { _ = stA.Close() })
	stB, err := pgstore.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open postgres store B: %v", err)
	}
	t.Cleanup(func() { _ = stB.Close() })
	return stA, stB
}

type ms10BlockingStarter struct {
	count    atomic.Int64
	startSeq atomic.Int64
	release  chan struct{}
	failOnce atomic.Bool
}

func (s *ms10BlockingStarter) StartTask(ctx context.Context, req funnel.TaskStartRequest) (string, error) {
	n := s.count.Add(1)
	if s.failOnce.CompareAndSwap(true, false) {
		return "", errors.New("transient starter failure")
	}
	if s.release != nil {
		s.startSeq.CompareAndSwap(0, n)
		<-s.release
	}
	return "task-starter-" + time.Now().Format("150405.000000"), nil
}

func ms10FunnelFixture(t *testing.T, st *store.Store, starter funnel.TaskStarter, cfg *config.Config) *app.FunnelConsumer {
	t.Helper()
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	au := audit.New(st)
	reg := registry.New()
	gov := governance.New(cfg, kp, st, au, reg)
	ev := funnel.New(cfg.Funnel)
	trig := funnel.NewTriggerEngine(cfg.Triggers, gov, au, ev, starter)
	return app.NewFunnelConsumer(st, ev, trig)
}

func ms10RelayGateway(t *testing.T, instanceID, prefix string) *gateway.Gateway {
	t.Helper()
	cfg := baseCoreConfig(t)
	cfg.GRPCListen = freeAddr(t)
	cfg.Security.Transport.Mode = "dev_plaintext"
	st := openMS10BoltStore(t)
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	au := audit.New(st)
	reg := registry.New()
	gov := governance.New(cfg, kp, st, au, reg)
	disp := pipeline.NewDispatcher(st, nil)
	gw := gateway.New(cfg, kp, st, reg, au, disp, gov)
	gw.SetRelay(gateway.RelayConfig{
		Addr: "127.0.0.1:6379", Prefix: prefix, InstanceID: instanceID,
		LeaseTTL: time.Second,
	})
	if err := gw.Start(context.Background()); err != nil {
		t.Fatalf("start relay gateway: %v", err)
	}
	t.Cleanup(gw.Stop)
	return gw
}

type ms10EffectTracker struct {
	mu      sync.Mutex
	effects map[uint64]int
	calls   map[string]int
}

func newMS10EffectTracker() *ms10EffectTracker {
	return &ms10EffectTracker{effects: map[uint64]int{}, calls: map[string]int{}}
}

func (t *ms10EffectTracker) addEffect(seq uint64) {
	t.mu.Lock()
	t.effects[seq]++
	t.mu.Unlock()
}

func (t *ms10EffectTracker) recordCall(name string) {
	t.mu.Lock()
	t.calls[name]++
	t.mu.Unlock()
}

func (t *ms10EffectTracker) effectCount(seq uint64) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.effects[seq]
}

func (t *ms10EffectTracker) callCount(name string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls[name]
}

type ms10LeaseCancelConsumer struct {
	name     string
	tracker  *ms10EffectTracker
	started  chan uint64
	canceled chan error
	block    chan struct{}
	mu       sync.Mutex
	calls    int
}

func (c *ms10LeaseCancelConsumer) Name() string { return c.name }

func (c *ms10LeaseCancelConsumer) Handle(ctx context.Context, rec *store.EventRecord, ev *pb.Event) error {
	c.mu.Lock()
	c.calls++
	call := c.calls
	c.mu.Unlock()
	c.tracker.recordCall(c.name)
	if call == 1 && c.started != nil {
		select {
		case c.started <- rec.Seq:
		default:
		}
	}
	if call == 1 && c.block != nil {
		select {
		case <-ctx.Done():
			if c.canceled != nil {
				select {
				case c.canceled <- ctx.Err():
				default:
				}
			}
			return ctx.Err()
		case <-c.block:
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.tracker.addEffect(rec.Seq)
	return nil
}
