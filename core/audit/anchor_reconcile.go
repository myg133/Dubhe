package audit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

type AnchorAuditRecord struct {
	AuditID      string `json:"audit_id"`
	Seq          uint64 `json:"seq"`
	TimestampMs  int64  `json:"timestamp_ms"`
	Component    string `json:"component"`
	AnchorID     string `json:"anchor_id"`
	System       string `json:"system"`
	EventType    string `json:"event_type"`
	Tool         string `json:"tool"`
	ToolKind     string `json:"tool_kind,omitempty"`
	Decision     string `json:"decision"`
	Outcome      string `json:"outcome"`
	Reason       string `json:"reason,omitempty"`
	ArgsDigest   string `json:"args_digest,omitempty"`
	ResultDigest string `json:"result_digest,omitempty"`
	SessionRef   string `json:"session_ref,omitempty"`
	ApprovalRef  string `json:"approval_ref,omitempty"`
	CommandRef   string `json:"command_ref,omitempty"`
	PrevHash     string `json:"prev_hash"`
	RecordHash   string `json:"record_hash"`
}

type AnchorAuditChain struct {
	Valid    bool   `json:"valid"`
	Count    int    `json:"count"`
	HeadHash string `json:"head_hash"`
}

type AnchorAuditExport struct {
	OK       bool                `json:"ok"`
	AnchorID string              `json:"anchor_id"`
	System   string              `json:"system"`
	Count    int                 `json:"count"`
	Total    int                 `json:"total"`
	NextSeq  uint64              `json:"next_seq"`
	Records  []AnchorAuditRecord `json:"records"`
	Chain    AnchorAuditChain    `json:"chain"`
}

type AnchorReconcileOptions struct {
	MaxSkewMs int64
}

type AnchorReconcileReport struct {
	OK                   bool     `json:"ok"`
	AnchorID             string   `json:"anchor_id"`
	System               string   `json:"system"`
	LocalCount           int      `json:"local_count"`
	CoreReceiptCount     int      `json:"core_receipt_count"`
	Matched              int      `json:"matched"`
	LocalOnlySeqs        []uint64 `json:"local_only_seqs,omitempty"`
	CoreOnlyReceiptID    []string `json:"core_only_receipt_ids,omitempty"`
	DanglingStartedCount int      `json:"dangling_started_count,omitempty"`
	DanglingStartedSeqs  []uint64 `json:"dangling_started_seqs,omitempty"`
	ChainValid           bool     `json:"chain_valid"`
	Mismatches           []string `json:"mismatches,omitempty"`
}

type coreReceiptEntry struct {
	receiptID    string
	touchpointID string
	argsDigest   string
	resultDigest string
	outcome      string
	timestampMs  int64
	used         bool
}

func AnchorAuditRecordHash(prevHash string, rec AnchorAuditRecord) (string, error) {
	c := rec
	c.RecordHash = ""
	raw, err := json.Marshal(&c)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	h.Write([]byte(prevHash))
	h.Write([]byte("\n"))
	h.Write(raw)
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

func ParseAnchorAuditJSONL(raw []byte) ([]AnchorAuditRecord, error) {
	recs := []AnchorAuditRecord{}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec AnchorAuditRecord
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&rec); err != nil {
			return nil, err
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			return nil, errors.New("anchor audit line has trailing data")
		}
		recs = append(recs, rec)
	}
	return recs, nil
}

func ParseAnchorAuditExport(raw []byte) (AnchorAuditExport, error) {
	var export AnchorAuditExport
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&export); err != nil {
		return AnchorAuditExport{}, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return AnchorAuditExport{}, errors.New("anchor audit export has trailing data")
	}
	return export, nil
}

func VerifyAnchorAuditRecords(recs []AnchorAuditRecord) AnchorAuditChain {
	prev := "genesis"
	for i, rec := range recs {
		if rec.Seq != uint64(i+1) || rec.PrevHash != prev {
			return AnchorAuditChain{Valid: false, Count: len(recs), HeadHash: prev}
		}
		h, err := AnchorAuditRecordHash(prev, rec)
		if err != nil || h != rec.RecordHash {
			return AnchorAuditChain{Valid: false, Count: len(recs), HeadHash: prev}
		}
		prev = rec.RecordHash
	}
	return AnchorAuditChain{Valid: true, Count: len(recs), HeadHash: prev}
}

func anchorReconcileChainOK(export AnchorAuditExport, computed AnchorAuditChain) bool {
	if !computed.Valid || !export.Chain.Valid {
		return false
	}
	if export.Chain.Count > 0 && export.Chain.Count != len(export.Records) {
		return false
	}
	if export.Chain.HeadHash != "" && export.Chain.HeadHash != computed.HeadHash {
		return false
	}
	return true
}

func anchorParseDetailFields(detail string) (string, string) {
	outcome := ""
	reason := ""
	for _, field := range strings.Fields(detail) {
		if strings.HasPrefix(field, "outcome=") {
			outcome = strings.TrimPrefix(field, "outcome=")
		}
		if strings.HasPrefix(field, "reason=") {
			reason = strings.TrimPrefix(field, "reason=")
		}
	}
	return outcome, reason
}

func anchorReceiptInvoked(outcome, reason string) bool {
	if outcome == "succeeded" {
		return true
	}
	if outcome == "failed" && (strings.HasPrefix(reason, "tool_error") || strings.HasPrefix(reason, "mcp_error") || reason == "" || reason == "local_audit_failed" || reason == "local_audit_failed_after_exec") {
		return true
	}
	return false
}

func anchorCoreReceiptEntries(records []Record, anchorID string) []*coreReceiptEntry {
	entries := []*coreReceiptEntry{}
	for _, rec := range records {
		if rec.EventType != TypeReceipt {
			continue
		}
		if anchorID != "" && rec.TouchpointID != "" && rec.TouchpointID != anchorID {
			continue
		}
		outcome, reason := anchorParseDetailFields(rec.Detail)
		if !anchorReceiptInvoked(outcome, reason) {
			continue
		}
		receiptID := rec.ReceiptID
		if receiptID == "" {
			receiptID = rec.AuditID
		}
		entries = append(entries, &coreReceiptEntry{
			receiptID: receiptID, touchpointID: rec.TouchpointID,
			argsDigest: rec.ArgsDigest, resultDigest: rec.ResultDigest,
			outcome: outcome, timestampMs: rec.TimestampMs,
		})
	}
	return entries
}

func anchorSkewOK(localMs, coreMs, maxSkew int64) bool {
	if maxSkew <= 0 || localMs <= 0 || coreMs <= 0 {
		return false
	}
	diff := localMs - coreMs
	if diff < 0 {
		diff = -diff
	}
	return diff <= maxSkew
}

func anchorMatchCore(entries []*coreReceiptEntry, local AnchorAuditRecord, maxSkew int64) int {
	for i, ce := range entries {
		if ce.used || ce.argsDigest == "" || ce.argsDigest != local.ArgsDigest {
			continue
		}
		if local.Outcome == "succeeded" {
			if ce.outcome != "succeeded" || local.ResultDigest == "" || ce.resultDigest != local.ResultDigest {
				continue
			}
		} else if ce.outcome != "failed" {
			continue
		}
		if !anchorSkewOK(local.TimestampMs, ce.timestampMs, maxSkew) {
			continue
		}
		return i
	}
	return -1
}

type anchorPendingKey struct {
	tool    string
	kind    string
	argsDig string
}

func anchorPendingRecord(rec AnchorAuditRecord) bool {
	return rec.EventType == "tool_call" && (rec.Outcome == "started" || rec.Decision == "pending")
}

func anchorPendingKeyOf(rec AnchorAuditRecord) anchorPendingKey {
	return anchorPendingKey{tool: rec.Tool, kind: rec.ToolKind, argsDig: rec.ArgsDigest}
}

func anchorConsumePending(pending map[anchorPendingKey][]uint64, rec AnchorAuditRecord) {
	key := anchorPendingKeyOf(rec)
	seqs := pending[key]
	for i, seq := range seqs {
		if seq >= rec.Seq {
			continue
		}
		remaining := append([]uint64(nil), seqs[:i]...)
		remaining = append(remaining, seqs[i+1:]...)
		pending[key] = remaining
		return
	}
}

func anchorCollectPending(recs []AnchorAuditRecord) (map[anchorPendingKey][]uint64, []uint64) {
	pending := map[anchorPendingKey][]uint64{}
	order := []uint64{}
	for _, rec := range recs {
		if !anchorPendingRecord(rec) {
			continue
		}
		key := anchorPendingKeyOf(rec)
		pending[key] = append(pending[key], rec.Seq)
		order = append(order, rec.Seq)
	}
	return pending, order
}

func anchorLeftoverPending(order []uint64, pending map[anchorPendingKey][]uint64) []uint64 {
	left := map[uint64]bool{}
	for _, seqs := range pending {
		for _, seq := range seqs {
			left[seq] = true
		}
	}
	out := []uint64{}
	for _, seq := range order {
		if left[seq] {
			out = append(out, seq)
		}
	}
	return out
}

func ReconcileAnchorAudit(records []Record, export AnchorAuditExport, opts AnchorReconcileOptions) AnchorReconcileReport {
	report := AnchorReconcileReport{
		AnchorID: export.AnchorID, System: export.System, ChainValid: true,
		LocalOnlySeqs: []uint64{}, CoreOnlyReceiptID: []string{}, Mismatches: []string{},
	}
	computed := VerifyAnchorAuditRecords(export.Records)
	if !anchorReconcileChainOK(export, computed) {
		report.ChainValid = false
		report.Mismatches = append(report.Mismatches, "local_chain_invalid")
	}
	maxSkew := opts.MaxSkewMs
	if maxSkew <= 0 {
		maxSkew = 300000
	}
	entries := anchorCoreReceiptEntries(records, export.AnchorID)
	report.CoreReceiptCount = len(entries)
	pending, pendingOrder := anchorCollectPending(export.Records)
	for _, local := range export.Records {
		if local.EventType != "tool_call" || anchorPendingRecord(local) {
			continue
		}
		anchorConsumePending(pending, local)
		report.LocalCount++
		idx := anchorMatchCore(entries, local, maxSkew)
		if idx < 0 {
			report.LocalOnlySeqs = append(report.LocalOnlySeqs, local.Seq)
			continue
		}
		entries[idx].used = true
		report.Matched++
	}
	report.DanglingStartedSeqs = anchorLeftoverPending(pendingOrder, pending)
	report.DanglingStartedCount = len(report.DanglingStartedSeqs)
	for _, ce := range entries {
		if !ce.used {
			report.CoreOnlyReceiptID = append(report.CoreOnlyReceiptID, ce.receiptID)
		}
	}
	if len(report.DanglingStartedSeqs) > 0 {
		report.Mismatches = append(report.Mismatches, "unclosed_started_records")
	}
	if len(report.LocalOnlySeqs) > 0 {
		report.Mismatches = append(report.Mismatches, "local_only_records")
	}
	if len(report.CoreOnlyReceiptID) > 0 {
		report.Mismatches = append(report.Mismatches, "core_only_receipts")
	}
	report.OK = report.ChainValid && len(report.Mismatches) == 0
	return report
}

func AnchorExportFromRecords(recs []AnchorAuditRecord) (AnchorAuditExport, error) {
	if len(recs) == 0 {
		return AnchorAuditExport{OK: true, Records: []AnchorAuditRecord{}, Chain: AnchorAuditChain{Valid: true, Count: 0, HeadHash: "genesis"}}, nil
	}
	chain := VerifyAnchorAuditRecords(recs)
	if !chain.Valid {
		return AnchorAuditExport{OK: false, Records: recs, Chain: chain}, errors.New("anchor audit chain invalid")
	}
	anchorID := recs[0].AnchorID
	system := recs[0].System
	return AnchorAuditExport{
		OK: true, AnchorID: anchorID, System: system,
		Count: len(recs), Total: len(recs), NextSeq: recs[len(recs)-1].Seq,
		Records: recs, Chain: chain,
	}, nil
}
