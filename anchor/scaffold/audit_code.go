package scaffold

const generatedAuditGo = `package anchor

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type AuditRecord struct {
	AuditID      string {{BT}}json:"audit_id"{{BT}}
	Seq          uint64 {{BT}}json:"seq"{{BT}}
	TimestampMs  int64  {{BT}}json:"timestamp_ms"{{BT}}
	Component    string {{BT}}json:"component"{{BT}}
	AnchorID     string {{BT}}json:"anchor_id"{{BT}}
	System       string {{BT}}json:"system"{{BT}}
	EventType    string {{BT}}json:"event_type"{{BT}}
	Tool         string {{BT}}json:"tool"{{BT}}
	ToolKind     string {{BT}}json:"tool_kind,omitempty"{{BT}}
	Decision     string {{BT}}json:"decision"{{BT}}
	Outcome      string {{BT}}json:"outcome"{{BT}}
	Reason       string {{BT}}json:"reason,omitempty"{{BT}}
	ArgsDigest   string {{BT}}json:"args_digest,omitempty"{{BT}}
	ResultDigest string {{BT}}json:"result_digest,omitempty"{{BT}}
	SessionRef   string {{BT}}json:"session_ref,omitempty"{{BT}}
	ApprovalRef  string {{BT}}json:"approval_ref,omitempty"{{BT}}
	CommandRef   string {{BT}}json:"command_ref,omitempty"{{BT}}
	PrevHash     string {{BT}}json:"prev_hash"{{BT}}
	RecordHash   string {{BT}}json:"record_hash"{{BT}}
}

type AuditChainInfo struct {
	Valid    bool   {{BT}}json:"valid"{{BT}}
	Count    int    {{BT}}json:"count"{{BT}}
	HeadHash string {{BT}}json:"head_hash"{{BT}}
}

type AuditExport struct {
	OK       bool          {{BT}}json:"ok"{{BT}}
	AnchorID string        {{BT}}json:"anchor_id"{{BT}}
	System   string        {{BT}}json:"system"{{BT}}
	Count    int           {{BT}}json:"count"{{BT}}
	Total    int           {{BT}}json:"total"{{BT}}
	NextSeq  uint64        {{BT}}json:"next_seq"{{BT}}
	Records  []AuditRecord {{BT}}json:"records"{{BT}}
	Chain    AuditChainInfo {{BT}}json:"chain"{{BT}}
}

type AuditMeta struct {
	CommandRef   string
	ApprovalRef  string
	SessionRef   string
	SessionGrant string
}

type AuditLog struct {
	mu       sync.Mutex
	path     string
	lastSeq  uint64
	lastHash string
}

func auditGenesisHash() string {
	return "genesis"
}

func AuditRecordHash(prevHash string, rec AuditRecord) (string, error) {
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

func decodeAuditLines(raw []byte) ([]AuditRecord, error) {
	recs := []AuditRecord{}
	lines := bytes.Split(raw, []byte("\n"))
	for _, line := range lines {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec AuditRecord
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&rec); err != nil {
			return nil, err
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			return nil, errors.New("audit_line_trailing")
		}
		recs = append(recs, rec)
	}
	return recs, nil
}

func VerifyAuditRecords(recs []AuditRecord) AuditChainInfo {
	prev := auditGenesisHash()
	for i, rec := range recs {
		if rec.Seq != uint64(i+1) || rec.PrevHash != prev {
			return AuditChainInfo{Valid: false, Count: len(recs), HeadHash: prev}
		}
		h, err := AuditRecordHash(prev, rec)
		if err != nil || h != rec.RecordHash {
			return AuditChainInfo{Valid: false, Count: len(recs), HeadHash: prev}
		}
		prev = rec.RecordHash
	}
	return AuditChainInfo{Valid: true, Count: len(recs), HeadHash: prev}
}

func NewAuditLog(path string) (*AuditLog, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return nil, errors.New("audit_path_empty")
	}
	a := &AuditLog{path: p, lastHash: auditGenesisHash()}
	if info, statErr := os.Stat(p); statErr == nil {
		if info.IsDir() {
			return nil, errors.New("audit_path_invalid")
		}
		if chErr := os.Chmod(p, 0o600); chErr != nil {
			return nil, chErr
		}
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return a, nil
		}
		return nil, err
	}
	recs, derr := decodeAuditLines(raw)
	if derr != nil {
		return nil, errors.New("audit_chain_invalid")
	}
	if len(recs) == 0 {
		return a, nil
	}
	info := VerifyAuditRecords(recs)
	if !info.Valid {
		return nil, errors.New("audit_chain_invalid")
	}
	last := recs[len(recs)-1]
	a.lastSeq = last.Seq
	a.lastHash = last.RecordHash
	return a, nil
}

func (a *AuditLog) Append(rec AuditRecord) (AuditRecord, error) {
	if a == nil {
		return rec, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rec.Component = "anchor-mcp"
	rec.AnchorID = AnchorID
	rec.System = System
	rec.Seq = a.lastSeq + 1
	if rec.AuditID == "" {
		rec.AuditID = fmt.Sprintf("aud-%06d", rec.Seq)
	}
	if rec.TimestampMs == 0 {
		rec.TimestampMs = time.Now().UnixMilli()
	}
	rec.PrevHash = a.lastHash
	if rec.PrevHash == "" {
		rec.PrevHash = auditGenesisHash()
	}
	h, err := AuditRecordHash(rec.PrevHash, rec)
	if err != nil {
		return rec, err
	}
	rec.RecordHash = h
	line, err := json.Marshal(&rec)
	if err != nil {
		return rec, err
	}
	if err := os.MkdirAll(filepath.Dir(a.path), 0o755); err != nil {
		return rec, err
	}
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return rec, err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return rec, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return rec, err
	}
	if err := f.Close(); err != nil {
		return rec, err
	}
	a.lastSeq = rec.Seq
	a.lastHash = rec.RecordHash
	return rec, nil
}

func (a *AuditLog) Export(afterSeq uint64, limit int) (AuditExport, error) {
	if a == nil {
		return AuditExport{OK: true, AnchorID: AnchorID, System: System, Records: []AuditRecord{}, Chain: AuditChainInfo{Valid: true, Count: 0, HeadHash: auditGenesisHash()}}, nil
	}
	if limit <= 0 {
		limit = 1000
	}
	if limit > 5000 {
		limit = 5000
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := AuditExport{OK: true, AnchorID: AnchorID, System: System, Records: []AuditRecord{}, NextSeq: a.lastSeq}
	raw, err := os.ReadFile(a.path)
	if err != nil {
		if os.IsNotExist(err) {
			out.Chain = AuditChainInfo{Valid: true, Count: 0, HeadHash: auditGenesisHash()}
			return out, nil
		}
		out.OK = false
		return out, err
	}
	recs, derr := decodeAuditLines(raw)
	if derr != nil {
		out.OK = false
		return out, errors.New("audit_chain_invalid")
	}
	out.Chain = VerifyAuditRecords(recs)
	out.Total = len(recs)
	if !out.Chain.Valid {
		out.OK = false
		return out, errors.New("audit_chain_invalid")
	}
	for _, rec := range recs {
		if rec.Seq <= afterSeq {
			continue
		}
		if len(out.Records) >= limit {
			break
		}
		out.Records = append(out.Records, rec)
	}
	out.Count = len(out.Records)
	return out, nil
}

func auditCanonicalizeJSON(raw []byte) ([]byte, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return json.Marshal(auditNormalizeNumbers(v))
}

func auditNormalizeNumbers(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, vv := range t {
			t[k] = auditNormalizeNumbers(vv)
		}
		return t
	case []any:
		for i, vv := range t {
			t[i] = auditNormalizeNumbers(vv)
		}
		return t
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	default:
		return v
	}
}

func auditDigestJSON(raw []byte) (string, error) {
	c, err := auditCanonicalizeJSON(raw)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(c)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func auditDigestValue(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	d, err := auditDigestJSON(raw)
	if err != nil {
		return ""
	}
	return d
}

var auditDenialExact = map[string]bool{
	"local_estop": true, "local_rate_limited": true, "out_of_territory": true,
	"command_not_declared": true, "template_not_declared": true,
	"executable_invalid": true, "executable_hash_mismatch": true,
	"sudo_not_allowed": true, "sudo_unsupported": true, "sudo_unavailable": true, "sudo_hash_mismatch": true,
	"capability_not_allowed": true, "capability_unsupported": true,
	"invalid_path_parameter": true, "invalid_header_value": true, "invalid_request": true,
	"invalid_request_body": true, "base_url_not_configured": true, "base_url_invalid": true,
	"process_not_allowed": true, "window_unowned": true, "window_not_visible": true,
	"window_changed": true, "target_not_allowed": true, "region_violation": true,
	"secure_desktop_active": true, "invalid_params": true, "desktop_unavailable": true,
	"target_elevated": true, "target_integrity_mismatch": true, "target_user_mismatch": true,
}

var auditDenialPrefixes = []string{
	"invalid_argument:", "missing_argument:", "missing_required_parameter:",
	"missing_required_body_field:", "credential_missing:",
}

func auditIsDenial(reason string) bool {
	if auditDenialExact[reason] {
		return true
	}
	for _, p := range auditDenialPrefixes {
		if strings.HasPrefix(reason, p) {
			return true
		}
	}
	return false
}

func auditSafeReason(reason string) string {
	r := strings.TrimSpace(reason)
	if idx := strings.IndexByte(r, ':'); idx >= 0 {
		r = r[:idx]
	}
	if r == "" {
		return "tool_error"
	}
	for _, c := range r {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return "tool_error"
	}
	if len(r) > 64 {
		r = r[:64]
	}
	return r
}

func auditRefValue(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	if len(s) == 0 || len(s) > 128 {
		return ""
	}
	for _, r := range s {
		if r < 0x21 || r > 0x7e {
			return ""
		}
	}
	return s
}

func auditGrantValue(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	trimmed := strings.TrimSpace(s)
	if len(trimmed) == 0 || len(trimmed) > 8192 {
		return ""
	}
	for _, c := range trimmed {
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '=' || c == '+' || c == '/' {
			continue
		}
		return ""
	}
	return trimmed
}

func auditMetaFromRPC(meta map[string]any) AuditMeta {
	if len(meta) == 0 {
		return AuditMeta{}
	}
	inner, ok := meta["agentos"].(map[string]any)
	if !ok {
		return AuditMeta{}
	}
	return AuditMeta{
		CommandRef:   auditRefValue(inner["command_ref"]),
		ApprovalRef:  auditRefValue(inner["approval_ref"]),
		SessionRef:   auditRefValue(inner["session_ref"]),
		SessionGrant: auditGrantValue(inner["session_grant"]),
	}
}
`

const generatedAuditTestGo = `package anchor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func auditTestBackend(t *testing.T, policy string) *Backend {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "policy.json")
	if err := os.WriteFile(path, []byte(policy), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := NewBackend(path)
	if err != nil {
		t.Fatalf("new backend: %v", err)
	}
	return b
}

func TestAuditLocalChainExportAndRestart(t *testing.T) {
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "audit.jsonl")
	estopPath := filepath.Join(dir, "estop.latch")
	if err := os.WriteFile(estopPath, []byte("on"), 0o600); err != nil {
		t.Fatal(err)
	}
	rawPolicy, err := json.Marshal(map[string]any{"rate_per_minute": 100, "estop_file": estopPath, "audit_file": auditPath})
	if err != nil {
		t.Fatal(err)
	}
	policyPath := filepath.Join(dir, "policy.json")
	if err := os.WriteFile(policyPath, rawPolicy, 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := NewBackend(policyPath)
	if err != nil {
		t.Fatalf("new backend: %v", err)
	}
	if _, err := b.Invoke(ToolDef{Name: System + ".health", Kind: "health"}, map[string]any{"order": "A-1"}); err == nil || err.Error() != "local_estop" {
		t.Fatalf("expected local_estop, got %v", err)
	}
	export, err := b.AuditExport(0, 100)
	if err != nil || !export.OK || !export.Chain.Valid {
		t.Fatalf("export invalid: %+v %v", export, err)
	}
	if export.Count != 3 || export.Records[0].EventType != "anchor_init" || export.Records[1].Outcome != "started" || export.Records[2].Reason != "local_estop" {
		t.Fatalf("unexpected audit records: %+v", export.Records)
	}
	wantArgs, _ := auditDigestJSON([]byte("{\"order\":\"A-1\"}"))
	if export.Records[1].ArgsDigest != wantArgs || export.Records[2].ArgsDigest != wantArgs {
		t.Fatalf("args digest mismatch: %+v", export.Records)
	}
	if export.Records[2].Decision != "denied" || export.Records[2].Outcome != "denied" {
		t.Fatalf("estop denial classification wrong: %+v", export.Records[2])
	}
	raw, err := json.Marshal(export)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "A-1") {
		t.Fatalf("audit export leaked raw argument: %s", string(raw))
	}
	b2, err := NewBackend(policyPath)
	if err != nil {
		t.Fatalf("restart backend: %v", err)
	}
	export2, err := b2.AuditExport(0, 100)
	if err != nil || !export2.Chain.Valid || export2.Total != 4 {
		t.Fatalf("restart chain invalid: %+v %v", export2, err)
	}
	if export2.Records[3].PrevHash != export.Records[2].RecordHash {
		t.Fatalf("restart chain not linked: %+v", export2.Records)
	}
}

func TestAuditTamperAndAuditFailureFailClosed(t *testing.T) {
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "audit.jsonl")
	rawPolicy, _ := json.Marshal(map[string]any{"rate_per_minute": 100, "audit_file": auditPath})
	b := auditTestBackend(t, string(rawPolicy))
	if _, err := b.Invoke(ToolDef{Name: System + ".health", Kind: "health"}, map[string]any{}); err != nil {
		t.Fatalf("health failed: %v", err)
	}
	content, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(content), "\"decision\":\"allowed\"", "\"decision\":\"denied\"", 1)
	if err := os.WriteFile(auditPath, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	export, err := b.AuditExport(0, 100)
	if err == nil || export.OK || export.Chain.Valid {
		t.Fatalf("tamper must fail export verification: %+v %v", export, err)
	}
	path := filepath.Join(dir, "policy.json")
	if err := os.WriteFile(path, rawPolicy, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewBackend(path); err == nil || err.Error() != "local_audit_failed" {
		t.Fatalf("corrupt audit file must fail closed at startup, got %v", err)
	}
	blocked := filepath.Join(dir, "blocked")
	rawPolicy2, _ := json.Marshal(map[string]any{"rate_per_minute": 100, "audit_file": blocked})
	b2 := auditTestBackend(t, string(rawPolicy2))
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := b2.Invoke(ToolDef{Name: System + ".health", Kind: "health"}, map[string]any{}); err == nil || err.Error() != "local_audit_failed" {
		t.Fatalf("audit write failure must fail closed, got %v", err)
	}
}

func TestAuditExportEndpointAndMetaRefs(t *testing.T) {
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "audit.jsonl")
	rawPolicy, _ := json.Marshal(map[string]any{"rate_per_minute": 100, "audit_file": auditPath})
	backend := auditTestBackend(t, string(rawPolicy))
	srv := httptest.NewServer(NewServer(backend).Handler())
	defer srv.Close()
	reqBody, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name": System + ".health", "arguments": map[string]any{},
			"_meta": map[string]any{"agentos": map[string]any{
				"command_ref": "cmd-abc123", "approval_ref": "apr-def456", "session_ref": "ses-001",
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(srv.URL+"/mcp", "application/json", strings.NewReader(string(reqBody)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	expResp, err := http.Get(srv.URL + "/audit/export?after_seq=0&limit=10")
	if err != nil {
		t.Fatal(err)
	}
	defer expResp.Body.Close()
	var export AuditExport
	if err := json.NewDecoder(expResp.Body).Decode(&export); err != nil {
		t.Fatal(err)
	}
	if !export.OK || !export.Chain.Valid || export.Count != 3 {
		t.Fatalf("unexpected export: %+v", export)
	}
	rec := export.Records[2]
	if rec.Tool != System+".health" || rec.CommandRef != "cmd-abc123" || rec.ApprovalRef != "apr-def456" || rec.SessionRef != "ses-001" {
		t.Fatalf("audit refs/tool missing: %+v", rec)
	}
	if rec.ResultDigest == "" || rec.ArgsDigest == "" {
		t.Fatalf("audit digests missing: %+v", rec)
	}
	pageResp, err := http.Get(srv.URL + "/audit/export?after_seq=2&limit=10")
	if err != nil {
		t.Fatal(err)
	}
	defer pageResp.Body.Close()
	var page AuditExport
	if err := json.NewDecoder(pageResp.Body).Decode(&page); err != nil {
		t.Fatal(err)
	}
	if page.Count != 1 || page.Records[0].Seq != 3 {
		t.Fatalf("after_seq paging wrong: %+v", page)
	}
}

func TestAuditReconcileDump(t *testing.T) {
	dumpPath := os.Getenv("AGENTOS_AUDIT_RECORD_DUMP")
	if dumpPath == "" {
		return
	}
	dir := t.TempDir()
	estop := filepath.Join(dir, "estop.latch")
	if err := os.WriteFile(estop, []byte("on"), 0o600); err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(dir, "audit.jsonl")
	rawPolicy, _ := json.Marshal(map[string]any{"rate_per_minute": 100, "estop_file": estop, "audit_file": auditPath})
	b := auditTestBackend(t, string(rawPolicy))
	if _, err := b.Invoke(ToolDef{Name: System + ".health", Kind: "health"}, map[string]any{"order_id": "A-1"}); err == nil || err.Error() != "local_estop" {
		t.Fatalf("expected local_estop, got %v", err)
	}
	export, err := b.AuditExport(0, 100)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(export)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dumpPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAuditPostExecFailureDistinguishesError(t *testing.T) {
	var hits atomic.Int32
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "audit.jsonl")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = os.Remove(auditPath)
		_ = os.MkdirAll(auditPath, 0o755)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	rawPolicy, _ := json.Marshal(map[string]any{
		"rate_per_minute": 100, "audit_file": auditPath,
		"base_url": srv.URL, "allowed_hosts": []string{host},
	})
	policyPath := filepath.Join(dir, "policy.json")
	if err := os.WriteFile(policyPath, rawPolicy, 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := NewBackend(policyPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.Invoke(ToolDef{Name: System + ".probe", Kind: "http", Method: "GET", Path: "/probe"}, map[string]any{})
	if err == nil || err.Error() != "local_audit_failed_after_exec" {
		t.Fatalf("expected local_audit_failed_after_exec, got %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("post-exec audit failure must happen after side effect: hits=%d", hits.Load())
	}
}

func TestAuditFailurePreventsSideEffect(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "audit.jsonl")
	host := strings.TrimPrefix(srv.URL, "http://")
	rawPolicy, _ := json.Marshal(map[string]any{
		"rate_per_minute": 100, "audit_file": auditPath,
		"base_url": srv.URL, "allowed_hosts": []string{host},
	})
	policyPath := filepath.Join(dir, "policy.json")
	if err := os.WriteFile(policyPath, rawPolicy, 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := NewBackend(policyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(auditPath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(auditPath, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = b.Invoke(ToolDef{Name: System + ".probe", Kind: "http", Method: "GET", Path: "/probe"}, map[string]any{})
	if err == nil || err.Error() != "local_audit_failed" {
		t.Fatalf("expected local_audit_failed, got %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("side effect executed despite audit failure: hits=%d", hits.Load())
	}
}

func TestAuditSafeReasonLineTrailingLoopbackAndPerm(t *testing.T) {
	if got := auditSafeReason("invalid_argument:password=supersecret"); got != "invalid_argument" {
		t.Fatalf("unsafe reason leaked: %q", got)
	}
	if got := auditSafeReason("command_exit_nonzero:3"); got != "command_exit_nonzero" {
		t.Fatalf("exit reason unexpected: %q", got)
	}
	if got := auditSafeReason("mcp error: secret=1"); got != "tool_error" {
		t.Fatalf("unsafe raw reason accepted: %q", got)
	}
	if _, err := decodeAuditLines([]byte("{\"seq\":1} trailing\n")); err == nil {
		t.Fatalf("trailing bytes after json line must be rejected")
	}
	if auditLoopbackRemote("192.0.2.1:1234") || !auditLoopbackRemote("127.0.0.1:1234") || !auditLoopbackRemote("[::1]:1234") {
		t.Fatalf("loopback remote classification wrong")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "perm-audit.jsonl")
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAuditLog(p); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("existing audit file not tightened to 0600: %o", info.Mode().Perm())
		}
	}
}
`
