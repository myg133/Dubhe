package pipeline

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/google/uuid"

	"agentos/core/store"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

const (
	ConsumerFunnel    = "consumer_funnel"
	ConsumerSituation = "consumer_situation"
	ConsumerAudit     = "consumer_audit"
	ConsumerReplay    = "consumer_replay"
)

type Consumer interface {
	Name() string
	Handle(ctx context.Context, rec *store.EventRecord, ev *pb.Event) error
}

type Dispatcher struct {
	st         *store.Store
	onProgress func()
	leaseOwner string
	leaseTTL   time.Duration

	mu        sync.Mutex
	consumers map[string]Consumer
	order     []string
	paused    map[string]bool
	gates     map[string]func() bool
	cursors   map[string]uint64
	lastSeq   uint64
	notify    chan struct{}
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	started   bool
}

func NewDispatcher(st *store.Store, onProgress func()) *Dispatcher {
	return &Dispatcher{
		st:         st,
		onProgress: onProgress,
		leaseOwner: "dispatcher-" + uuid.NewString()[:8],
		leaseTTL:   3 * time.Second,
		consumers:  map[string]Consumer{},
		paused:     map[string]bool{},
		gates:      map[string]func() bool{},
		cursors:    map[string]uint64{},
		notify:     make(chan struct{}, 1),
	}
}

func (d *Dispatcher) SetLease(owner string, ttl time.Duration) {
	if owner != "" {
		d.leaseOwner = owner
	}
	if ttl > 0 {
		d.leaseTTL = ttl
	}
}

func (d *Dispatcher) Owner() string { return d.leaseOwner }

func (d *Dispatcher) Register(c Consumer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, exists := d.consumers[c.Name()]; !exists {
		d.order = append(d.order, c.Name())
	}
	d.consumers[c.Name()] = c
}

func (d *Dispatcher) Start(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.started {
		return errors.New("dispatcher already started")
	}
	d.started = true
	d.ctx, d.cancel = context.WithCancel(ctx)
	for _, name := range d.order {
		cur, err := d.st.GetConsumerCursor(name)
		if err != nil {
			d.cancel()
			return err
		}
		d.cursors[name] = cur
	}
	seq, err := d.st.LastEventSeq()
	if err != nil {
		d.cancel()
		return err
	}
	d.lastSeq = seq
	for _, name := range d.order {
		d.wg.Add(1)
		go d.run(d.ctx, name, d.consumers[name])
	}
	return nil
}

func (d *Dispatcher) Stop() {
	d.mu.Lock()
	cancel := d.cancel
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	d.wg.Wait()
}

func (d *Dispatcher) Notify() {
	seq, err := d.st.LastEventSeq()
	if err == nil {
		d.mu.Lock()
		if seq > d.lastSeq {
			d.lastSeq = seq
		}
		d.mu.Unlock()
	}
	select {
	case d.notify <- struct{}{}:
	default:
	}
}

func (d *Dispatcher) Pause(name string) {
	d.mu.Lock()
	d.paused[name] = true
	d.mu.Unlock()
	d.wakeAll()
}

func (d *Dispatcher) Resume(name string) {
	d.mu.Lock()
	delete(d.paused, name)
	d.mu.Unlock()
	d.wakeAll()
}

func (d *Dispatcher) SetGate(name string, fn func() bool) {
	d.mu.Lock()
	if fn == nil {
		delete(d.gates, name)
	} else {
		d.gates[name] = fn
	}
	d.mu.Unlock()
	d.wakeAll()
}

func (d *Dispatcher) NotifyAll() { d.wakeAll() }

func (d *Dispatcher) blocked(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.paused[name] {
		return true
	}
	if g := d.gates[name]; g != nil && !g() {
		return true
	}
	return false
}

func (d *Dispatcher) wakeAll() {
	select {
	case d.notify <- struct{}{}:
	default:
	}
}

func (d *Dispatcher) IsPaused(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.paused[name]
}

func (d *Dispatcher) Backlog() int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.order) == 0 {
		return 0
	}
	var minCursor uint64 = ^uint64(0)
	for _, name := range d.order {
		if c := d.cursors[name]; c < minCursor {
			minCursor = c
		}
	}
	if d.lastSeq <= minCursor {
		return 0
	}
	return int64(d.lastSeq - minCursor)
}

func (d *Dispatcher) ConsumerCursor(name string) uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cursors[name]
}

func (d *Dispatcher) Cursors() map[string]uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(map[string]uint64, len(d.cursors))
	for k, v := range d.cursors {
		out[k] = v
	}
	return out
}

func (d *Dispatcher) renewLease(ctx context.Context, name string, lost chan<- struct{}, cancel context.CancelFunc) {
	interval := d.leaseTTL / 3
	if interval < 50*time.Millisecond {
		interval = 50 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			held, err := d.st.AcquireConsumerLease(name, d.leaseOwner, d.leaseTTL)
			if err != nil || !held {
				if err != nil {
					log.Printf("[pipeline] consumer %s lease renew: %v", name, err)
				} else {
					log.Printf("[pipeline] consumer %s lease lost", name)
				}
				cancel()
				select {
				case lost <- struct{}{}:
				default:
				}
				return
			}
		}
	}
}

func (d *Dispatcher) run(ctx context.Context, name string, c Consumer) {
	defer d.wg.Done()
	defer func() { _ = d.st.ReleaseConsumerLease(name, d.leaseOwner) }()
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if d.blocked(name) {
			select {
			case <-ctx.Done():
				return
			case <-d.notify:
			case <-ticker.C:
			}
			continue
		}
		held, lerr := d.st.AcquireConsumerLease(name, d.leaseOwner, d.leaseTTL)
		if lerr != nil || !held {
			if lerr != nil {
				log.Printf("[pipeline] consumer %s lease error: %v", name, lerr)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(80 * time.Millisecond):
			}
			continue
		}
		leaseCtx, leaseCancel := context.WithCancel(ctx)
		lost := make(chan struct{}, 1)
		go d.renewLease(leaseCtx, name, lost, leaseCancel)
		sessionEnded := false
		for !sessionEnded {
			if ctx.Err() != nil {
				leaseCancel()
				return
			}
			select {
			case <-lost:
				sessionEnded = true
				continue
			default:
			}
			if d.blocked(name) {
				select {
				case <-ctx.Done():
					leaseCancel()
					return
				case <-lost:
					sessionEnded = true
				case <-d.notify:
				case <-ticker.C:
				}
				continue
			}
			if stored, serr := d.st.GetConsumerCursor(name); serr == nil {
				d.mu.Lock()
				if stored > d.cursors[name] {
					d.cursors[name] = stored
				}
				d.mu.Unlock()
			}
			d.mu.Lock()
			cursor := d.cursors[name]
			d.mu.Unlock()
			recs, err := d.st.ReadEventsAfter(cursor, 32)
			if err != nil {
				log.Printf("[pipeline] consumer %s read events: %v", name, err)
				select {
				case <-ctx.Done():
					leaseCancel()
					return
				case <-lost:
					sessionEnded = true
				case <-time.After(200 * time.Millisecond):
				}
				continue
			}
			if len(recs) == 0 {
				select {
				case <-ctx.Done():
					leaseCancel()
					return
				case <-lost:
					sessionEnded = true
				case <-d.notify:
				case <-ticker.C:
				}
				continue
			}
			progressed := false
			for _, rec := range recs {
				if ctx.Err() != nil {
					leaseCancel()
					return
				}
				select {
				case <-lost:
					sessionEnded = true
				default:
				}
				if sessionEnded {
					break
				}
				if d.blocked(name) {
					sessionEnded = true
					break
				}
				stillHeld, herr := d.st.AcquireConsumerLease(name, d.leaseOwner, d.leaseTTL)
				if herr != nil || !stillHeld {
					if herr != nil {
						log.Printf("[pipeline] consumer %s lease check: %v", name, herr)
					}
					sessionEnded = true
					break
				}
				ev, err := rec.EventPB()
				if err != nil {
					log.Printf("[pipeline] consumer %s decode event seq=%d: %v", name, rec.Seq, err)
					owned, aerr := d.advance(name, rec.Seq)
					if aerr != nil {
						log.Printf("[pipeline] consumer %s persist cursor: %v", name, aerr)
						sessionEnded = true
						break
					}
					if !owned {
						sessionEnded = true
						break
					}
					progressed = true
					continue
				}
				if err := c.Handle(leaseCtx, rec, ev); err != nil {
					log.Printf("[pipeline] consumer %s handle seq=%d: %v (will retry)", name, rec.Seq, err)
					select {
					case <-ctx.Done():
						leaseCancel()
						return
					case <-lost:
						sessionEnded = true
					case <-time.After(150 * time.Millisecond):
					}
					break
				}
				owned, aerr := d.advance(name, rec.Seq)
				if aerr != nil {
					log.Printf("[pipeline] consumer %s persist cursor: %v", name, aerr)
					sessionEnded = true
					break
				}
				if !owned {
					sessionEnded = true
					break
				}
				d.mu.Lock()
				if rec.Seq > d.lastSeq {
					d.lastSeq = rec.Seq
				}
				d.mu.Unlock()
				progressed = true
			}
			if progressed && d.onProgress != nil {
				d.onProgress()
			}
		}
		leaseCancel()
	}
}

func (d *Dispatcher) advance(name string, seq uint64) (bool, error) {
	owned, err := d.st.AdvanceConsumerCursor(name, d.leaseOwner, seq)
	if err != nil || !owned {
		return owned, err
	}
	d.mu.Lock()
	if seq > d.cursors[name] {
		d.cursors[name] = seq
	}
	d.mu.Unlock()
	return true, nil
}
