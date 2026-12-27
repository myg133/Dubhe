package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/memory"
	"agentos/core/orchestration"
	"agentos/core/retention"
	"agentos/core/store"
)

func TestMS08MemoryEpisodicSemanticProceduralCorrection(t *testing.T) {
	a, signToken, _ := startMS07App(t, nil)
	base := "http://" + a.NorthboundAddr()
	aliceTok := signToken("alice", "it-ops", []string{"requester"}, []string{"svc.read", "alerting.ticket.ack"}, "S1", "jti-ms08-mem-alice")
	ownerTok := signToken("owner", "it-ops", []string{"domain_owner", "oncall"}, []string{"*"}, "S3", "jti-ms08-mem-owner")
	carolTok := signToken("carol", "finance", []string{"requester"}, []string{"svc.read"}, "S1", "jti-ms08-mem-carol")

	termTask := &orchestration.TaskState{
		TaskID: "task-mem-1", RunID: "run-1", WorkflowID: "wf-task-mem-1", Status: orchestration.TaskRunning,
		TriggerID: "trg-ms08", PolicyVersion: "policy-v1", DeptID: "it-ops", Requester: "alice",
		RequesterScope: []string{"svc.read", "alerting.ticket.ack"}, MaxSensitivity: "S1",
		IntentSummary: "triage P1 alert", Source: "src", EventID: "evt-1", EventType: "src.created",
		ApprovalIDs: []string{"app-1"}, ReceiptIDs: []string{"rcpt-1"},
		Steps: []*orchestration.StepState{{
			StepID: "step-1", Index: 0, ToolName: "alerting.ack_ticket", Status: orchestration.StepSucceeded,
			ApprovalID: "app-1", ReceiptID: "rcpt-1", Outcome: "succeeded",
		}},
		CreatedAtMs: ms08NowMs(), UpdatedAtMs: ms08NowMs(),
	}
	if err := a.State.CreateTask(termTask); err != nil {
		t.Fatal(err)
	}
	if err := a.Activities.FinalizeTask(context.Background(), orchestration.FinalizeInput{TaskID: "task-mem-1"}); err != nil {
		t.Fatalf("finalize task: %v", err)
	}
	epResp, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/memories?kind=episodic&keyword=task-mem-1", aliceTok, nil)
	mustStatus(t, 200, status, epResp, "query episodic memory")
	if asInt(epResp["count"]) == 0 {
		t.Fatalf("terminal task must generate episodic memory: %v", epResp)
	}
	epis := asMap(asSlice(epResp["memories"])[0])
	if asStr(epis["source_ref"]) != "task:task-mem-1" || asStr(epis["source_task_id"]) != "task-mem-1" || asStr(epis["kind"]) != memory.KindEpisodic {
		t.Fatalf("episodic record mismatch: %v", epis)
	}
	refsText := strings.Join(toStringList(epis["refs"]), ",")
	for _, want := range []string{"task:task-mem-1", "approval:app-1", "receipt:rcpt-1"} {
		if !strings.Contains(refsText, want) {
			t.Fatalf("episodic refs missing %s: %v", want, refsText)
		}
	}
	if !strings.Contains(asStr(epis["summary"]), "receipts=1") || !strings.Contains(asStr(epis["summary"]), "approvals=1") {
		t.Fatalf("episodic summary missing receipt/approval summary: %v", epis["summary"])
	}

	cand, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/semantic", aliceTok, map[string]any{
		"category": "terminology", "summary": "P1 incident means highest priority",
		"content_ref": "term:p1-incident", "scope": "dept", "sensitivity": "S1",
		"source_task_id": "task-mem-1", "tags": []string{"incident", "glossary"},
	})
	mustStatus(t, 200, status, cand, "create semantic candidate")
	mem1 := asStr(cand["memory_id"])
	if mem1 == "" || asStr(cand["status"]) != memory.StatusCandidate {
		t.Fatalf("semantic candidate must start as candidate: %v", cand)
	}
	before, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/memories?keyword=P1+incident", aliceTok, nil)
	mustStatus(t, 200, status, before, "candidate should not be retrievable")
	if asInt(before["count"]) != 0 {
		t.Fatalf("candidate must require review before retrieval: %v", before)
	}
	rej, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/review", ownerTok, map[string]any{
		"memory_id": mem1, "decision": "reject", "comment": "duplicate",
	})
	mustStatus(t, 200, status, rej, "reject semantic candidate")
	if asStr(rej["status"]) != memory.StatusRejected {
		t.Fatalf("rejected record status mismatch: %v", rej)
	}
	cand2, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/semantic", aliceTok, map[string]any{
		"category": "terminology", "summary": "P1 incident means priority one",
		"content_ref": "term:p1-incident", "scope": "dept", "sensitivity": "S1",
	})
	mustStatus(t, 200, status, cand2, "create second semantic candidate")
	mem1 = asStr(cand2["memory_id"])
	approved, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/review", ownerTok, map[string]any{
		"memory_id": mem1, "decision": "approve", "comment": "verified",
	})
	mustStatus(t, 200, status, approved, "approve semantic candidate")
	if asStr(approved["status"]) != memory.StatusActive || asFloat(approved["valid_until"]) <= float64(ms08NowMs()) {
		t.Fatalf("approved semantic record mismatch: %v", approved)
	}
	after, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/memories?keyword=P1+incident", aliceTok, nil)
	mustStatus(t, 200, status, after, "approved semantic retrievable")
	if asInt(after["count"]) == 0 || asStr(asMap(asSlice(after["memories"])[0])["memory_id"]) != mem1 {
		t.Fatalf("approved semantic candidate not retrievable: %v", after)
	}
	crossDept, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/memories?keyword=P1+incident", carolTok, nil)
	mustStatus(t, 200, status, crossDept, "cross dept query")
	if strings.Contains(mustJSON(t, crossDept), "P1 incident") {
		t.Fatalf("cross-dept retrieval must not leak dept memory: %v", crossDept)
	}

	outOfScope := []map[string]any{
		{"category": "operation_flow", "summary": "ack ticket then close", "content_ref": "flow:ack-close", "scope": "dept", "sensitivity": "S1"},
		{"category": "tools", "summary": "invoke alerting.ack_ticket", "content_ref": "tool:ack", "scope": "dept", "sensitivity": "S1"},
		{"category": "terminology", "summary": "tool_call alerting.ack_ticket with ticket_id", "content_ref": "term:tool", "scope": "dept", "sensitivity": "S1"},
		{"category": "ownership", "summary": "api key for alerting is abc", "content_ref": "cred:alerting", "scope": "dept", "sensitivity": "S1"},
		{"category": "credential", "summary": "service credential", "content_ref": "cred:svc", "scope": "dept", "sensitivity": "S1"},
	}
	for _, req := range outOfScope {
		body, code := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/semantic", aliceTok, req)
		mustStatus(t, 400, code, body, "out of scope semantic write")
		if asStr(body["code"]) != "ERR_CN_MEMORY_OUT_OF_SCOPE" {
			t.Fatalf("out of scope error code mismatch: %v", body)
		}
	}
	var memRaw strings.Builder
	_ = a.Store.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BMemories)).ForEach(func(k, v []byte) error {
			memRaw.Write(v)
			memRaw.WriteString("\n")
			return nil
		})
	})
	for _, bad := range []string{"ack ticket then close", "invoke alerting.ack_ticket", "api key for alerting", "service credential"} {
		if strings.Contains(memRaw.String(), bad) {
			t.Fatalf("out of scope content persisted: %q", bad)
		}
	}

	ruleRec, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/semantic", ownerTok, map[string]any{
		"category": "system_catalog", "summary": "Alerting system owner is sre-team",
		"content_ref": "system:alerting", "scope": "dept", "dept_id": "it-ops", "sensitivity": "S1",
		"admission": "rule", "rule_id": "rule-catalog-v1",
	})
	mustStatus(t, 200, status, ruleRec, "rule admitted semantic write")
	if asStr(ruleRec["status"]) != memory.StatusActive {
		t.Fatalf("rule admitted semantic memory must be active: %v", ruleRec)
	}

	ttlCand, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/semantic", aliceTok, map[string]any{
		"category": "terminology", "summary": "TTL term heartbeat interval",
		"content_ref": "term:heartbeat", "scope": "dept", "sensitivity": "S1",
	})
	mustStatus(t, 200, status, ttlCand, "create TTL semantic")
	ttlID := asStr(ttlCand["memory_id"])
	ttlReview, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/review", ownerTok, map[string]any{
		"memory_id": ttlID, "decision": "approve", "comment": "short ttl", "extend_ms": 250,
	})
	mustStatus(t, 200, status, ttlReview, "approve TTL semantic")
	time.Sleep(350 * time.Millisecond)
	expiredResp, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/memories?keyword=heartbeat+interval", aliceTok, nil)
	mustStatus(t, 200, status, expiredResp, "expired semantic should be excluded")
	if asInt(expiredResp["count"]) != 0 {
		t.Fatalf("expired semantic memory must not be retrievable before review: %v", expiredResp)
	}
	refreshed, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/review", ownerTok, map[string]any{
		"memory_id": ttlID, "decision": "refresh", "comment": "still valid", "extend_ms": 60_000,
	})
	mustStatus(t, 200, status, refreshed, "refresh expired semantic")
	if asStr(refreshed["status"]) != memory.StatusActive || asFloat(refreshed["valid_until"]) <= float64(ms08NowMs()) {
		t.Fatalf("refresh must extend validity: %v", refreshed)
	}
	refreshedResp, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/memories?keyword=heartbeat+interval", aliceTok, nil)
	mustStatus(t, 200, status, refreshedResp, "refreshed semantic retrievable")
	if asInt(refreshedResp["count"]) != 1 {
		t.Fatalf("refreshed semantic memory should be retrievable: %v", refreshedResp)
	}

	cleanupCand, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/semantic", aliceTok, map[string]any{
		"category": "terminology", "summary": "TTL term cleanup target",
		"content_ref": "term:cleanup", "scope": "dept", "sensitivity": "S1",
	})
	mustStatus(t, 200, status, cleanupCand, "create cleanup semantic")
	cleanupID := asStr(cleanupCand["memory_id"])
	cleanupReview, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/review", ownerTok, map[string]any{
		"memory_id": cleanupID, "decision": "approve", "comment": "short ttl", "extend_ms": 150,
	})
	mustStatus(t, 200, status, cleanupReview, "approve cleanup semantic")
	time.Sleep(220 * time.Millisecond)
	cleanStats, err := memory.Cleanup(a.Cfg, a.Store, a.Audit, ms08NowMs())
	if err != nil || cleanStats.SemanticArchived < 1 {
		t.Fatalf("semantic cleanup expected archived>=1: %+v err=%v", cleanStats, err)
	}
	archivedRec, err := a.Memory.Get(memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}, cleanupID)
	if err != nil || archivedRec.Status != memory.StatusArchived {
		t.Fatalf("expired semantic memory should be archived: %+v err=%v", archivedRec, err)
	}

	procBody, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/procedural", aliceTok, map[string]any{
		"ref": "flow-alert-close@1.0.0#sha256:" + strings.Repeat("ab", 32), "summary": "alert close flow ref",
		"scope": "dept", "sensitivity": "S1", "body": "step 1 call alerting.ack_ticket",
	})
	mustStatus(t, 400, status, procBody, "procedural body must be rejected")
	if asStr(procBody["code"]) != "ERR_CN_MEMORY_OUT_OF_SCOPE" {
		t.Fatalf("procedural body error code mismatch: %v", procBody)
	}
	procReq := "flow-alert-close@1.0.0#sha256:" + strings.Repeat("ab", 32)
	proc, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/procedural", aliceTok, map[string]any{
		"ref": procReq, "summary": "alert close flow ref", "scope": "dept", "sensitivity": "S1",
	})
	mustStatus(t, 200, status, proc, "create procedural reference")
	if asStr(proc["kind"]) != memory.KindProcedural || asStr(proc["content_ref"]) != procReq {
		t.Fatalf("procedural record must hold ref only: %v", proc)
	}
	procID := asStr(proc["memory_id"])
	_ = a.Store.View(func(tx *store.Tx) error {
		raw := tx.Bucket([]byte(store.BMemories)).Get([]byte(procID))
		m := map[string]any{}
		if err := json.Unmarshal(raw, &m); err != nil {
			return err
		}
		for _, forbidden := range []string{"body", "content", "procedure", "skill_md", "steps"} {
			if _, ok := m[forbidden]; ok {
				t.Fatalf("procedural memory must not store body field %q: %v", forbidden, m)
			}
		}
		if asStr(m["content_ref"]) != procReq {
			t.Fatalf("procedural content_ref mismatch: %v", m)
		}
		return nil
	})

	memBeforeFlow := countBucketKeys(t, a.Store, store.BMemories)
	flow, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/flows", ownerTok, map[string]any{
		"flow_id": "flow-x", "version": "1.0.0", "digest": "sha256:deadbeef",
		"source_url": "https://flows.example/flow-x",
	})
	mustStatus(t, 200, status, flow, "register flow package ref")
	if flow["registered"] != true || flow["persisted"] != false || flow["loaded_body"] != false {
		t.Fatalf("flow registration must be reference-only and non-persistent: %v", flow)
	}
	flowBad, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/flows", ownerTok, map[string]any{
		"flow_id": "flow-bad", "version": "1.0.0", "digest": "sha256:bad",
		"content": "step 1 call tool", "procedure": "{\"steps\":[]}",
	})
	mustStatus(t, 400, status, flowBad, "flow package inline body must be rejected")
	if asStr(flowBad["code"]) != "ERR_CN_MEMORY_OUT_OF_SCOPE" {
		t.Fatalf("flow inline body error code mismatch: %v", flowBad)
	}
	if countBucketKeys(t, a.Store, store.BMemories) != memBeforeFlow {
		t.Fatalf("flow registration must not persist into core memory store")
	}
	if a.Memory.Flows().Len() != 1 {
		t.Fatalf("flow registry should hold one in-memory reference, got %d", a.Memory.Flows().Len())
	}
	resolved, ok := a.Memory.Flows().Resolve("flow-x", "1.0.0")
	if !ok || resolved.Content != "" || resolved.Procedure != "" || resolved.SkillMD != "" {
		t.Fatalf("resolved flow ref must not carry body: %+v", resolved)
	}

	var mem1RawBefore []byte
	_ = a.Store.View(func(tx *store.Tx) error {
		mem1RawBefore = append([]byte(nil), tx.Bucket([]byte(store.BMemories)).Get([]byte(mem1))...)
		return nil
	})
	corrReq, status := restCall(t, base, nil, http.MethodPost, "/hub/v1/memories/correct", ownerTok, map[string]any{
		"memory_id": mem1, "summary": "P1 incident means priority one (corrected)",
		"source_task_id": "task-corr-source", "reason": "clarify definition",
	})
	mustStatus(t, 200, status, corrReq, "correct semantic memory")
	newID := asStr(corrReq["memory_id"])
	if newID == "" || newID == mem1 || asStr(corrReq["supersedes_id"]) != mem1 || asStr(corrReq["source_task_id"]) != "task-corr-source" || asStr(corrReq["source_ref"]) != "task:task-corr-source" {
		t.Fatalf("correction must append supersedes record with source task: %v", corrReq)
	}
	_ = a.Store.View(func(tx *store.Tx) error {
		raw := tx.Bucket([]byte(store.BMemories)).Get([]byte(mem1))
		if string(raw) != string(mem1RawBefore) {
			t.Fatalf("memory correction must not modify superseded record in place")
		}
		return nil
	})
	curList, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/memories?keyword=P1+incident", aliceTok, nil)
	mustStatus(t, 200, status, curList, "query after correction")
	if asInt(curList["count"]) != 1 || asStr(asMap(asSlice(curList["memories"])[0])["memory_id"]) != newID {
		t.Fatalf("retrieval must hide superseded record and return corrected one: %v", curList)
	}
	withOld, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/memories?keyword=P1+incident&include_superseded=true", aliceTok, nil)
	mustStatus(t, 200, status, withOld, "query include superseded")
	ids := map[string]bool{}
	for _, item := range asSlice(withOld["memories"]) {
		ids[asStr(asMap(item)["memory_id"])] = true
	}
	if !ids[mem1] || !ids[newID] {
		t.Fatalf("include_superseded must return both records: %v", ids)
	}
	corrEpis, status := restCall(t, base, nil, http.MethodGet, "/hub/v1/memories?kind=episodic&keyword=correction", aliceTok, nil)
	mustStatus(t, 200, status, corrEpis, "query correction episodic")
	foundCorrEp := false
	for _, item := range asSlice(corrEpis["memories"]) {
		m := asMap(item)
		refs := strings.Join(toStringList(m["refs"]), ",")
		if asStr(m["source_task_id"]) == "task-corr-source" && strings.Contains(refs, mem1) && strings.Contains(refs, newID) {
			foundCorrEp = true
		}
	}
	if !foundCorrEp {
		t.Fatalf("correction must create episodic record traceable to source task: %v", corrEpis)
	}
	auditRecs, _ := a.Audit.List(0)
	foundCorrAudit := false
	for _, rec := range auditRecs {
		if rec.EventType == audit.TypeMemory && rec.Decision == "corrected" && strings.Contains(rec.Detail, "supersedes="+mem1) && strings.Contains(rec.Detail, "source_task=task-corr-source") {
			foundCorrAudit = true
		}
	}
	if !foundCorrAudit {
		t.Fatalf("memory correction audit record missing")
	}
}

func TestMS08MemoryRetentionEpisodic(t *testing.T) {
	a, _, _ := startMS07App(t, func(cfg *config.Config) {
		cfg.Retention.MemoryEpisodicDays = 1
		cfg.Retention.MemorySemanticReviewDays = 90
	})
	a.Activities.Now = func() time.Time { return time.Now().Add(-48 * time.Hour) }
	task := &orchestration.TaskState{
		TaskID: "task-old-mem", RunID: "run-1", WorkflowID: "wf-task-old-mem", Status: orchestration.TaskRunning,
		TriggerID: "trg-old", PolicyVersion: "policy-v1", DeptID: "it-ops", Requester: "alice",
		MaxSensitivity: "S1", IntentSummary: "old task for retention",
		Steps:       []*orchestration.StepState{{StepID: "step-1", Index: 0, ToolName: "svc.read_item", Status: orchestration.StepSucceeded}},
		CreatedAtMs: time.Now().Add(-50 * 24 * time.Hour).UnixMilli(), UpdatedAtMs: time.Now().Add(-50 * 24 * time.Hour).UnixMilli(),
	}
	if err := a.State.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	if err := a.Activities.FinalizeTask(context.Background(), orchestration.FinalizeInput{TaskID: "task-old-mem"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Memory.Get(memory.Caller{Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S3"}, "epi-task-old-mem"); err != nil {
		t.Fatalf("episodic record should exist before retention: %v", err)
	}
	stats, err := retention.Cleanup(a.Cfg, a.Store, a.Audit, ms08NowMs())
	if err != nil {
		t.Fatal(err)
	}
	if stats.MemoriesArchived < 1 {
		t.Fatalf("retention must archive expired episodic memory: %+v", stats)
	}
	if _, err := a.Memory.Get(memory.Caller{Subject: "alice", DeptID: "it-ops", MaxSensitivity: "S3"}, "epi-task-old-mem"); err == nil {
		t.Fatalf("expired episodic memory should be removed from active store")
	}
	var archived map[string]any
	_ = a.Store.View(func(tx *store.Tx) error {
		raw := tx.Bucket([]byte(store.BArchive)).Get([]byte("memory:epi-task-old-mem"))
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &archived)
		}
		return nil
	})
	if asStr(archived["type"]) != "memory" || asStr(archived["memory_id"]) != "epi-task-old-mem" {
		t.Fatalf("expired episodic summary must be archived: %v", archived)
	}
}

func toStringList(v any) []string {
	out := []string{}
	for _, item := range asSlice(v) {
		out = append(out, asStr(item))
	}
	return out
}

func asFloat(v any) float64 {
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

func countBucketKeys(t *testing.T, st *store.Store, bucket string) int {
	t.Helper()
	n := 0
	_ = st.View(func(tx *store.Tx) error {
		n = tx.Bucket([]byte(bucket)).Stats().KeyN
		return nil
	})
	return n
}
