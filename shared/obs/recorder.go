package obs

import (
	"context"
	"sync"
	"time"
)

type Recorder struct {
	mu           sync.Mutex
	component    string
	cfg          Config
	startMs      int64
	counters     map[string]map[string]*counterSeries
	gauges       map[string]map[string]*gaugeSeries
	hists        map[string]map[string]*histSeries
	spans        []Span
	logs         []LogEntry
	exportedSpan int
	exportedLog  int
	otlp         OTLPStats
	exportCancel context.CancelFunc
	exportDone   chan struct{}
	exportGen    int64
	now          func() time.Time
}

func NewRecorder() *Recorder {
	return &Recorder{
		cfg:      Config{TraceSampleRate: 1},
		startMs:  time.Now().UnixMilli(),
		counters: map[string]map[string]*counterSeries{},
		gauges:   map[string]map[string]*gaugeSeries{},
		hists:    map[string]map[string]*histSeries{},
		now:      time.Now,
	}
}

var (
	defaultMu  sync.RWMutex
	defaultRec = NewRecorder()
)

func Default() *Recorder {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultRec
}

func Configure(cfg Config, component string) *Recorder {
	defaultMu.Lock()
	rec := defaultRec
	defaultMu.Unlock()
	rec.configure(cfg, component)
	return rec
}

func Reset() {
	defaultMu.Lock()
	old := defaultRec
	defaultRec = NewRecorder()
	defaultMu.Unlock()
	old.shutdown(context.Background())
}

func SnapshotNow() Snapshot {
	return Default().Snapshot()
}

func OverviewNow() Overview {
	return Default().Overview()
}

func Shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	Default().shutdown(ctx)
}

func (r *Recorder) nowMs() int64 { return r.now().UnixMilli() }

func (r *Recorder) Reset() {
	r.mu.Lock()
	r.counters = map[string]map[string]*counterSeries{}
	r.gauges = map[string]map[string]*gaugeSeries{}
	r.hists = map[string]map[string]*histSeries{}
	r.spans = nil
	r.logs = nil
	r.exportedSpan = 0
	r.exportedLog = 0
	r.startMs = r.nowMs()
	r.mu.Unlock()
}
