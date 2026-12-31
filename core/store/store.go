package store

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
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
	AllAckedCursors() (map[string]map[string]int64, error)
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
	Seq          uint64 `json:"seq"`
	TouchpointID string `json:"touchpoint_id,omitempty"`
	Source       string `json:"source"`
	Cursor       int64  `json:"cursor"`
	ExpiresAtMs  int64  `json:"expires_at_ms"`
	Scoped       bool   `json:"scoped,omitempty"`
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

const dedupStorageKeyMagic = 0x1e

func DedupStorageKey(touchpointID, dedupKey string) []byte {
	prefix := strconv.Itoa(len(touchpointID)) + ":"
	k := make([]byte, 0, 1+len(prefix)+len(touchpointID)+len(dedupKey))
	k = append(k, dedupStorageKeyMagic)
	k = append(k, prefix...)
	k = append(k, touchpointID...)
	k = append(k, dedupKey...)
	return k
}

func SplitDedupStorageKey(key []byte) (string, string, bool) {
	if len(key) < 3 || key[0] != dedupStorageKeyMagic {
		return "", "", false
	}
	key = key[1:]
	i := 0
	for i < len(key) && key[i] >= '0' && key[i] <= '9' {
		i++
	}
	if i == 0 || i >= len(key) || key[i] != ':' {
		return "", "", false
	}
	n, err := strconv.Atoi(string(key[:i]))
	if err != nil || n < 0 {
		return "", "", false
	}
	rest := key[i+1:]
	if len(rest) < n {
		return "", "", false
	}
	return string(rest[:n]), string(rest[n:]), true
}

func ValidScopeName(s string, allowEmpty bool) bool {
	if s == "" {
		return allowEmpty
	}
	if len(s) > 256 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func validateScopeInputs(touchpointID, source string) error {
	if !ValidScopeName(touchpointID, true) {
		return errors.New("invalid touchpoint_id")
	}
	if !ValidScopeName(source, false) {
		return errors.New("invalid source")
	}
	return nil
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

type scopeBucket interface {
	Get(key []byte) []byte
	Put(key, value []byte) error
	Delete(key []byte) error
	ForEach(fn func(k, v []byte) error) error
}

type snapshotBucket struct {
	all  map[string]map[string][]byte
	name string
}

func (b *snapshotBucket) rows() map[string][]byte {
	return b.all[b.name]
}

func (b *snapshotBucket) ensure() map[string][]byte {
	m := b.all[b.name]
	if m == nil {
		m = map[string][]byte{}
		b.all[b.name] = m
	}
	return m
}

func (b *snapshotBucket) Get(key []byte) []byte {
	rows := b.rows()
	if rows == nil {
		return nil
	}
	return rows[string(key)]
}

func (b *snapshotBucket) Put(key, value []byte) error {
	b.ensure()[string(key)] = append([]byte(nil), value...)
	return nil
}

func (b *snapshotBucket) Delete(key []byte) error {
	rows := b.rows()
	if rows == nil {
		return nil
	}
	delete(rows, string(key))
	return nil
}

func (b *snapshotBucket) ForEach(fn func(k, v []byte) error) error {
	rows := b.rows()
	if rows == nil {
		return nil
	}
	for k, v := range rows {
		if err := fn([]byte(k), v); err != nil {
			return err
		}
	}
	return nil
}

func NormalizeLegacyEventScopeSnapshot(buckets map[string]map[string][]byte) error {
	if buckets == nil {
		return nil
	}
	return migrateEventScope(
		&snapshotBucket{all: buckets, name: BAcked},
		&snapshotBucket{all: buckets, name: BEventSrc},
		&snapshotBucket{all: buckets, name: BEvents},
		&snapshotBucket{all: buckets, name: BDedup},
		&snapshotBucket{all: buckets, name: BKv},
	)
}

func advanceAckedBucket(acked scopeBucket, touchpointID, source string, cursor int64) error {
	key := AckedKey(touchpointID, source)
	cur := int64(DecodeBE64(acked.Get(key)))
	if cursor > cur {
		return acked.Put(key, be64(uint64(cursor)))
	}
	return nil
}

func duplicateSeqFromIndex(events scopeBucket, idx []byte, touchpointID string, ev *pb.Event) (uint64, bool, error) {
	if idx == nil {
		return 0, false, nil
	}
	raw := events.Get(idx)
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
	if existing.Source != ev.Source || existing.Cursor != ev.Cursor {
		return 0, false, nil
	}
	if existing.TouchpointId != "" && existing.TouchpointId != touchpointID {
		return 0, false, nil
	}
	return DecodeBE64(idx), true, nil
}

func collectLegacyAckedKeys(acked scopeBucket) ([][]byte, error) {
	out := [][]byte{}
	err := acked.ForEach(func(k, v []byte) error {
		if _, _, ok := SplitAckedKey(k); !ok {
			out = append(out, append([]byte(nil), k...))
		}
		return nil
	})
	return out, err
}

func collectLegacyEventSrcKeys(srcIdx scopeBucket) ([][]byte, error) {
	out := [][]byte{}
	err := srcIdx.ForEach(func(k, v []byte) error {
		if isLegacyEventSrcKey(k) {
			out = append(out, append([]byte(nil), k...))
		}
		return nil
	})
	return out, err
}

func collectLegacyDedupKeys(dedup scopeBucket) ([][]byte, error) {
	out := [][]byte{}
	err := dedup.ForEach(func(k, v []byte) error {
		if _, _, ok := SplitDedupStorageKey(k); !ok {
			out = append(out, append([]byte(nil), k...))
			return nil
		}
		var d DedupRecord
		if json.Unmarshal(v, &d) == nil && !d.Scoped {
			out = append(out, append([]byte(nil), k...))
		}
		return nil
	})
	return out, err
}

func collectLegacyFunnelSeenKeys(kv scopeBucket) ([][]byte, error) {
	const prefix = "funnel_seen:"
	out := [][]byte{}
	err := kv.ForEach(func(k, v []byte) error {
		if len(k) <= len(prefix) || string(k[:len(prefix)]) != prefix {
			return nil
		}
		if _, _, ok := SplitDedupStorageKey(k[len(prefix):]); !ok {
			out = append(out, append([]byte(nil), k...))
		}
		return nil
	})
	return out, err
}

type scopeRebuild struct {
	perKey     map[string]int64
	tpBySource map[string]map[string]bool
	tpBySeq    map[uint64]string
}

func rebuildEventScope(events, srcIdx scopeBucket) (scopeRebuild, error) {
	rb := scopeRebuild{
		perKey:     map[string]int64{},
		tpBySource: map[string]map[string]bool{},
		tpBySeq:    map[uint64]string{},
	}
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
		if ev.Cursor > rb.perKey[ak] {
			rb.perKey[ak] = ev.Cursor
		}
		if rb.tpBySource[ev.Source] == nil {
			rb.tpBySource[ev.Source] = map[string]bool{}
		}
		rb.tpBySource[ev.Source][ev.TouchpointId] = true
		rb.tpBySeq[rec.Seq] = ev.TouchpointId
		return nil
	})
	return rb, err
}

func attributeLegacyAcked(acked scopeBucket, legacyAcked [][]byte, perKey map[string]int64, tpBySource map[string]map[string]bool) error {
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

func applyScopedAcked(acked scopeBucket, perKey map[string]int64) error {
	for k, cur := range perKey {
		if int64(DecodeBE64(acked.Get([]byte(k)))) < cur {
			if err := acked.Put([]byte(k), be64(uint64(cur))); err != nil {
				return err
			}
		}
	}
	return nil
}

func deleteBucketKeys(b scopeBucket, keys [][]byte) error {
	for _, k := range keys {
		if err := b.Delete(k); err != nil {
			return err
		}
	}
	return nil
}

func scopedDedupTarget(rb scopeRebuild, d DedupRecord) (string, bool) {
	if tp, ok := rb.tpBySeq[d.Seq]; ok {
		return tp, true
	}
	tps := rb.tpBySource[d.Source]
	if len(tps) != 1 {
		return "", false
	}
	for t := range tps {
		return t, true
	}
	return "", false
}

func migrateLegacyDedup(dedup scopeBucket, legacy [][]byte, rb scopeRebuild) (map[string]string, error) {
	mapping := map[string]string{}
	for _, k := range legacy {
		raw := dedup.Get(k)
		var d DedupRecord
		if len(raw) == 0 || json.Unmarshal(raw, &d) != nil {
			continue
		}
		tp, ok := scopedDedupTarget(rb, d)
		if !ok {
			if err := dedup.Delete(k); err != nil {
				return nil, err
			}
			continue
		}
		d.TouchpointID = tp
		d.Scoped = true
		nk := DedupStorageKey(tp, string(k))
		rawNew, err := json.Marshal(&d)
		if err != nil {
			return nil, err
		}
		if err := dedup.Put(nk, rawNew); err != nil {
			return nil, err
		}
		if err := dedup.Delete(k); err != nil {
			return nil, err
		}
		mapping[string(k)] = string(nk)
	}
	return mapping, nil
}

func migrateLegacyFunnelSeen(kv scopeBucket, legacy [][]byte, mapping map[string]string) error {
	const prefix = "funnel_seen:"
	for _, k := range legacy {
		oldDedup := string(k[len(prefix):])
		if nk, ok := mapping[oldDedup]; ok {
			if err := kv.Put([]byte(prefix+nk), []byte("1")); err != nil {
				return err
			}
		}
		if err := kv.Delete(k); err != nil {
			return err
		}
	}
	return nil
}

type legacyScopeKeys struct {
	acked  [][]byte
	src    [][]byte
	dedup  [][]byte
	funnel [][]byte
}

func (k legacyScopeKeys) any() bool {
	return len(k.acked) > 0 || len(k.src) > 0 || len(k.dedup) > 0 || len(k.funnel) > 0
}

func (k legacyScopeKeys) needsRebuild() bool {
	return len(k.acked) > 0 || len(k.src) > 0 || len(k.dedup) > 0
}

func collectLegacyScopeKeys(acked, srcIdx, dedup, kv scopeBucket) (legacyScopeKeys, error) {
	var k legacyScopeKeys
	var err error
	if k.acked, err = collectLegacyAckedKeys(acked); err != nil {
		return k, err
	}
	if k.src, err = collectLegacyEventSrcKeys(srcIdx); err != nil {
		return k, err
	}
	if k.dedup, err = collectLegacyDedupKeys(dedup); err != nil {
		return k, err
	}
	k.funnel, err = collectLegacyFunnelSeenKeys(kv)
	return k, err
}

func migrateDedupAndFunnel(dedup, kv scopeBucket, legacyDedup, legacyFunnel [][]byte, rb scopeRebuild) error {
	mapping := map[string]string{}
	if len(legacyDedup) > 0 {
		var err error
		mapping, err = migrateLegacyDedup(dedup, legacyDedup, rb)
		if err != nil {
			return err
		}
	}
	if len(legacyFunnel) > 0 {
		return migrateLegacyFunnelSeen(kv, legacyFunnel, mapping)
	}
	return nil
}

func migrateEventScope(acked, srcIdx, events, dedup, kv scopeBucket) error {
	keys, err := collectLegacyScopeKeys(acked, srcIdx, dedup, kv)
	if err != nil || !keys.any() {
		return err
	}
	var rb scopeRebuild
	if keys.needsRebuild() {
		rb, err = rebuildEventScope(events, srcIdx)
		if err != nil {
			return err
		}
	}
	if len(keys.acked) > 0 {
		if err := attributeLegacyAcked(acked, keys.acked, rb.perKey, rb.tpBySource); err != nil {
			return err
		}
	}
	if len(rb.perKey) > 0 {
		if err := applyScopedAcked(acked, rb.perKey); err != nil {
			return err
		}
	}
	if err := migrateDedupAndFunnel(dedup, kv, keys.dedup, keys.funnel, rb); err != nil {
		return err
	}
	return deleteBucketKeys(srcIdx, keys.src)
}

func MigrateLegacyEventScopeTx(tx *Tx) error {
	acked := tx.Bucket([]byte(BAcked))
	srcIdx := tx.Bucket([]byte(BEventSrc))
	events := tx.Bucket([]byte(BEvents))
	dedup := tx.Bucket([]byte(BDedup))
	kv := tx.Bucket([]byte(BKv))
	if acked == nil || srcIdx == nil || events == nil || dedup == nil || kv == nil {
		return nil
	}
	return migrateEventScope(acked, srcIdx, events, dedup, kv)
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
		seq, ok, derr := duplicateSeqFromIndex(events, v, touchpointID, ev)
		if derr != nil {
			return 0, false, derr
		}
		if ok {
			return seq, true, nil
		}
		if err := srcIdx.Delete(key); err != nil {
			return 0, false, err
		}
	}
	seq, ok, err := duplicateSeqFromIndex(events, srcIdx.Get(LegacyEventSrcKey(ev.Source, ev.Cursor)), touchpointID, ev)
	if err != nil {
		return 0, false, err
	}
	if !ok && touchpointID != "" {
		seq, ok, err = duplicateSeqFromIndex(events, srcIdx.Get(EventSrcKey("", ev.Source, ev.Cursor)), touchpointID, ev)
		if err != nil {
			return 0, false, err
		}
	}
	if !ok {
		return 0, false, nil
	}
	if err := srcIdx.Put(key, be64(seq)); err != nil {
		return 0, false, err
	}
	return seq, true, nil
}

func dedupKeyDuplicateSeq(dedup *Bucket, touchpointID string, ev *pb.Event, nowMs int64) (uint64, bool, error) {
	if ev.DedupKey == "" {
		return 0, false, nil
	}
	v := dedup.Get(DedupStorageKey(touchpointID, ev.DedupKey))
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

func recordDedupKey(dedup *Bucket, touchpointID string, ev *pb.Event, seq uint64, nowMs int64, dedupWindowMs int64) error {
	if ev.DedupKey == "" {
		return nil
	}
	d := DedupRecord{Seq: seq, TouchpointID: touchpointID, Source: ev.Source, Cursor: ev.Cursor, ExpiresAtMs: nowMs + dedupWindowMs, Scoped: true}
	return PutJSON(dedup, string(DedupStorageKey(touchpointID, ev.DedupKey)), d)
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
	seq, dup, err = dedupKeyDuplicateSeq(dedup, touchpointID, ev, nowMs)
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
	if err := recordDedupKey(dedup, touchpointID, ev, seq, nowMs, dedupWindowMs); err != nil {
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
	if err := validateScopeInputs(touchpointID, ev.Source); err != nil {
		return res, err
	}
	if ev.TouchpointId != "" && ev.TouchpointId != touchpointID {
		return res, errors.New("event touchpoint does not match connection scope")
	}
	evCopy := proto.Clone(ev).(*pb.Event)
	evCopy.TouchpointId = touchpointID
	raw, err := MarshalProto(evCopy)
	if err != nil {
		return res, err
	}
	err = s.Update(func(tx *Tx) error {
		var uerr error
		res, uerr = appendEventTx(tx, touchpointID, evCopy, raw, nowMs, dedupWindowMs)
		return uerr
	})
	if err != nil {
		return AppendResult{}, err
	}
	return res, nil
}

func (s *Store) AdvanceAcked(touchpointID, source string, cursor int64) error {
	if err := validateScopeInputs(touchpointID, source); err != nil {
		return err
	}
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

func (s *Store) AllAckedCursors() (map[string]map[string]int64, error) {
	out := map[string]map[string]int64{}
	err := s.View(func(tx *Tx) error {
		return tx.Bucket([]byte(BAcked)).ForEach(func(k, v []byte) error {
			tp, source, ok := SplitAckedKey(k)
			if !ok {
				return nil
			}
			if out[tp] == nil {
				out[tp] = map[string]int64{}
			}
			out[tp][source] = int64(DecodeBE64(v))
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

func eventRecordFromIndex(events *Bucket, idx []byte, touchpointID, source string, cursor int64) (*EventRecord, error) {
	if idx == nil {
		return nil, nil
	}
	v := events.Get(idx)
	if v == nil {
		return nil, nil
	}
	var r EventRecord
	if err := json.Unmarshal(v, &r); err != nil {
		return nil, err
	}
	ev, err := r.EventPB()
	if err != nil || ev.Source != source || ev.Cursor != cursor {
		return nil, nil
	}
	if ev.TouchpointId != "" && ev.TouchpointId != touchpointID {
		return nil, nil
	}
	return &r, nil
}

func (s *Store) LookupBySourceCursor(touchpointID, source string, cursor int64) (*EventRecord, error) {
	var rec *EventRecord
	err := s.View(func(tx *Tx) error {
		srcIdx := tx.Bucket([]byte(BEventSrc))
		events := tx.Bucket([]byte(BEvents))
		keys := [][]byte{
			EventSrcKey(touchpointID, source, cursor),
			LegacyEventSrcKey(source, cursor),
		}
		if touchpointID != "" {
			keys = append(keys, EventSrcKey("", source, cursor))
		}
		for _, k := range keys {
			r, lerr := eventRecordFromIndex(events, srcIdx.Get(k), touchpointID, source, cursor)
			if lerr != nil {
				return lerr
			}
			if r != nil {
				rec = r
				return nil
			}
		}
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
