package store

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	BMeta           = "meta"
	BEvents         = "events"
	BEventSrc       = "event_src"
	BAcked          = "acked"
	BDedup          = "dedup"
	BConsumers      = "consumers"
	BTasks          = "tasks"
	BApprovals      = "approvals"
	BReceipts       = "receipts"
	BUnknown        = "unknown"
	BAudit          = "audit"
	BAuditMeta      = "audit_meta"
	BEstop          = "estop"
	BSituation      = "situation"
	BKv             = "kv"
	BQuota          = "quota"
	BArchive        = "archive"
	BAuditOutbox    = "audit_outbox"
	BRevoked        = "revoked_certs"
	BSystems        = "systems"
	BSitEntities    = "situation_entities"
	BSitEntityIDX   = "situation_entity_idx"
	BSitAnomalies   = "situation_anomalies"
	BSitEdges       = "situation_edges"
	BSitEdgeRev     = "situation_edge_rev"
	BSitCaps        = "situation_capabilities"
	BSitCorrections = "situation_corrections"
	BSitMeta        = "situation_meta"
	BMemories       = "memories"
	BMemoryUsage    = "memory_usage"
	BMemoryMeta     = "memory_meta"
	BEvalCandidates = "eval_candidates"
	BAssets         = "assets"
	BCallbackSubs   = "callback_subs"
	BCallbackInbox  = "callback_inbox"
	BCallbackChalls = "callback_challenges"
	BBridgeGrants   = "bridge_capability_grants"
	BEvidence       = "anchor_evidence"
)

var allBuckets = []string{
	BMeta, BEvents, BEventSrc, BAcked, BDedup, BConsumers, BTasks, BApprovals,
	BReceipts, BUnknown, BAudit, BAuditMeta, BEstop, BSituation, BKv,
	BQuota, BArchive, BAuditOutbox, BRevoked,
	BSystems, BSitEntities, BSitEntityIDX, BSitAnomalies, BSitEdges, BSitEdgeRev,
	BSitCaps, BSitCorrections, BSitMeta, BMemories, BMemoryUsage, BMemoryMeta,
	BEvalCandidates, BAssets, BCallbackSubs, BCallbackInbox, BCallbackChalls,
	BBridgeGrants, BEvidence,
}

type Store struct {
	backend Backend
}

type Repository interface {
	Update(fn func(*Tx) error) error
	View(fn func(*Tx) error) error
	Close() error
	AppendEvent(touchpointID string, ev *pb.Event, nowMs int64, dedupWindowMs int64) (AppendResult, error)
	AdvanceAcked(touchpointID, source string, cursor int64) error
	AckedCursors(touchpointID string) (map[string]int64, error)
	AllAckedCursors() (map[string]int64, error)
	LastEventSeq() (uint64, error)
	ReadEventsAfter(after uint64, limit int) ([]*EventRecord, error)
	LookupBySourceCursor(touchpointID, source string, cursor int64) (*EventRecord, error)
	GetConsumerCursor(name string) (uint64, error)
	SetConsumerCursor(name string, seq uint64) error
	AllConsumerCursors() (map[string]uint64, error)
}

func Open(path string) (*Store, error) {
	bb, err := openBolt(path)
	if err != nil {
		return nil, err
	}
	st := &Store{backend: bb}
	if err := st.Update(MigrateLegacyEventScopeTx); err != nil {
		_ = bb.Close()
		return nil, err
	}
	return st, nil
}

func OpenReadOnly(path string) (*Store, error) {
	bb, err := openBoltReadOnly(path)
	if err != nil {
		return nil, err
	}
	return &Store{backend: bb}, nil
}

func NewWithBackend(backend Backend) *Store {
	return &Store{backend: backend}
}

func (s *Store) Backend() Backend {
	if s == nil {
		return nil
	}
	return s.backend
}

func (s *Store) Close() error {
	if s == nil || s.backend == nil {
		return nil
	}
	return s.backend.Close()
}

func (s *Store) Path() string {
	if s == nil || s.backend == nil {
		return ""
	}
	return s.backend.Path()
}

func (s *Store) Update(fn func(*Tx) error) error {
	if s == nil || s.backend == nil {
		return errors.New("store not open")
	}
	return s.backend.Update(fn)
}

func (s *Store) View(fn func(*Tx) error) error {
	if s == nil || s.backend == nil {
		return errors.New("store not open")
	}
	return s.backend.View(fn)
}

func (s *Store) AcquireConsumerLease(name, owner string, ttl time.Duration) (bool, error) {
	if s == nil || s.backend == nil {
		return false, errors.New("store not open")
	}
	if lb, ok := s.backend.(LeaseBackend); ok {
		return lb.AcquireConsumerLease(name, owner, ttl.Milliseconds())
	}
	return true, nil
}

func (s *Store) ReleaseConsumerLease(name, owner string) error {
	if s == nil || s.backend == nil {
		return errors.New("store not open")
	}
	if lb, ok := s.backend.(LeaseBackend); ok {
		return lb.ReleaseConsumerLease(name, owner)
	}
	return nil
}

func (s *Store) AdvanceConsumerCursor(name, owner string, seq uint64) (bool, error) {
	if s == nil || s.backend == nil {
		return false, errors.New("store not open")
	}
	if fb, ok := s.backend.(FencedLeaseBackend); ok {
		return fb.AdvanceConsumerCursor(name, owner, seq)
	}
	err := s.Update(func(tx *Tx) error {
		b := tx.Bucket([]byte(BConsumers))
		cur := DecodeBE64(b.Get([]byte(name)))
		if seq <= cur {
			return nil
		}
		return b.Put([]byte(name), be64(seq))
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) ClaimKey(bucket, key string, value []byte) (bool, error) {
	if s == nil || s.backend == nil {
		return false, errors.New("store not open")
	}
	claimed := false
	err := s.Update(func(tx *Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil || b.Get([]byte(key)) != nil {
			return nil
		}
		if err := b.Put([]byte(key), append([]byte(nil), value...)); err != nil {
			return err
		}
		claimed = true
		return nil
	})
	return claimed, err
}

func (s *Store) ReleaseKey(bucket, key string) error {
	if s == nil || s.backend == nil {
		return errors.New("store not open")
	}
	return s.Update(func(tx *Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return nil
		}
		return b.Delete([]byte(key))
	})
}

func createFile(path string) (*os.File, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	return os.Create(path)
}

func PutJSON(b *Bucket, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.Put([]byte(key), raw)
}

func GetJSON(b *Bucket, key string, v any) (bool, error) {
	raw := b.Get([]byte(key))
	if raw == nil {
		return false, nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return false, err
	}
	return true, nil
}

func MarshalProto(m proto.Message) ([]byte, error) {
	return protojson.MarshalOptions{UseProtoNames: true}.Marshal(m)
}

func UnmarshalProto(raw []byte, m proto.Message) error {
	return protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(raw, m)
}

type EventRecord struct {
	Seq          uint64          `json:"seq"`
	ReceivedAtMs int64           `json:"received_at_ms"`
	Event        json.RawMessage `json:"event"`
}

func (r *EventRecord) EventPB() (*pb.Event, error) {
	ev := &pb.Event{}
	if err := UnmarshalProto(r.Event, ev); err != nil {
		return nil, err
	}
	return ev, nil
}

type DedupRecord struct {
	Seq         uint64 `json:"seq"`
	Source      string `json:"source"`
	Cursor      int64  `json:"cursor"`
	ExpiresAtMs int64  `json:"expires_at_ms"`
}

func be64(v uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, v)
	return b
}

func DecodeBE64(b []byte) uint64 {
	if len(b) != 8 {
		return 0
	}
	return binary.BigEndian.Uint64(b)
}

func LegacyEventSrcKey(source string, cursor int64) []byte {
	k := make([]byte, 0, len(source)+1+8)
	k = append(k, []byte(source)...)
	k = append(k, 0)
	k = append(k, be64(uint64(cursor))...)
	return k
}

func EventSrcKey(touchpointID, source string, cursor int64) []byte {
	k := make([]byte, 0, len(touchpointID)+1+len(source)+1+8)
	k = append(k, []byte(touchpointID)...)
	k = append(k, 0)
	k = append(k, []byte(source)...)
	k = append(k, 0)
	k = append(k, be64(uint64(cursor))...)
	return k
}

func AckedKey(touchpointID, source string) []byte {
	k := make([]byte, 0, len(touchpointID)+1+len(source))
	k = append(k, []byte(touchpointID)...)
	k = append(k, 0)
	k = append(k, []byte(source)...)
	return k
}

func SplitAckedKey(key []byte) (string, string, bool) {
	pos := -1
	for i, b := range key {
		if b == 0 {
			pos = i
			break
		}
	}
	if pos < 0 {
		return "", "", false
	}
	return string(key[:pos]), string(key[pos+1:]), true
}

func isLegacyEventSrcKey(key []byte) bool {
	if len(key) < 9 || key[len(key)-9] != 0 {
		return false
	}
	for _, b := range key[:len(key)-9] {
		if b == 0 {
			return false
		}
	}
	return true
}

func advanceAckedBucket(acked *Bucket, touchpointID, source string, cursor int64) error {
	key := AckedKey(touchpointID, source)
	cur := int64(DecodeBE64(acked.Get(key)))
	if cursor > cur {
		return acked.Put(key, be64(uint64(cursor)))
	}
	return nil
}

func legacyDuplicateSeq(events, srcIdx *Bucket, touchpointID string, ev *pb.Event) (uint64, bool, error) {
	v := srcIdx.Get(LegacyEventSrcKey(ev.Source, ev.Cursor))
	if v == nil {
		return 0, false, nil
	}
	raw := events.Get(v)
	if raw == nil {
		return 0, false, nil
	}
	var rec EventRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return 0, false, err
	}
	existing, err := rec.EventPB()
	if err != nil {
		return 0, false, nil
	}
	if existing.TouchpointId != touchpointID || existing.Source != ev.Source || existing.Cursor != ev.Cursor {
		return 0, false, nil
	}
	return DecodeBE64(v), true, nil
}

func collectLegacyAckedKeys(acked *Bucket) ([][]byte, error) {
	out := [][]byte{}
	err := acked.ForEach(func(k, v []byte) error {
		if _, _, ok := SplitAckedKey(k); !ok {
			out = append(out, append([]byte(nil), k...))
		}
		return nil
	})
	return out, err
}

func collectLegacyEventSrcKeys(srcIdx *Bucket) ([][]byte, error) {
	out := [][]byte{}
	err := srcIdx.ForEach(func(k, v []byte) error {
		if isLegacyEventSrcKey(k) {
			out = append(out, append([]byte(nil), k...))
		}
		return nil
	})
	return out, err
}

func rebuildEventScope(events, srcIdx *Bucket) (map[string]int64, map[string]map[string]bool, error) {
	perKey := map[string]int64{}
	tpBySource := map[string]map[string]bool{}
	err := events.ForEach(func(k, v []byte) error {
		var rec EventRecord
		if err := json.Unmarshal(v, &rec); err != nil {
			return nil
		}
		ev, err := rec.EventPB()
		if err != nil || ev.Source == "" || ev.Cursor <= 0 {
			return nil
		}
		if err := srcIdx.Put(EventSrcKey(ev.TouchpointId, ev.Source, ev.Cursor), be64(rec.Seq)); err != nil {
			return err
		}
		ak := string(AckedKey(ev.TouchpointId, ev.Source))
		if ev.Cursor > perKey[ak] {
			perKey[ak] = ev.Cursor
		}
		if tpBySource[ev.Source] == nil {
			tpBySource[ev.Source] = map[string]bool{}
		}
		tpBySource[ev.Source][ev.TouchpointId] = true
		return nil
	})
	return perKey, tpBySource, err
}

func attributeLegacyAcked(acked *Bucket, legacyAcked [][]byte, perKey map[string]int64, tpBySource map[string]map[string]bool) error {
	for _, k := range legacyAcked {
		source := string(k)
		cur := int64(DecodeBE64(acked.Get(k)))
		tps := tpBySource[source]
		if len(tps) == 1 {
			for tp := range tps {
				ak := string(AckedKey(tp, source))
				if cur > perKey[ak] {
					perKey[ak] = cur
				}
			}
		}
		if err := acked.Delete(k); err != nil {
			return err
		}
	}
	return nil
}

func applyScopedAcked(acked *Bucket, perKey map[string]int64) error {
	for k, cur := range perKey {
		if int64(DecodeBE64(acked.Get([]byte(k)))) < cur {
			if err := acked.Put([]byte(k), be64(uint64(cur))); err != nil {
				return err
			}
		}
	}
	return nil
}

func deleteBucketKeys(b *Bucket, keys [][]byte) error {
	for _, k := range keys {
		if err := b.Delete(k); err != nil {
			return err
		}
	}
	return nil
}

func MigrateLegacyEventScopeTx(tx *Tx) error {
	acked := tx.Bucket([]byte(BAcked))
	srcIdx := tx.Bucket([]byte(BEventSrc))
	events := tx.Bucket([]byte(BEvents))
	if acked == nil || srcIdx == nil || events == nil {
		return nil
	}
	legacyAcked, err := collectLegacyAckedKeys(acked)
	if err != nil || len(legacyAcked) == 0 {
		return err
	}
	legacySrc, err := collectLegacyEventSrcKeys(srcIdx)
	if err != nil {
		return err
	}
	perKey, tpBySource, err := rebuildEventScope(events, srcIdx)
	if err != nil {
		return err
	}
	if err := attributeLegacyAcked(acked, legacyAcked, perKey, tpBySource); err != nil {
		return err
	}
	if err := applyScopedAcked(acked, perKey); err != nil {
		return err
	}
	return deleteBucketKeys(srcIdx, legacySrc)
}

type AppendResult struct {
	Record      *EventRecord
	Duplicate   bool
	DupReason   string
	ExistingSeq uint64
}

func cursorDuplicateSeq(events, srcIdx *Bucket, touchpointID string, ev *pb.Event) (uint64, bool, error) {
	key := EventSrcKey(touchpointID, ev.Source, ev.Cursor)
	if v := srcIdx.Get(key); v != nil {
		return DecodeBE64(v), true, nil
	}
	seq, ok, err := legacyDuplicateSeq(events, srcIdx, touchpointID, ev)
	if err != nil || !ok {
		return 0, false, err
	}
	if err := srcIdx.Put(key, be64(seq)); err != nil {
		return 0, false, err
	}
	return seq, true, nil
}

func dedupKeyDuplicateSeq(dedup *Bucket, ev *pb.Event, nowMs int64) (uint64, bool, error) {
	if ev.DedupKey == "" {
		return 0, false, nil
	}
	v := dedup.Get([]byte(ev.DedupKey))
	if v == nil {
		return 0, false, nil
	}
	var d DedupRecord
	if err := json.Unmarshal(v, &d); err != nil {
		return 0, false, err
	}
	if d.ExpiresAtMs <= nowMs {
		return 0, false, nil
	}
	return d.Seq, true, nil
}

func recordDedupKey(dedup *Bucket, ev *pb.Event, seq uint64, nowMs int64, dedupWindowMs int64) error {
	if ev.DedupKey == "" {
		return nil
	}
	d := DedupRecord{Seq: seq, Source: ev.Source, Cursor: ev.Cursor, ExpiresAtMs: nowMs + dedupWindowMs}
	return PutJSON(dedup, ev.DedupKey, d)
}

func appendEventTx(tx *Tx, touchpointID string, ev *pb.Event, raw []byte, nowMs int64, dedupWindowMs int64) (AppendResult, error) {
	var res AppendResult
	meta := tx.Bucket([]byte(BMeta))
	events := tx.Bucket([]byte(BEvents))
	srcIdx := tx.Bucket([]byte(BEventSrc))
	dedup := tx.Bucket([]byte(BDedup))
	acked := tx.Bucket([]byte(BAcked))
	seq, dup, err := cursorDuplicateSeq(events, srcIdx, touchpointID, ev)
	if err != nil {
		return res, err
	}
	if dup {
		res.Duplicate = true
		res.DupReason = "cursor"
		res.ExistingSeq = seq
		return res, advanceAckedBucket(acked, touchpointID, ev.Source, ev.Cursor)
	}
	seq, dup, err = dedupKeyDuplicateSeq(dedup, ev, nowMs)
	if err != nil {
		return res, err
	}
	if dup {
		res.Duplicate = true
		res.DupReason = "dedup_key"
		res.ExistingSeq = seq
		return res, advanceAckedBucket(acked, touchpointID, ev.Source, ev.Cursor)
	}
	seq = DecodeBE64(meta.Get([]byte("evt_seq"))) + 1
	rec := &EventRecord{Seq: seq, ReceivedAtMs: nowMs, Event: raw}
	rawRec, err := json.Marshal(rec)
	if err != nil {
		return res, err
	}
	if err := events.Put(be64(seq), rawRec); err != nil {
		return res, err
	}
	if err := srcIdx.Put(EventSrcKey(touchpointID, ev.Source, ev.Cursor), be64(seq)); err != nil {
		return res, err
	}
	if err := recordDedupKey(dedup, ev, seq, nowMs, dedupWindowMs); err != nil {
		return res, err
	}
	if err := meta.Put([]byte("evt_seq"), be64(seq)); err != nil {
		return res, err
	}
	if err := advanceAckedBucket(acked, touchpointID, ev.Source, ev.Cursor); err != nil {
		return res, err
	}
	res.Record = rec
	return res, nil
}

func (s *Store) AppendEvent(touchpointID string, ev *pb.Event, nowMs int64, dedupWindowMs int64) (AppendResult, error) {
	var res AppendResult
	if ev == nil || ev.Source == "" || ev.Cursor <= 0 {
		return res, errors.New("event requires source and positive cursor")
	}
	if ev.TouchpointId != "" && ev.TouchpointId != touchpointID {
		return res, errors.New("event touchpoint does not match connection scope")
	}
	ev.TouchpointId = touchpointID
	raw, err := MarshalProto(ev)
	if err != nil {
		return res, err
	}
	err = s.Update(func(tx *Tx) error {
		var uerr error
		res, uerr = appendEventTx(tx, touchpointID, ev, raw, nowMs, dedupWindowMs)
		return uerr
	})
	if err != nil {
		return AppendResult{}, err
	}
	return res, nil
}

func (s *Store) AdvanceAcked(touchpointID, source string, cursor int64) error {
	return s.Update(func(tx *Tx) error {
		return advanceAckedBucket(tx.Bucket([]byte(BAcked)), touchpointID, source, cursor)
	})
}

func (s *Store) AckedCursors(touchpointID string) (map[string]int64, error) {
	out := map[string]int64{}
	err := s.View(func(tx *Tx) error {
		return tx.Bucket([]byte(BAcked)).ForEach(func(k, v []byte) error {
			tp, source, ok := SplitAckedKey(k)
			if !ok || tp != touchpointID {
				return nil
			}
			out[source] = int64(DecodeBE64(v))
			return nil
		})
	})
	return out, err
}

func (s *Store) AllAckedCursors() (map[string]int64, error) {
	out := map[string]int64{}
	err := s.View(func(tx *Tx) error {
		return tx.Bucket([]byte(BAcked)).ForEach(func(k, v []byte) error {
			tp, source, ok := SplitAckedKey(k)
			if !ok {
				return nil
			}
			if tp == "" {
				out[source] = int64(DecodeBE64(v))
				return nil
			}
			out[tp+"/"+source] = int64(DecodeBE64(v))
			return nil
		})
	})
	return out, err
}

func (s *Store) BucketCounts(names []string) (map[string]int, error) {
	out := map[string]int{}
	if s == nil || s.backend == nil {
		return out, errors.New("store not open")
	}
	err := s.View(func(tx *Tx) error {
		for _, name := range names {
			b := tx.Bucket([]byte(name))
			if b == nil {
				out[name] = 0
				continue
			}
			count := 0
			if err := b.ForEach(func(k, v []byte) error {
				count++
				return nil
			}); err != nil {
				return err
			}
			out[name] = count
		}
		return nil
	})
	return out, err
}

func (s *Store) LastEventSeq() (uint64, error) {
	var seq uint64
	err := s.View(func(tx *Tx) error {
		seq = DecodeBE64(tx.Bucket([]byte(BMeta)).Get([]byte("evt_seq")))
		return nil
	})
	return seq, err
}

func (s *Store) ReadEventsAfter(after uint64, limit int) ([]*EventRecord, error) {
	if limit <= 0 {
		return nil, nil
	}
	var out []*EventRecord
	err := s.View(func(tx *Tx) error {
		c := tx.Bucket([]byte(BEvents)).Cursor()
		for k, v := c.Seek(be64(after + 1)); k != nil && len(out) < limit; k, v = c.Next() {
			var rec EventRecord
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			out = append(out, &rec)
		}
		return nil
	})
	return out, err
}

func (s *Store) LookupBySourceCursor(touchpointID, source string, cursor int64) (*EventRecord, error) {
	var rec *EventRecord
	err := s.View(func(tx *Tx) error {
		srcIdx := tx.Bucket([]byte(BEventSrc))
		events := tx.Bucket([]byte(BEvents))
		idx := srcIdx.Get(EventSrcKey(touchpointID, source, cursor))
		if idx == nil {
			idx = srcIdx.Get(LegacyEventSrcKey(source, cursor))
		}
		if idx == nil {
			return nil
		}
		v := events.Get(idx)
		if v == nil {
			return nil
		}
		var r EventRecord
		if err := json.Unmarshal(v, &r); err != nil {
			return err
		}
		ev, err := r.EventPB()
		if err != nil || ev.TouchpointId != touchpointID || ev.Source != source || ev.Cursor != cursor {
			return nil
		}
		rec = &r
		return nil
	})
	return rec, err
}

func (s *Store) DedupCount() (int, error) {
	n := 0
	err := s.View(func(tx *Tx) error {
		n = tx.Bucket([]byte(BDedup)).Stats().KeyN
		return nil
	})
	return n, err
}

func (s *Store) GetConsumerCursor(name string) (uint64, error) {
	var seq uint64
	err := s.View(func(tx *Tx) error {
		seq = DecodeBE64(tx.Bucket([]byte(BConsumers)).Get([]byte(name)))
		return nil
	})
	return seq, err
}

func (s *Store) SetConsumerCursor(name string, seq uint64) error {
	return s.Update(func(tx *Tx) error {
		return tx.Bucket([]byte(BConsumers)).Put([]byte(name), be64(seq))
	})
}

func (s *Store) AllConsumerCursors() (map[string]uint64, error) {
	out := map[string]uint64{}
	err := s.View(func(tx *Tx) error {
		return tx.Bucket([]byte(BConsumers)).ForEach(func(k, v []byte) error {
			out[string(k)] = DecodeBE64(v)
			return nil
		})
	})
	return out, err
}
