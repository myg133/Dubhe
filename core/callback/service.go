package callback

import (
	"context"
	cryptoRand "crypto/rand"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/hub"
	"agentos/core/store"
)

type Options struct {
	Cfg               config.CallbackPushConfig
	CoreID            string
	Store             *store.Store
	Audit             *audit.Logger
	Now               func() time.Time
	Tick              time.Duration
	ChallengeBackoffs []time.Duration
	Jitter            func(attempt int, base time.Duration) time.Duration
	Lookup            lookupFunc
}

type Service struct {
	cfg               config.CallbackPushConfig
	coreID            string
	st                *store.Store
	au                *audit.Logger
	now               func() time.Time
	tick              time.Duration
	challengeBackoffs []time.Duration
	jitter            func(int, time.Duration) time.Duration
	lookup            lookupFunc
	caPool            *x509.CertPool

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu             sync.Mutex
	key            []byte
	nonces         map[string]string
	inflight       map[string]int
	hostInflight   map[string]int
	globalInflight int
	subLimiters    map[string]*tokenBucket
	globalLimiter  *tokenBucket
	challengeLimit *slidingWindow
	challengeGlob  *slidingWindow
	statusSink     func(hub.CallbackStatusEvent)
	taskBuilder    func(ctx context.Context, ident hub.Identity, taskID, contextID string) (map[string]any, bool)
}

func New(opts Options) (*Service, error) {
	pool, err := buildCAPool(opts.Cfg.CAFile)
	if err != nil {
		return nil, err
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Tick <= 0 {
		opts.Tick = 50 * time.Millisecond
	}
	if len(opts.ChallengeBackoffs) == 0 {
		opts.ChallengeBackoffs = []time.Duration{time.Second, 2 * time.Second}
	}
	if opts.Jitter == nil {
		opts.Jitter = defaultJitter
	}
	if opts.CoreID == "" {
		opts.CoreID = "core-1"
	}
	if opts.Lookup == nil {
		opts.Lookup = defaultLookup
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{
		cfg: opts.Cfg, coreID: opts.CoreID, st: opts.Store, au: opts.Audit,
		now: opts.Now, tick: opts.Tick, challengeBackoffs: opts.ChallengeBackoffs,
		jitter: opts.Jitter, lookup: opts.Lookup, caPool: pool,
		ctx: ctx, cancel: cancel,
		nonces: map[string]string{}, inflight: map[string]int{}, hostInflight: map[string]int{},
		subLimiters:    map[string]*tokenBucket{},
		globalLimiter:  newTokenBucket(opts.Cfg.GlobalRateLimitPerMin, opts.Now().UnixMilli()),
		challengeLimit: newSlidingWindow(opts.Cfg.ChallengeRateLimitPer10Min, 600000),
		challengeGlob:  newSlidingWindow(20, 600000),
	}
	if opts.Cfg.Enabled {
		keyPath := strings.TrimSpace(opts.Cfg.SecretKeyFile)
		if keyPath == "" {
			return nil, errors.New("callback push secret_key_file is required")
		}
		key, kerr := loadOrCreateKey(keyPath)
		if kerr != nil {
			cancel()
			return nil, kerr
		}
		s.key = key
		s.wg.Add(1)
		go s.run()
	}
	return s, nil
}

func buildCAPool(caFile string) (*x509.CertPool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	path := strings.TrimSpace(caFile)
	if path == "" {
		return pool, nil
	}
	raw, rerr := os.ReadFile(path)
	if rerr != nil {
		return nil, fmt.Errorf("callback push ca_file: %w", rerr)
	}
	if !pool.AppendCertsFromPEM(raw) {
		return nil, errors.New("callback push ca_file has no valid certificate")
	}
	return pool, nil
}

func defaultLookup(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.IP)
	}
	return out, nil
}

func defaultJitter(attempt int, base time.Duration) time.Duration {
	if base <= 0 {
		return base
	}
	span := base / 5
	if span <= 0 {
		return base
	}
	n := int64(span)*2 + 1
	buf := make([]byte, 8)
	_, _ = cryptoRand.Read(buf)
	var v uint64
	for _, b := range buf {
		v = v<<8 | uint64(b)
	}
	delta := int64(v%uint64(n)) - int64(span)
	return base + time.Duration(delta)
}

func (s *Service) CallbackEnabled() bool { return s.cfg.Enabled }

func (s *Service) Stop() {
	if s == nil {
		return
	}
	s.cancel()
	s.wg.Wait()
}

func (s *Service) nowMs() int64 { return s.now().UnixMilli() }

func (s *Service) SetCallbackStatusSink(fn func(hub.CallbackStatusEvent)) {
	s.mu.Lock()
	s.statusSink = fn
	s.mu.Unlock()
}

func (s *Service) SetTaskBuilder(fn func(ctx context.Context, ident hub.Identity, taskID, contextID string) (map[string]any, bool)) {
	s.mu.Lock()
	s.taskBuilder = fn
	s.mu.Unlock()
}

func (s *Service) emitStatus(sub *persistedSub, state, reason string, expiresAtMs int64) {
	s.mu.Lock()
	sink := s.statusSink
	s.mu.Unlock()
	if sink == nil || sub == nil {
		return
	}
	sink(hub.CallbackStatusEvent{
		Subject: sub.Subject, ClientID: sub.ClientID, CallbackID: sub.CallbackID,
		State: state, Reason: reason, ExpiresAtMs: expiresAtMs,
	})
}

func (s *Service) appendAudit(decision, subject, dept, clientID, traceID string, detail map[string]any) error {
	if s.au == nil {
		return nil
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, aerr := s.au.Append(audit.Record{
		EventType:   audit.TypeCallback,
		Decision:    decision,
		RequesterID: subject,
		DeptID:      dept,
		Principal:   &audit.Principal{UserID: subject, ClientID: clientID, AgentID: "stargate-callback"},
		TraceID:     traceID,
		Detail:      string(raw),
	})
	return aerr
}

func (s *Service) bestEffortAudit(decision, subject, dept, clientID, traceID string, detail map[string]any) {
	_ = s.appendAudit(decision, subject, dept, clientID, traceID, detail)
}

func (s *Service) seal(aad string, cred hub.CallbackCredential) (string, error) {
	s.mu.Lock()
	key := append([]byte(nil), s.key...)
	s.mu.Unlock()
	if len(key) != 32 {
		return "", errors.New("callback credential key unavailable")
	}
	return sealCredential(key, aad, cred)
}

func (s *Service) open(aad, sealed string) (hub.CallbackCredential, error) {
	s.mu.Lock()
	key := append([]byte(nil), s.key...)
	s.mu.Unlock()
	if len(key) != 32 {
		return hub.CallbackCredential{}, errors.New("callback credential key unavailable")
	}
	return openCredential(key, aad, sealed)
}

func (s *Service) limiterFor(callbackID string, nowMs int64) *tokenBucket {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.subLimiters[callbackID]
	if !ok {
		b = newTokenBucket(s.cfg.RateLimitPerMin, nowMs)
		s.subLimiters[callbackID] = b
	}
	return b
}

func (s *Service) allowRate(callbackID string, nowMs int64) bool {
	if !s.limiterFor(callbackID, nowMs).allow(nowMs) {
		return false
	}
	return s.globalLimiter.allow(nowMs)
}

func (s *Service) incInflight(callbackID, host string) {
	s.mu.Lock()
	s.inflight[callbackID]++
	s.hostInflight[host]++
	s.globalInflight++
	s.mu.Unlock()
}

func (s *Service) decInflight(callbackID, host string) {
	s.mu.Lock()
	if s.inflight[callbackID] > 0 {
		s.inflight[callbackID]--
	}
	if s.hostInflight[host] > 0 {
		s.hostInflight[host]--
	}
	if s.globalInflight > 0 {
		s.globalInflight--
	}
	s.mu.Unlock()
}

func (s *Service) inflightSnapshot() (map[string]int, map[string]int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	subs := make(map[string]int, len(s.inflight))
	for k, v := range s.inflight {
		subs[k] = v
	}
	hosts := make(map[string]int, len(s.hostInflight))
	for k, v := range s.hostInflight {
		hosts[k] = v
	}
	return subs, hosts, s.globalInflight
}
