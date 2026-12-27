package tests

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/contextasm"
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

func TestMS08ReworkMemoryAuthorizationAndScope(t *testing.T) {
	e := newReworkEnv(t)
	owner := memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	alice := memory.Caller{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"}
	carol := memory.Caller{Subject: "carol", DeptID: "finance", Roles: []string{"requester"}, MaxSensitivity: "S1"}

	s3, err := e.mem.AddSemantic(owner, memory.SemanticInput{
		Category: memory.CategorySystemCatalog, Summary: "TOP_CATALOG_S3_ENTRY", ContentRef: "system:top-sys",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S3", Admission: "rule", RuleID: "rule-s3-auth",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.Review(alice, memory.ReviewInput{MemoryID: s3.MemoryID, Decision: "refresh"}); !errors.Is(err, memory.ErrForbidden) {
		t.Fatalf("S1 same-dept refresh of S3 must be forbidden, got %v", err)
	}
	if _, err := e.mem.Review(alice, memory.ReviewInput{MemoryID: s3.MemoryID, Decision: "reject"}); !errors.Is(err, memory.ErrForbidden) {
		t.Fatalf("S1 same-dept reject of S3 must be forbidden, got %v", err)
	}
	if _, err := e.mem.Review(carol, memory.ReviewInput{MemoryID: s3.MemoryID, Decision: "reject"}); !errors.Is(err, memory.ErrForbidden) {
		t.Fatalf("cross-dept reject must be forbidden, got %v", err)
	}
	if _, err := e.mem.Correct(alice, memory.CorrectInput{MemoryID: s3.MemoryID, Summary: "TOP_CATALOG_S3_HIJACK"}); !errors.Is(err, memory.ErrForbidden) {
		t.Fatalf("S1 correct of S3 must be forbidden, got %v", err)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: s3.MemoryID, Sensitivity: "S3"}); !errors.Is(err, memory.ErrForbidden) {
		t.Fatalf("correct must reject sensitivity changes, got %v", err)
	}
	corrected, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: s3.MemoryID, Summary: "TOP_CATALOG_S3_ENTRY_UPDATED", Reason: "owner update"})
	if err != nil {
		t.Fatalf("owner S3 correction failed: %v", err)
	}
	if corrected.Sensitivity != "S3" {
		t.Fatalf("correction must preserve sensitivity, got %q", corrected.Sensitivity)
	}
	ownerVisible, err := e.mem.Retrieve(owner, memory.Query{Keyword: "TOP_CATALOG_S3"})
	if err != nil || len(ownerVisible) == 0 {
		t.Fatalf("owner should still retrieve S3 memory after rejected reviews: err=%v len=%d", err, len(ownerVisible))
	}

	proc, err := e.mem.AddProcedural(alice, memory.ProceduralInput{
		Ref: "flow-rework@1.0.0#sha256:" + strings.Repeat("ab", 32), Summary: "alert flow reference",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1",
	})
	if err != nil {
		t.Fatalf("valid procedural add: %v", err)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: proc.MemoryID, Summary: "Step 1: docker stop alerting; Step 2: docker start alerting"}); !errors.Is(err, memory.ErrOutOfScope) {
		t.Fatalf("procedural summary step sequence must be rejected, got %v", err)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: proc.MemoryID, Tags: []string{"操作步骤: stop then start"}}); !errors.Is(err, memory.ErrOutOfScope) {
		t.Fatalf("procedural tags step sequence must be rejected, got %v", err)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: proc.MemoryID, Summary: "alert flow reference updated"}); err != nil {
		t.Fatalf("valid procedural correction failed: %v", err)
	}

	epi, err := e.mem.RecordTaskTerminal(memory.EpisodicInput{
		TaskID: "task-rework-auth", DeptID: "it-ops", Status: "succeeded", IntentSummary: "normal work", Sensitivity: "S1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: epi.MemoryID, Summary: "调用 alerting.ack_ticket 然后关闭工单"}); !errors.Is(err, memory.ErrOutOfScope) {
		t.Fatalf("episodic correction operation flow must be rejected, got %v", err)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: epi.MemoryID, Summary: "normal work corrected"}); err != nil {
		t.Fatalf("valid episodic correction failed: %v", err)
	}

	sem, err := e.mem.AddSemantic(alice, memory.SemanticInput{
		Category: memory.CategoryTerminology, Summary: "P1 means priority one", ContentRef: "term:p1-rework",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: sem.MemoryID, Tags: []string{"operation flow: ack then close"}}); !errors.Is(err, memory.ErrOutOfScope) {
		t.Fatalf("semantic correction tags must be rejected, got %v", err)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: sem.MemoryID, SourceRef: "操作流程: 先 stop 再 start"}); !errors.Is(err, memory.ErrOutOfScope) {
		t.Fatalf("semantic correction source_ref must be rejected, got %v", err)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: sem.MemoryID, Summary: "P1 means priority one updated"}); err != nil {
		t.Fatalf("valid semantic correction failed: %v", err)
	}

	emptyCeiling, err := e.mem.Retrieve(memory.Caller{Subject: "alice", DeptID: "it-ops"}, memory.Query{Keyword: "alert flow reference updated"})
	if err != nil {
		t.Fatal(err)
	}
	if len(emptyCeiling) != 0 {
		t.Fatalf("empty caller ceiling must fail closed, got %d records", len(emptyCeiling))
	}
}

func TestMS08ReworkDEC01NormalizationAndFields(t *testing.T) {
	e := newReworkEnv(t)
	alice := memory.Caller{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"}
	owner := memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}

	baseline := memory.SemanticInput{
		Category: memory.CategoryTerminology, Summary: "procedure step by step", ContentRef: "term:x",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1",
	}
	if _, err := e.mem.AddSemantic(alice, baseline); !errors.Is(err, memory.ErrOutOfScope) {
		t.Fatalf("baseline procedure marker must be rejected, got %v", err)
	}
	cases := []struct {
		name string
		in   memory.SemanticInput
	}{
		{"english-run-sequence", memory.SemanticInput{Category: memory.CategoryTerminology, Summary: "To acknowledge a ticket run alerting.ack then close it", ContentRef: "term:ack", Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1"}},
		{"chinese-synonym-steps", memory.SemanticInput{Category: memory.CategoryTerminology, Summary: "告警处理办法：先确认工单，再重启服务，最后关闭工单", ContentRef: "term:handle", Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1"}},
		{"spaced-procedure", memory.SemanticInput{Category: memory.CategoryTerminology, Summary: "p r o c e d u r e: drain node then reboot", ContentRef: "term:sp", Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1"}},
		{"fullwidth-procedure", memory.SemanticInput{Category: memory.CategoryTerminology, Summary: "ｐｒｏｃｅｄｕｒｅ step", ContentRef: "term:fw", Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1"}},
		{"credential-synonym", memory.SemanticInput{Category: memory.CategoryOwnership, Summary: "ssh-key AAAAB3NzaTESTFIXTURE for alerting host", ContentRef: "cred:ssh", Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1"}},
		{"access-key-synonym", memory.SemanticInput{Category: memory.CategoryOwnership, Summary: "access_key=AKIAfixturefixture00 for alerting", ContentRef: "cred:ak", Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1"}},
		{"pem-private-key", memory.SemanticInput{Category: memory.CategoryOwnership, Summary: "-----BEGIN RSA TEST FIXTURE----- material", ContentRef: "cred:pem", Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1"}},
		{"url-embedded-credential", memory.SemanticInput{Category: memory.CategoryOwnership, Summary: "connect https://user:fixture@example.com for sync", ContentRef: "cred:url", Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1"}},
		{"tags-smuggle", memory.SemanticInput{Category: memory.CategoryTerminology, Summary: "P1 means priority one", ContentRef: "term:p1", Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1", Tags: []string{"tool_call alerting.ack_ticket", "操作流程: ack then close"}}},
		{"source-ref-smuggle", memory.SemanticInput{Category: memory.CategoryTerminology, Summary: "billing cycle is monthly", ContentRef: "term:billing", Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1", SourceRef: "操作流程: 先 stop 再 start"}},
	}
	for _, c := range cases {
		if _, err := e.mem.AddSemantic(alice, c.in); !errors.Is(err, memory.ErrOutOfScope) {
			t.Fatalf("semantic case %s must be rejected with ErrOutOfScope, got %v", c.name, err)
		}
	}

	proc, err := e.mem.AddProcedural(alice, memory.ProceduralInput{
		Ref: "flow-rework@1.0.0#sha256:" + strings.Repeat("ab", 32), Summary: "alert flow reference",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.AddProcedural(alice, memory.ProceduralInput{
		Ref: "flow-rework@1.0.0#sha256:" + strings.Repeat("ab", 32), Summary: "Step 1: docker stop alerting; Step 2: docker start alerting",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1",
	}); !errors.Is(err, memory.ErrOutOfScope) {
		t.Fatalf("procedural summary must be rejected, got %v", err)
	}
	if _, err := e.mem.AddProcedural(alice, memory.ProceduralInput{
		Ref: "flow-rework@1.0.0#sha256:" + strings.Repeat("ab", 32), Summary: "alert flow reference",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1", Tags: []string{"操作步骤: stop then start"},
	}); !errors.Is(err, memory.ErrOutOfScope) {
		t.Fatalf("procedural tags must be rejected, got %v", err)
	}

	epi, err := e.mem.RecordTaskTerminal(memory.EpisodicInput{
		TaskID: "task-dec01-rework", DeptID: "it-ops", Status: "succeeded", IntentSummary: "normal task", Sensitivity: "S1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: epi.MemoryID, Summary: "操作流程: 调用 alerting.ack_ticket 然后关闭工单"}); !errors.Is(err, memory.ErrOutOfScope) {
		t.Fatalf("episodic correction injection must be rejected, got %v", err)
	}
	sem, err := e.mem.AddSemantic(alice, memory.SemanticInput{
		Category: memory.CategoryTerminology, Summary: "P1 means priority one", ContentRef: "term:p1-ok",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: sem.MemoryID, Tags: []string{"operation flow: ack then close", "工具调用: alerting.ack_ticket"}}); !errors.Is(err, memory.ErrOutOfScope) {
		t.Fatalf("semantic correction tags injection must be rejected, got %v", err)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: proc.MemoryID, Summary: "工具调用序列: alerting.ack_ticket -> alerting.close_ticket"}); !errors.Is(err, memory.ErrOutOfScope) {
		t.Fatalf("procedural correction summary injection must be rejected, got %v", err)
	}

	now := *e.now
	bad := memory.Record{
		MemoryID: "mem-rework-bad-review", Kind: memory.KindSemantic, Scope: memory.ScopeDept, DeptID: "it-ops",
		Category: memory.CategoryTerminology, ContentRef: "term:bad-review", Summary: "Step 1: docker stop alerting",
		Sensitivity: "S1", Status: memory.StatusCandidate, CreatedBy: "alice",
		CreatedAt: now, UpdatedAt: now, ValidUntil: now + 86_400_000,
	}
	if err := e.st.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BMemories)), bad.MemoryID, &bad)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.Review(owner, memory.ReviewInput{MemoryID: bad.MemoryID, Decision: "approve"}); !errors.Is(err, memory.ErrOutOfScope) {
		t.Fatalf("review approve must revalidate stored content, got %v", err)
	}
	stored, err := e.mem.Get(owner, bad.MemoryID)
	if err != nil || stored.Status != memory.StatusCandidate {
		t.Fatalf("rejected review must not change record: err=%v status=%v", err, stored)
	}
}

func TestMS08ReworkSituationIsolationSanitizationAndCorrection(t *testing.T) {
	e := newReworkEnv(t)
	now := *e.now
	events := []*pb.Event{
		reworkEventAt("evt-rw-sys", "system.registered", "", "S1", now, map[string]any{
			"system_id": "sys-itops", "name": "Alerting", "dept_id": "it-ops", "owner": "sre-team", "health": "healthy",
		}),
		reworkEventAt("evt-rw-ent-it", "entity.updated", "ent-it", "S1", now, map[string]any{
			"system_id": "sys-itops", "entity_type": "service", "label": "checkout", "status": "running", "health": "healthy",
			"detail": "REWORK_S1_TOP_DETAIL", "state": map[string]any{"status": "running", "secret_note": "REWORK_S1_NESTED_SECRET", "detail": "REWORK_S1_NESTED_DETAIL", "custom_blob": "REWORK_S1_CUSTOM_BLOB"},
		}),
		reworkEventAt("evt-rw-sys-s2", "system.registered", "", "S2", now, map[string]any{
			"system_id": "sys-s2", "name": "REWORK_S2_SYS_NAME", "dept_id": "REWORK_S2_SYS_DEPT", "owner": "REWORK_S2_SYS_OWNER",
			"capability_summary": "REWORK_S2_CAP", "access_levels": []string{"REWORK_S2_ACL"}, "health": "healthy",
		}),
		reworkEventAt("evt-rw-ent-it-s2", "entity.updated", "ent-it-s2", "S2", now, map[string]any{
			"system_id": "sys-itops", "entity_type": "service", "label": "REWORK_S2IT_LABEL", "status": "REWORK_S2IT_STATUS",
			"health": "degraded", "state": map[string]any{"note": "REWORK_S2IT_NOTE"},
		}),
		reworkEventAt("evt-rw-ent-s2", "entity.updated", "ent-s2", "S2", now, map[string]any{
			"system_id": "sys-s2", "entity_type": "service", "label": "REWORK_S2_LABEL", "status": "REWORK_S2_STATUS",
			"health": "degraded", "state": map[string]any{"nested_note": "REWORK_S2_NESTED", "severity": "high"},
		}),
		reworkEventAt("evt-rw-ent-s3", "entity.updated", "ent-s3", "S3", now, map[string]any{
			"system_id": "sys-x", "entity_type": "S3_CUSTOMER_TYPE", "label": "REWORK_S3_LABEL", "health": "unknown",
		}),
		reworkEventAt("evt-rw-anom", "anomaly.raised", "", "S2", now, map[string]any{
			"anomaly_id": "anom-s2", "entity_ref": "REWORK_ANOM_REF", "severity": "high", "status": "open", "title": "REWORK_ANOM_TITLE",
		}),
		reworkEventAt("evt-rw-edge", "edge.dependency", "", "S2", now, map[string]any{
			"from_ref": "REWORK_EDGE_FROM", "to_ref": "REWORK_EDGE_TO", "type": "depends_on",
		}),
		reworkEventAt("evt-rw-cap", "system.capability", "", "S2", now, map[string]any{
			"system_id": "sys-s2", "dept_id": "REWORK_CAP_DEPT", "owner": "REWORK_CAP_OWNER",
			"read": []string{"REWORK_READ_TOOL"}, "write": []map[string]any{{"tool": "REWORK_WRITE_TOOL"}},
			"event_sources": []string{"REWORK_SRC"}, "sla": "REWORK_SLA", "limits": map[string]any{"k": "REWORK_LIMIT"},
		}),
	}
	applyReworkEvents(t, e.sit, events...)

	secrets := []string{
		"REWORK_S2_SYS_NAME", "REWORK_S2_SYS_DEPT", "REWORK_S2_SYS_OWNER", "REWORK_S2_CAP", "REWORK_S2_ACL",
		"REWORK_S1_TOP_DETAIL", "REWORK_S1_NESTED_SECRET", "REWORK_S1_NESTED_DETAIL", "REWORK_S1_CUSTOM_BLOB",
		"REWORK_S2_LABEL", "REWORK_S2_STATUS", "REWORK_S2_NESTED", "REWORK_S2IT_LABEL", "REWORK_S2IT_STATUS", "REWORK_S2IT_NOTE", "REWORK_S3_LABEL",
		"REWORK_ANOM_REF", "REWORK_ANOM_TITLE", "REWORK_EDGE_FROM", "REWORK_EDGE_TO",
		"REWORK_CAP_DEPT", "REWORK_CAP_OWNER", "REWORK_READ_TOOL", "REWORK_WRITE_TOOL", "REWORK_SRC", "REWORK_SLA", "REWORK_LIMIT",
	}
	buckets := []string{
		store.BSituation, store.BSystems, store.BSitEntities, store.BSitAnomalies, store.BSitEdges,
		store.BSitEdgeRev, store.BSitCaps, store.BSitCorrections, store.BSitMeta, store.BSitEntityIDX,
		store.BMemories, store.BMemoryMeta,
	}
	if hits := scanBucketSecrets(t, e, buckets, secrets); len(hits) > 0 {
		t.Fatalf("situation store leaked plaintext: %v", hits)
	}

	var entIt, entS2, entS3 situation.Entity
	var sysS2 situation.System
	var anomS2 situation.Anomaly
	var capS2 situation.CapabilityMatrix
	var edgeCount int
	var edgeRec situation.Edge
	_ = e.st.View(func(tx *store.Tx) error {
		_, _ = store.GetJSON(tx.Bucket([]byte(store.BSitEntities)), situation.EntityKey("sys-itops", "service", "ent-it"), &entIt)
		_, _ = store.GetJSON(tx.Bucket([]byte(store.BSitEntities)), situation.EntityKey("sys-s2", "service", "ent-s2"), &entS2)
		_, _ = store.GetJSON(tx.Bucket([]byte(store.BSitEntities)), situation.EntityKey("sys-x", "S3_CUSTOMER_TYPE", "ent-s3"), &entS3)
		_, _ = store.GetJSON(tx.Bucket([]byte(store.BSystems)), situation.SystemKey("sys-s2"), &sysS2)
		_, _ = store.GetJSON(tx.Bucket([]byte(store.BSitAnomalies)), "anom-s2", &anomS2)
		_, _ = store.GetJSON(tx.Bucket([]byte(store.BSitCaps)), "sys-s2", &capS2)
		_ = tx.Bucket([]byte(store.BSitEdges)).ForEach(func(k, v []byte) error {
			edgeCount++
			_ = json.Unmarshal(v, &edgeRec)
			return nil
		})
		return nil
	})
	if entIt.State["status"] != "running" {
		t.Fatalf("S1 entity state must keep whitelisted status: %v", entIt.State)
	}
	for _, k := range []string{"secret_note", "detail", "custom_blob"} {
		if _, ok := entIt.State[k]; ok {
			t.Fatalf("S1 nested state leaked key %q: %v", k, entIt.State)
		}
	}
	for k := range entS2.State {
		if k != "exists" && k != "health" && k != "anomaly_count" {
			t.Fatalf("S2 state must only keep summary keys, got %q", k)
		}
	}
	if entS2.Label != "" || entS3.Label != "" || sysS2.Name != "" || sysS2.DeptID != "" || sysS2.Owner != "" || sysS2.TouchpointID != "" {
		t.Fatalf("S2/S3 plaintext fields must be cleared: entS2=%+v entS3=%+v sysS2=%+v", entS2, entS3, sysS2)
	}
	if sysS2.DeptHash == "" || capS2.DeptHash == "" {
		t.Fatalf("S2 department marker hash must be retained: sys=%q cap=%q", sysS2.DeptHash, capS2.DeptHash)
	}
	if anomS2.EntityRef != "" || anomS2.Severity != "" || anomS2.Status != "" || anomS2.RefHash == "" || !anomS2.Active {
		t.Fatalf("S2 anomaly must use hash ref and active flag only: %+v", anomS2)
	}
	if edgeCount != 1 || edgeRec.FromRef != "" || edgeRec.ToRef != "" || edgeRec.Type != "" {
		t.Fatalf("S2 edge must be stored hashed without plaintext refs: count=%d rec=%+v", edgeCount, edgeRec)
	}
	if capS2.DeptID != "" || capS2.Owner != "" || len(capS2.Read) != 0 || len(capS2.Write) != 0 || len(capS2.EventSources) != 0 || capS2.SLA != "" || len(capS2.Limits) != 0 {
		t.Fatalf("S2 capability must be cleared: %+v", capS2)
	}

	ownerS3 := situation.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	corr, err := e.sit.Correct(ownerS3, situation.CorrectionInput{
		Kind: situation.KindEntity, SystemID: "sys-itops", EntityType: "service", EntityID: "ent-it-s2",
		Changes: map[string]any{"label": "REWORK_CORR_LABEL", "state": map[string]any{"note": "REWORK_CORR_NOTE", "description": "REWORK_CORR_DESC"}},
		Reason:  "confirm state",
	})
	if err != nil {
		t.Fatalf("S2 correction: %v", err)
	}
	corrSecrets := []string{"REWORK_CORR_LABEL", "REWORK_CORR_NOTE", "REWORK_CORR_DESC"}
	if hits := scanBucketSecrets(t, e, []string{store.BSitCorrections}, corrSecrets); len(hits) > 0 {
		t.Fatalf("correction store leaked raw sensitive fields: %v", hits)
	}
	var storedCorr situation.CorrectionRecord
	_ = e.st.View(func(tx *store.Tx) error {
		_, _ = store.GetJSON(tx.Bucket([]byte(store.BSitCorrections)), "entity|"+corr.Key+"|0000000001", &storedCorr)
		return nil
	})
	if _, ok := storedCorr.Changes["label"]; ok {
		t.Fatalf("S2 correction must drop label: %+v", storedCorr.Changes)
	}
	if _, ok := storedCorr.Changes["state"]; ok {
		t.Fatalf("S2 correction state must drop non-summary keys: %+v", storedCorr.Changes)
	}
	if _, err := e.sit.Correct(ownerS3, situation.CorrectionInput{
		Kind: situation.KindEntity, SystemID: "sys-itops", EntityType: "service", EntityID: "ent-it",
		Changes: map[string]any{"sensitivity": "S9"}, Reason: "bad sensitivity",
	}); !errors.Is(err, situation.ErrForbidden) {
		t.Fatalf("sensitivity correction must fail forbidden, got %v", err)
	}
	lowCaller := situation.Caller{Subject: "low", DeptID: "it-ops", MaxSensitivity: "S1"}
	if _, err := e.sit.Correct(lowCaller, situation.CorrectionInput{
		Kind: situation.KindEntity, SystemID: "sys-itops", EntityType: "service", EntityID: "ent-it",
		Changes: map[string]any{"sensitivity": "S2"}, Reason: "elevate",
	}); !errors.Is(err, situation.ErrForbidden) {
		t.Fatalf("sensitivity above caller ceiling must fail forbidden, got %v", err)
	}
	if _, err := e.sit.Correct(ownerS3, situation.CorrectionInput{
		Kind: situation.KindEntity, SystemID: "sys-itops", EntityType: "service", EntityID: "ent-it",
		Changes: map[string]any{"state": map[string]any{"note": "REWORK_CORR_S1_NOTE", "status": "healthy"}}, Reason: "s1 state whitelist",
	}); err != nil {
		t.Fatalf("S1 correction state: %v", err)
	}
	if hits := scanBucketSecrets(t, e, []string{store.BSitCorrections}, []string{"REWORK_CORR_S1_NOTE"}); len(hits) > 0 {
		t.Fatalf("S1 correction store leaked non-whitelisted state: %v", hits)
	}

	stamp := *e.now
	first, err := e.sit.Correct(ownerS3, situation.CorrectionInput{
		Kind: situation.KindEntity, SystemID: "sys-itops", EntityType: "service", EntityID: "ent-it",
		Changes: map[string]any{"health": "degraded", "state": map[string]any{"status": "firing"}}, Reason: "regression one",
	})
	if err != nil {
		t.Fatal(err)
	}
	*e.now = stamp
	second, err := e.sit.Correct(ownerS3, situation.CorrectionInput{
		Kind: situation.KindEntity, SystemID: "sys-itops", EntityType: "service", EntityID: "ent-it",
		Changes: map[string]any{"health": "healthy", "state": map[string]any{"status": "healthy"}}, Reason: "recovered same millisecond",
	})
	if err != nil {
		t.Fatal(err)
	}
	if second.CreatedAt <= first.CreatedAt {
		t.Fatalf("same-millisecond corrections must get strictly increasing time: first=%d second=%d", first.CreatedAt, second.CreatedAt)
	}
	eff, err := e.sit.Query(ownerS3, situation.QueryFilter{EntityID: "ent-it"})
	if err != nil || len(eff.Entities) != 1 || eff.Entities[0].Health != "healthy" || eff.Entities[0].State["status"] != "healthy" {
		t.Fatalf("second same-millisecond correction must be effective: err=%v entities=%+v", err, eff.Entities)
	}

	svc := reworkHubService(e)
	finance := hub.Identity{Subject: "fin", DeptID: "finance", Roles: []string{"requester"}, MaxSensitivity: "S1"}
	res, herr := svc.QuerySituationFiltered(context.Background(), finance, hub.SituationFilter{})
	if herr != nil {
		t.Fatal(herr)
	}
	rawRes, _ := json.Marshal(res)
	for _, sec := range append(append([]string{}, secrets...), corrSecrets...) {
		if strings.Contains(string(rawRes), sec) {
			t.Fatalf("cross-dept S1 hub response leaked %q", sec)
		}
	}
	if strings.Contains(string(rawRes), "S3_CUSTOMER_TYPE") {
		t.Fatalf("cross-dept S1 hub response leaked entity type metadata")
	}
	if sysList, _ := res["systems"].([]situation.System); len(sysList) != 0 {
		for _, sys := range sysList {
			if sys.SystemID == "sys-itops" || sys.SystemID == "sys-s2" || sys.DeptID != "" || !sys.Meta.Trimmed {
				t.Fatalf("finance must not see it-ops systems or untrimmed global metadata: %+v", sysList)
			}
		}
	}
	if types, _ := res["entity_types"].([]string); len(types) != 0 {
		t.Fatalf("finance S1 entity_types must exclude S2/S3 types: %v", types)
	}
	if ac, _ := res["anomaly_counts"].(map[string]int); len(ac) != 0 {
		t.Fatalf("finance S1 anomaly_counts must exclude S2 anomaly metadata: %v", ac)
	}
	legacy, _ := res["situation"].(map[string]any)
	for _, key := range []string{"src/evt-rw-sys", "src/ent-it", "src/evt-rw-sys-s2", "src/ent-s2", "src/evt-rw-cap"} {
		if _, ok := legacy[key]; ok {
			t.Fatalf("finance legacy situation map leaked dept entry %s", key)
		}
	}

	itopsS1 := situation.Caller{Subject: "low", DeptID: "it-ops", MaxSensitivity: "S1"}
	snap, err := e.sit.Query(itopsS1, situation.QueryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.EntityTypes) != 1 || snap.EntityTypes[0] != "service" {
		t.Fatalf("it-ops S1 entity_types must only include visible S0/S1 service type, got %v", snap.EntityTypes)
	}
	if len(snap.AnomalyCounts) != 0 || len(snap.Anomalies) != 0 || len(snap.Edges) != 0 {
		t.Fatalf("it-ops S1 must not see S2 anomaly/edge metadata: counts=%v anomalies=%d edges=%d", snap.AnomalyCounts, len(snap.Anomalies), len(snap.Edges))
	}
	foundEntIt, foundTrimmed := false, false
	for _, en := range snap.Entities {
		if en.EntityID == "ent-s2" {
			t.Fatalf("cross-dept S1 must not see other department entity ent-s2: %+v", en)
		}
		if en.EntityID == "ent-it" && !en.Meta.Trimmed {
			foundEntIt = true
		}
		if en.Meta.Trimmed {
			foundTrimmed = true
			if en.EntityType != "" {
				t.Fatalf("trimmed entity must clear entity_type: %+v", en)
			}
		}
	}
	if !foundEntIt || !foundTrimmed {
		t.Fatalf("expected visible ent-it and trimmed S3 global entity: %+v", snap.Entities)
	}
	ownerSnap, err := e.sit.Query(ownerS3, situation.QueryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ownerSnap.EntityTypes) != 1 || ownerSnap.EntityTypes[0] != "service" {
		t.Fatalf("entity_types metadata must only expose S0/S1 visible types, got %v", ownerSnap.EntityTypes)
	}
}

func TestMS08ReworkContextCacheInvalidationAndKeys(t *testing.T) {
	e := newReworkEnv(t)
	alice := memory.Caller{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"}
	addSem := func(in memory.SemanticInput) *memory.Record {
		t.Helper()
		rec, err := e.mem.AddSemantic(alice, in)
		if err != nil {
			t.Fatalf("seed %s: %v", in.Summary, err)
		}
		return rec
	}
	addSem(memory.SemanticInput{Category: memory.CategoryTerminology, Summary: "BASE_FACT_V1", ContentRef: "term:fact-base", Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1", Admission: "rule", RuleID: "r-base"})
	addSem(memory.SemanticInput{Category: memory.CategoryTerminology, Summary: "EXPIRES_SOON_FACT", ContentRef: "term:fact-exp", Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1", Admission: "rule", RuleID: "r-exp", ValidUntil: *e.now + 1000})
	caller := contextasm.Caller{Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S1", Roles: []string{"requester"}, Scope: []string{"svc.read"}}
	q := contextasm.Query{Keyword: "FACT"}
	b1, err := e.asm.Assemble(context.Background(), "task-rw-cache-1", caller, q)
	if err != nil {
		t.Fatal(err)
	}
	if !bundleHasSummary(b1, "BASE_FACT_V1") || !bundleHasSummary(b1, "EXPIRES_SOON_FACT") {
		t.Fatalf("initial bundle missing seeded facts: %+v", b1.MemoryRefs)
	}
	*e.now += 6000
	b2, err := e.asm.Assemble(context.Background(), "task-rw-cache-2", caller, q)
	if err != nil {
		t.Fatal(err)
	}
	if b2.CacheHit {
		t.Fatalf("bundle cached beyond memory valid_until must miss")
	}
	if !bundleHasSummary(b2, "BASE_FACT_V1") || bundleHasSummary(b2, "EXPIRES_SOON_FACT") {
		t.Fatalf("post-expiry bundle must exclude expired fact: %+v", b2.MemoryRefs)
	}

	owner := memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	sup := addSem(memory.SemanticInput{Category: memory.CategoryTerminology, Summary: "SUPERSEDE_ME_V1", ContentRef: "term:fact-sup", Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1", Admission: "rule", RuleID: "r-sup"})
	qSup := contextasm.Query{Keyword: "SUPERSEDE"}
	c1, err := e.asm.Assemble(context.Background(), "task-rw-cache-sup1", caller, qSup)
	if err != nil {
		t.Fatal(err)
	}
	if !bundleHasSummary(c1, "SUPERSEDE_ME_V1") {
		t.Fatalf("pre-supersede bundle missing v1: %+v", c1.MemoryRefs)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: sup.MemoryID, Summary: "SUPERSEDE_ME_V2"}); err != nil {
		t.Fatal(err)
	}
	c2, err := e.asm.Assemble(context.Background(), "task-rw-cache-sup2", caller, qSup)
	if err != nil {
		t.Fatal(err)
	}
	if c2.CacheHit || !bundleHasSummary(c2, "SUPERSEDE_ME_V2") || bundleHasSummary(c2, "SUPERSEDE_ME_V1") {
		t.Fatalf("memory correction must invalidate cache: hit=%v refs=%+v", c2.CacheHit, c2.MemoryRefs)
	}

	applyReworkEvents(t, e.sit, reworkEventAt("evt-rw-cache", "entity.updated", "ent-rw", "S1", *e.now, map[string]any{
		"system_id": "sys-rw", "entity_type": "service", "label": "cache-svc", "status": "firing", "health": "degraded", "ttl": 1500,
	}))
	qSit := contextasm.Query{}
	s1, err := e.asm.Assemble(context.Background(), "task-rw-cache-sit1", caller, qSit)
	if err != nil {
		t.Fatal(err)
	}
	health, status, ok := bundleEntityHealth(s1, "ent-rw")
	if !ok || health != "degraded" || status != "firing" {
		t.Fatalf("initial situation snapshot mismatch: ok=%v health=%q status=%v", ok, health, status)
	}
	*e.now += 5000
	s2, err := e.asm.Assemble(context.Background(), "task-rw-cache-sit2", caller, qSit)
	if err != nil {
		t.Fatal(err)
	}
	if s2.CacheHit {
		t.Fatalf("bundle cached beyond situation TTL must miss")
	}
	foundStale := false
	for _, en := range s2.Situation.Entities {
		if en.EntityID == "ent-rw" && en.Meta.Stale {
			foundStale = true
		}
	}
	if !foundStale {
		t.Fatalf("rebuilt snapshot after TTL must mark ent-rw stale: %+v", s2.Situation.Entities)
	}

	applyReworkEvents(t, e.sit, reworkEventAt("evt-rw-corr", "entity.updated", "ent-corr", "S1", *e.now, map[string]any{
		"system_id": "sys-rw", "entity_type": "service", "label": "corr-svc", "status": "firing", "health": "degraded",
	}))
	qCorr := contextasm.Query{EntityID: "ent-corr"}
	d1, err := e.asm.Assemble(context.Background(), "task-rw-cache-cor1", caller, qCorr)
	if err != nil {
		t.Fatal(err)
	}
	health, status, ok = bundleEntityHealth(d1, "ent-corr")
	if !ok || health != "degraded" || status != "firing" {
		t.Fatalf("pre-correction situation mismatch: ok=%v health=%q status=%v", ok, health, status)
	}
	ownerS3 := situation.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	if _, err := e.sit.Correct(ownerS3, situation.CorrectionInput{
		Kind: situation.KindEntity, SystemID: "sys-rw", EntityType: "service", EntityID: "ent-corr",
		Changes: map[string]any{"health": "healthy", "state": map[string]any{"status": "healthy"}}, Reason: "recovered",
	}); err != nil {
		t.Fatal(err)
	}
	d2, err := e.asm.Assemble(context.Background(), "task-rw-cache-cor2", caller, qCorr)
	if err != nil {
		t.Fatal(err)
	}
	health, status, ok = bundleEntityHealth(d2, "ent-corr")
	if d2.CacheHit || !ok || health != "healthy" || status != "healthy" {
		t.Fatalf("situation correction must invalidate cache: hit=%v ok=%v health=%q status=%v", d2.CacheHit, ok, health, status)
	}

	addSem(memory.SemanticInput{Category: memory.CategoryTerminology, Summary: "PERSONAL_ALICE_NOTE", ContentRef: "term:fact-personal", Scope: memory.ScopePersonal, Sensitivity: "S1", Admission: "rule", RuleID: "r-personal"})
	qPersonal := contextasm.Query{Keyword: "PERSONAL"}
	callerAlice := contextasm.Caller{Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S1"}
	callerUpper := contextasm.Caller{Subject: "ALICE", DeptID: "it-ops", MaxSensitivity: "S1"}
	callerDeptUpper := contextasm.Caller{Subject: "alice", DeptID: "IT-OPS", MaxSensitivity: "S1"}
	if e.asm.KeyFor(callerAlice, qPersonal) == e.asm.KeyFor(callerUpper, qPersonal) {
		t.Fatalf("cache key must not fold subject case")
	}
	if e.asm.KeyFor(callerAlice, qPersonal) == e.asm.KeyFor(callerDeptUpper, qPersonal) {
		t.Fatalf("cache key must not fold department case")
	}
	pa, err := e.asm.Assemble(context.Background(), "task-rw-cache-pa", callerAlice, qPersonal)
	if err != nil {
		t.Fatal(err)
	}
	if !bundleHasSummary(pa, "PERSONAL_ALICE_NOTE") {
		t.Fatalf("owner subject must retrieve personal note: %+v", pa.MemoryRefs)
	}
	pbundle, err := e.asm.Assemble(context.Background(), "task-rw-cache-pb", callerUpper, qPersonal)
	if err != nil {
		t.Fatal(err)
	}
	if pbundle.CacheHit || bundleHasSummary(pbundle, "PERSONAL_ALICE_NOTE") {
		t.Fatalf("case-variant subject must not hit or see personal note: hit=%v refs=%+v", pbundle.CacheHit, pbundle.MemoryRefs)
	}
	if contextasm.CacheKey("it-ops", "alice", "s1", nil, nil, "q") != contextasm.CacheKey("it-ops", "alice", "S1", nil, nil, "q") {
		t.Fatalf("sensitivity ceiling must normalize to canonical uppercase")
	}
}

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

func TestMS08ReworkUnknownSensitivityFailClosed(t *testing.T) {
	e := newReworkEnv(t)
	now := *e.now
	if situation.NormalizeSensitivity("S4") != "S3" || memory.NormalizeSensitivity("S4") != "S3" {
		t.Fatalf("unknown sensitivity must normalize to S3")
	}
	applyReworkEvents(t, e.sit, reworkEventAt("evt-rw-unk", "system.registered", "", "S4", now, map[string]any{
		"system_id": "sys-unk-rw", "name": "UNK_SENS_NAME", "dept_id": "it-ops", "health": "healthy",
	}))
	var stored situation.System
	var legacy map[string]any
	_ = e.st.View(func(tx *store.Tx) error {
		_, _ = store.GetJSON(tx.Bucket([]byte(store.BSystems)), situation.SystemKey("sys-unk-rw"), &stored)
		raw := tx.Bucket([]byte(store.BSituation)).Get([]byte("src/evt-rw-unk"))
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &legacy)
		}
		return nil
	})
	if stored.Meta.Sensitivity != "S3" || stored.Name != "" {
		t.Fatalf("unknown sensitivity system must be stored fail-closed: %+v", stored)
	}
	if legacy["sensitivity"] != "S3" {
		t.Fatalf("legacy summary must normalize unknown sensitivity to S3: %v", legacy)
	}
	if strings.Contains(mustJSON(t, legacy), "UNK_SENS_NAME") {
		t.Fatalf("legacy summary leaked unknown sensitivity plaintext: %v", legacy)
	}
	svc := reworkHubService(e)
	for _, ceiling := range []string{"S2", "S4"} {
		ident := hub.Identity{Subject: "viewer", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: ceiling}
		res, herr := svc.QuerySituationFiltered(context.Background(), ident, hub.SituationFilter{})
		if herr != nil {
			t.Fatal(herr)
		}
		legacyMap, _ := res["situation"].(map[string]any)
		entry, ok := legacyMap["src/evt-rw-unk"].(map[string]any)
		if !ok {
			t.Fatalf("ceiling %s legacy entry missing: %v", ceiling, legacyMap)
		}
		if entry["trimmed"] != true || entry["sensitivity"] != "S3" {
			t.Fatalf("ceiling %s must fail closed and trim unknown S4-derived record: %v", ceiling, entry)
		}
	}
	snap, err := e.sit.Query(situation.Caller{Subject: "viewer", DeptID: "it-ops", MaxSensitivity: "S4"}, situation.QueryFilter{SystemID: "sys-unk-rw"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Systems) != 1 || !snap.Systems[0].Meta.Trimmed || snap.Systems[0].Name != "" {
		t.Fatalf("unknown caller ceiling must fail closed and trim system: %+v", snap.Systems)
	}
}
