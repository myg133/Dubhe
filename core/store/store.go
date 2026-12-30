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
	AppendEvent(ev *pb.Event, nowMs int64, dedupWindowMs int64) (AppendResult, error)
	AdvanceAcked(source string, cursor int64) error
	AckedCursors() (map[string]int64, error)
	LastEventSeq() (uint64, error)
	ReadEventsAfter(after uint64, limit int) ([]*EventRecord, error)
	LookupBySourceCursor(source string, cursor int64) (*EventRecord, error)
	GetConsumerCursor(name string) (uint64, error)
	SetConsumerCursor(name string, seq uint64) error
	AllConsumerCursors() (map[string]uint64, error)
}

func Open(path string) (*Store, error) {
	bb, err := openBolt(path)
	if err != nil {
		return nil, err
	}
	return &Store{backend: bb}, nil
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

func srcCursorKey(source string, cursor int64) []byte {
	k := make([]byte, 0, len(source)+1+8)
	k = append(k, []byte(source)...)
	k = append(k, 0)
	k = append(k, be64(uint64(cursor))...)
	return k
}

type AppendResult struct {
	Record      *EventRecord
	Duplicate   bool
	DupReason   string
	ExistingSeq uint64
}

func (s *Store) AppendEvent(ev *pb.Event, nowMs int64, dedupWindowMs int64) (AppendResult, error) {
	var res AppendResult
	if ev.Source == "" || ev.Cursor <= 0 {
		return res, errors.New("event requires source and positive cursor")
	}
	raw, err := MarshalProto(ev)
	if err != nil {
		return res, err
	}
	err = s.Update(func(tx *Tx) error {
		meta := tx.Bucket([]byte(BMeta))
		events := tx.Bucket([]byte(BEvents))
		srcIdx := tx.Bucket([]byte(BEventSrc))
		dedup := tx.Bucket([]byte(BDedup))

		if v := srcIdx.Get(srcCursorKey(ev.Source, ev.Cursor)); v != nil {
			res.Duplicate = true
			res.DupReason = "cursor"
			res.ExistingSeq = DecodeBE64(v)
			return nil
		}

		if ev.DedupKey != "" {
			if v := dedup.Get([]byte(ev.DedupKey)); v != nil {
				var d DedupRecord
				if err := json.Unmarshal(v, &d); err != nil {
					return err
				}
				if d.ExpiresAtMs > nowMs {
					res.Duplicate = true
					res.DupReason = "dedup_key"
					res.ExistingSeq = d.Seq
					return nil
				}
			}
		}

		seq := DecodeBE64(meta.Get([]byte("evt_seq"))) + 1
		rec := &EventRecord{Seq: seq, ReceivedAtMs: nowMs, Event: raw}
		rawRec, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if err := events.Put(be64(seq), rawRec); err != nil {
			return err
		}
		if err := srcIdx.Put(srcCursorKey(ev.Source, ev.Cursor), be64(seq)); err != nil {
			return err
		}
		if ev.DedupKey != "" {
			d := DedupRecord{Seq: seq, Source: ev.Source, Cursor: ev.Cursor, ExpiresAtMs: nowMs + dedupWindowMs}
			if err := PutJSON(dedup, ev.DedupKey, d); err != nil {
				return err
			}
		}
		if err := meta.Put([]byte("evt_seq"), be64(seq)); err != nil {
			return err
		}
		acked := tx.Bucket([]byte(BAcked))
		cur := int64(DecodeBE64(acked.Get([]byte(ev.Source))))
		if ev.Cursor > cur {
			if err := acked.Put([]byte(ev.Source), be64(uint64(ev.Cursor))); err != nil {
				return err
			}
		}
		res.Record = rec
		return nil
	})
	if err != nil {
		return AppendResult{}, err
	}
	return res, nil
}

func (s *Store) AdvanceAcked(source string, cursor int64) error {
	return s.Update(func(tx *Tx) error {
		b := tx.Bucket([]byte(BAcked))
		cur := int64(DecodeBE64(b.Get([]byte(source))))
		if cursor > cur {
			return b.Put([]byte(source), be64(uint64(cursor)))
		}
		return nil
	})
}

func (s *Store) AckedCursors() (map[string]int64, error) {
	out := map[string]int64{}
	err := s.View(func(tx *Tx) error {
		return tx.Bucket([]byte(BAcked)).ForEach(func(k, v []byte) error {
			out[string(k)] = int64(DecodeBE64(v))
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

func (s *Store) LookupBySourceCursor(source string, cursor int64) (*EventRecord, error) {
	var rec *EventRecord
	err := s.View(func(tx *Tx) error {
		idx := tx.Bucket([]byte(BEventSrc)).Get(srcCursorKey(source, cursor))
		if idx == nil {
			return nil
		}
		v := tx.Bucket([]byte(BEvents)).Get(idx)
		if v == nil {
			return nil
		}
		var r EventRecord
		if err := json.Unmarshal(v, &r); err != nil {
			return err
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
