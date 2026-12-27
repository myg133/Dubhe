package governance

import (
	"strings"
	"testing"
	"time"

	"agentos/core/config"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func TestR05ApproverLevelDefaultEquivalence(t *testing.T) {
	g, cfg, _ := newTestGovernance(t)
	rec, err := g.CreateApproval("task-d", "run-1", "step-1", "tp-1", "requester", "it-ops", "p@v1", "trace-d", &ApprovalRequirement{
		ToolName: "svc.write", ArgsDigest: "sha256:d", IdempotencyKey: "idem-d",
		SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "d", Rollback: "revert",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.ExpiresAtMs-rec.CreatedAtMs != cfg.Approvers.ApprovalTTLMs {
		t.Fatalf("default ttl changed: %d want %d", rec.ExpiresAtMs-rec.CreatedAtMs, cfg.Approvers.ApprovalTTLMs)
	}
	if _, _, _, err := g.DecideApprovalAs(rec.ApprovalID, "approved", ApproverIdentity{Subject: "stranger"}, ""); err == nil || !strings.Contains(err.Error(), "not in the allowed") {
		t.Fatalf("stranger must be rejected: %v", err)
	}
	if _, _, _, err := g.DecideApprovalAs(rec.ApprovalID, "approved", ApproverIdentity{Subject: "requester"}, ""); err == nil || !strings.Contains(err.Error(), "cannot approve") {
		t.Fatalf("self approval must be rejected: %v", err)
	}
	out, _, final, err := g.DecideApprovalAs(rec.ApprovalID, "approved", ApproverIdentity{Subject: "approver-a"}, "")
	if err != nil || !final || out.Status != ApprovalApproved {
		t.Fatalf("base allowed approver failed: out=%+v final=%v err=%v", out, final, err)
	}
	if g.ApproverEligible(ApproverIdentity{Subject: "stranger"}) {
		t.Fatal("stranger must not be eligible")
	}
	if !g.ApproverEligible(ApproverIdentity{Subject: "approver-a"}) {
		t.Fatal("base allowed approver must remain eligible")
	}
	if !g.ApproverEligible(ApproverIdentity{Subject: "bob", Roles: []string{"approver"}}) {
		t.Fatal("base approver role must remain eligible")
	}
}

func TestR05ApproverLevelMatrixAndIrreversibleDual(t *testing.T) {
	g, cfg, _ := newTestGovernance(t)
	cfg.Approvers.Allowed = []string{"base-approver"}
	cfg.Approvers.Roles = []string{"approver"}
	cfg.Approvers.Levels = []config.ApproverLevel{
		{ID: "dept-fin", DeptID: "finance", Allowed: []string{"fin-approver", "alice"}},
		{ID: "domain-pay", TouchpointID: "tp-pay", Roles: []string{"pay_approver"}},
		{ID: "tool-close", Tool: "svc.close", Allowed: []string{"tool-approver"}},
		{ID: "risk-irrev", Risk: "irreversible_write", Allowed: []string{"risk-a", "risk-b"}},
	}
	mk := func(tool, tp, dept, requester, risk, se string, required int) *ApprovalRecord {
		t.Helper()
		rec, err := g.CreateApproval("task-"+tool+"-"+dept, "run-1", "step-1", tp, requester, dept, "p@v1", "trace-l", &ApprovalRequirement{
			ToolName: tool, ArgsDigest: "sha256:" + tool + ":" + dept + ":" + se, IdempotencyKey: "idem-" + tool + "-" + dept + "-" + se,
			SideEffect: se, RequiredApprovals: required, Risk: risk, Summary: "level test", Rollback: "revert",
		})
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	deptRec := mk("svc.write", "tp-1", "finance", "alice", "reversible_write", "REVERSIBLE_WRITE", 1)
	out, _, final, err := g.DecideApprovalAs(deptRec.ApprovalID, "approved", ApproverIdentity{Subject: "fin-approver", DeptID: "finance"}, "")
	if err != nil || !final || out.Status != ApprovalApproved {
		t.Fatalf("dept level approver failed: out=%+v final=%v err=%v", out, final, err)
	}
	selfRec := mk("svc.write", "tp-1", "finance", "alice", "reversible_write", "REVERSIBLE_WRITE", 1)
	if _, _, _, err := g.DecideApprovalAs(selfRec.ApprovalID, "approved", ApproverIdentity{Subject: "alice", DeptID: "finance"}, ""); err == nil || !strings.Contains(err.Error(), "cannot approve") {
		t.Fatalf("level allowed must not bypass self approval ban: %v", err)
	}
	outsideRec := mk("svc.write", "tp-1", "it-ops", "alice", "reversible_write", "REVERSIBLE_WRITE", 1)
	if _, _, _, err := g.DecideApprovalAs(outsideRec.ApprovalID, "approved", ApproverIdentity{Subject: "fin-approver", DeptID: "finance"}, ""); err == nil || !strings.Contains(err.Error(), "not in the allowed") {
		t.Fatalf("dept level must not match other dept: %v", err)
	}
	if out, _, final, err := g.DecideApprovalAs(outsideRec.ApprovalID, "approved", ApproverIdentity{Subject: "base-approver"}, ""); err != nil || !final || out.Status != ApprovalApproved {
		t.Fatalf("base allowed must stay effective with levels configured: %v", err)
	}
	roleRec := mk("svc.write", "tp-1", "finance", "alice", "reversible_write", "REVERSIBLE_WRITE", 1)
	if out, _, final, err := g.DecideApprovalAs(roleRec.ApprovalID, "approved", ApproverIdentity{Subject: "bob", Roles: []string{"approver"}}, ""); err != nil || !final || out.Status != ApprovalApproved {
		t.Fatalf("base approver role must stay effective with levels configured: %v", err)
	}
	domainRec := mk("svc.write", "tp-pay", "it-ops", "alice", "reversible_write", "REVERSIBLE_WRITE", 1)
	if _, _, _, err := g.DecideApprovalAs(domainRec.ApprovalID, "approved", ApproverIdentity{Subject: "dave", Roles: []string{"viewer"}}, ""); err == nil || !strings.Contains(err.Error(), "not in the allowed") {
		t.Fatalf("unmatched identity must be rejected: %v", err)
	}
	if out, _, final, err := g.DecideApprovalAs(domainRec.ApprovalID, "approved", ApproverIdentity{Subject: "payuser", Roles: []string{"pay_approver"}}, ""); err != nil || !final || out.Status != ApprovalApproved {
		t.Fatalf("domain level role approver failed: out=%+v final=%v err=%v", out, final, err)
	}
	toolRec := mk("svc.close", "tp-1", "it-ops", "alice", "reversible_write", "REVERSIBLE_WRITE", 1)
	if out, _, final, err := g.DecideApprovalAs(toolRec.ApprovalID, "approved", ApproverIdentity{Subject: "tool-approver"}, ""); err != nil || !final || out.Status != ApprovalApproved {
		t.Fatalf("tool level approver failed: out=%+v final=%v err=%v", out, final, err)
	}
	riskRec := mk("svc.write", "tp-1", "it-ops", "alice", "irreversible_write", "IRREVERSIBLE_WRITE", 2)
	out1, _, final1, err := g.DecideApprovalAs(riskRec.ApprovalID, "approved", ApproverIdentity{Subject: "risk-a"}, "")
	if err != nil || final1 || out1.Status != ApprovalPending || len(out1.Approvers) != 1 {
		t.Fatalf("first irreversible approver must stay partial: out=%+v final=%v err=%v", out1, final1, err)
	}
	if _, _, _, err := g.DecideApprovalAs(riskRec.ApprovalID, "rejected", ApproverIdentity{Subject: "risk-b"}, "   "); err == nil || !strings.Contains(err.Error(), "rejection reason is required") {
		t.Fatalf("blank rejection comment must be rejected: %v", err)
	}
	if _, _, _, err := g.DecideApprovalAs(riskRec.ApprovalID, "approved", ApproverIdentity{Subject: "risk-a"}, ""); err == nil || !strings.Contains(err.Error(), "already approved") {
		t.Fatalf("duplicate approver must be rejected: %v", err)
	}
	out2, _, final2, err := g.DecideApprovalAs(riskRec.ApprovalID, "approved", ApproverIdentity{Subject: "risk-b"}, "")
	if err != nil || !final2 || out2.Status != ApprovalApproved || len(out2.Approvers) != 2 {
		t.Fatalf("second distinct approver must finalize irreversible: out=%+v final=%v err=%v", out2, final2, err)
	}
	elig := g.ApproverEligible(ApproverIdentity{Subject: "fin-approver", DeptID: "finance"})
	if !elig || !g.ApproverEligible(ApproverIdentity{Subject: "payuser", Roles: []string{"pay_approver"}}) || g.ApproverEligible(ApproverIdentity{Subject: "fin-approver", DeptID: "it-ops"}) || g.ApproverEligible(ApproverIdentity{Subject: "stranger"}) {
		t.Fatal("ApproverEligible level evaluation mismatch")
	}
}

func TestR05ApprovalSLADefaultAndOverride(t *testing.T) {
	g, cfg, _ := newTestGovernance(t)
	base := time.UnixMilli(1730000000000)
	g.SetClock(func() time.Time { return base })
	if got := g.ApprovalTimeout(); got != time.Duration(cfg.Approvers.ApprovalTTLMs)*time.Millisecond {
		t.Fatalf("default approval timeout changed: %v", got)
	}
	req := func(suffix string) *ApprovalRequirement {
		return &ApprovalRequirement{
			ToolName: "svc.write", ArgsDigest: "sha256:" + suffix, IdempotencyKey: "idem-" + suffix,
			SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "sla test", Rollback: "revert",
		}
	}
	rec, err := g.CreateApproval("task-sla-0", "run-1", "step-1", "tp-1", "requester", "it-ops", "p@v1", "trace-0", req("0"))
	if err != nil {
		t.Fatal(err)
	}
	if rec.ExpiresAtMs != base.UnixMilli()+cfg.Approvers.ApprovalTTLMs {
		t.Fatalf("default expires_at_ms=%d want %d", rec.ExpiresAtMs, base.UnixMilli()+cfg.Approvers.ApprovalTTLMs)
	}
	cfg.Approval.SLAMs = 45000
	cfg.Approval.RemindBeforeMs = 5000
	if got := g.ApprovalTimeout(); got != 45*time.Second {
		t.Fatalf("sla approval timeout=%v want 45s", got)
	}
	rec2, err := g.CreateApproval("task-sla-1", "run-1", "step-1", "tp-1", "requester", "it-ops", "p@v1", "trace-1", req("1"))
	if err != nil {
		t.Fatal(err)
	}
	if rec2.ExpiresAtMs-rec2.CreatedAtMs != 45000 || rec2.ExpiresAtMs != base.UnixMilli()+45000 {
		t.Fatalf("sla expiry mismatch: created=%d expires=%d", rec2.CreatedAtMs, rec2.ExpiresAtMs)
	}
	pep := &pb.ApprovalRequest{ApprovalId: "apr-pep-sla", TaskId: "task-pep", ToolName: "svc.write", ArgsDigest: "sha256:pep", IdempotencyKey: "idem-pep", Risk: "reversible_write"}
	rec3, err := g.CreateApprovalFromPEPForTrigger("tp-1", pep, "requester", "it-ops", "pep.v1", "trace-pep", "")
	if err != nil {
		t.Fatal(err)
	}
	if rec3.ExpiresAtMs != base.UnixMilli()+45000 {
		t.Fatalf("pep fallback sla expiry=%d want %d", rec3.ExpiresAtMs, base.UnixMilli()+45000)
	}
	explicit := &pb.ApprovalRequest{ApprovalId: "apr-pep-explicit", TaskId: "task-pep", ToolName: "svc.write", ArgsDigest: "sha256:pep2", IdempotencyKey: "idem-pep2", Risk: "reversible_write", ExpiresAtMs: base.UnixMilli() + 12345}
	rec4, err := g.CreateApprovalFromPEPForTrigger("tp-1", explicit, "requester", "it-ops", "pep.v1", "trace-pep2", "")
	if err != nil {
		t.Fatal(err)
	}
	if rec4.ExpiresAtMs != base.UnixMilli()+12345 {
		t.Fatalf("explicit expires_at_ms must be preserved: %d", rec4.ExpiresAtMs)
	}
}

func TestR05ApprovalCreatedHookIdempotent(t *testing.T) {
	g, _, _ := newTestGovernance(t)
	var got []string
	g.SetApprovalCreatedHook(func(rec *ApprovalRecord) {
		got = append(got, rec.ApprovalID)
	})
	rec, err := g.CreateApproval("task-hook-1", "run-1", "step-1", "tp-1", "requester", "it-ops", "p@v1", "trace-h1", &ApprovalRequirement{
		ToolName: "svc.write", ArgsDigest: "sha256:h1", IdempotencyKey: "idem-h1", SideEffect: "REVERSIBLE_WRITE", RequiredApprovals: 1, Risk: "reversible_write", Summary: "hook", Rollback: "revert",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != rec.ApprovalID {
		t.Fatalf("created hook not fired exactly once: %v", got)
	}
	pep := &pb.ApprovalRequest{ApprovalId: "apr-hook-pep", TaskId: "task-hook-2", ToolName: "svc.write", ArgsDigest: "sha256:h2", IdempotencyKey: "idem-h2", Risk: "reversible_write"}
	rec2, err := g.CreateApprovalFromPEPForTrigger("tp-1", pep, "requester", "it-ops", "p@v1", "trace-h2", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1] != rec2.ApprovalID {
		t.Fatalf("pep created hook not fired: %v", got)
	}
	rec3, err := g.CreateApprovalFromPEPForTrigger("tp-1", pep, "requester", "it-ops", "p@v1", "trace-h2", "")
	if err != nil || rec3.ApprovalID != rec2.ApprovalID {
		t.Fatalf("pep idempotent create failed: %v %+v", err, rec3)
	}
	if len(got) != 2 {
		t.Fatalf("idempotent pep create must not refire hook: %v", got)
	}
}
