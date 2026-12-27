package northbound

import (
	"encoding/json"
	"sync"
	"time"

	"agentos/core/hub"
)

type Subscription struct {
	ID          string         `json:"subscription_id"`
	Topics      []string       `json:"topics"`
	Filters     map[string]any `json:"filters,omitempty"`
	CreatedAtMs int64          `json:"created_at_ms"`
}

type PullEvent struct {
	Seq       int64           `json:"seq"`
	Type      string          `json:"type"`
	Topic     string          `json:"topic,omitempty"`
	TsMs      int64           `json:"ts_ms"`
	SessionID string          `json:"session_id,omitempty"`
	TraceID   string          `json:"trace_id,omitempty"`
	ReplyTo   string          `json:"reply_to,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

type Session struct {
	ID            string
	Identity      hub.Identity
	ClientID      string
	ClientType    string
	Locale        string
	Caps          Capabilities
	TraceID       string
	CreatedAtMs   int64
	LastSeenMs    int64
	ExpiresAtMs   int64
	Subscriptions map[string]Subscription
	Pull          []PullEvent
	PullSeq       int64
	PushAvailable bool
	Out           chan []byte
	mu            sync.Mutex
}

func (s *Session) Touch(nowMs int64, ttlMs int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.LastSeenMs = nowMs
	if ttlMs > 0 {
		s.ExpiresAtMs = nowMs + ttlMs
	}
}

func (s *Session) ListSubscriptions() []Subscription {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Subscription, 0, len(s.Subscriptions))
	for _, sub := range s.Subscriptions {
		out = append(out, sub)
	}
	return out
}

func (s *Session) SetSubscription(sub Subscription) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Subscriptions == nil {
		s.Subscriptions = map[string]Subscription{}
	}
	s.Subscriptions[sub.ID] = sub
	return len(s.Subscriptions), nil
}

func (s *Session) AppendPull(ev PullEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.PullSeq++
	ev.Seq = s.PullSeq
	if ev.SessionID == "" {
		ev.SessionID = s.ID
	}
	if ev.TsMs == 0 {
		ev.TsMs = time.Now().UnixMilli()
	}
	s.Pull = append(s.Pull, ev)
	if len(s.Pull) > 1024 {
		s.Pull = append([]PullEvent(nil), s.Pull[len(s.Pull)-1024:]...)
	}
}

func (s *Session) ReadPull(sinceSeq int64, limit int) ([]PullEvent, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	out := []PullEvent{}
	for _, ev := range s.Pull {
		if ev.Seq > sinceSeq {
			out = append(out, ev)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, s.PullSeq
}

func (s *Session) MarkPushUnavailable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	was := s.PushAvailable
	s.PushAvailable = false
	return was
}

func (s *Session) PushAvailableState() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.PushAvailable
}

type Store interface {
	PutSession(s *Session)
	GetSession(id string) (*Session, bool)
	DeleteSession(id string)
	ListSessions() []*Session
	PurgeExpired(nowMs int64)
}

type MemoryStore struct {
	mu       sync.RWMutex
	sessions map[string]*Session
	ttlMs    int64
}

func NewMemoryStore(ttl time.Duration) *MemoryStore {
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	return &MemoryStore{sessions: map[string]*Session{}, ttlMs: ttl.Milliseconds()}
}

func (m *MemoryStore) PutSession(s *Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[s.ID] = s
}

func (m *MemoryStore) GetSession(id string) (*Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[id]
	return s, ok
}

func (m *MemoryStore) DeleteSession(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, id)
}

func (m *MemoryStore) ListSessions() []*Session {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, s)
	}
	return out
}

func (m *MemoryStore) PurgeExpired(nowMs int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.sessions {
		s.mu.Lock()
		exp := s.ExpiresAtMs
		s.mu.Unlock()
		if exp > 0 && exp <= nowMs {
			delete(m.sessions, id)
		}
	}
}

func (m *MemoryStore) TTLMs() int64 { return m.ttlMs }
