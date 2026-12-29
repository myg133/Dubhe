package callback

import "sync"

type tokenBucket struct {
	mu       sync.Mutex
	capacity float64
	rateMs   float64
	tokens   float64
	lastMs   int64
}

func newTokenBucket(perMin int, nowMs int64) *tokenBucket {
	capv := float64(perMin)
	return &tokenBucket{capacity: capv, rateMs: capv / 60000.0, tokens: capv, lastMs: nowMs}
}

func (b *tokenBucket) allow(nowMs int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if nowMs > b.lastMs {
		b.tokens += float64(nowMs-b.lastMs) * b.rateMs
		if b.tokens > b.capacity {
			b.tokens = b.capacity
		}
		b.lastMs = nowMs
	}
	if b.tokens >= 1 {
		b.tokens -= 1
		return true
	}
	return false
}

type slidingWindow struct {
	mu     sync.Mutex
	window int64
	limit  int
	hits   map[string][]int64
}

func newSlidingWindow(limit int, windowMs int64) *slidingWindow {
	return &slidingWindow{window: windowMs, limit: limit, hits: map[string][]int64{}}
}

func (w *slidingWindow) countLocked(key string, nowMs int64) []int64 {
	cut := nowMs - w.window
	src := w.hits[key]
	kept := src[:0]
	for _, t := range src {
		if t > cut {
			kept = append(kept, t)
		}
	}
	w.hits[key] = kept
	return kept
}

func (w *slidingWindow) allow(key string, nowMs int64) (bool, int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	kept := w.countLocked(key, nowMs)
	if len(kept) >= w.limit {
		retry := kept[0] + w.window - nowMs
		if retry < 1 {
			retry = 1
		}
		return false, retry
	}
	w.hits[key] = append(kept, nowMs)
	return true, 0
}
