package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/contextasm"
	"agentos/core/governance"
	"agentos/core/inference"
	"agentos/core/memory"
	"agentos/core/orchestration"
	"agentos/core/registry"
	"agentos/core/situation"
	"agentos/core/store"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type ms08Gateway struct {
	summary *pb.SkillSummary
	doc     *pb.SkillDocument
}

func (g *ms08Gateway) DescribeSkill(ctx context.Context, tpID, skillID, version, traceID string) (*pb.SkillSummary, error) {
	return proto.Clone(g.summary).(*pb.SkillSummary), nil
}

func (g *ms08Gateway) FetchSkill(ctx context.Context, tpID, skillID, version, expectedDigest, traceID string) (*pb.SkillDocument, error) {
	return proto.Clone(g.doc).(*pb.SkillDocument), nil
}

func (g *ms08Gateway) SendCommandAndWaitReceipt(ctx context.Context, cmd *pb.Command) (*pb.Receipt, error) {
	return nil, fmt.Errorf("unexpected command in context test")
}

type ms08ContextFixture struct {
	t     *testing.T
	st    *store.Store
	acts  *orchestration.Activities
	state *orchestration.StateStore
	sit   *situation.Service
	mem   *memory.Service
	asm   *contextasm.Assembler
}

func newMS08ContextFixture(t *testing.T) *ms08ContextFixture {
	t.Helper()
	cfg := baseCoreConfig(t)
	cfg.Situation = config.SituationConfig{
		DefaultTTLMs: 600_000, ReconcileIntervalMs: 600_000,
		Sources: []config.SituationSourceConfig{{Source: "src", TTLMs: 600_000, ReconcileIntervalMs: 600_000}},
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "ms08ctx.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	au := audit.New(st)
	coreKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tpKP, err := sign.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	content := "# skill one\nread item\n"
	proc := `{"steps":[{"tool":"svc.read_item","params":{"id":"{{event.payload.id}}"},"reason":"read item","expected_impact":"none"}]}`
	files := []*pb.FileDigest{
		{Path: "SKILL.md", Sha256: sign.FileSHA256Hex([]byte(content)), Size: int64(len(content))},
		{Path: "procedure.json", Sha256: sign.FileSHA256Hex([]byte(proc)), Size: int64(len(proc))},
	}
	digest := sign.PackageDigest(files)
	doc := &pb.SkillDocument{
		Found: true, SkillId: "skill-1", Version: "1.0.0", Content: content, ProcedureJson: proc,
		Tools: []*pb.ToolSchema{
			{Name: "svc.read_item", SideEffect: "READ_ONLY", Sensitivity: "S1", Permissions: []string{"svc.read"}, Idempotent: true},
			{Name: "svc.write_item", SideEffect: "REVERSIBLE_WRITE", Sensitivity: "S1", Permissions: []string{"svc.write"}, Idempotent: true, Rollback: "revert"},
		},
		FileDigests: files, Digest: digest,
	}
	if err := sign.SignSkillDocument(tpKP, doc); err != nil {
		t.Fatal(err)
	}
	summary := &pb.SkillSummary{
		Found: true, SkillId: "skill-1", Version: "1.0.0", Digest: digest,
		BoundTools: []string{"svc.read_item", "svc.write_item"}, Summary: "read item", System: "svc", Sensitivity: "S1",
	}
	if err := sign.SignSkillSummary(tpKP, summary); err != nil {
		t.Fatal(err)
	}
	reg := registry.New()
	reg.Register(&registry.TouchpointInfo{
		TouchpointID: "tp-1", OwnerDept: "it-ops", Scope: "shared", Connected: true, PublicKey: tpKP.Public,
		ManifestVersion: "v1",
		Tools: map[string]*pb.ToolContract{
			"svc.read_item": {
				Name: "svc.read_item", Description: "read item", InputSchema: `{"type":"object"}`,
				SideEffect: pb.ToolContract_READ_ONLY, Permissions: []string{"svc.read"}, Sensitivity: "S1", Idempotent: true, Rollback: "none",
			},
			"svc.write_item": {
				Name: "svc.write_item", Description: "write item", InputSchema: `{"type":"object"}`,
				SideEffect: pb.ToolContract_REVERSIBLE_WRITE, Permissions: []string{"svc.write"}, Sensitivity: "S1", Idempotent: true, Rollback: "revert",
			},
		},
		Skills: []*pb.SkillIndex{{
			SkillId: "skill-1", Version: "1.0.0", Digest: digest, BoundTools: []string{"svc.read_item", "svc.write_item"},
		}},
	})
	gov := governance.New(cfg, coreKP, st, au, reg)
	sit := situation.New(cfg, st, au)
	mem := memory.New(cfg, st, au)
	asm := contextasm.New(sit, mem)
	acts := &orchestration.Activities{
		Cfg: cfg, State: orchestration.NewStateStore(st), Reg: reg, GW: &ms08Gateway{summary: summary, doc: doc},
		Gov: gov, Inf: inference.NewMock("mock-deterministic-v1"), Audit: au,
		Situation: sit, Memory: mem, Assembler: asm,
	}
	return &ms08ContextFixture{t: t, st: st, acts: acts, state: acts.State, sit: sit, mem: mem, asm: asm}
}

func (f *ms08ContextFixture) seed() {
	t := f.t
	t.Helper()
	now := ms08NowMs()
	evs := []*pb.Event{
		ms08Event("ctx-evt-1", "system.registered", "", "S1", 1, now, map[string]any{
			"system_id": "sys-a", "name": "Alerting", "dept_id": "it-ops", "owner": "sre-team", "health": "healthy",
		}),
		ms08Event("ctx-evt-2", "entity.updated", "ent-1", "S1", 2, now, map[string]any{
			"entity_type": "service", "system_id": "sys-a", "label": "checkout-api", "status": "running", "health": "healthy",
		}),
		ms08Event("ctx-evt-3", "entity.updated", "ent-2", "S2", 3, now, map[string]any{
			"entity_type": "service", "system_id": "sys-a", "label": "CTX_S2_SECRET_LABEL", "status": "CTX_S2_SECRET_STATUS", "health": "degraded",
		}),
		ms08Event("ctx-evt-4", "anomaly.raised", "", "S1", 4, now, map[string]any{
			"anomaly_id": "anom-ctx-1", "entity_ref": "ent-1", "severity": "high", "status": "open",
		}),
		ms08Event("ctx-evt-5", "edge.dependency", "", "S1", 5, now, map[string]any{
			"from_ref": "sys-a|service|ent-1", "to_ref": "sys-a|service|db-1", "type": "depends_on",
		}),
	}
	if err := f.sit.ApplyBatch(evs, now); err != nil {
		t.Fatal(err)
	}
	owner := memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"platform_ops", "domain_owner"}, MaxSensitivity: "S3"}
	alice := memory.Caller{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, Scope: []string{"svc.read", "svc.write"}, MaxSensitivity: "S1"}
	carol := memory.Caller{Subject: "carol", DeptID: "finance", Roles: []string{"requester"}, MaxSensitivity: "S1"}
	addSem := func(c memory.Caller, in memory.SemanticInput) {
		if _, err := f.mem.AddSemantic(c, in); err != nil {
			t.Fatalf("seed semantic %s: %v", in.Summary, err)
		}
	}
	addSem(owner, memory.SemanticInput{
		Category: memory.CategoryTerminology, Summary: "global glossary term", ContentRef: "term:global",
		Scope: memory.ScopeGlobal, Sensitivity: "S0", RuleID: "rule-global", Admission: "rule",
	})
	addSem(alice, memory.SemanticInput{
		Category: memory.CategorySystemCatalog, Summary: "it-ops catalog alerting", ContentRef: "system:alerting",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1", SystemID: "sys-a",
		RuleID: "rule-catalog", Admission: "rule",
	})
	addSem(carol, memory.SemanticInput{
		Category: memory.CategoryConclusionSummary, Summary: "finance budget memo", ContentRef: "conclusion:finance",
		Scope: memory.ScopeDept, DeptID: "finance", Sensitivity: "S1",
		RuleID: "rule-finance", Admission: "rule",
	})
	addSem(alice, memory.SemanticInput{
		Category: memory.CategoryTerminology, Summary: "alice personal note", ContentRef: "term:alice-note",
		Scope: memory.ScopePersonal, Sensitivity: "S1",
		RuleID: "rule-personal", Admission: "rule",
	})
	addSem(owner, memory.SemanticInput{
		Category: memory.CategoryConclusionSummary, Summary: "it-ops high clearance", ContentRef: "conclusion:it-ops-high",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S2",
		RuleID: "rule-high", Admission: "rule",
	})
	if _, err := f.mem.AddProcedural(alice, memory.ProceduralInput{
		Ref: "flow-x@1.0.0#sha256:" + strings.Repeat("ab", 32), Summary: "alert flow ref",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1",
	}); err != nil {
		t.Fatalf("seed procedural: %v", err)
	}
	if _, err := f.mem.AddSemantic(alice, memory.SemanticInput{
		Category: memory.CategoryTerminology, Summary: "P1 incident means priority one", ContentRef: "term:p1",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1",
	}); err != nil {
		t.Fatalf("seed candidate: %v", err)
	}
}

func (f *ms08ContextFixture) plan(taskID, requester, dept string, scope []string, sens, intent string) *orchestration.Manifest {
	t := f.t
	t.Helper()
	now := ms08NowMs()
	task := &orchestration.TaskState{
		TaskID: taskID, RunID: "run-1", WorkflowID: "wf-" + taskID, Status: orchestration.TaskReceived,
		TriggerID: "trg-ctx", PolicyVersion: "trg-ctx@v1", DeptID: dept, Requester: requester,
		RequesterScope: append([]string(nil), scope...), MaxSensitivity: sens,
		IntentSummary: intent, Source: "src", EventType: "src.created", TraceID: "trace-" + taskID,
		Budget:      config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000},
		CreatedAtMs: now, UpdatedAtMs: now,
	}
	if err := f.state.CreateTask(task); err != nil {
		t.Fatalf("create task %s: %v", taskID, err)
	}
	in := orchestration.TaskWorkflowInput{
		TaskID: taskID, RunID: "run-1",
		Trigger: orchestration.TriggerInput{
			TriggerID: "trg-ctx", PolicyVersion: "trg-ctx@v1", DeptID: dept, Requester: requester,
			RequesterScope: append([]string(nil), scope...), MaxSensitivity: sens,
			SourceTouchpoint: "tp-1", Source: "src", EventID: "ctx-evt-2", EventType: "src.created",
			IntentSummary: intent, TargetSkill: "skill-1", ModelTier: "mock",
			Budget:       config.BudgetConfig{MaxToolCalls: 5, MaxWallTimeMs: 60000},
			EventContext: map[string]any{"source": "src", "event_type": "src.created", "payload": map[string]any{"id": "ent-1"}},
		},
	}
	if _, err := f.acts.PreparePlan(context.Background(), in); err != nil {
		t.Fatalf("prepare plan %s: %v", taskID, err)
	}
	stored, ok, err := f.state.GetTask(taskID)
	if err != nil || !ok || stored.Manifest == nil {
		t.Fatalf("task manifest missing for %s: ok=%v err=%v", taskID, ok, err)
	}
	return stored.Manifest
}

func TestMS08ContextAssemblyManifestIsolationAndCache(t *testing.T) {
	f := newMS08ContextFixture(t)
	f.seed()
	scope := []string{"svc.read", "svc.write"}
	mAlice := f.plan("task-ctx-alice-1", "alice", "it-ops", scope, "S1", "triage P1 incident")
	if mAlice.Context == nil {
		t.Fatalf("manifest context missing")
	}
	ctx := mAlice.Context
	if ctx.CacheKey == "" || !strings.HasPrefix(ctx.SituationRef, "sha256:") {
		t.Fatalf("context cache key/situation ref missing: %+v", ctx)
	}
	if len(ctx.MemoryRefs) == 0 || len(ctx.MemoryUsage) != len(ctx.MemoryRefs) {
		t.Fatalf("memory refs/usage mismatch: refs=%d usage=%d", len(ctx.MemoryRefs), len(ctx.MemoryUsage))
	}
	if len(ctx.Situation.Systems) == 0 || len(ctx.Situation.Entities) == 0 || len(ctx.Situation.Anomalies) == 0 || len(ctx.Situation.Edges) == 0 {
		t.Fatalf("manifest situation snapshot missing five-question data")
	}
	refsText := ""
	for _, ref := range ctx.MemoryRefs {
		refsText += ref.Summary + "|" + ref.Kind + "|"
	}
	for _, want := range []string{"global glossary term", "it-ops catalog alerting", "alice personal note", "alert flow ref"} {
		if !strings.Contains(refsText, want) {
			t.Fatalf("authorized memory ref missing %q: %s", want, refsText)
		}
	}
	for _, bad := range []string{"finance budget memo", "it-ops high clearance", "P1 incident means priority one"} {
		if strings.Contains(refsText, bad) {
			t.Fatalf("manifest context leaked unauthorized/candidate memory %q: %s", bad, refsText)
		}
	}
	for _, ev := range ctx.Evidence {
		if ev.Type == "situation" && ev.Digest != ctx.SituationRef {
			t.Fatalf("situation evidence digest mismatch: %v", ev)
		}
	}
	rawManifest := mustJSON(t, mAlice)
	for _, bad := range []string{"CTX_S2_SECRET_LABEL", "CTX_S2_SECRET_STATUS", "finance budget memo", "it-ops high clearance", "alice personal note FINANCE"} {
		if strings.Contains(rawManifest, bad) {
			t.Fatalf("manifest leaked %q", bad)
		}
	}
	ent2 := findMapBy(mustUnmarshalSlice(t, rawManifest, "context", "situation_snapshot", "entities"), "entity_id", "ent-2")
	if ent2 == nil || ent2["trimmed"] != true {
		t.Fatalf("S2 entity must be trimmed in S1 manifest snapshot: %v", ent2)
	}
	usages, err := f.mem.ListUsage("task-ctx-alice-1")
	if err != nil || len(usages) != len(ctx.MemoryRefs) {
		t.Fatalf("usage records must persist per task: err=%v usage=%d refs=%d", err, len(usages), len(ctx.MemoryRefs))
	}
	for i, use := range ctx.MemoryUsage {
		if use.TaskID != "task-ctx-alice-1" || use.CacheKey != ctx.CacheKey || use.UsedAt == 0 {
			t.Fatalf("memory usage entry %d mismatch: %+v", i, use)
		}
	}

	mAlice2 := f.plan("task-ctx-alice-2", "alice", "it-ops", scope, "S1", "triage P1 incident")
	if mAlice2.Context.CacheKey != ctx.CacheKey {
		t.Fatalf("same scope/sensitivity/query must share cache key: %s vs %s", mAlice2.Context.CacheKey, ctx.CacheKey)
	}
	if !mAlice2.Context.CacheHit {
		t.Fatalf("second assembly with identical permission scope should hit shared cache")
	}
	if stats := f.asm.Stats(); stats.Hits < 1 {
		t.Fatalf("assembler cache stats expected hit: %+v", stats)
	}
	if len(mAlice2.Context.MemoryUsage) != len(mAlice2.Context.MemoryRefs) || mAlice2.Context.MemoryUsage[0].TaskID != "task-ctx-alice-2" {
		t.Fatalf("cache hit must still record usage into the new task manifest: %+v", mAlice2.Context.MemoryUsage)
	}
	usages2, _ := f.mem.ListUsage("task-ctx-alice-2")
	if len(usages2) != len(mAlice2.Context.MemoryRefs) {
		t.Fatalf("usage for second task missing: %d", len(usages2))
	}

	mAliceS2 := f.plan("task-ctx-alice-s2", "alice", "it-ops", scope, "S2", "triage P1 incident")
	if mAliceS2.Context.CacheKey == ctx.CacheKey {
		t.Fatalf("cache key must include sensitivity ceiling")
	}
	if !strings.Contains(mustJSON(t, mAliceS2.Context.MemoryRefs), "it-ops high clearance") {
		t.Fatalf("S2 task should retrieve S2 memory within same dept")
	}
	if strings.Contains(mustJSON(t, mAliceS2.Context.MemoryRefs), "finance budget memo") {
		t.Fatalf("S2 task must not retrieve cross-dept memory")
	}

	mAliceNarrow := f.plan("task-ctx-alice-narrow", "alice", "it-ops", []string{"svc.read"}, "S1", "triage P1 incident")
	if mAliceNarrow.Context.CacheKey == ctx.CacheKey {
		t.Fatalf("cache key must include permission scope")
	}
	if strings.Contains(mustJSON(t, mAliceNarrow.Context.MemoryRefs), "it-ops high clearance") {
		t.Fatalf("narrow S1 task must not retrieve S2 memory")
	}

	mCarol := f.plan("task-ctx-carol", "carol", "finance", scope, "S1", "triage P1 incident")
	if mCarol.Context.CacheKey == ctx.CacheKey {
		t.Fatalf("cache key must include department")
	}
	carolRaw := mustJSON(t, mCarol)
	for _, bad := range []string{"it-ops catalog alerting", "alice personal note", "it-ops high clearance"} {
		if strings.Contains(carolRaw, bad) {
			t.Fatalf("cross-dept manifest leaked %q", bad)
		}
	}
	if !strings.Contains(carolRaw, "finance budget memo") || !strings.Contains(carolRaw, "global glossary term") {
		t.Fatalf("finance manifest must include its own and global memory")
	}

	k1 := contextasm.CacheKey("it-ops", "alice", "S1", []string{"svc.read", "svc.write"}, nil, "q")
	k2 := contextasm.CacheKey("it-ops", "alice", "S2", []string{"svc.read", "svc.write"}, nil, "q")
	k3 := contextasm.CacheKey("it-ops", "alice", "S1", []string{"svc.read"}, nil, "q")
	k4 := contextasm.CacheKey("finance", "alice", "S1", []string{"svc.read", "svc.write"}, nil, "q")
	k5 := contextasm.CacheKey("it-ops", "alice", "S1", []string{"svc.write", "svc.read"}, nil, "q")
	if k1 == k2 || k1 == k3 || k1 == k4 {
		t.Fatalf("cache keys must isolate sensitivity/scope/dept: %s %s %s %s", k1, k2, k3, k4)
	}
	if k1 != k5 {
		t.Fatalf("permission scope ordering must be canonical: %s vs %s", k1, k5)
	}
}

func mustUnmarshalSlice(t *testing.T, raw string, path ...string) []any {
	t.Helper()
	var cur any
	if err := json.Unmarshal([]byte(raw), &cur); err != nil {
		t.Fatal(err)
	}
	for _, p := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("path %v missing map at %s", path, p)
		}
		cur = m[p]
	}
	list, ok := cur.([]any)
	if !ok {
		t.Fatalf("path %v is not a list: %v", path, cur)
	}
	return list
}

var _ = time.Now
