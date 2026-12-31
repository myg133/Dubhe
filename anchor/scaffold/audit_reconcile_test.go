package scaffold

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"agentos/core/audit"
	"agentos/shared/sign"
)

func TestGeneratedAnchorAuditReconcilesWithCore(t *testing.T) {
	opts := validBlankOpts(t)
	res, err := New(opts)
	if err != nil {
		t.Fatalf("generate anchor failed: %+v", err)
	}
	dump := filepath.Join(t.TempDir(), "anchor-audit-export.json")
	cmd := exec.Command("go", "test", "./internal/anchor", "-run", "TestAuditReconcileDump", "-count=1")
	cmd.Dir = res.Dir
	cmd.Env = append(os.Environ(), "AGENTOS_AUDIT_RECORD_DUMP="+dump)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		t.Fatalf("generated audit dump failed: %v\n%s", runErr, string(out))
	}
	raw, rerr := os.ReadFile(dump)
	if rerr != nil {
		t.Fatal(rerr)
	}
	export, perr := audit.ParseAnchorAuditExport(raw)
	if perr != nil {
		t.Fatal(perr)
	}
	chain := audit.VerifyAnchorAuditRecords(export.Records)
	if !export.OK || !chain.Valid || chain.HeadHash != export.Chain.HeadHash {
		t.Fatalf("generated anchor audit chain invalid: %+v chain=%+v", export, chain)
	}
	var toolRec *audit.AnchorAuditRecord
	for i := range export.Records {
		if export.Records[i].EventType == "tool_call" {
			toolRec = &export.Records[i]
		}
	}
	if toolRec == nil || toolRec.Reason != "local_estop" || toolRec.Decision != "denied" {
		t.Fatalf("expected local_estop audit record, got %+v", export.Records)
	}
	wantArgs, derr := sign.DigestValue(map[string]any{"order_id": "A-1"})
	if derr != nil {
		t.Fatal(derr)
	}
	if toolRec.ArgsDigest != wantArgs {
		t.Fatalf("anchor args digest does not match core sign.DigestValue: %s != %s", toolRec.ArgsDigest, wantArgs)
	}
	core := []audit.Record{{
		EventType: audit.TypeReceipt, TouchpointID: export.AnchorID, ReceiptID: "rcpt-anchor-test",
		Decision: "allowed", ArgsDigest: wantArgs,
		Detail:      "outcome=failed side_effect=false idempotent_replay=false reason=tool_error: local_estop",
		TimestampMs: toolRec.TimestampMs + 5,
	}}
	report := audit.ReconcileAnchorAudit(core, export, audit.AnchorReconcileOptions{})
	if !report.OK || !report.ChainValid || report.Matched != 1 || report.CoreOnlyReceiptID != nil && len(report.CoreOnlyReceiptID) != 0 {
		t.Fatalf("generated anchor audit failed reconcile with core: %+v", report)
	}
}
