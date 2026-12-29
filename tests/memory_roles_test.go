package tests

import (
	"context"
	"errors"
	"testing"

	"agentos/core/hub"
	"agentos/core/memory"
)

func TestMS08R3MemoryRoleAndRejectedReactivation(t *testing.T) {
	e := newReworkEnv(t)
	owner := memory.Caller{Subject: "owner", DeptID: "it-ops", Roles: []string{"domain_owner"}, MaxSensitivity: "S3"}
	alice := memory.Caller{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"}
	cand, err := e.mem.AddSemantic(owner, memory.SemanticInput{
		Category: memory.CategoryTerminology, Summary: "R3_REVIEW_CANDIDATE", ContentRef: "term:r3-cand",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.Review(alice, memory.ReviewInput{MemoryID: cand.MemoryID, Decision: "approve"}); !errors.Is(err, memory.ErrForbidden) {
		t.Fatalf("same-dept requester review must be forbidden, got %v", err)
	}
	svc := reworkHubService(e)
	aliceIdent := hub.Identity{Subject: "alice", DeptID: "it-ops", Roles: []string{"requester"}, MaxSensitivity: "S1"}
	if _, herr := svc.ReviewMemory(context.Background(), aliceIdent, hub.MemoryReviewRequest{MemoryID: cand.MemoryID, Decision: "approve"}); herr == nil || herr.Code != hub.CodeMemoryForbidden {
		t.Fatalf("hub same-dept requester review must return 403 memory forbidden, got %+v", herr)
	}
	rejected, err := e.mem.Review(owner, memory.ReviewInput{MemoryID: cand.MemoryID, Decision: "reject", Comment: "duplicate"})
	if err != nil || rejected.Status != memory.StatusRejected {
		t.Fatalf("owner reject candidate failed: %+v err=%v", rejected, err)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: cand.MemoryID, Summary: "R3_REJECTED_REACTIVATE"}); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("correct must not reactivate rejected memory, got %v", err)
	}
	active, err := e.mem.AddSemantic(owner, memory.SemanticInput{
		Category: memory.CategoryTerminology, Summary: "R3_ACTIVE_TERM", ContentRef: "term:r3-active",
		Scope: memory.ScopeDept, DeptID: "it-ops", Sensitivity: "S1", Admission: "rule", RuleID: "rule-r3-active",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.Correct(alice, memory.CorrectInput{MemoryID: active.MemoryID, Summary: "R3_ACTIVE_HIJACK"}); !errors.Is(err, memory.ErrForbidden) {
		t.Fatalf("same-dept requester correct must be forbidden, got %v", err)
	}
	if _, herr := svc.CorrectMemory(context.Background(), aliceIdent, hub.MemoryCorrectRequest{MemoryID: active.MemoryID, Summary: "R3_ACTIVE_HIJACK"}); herr == nil || herr.Code != hub.CodeMemoryForbidden {
		t.Fatalf("hub same-dept requester correct must return 403 memory forbidden, got %+v", herr)
	}
	if _, err := e.mem.Correct(owner, memory.CorrectInput{MemoryID: active.MemoryID, Summary: "R3_ACTIVE_TERM_UPDATED"}); err != nil {
		t.Fatalf("domain owner correct must succeed: %v", err)
	}
	personal, err := e.mem.AddSemantic(alice, memory.SemanticInput{
		Category: memory.CategoryTerminology, Summary: "R3_PERSONAL_CANDIDATE", ContentRef: "term:r3-personal",
		Scope: memory.ScopePersonal, Sensitivity: "S1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.mem.Review(alice, memory.ReviewInput{MemoryID: personal.MemoryID, Decision: "approve"}); err != nil {
		t.Fatalf("personal owner should still review personal memory: %v", err)
	}
}
