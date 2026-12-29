package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentos/core/config"
	"agentos/core/contextasm"
	"agentos/core/funnel"
	"agentos/core/hub"
	"agentos/core/memory"
	"agentos/core/orchestration"
	"agentos/core/situation"
	"agentos/core/store"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func bundleMemorySummaries(b contextasm.Bundle) []string {
	out := make([]string, 0, len(b.MemoryRefs))
	for _, ref := range b.MemoryRefs {
		out = append(out, ref.Summary)
	}
	return out
}

func TestMS08R6CredentialHardRejectAndSemanticScope(t *testing.T) {
	credentialTexts := []string{
		"ghp_testfixture00000",
		"eyJTESTFIXTURE.a.b",
		"-----BEGIN OPENSSH TEST FIXTURE----- material",
		"password is fixture",
		"系统口令：fixture",
		"https://user:fixture@evil.example/x",
		"https://evil.example/cb?access_token=fixture",
		"AKIAfixturefixture00",
		"sk_live_testfixture00000_fixture",
		"access_token=fixture",
	}
	for _, cred := range credentialTexts {
		if err := config.ValidateCredential(cred); err == nil {
			t.Fatalf("credential policy must reject %q", cred)
		}
		if err := memory.ValidateContentField(cred); err == nil {
			t.Fatalf("memory scope must reject credential %q", cred)
		}
		if err := config.ValidateIntentTemplate("处理告警 " + cred); err == nil {
			t.Fatalf("funnel template policy must reject credential template %q", cred)
		}
		if err := funnel.ValidateTriggerConfig(config.TriggerConfig{TriggerID: "r6-cred", IntentTemplate: "处理告警 " + cred}); err == nil {
			t.Fatalf("funnel ValidateTriggerConfig must reject credential template %q", cred)
		}
	}
	e := newR5Env(t)
	ownerMem := memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	owner := situation.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	applyReworkEvents(t, e.sit, reworkEventAt("evt-r6-cred", "system.registered", "sys-r6-cred", "S1", *e.now, map[string]any{
		"system_id": "sys-r6-cred", "name": "Cred", "dept_id": "it-ops", "health": "healthy",
	}))
	ops := hub.Identity{Subject: "ops1", DeptID: "it-ops", Roles: []string{"domain_owner", "platform_ops"}, MaxSensitivity: "S3"}
	alice := hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1", Scope: []string{"svc.read"}}
	for i, cred := range credentialTexts {
		beforeTasks := e.count(store.BTasks)
		beforeAudit := e.count(store.BAudit)
		beforeMem := e.count(store.BMemories)
		beforeCorr := e.count(store.BSitCorrections)
		_ = e.state.CreateTask(&orchestration.TaskState{
			TaskID: "task-r6-cred-" + strings.Repeat("c", i+1), RunID: "run-1", Status: orchestration.TaskReceived,
			DeptID: "it-ops", Requester: "alice", MaxSensitivity: "S1", IntentSummary: cred,
			CreatedAtMs: *e.now, UpdatedAtMs: *e.now,
		})
		if e.count(store.BTasks) != beforeTasks {
			t.Fatalf("CreateTask must reject credential %q before state write", cred)
		}
		orch := orchestration.NewOrchestrator(e.cfg, e.state, e.acts)
		if _, err := orch.StartTask(context.Background(), funnel.TaskStartRequest{
			DeptID: "it-ops", Requester: "alice", MaxSensitivity: "S1", IntentSummary: cred,
		}); err == nil || !strings.Contains(err.Error(), "credential policy") {
			t.Fatalf("StartTask must reject credential %q: %v", cred, err)
		}
		target := "task-r6-cred-target-" + strings.Repeat("t", i+1)
		if _, err := orch.RequestCancel(context.Background(), target, "ops1", cred); err == nil || !strings.Contains(err.Error(), "credential policy") {
			t.Fatalf("RequestCancel must reject credential %q: %v", cred, err)
		}
		if sent := orch.NotifyEstop(context.Background(), "global", "", cred); sent != 0 {
			t.Fatalf("NotifyEstop must not signal credential reason %q: sent=%d", cred, sent)
		}
		e.mkTaskForR6(t, target, "triage alert")
		cancelCalls := 0
		cancelSvc := hub.NewService(hub.Deps{
			Cfg: e.cfg, Gov: e.gov, State: e.state, Audit: e.au, Store: e.st, Reg: e.reg, Funnel: e.ev,
			CancelTask: func(ctx context.Context, taskID, actor, reason string) (string, error) {
				cancelCalls++
				return "canceling", nil
			},
		})
		if _, herr := cancelSvc.CancelTask(context.Background(), alice, target, cred); herr == nil || cancelCalls != 0 {
			t.Fatalf("hub.CancelTask must reject credential %q: herr=%+v calls=%d", cred, herr, cancelCalls)
		}
		hubSvc := hub.NewService(hub.Deps{
			Cfg: e.cfg, Gov: e.gov, State: e.state, Audit: e.au, Store: e.st, Reg: e.reg, Funnel: e.ev,
			HasOrchestrator: false, Situation: e.sit, Memory: e.mem,
			NotifyEstop: func(ctx context.Context, scope, target, reason string) int { return 0 },
		})
		if res, herr := hubSvc.EngageEstop(context.Background(), ops, "task", target, cred); herr == nil || res.Active {
			t.Fatalf("hub.EngageEstop must reject credential %q: herr=%+v res=%+v", cred, herr, res)
		}
		if _, err := e.sit.Correct(owner, situation.CorrectionInput{
			Kind: "system", SystemID: "sys-r6-cred", Changes: map[string]any{"health": "degraded"}, Reason: cred,
		}); err == nil {
			t.Fatalf("situation.Correct must reject credential reason %q", cred)
		}
		if e.count(store.BAudit) != beforeAudit || e.count(store.BMemories) != beforeMem || e.count(store.BSitCorrections) != beforeCorr {
			t.Fatalf("credential entry reject wrote state for %q", cred)
		}
	}
	e.cfg.Security.Control.Tokens = append(e.cfg.Security.Control.Tokens, config.ControlTokenSecurity{
		Env: "R6_CRED_TOKEN", Subject: "ctrl-ops", Roles: []string{"platform_ops", "oncall", "domain_owner"},
	})
	t.Setenv("R6_CRED_TOKEN", "r6-cred-token")
	ctrl := e.controlServer(t, func(ctx context.Context, taskID, actor, reason string) (string, error) {
		return "canceling", nil
	}, nil)
	e.mkTaskForR6(t, "task-r6-cred-ctrl", "triage alert")
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/admin/tasks/task-r6-cred-ctrl/cancel", strings.NewReader(`{"reason":"`+credentialTexts[0]+`"}`))
	req.RemoteAddr = "127.0.0.1:23456"
	req.Header.Set("X-Admin-Token", "r6-cred-token")
	rr := httptest.NewRecorder()
	ctrl.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("control cancel must reject credential: status=%d body=%s", rr.Code, rr.Body.String())
	}
	req2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/admin/estop", strings.NewReader(`{"scope":"task","target":"task-r6-cred-ctrl","reason":"`+credentialTexts[0]+`"}`))
	req2.RemoteAddr = "127.0.0.1:23456"
	req2.Header.Set("X-Admin-Token", "r6-cred-token")
	rr2 := httptest.NewRecorder()
	ctrl.Handler().ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusBadRequest {
		t.Fatalf("control estop must reject credential: status=%d body=%s", rr2.Code, rr2.Body.String())
	}
	if _, err := e.mem.AddSemantic(ownerMem, memory.SemanticInput{
		Category: memory.CategoryOwnership, Summary: "owner token ghp_testfixture00000",
		ContentRef: "doc:r6-cred", Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1",
	}); err == nil {
		t.Fatalf("semantic memory must reject credential content")
	}
	scopeBad := []string{
		"run alerting.ack",
		"操作流程: 调用 alerting.ack_ticket 然后关闭工单",
		"1. stop alerting 2. start alerting",
		"step 1: stop alerting",
		"cmd: restart_alerting",
		"docker stop alerting",
		"调用 alerting.ack_ticket",
	}
	for _, text := range scopeBad {
		before := e.count(store.BMemories)
		if _, err := e.mem.AddSemantic(ownerMem, memory.SemanticInput{
			Category: memory.CategoryTerminology, Summary: text, ContentRef: "term:r6-bad",
			Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1",
		}); err == nil {
			t.Fatalf("out-of-scope semantic candidate must be rejected: %q", text)
		}
		if e.count(store.BMemories) != before {
			t.Fatalf("rejected semantic candidate wrote memory: %q", text)
		}
	}
	cand, err := e.mem.AddSemantic(ownerMem, memory.SemanticInput{
		Category: memory.CategoryTerminology, Summary: "R6_APPROVAL_TERM means priority six", ContentRef: "term:r6-approved",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1",
	})
	if err != nil {
		t.Fatalf("add benign semantic candidate: %v", err)
	}
	if got, err := e.mem.Retrieve(ownerMem, memory.Query{Keyword: "R6_APPROVAL_TERM"}); err != nil || len(got) != 0 {
		t.Fatalf("candidate must not be retrievable before approval: err=%v len=%d", err, len(got))
	}
	bundle, err := e.asm.Assemble(context.Background(), "task-r6-assemble", contextasm.Caller{
		Subject: "owner", DeptID: "it-ops", MaxSensitivity: "S3", Roles: []string{"domain_owner"},
	}, contextasm.Query{Keyword: "R6_APPROVAL_TERM"})
	if err != nil {
		t.Fatalf("assemble candidate context: %v", err)
	}
	if strings.Contains(strings.Join(bundleMemorySummaries(bundle), "|"), "R6_APPROVAL_TERM") {
		t.Fatalf("candidate must not enter context assembly before approval")
	}
	if _, err := e.mem.Review(ownerMem, memory.ReviewInput{MemoryID: cand.MemoryID, Decision: "approve"}); err != nil {
		t.Fatalf("approve candidate: %v", err)
	}
	if got, err := e.mem.Retrieve(ownerMem, memory.Query{Keyword: "R6_APPROVAL_TERM"}); err != nil || len(got) != 1 {
		t.Fatalf("approved semantic must be retrievable: err=%v len=%d", err, len(got))
	}
	bad := memory.Record{
		MemoryID: "mem-r6-tampered", Kind: memory.KindSemantic, Scope: memory.ScopeDept, DeptID: "it-ops",
		Category: memory.CategoryTerminology, ContentRef: "term:r6-tampered", Summary: "run alerting.ack then close",
		Sensitivity: "S1", Status: memory.StatusCandidate, CreatedBy: "owner",
		CreatedAt: *e.now, UpdatedAt: *e.now, ValidUntil: *e.now + 86_400_000,
	}
	if err := e.st.Update(func(tx *store.Tx) error {
		return store.PutJSON(tx.Bucket([]byte(store.BMemories)), bad.MemoryID, &bad)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.Review(ownerMem, memory.ReviewInput{MemoryID: bad.MemoryID, Decision: "approve"}); err == nil {
		t.Fatalf("approval must reject tampered out-of-scope semantic record")
	}
	gotBad, err := e.mem.Get(ownerMem, bad.MemoryID)
	if err != nil || gotBad.Status != memory.StatusCandidate {
		t.Fatalf("tampered record must stay candidate after rejected approval: rec=%+v err=%v", gotBad, err)
	}
	beforeReviewAudit := e.count(store.BAudit)
	beforeReviewMem := e.count(store.BMemories)
	if _, err := e.mem.Review(ownerMem, memory.ReviewInput{
		MemoryID: cand.MemoryID, Decision: "approve", Comment: "credential password is fixture",
	}); err == nil {
		t.Fatalf("review comment with credential must be rejected")
	}
	if e.count(store.BAudit) != beforeReviewAudit || e.count(store.BMemories) != beforeReviewMem {
		t.Fatalf("credential review comment rejection wrote state")
	}
}

func TestMS08R6IdentifierValidation(t *testing.T) {
	e := newR5Env(t)
	marker := "R6KEYMARK_9d2b"
	badKeys := []string{marker + " with space", marker + "\tcontrol", marker + "\nline", strings.Repeat(marker, 30)}
	events := []struct {
		name string
		ev   func(key string) *pb.Event
	}{
		{"system", func(key string) *pb.Event {
			return eventWithKey("evt-r6-k1", "system.registered", "ent-r6-k", "S1", map[string]any{
				"system_id": key, "name": "Bad", "dept_id": "it-ops", "health": "healthy",
			})
		}},
		{"entity", func(key string) *pb.Event {
			return eventWithKey("evt-r6-k2", "entity.updated", key, "S1", map[string]any{
				"system_id": "sys-r6-k", "entity_type": "service", "label": "x", "health": "healthy",
			})
		}},
		{"anomaly", func(key string) *pb.Event {
			return eventWithKey("evt-r6-k3", "anomaly.detected", "ent-r6-k", "S1", map[string]any{
				"system_id": "sys-r6-k", "anomaly_id": key, "entity_ref": "ent-r6-k", "severity": "high", "status": "open",
			})
		}},
		{"edge", func(key string) *pb.Event {
			return eventWithKey("evt-r6-k4", "edge.updated", "ent-r6-k", "S1", map[string]any{
				"system_id": "sys-r6-k", "from_ref": key, "to_ref": "sys-r6-k|service|ent-r6-other", "type": "depends_on",
			})
		}},
		{"dept", func(key string) *pb.Event {
			return eventWithKey("evt-r6-k5", "system.registered", "ent-r6-k", "S1", map[string]any{
				"system_id": "sys-r6-k-ok", "name": "BadDept", "dept_id": key, "health": "healthy",
			})
		}},
	}
	for _, key := range badKeys {
		for _, tc := range events {
			before := e.sit.Counts()
			beforeInvalid := e.sit.InvalidKeyCount()
			if err := e.sit.ApplyEvent(&store.EventRecord{Seq: 1}, tc.ev(key)); err != nil {
				t.Fatalf("invalid %s key must skip without error: %v", tc.name, err)
			}
			if e.sit.InvalidKeyCount() != beforeInvalid+1 {
				t.Fatalf("invalid %s key counter mismatch", tc.name)
			}
			after := e.sit.Counts()
			for _, k := range []string{"systems", "entities", "anomalies", "edges", "capabilities"} {
				if after[k] != before[k] {
					t.Fatalf("invalid %s key created object %s: before=%d after=%d", tc.name, k, before[k], after[k])
				}
			}
		}
	}
	if hits := scanBucketSecrets(t, e.reworkEnv, []string{store.BSystems, store.BSitEntities, store.BSitAnomalies, store.BSitEdges, store.BSitCaps, store.BSituation, store.BSitCorrections}, []string{marker}); len(hits) > 0 {
		t.Fatalf("invalid keys leaked into situation buckets: %v", hits)
	}
	beforeInvalid := e.sit.InvalidKeyCount()
	applyReworkEvents(t, e.sit, reworkEventAt("evt-r6-cn", "system.registered", "系统-实体", "S1", *e.now, map[string]any{
		"system_id": "系统-核心", "name": "中文键", "dept_id": "it-ops", "health": "healthy",
	}))
	if e.sit.InvalidKeyCount() != beforeInvalid || e.sit.Counts()["systems"] != 1 {
		t.Fatalf("valid Chinese identifier must be accepted: invalid=%d systems=%d", e.sit.InvalidKeyCount(), e.sit.Counts()["systems"])
	}
	owner := memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	rec, err := e.mem.RecordTaskTerminal(memory.EpisodicInput{
		TaskID: "task-r6-refs", DeptID: "it-ops", Status: "failed",
		IntentSummary: marker + " intent", Reason: marker + " reason", ModelSummary: marker + " result", SkillRef: marker + " skill",
		ManifestID: marker + ".example", ApprovalIDs: []string{marker + ".approval", "app-1"},
		ReceiptIDs: []string{marker + ".receipt", "rcpt-1"},
		Steps:      []memory.EpisodicStep{{StepID: "step-1", ToolName: marker + " tool", Status: "done", Outcome: marker + " out"}}, Sensitivity: "S1",
	})
	if err != nil {
		t.Fatalf("terminal record with invalid ref tokens must still store fixed template: %v", err)
	}
	refs := strings.Join(rec.Refs, ",")
	if !strings.Contains(refs, "task:task-r6-refs") || !strings.Contains(refs, "approval:app-1") || !strings.Contains(refs, "receipt:rcpt-1") {
		t.Fatalf("valid ref tokens missing: %s", refs)
	}
	if strings.Contains(refs, marker) || strings.Contains(rec.Summary, marker) {
		t.Fatalf("invalid ref tokens leaked: summary=%q refs=%q", rec.Summary, rec.Refs)
	}
	if _, err := e.mem.RecordCorrectionEvent(memory.CorrectionMemoryInput{
		CorrectionID: "corr-r6-ref", Kind: "system", Key: marker + " key",
		Actor: marker + " actor", DeptID: "it-ops", Reason: marker + " reason", Sensitivity: "S1",
	}); err != nil {
		t.Fatalf("correction event must store fixed template: %v", err)
	}
	if _, err := e.mem.AddSemantic(owner, memory.SemanticInput{
		Category: memory.CategoryTerminology, Summary: "P7 means priority seven", ContentRef: "term:r6-tag",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1", Tags: []string{marker + " tag"},
	}); err == nil {
		t.Fatalf("invalid tag identifier must be rejected")
	}
	if hits := memoryBucketHits(t, e, marker); len(hits) > 0 {
		t.Fatalf("invalid identifiers leaked into memory bucket: %v", hits)
	}
}
