package tests

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/memory"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/situation"
	"agentos/core/store"
	"agentos/shared/sign"
)

func TestMS08ReworkListTakeoversConcurrentWriter(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "takeover-rework.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	au := audit.New(st)
	cfg := &config.Config{}
	reg := registry.New()
	state := orchestration.NewStateStore(st)
	sit := situation.New(cfg, st, au)
	mem := memory.New(cfg, st, au)
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	gov := governance.New(cfg, kp, st, au, reg)
	svc := hub.NewService(hub.Deps{
		Cfg: cfg, Store: st, Audit: au, State: state, Reg: reg, Gov: gov, Situation: sit, Memory: mem,
	})
	rec := hub.TakeoverRecord{Scope: "task", Target: "task-rw-1", Actor: "owner", Reason: "probe", AtMs: time.Now().UnixMilli()}
	raw, _ := json.Marshal(rec)
	if err := st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).Put([]byte("takeover:task:task-rw-1"), raw)
	}); err != nil {
		t.Fatal(err)
	}
	ident := hub.Identity{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, Scope: []string{"*"}, MaxSensitivity: "S3"}
	stop := make(chan struct{})
	readerErr := make(chan error, 1)
	readerDone := make(chan struct{})
	var iterations int64
	go func() {
		defer close(readerDone)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, herr := svc.ListTakeovers(context.Background(), ident); herr != nil {
				select {
				case readerErr <- errors.New(herr.Message):
				default:
				}
				return
			}
			atomic.AddInt64(&iterations, 1)
		}
	}()
	writerDone := make(chan error, 1)
	go func() {
		blob := make([]byte, 64*1024)
		for i := 0; i < 150; i++ {
			if err := st.Update(func(tx *store.Tx) error {
				return tx.Bucket([]byte(store.BKv)).Put([]byte("grow:rework:"+string(rune('a'+i%26))+string(rune('0'+i%10))+string(rune('0'+i/10))), blob)
			}); err != nil {
				writerDone <- err
				return
			}
		}
		writerDone <- nil
	}()
	select {
	case err := <-writerDone:
		if err != nil {
			t.Fatalf("writer failed: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("ListTakeovers stalled while concurrent writer grew bbolt mmap")
	}
	close(stop)
	select {
	case err := <-readerErr:
		t.Fatalf("reader failed: %v", err)
	case <-readerDone:
	case <-time.After(5 * time.Second):
		t.Fatalf("ListTakeovers reader did not stop after writer completed")
	}
	if atomic.LoadInt64(&iterations) == 0 {
		t.Fatalf("ListTakeovers reader did not complete any iteration")
	}
}
