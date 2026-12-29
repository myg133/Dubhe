package callback

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"agentos/core/config"
	"agentos/core/hub"
)

func TestDeliveryIDDeterministic(t *testing.T) {
	a := deriveDeliveryID("cb-7f3a9c2d1e4b", 42)
	b := deriveDeliveryID("cb-7f3a9c2d1e4b", 42)
	if a != b || !strings.HasPrefix(a, "dlv-") || len(a) != 4+16 {
		t.Fatalf("delivery id unexpected: %q %q", a, b)
	}
	if a == deriveDeliveryID("cb-7f3a9c2d1e4b", 43) || a == deriveDeliveryID("cb-other", 42) {
		t.Fatal("delivery id must depend on callback_id and seq")
	}
	sum := sha256.Sum256([]byte("callback.v1|cb-7f3a9c2d1e4b|42"))
	want := "dlv-" + hex.EncodeToString(sum[:])[:16]
	if a != want {
		t.Fatalf("delivery id=%q want %q", a, want)
	}
}

func TestCredentialSealRoundTripAndTamper(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	cred := hub.CallbackCredential{HMACSecret: "c2VjcmV0", BearerToken: "bearer-value"}
	sealed, err := sealCredential(key, "cb-1", cred)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, "secret") || strings.Contains(sealed, "bearer-value") {
		t.Fatal("sealed credential leaks plaintext")
	}
	opened, err := openCredential(key, "cb-1", sealed)
	if err != nil || opened != cred {
		t.Fatalf("open mismatch: %+v err=%v", opened, err)
	}
	if _, err := openCredential(key, "cb-2", sealed); err == nil {
		t.Fatal("wrong aad must fail")
	}
	tampered := []byte(sealed)
	if tampered[len(tampered)-1] == 'A' {
		tampered[len(tampered)-1] = 'B'
	} else {
		tampered[len(tampered)-1] = 'A'
	}
	if _, err := openCredential(key, "cb-1", string(tampered)); err == nil {
		t.Fatal("tampered ciphertext must fail")
	}
	keyPath := t.TempDir() + "/sub/key"
	k1, kerr := loadOrCreateKey(keyPath)
	if kerr != nil || len(k1) != 32 {
		t.Fatalf("key create failed: len=%d err=%v", len(k1), kerr)
	}
	raw, rerr := os.ReadFile(keyPath)
	if rerr != nil || len(raw) != 32 {
		t.Fatalf("key file not persisted: len=%d err=%v", len(raw), rerr)
	}
	k2, kerr := loadOrCreateKey(keyPath)
	if kerr != nil || !bytes.Equal(k1, k2) {
		t.Fatal("key reload mismatch")
	}
}

func TestSignedHeadersAndTimestamp(t *testing.T) {
	secretRaw := []byte("0123456789abcdef0123456789abcdef")
	cred := hub.CallbackCredential{HMACSecret: base64.RawURLEncoding.EncodeToString(secretRaw), BearerToken: "tok-123"}
	s := &Service{}
	body := []byte(`{"v":"callback.v1"}`)
	hdrs, err := s.signedHeaders(headerInput{
		callbackID: "cb-1", deliveryID: "dlv-1", seq: 7, includeSeq: true,
		notificationType: hub.CallbackTypeTaskTerminal, attempt: 2, tsMs: 1798560123456, cred: cred, body: body,
	})
	if err != nil {
		t.Fatal(err)
	}
	if hdrs.Get("X-Dubhe-Timestamp") != "1798560123456" || hdrs.Get("X-Dubhe-Seq") != "7" || hdrs.Get("X-Dubhe-Attempt") != "2" {
		t.Fatalf("headers unexpected: %v", hdrs)
	}
	if hdrs.Get("X-Dubhe-Delivery-Id") != "dlv-1" || hdrs.Get("X-Dubhe-Callback-Id") != "cb-1" || hdrs.Get("X-Dubhe-Notification-Type") != "task.terminal" {
		t.Fatalf("id headers unexpected: %v", hdrs)
	}
	if hdrs.Get("User-Agent") != "Dubhe-Callback/1.0" || hdrs.Get("Content-Type") != "application/json" {
		t.Fatalf("fixed headers unexpected: %v", hdrs)
	}
	if hdrs.Get("Authorization") != "Bearer tok-123" {
		t.Fatalf("bearer header missing: %q", hdrs.Get("Authorization"))
	}
	mac := hmac.New(sha256.New, secretRaw)
	mac.Write([]byte("1798560123456"))
	mac.Write([]byte("."))
	mac.Write(body)
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if hdrs.Get("X-Dubhe-Signature") != wantSig {
		t.Fatalf("signature=%q want %q", hdrs.Get("X-Dubhe-Signature"), wantSig)
	}
	noBearer := cred
	noBearer.BearerToken = ""
	hdrs2, err := s.signedHeaders(headerInput{callbackID: "cb-1", deliveryID: "chl-1", notificationType: "challenge", attempt: 1, tsMs: 1, cred: noBearer, body: body, challengeID: "chl-1"})
	if err != nil {
		t.Fatal(err)
	}
	if hdrs2.Get("Authorization") != "" || hdrs2.Get("X-Dubhe-Seq") != "" || hdrs2.Get("X-Dubhe-Challenge-Id") != "chl-1" {
		t.Fatalf("challenge headers unexpected: %v", hdrs2)
	}
}

func TestRetryDelayAndBackoffBounds(t *testing.T) {
	jitter := func(attempt int, base time.Duration) time.Duration { return base }
	s := &Service{cfg: config.CallbackPushConfig{BackoffBaseMs: 1000, BackoffMaxMs: 5000}, jitter: jitter}
	cases := []struct {
		attempt int
		retry   int64
		wantMS  int64
	}{
		{1, 0, 1000}, {2, 0, 2000}, {3, 0, 4000}, {4, 0, 5000}, {10, 0, 5000},
		{1, 2500, 2500}, {1, 999999, 5000},
	}
	for _, tc := range cases {
		got := s.retryDelay(tc.attempt, tc.retry)
		if got.Milliseconds() != tc.wantMS {
			t.Fatalf("retryDelay(%d,%d)=%v want %dms", tc.attempt, tc.retry, got, tc.wantMS)
		}
	}
	base := time.Duration(1000) * time.Millisecond
	for i := 0; i < 200; i++ {
		d := defaultJitter(1, base)
		if d < base*8/10 || d > base*12/10 {
			t.Fatalf("jitter out of bounds: %v", d)
		}
	}
}

func TestRetryAfterParsing(t *testing.T) {
	if got := parseRetryAfter("3"); got != 3000 {
		t.Fatalf("seconds retry-after=%d", got)
	}
	if got := parseRetryAfter("bad"); got != 0 {
		t.Fatalf("bad retry-after=%d", got)
	}
	if got := parseRetryAfter("-1"); got != 0 {
		t.Fatalf("negative retry-after=%d", got)
	}
	future := time.Now().Add(2 * time.Second).UTC().Format(http.TimeFormat)
	if got := parseRetryAfter(future); got <= 0 || got > 3000 {
		t.Fatalf("date retry-after=%d", got)
	}
}

func TestDeadLetterWindowAndEvictionHelpers(t *testing.T) {
	sub := &persistedSub{}
	recordDeadLetterWindow(sub, 1000)
	recordDeadLetterWindow(sub, 2000)
	if deadLetterThresholdHit(sub, 2500) {
		t.Fatal("threshold hit with two dead letters")
	}
	recordDeadLetterWindow(sub, 3000)
	if !deadLetterThresholdHit(sub, 3500) {
		t.Fatal("threshold not hit with three dead letters")
	}
	if deadLetterThresholdHit(sub, 3000+deadLetterWindowMs+1) {
		t.Fatal("stale dead letters must not count")
	}
	if sub.DeadLetterCount != 3 {
		t.Fatalf("dead_letter_count=%d", sub.DeadLetterCount)
	}
	items := []*persistedItem{
		{Seq: 1, NotificationType: hub.CallbackTypeTaskTerminal, State: itemStateDeadLetter},
		{Seq: 2, NotificationType: hub.CallbackTypeEvent, State: itemStateQueued, ExpiresAtMs: 9999},
		{Seq: 3, NotificationType: hub.CallbackTypeEvent, State: itemStateInFlight, ExpiresAtMs: 9999},
	}
	victim := oldestEvictableEvent(items, 100)
	if victim == nil || victim.Seq != 2 {
		t.Fatalf("victim unexpected: %+v", victim)
	}
	if oldestEvictableEvent(items[:1], 100) != nil {
		t.Fatal("protected item must not be evicted")
	}
}

func TestRateLimiters(t *testing.T) {
	b := newTokenBucket(2, 1000)
	if !b.allow(1000) || !b.allow(1000) {
		t.Fatal("initial tokens missing")
	}
	if b.allow(1000) {
		t.Fatal("bucket must be empty")
	}
	if !b.allow(31000) {
		t.Fatal("refill after 30s for 2/min bucket failed")
	}
	w := newSlidingWindow(2, 600000)
	if ok, _ := w.allow("u", 1000); !ok {
		t.Fatal("window first hit failed")
	}
	if ok, _ := w.allow("u", 2000); !ok {
		t.Fatal("window second hit failed")
	}
	if ok, retry := w.allow("u", 3000); ok || retry <= 0 {
		t.Fatalf("window limit not enforced: ok=%v retry=%d", ok, retry)
	}
	if ok, _ := w.allow("other", 3000); !ok {
		t.Fatal("window key isolation broken")
	}
}
