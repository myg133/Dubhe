package store

type BucketStats struct {
	KeyN int
}

type CursorDriver interface {
	First() ([]byte, []byte)
	Next() ([]byte, []byte)
	Seek(prefix []byte) ([]byte, []byte)
}

type BucketDriver interface {
	Get(key []byte) []byte
	Put(key, value []byte) error
	Delete(key []byte) error
	ForEach(fn func(k, v []byte) error) error
	Cursor() CursorDriver
	Stats() BucketStats
}

type TxDriver interface {
	Bucket(name []byte) BucketDriver
	CreateBucketIfNotExists(name []byte) (BucketDriver, error)
}

type Backend interface {
	Update(fn func(*Tx) error) error
	View(fn func(*Tx) error) error
	Close() error
	Path() string
}

type LeaseBackend interface {
	AcquireConsumerLease(name, owner string, ttlMs int64) (bool, error)
	ReleaseConsumerLease(name, owner string) error
}

type FencedLeaseBackend interface {
	LeaseBackend
	AdvanceConsumerCursor(name, owner string, seq uint64) (bool, error)
}

type Tx struct {
	driver TxDriver
}

func WrapTx(driver TxDriver) *Tx {
	return &Tx{driver: driver}
}

func BucketNames() []string {
	return append([]string(nil), allBuckets...)
}

func (tx *Tx) Bucket(name []byte) *Bucket {
	if tx == nil || tx.driver == nil {
		return nil
	}
	d := tx.driver.Bucket(name)
	if d == nil {
		return nil
	}
	return &Bucket{driver: d}
}

func (tx *Tx) CreateBucketIfNotExists(name []byte) (*Bucket, error) {
	d, err := tx.driver.CreateBucketIfNotExists(name)
	if err != nil {
		return nil, err
	}
	return &Bucket{driver: d}, nil
}

type Bucket struct {
	driver BucketDriver
}

func (b *Bucket) Get(key []byte) []byte {
	if b == nil || b.driver == nil {
		return nil
	}
	return b.driver.Get(key)
}

func (b *Bucket) Put(key, value []byte) error {
	return b.driver.Put(key, value)
}

func (b *Bucket) Delete(key []byte) error {
	return b.driver.Delete(key)
}

func (b *Bucket) ForEach(fn func(k, v []byte) error) error {
	if b == nil || b.driver == nil {
		return nil
	}
	return b.driver.ForEach(fn)
}

func (b *Bucket) Cursor() *Cursor {
	if b == nil || b.driver == nil {
		return &Cursor{driver: emptyCursor{}}
	}
	return &Cursor{driver: b.driver.Cursor()}
}

func (b *Bucket) Stats() BucketStats {
	if b == nil || b.driver == nil {
		return BucketStats{}
	}
	return b.driver.Stats()
}

type Cursor struct {
	driver CursorDriver
}

func (c *Cursor) First() ([]byte, []byte) {
	if c == nil || c.driver == nil {
		return nil, nil
	}
	return c.driver.First()
}

func (c *Cursor) Next() ([]byte, []byte) {
	if c == nil || c.driver == nil {
		return nil, nil
	}
	return c.driver.Next()
}

func (c *Cursor) Seek(prefix []byte) ([]byte, []byte) {
	if c == nil || c.driver == nil {
		return nil, nil
	}
	return c.driver.Seek(prefix)
}

type emptyCursor struct{}

func (emptyCursor) First() ([]byte, []byte)             { return nil, nil }
func (emptyCursor) Next() ([]byte, []byte)              { return nil, nil }
func (emptyCursor) Seek(prefix []byte) ([]byte, []byte) { return nil, nil }
