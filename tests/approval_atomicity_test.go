package tests

import (
	"sync"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/governance"
	"agentos/shared/sign"
)

func TestMS10ReworkApprovalAtomicCrossInstance(t *testing.T) {
	pair := ms10OpenGovPair(t, nil)
	for i := 0; i < 4; i++ {
		id, err := pair.a.CreateApproval("task-same", "run-1", "step-1", "tp-x", "requester", "it-ops", "p@v1", "trace-same", ms10ApprovalReq("tool-same", 1))
		if err != nil {
			t.Fatalf("create approval: %v", err)
		}
		start := make(chan struct{})
		errs := make(chan error, 2)
		finals := make(chan bool, 2)
		var wg sync.WaitGroup
		for _, g := range []*governance.Governance{pair.a, pair.b} {
			wg.Add(1)
			go func(g *governance.Governance) {
				defer wg.Done()
				<-start
				_, _, final, derr := g.DecideApprovalAs(id.ApprovalID, "approved", governance.ApproverIdentity{Subject: "approver-a", Roles: []string{"approver"}}, "ok")
				errs <- derr
				finals <- final
			}(g)
		}
		close(start)
		wg.Wait()
		close(errs)
		close(finals)
		success := 0
		var firstErr error
		for derr := range errs {
			if derr == nil {
				success++
			} else {
				firstErr = derr
			}
		}
		if success != 1 {
			t.Fatalf("iteration %d: same approver concurrent decisions success=%d want=1 firstErr=%v", i, success, firstErr)
		}
		finalCount := 0
		for f := range finals {
			if f {
				finalCount++
			}
		}
		if finalCount != 1 {
			t.Fatalf("iteration %d: final results=%d want=1", i, finalCount)
		}
		got, found, err := pair.a.GetApproval(id.ApprovalID)
		if err != nil || !found {
			t.Fatalf("get approval: found=%v err=%v", found, err)
		}
		if got.Status != governance.ApprovalApproved || len(got.Approvers) != 1 || len(got.Actions) != 1 || len(got.Credential) == 0 {
			t.Fatalf("approval state wrong after race: status=%s approvers=%v actions=%d credential=%d", got.Status, got.Approvers, len(got.Actions), len(got.Credential))
		}
		if n := ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "approved"); n != 1 {
			t.Fatalf("iteration %d: approved audit records=%d want=1", i, n)
		}
		if n := ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "partial_approved"); n != 0 {
			t.Fatalf("iteration %d: unexpected partial_approved audit records=%d", i, n)
		}
		cred, err := got.CredentialPB()
		if err != nil {
			t.Fatalf("decode credential: %v", err)
		}
		if err := sign.VerifyApprovalCredential(pair.kp.Public, cred); err != nil {
			t.Fatalf("credential signature invalid: %v", err)
		}
	}

	for i := 0; i < 4; i++ {
		id, err := pair.a.CreateApproval("task-two", "run-1", "step-1", "tp-x", "requester", "it-ops", "p@v1", "trace-two", ms10ApprovalReq("tool-two", 2))
		if err != nil {
			t.Fatalf("create two-approver request: %v", err)
		}
		start := make(chan struct{})
		type result struct {
			final bool
			err   error
		}
		out := make(chan result, 2)
		go func() {
			<-start
			_, _, final, derr := pair.a.DecideApprovalAs(id.ApprovalID, "approved", governance.ApproverIdentity{Subject: "approver-a", Roles: []string{"approver"}}, "ok")
			out <- result{final: final, err: derr}
		}()
		go func() {
			<-start
			_, _, final, derr := pair.b.DecideApprovalAs(id.ApprovalID, "approved", governance.ApproverIdentity{Subject: "approver-b", Roles: []string{"approver"}}, "ok")
			out <- result{final: final, err: derr}
		}()
		close(start)
		success := 0
		finalCount := 0
		var lastErr error
		for j := 0; j < 2; j++ {
			r := <-out
			if r.err == nil {
				success++
				if r.final {
					finalCount++
				}
			} else {
				lastErr = r.err
			}
		}
		if success != 2 || finalCount != 1 {
			t.Fatalf("iteration %d: two approvers success=%d final=%d want 2/1 err=%v", i, success, finalCount, lastErr)
		}
		got, found, err := pair.b.GetApproval(id.ApprovalID)
		if err != nil || !found {
			t.Fatalf("get two-approver approval: found=%v err=%v", found, err)
		}
		if got.Status != governance.ApprovalApproved || len(got.Approvers) != 2 || len(got.Actions) != 2 || len(got.Credential) == 0 {
			t.Fatalf("two-approver state wrong: status=%s approvers=%v actions=%d credential=%d", got.Status, got.Approvers, len(got.Actions), len(got.Credential))
		}
		seen := map[string]bool{}
		for _, a := range got.Approvers {
			seen[a] = true
		}
		if !seen["approver-a"] || !seen["approver-b"] {
			t.Fatalf("two-approver record lost an approver: %v", got.Approvers)
		}
		if n := ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "approved"); n != 1 {
			t.Fatalf("iteration %d: approved audit=%d want=1", i, n)
		}
		if n := ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "partial_approved"); n != 1 {
			t.Fatalf("iteration %d: partial_approved audit=%d want=1", i, n)
		}
	}

	for i := 0; i < 4; i++ {
		taskID := "task-cancel-race-" + time.Now().Format("150405.000000")
		id, err := pair.a.CreateApproval(taskID, "run-1", "step-1", "tp-x", "requester", "it-ops", "p@v1", "trace-cancel", ms10ApprovalReq("tool-cancel", 1))
		if err != nil {
			t.Fatalf("create cancel-race approval: %v", err)
		}
		start := make(chan struct{})
		decErr := make(chan error, 1)
		canceled := make(chan int, 1)
		cancelErr := make(chan error, 1)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, _, _, derr := pair.a.DecideApprovalAs(id.ApprovalID, "approved", governance.ApproverIdentity{Subject: "approver-a", Roles: []string{"approver"}}, "ok")
			decErr <- derr
		}()
		go func() {
			defer wg.Done()
			<-start
			n, cerr := pair.b.CancelOpenApprovalsForTask(taskID, "user canceled")
			canceled <- n
			cancelErr <- cerr
		}()
		close(start)
		wg.Wait()
		de := <-decErr
		ce := <-cancelErr
		n := <-canceled
		if ce != nil {
			t.Fatalf("cancel error: %v", ce)
		}
		approveWon := de == nil && n == 0
		cancelWon := de != nil && n == 1
		if approveWon == cancelWon {
			t.Fatalf("iteration %d: approve/cancel both won or both lost: decideErr=%v canceled=%d", i, de, n)
		}
		got, found, err := pair.a.GetApproval(id.ApprovalID)
		if err != nil || !found {
			t.Fatalf("get cancel-race approval: found=%v err=%v", found, err)
		}
		if approveWon {
			if got.Status != governance.ApprovalApproved || ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "approved") != 1 || ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "canceled") != 0 {
				t.Fatalf("approve winner state mismatch: status=%s", got.Status)
			}
		} else {
			if got.Status != governance.ApprovalCanceled || len(got.Credential) != 0 || ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "approved") != 0 || ms10AuditDecisionCount(t, pair.auA, id.ApprovalID, "canceled") != 1 {
				t.Fatalf("cancel winner state mismatch: status=%s credential=%d", got.Status, len(got.Credential))
			}
		}
	}

	expPair := ms10OpenGovPair(t, func(cfg *config.Config) {
		cfg.Approvers.ApprovalTTLMs = 1
	})
	expRec, err := expPair.a.CreateApproval("task-exp", "run-1", "step-1", "tp-x", "requester", "it-ops", "p@v1", "trace-exp", ms10ApprovalReq("tool-exp", 1))
	if err != nil {
		t.Fatalf("create expiring approval: %v", err)
	}
	waitUntil(t, 2*time.Second, "approval ttl elapsed", func() bool {
		return time.Now().UnixMilli() > expRec.ExpiresAtMs
	})
	_, _, _, e1 := expPair.a.DecideApprovalAs(expRec.ApprovalID, "approved", governance.ApproverIdentity{Subject: "approver-a", Roles: []string{"approver"}}, "ok")
	_, _, _, e2 := expPair.b.DecideApprovalAs(expRec.ApprovalID, "approved", governance.ApproverIdentity{Subject: "approver-b", Roles: []string{"approver"}}, "ok")
	if e1 == nil || e2 == nil {
		t.Fatalf("expired approval decisions must fail: e1=%v e2=%v", e1, e2)
	}
	gotExp, found, err := expPair.b.GetApproval(expRec.ApprovalID)
	if err != nil || !found {
		t.Fatalf("get expired approval: found=%v err=%v", found, err)
	}
	if gotExp.Status != governance.ApprovalExpired || len(gotExp.Credential) != 0 || len(gotExp.Approvers) != 0 {
		t.Fatalf("expired approval state mismatch: status=%s cred=%d approvers=%v", gotExp.Status, len(gotExp.Credential), gotExp.Approvers)
	}
	if n := ms10AuditDecisionCount(t, expPair.auA, expRec.ApprovalID, "approved"); n != 0 {
		t.Fatalf("expired approval produced approved audit=%d", n)
	}
}
