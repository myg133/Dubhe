package tests

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/contextasm"
	"agentos/core/control"
	"agentos/core/funnel"
	"agentos/core/governance"
	"agentos/core/hub"
	"agentos/core/memory"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/situation"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func asSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func mustStatus(t *testing.T, want, got int, body map[string]any, what string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: status=%d want=%d body=%v", what, got, want, body)
	}
}

func findMapBy(list []any, key, val string) map[string]any {
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if asStr(m[key]) == val {
			return m
		}
	}
	return nil
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func asNum(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case int:
		return float64(t)
	case int64:
		return float64(t)
	}
	return 0
}

func ms08NowMs() int64 { return time.Now().UnixMilli() }

type reworkEnv struct {
	st  *store.Store
	au  *audit.Logger
	sit *situation.Service
	mem *memory.Service
	asm *contextasm.Assembler
	now *int64
}

func newReworkEnv(t *testing.T) *reworkEnv {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "rework.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	au := audit.New(st)
	cfg := &config.Config{}
	sit := situation.New(cfg, st, au)
	mem := memory.New(cfg, st, au)
	now := time.Now().UnixMilli()
	clock := func() time.Time { return time.UnixMilli(now) }
	sit.SetClock(clock)
	mem.SetClock(clock)
	asm := contextasm.New(sit, mem)
	asm.SetClock(clock)
	return &reworkEnv{st: st, au: au, sit: sit, mem: mem, asm: asm, now: &now}
}

func reworkEventAt(id, eventType, entityID, sens string, occurred int64, payload map[string]any) *pb.Event {
	raw, _ := json.Marshal(payload)
	return &pb.Event{
		EventId: id, TouchpointId: "tp-rework", Source: "src", SchemaId: "svc.event", SchemaVersion: "1",
		Cursor: 1, DedupKey: "dk-" + id, Priority: pb.Event_NORMAL, Sensitivity: sens,
		OccurredAtMs: occurred, Payload: raw, TraceId: "trace-" + id, EntityId: entityID, EventType: eventType,
	}
}

func applyReworkEvents(t *testing.T, sit *situation.Service, evs ...*pb.Event) {
	t.Helper()
	for i, ev := range evs {
		if err := sit.ApplyEvent(&store.EventRecord{Seq: uint64(i + 1)}, ev); err != nil {
			t.Fatalf("apply event %s: %v", ev.EventId, err)
		}
	}
}

func reworkHubService(e *reworkEnv) *hub.Service {
	return hub.NewService(hub.Deps{
		Cfg: &config.Config{}, Store: e.st, Audit: e.au,
		Situation: e.sit, Memory: e.mem,
		State: orchestration.NewStateStore(e.st), Reg: registry.New(),
	})
}

func scanBucketSecrets(t *testing.T, e *reworkEnv, buckets, secrets []string) []string {
	t.Helper()
	var hits []string
	err := e.st.View(func(tx *store.Tx) error {
		for _, name := range buckets {
			b := tx.Bucket([]byte(name))
			if b == nil {
				continue
			}
			_ = b.ForEach(func(k, v []byte) error {
				for _, sec := range secrets {
					if strings.Contains(string(k), sec) || strings.Contains(string(v), sec) {
						hits = append(hits, name+":"+sec)
					}
				}
				return nil
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

func bundleHasSummary(b contextasm.Bundle, want string) bool {
	for _, ref := range b.MemoryRefs {
		if strings.Contains(ref.Summary, want) {
			return true
		}
	}
	return false
}

func bundleEntityHealth(b contextasm.Bundle, entityID string) (string, any, bool) {
	for _, en := range b.Situation.Entities {
		if en.EntityID == entityID {
			return en.Health, en.State["status"], true
		}
	}
	return "", nil, false
}

type r5env struct {
	*reworkEnv
	cfg   *config.Config
	gov   *governance.Governance
	reg   *registry.Registry
	state *orchestration.StateStore
	ev    *funnel.Evaluator
	acts  *orchestration.Activities
}

func newR5Env(t *testing.T) *r5env {
	t.Helper()
	e := newReworkEnv(t)
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	kp, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	reg := registry.New()
	gov := governance.New(cfg, kp, e.st, e.au, reg)
	state := orchestration.NewStateStore(e.st)
	ev := funnel.New(cfg.Funnel)
	acts := &orchestration.Activities{Cfg: cfg, State: state, Reg: reg, Gov: gov, Audit: e.au, Situation: e.sit, Memory: e.mem}
	return &r5env{reworkEnv: e, cfg: cfg, gov: gov, reg: reg, state: state, ev: ev, acts: acts}
}

func (e *r5env) mkTask(t *testing.T, id, intent string) {
	t.Helper()
	err := e.state.CreateTask(&orchestration.TaskState{
		TaskID: id, RunID: "run-1", WorkflowID: "wf-" + id, Status: orchestration.TaskReceived,
		TriggerID: "northbound", PolicyVersion: "northbound-v1", DeptID: "it-ops", Requester: "alice",
		MaxSensitivity: "S1", IntentSummary: intent, CreatedAtMs: *e.now, UpdatedAtMs: *e.now,
		Steps: []*orchestration.StepState{}, ApprovalIDs: []string{}, ReceiptIDs: []string{},
	})
	if err != nil {
		t.Fatalf("create task %s: %v", id, err)
	}
}

func (e *r5env) controlServer(t *testing.T, cancel func(ctx context.Context, taskID, actor, reason string) (string, error), trig *funnel.TriggerEngine) *control.Server {
	t.Helper()
	srv, err := control.New(control.Deps{
		Cfg: e.cfg, Gov: e.gov, State: e.state, Audit: e.au, Store: e.st, Reg: e.reg,
		Funnel: e.ev, Triggers: trig, CancelTask: cancel,
	})
	if err != nil {
		t.Fatalf("control new: %v", err)
	}
	return srv
}

func (e *r5env) auditHas(decision, needle string) bool {
	recs, err := e.au.List(0)
	if err != nil {
		return false
	}
	for _, rec := range recs {
		if rec.Decision == decision && strings.Contains(rec.Detail, needle) {
			return true
		}
	}
	return false
}

func (e *r5env) count(bucket string) int {
	n := 0
	_ = e.st.View(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error { n++; return nil })
	})
	return n
}

func (e *r5env) mkTaskForR6(t *testing.T, id, intent string) {
	t.Helper()
	if err := e.state.CreateTask(&orchestration.TaskState{
		TaskID: id, RunID: "run-1", WorkflowID: "wf-" + id, Status: orchestration.TaskReceived,
		TriggerID: "northbound", PolicyVersion: "northbound-v1", DeptID: "it-ops", Requester: "alice",
		MaxSensitivity: "S1", IntentSummary: intent, CreatedAtMs: *e.now, UpdatedAtMs: *e.now,
		Steps: []*orchestration.StepState{}, ApprovalIDs: []string{}, ReceiptIDs: []string{},
	}); err != nil {
		t.Fatalf("create task %s: %v", id, err)
	}
}
