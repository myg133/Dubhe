package tests

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/situation"
	"agentos/core/store"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestMS08SituationQueryPerformance(t *testing.T) {
	cfg := &config.Config{}
	cfg.ApplyDefaults()
	st, err := store.Open(filepath.Join(t.TempDir(), "ms08perf.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	au := audit.New(st)
	svc := situation.New(cfg, st, au)
	now := time.Now().UnixMilli()

	const systems = 100
	const perSystem = 1000
	events := make([]*pb.Event, 0, systems*perSystem)
	seq := int64(0)
	for s := 0; s < systems; s++ {
		sysID := fmt.Sprintf("sys-%03d", s)
		for i := 0; i < perSystem; i++ {
			seq++
			entityID := fmt.Sprintf("ent-%03d-%04d", s, i)
			raw, _ := json.Marshal(map[string]any{
				"entity_type": "service", "system_id": sysID, "label": "svc-" + entityID,
				"status": "running", "health": "healthy",
			})
			events = append(events, &pb.Event{
				EventId: fmt.Sprintf("seed-%d", seq), TouchpointId: "tp-perf", Source: "src",
				SchemaId: "svc.event", SchemaVersion: "1", Cursor: seq, DedupKey: fmt.Sprintf("dk-seed-%d", seq),
				Priority: pb.Event_NORMAL, Sensitivity: "S1", OccurredAtMs: now, Payload: raw,
				TraceId: fmt.Sprintf("trace-seed-%d", seq), EntityId: entityID, EventType: "entity.updated",
			})
		}
	}
	start := time.Now()
	if err := svc.ApplyBatch(events, now); err != nil {
		t.Fatal(err)
	}
	seedDur := time.Since(start)

	caller := situation.Caller{Subject: "perf", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	start = time.Now()
	snapSys, err := svc.Query(caller, situation.QueryFilter{SystemID: "sys-050"})
	if err != nil {
		t.Fatal(err)
	}
	sysQueryDur := time.Since(start)
	if len(snapSys.Entities) != perSystem {
		t.Fatalf("system query expected %d entities, got %d", perSystem, len(snapSys.Entities))
	}

	start = time.Now()
	snapEnt, err := svc.Query(caller, situation.QueryFilter{EntityID: "ent-050-0500"})
	if err != nil {
		t.Fatal(err)
	}
	entQueryDur := time.Since(start)
	if len(snapEnt.Entities) != 1 {
		t.Fatalf("entity query expected 1 entity, got %d", len(snapEnt.Entities))
	}

	start = time.Now()
	snapAll, err := svc.Query(caller, situation.QueryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	fullQueryDur := time.Since(start)
	if len(snapAll.Entities) != systems*perSystem {
		t.Fatalf("full query expected %d entities, got %d", systems*perSystem, len(snapAll.Entities))
	}

	const updateCount = 10_000
	updates := make([]*pb.Event, 0, updateCount)
	for i := 0; i < updateCount; i++ {
		s := i % systems
		idx := i % perSystem
		raw, _ := json.Marshal(map[string]any{
			"entity_type": "service", "system_id": fmt.Sprintf("sys-%03d", s),
			"label": fmt.Sprintf("svc-upd-%d", i), "status": "healthy", "health": "healthy",
		})
		updates = append(updates, &pb.Event{
			EventId: fmt.Sprintf("upd-%d", i+1), TouchpointId: "tp-perf", Source: "src",
			SchemaId: "svc.event", SchemaVersion: "1", Cursor: seq + int64(i+1),
			DedupKey: fmt.Sprintf("dk-upd-%d", i+1), Priority: pb.Event_NORMAL, Sensitivity: "S1",
			OccurredAtMs: now + 1, Payload: raw, TraceId: fmt.Sprintf("trace-upd-%d", i+1),
			EntityId: fmt.Sprintf("ent-%03d-%04d", s, idx), EventType: "entity.updated",
		})
	}
	start = time.Now()
	if err := svc.ApplyBatch(updates, now+1); err != nil {
		t.Fatal(err)
	}
	updateDur := time.Since(start)

	t.Logf("MS08_PERF entities=100000 seed_ms=%d system_query_1000_ms=%d entity_lookup_ms=%d full_snapshot_100000_ms=%d updates=10000 update_batch_ms=%d",
		seedDur.Milliseconds(), sysQueryDur.Milliseconds(), entQueryDur.Milliseconds(), fullQueryDur.Milliseconds(), updateDur.Milliseconds())
	if sysQueryDur > 3*time.Second || entQueryDur > 1*time.Second || fullQueryDur > 15*time.Second || updateDur > 30*time.Second {
		t.Fatalf("situation query performance regression: system=%v entity=%v full=%v updates=%v", sysQueryDur, entQueryDur, fullQueryDur, updateDur)
	}
}
