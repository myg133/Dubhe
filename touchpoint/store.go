package touchpoint

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"time"

	"go.etcd.io/bbolt"

	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	tbMeta        = "meta"
	tbKv          = "kv"
	tbCursors     = "cursors"
	tbUnacked     = "unacked"
	tbEventLog    = "event_log"
	tbEventLogIdx = "event_log_idx"
	tbIdem        = "idem"
	tbReceipts    = "receipts"
	tbGrants      = "bounded_grants"
)

var touchpointBuckets = []string{tbMeta, tbKv, tbCursors, tbUnacked, tbEventLog, tbEventLogIdx, tbIdem, tbReceipts, tbGrants}

type Store struct {
	db *bbolt.DB
}

func OpenStore(path string) (*Store, error) {
	db, err := bbolt.Open(path, 0o600, &bbolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		return nil, err
	}
	if err := db.Update(func(tx *bbolt.Tx) error {
		for _, name := range touchpointBuckets {
			if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Writable() error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(tbKv))
		if b == nil {
			return fmt.Errorf("touchpoint store: kv bucket missing")
		}
		key := []byte("__health_probe__")
		if err := b.Put(key, []byte("1")); err != nil {
			return err
		}
		return b.Delete(key)
	})
}

func tpBe64(v uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, v)
	return b
}

func tpDecodeBE64(b []byte) uint64 {
	if len(b) != 8 {
		return 0
	}
	return binary.BigEndian.Uint64(b)
}

func tpKey(source string, cursor int64) []byte {
	k := make([]byte, 0, len(source)+1+8)
	k = append(k, []byte(source)...)
	k = append(k, 0)
	k = append(k, tpBe64(uint64(cursor))...)
	return k
}

func tpPutJSON(b *bbolt.Bucket, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.Put([]byte(key), raw)
}

func tpGetJSON(b *bbolt.Bucket, key string, v any) (bool, error) {
	raw := b.Get([]byte(key))
	if raw == nil {
		return false, nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return false, err
	}
	return true, nil
}

type IdemRecord struct {
	ArgsDigest  string          `json:"args_digest"`
	Outcome     string          `json:"outcome"`
	ReceiptID   string          `json:"receipt_id"`
	ReceiptJSON json.RawMessage `json:"receipt_json"`
	CreatedAtMs int64           `json:"created_at_ms"`
}

func (r *IdemRecord) ReceiptPB() (*pb.Receipt, error) {
	rc := &pb.Receipt{}
	if err := tpUnmarshalProto(r.ReceiptJSON, rc); err != nil {
		return nil, err
	}
	return rc, nil
}

type eventLogRecord struct {
	Seq         uint64          `json:"seq"`
	Source      string          `json:"source"`
	Cursor      int64           `json:"cursor"`
	Event       json.RawMessage `json:"event"`
	CreatedAtMs int64           `json:"created_at_ms,omitempty"`
}

type AppendEventInfo struct {
	Dropped         int
	IncomingDropped bool
}

func tpPriorityRank(p pb.Event_Priority) int {
	switch p {
	case pb.Event_LOW:
		return 1
	case pb.Event_HIGH:
		return 3
	case pb.Event_CRITICAL:
		return 4
	default:
		return 2
	}
}

func (s *Store) AppendEvent(source string, build func(cursor int64) (*pb.Event, error), maxLog, maxUnacked int) (*pb.Event, AppendEventInfo, error) {
	var out *pb.Event
	var info AppendEventInfo
	err := s.db.Update(func(tx *bbolt.Tx) error {
		meta := tx.Bucket([]byte(tbMeta))
		cursors := tx.Bucket([]byte(tbCursors))
		unacked := tx.Bucket([]byte(tbUnacked))
		logB := tx.Bucket([]byte(tbEventLog))
		idx := tx.Bucket([]byte(tbEventLogIdx))

		cursor := int64(tpDecodeBE64(cursors.Get([]byte(source)))) + 1
		ev, err := build(cursor)
		if err != nil {
			return err
		}
		ev.Cursor = cursor
		if ev.DedupKey == "" {
			ev.DedupKey = sign.DigestBytes([]byte(ev.Source + "|" + ev.EntityId + "|" + fmt.Sprint(cursor)))
		}
		if maxUnacked > 0 {
			type entry struct {
				key []byte
				ev  *pb.Event
			}
			var entries []entry
			c := unacked.Cursor()
			for k, v := c.First(); k != nil; k, v = c.Next() {
				e := &pb.Event{}
				if err := tpUnmarshalProto(v, e); err != nil {
					continue
				}
				entries = append(entries, entry{key: append([]byte(nil), k...), ev: e})
			}
			if len(entries) >= maxUnacked {
				inRank := tpPriorityRank(ev.Priority)
				victim := -1
				victimRank := 99
				var victimCursor int64
				for i, it := range entries {
					r := tpPriorityRank(it.ev.Priority)
					if r > 2 {
						continue
					}
					if r < victimRank || (r == victimRank && it.ev.Cursor < victimCursor) {
						victim = i
						victimRank = r
						victimCursor = it.ev.Cursor
					}
				}
				if inRank <= 2 {
					if victim >= 0 && victimRank <= inRank {
						if err := unacked.Delete(entries[victim].key); err != nil {
							return err
						}
						info.Dropped++
					} else {
						info.IncomingDropped = true
						return nil
					}
				} else if victim >= 0 {
					if err := unacked.Delete(entries[victim].key); err != nil {
						return err
					}
					info.Dropped++
				}
			}
		}
		raw, err := tpMarshalProto(ev)
		if err != nil {
			return err
		}
		if err := unacked.Put(tpKey(source, cursor), raw); err != nil {
			return err
		}
		if err := cursors.Put([]byte(source), tpBe64(uint64(cursor))); err != nil {
			return err
		}
		seq := tpDecodeBE64(meta.Get([]byte("log_seq"))) + 1
		rec := eventLogRecord{Seq: seq, Source: source, Cursor: cursor, Event: raw, CreatedAtMs: ev.OccurredAtMs}
		if rec.CreatedAtMs == 0 {
			rec.CreatedAtMs = time.Now().UnixMilli()
		}
		recRaw, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if err := logB.Put(tpBe64(seq), recRaw); err != nil {
			return err
		}
		if err := idx.Put(tpKey(source, cursor), tpBe64(seq)); err != nil {
			return err
		}
		logCount := tpDecodeBE64(meta.Get([]byte("log_count"))) + 1
		if err := meta.Put([]byte("log_seq"), tpBe64(seq)); err != nil {
			return err
		}
		if err := meta.Put([]byte("log_count"), tpBe64(logCount)); err != nil {
			return err
		}

		if maxLog > 0 && int(logCount) > maxLog {
			c := logB.Cursor()
			for k, v := c.First(); k != nil && int(logCount) > maxLog; k, v = c.Next() {
				var old eventLogRecord
				if err := json.Unmarshal(v, &old); err != nil {
					break
				}
				_ = c.Delete()
				_ = idx.Delete(tpKey(old.Source, old.Cursor))
				logCount--
			}
			if err := meta.Put([]byte("log_count"), tpBe64(logCount)); err != nil {
				return err
			}
		}
		out = ev
		return nil
	})
	if err != nil {
		return nil, info, err
	}
	return out, info, nil
}

func (s *Store) UnackedEvents() ([]*pb.Event, error) {
	var out []*pb.Event
	err := s.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket([]byte(tbUnacked)).ForEach(func(k, v []byte) error {
			ev := &pb.Event{}
			if err := tpUnmarshalProto(v, ev); err != nil {
				return err
			}
			out = append(out, ev)
			return nil
		})
	})
	return out, err
}

func (s *Store) PruneUnacked(acked map[string]int64) (int, error) {
	if len(acked) == 0 {
		return 0, nil
	}
	removed := 0
	err := s.db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(tbUnacked))
		kv := tx.Bucket([]byte(tbKv))
		c := b.Cursor()
		var delKeys [][]byte
		for k, v := c.First(); k != nil; k, v = c.Next() {
			var ev pb.Event
			if err := tpUnmarshalProto(v, &ev); err != nil {
				continue
			}
			if ac, ok := acked[ev.Source]; ok && ev.Cursor <= ac {
				delKeys = append(delKeys, append([]byte(nil), k...))
			}
		}
		for _, k := range delKeys {
			if err := b.Delete(k); err != nil {
				return err
			}
			removed++
		}
		for src, cur := range acked {
			_ = kv.Put([]byte("acked:"+src), tpBe64(uint64(cur)))
		}
		return nil
	})
	return removed, err
}

func (s *Store) UnackedCount() int {
	n := 0
	_ = s.db.View(func(tx *bbolt.Tx) error {
		n = tx.Bucket([]byte(tbUnacked)).Stats().KeyN
		return nil
	})
	return n
}

func (s *Store) LastCursors() map[string]int64 {
	out := map[string]int64{}
	_ = s.db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket([]byte(tbCursors)).ForEach(func(k, v []byte) error {
			out[string(k)] = int64(tpDecodeBE64(v))
			return nil
		})
	})
	return out
}

func (s *Store) EventLogRange(source string, from, to int64) ([]*pb.Event, error) {
	var out []*pb.Event
	if from <= 0 || to < from {
		return out, nil
	}
	err := s.db.View(func(tx *bbolt.Tx) error {
		idx := tx.Bucket([]byte(tbEventLogIdx))
		logB := tx.Bucket([]byte(tbEventLog))
		c := idx.Cursor()
		start := tpKey(source, from)
		end := tpKey(source, to)
		for k, v := c.Seek(start); k != nil; k, v = c.Next() {

			if len(k) < len(source)+1 || string(k[:len(source)+1]) != source+"\x00" {
				break
			}
			if string(k) > string(end) {
				break
			}
			raw := logB.Get(v)
			if raw == nil {
				continue
			}
			var rec eventLogRecord
			if err := json.Unmarshal(raw, &rec); err != nil {
				continue
			}
			ev := &pb.Event{}
			if err := tpUnmarshalProto(rec.Event, ev); err != nil {
				continue
			}
			out = append(out, ev)
		}
		return nil
	})
	return out, err
}

func (s *Store) GetIdem(key string) (*IdemRecord, bool, error) {
	var rec IdemRecord
	var found bool
	err := s.db.View(func(tx *bbolt.Tx) error {
		var err error
		found, err = tpGetJSON(tx.Bucket([]byte(tbIdem)), key, &rec)
		return err
	})
	if err != nil || !found {
		return nil, found, err
	}
	return &rec, true, nil
}

func (s *Store) SaveIdem(key string, rec *IdemRecord) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		if err := tpPutJSON(tx.Bucket([]byte(tbIdem)), key, rec); err != nil {
			return err
		}
		if rec.ReceiptID != "" {
			return tx.Bucket([]byte(tbReceipts)).Put([]byte(rec.ReceiptID), rec.ReceiptJSON)
		}
		return nil
	})
}

func (s *Store) GetKV(key string) (string, bool) {
	var val string
	found := false
	_ = s.db.View(func(tx *bbolt.Tx) error {
		if raw := tx.Bucket([]byte(tbKv)).Get([]byte(key)); raw != nil {
			val = string(raw)
			found = true
		}
		return nil
	})
	return val, found
}

func (s *Store) PutKV(key, value string) error {
	return s.db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket([]byte(tbKv)).Put([]byte(key), []byte(value))
	})
}

type CleanupStats struct {
	UnackedPruned       int `json:"unacked_pruned"`
	EventLogPruned      int `json:"event_log_pruned"`
	IdemPruned          int `json:"idem_pruned"`
	ReceiptsPruned      int `json:"receipts_pruned"`
	SkillVersionsPruned int `json:"skill_versions_pruned"`
}

func (s *Store) Cleanup(nowMs, idemRetentionDays, receiptRetentionDays, eventRetentionDays int64) (CleanupStats, error) {
	var stats CleanupStats
	const dayMs int64 = 86_400_000
	err := s.db.Update(func(tx *bbolt.Tx) error {
		kv := tx.Bucket([]byte(tbKv))
		unacked := tx.Bucket([]byte(tbUnacked))
		acked := map[string]int64{}
		_ = kv.ForEach(func(k, v []byte) error {
			ks := string(k)
			if len(ks) > len("acked:") && ks[:len("acked:")] == "acked:" && len(v) == 8 {
				acked[ks[len("acked:"):]] = int64(tpDecodeBE64(v))
			}
			return nil
		})
		uck := unacked.Cursor()
		var unackedDel [][]byte
		for k, v := uck.First(); k != nil; k, v = uck.Next() {
			var ev pb.Event
			if err := tpUnmarshalProto(v, &ev); err != nil {
				continue
			}
			if ac, ok := acked[ev.Source]; ok && ev.Cursor <= ac {
				unackedDel = append(unackedDel, append([]byte(nil), k...))
			}
		}
		for _, k := range unackedDel {
			if err := unacked.Delete(k); err != nil {
				return err
			}
			stats.UnackedPruned++
		}

		if eventRetentionDays >= 0 {
			cutoff := nowMs - eventRetentionDays*dayMs
			logB := tx.Bucket([]byte(tbEventLog))
			idx := tx.Bucket([]byte(tbEventLogIdx))
			meta := tx.Bucket([]byte(tbMeta))
			logCount := tpDecodeBE64(meta.Get([]byte("log_count")))
			lc := logB.Cursor()
			var logDel [][2]any
			for k, v := lc.First(); k != nil; k, v = lc.Next() {
				var rec eventLogRecord
				if err := json.Unmarshal(v, &rec); err != nil {
					continue
				}
				ts := rec.CreatedAtMs
				if ts == 0 {
					ev := &pb.Event{}
					if err := tpUnmarshalProto(rec.Event, ev); err == nil {
						ts = ev.OccurredAtMs
					}
				}
				if ts > 0 && ts <= cutoff {
					logDel = append(logDel, [2]any{append([]byte(nil), k...), rec})
				}
			}
			for _, item := range logDel {
				key := item[0].([]byte)
				rec := item[1].(eventLogRecord)
				if err := logB.Delete(key); err != nil {
					return err
				}
				_ = idx.Delete(tpKey(rec.Source, rec.Cursor))
				if logCount > 0 {
					logCount--
				}
				stats.EventLogPruned++
			}
			if len(logDel) > 0 {
				if err := meta.Put([]byte("log_count"), tpBe64(logCount)); err != nil {
					return err
				}
			}
		}

		survivingReceipts := map[string]bool{}
		if idemRetentionDays >= 0 {
			cutoff := nowMs - idemRetentionDays*dayMs
			idemB := tx.Bucket([]byte(tbIdem))
			ic := idemB.Cursor()
			var del [][]byte
			for k, v := ic.First(); k != nil; k, v = ic.Next() {
				var rec IdemRecord
				if err := json.Unmarshal(v, &rec); err != nil {
					continue
				}
				if rec.CreatedAtMs > 0 && rec.CreatedAtMs <= cutoff {
					del = append(del, append([]byte(nil), k...))
				} else if rec.ReceiptID != "" {
					survivingReceipts[rec.ReceiptID] = true
				}
			}
			for _, k := range del {
				if err := idemB.Delete(k); err != nil {
					return err
				}
				stats.IdemPruned++
			}
		} else {
			_ = tx.Bucket([]byte(tbIdem)).ForEach(func(k, v []byte) error {
				var rec IdemRecord
				if json.Unmarshal(v, &rec) == nil && rec.ReceiptID != "" {
					survivingReceipts[rec.ReceiptID] = true
				}
				return nil
			})
		}

		if receiptRetentionDays >= 0 {
			cutoff := nowMs - receiptRetentionDays*dayMs
			rb := tx.Bucket([]byte(tbReceipts))
			var keys [][]byte
			var vals [][]byte
			_ = rb.ForEach(func(k, v []byte) error {
				keys = append(keys, append([]byte(nil), k...))
				vals = append(vals, append([]byte(nil), v...))
				return nil
			})
			var del [][]byte
			for i, k := range keys {
				rid := string(k)
				if survivingReceipts[rid] {
					continue
				}
				var r pb.Receipt
				if err := tpUnmarshalProto(vals[i], &r); err != nil {
					continue
				}
				ts := r.FinishedAtMs
				if ts == 0 {
					ts = r.StartedAtMs
				}
				if ts > 0 && ts <= cutoff {
					del = append(del, k)
				}
			}
			for _, k := range del {
				if err := rb.Delete(k); err != nil {
					return err
				}
				stats.ReceiptsPruned++
			}
		}
		return nil
	})
	return stats, err
}
