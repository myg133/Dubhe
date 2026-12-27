package store

import (
	"fmt"
	"time"

	"go.etcd.io/bbolt"
)

type boltBackend struct {
	db       *bbolt.DB
	path     string
	readOnly bool
}

func openBolt(path string) (*boltBackend, error) {
	return openBoltWithOptions(path, false)
}

func openBoltReadOnly(path string) (*boltBackend, error) {
	return openBoltWithOptions(path, true)
}

func openBoltWithOptions(path string, readOnly bool) (*boltBackend, error) {
	opts := &bbolt.Options{Timeout: 5 * time.Second, ReadOnly: readOnly}
	db, err := bbolt.Open(path, 0o600, opts)
	if err != nil {
		return nil, fmt.Errorf("open store %s: %w", path, err)
	}
	if !readOnly {
		if err = db.Update(func(tx *bbolt.Tx) error {
			for _, name := range allBuckets {
				if _, err := tx.CreateBucketIfNotExists([]byte(name)); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	return &boltBackend{db: db, path: path, readOnly: readOnly}, nil
}

func (b *boltBackend) Update(fn func(*Tx) error) error {
	if b.readOnly {
		return fmt.Errorf("store %s is read-only", b.path)
	}
	return b.db.Update(func(btx *bbolt.Tx) error {
		return fn(&Tx{driver: &boltTx{tx: btx}})
	})
}

func (b *boltBackend) View(fn func(*Tx) error) error {
	return b.db.View(func(btx *bbolt.Tx) error {
		return fn(&Tx{driver: &boltTx{tx: btx}})
	})
}

func (b *boltBackend) Close() error {
	if b.db == nil {
		return nil
	}
	return b.db.Close()
}

func (b *boltBackend) Path() string { return b.path }

func (b *boltBackend) AcquireConsumerLease(name, owner string, ttlMs int64) (bool, error) {
	return true, nil
}

func (b *boltBackend) ReleaseConsumerLease(name, owner string) error {
	return nil
}

func (b *boltBackend) AdvanceConsumerCursor(name, owner string, seq uint64) (bool, error) {
	err := b.Update(func(tx *Tx) error {
		bk := tx.Bucket([]byte(BConsumers))
		cur := DecodeBE64(bk.Get([]byte(name)))
		if seq <= cur {
			return nil
		}
		return bk.Put([]byte(name), be64(seq))
	})
	if err != nil {
		return false, err
	}
	return true, nil
}

type boltTx struct {
	tx *bbolt.Tx
}

func (t *boltTx) Bucket(name []byte) BucketDriver {
	b := t.tx.Bucket(name)
	if b == nil {
		return nil
	}
	return &boltBucket{b: b}
}

func (t *boltTx) CreateBucketIfNotExists(name []byte) (BucketDriver, error) {
	b, err := t.tx.CreateBucketIfNotExists(name)
	if err != nil {
		return nil, err
	}
	return &boltBucket{b: b}, nil
}

type boltBucket struct {
	b *bbolt.Bucket
}

func (b *boltBucket) Get(key []byte) []byte {
	v := b.b.Get(key)
	if v == nil {
		return nil
	}
	return append([]byte(nil), v...)
}

func (b *boltBucket) Put(key, value []byte) error {
	return b.b.Put(key, value)
}

func (b *boltBucket) Delete(key []byte) error {
	return b.b.Delete(key)
}

func (b *boltBucket) ForEach(fn func(k, v []byte) error) error {
	return b.b.ForEach(fn)
}

func (b *boltBucket) Cursor() CursorDriver {
	return &boltCursor{c: b.b.Cursor()}
}

func (b *boltBucket) Stats() BucketStats {
	s := b.b.Stats()
	return BucketStats{KeyN: s.KeyN}
}

type boltCursor struct {
	c *bbolt.Cursor
}

func copyPair(k, v []byte) ([]byte, []byte) {
	if k == nil {
		return nil, nil
	}
	outK := append([]byte(nil), k...)
	if v == nil {
		return outK, nil
	}
	return outK, append([]byte(nil), v...)
}

func (c *boltCursor) First() ([]byte, []byte) {
	return copyPair(c.c.First())
}

func (c *boltCursor) Next() ([]byte, []byte) {
	return copyPair(c.c.Next())
}

func (c *boltCursor) Seek(prefix []byte) ([]byte, []byte) {
	return copyPair(c.c.Seek(prefix))
}

func (s *Store) Snapshot(dst string) error {
	if s == nil || s.backend == nil {
		return fmt.Errorf("store not open")
	}
	bb, ok := s.backend.(*boltBackend)
	if !ok {
		return fmt.Errorf("snapshot is only supported for bbolt backend")
	}
	return bb.db.View(func(tx *bbolt.Tx) error {
		f, err := createFile(dst)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = tx.WriteTo(f)
		return err
	})
}
