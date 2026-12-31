package postgres

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"agentos/core/store"
)

const advisoryLockKey int64 = 7043

type Backend struct {
	pool *pgxpool.Pool
}

func Open(ctx context.Context, dsn string) (*store.Store, error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return nil, errors.New("postgres: dsn is required")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse dsn: %w", err)
	}
	if cfg.MaxConns < 8 {
		cfg.MaxConns = 8
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: ping: %w", err)
	}
	if err := ApplyMigrations(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	st := store.NewWithBackend(&Backend{pool: pool})
	if err := st.Update(store.MigrateLegacyEventScopeTx); err != nil {
		_ = st.Close()
		return nil, err
	}
	return st, nil
}

func (b *Backend) Pool() *pgxpool.Pool { return b.pool }

func (b *Backend) Path() string { return "postgres" }

func (b *Backend) Close() error {
	if b == nil || b.pool == nil {
		return nil
	}
	b.pool.Close()
	return nil
}

func isRetryableTx(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "40001" || pgErr.Code == "40P01"
	}
	return false
}

func (b *Backend) Update(fn func(*store.Tx) error) error {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		err := b.runTx(false, fn)
		if err == nil {
			return nil
		}
		if !isRetryableTx(err) {
			return err
		}
		last = err
		time.Sleep(time.Duration(10*(attempt+1)) * time.Millisecond)
	}
	return last
}

func (b *Backend) View(fn func(*store.Tx) error) error {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		err := b.runTx(true, fn)
		if err == nil {
			return nil
		}
		if !isRetryableTx(err) {
			return err
		}
		last = err
		time.Sleep(time.Duration(10*(attempt+1)) * time.Millisecond)
	}
	return last
}

func (b *Backend) runTx(readOnly bool, fn func(*store.Tx) error) error {
	return b.runTxWith(readOnly, nil, fn)
}

func (b *Backend) runTxWith(readOnly bool, pre func(context.Context, pgx.Tx) error, fn func(*store.Tx) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	opts := pgx.TxOptions{IsoLevel: pgx.ReadCommitted}
	if readOnly {
		opts.IsoLevel = pgx.RepeatableRead
		opts.AccessMode = pgx.ReadOnly
	}
	tx, err := b.pool.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if !readOnly {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, advisoryLockKey); err != nil {
			return err
		}
	}
	if pre != nil {
		if err := pre(ctx, tx); err != nil {
			return err
		}
	}
	pgt := &pgTx{ctx: ctx, tx: tx, buckets: map[string]*memBucket{}, dirty: map[bucketKey]dirtyEntry{}}
	if err := fn(store.WrapTx(pgt)); err != nil {
		return err
	}
	if pgt.err != nil {
		return pgt.err
	}
	if !readOnly {
		if err := pgt.flush(); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

type bucketKey struct {
	bucket string
	key    string
}

type dirtyEntry struct {
	key     []byte
	value   []byte
	deleted bool
}

type memBucket struct {
	rows map[string][]byte
}

type pgTx struct {
	ctx     context.Context
	tx      pgx.Tx
	buckets map[string]*memBucket
	dirty   map[bucketKey]dirtyEntry
	err     error
}

func (t *pgTx) recordErr(err error) {
	if err != nil && t.err == nil {
		t.err = err
	}
}

func (t *pgTx) Bucket(name []byte) store.BucketDriver {
	return &pgBucket{tx: t, name: string(name)}
}

func (t *pgTx) CreateBucketIfNotExists(name []byte) (store.BucketDriver, error) {
	return &pgBucket{tx: t, name: string(name)}, nil
}

func (t *pgTx) loadBucket(name string) (*memBucket, error) {
	if mb, ok := t.buckets[name]; ok {
		return mb, nil
	}
	rows, err := t.tx.Query(t.ctx, `SELECT key, value FROM kv_store WHERE bucket = $1 ORDER BY key`, name)
	if err != nil {
		t.recordErr(err)
		return nil, err
	}
	defer rows.Close()
	mb := &memBucket{rows: map[string][]byte{}}
	for rows.Next() {
		var k, v []byte
		if err := rows.Scan(&k, &v); err != nil {
			t.recordErr(err)
			return nil, err
		}
		mb.rows[string(k)] = append([]byte(nil), v...)
	}
	if err := rows.Err(); err != nil {
		t.recordErr(err)
		return nil, err
	}
	t.buckets[name] = mb
	return mb, nil
}

func (t *pgTx) markDirty(bucket string, key []byte, value []byte, deleted bool) {
	k := string(key)
	t.dirty[bucketKey{bucket: bucket, key: k}] = dirtyEntry{key: append([]byte(nil), key...), value: append([]byte(nil), value...), deleted: deleted}
}

func (t *pgTx) flush() error {
	keys := make([]bucketKey, 0, len(t.dirty))
	for k := range t.dirty {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].bucket == keys[j].bucket {
			return keys[i].key < keys[j].key
		}
		return keys[i].bucket < keys[j].bucket
	})
	touchedEvents := false
	touchedAudit := false
	for _, k := range keys {
		d := t.dirty[k]
		if d.deleted {
			if _, err := t.tx.Exec(t.ctx, `DELETE FROM kv_store WHERE bucket = $1 AND key = $2`, k.bucket, d.key); err != nil {
				return err
			}
		} else {
			if _, err := t.tx.Exec(t.ctx, `INSERT INTO kv_store (bucket, key, value, updated_at) VALUES ($1, $2, $3, now()) ON CONFLICT (bucket, key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, k.bucket, d.key, d.value); err != nil {
				return err
			}
		}
		if k.bucket == store.BEvents {
			touchedEvents = true
		}
		if k.bucket == store.BAudit {
			touchedAudit = true
		}
		if err := projectRow(t.ctx, t.tx, k.bucket, d.key, d.value, d.deleted); err != nil {
			return err
		}
	}
	if touchedEvents {
		if _, err := t.tx.Exec(t.ctx, `SELECT setval(pg_get_serial_sequence('events_log', 'seq'), COALESCE(MAX(seq), 1), MAX(seq) IS NOT NULL) FROM events_log`); err != nil {
			return err
		}
	}
	if touchedAudit {
		if _, err := t.tx.Exec(t.ctx, `SELECT setval(pg_get_serial_sequence('audit_log', 'seq'), COALESCE(MAX(seq), 1), MAX(seq) IS NOT NULL) FROM audit_log`); err != nil {
			return err
		}
	}
	return nil
}

type pgBucket struct {
	tx   *pgTx
	name string
}

func (b *pgBucket) Get(key []byte) []byte {
	mb, err := b.tx.loadBucket(b.name)
	if err != nil {
		b.tx.recordErr(err)
		return nil
	}
	v, ok := mb.rows[string(key)]
	if !ok {
		return nil
	}
	return append([]byte(nil), v...)
}

func (b *pgBucket) Put(key, value []byte) error {
	mb, err := b.tx.loadBucket(b.name)
	if err != nil {
		return err
	}
	cp := append([]byte(nil), value...)
	mb.rows[string(key)] = cp
	b.tx.markDirty(b.name, key, cp, false)
	return nil
}

func (b *pgBucket) Delete(key []byte) error {
	mb, err := b.tx.loadBucket(b.name)
	if err != nil {
		return err
	}
	delete(mb.rows, string(key))
	b.tx.markDirty(b.name, key, nil, true)
	return nil
}

func (b *pgBucket) ForEach(fn func(k, v []byte) error) error {
	mb, err := b.tx.loadBucket(b.name)
	if err != nil {
		return err
	}
	keys := make([]string, 0, len(mb.rows))
	for k := range mb.rows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := fn([]byte(k), append([]byte(nil), mb.rows[k]...)); err != nil {
			return err
		}
	}
	return nil
}

func (b *pgBucket) Cursor() store.CursorDriver {
	mb, err := b.tx.loadBucket(b.name)
	if err != nil {
		b.tx.recordErr(err)
		return &pgCursor{}
	}
	keys := make([]string, 0, len(mb.rows))
	for k := range mb.rows {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	c := &pgCursor{keys: keys, values: make([][]byte, len(keys))}
	for i, k := range keys {
		c.values[i] = append([]byte(nil), mb.rows[k]...)
	}
	c.idx = -1
	return c
}

func (b *pgBucket) Stats() store.BucketStats {
	mb, err := b.tx.loadBucket(b.name)
	if err != nil {
		b.tx.recordErr(err)
		return store.BucketStats{}
	}
	return store.BucketStats{KeyN: len(mb.rows)}
}

type pgCursor struct {
	keys   []string
	values [][]byte
	idx    int
}

func (c *pgCursor) pair(i int) ([]byte, []byte) {
	if i < 0 || i >= len(c.keys) {
		return nil, nil
	}
	return []byte(c.keys[i]), append([]byte(nil), c.values[i]...)
}

func (c *pgCursor) First() ([]byte, []byte) {
	if len(c.keys) == 0 {
		return nil, nil
	}
	c.idx = 0
	return c.pair(0)
}

func (c *pgCursor) Next() ([]byte, []byte) {
	if c.idx+1 >= len(c.keys) {
		c.idx = len(c.keys)
		return nil, nil
	}
	c.idx++
	return c.pair(c.idx)
}

func (c *pgCursor) Seek(prefix []byte) ([]byte, []byte) {
	p := string(prefix)
	i := sort.Search(len(c.keys), func(i int) bool { return c.keys[i] >= p })
	if i >= len(c.keys) {
		c.idx = len(c.keys)
		return nil, nil
	}
	c.idx = i
	return c.pair(i)
}

func (b *Backend) AcquireConsumerLease(name, owner string, ttlMs int64) (bool, error) {
	if ttlMs <= 0 {
		ttlMs = 3000
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var holder string
	err := b.pool.QueryRow(ctx, `INSERT INTO consumer_leases (name, owner, expires_at) VALUES ($1, $2, floor(extract(epoch from clock_timestamp())*1000)::bigint + $3)
ON CONFLICT (name) DO UPDATE SET owner = EXCLUDED.owner, expires_at = EXCLUDED.expires_at
WHERE consumer_leases.owner = EXCLUDED.owner OR consumer_leases.expires_at <= floor(extract(epoch from clock_timestamp())*1000)::bigint
RETURNING owner`, name, owner, ttlMs).Scan(&holder)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return holder == owner, nil
}

func (b *Backend) ReleaseConsumerLease(name, owner string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := b.pool.Exec(ctx, `DELETE FROM consumer_leases WHERE name = $1 AND owner = $2`, name, owner)
	return err
}

func (b *Backend) AdvanceConsumerCursor(name, owner string, seq uint64) (bool, error) {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		owned := false
		err := b.runTxWith(false, func(ctx context.Context, tx pgx.Tx) error {
			var holder string
			var live bool
			err := tx.QueryRow(ctx, `SELECT owner, expires_at > floor(extract(epoch from clock_timestamp())*1000)::bigint FROM consumer_leases WHERE name = $1 FOR UPDATE`, name).Scan(&holder, &live)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if holder != owner || !live {
				return nil
			}
			owned = true
			return nil
		}, func(stx *store.Tx) error {
			if !owned {
				return nil
			}
			bk := stx.Bucket([]byte(store.BConsumers))
			cur := store.DecodeBE64(bk.Get([]byte(name)))
			if seq <= cur {
				return nil
			}
			return bk.Put([]byte(name), encodeBE64(seq))
		})
		if err == nil {
			return owned, nil
		}
		if !isRetryableTx(err) {
			return false, err
		}
		last = err
		time.Sleep(time.Duration(10*(attempt+1)) * time.Millisecond)
	}
	return false, last
}

func encodeBE64(v uint64) []byte {
	buf := make([]byte, 8)
	binary.BigEndian.PutUint64(buf, v)
	return buf
}

func beUint64(v []byte) uint64 {
	if len(v) != 8 {
		return 0
	}
	return binary.BigEndian.Uint64(v)
}

func beInt64(v []byte) int64 { return int64(beUint64(v)) }
