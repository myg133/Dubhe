package tests

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"agentos/core/registry"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestMS10ReworkRegistryLeaseRebuildAndConnGuard(t *testing.T) {
	redisAddr := "127.0.0.1:6379"
	ms10CheckRedis(t, redisAddr)
	prefix := "ms10-registry-rework-" + time.Now().Format("150405.000000") + ":"
	reg, err := registry.NewRedis(redisAddr, "", 0, prefix, 400*time.Millisecond)
	if err != nil {
		t.Fatalf("create redis registry: %v", err)
	}
	info := &registry.TouchpointInfo{
		TouchpointID: "tp-reg-rework", OwnerDept: "it-ops", Scope: "dept-private",
		Connected: true, ConnectionID: "conn-1", RegisteredAtMs: time.Now().UnixMilli(),
		Tools: map[string]*pb.ToolContract{},
	}
	if err := reg.Register(info); err != nil {
		t.Fatalf("register touchpoint: %v", err)
	}
	client := redis.NewClient(&redis.Options{Addr: redisAddr})
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Del(context.Background(), prefix+"tp:"+info.TouchpointID).Err(); err != nil {
		t.Fatalf("delete registry key: %v", err)
	}
	if err := reg.RefreshLease(info.TouchpointID, 300*time.Millisecond); err != nil {
		t.Fatalf("refresh lease: %v", err)
	}
	got, ok := reg.Get(info.TouchpointID)
	if !ok || got == nil {
		t.Fatalf("refreshLease did not rebuild missing registry key")
	}
	if !got.Connected || got.ConnectionID != "conn-1" {
		t.Fatalf("rebuilt registry entry wrong: connected=%v conn=%s", got.Connected, got.ConnectionID)
	}
	reg2, err := registry.NewRedis(redisAddr, "", 0, prefix, 400*time.Millisecond)
	if err != nil {
		t.Fatalf("create second redis registry: %v", err)
	}
	info2 := *info
	info2.ConnectionID = "conn-2"
	info2.RegisteredAtMs = info.RegisteredAtMs + 1000
	if err := reg2.Register(&info2); err != nil {
		t.Fatalf("register second connection: %v", err)
	}
	if err := reg.SetConnected(info.TouchpointID, false, "conn-1"); err != nil {
		t.Fatalf("stale disconnect: %v", err)
	}
	got2, ok := reg.Get(info.TouchpointID)
	if !ok || !got2.Connected || got2.ConnectionID != "conn-2" {
		t.Fatalf("stale conn-1 disconnect overwrote conn-2: ok=%v info=%+v", ok, got2)
	}
	if err := reg2.SetConnected(info.TouchpointID, false, "conn-2"); err != nil {
		t.Fatalf("owner disconnect: %v", err)
	}
	got3, ok := reg.Get(info.TouchpointID)
	if !ok || got3.Connected || got3.ConnectionID != "" {
		t.Fatalf("owner disconnect did not clear connection: ok=%v info=%+v", ok, got3)
	}
}

func TestMS10ReworkRegistryRegisterGuard(t *testing.T) {
	redisAddr := "127.0.0.1:6379"
	ms10CheckRedis(t, redisAddr)
	prefix := "ms10-register-guard-" + time.Now().Format("150405.000000") + ":"
	regA, err := registry.NewRedis(redisAddr, "", 0, prefix, 2*time.Second)
	if err != nil {
		t.Fatalf("create registry A: %v", err)
	}
	regB, err := registry.NewRedis(redisAddr, "", 0, prefix, 2*time.Second)
	if err != nil {
		t.Fatalf("create registry B: %v", err)
	}
	base := time.Now().UnixMilli()
	infoA := &registry.TouchpointInfo{
		TouchpointID: "tp-register-guard", OwnerDept: "it-ops", Scope: "dept-private",
		Connected: true, ConnectionID: "conn-1", RegisteredAtMs: base,
		Tools: map[string]*pb.ToolContract{},
	}
	if err := regA.Register(infoA); err != nil {
		t.Fatalf("register conn-1: %v", err)
	}
	infoB := *infoA
	infoB.ConnectionID = "conn-2"
	infoB.RegisteredAtMs = base + 1000
	if err := regB.Register(&infoB); err != nil {
		t.Fatalf("register conn-2: %v", err)
	}
	got, ok := regB.Get(infoA.TouchpointID)
	if !ok || !got.Connected || got.ConnectionID != "conn-2" {
		t.Fatalf("conn-2 register not visible: ok=%v info=%+v", ok, got)
	}
	stale := *infoA
	staleErr := regA.Register(&stale)
	got2, ok := regA.Get(infoA.TouchpointID)
	if !ok || !got2.Connected || got2.ConnectionID != "conn-2" {
		t.Fatalf("stale conn-1 register overwrote conn-2: staleErr=%v info=%+v", staleErr, got2)
	}
	if staleErr == nil {
		t.Fatalf("stale conn-1 register was not rejected")
	}
	if !errors.Is(staleErr, registry.ErrStaleConnection) {
		t.Fatalf("stale conn-1 register error does not wrap ErrStaleConnection: %v", staleErr)
	}
	if err := regB.SetConnected(infoA.TouchpointID, false, "conn-2"); err != nil {
		t.Fatalf("disconnect conn-2: %v", err)
	}
	got3, ok := regA.Get(infoA.TouchpointID)
	if !ok || got3.Connected || got3.ConnectionID != "" {
		t.Fatalf("conn-2 disconnect did not clear entry: ok=%v info=%+v", ok, got3)
	}
}

func TestMS10ReworkRegistryRefreshLeaseMissing(t *testing.T) {
	redisAddr := "127.0.0.1:6379"
	ms10CheckRedis(t, redisAddr)
	prefix := "ms10-refresh-missing-" + time.Now().Format("150405.000000") + ":"
	reg, err := registry.NewRedis(redisAddr, "", 0, prefix, time.Second)
	if err != nil {
		t.Fatalf("create registry: %v", err)
	}
	if err := reg.RefreshLease("tp-never-registered", 500*time.Millisecond); err == nil {
		t.Fatalf("refreshLease with missing key and no local record returned nil error")
	}
}

func TestMS10ReworkMemoryRegistryRegisterGuard(t *testing.T) {
	reg := registry.New()
	base := time.Now().UnixMilli()
	info := &registry.TouchpointInfo{
		TouchpointID: "tp-memory-guard", OwnerDept: "it-ops", Scope: "dept-private",
		Connected: true, ConnectionID: "conn-1", RegisteredAtMs: base,
		Tools: map[string]*pb.ToolContract{},
	}
	if err := reg.Register(info); err != nil {
		t.Fatalf("register conn-1: %v", err)
	}
	newer := *info
	newer.ConnectionID = "conn-2"
	newer.RegisteredAtMs = base + 1000
	if err := reg.Register(&newer); err != nil {
		t.Fatalf("register conn-2: %v", err)
	}
	stale := *info
	staleErr := reg.Register(&stale)
	got, ok := reg.Get(info.TouchpointID)
	if !ok || got == nil || !got.Connected || got.ConnectionID != "conn-2" {
		t.Fatalf("stale conn-1 register overwrote conn-2: staleErr=%v info=%+v", staleErr, got)
	}
	if staleErr == nil {
		t.Fatal("stale conn-1 register was not rejected")
	}
	if !errors.Is(staleErr, registry.ErrStaleConnection) {
		t.Fatalf("stale register error does not wrap ErrStaleConnection: %v", staleErr)
	}
	if !strings.Contains(staleErr.Error(), "stale connection") {
		t.Fatalf("stale register error missing stale connection marker: %v", staleErr)
	}
	same := newer
	same.RegisteredAtMs = base - 500
	if err := reg.Register(&same); err != nil {
		t.Fatalf("same connection refresh rejected: %v", err)
	}
	if err := reg.SetConnected(info.TouchpointID, false, "conn-2"); err != nil {
		t.Fatalf("disconnect conn-2: %v", err)
	}
	if err := reg.Register(&stale); err != nil {
		t.Fatalf("register conn-1 after conn-2 disconnected: %v", err)
	}
	got2, ok := reg.Get(info.TouchpointID)
	if !ok || got2 == nil || !got2.Connected || got2.ConnectionID != "conn-1" {
		t.Fatalf("register after disconnect not applied: info=%+v", got2)
	}
}
