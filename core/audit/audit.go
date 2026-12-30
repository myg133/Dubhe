package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"agentos/core/store"
	"agentos/shared/federation"
	"agentos/shared/obs"
)

const (
	TypeEvent       = "event"
	TypeIntent      = "intent"
	TypeAssembly    = "assembly"
	TypeCommand     = "command"
	TypeApproval    = "approval"
	TypeReceipt     = "receipt"
	TypeReconcile   = "reconcile"
	TypeAdmin       = "admin"
	TypeEstop       = "estop"
	TypeTakeover    = "takeover"
	TypeIdentity    = "identity"
	TypeDegradation = "degradation"
	TypeSituation   = "situation"
	TypeMemory      = "memory"
	TypeAuth        = "auth"
	TypeCallback    = "callback"
	TypeEvidence    = "evidence"
	TypeSampling    = "sampling_audit"
	TypeLoop        = "loop"
)

const (
	FailureOutbox = "outbox"
	FailureBlock  = "block"
)

type Principal struct {
	UserID   string `json:"user_id,omitempty"`
	ClientID string `json:"client_id,omitempty"`
	AgentID  string `json:"agent_id,omitempty"`

	legacy bool
	raw    string
}

func (p *Principal) UnmarshalJSON(b []byte) error {
	if len(b) == 0 {
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		p.legacy = true
		p.raw = s
		return nil
	}
	if string(b) == "null" {
		return nil
	}
	type plain Principal
	var v plain
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*p = Principal(v)
	return nil
}

func (p Principal) MarshalJSON() ([]byte, error) {
	if p.legacy {
		return json.Marshal(p.raw)
	}
	type plain Principal
	return json.Marshal(plain(p))
}

type Record struct {
	AuditID          string                    `json:"audit_id"`
	Seq              uint64                    `json:"seq"`
	TimestampMs      int64                     `json:"timestamp_ms"`
	DeptID           string                    `json:"dept_id,omitempty"`
	RequesterID      string                    `json:"requester_id,omitempty"`
	Principal        *Principal                `json:"principal,omitempty"`
	TokenID          string                    `json:"jti,omitempty"`
	ActChain         []string                  `json:"act_chain,omitempty"`
	TaskID           string                    `json:"task_id,omitempty"`
	RunID            string                    `json:"run_id,omitempty"`
	StepID           string                    `json:"step_id,omitempty"`
	EventType        string                    `json:"event_type"`
	AssetRefs        []string                  `json:"asset_refs,omitempty"`
	TouchpointID     string                    `json:"touchpoint_id,omitempty"`
	PolicyIDVersion  string                    `json:"policy_id_version,omitempty"`
	Decision         string                    `json:"decision,omitempty"`
	IdempotencyKey   string                    `json:"idempotency_key,omitempty"`
	ArgsDigest       string                    `json:"args_digest,omitempty"`
	ResultDigest     string                    `json:"result_digest,omitempty"`
	ReceiptID        string                    `json:"receipt_id,omitempty"`
	ApprovalTicketID string                    `json:"approval_ticket_id,omitempty"`
	ModelProfile     string                    `json:"model_profile,omitempty"`
	TraceID          string                    `json:"trace_id,omitempty"`
	CorrelationID    string                    `json:"correlation_id,omitempty"`
	OriginTaskRef    *federation.OriginTaskRef `json:"origin_task_ref,omitempty"`
	Detail           string                    `json:"detail,omitempty"`
	TokenUsage       int64                     `json:"token_usage,omitempty"`
	CostUsd          float64                   `json:"cost_usd,omitempty"`
	EvidenceID       string                    `json:"evidence_id,omitempty"`
	EvidenceDigest   string                    `json:"evidence_digest,omitempty"`
	EvidenceSig      string                    `json:"evidence_sig,omitempty"`
	StopReason       string                    `json:"stop_reason,omitempty"`
	LoopStats        string                    `json:"loop_stats,omitempty"`
	PrevHash         string                    `json:"prev_hash"`
	RecordHash       string                    `json:"record_hash"`
	Archived         bool                      `json:"archived,omitempty"`
}

const genesisHash = "genesis"

type Logger struct {
	st          *store.Store
	mu          sync.Mutex
	now         func() time.Time
	failureMode string
	failHook    func(Record) error
}

func New(st *store.Store) *Logger {
	return &Logger{st: st, now: time.Now, failureMode: FailureOutbox}
}

func (l *Logger) SetClock(fn func() time.Time) { l.now = fn }

func (l *Logger) SetFailureMode(mode string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if mode == FailureBlock {
		l.failureMode = FailureBlock
		return
	}
	l.failureMode = FailureOutbox
}

func (l *Logger) SetFailHook(fn func(Record) error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failHook = fn
}

func ComputeHash(prevHash string, rec *Record) (string, error) {
	c := *rec
	c.RecordHash = ""
	c.Archived = false
	if c.Principal != nil {
		pc := *c.Principal
		c.Principal = &pc
	}
	b, err := json.Marshal(&c)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	h.Write([]byte(prevHash))
	h.Write([]byte("\n"))
	h.Write(b)
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

func (l *Logger) Append(rec Record) (*Record, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if rec.TimestampMs == 0 {
		rec.TimestampMs = l.now().UnixMilli()
	}
	if _, err := l.flushOutboxLocked(); err != nil {
		if l.failureMode == FailureBlock {
			return nil, err
		}
		if qerr := l.enqueueLocked(rec); qerr != nil {
			return nil, qerr
		}
		return nil, nil
	}
	if l.failHook != nil {
		if err := l.failHook(rec); err != nil {
			if l.failureMode == FailureBlock {
				return nil, err
			}
			if qerr := l.enqueueLocked(rec); qerr != nil {
				return nil, qerr
			}
			return nil, nil
		}
	}
	return l.appendLocked(rec)
}

func appendInTx(tx *store.Tx, rec Record, now func() time.Time) (*Record, error) {
	if rec.TimestampMs == 0 {
		rec.TimestampMs = now().UnixMilli()
	}
	meta := tx.Bucket([]byte(store.BAuditMeta))
	b := tx.Bucket([]byte(store.BAudit))
	lastSeq := store.DecodeBE64(meta.Get([]byte("last_seq")))
	prevHash := string(meta.Get([]byte("last_hash")))
	if prevHash == "" {
		prevHash = genesisHash
	}
	rec.Seq = lastSeq + 1
	if rec.AuditID == "" {
		rec.AuditID = fmt.Sprintf("aud-%06d", rec.Seq)
	}
	rec.PrevHash = prevHash
	rec.Archived = false
	h, err := ComputeHash(prevHash, &rec)
	if err != nil {
		return nil, err
	}
	rec.RecordHash = h
	raw, err := json.Marshal(&rec)
	if err != nil {
		return nil, err
	}
	if err := b.Put(be64(rec.Seq), raw); err != nil {
		return nil, err
	}
	if err := meta.Put([]byte("last_seq"), be64(rec.Seq)); err != nil {
		return nil, err
	}
	if err := meta.Put([]byte("last_hash"), []byte(h)); err != nil {
		return nil, err
	}
	return &rec, nil
}

func (l *Logger) AppendTx(tx *store.Tx, rec Record) (*Record, error) {
	if l.failHook != nil {
		if err := l.failHook(rec); err != nil {
			if l.failureMode == FailureBlock {
				return nil, err
			}
			if qerr := enqueueInTx(tx, rec); qerr != nil {
				return nil, qerr
			}
			obs.Default().GaugeAdd("agentos.audit.outbox_pending", nil, 1)
			return nil, nil
		}
	}
	out, err := appendInTx(tx, rec, l.now)
	if err != nil {
		return nil, err
	}
	recordAuditObs(out)
	return out, nil
}

func (l *Logger) appendLocked(rec Record) (*Record, error) {
	var out *Record
	err := l.st.Update(func(tx *store.Tx) error {
		var err error
		out, err = appendInTx(tx, rec, l.now)
		return err
	})
	if err != nil {
		return nil, err
	}
	recordAuditObs(out)
	return out, nil
}

func recordAuditObs(rec *Record) {
	if rec == nil {
		return
	}
	recorder := obs.Default()
	eventType := rec.EventType
	if eventType == "" {
		eventType = "unknown"
	}
	recorder.Counter("agentos.audit.records", map[string]string{"event_type": eventType}, 1)
	recorder.GaugeSet("agentos.audit.last_seq", nil, float64(rec.Seq))
	recorder.Log("info", "core.audit", "audit_appended", map[string]any{
		"audit_id":   rec.AuditID,
		"seq":        rec.Seq,
		"event_type": eventType,
		"decision":   rec.Decision,
		"trace_id":   rec.TraceID,
		"task_id":    rec.TaskID,
	})
}

func enqueueInTx(tx *store.Tx, rec Record) error {
	meta := tx.Bucket([]byte(store.BAuditMeta))
	b := tx.Bucket([]byte(store.BAuditOutbox))
	seq := store.DecodeBE64(meta.Get([]byte("outbox_seq"))) + 1
	raw, err := json.Marshal(&rec)
	if err != nil {
		return err
	}
	if err := b.Put(be64(seq), raw); err != nil {
		return err
	}
	return meta.Put([]byte("outbox_seq"), be64(seq))
}

func (l *Logger) enqueueLocked(rec Record) error {
	err := l.st.Update(func(tx *store.Tx) error {
		return enqueueInTx(tx, rec)
	})
	if err == nil {
		obs.Default().GaugeAdd("agentos.audit.outbox_pending", nil, 1)
	}
	return err
}

func (l *Logger) flushOutboxLocked() (int, error) {
	var items []struct {
		key []byte
		rec Record
	}
	err := l.st.View(func(tx *store.Tx) error {
		c := tx.Bucket([]byte(store.BAuditOutbox)).Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			var rec Record
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			items = append(items, struct {
				key []byte
				rec Record
			}{key: append([]byte(nil), k...), rec: rec})
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	flushed := 0
	for _, it := range items {
		if _, err := l.appendLocked(it.rec); err != nil {
			return flushed, err
		}
		if err := l.st.Update(func(tx *store.Tx) error {
			return tx.Bucket([]byte(store.BAuditOutbox)).Delete(it.key)
		}); err != nil {
			return flushed, err
		}
		obs.Default().GaugeAdd("agentos.audit.outbox_pending", nil, -1)
		flushed++
	}
	return flushed, nil
}

func (l *Logger) FlushOutbox() (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.flushOutboxLocked()
}

func (l *Logger) PendingOutbox() int {
	n := 0
	_ = l.st.View(func(tx *store.Tx) error {
		n = tx.Bucket([]byte(store.BAuditOutbox)).Stats().KeyN
		return nil
	})
	return n
}

func be64(v uint64) []byte {
	b := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		b[i] = byte(v)
		v >>= 8
	}
	return b
}

type VerifyResult struct {
	Count         int    `json:"count"`
	Valid         bool   `json:"valid"`
	LastHash      string `json:"last_hash"`
	BrokenSeq     uint64 `json:"broken_seq,omitempty"`
	MismatchAt    string `json:"mismatch_at,omitempty"`
	ColdBeforeSeq uint64 `json:"cold_before_seq,omitempty"`
}

func (l *Logger) Verify() (VerifyResult, error) {
	var res VerifyResult
	err := l.st.View(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BAudit))
		c := b.Cursor()
		prev := genesisHash
		var idx uint64
		for k, v := c.First(); k != nil; k, v = c.Next() {
			var rec Record
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			idx++
			res.Count++
			if rec.Seq != idx {
				res.Valid = false
				res.BrokenSeq = rec.Seq
				res.MismatchAt = fmt.Sprintf("seq gap: expected %d got %d", idx, rec.Seq)
				return nil
			}
			if rec.PrevHash != prev {
				res.Valid = false
				res.BrokenSeq = rec.Seq
				res.MismatchAt = "prev_hash mismatch"
				return nil
			}
			want, err := ComputeHash(rec.PrevHash, &rec)
			if err != nil {
				return err
			}
			if want != rec.RecordHash {
				res.Valid = false
				res.BrokenSeq = rec.Seq
				res.MismatchAt = "record_hash mismatch"
				return nil
			}
			prev = rec.RecordHash
		}
		res.Valid = true
		res.LastHash = prev
		res.ColdBeforeSeq = store.DecodeBE64(tx.Bucket([]byte(store.BAuditMeta)).Get([]byte("cold_before_seq")))
		return nil
	})
	if err == nil {
		valid := 0.0
		if res.Valid {
			valid = 1
		}
		recorder := obs.Default()
		recorder.GaugeSet("agentos.audit.chain_valid", nil, valid)
		recorder.GaugeSet("agentos.audit.count", nil, float64(res.Count))
		recorder.Log("info", "core.audit", "audit_chain_verified", map[string]any{
			"count": res.Count,
			"valid": res.Valid,
		})
	}
	return res, err
}

func (l *Logger) List(limit int) ([]Record, error) {
	var all []Record
	var coldSeq uint64
	err := l.st.View(func(tx *store.Tx) error {
		coldSeq = store.DecodeBE64(tx.Bucket([]byte(store.BAuditMeta)).Get([]byte("cold_before_seq")))
		return tx.Bucket([]byte(store.BAudit)).ForEach(func(k, v []byte) error {
			var rec Record
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			if rec.Seq <= coldSeq {
				rec.Archived = true
			}
			all = append(all, rec)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(all) > limit {
		all = all[len(all)-limit:]
	}
	return all, nil
}

func (l *Logger) ListByCorrelation(correlationID string, limit int) ([]Record, error) {
	correlationID = strings.TrimSpace(correlationID)
	all, err := l.List(0)
	if err != nil {
		return nil, err
	}
	if correlationID == "" {
		if limit > 0 && len(all) > limit {
			all = all[len(all)-limit:]
		}
		return all, nil
	}
	out := []Record{}
	for _, r := range all {
		if r.CorrelationID == correlationID {
			out = append(out, r)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

func (l *Logger) CountArchiveBefore(cutoffMs int64) (int, uint64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var archivable []uint64
	var prevCold uint64
	err := l.st.View(func(tx *store.Tx) error {
		meta := tx.Bucket([]byte(store.BAuditMeta))
		prevCold = store.DecodeBE64(meta.Get([]byte("cold_before_seq")))
		return tx.Bucket([]byte(store.BAudit)).ForEach(func(k, v []byte) error {
			var rec Record
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			if rec.TimestampMs < cutoffMs && rec.Seq > prevCold {
				archivable = append(archivable, rec.Seq)
			}
			return nil
		})
	})
	if err != nil {
		return 0, prevCold, err
	}
	if len(archivable) == 0 {
		return 0, prevCold, nil
	}
	var maxSeq uint64
	for _, seq := range archivable {
		if seq > maxSeq {
			maxSeq = seq
		}
	}
	return len(archivable), maxSeq, nil
}

func (l *Logger) ArchiveBefore(cutoffMs int64) (int, uint64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var archivable []uint64
	var prevCold uint64
	err := l.st.View(func(tx *store.Tx) error {
		meta := tx.Bucket([]byte(store.BAuditMeta))
		prevCold = store.DecodeBE64(meta.Get([]byte("cold_before_seq")))
		return tx.Bucket([]byte(store.BAudit)).ForEach(func(k, v []byte) error {
			var rec Record
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			if rec.TimestampMs < cutoffMs && rec.Seq > prevCold {
				archivable = append(archivable, rec.Seq)
			}
			return nil
		})
	})
	if err != nil {
		return 0, prevCold, err
	}
	if len(archivable) == 0 {
		return 0, prevCold, nil
	}
	var maxSeq uint64
	for _, seq := range archivable {
		if seq > maxSeq {
			maxSeq = seq
		}
	}
	err = l.st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BAuditMeta)).Put([]byte("cold_before_seq"), be64(maxSeq))
	})
	if err != nil {
		return 0, prevCold, err
	}
	return len(archivable), maxSeq, nil
}
