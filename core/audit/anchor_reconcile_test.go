package audit

import (
	"encoding/json"
	"testing"

	"agentos/shared/sign"
)

func buildAnchorRecords(t *testing.T, specs []AnchorAuditRecord) []AnchorAuditRecord {
	t.Helper()
	prev := "genesis"
	out := make([]AnchorAuditRecord, 0, len(specs))
	for i, rec := range specs {
		rec.Component = "anchor-mcp"
		rec.AnchorID = "erp-anchor"
		rec.System = "erp"
		rec.Seq = uint64(i + 1)
		rec.AuditID = "aud-" + string(rune('0'+i+1))
		rec.PrevHash = prev
		h, err := AnchorAuditRecordHash(prev, rec)
		if err != nil {
			t.Fatal(err)
		}
		rec.RecordHash = h
		prev = h
		out = append(out, rec)
	}
	return out
}

func TestAnchorAuditChainAndReconcile(t *testing.T) {
	args := map[string]any{"order_id": "A-1"}
	argsDigest, err := sign.DigestValue(args)
	if err != nil {
		t.Fatal(err)
	}
	result := map[string]any{"rows": 1, "status": "ok"}
	resultDigest, err := sign.DigestValue(result)
	if err != nil {
		t.Fatal(err)
	}
	deniedArgs, _ := sign.DigestValue(map[string]any{"id": "bad"})
	recs := buildAnchorRecords(t, []AnchorAuditRecord{
		{TimestampMs: 1000, EventType: "anchor_init", Tool: "anchor.init", Decision: "allowed", Outcome: "started"},
		{TimestampMs: 1050, EventType: "tool_call", Tool: "erp.order_lookup", Decision: "pending", Outcome: "started", ArgsDigest: argsDigest},
		{TimestampMs: 1100, EventType: "tool_call", Tool: "erp.order_lookup", Decision: "allowed", Outcome: "succeeded", ArgsDigest: argsDigest, ResultDigest: resultDigest},
		{TimestampMs: 1200, EventType: "tool_call", Tool: "erp.order_update", Decision: "denied", Outcome: "denied", Reason: "out_of_territory", ArgsDigest: deniedArgs},
	})
	export, err := AnchorExportFromRecords(recs)
	if err != nil {
		t.Fatal(err)
	}
	core := []Record{
		{EventType: TypeReceipt, TouchpointID: "erp-anchor", ReceiptID: "rcpt-1", Decision: "allowed", ArgsDigest: argsDigest, ResultDigest: resultDigest, Detail: "outcome=succeeded side_effect=true idempotent_replay=false reason=", TimestampMs: 1150},
		{EventType: TypeReceipt, TouchpointID: "erp-anchor", ReceiptID: "rcpt-2", Decision: "allowed", ArgsDigest: deniedArgs, Detail: "outcome=failed side_effect=false idempotent_replay=false reason=tool_error: out_of_territory", TimestampMs: 1250},
		{EventType: TypeReceipt, TouchpointID: "erp-anchor", ReceiptID: "rcpt-pep", Decision: "denied", ArgsDigest: argsDigest, Detail: "outcome=denied side_effect=false idempotent_replay=false reason=permission_denied", TimestampMs: 1300},
		{EventType: TypeCommand, TouchpointID: "erp-anchor", Decision: "dispatched", ArgsDigest: argsDigest, Detail: "tool=erp.order_lookup", TimestampMs: 1050},
	}
	report := ReconcileAnchorAudit(core, export, AnchorReconcileOptions{MaxSkewMs: 60000})
	if !report.OK || !report.ChainValid || report.Matched != 2 || report.LocalCount != 2 || report.CoreReceiptCount != 2 {
		t.Fatalf("unexpected reconcile report: %+v", report)
	}
	if len(report.LocalOnlySeqs) != 0 || len(report.CoreOnlyReceiptID) != 0 {
		t.Fatalf("unexpected unmatched entries: %+v", report)
	}
}

func TestAnchorAuditReconcileDetectsTamperMissingAndExtra(t *testing.T) {
	args := map[string]any{"x": 1}
	argsDigest, _ := sign.DigestValue(args)
	resultDigest, _ := sign.DigestValue(map[string]any{"ok": true})
	recs := buildAnchorRecords(t, []AnchorAuditRecord{
		{TimestampMs: 2000, EventType: "tool_call", Tool: "sys.read", Decision: "allowed", Outcome: "succeeded", ArgsDigest: argsDigest, ResultDigest: resultDigest},
	})
	export, err := AnchorExportFromRecords(recs)
	if err != nil {
		t.Fatal(err)
	}
	core := []Record{{EventType: TypeReceipt, TouchpointID: "erp-anchor", ReceiptID: "rcpt-ok", Decision: "allowed", ArgsDigest: argsDigest, ResultDigest: resultDigest, Detail: "outcome=succeeded reason=", TimestampMs: 2100}}
	report := ReconcileAnchorAudit(core, export, AnchorReconcileOptions{})
	if !report.OK {
		t.Fatalf("expected clean match: %+v", report)
	}
	missing := ReconcileAnchorAudit(nil, export, AnchorReconcileOptions{})
	if missing.OK || len(missing.LocalOnlySeqs) != 1 || missing.LocalOnlySeqs[0] != 1 {
		t.Fatalf("missing core receipts must be reported: %+v", missing)
	}
	extraDigest, _ := sign.DigestValue(map[string]any{"x": 2})
	extra := append(append([]Record{}, core...), Record{EventType: TypeReceipt, TouchpointID: "erp-anchor", ReceiptID: "rcpt-extra", Decision: "allowed", ArgsDigest: extraDigest, ResultDigest: resultDigest, Detail: "outcome=succeeded reason=", TimestampMs: 2100})
	reportExtra := ReconcileAnchorAudit(extra, export, AnchorReconcileOptions{})
	if reportExtra.OK || len(reportExtra.CoreOnlyReceiptID) != 1 || reportExtra.CoreOnlyReceiptID[0] != "rcpt-extra" {
		t.Fatalf("extra core receipt must be reported: %+v", reportExtra)
	}
	tampered := append([]AnchorAuditRecord{}, recs...)
	tampered[0].Decision = "denied"
	tamperedExport := export
	tamperedExport.Records = tampered
	reportTamper := ReconcileAnchorAudit(core, tamperedExport, AnchorReconcileOptions{})
	if reportTamper.OK || reportTamper.ChainValid {
		t.Fatalf("tampered local audit must fail chain validation: %+v", reportTamper)
	}
	raw, _ := json.Marshal(export)
	parsed, err := ParseAnchorAuditExport(raw)
	if err != nil || !parsed.OK || parsed.Count != 1 {
		t.Fatalf("parse export failed: %+v %v", parsed, err)
	}
}

func TestAnchorAuditJSONLParse(t *testing.T) {
	recs := buildAnchorRecords(t, []AnchorAuditRecord{
		{TimestampMs: 3000, EventType: "anchor_init", Tool: "anchor.init", Decision: "allowed", Outcome: "started"},
	})
	raw := []byte{}
	for _, rec := range recs {
		line, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, line...)
		raw = append(raw, '\n')
	}
	parsed, err := ParseAnchorAuditJSONL(raw)
	if err != nil || len(parsed) != 1 || parsed[0].Seq != 1 {
		t.Fatalf("parse jsonl failed: %+v %v", parsed, err)
	}
	if _, err := ParseAnchorAuditJSONL([]byte(`{"seq":1} trailing`)); err == nil {
		t.Fatalf("trailing bytes must be rejected")
	}
	if _, err := ParseAnchorAuditExport([]byte(`{"ok":true} trailing`)); err == nil {
		t.Fatalf("trailing bytes in export must be rejected")
	}
	parsedExport, err := ParseAnchorAuditExport([]byte(`{"ok":true,"unknown_field":1,"future":{"nested":true}}`))
	if err != nil || !parsedExport.OK {
		t.Fatalf("unknown fields in export must be tolerated: %+v %v", parsedExport, err)
	}
}

func TestAnchorAuditFailureReasonsCountAsInvoked(t *testing.T) {
	records := []Record{
		{EventType: TypeReceipt, TouchpointID: "erp-anchor", ReceiptID: "rcpt-pre", Detail: "outcome=failed side_effect=false idempotent_replay=false reason=local_audit_failed", TimestampMs: 1500},
		{EventType: TypeReceipt, TouchpointID: "erp-anchor", ReceiptID: "rcpt-post", Detail: "outcome=failed side_effect=true idempotent_replay=false reason=local_audit_failed_after_exec", TimestampMs: 1600},
	}
	entries := anchorCoreReceiptEntries(records, "erp-anchor")
	if len(entries) != 2 {
		t.Fatalf("audit failure reasons must count as invoked: %+v", entries)
	}
	if entries[0].outcome != "failed" || entries[1].outcome != "failed" {
		t.Fatalf("audit failure entry outcome unexpected: %+v", entries)
	}
}

func TestAnchorAuditOrphanStartedFailsReconcile(t *testing.T) {
	argsDigest, _ := sign.DigestValue(map[string]any{"x": 1})
	resultDigest, _ := sign.DigestValue(map[string]any{"ok": true})
	recs := buildAnchorRecords(t, []AnchorAuditRecord{
		{TimestampMs: 1000, EventType: "anchor_init", Tool: "anchor.init", Decision: "allowed", Outcome: "started"},
		{TimestampMs: 1100, EventType: "tool_call", Tool: "sys.read", Decision: "pending", Outcome: "started", ArgsDigest: argsDigest},
	})
	exp, err := AnchorExportFromRecords(recs)
	if err != nil {
		t.Fatal(err)
	}
	rep := ReconcileAnchorAudit(nil, exp, AnchorReconcileOptions{})
	if rep.OK || rep.ChainValid == false || rep.DanglingStartedCount != 1 || len(rep.DanglingStartedSeqs) != 1 || rep.DanglingStartedSeqs[0] != 2 {
		t.Fatalf("orphan started must be visible and fail reconciliation: %+v", rep)
	}
	if rep.LocalCount != 0 || rep.Matched != 0 {
		t.Fatalf("orphan started must not count as completed tool call: %+v", rep)
	}
	if len(rep.Mismatches) == 0 || rep.Mismatches[0] != "unclosed_started_records" {
		t.Fatalf("unclosed started mismatch missing: %+v", rep.Mismatches)
	}
	matchedRecs := buildAnchorRecords(t, []AnchorAuditRecord{
		{TimestampMs: 1200, EventType: "tool_call", Tool: "sys.read", Decision: "allowed", Outcome: "succeeded", ArgsDigest: argsDigest, ResultDigest: resultDigest},
		{TimestampMs: 1300, EventType: "tool_call", Tool: "sys.read", Decision: "pending", Outcome: "started", ArgsDigest: argsDigest},
	})
	exp2, _ := AnchorExportFromRecords(matchedRecs)
	core := []Record{{EventType: TypeReceipt, TouchpointID: "erp-anchor", ReceiptID: "rcpt-1", Decision: "allowed", ArgsDigest: argsDigest, ResultDigest: resultDigest, Detail: "outcome=succeeded reason=", TimestampMs: 1250}}
	rep2 := ReconcileAnchorAudit(core, exp2, AnchorReconcileOptions{})
	if rep2.OK || rep2.Matched != 1 || rep2.DanglingStartedCount != 1 || rep2.DanglingStartedSeqs[0] != 2 {
		t.Fatalf("mixed orphan started must fail reconciliation: %+v", rep2)
	}
}

func TestAnchorAuditZeroTimestampFailsReconcile(t *testing.T) {
	argsDigest, _ := sign.DigestValue(map[string]any{"x": 1})
	resultDigest, _ := sign.DigestValue(map[string]any{"ok": true})
	zeroLocal := buildAnchorRecords(t, []AnchorAuditRecord{
		{TimestampMs: 0, EventType: "tool_call", Tool: "sys.read", Decision: "allowed", Outcome: "succeeded", ArgsDigest: argsDigest, ResultDigest: resultDigest},
	})
	exp, err := AnchorExportFromRecords(zeroLocal)
	if err != nil {
		t.Fatal(err)
	}
	core := []Record{{EventType: TypeReceipt, TouchpointID: "erp-anchor", ReceiptID: "rcpt-1", Decision: "allowed", ArgsDigest: argsDigest, ResultDigest: resultDigest, Detail: "outcome=succeeded reason=", TimestampMs: 5000}}
	rep := ReconcileAnchorAudit(core, exp, AnchorReconcileOptions{MaxSkewMs: 1000})
	if rep.OK || rep.Matched != 0 || len(rep.LocalOnlySeqs) != 1 {
		t.Fatalf("zero local timestamp must fail reconciliation: %+v", rep)
	}
	positiveLocal := buildAnchorRecords(t, []AnchorAuditRecord{
		{TimestampMs: 5000, EventType: "tool_call", Tool: "sys.read", Decision: "allowed", Outcome: "succeeded", ArgsDigest: argsDigest, ResultDigest: resultDigest},
	})
	exp2, _ := AnchorExportFromRecords(positiveLocal)
	coreZero := []Record{{EventType: TypeReceipt, TouchpointID: "erp-anchor", ReceiptID: "rcpt-2", Decision: "allowed", ArgsDigest: argsDigest, ResultDigest: resultDigest, Detail: "outcome=succeeded reason=", TimestampMs: 0}}
	rep2 := ReconcileAnchorAudit(coreZero, exp2, AnchorReconcileOptions{MaxSkewMs: 1000})
	if rep2.OK || rep2.Matched != 0 || len(rep2.CoreOnlyReceiptID) != 1 {
		t.Fatalf("zero core timestamp must fail reconciliation: %+v", rep2)
	}
}
