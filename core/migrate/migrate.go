package migrate

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"agentos/core/audit"
	"agentos/core/store"
	pgstore "agentos/core/store/postgres"
)

type Snapshot struct {
	Buckets map[string]map[string][]byte
}

type Summary struct {
	Counts   map[string]int    `json:"counts"`
	Digests  map[string]string `json:"digests"`
	Rows     int               `json:"rows"`
	BoltHash string            `json:"bolt_hash"`
}

type Report struct {
	OK           bool              `json:"ok"`
	SourceRows   int               `json:"source_rows"`
	TargetRows   int               `json:"target_rows"`
	Counts       map[string]int    `json:"counts"`
	Digests      map[string]string `json:"digests"`
	SourceHash   string            `json:"source_hash"`
	TargetHash   string            `json:"target_hash"`
	AuditSource  bool              `json:"audit_source_valid"`
	AuditTarget  bool              `json:"audit_target_valid"`
	AuditCount   int               `json:"audit_count"`
	PGTables     map[string]int    `json:"pg_tables,omitempty"`
	AckedEqual   bool              `json:"acked_equal"`
	ConsumerEq   bool              `json:"consumer_equal"`
	Diffs        []string          `json:"diffs,omitempty"`
	MigratedAtMs int64             `json:"migrated_at_ms"`
}

func Dump(st *store.Store) (*Snapshot, error) {
	snap := &Snapshot{Buckets: map[string]map[string][]byte{}}
	if err := st.View(func(tx *store.Tx) error {
		for _, name := range store.BucketNames() {
			b := tx.Bucket([]byte(name))
			if b == nil {
				continue
			}
			rows := map[string][]byte{}
			if err := b.ForEach(func(k, v []byte) error {
				rows[string(k)] = append([]byte(nil), v...)
				return nil
			}); err != nil {
				return err
			}
			snap.Buckets[name] = rows
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := store.NormalizeLegacyEventScopeSnapshot(snap.Buckets); err != nil {
		return nil, err
	}
	return snap, nil
}

func bucketDigest(rows map[string][]byte) string {
	keys := make([]string, 0, len(rows))
	for k := range rows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	var lb [8]byte
	binary.BigEndian.PutUint64(lb[:], uint64(len(keys)))
	h.Write(lb[:])
	for _, k := range keys {
		binary.BigEndian.PutUint64(lb[:], uint64(len(k)))
		h.Write(lb[:])
		h.Write([]byte(k))
		binary.BigEndian.PutUint64(lb[:], uint64(len(rows[k])))
		h.Write(lb[:])
		h.Write(rows[k])
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func Summarize(snap *Snapshot) Summary {
	sum := Summary{Counts: map[string]int{}, Digests: map[string]string{}}
	h := sha256.New()
	names := make([]string, 0, len(snap.Buckets))
	for name := range snap.Buckets {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		rows := snap.Buckets[name]
		sum.Counts[name] = len(rows)
		sum.Rows += len(rows)
		d := bucketDigest(rows)
		sum.Digests[name] = d
		h.Write([]byte(name))
		h.Write([]byte("\n"))
		h.Write([]byte(d))
		h.Write([]byte("\n"))
	}
	sum.BoltHash = "sha256:" + hex.EncodeToString(h.Sum(nil))
	return sum
}

func Diff(a, b *Snapshot) []string {
	sa := Summarize(a)
	sb := Summarize(b)
	var diffs []string
	names := map[string]bool{}
	for name := range sa.Counts {
		names[name] = true
	}
	for name := range sb.Counts {
		names[name] = true
	}
	ordered := make([]string, 0, len(names))
	for name := range names {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	for _, name := range ordered {
		if sa.Counts[name] != sb.Counts[name] {
			diffs = append(diffs, fmt.Sprintf("bucket %s count source=%d target=%d", name, sa.Counts[name], sb.Counts[name]))
		}
		if sa.Digests[name] != sb.Digests[name] {
			diffs = append(diffs, fmt.Sprintf("bucket %s digest source=%s target=%s", name, sa.Digests[name], sb.Digests[name]))
		}
	}
	return diffs
}

func CopyToPostgres(dst *store.Store, snap *Snapshot) error {
	names := make([]string, 0, len(snap.Buckets))
	for name := range snap.Buckets {
		names = append(names, name)
	}
	sort.Strings(names)
	return dst.Update(func(tx *store.Tx) error {
		for _, name := range names {
			b := tx.Bucket([]byte(name))
			if b == nil {
				var err error
				b, err = tx.CreateBucketIfNotExists([]byte(name))
				if err != nil {
					return err
				}
			}
			keys := make([]string, 0, len(snap.Buckets[name]))
			for k := range snap.Buckets[name] {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if err := b.Put([]byte(k), snap.Buckets[name][k]); err != nil {
					return err
				}
			}
		}
		return store.MigrateLegacyEventScopeTx(tx)
	})
}

func decodeBE64(raw []byte) int64 {
	if len(raw) != 8 {
		return 0
	}
	return int64(binary.BigEndian.Uint64(raw))
}

var typedProjectionTables = []string{
	"events_log", "source_cursors", "consumer_cursors", "dedup_keys",
	"tasks", "task_steps", "approvals", "receipts", "unknown_queue",
	"audit_log", "audit_meta", "estop_state", "assets", "memories", "memory_usage",
	"manifests", "situation_corrections", "systems", "situation_entities",
	"situation_anomalies", "situation_edges",
}

func compareProjectedTables(ctx context.Context, pool *pgxpool.Pool, snap *Snapshot) (map[string]int, []string, error) {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL search_path TO pg_temp, public`); err != nil {
		return nil, nil, err
	}
	for _, tbl := range typedProjectionTables {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`CREATE TEMP TABLE %s (LIKE public.%s INCLUDING ALL)`, tbl, tbl)); err != nil {
			return nil, nil, fmt.Errorf("verify temp table %s: %w", tbl, err)
		}
	}
	names := make([]string, 0, len(snap.Buckets))
	for name := range snap.Buckets {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		rows := snap.Buckets[name]
		keys := make([]string, 0, len(rows))
		for k := range rows {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if err := pgstore.ProjectRow(ctx, tx, name, []byte(k), rows[k]); err != nil {
				return nil, nil, fmt.Errorf("verify project %s/%q: %w", name, k, err)
			}
		}
	}
	counts := map[string]int{}
	var diffs []string
	for _, tbl := range typedProjectionTables {
		var n int
		if err := tx.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM public.%s`, tbl)).Scan(&n); err != nil {
			return nil, nil, fmt.Errorf("verify table %s: %w", tbl, err)
		}
		counts[tbl] = n
		mask := ""
		switch tbl {
		case "source_cursors", "consumer_cursors":
			mask = " - 'updated_at'"
		case "receipts":
			mask = " - 'received_at'"
		}
		q := fmt.Sprintf(`SELECT
(SELECT count(*) FROM (SELECT (to_jsonb(x)%s) AS j FROM pg_temp.%s x EXCEPT ALL SELECT (to_jsonb(y)%s) AS j FROM public.%s y) a) +
(SELECT count(*) FROM (SELECT (to_jsonb(y)%s) AS j FROM public.%s y EXCEPT ALL SELECT (to_jsonb(x)%s) AS j FROM pg_temp.%s x) b)`,
			mask, tbl, mask, tbl, mask, tbl, mask, tbl)
		var diff int
		if err := tx.QueryRow(ctx, q).Scan(&diff); err != nil {
			return nil, nil, fmt.Errorf("verify content %s: %w", tbl, err)
		}
		if diff > 0 {
			diffs = append(diffs, fmt.Sprintf("typed table %s content differs (%d rows)", tbl, diff))
		}
	}
	return counts, diffs, nil
}

func ackedCursorsEqual(ctx context.Context, pool *pgxpool.Pool, snap *Snapshot) (bool, error) {
	ackedRows, err := pool.Query(ctx, `SELECT touchpoint_id, source, acked_cursor FROM source_cursors`)
	if err != nil {
		return false, err
	}
	defer ackedRows.Close()
	acked := map[string]int64{}
	for ackedRows.Next() {
		var tp, src string
		var cur int64
		if err := ackedRows.Scan(&tp, &src, &cur); err != nil {
			return false, err
		}
		acked[string(store.AckedKey(tp, src))] = cur
	}
	if err := ackedRows.Err(); err != nil {
		return false, err
	}
	ackedEqual := len(acked) == len(snap.Buckets[store.BAcked])
	for key, raw := range snap.Buckets[store.BAcked] {
		lookup := key
		if _, _, ok := store.SplitAckedKey([]byte(key)); !ok {
			lookup = string(store.AckedKey("", key))
		}
		if acked[lookup] != decodeBE64(raw) {
			ackedEqual = false
		}
	}
	return ackedEqual, nil
}

func VerifyPostgres(ctx context.Context, dst *store.Store, snap *Snapshot) (map[string]int, bool, bool, error) {
	backend, ok := dst.Backend().(*pgstore.Backend)
	if !ok {
		return nil, false, false, fmt.Errorf("destination is not postgres")
	}
	pool := backend.Pool()
	typedCounts, typedDiffs, err := compareProjectedTables(ctx, pool, snap)
	if err != nil {
		return nil, false, false, err
	}
	tables := typedCounts
	if len(typedDiffs) > 0 {
		return tables, false, false, fmt.Errorf("%s", strings.Join(typedDiffs, "; "))
	}
	ackedEqual, err := ackedCursorsEqual(ctx, pool, snap)
	if err != nil {
		return tables, false, false, err
	}
	consRows, err := pool.Query(ctx, `SELECT consumer_name, cursor_seq FROM consumer_cursors`)
	if err != nil {
		return tables, ackedEqual, false, err
	}
	cons := map[string]int64{}
	for consRows.Next() {
		var name string
		var cur int64
		if err := consRows.Scan(&name, &cur); err != nil {
			consRows.Close()
			return tables, ackedEqual, false, err
		}
		cons[name] = cur
	}
	consRows.Close()
	consEqual := len(cons) == len(snap.Buckets[store.BConsumers])
	for name, raw := range snap.Buckets[store.BConsumers] {
		if cons[name] != decodeBE64(raw) {
			consEqual = false
		}
	}
	return tables, ackedEqual, consEqual, nil
}

func Migrate(ctx context.Context, src *store.Store, dst *store.Store) (Report, error) {
	rep := Report{MigratedAtMs: time.Now().UnixMilli()}
	snap, err := Dump(src)
	if err != nil {
		return rep, err
	}
	srcSum := Summarize(snap)
	if err := CopyToPostgres(dst, snap); err != nil {
		return rep, err
	}
	targetSnap, err := Dump(dst)
	if err != nil {
		return rep, err
	}
	dstSum := Summarize(targetSnap)
	diffs := Diff(snap, targetSnap)
	srcAudit, err := audit.New(src).Verify()
	if err != nil {
		return rep, err
	}
	dstAudit, err := audit.New(dst).Verify()
	if err != nil {
		return rep, err
	}
	tables, ackedEq, consEq, err := VerifyPostgres(ctx, dst, snap)
	if err != nil {
		diffs = append(diffs, err.Error())
	}
	rep.SourceRows = srcSum.Rows
	rep.TargetRows = dstSum.Rows
	rep.Counts = srcSum.Counts
	rep.Digests = srcSum.Digests
	rep.SourceHash = srcSum.BoltHash
	rep.TargetHash = dstSum.BoltHash
	rep.AuditSource = srcAudit.Valid
	rep.AuditTarget = dstAudit.Valid
	rep.AuditCount = dstAudit.Count
	rep.PGTables = tables
	rep.AckedEqual = ackedEq
	rep.ConsumerEq = consEq
	rep.Diffs = diffs
	rep.OK = len(diffs) == 0 && srcAudit.Valid && dstAudit.Valid && ackedEq && consEq && err == nil
	if !rep.OK {
		return rep, fmt.Errorf("migration verification failed")
	}
	return rep, nil
}

func ShadowCompare(src *store.Store, dst *store.Store) (Summary, Summary, []string, error) {
	srcSnap, err := Dump(src)
	if err != nil {
		return Summary{}, Summary{}, nil, err
	}
	dstSnap, err := Dump(dst)
	if err != nil {
		return Summary{}, Summary{}, nil, err
	}
	srcSum, dstSum := Summarize(srcSnap), Summarize(dstSnap)
	diffs := Diff(srcSnap, dstSnap)
	if backend, ok := dst.Backend().(*pgstore.Backend); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_, typedDiffs, terr := compareProjectedTables(ctx, backend.Pool(), srcSnap)
		if terr != nil {
			return srcSum, dstSum, diffs, terr
		}
		diffs = append(diffs, typedDiffs...)
	}
	return srcSum, dstSum, diffs, nil
}

func WriteReport(path string, v any) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

func SnapshotFile(src, dst string) error {
	st, err := store.OpenReadOnly(src)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return st.Snapshot(dst)
}

func RollbackSnapshot(snapshotPath, targetPath string) (Summary, error) {
	raw, err := os.ReadFile(snapshotPath)
	if err != nil {
		return Summary{}, err
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return Summary{}, err
	}
	if err := os.WriteFile(targetPath, raw, 0o600); err != nil {
		return Summary{}, err
	}
	st, err := store.OpenReadOnly(targetPath)
	if err != nil {
		return Summary{}, err
	}
	defer st.Close()
	snap, err := Dump(st)
	if err != nil {
		return Summary{}, err
	}
	sum := Summarize(snap)
	verify, err := audit.New(st).Verify()
	if err != nil {
		return sum, err
	}
	if !verify.Valid {
		return sum, fmt.Errorf("rollback snapshot audit chain invalid at %s", verify.MismatchAt)
	}
	return sum, nil
}

func PGCounts(ctx context.Context, pool *pgxpool.Pool) (map[string]int, error) {
	out := map[string]int{}
	rows, err := pool.Query(ctx, `SELECT relname, (xpath('/row/c/text()', query_to_xml(format('SELECT count(*) AS c FROM %I.%I', schemaname, relname), false, true, '')))[1]::text::int FROM pg_stat_user_tables`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			return nil, err
		}
		out[name] = n
	}
	return out, rows.Err()
}
