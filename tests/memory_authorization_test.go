package tests

import (
	"errors"
	"strings"
	"testing"

	"agentos/core/memory"
)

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
