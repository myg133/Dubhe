package callback

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"

	"agentos/core/store"
)

const (
	itemStateQueued     = "queued"
	itemStateInFlight   = "in_flight"
	itemStateRetryWait  = "retry_wait"
	itemStateDelivered  = "delivered"
	itemStateDeadLetter = "dead_letter"

	challengeStatePending  = "pending"
	challengeStateVerified = "verified"
	challengeStateFailed   = "failed"
)

type pendingConfig struct {
	URL              string         `json:"url"`
	URLHost          string         `json:"url_host"`
	URLPathSHA256    string         `json:"url_path_sha256"`
	CredentialSealed string         `json:"credential_sealed"`
	Types            []string       `json:"types"`
	Topics           []string       `json:"topics"`
	Filters          map[string]any `json:"filters,omitempty"`
	ChallengeID      string         `json:"challenge_id"`
}

type persistedSub struct {
	CallbackID           string         `json:"callback_id"`
	Subject              string         `json:"subject"`
	DeptID               string         `json:"dept_id"`
	MaxSensitivity       string         `json:"max_sensitivity"`
	Roles                []string       `json:"roles,omitempty"`
	ClientID             string         `json:"client_id"`
	Source               string         `json:"source"`
	WireProfile          string         `json:"wire_profile"`
	TaskID               string         `json:"task_id,omitempty"`
	URL                  string         `json:"url"`
	URLHost              string         `json:"url_host"`
	URLPathSHA256        string         `json:"url_path_sha256"`
	CredentialSealed     string         `json:"credential_sealed"`
	Types                []string       `json:"types"`
	Topics               []string       `json:"topics"`
	Filters              map[string]any `json:"filters,omitempty"`
	State                string         `json:"state"`
	StateBeforeChallenge string         `json:"state_before_challenge,omitempty"`
	NextSeq              int64          `json:"next_seq"`
	DeliveredSeq         int64          `json:"delivered_seq"`
	DeadLetterCount      int            `json:"dead_letter_count"`
	DeadLetterTimesMs    []int64        `json:"dead_letter_times_ms,omitempty"`
	CreatedAtMs          int64          `json:"created_at_ms"`
	UpdatedAtMs          int64          `json:"updated_at_ms"`
	ExpiresAtMs          int64          `json:"expires_at_ms"`
	LastErrorClass       string         `json:"last_error_class,omitempty"`
	ChallengeID          string         `json:"challenge_id,omitempty"`
	Pending              *pendingConfig `json:"pending,omitempty"`
}

type persistedItem struct {
	Seq              int64           `json:"seq"`
	DeliveryID       string          `json:"delivery_id"`
	NotificationType string          `json:"notification_type"`
	Topic            string          `json:"topic"`
	Sensitivity      string          `json:"sensitivity,omitempty"`
	TraceID          string          `json:"trace_id,omitempty"`
	PayloadJSON      json.RawMessage `json:"payload"`
	TaskID           string          `json:"task_id,omitempty"`
	ContextID        string          `json:"context_id,omitempty"`
	EnqueueAtMs      int64           `json:"enqueue_at_ms"`
	State            string          `json:"state"`
	Attempts         int             `json:"attempts"`
	NextAttemptAtMs  int64           `json:"next_attempt_at_ms,omitempty"`
	LeaseUntilMs     int64           `json:"lease_until_ms,omitempty"`
	LastHTTPStatus   int             `json:"last_http_status,omitempty"`
	LastErrorClass   string          `json:"last_error_class,omitempty"`
	DeliveredAtMs    int64           `json:"delivered_at_ms,omitempty"`
	DeadLetterAtMs   int64           `json:"dead_letter_at_ms,omitempty"`
	ExpiresAtMs      int64           `json:"expires_at_ms"`
}

type persistedChallenge struct {
	ChallengeID      string `json:"challenge_id"`
	CallbackID       string `json:"callback_id"`
	Subject          string `json:"subject"`
	ClientID         string `json:"client_id"`
	URL              string `json:"url"`
	CredentialSealed string `json:"credential_sealed"`
	NonceHash        string `json:"nonce_hash"`
	Attempts         int    `json:"attempts"`
	State            string `json:"state"`
	CreatedAtMs      int64  `json:"created_at_ms"`
	ExpiresAtMs      int64  `json:"expires_at_ms"`
}

func inboxPrefix(callbackID string) []byte {
	return append([]byte(callbackID), 0)
}

func inboxKey(callbackID string, seq int64) []byte {
	k := make([]byte, 0, len(callbackID)+9)
	k = append(k, callbackID...)
	k = append(k, 0)
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(seq))
	return append(k, b[:]...)
}

func itemSeqFromKey(k []byte) int64 {
	if len(k) < 8 {
		return 0
	}
	return int64(binary.BigEndian.Uint64(k[len(k)-8:]))
}

func deriveDeliveryID(callbackID string, seq int64) string {
	sum := sha256.Sum256([]byte("callback.v1|" + callbackID + "|" + strconv.FormatInt(seq, 10)))
	return "dlv-" + hex.EncodeToString(sum[:])[:16]
}

func getSubTx(tx *store.Tx, id string) (*persistedSub, bool, error) {
	b := tx.Bucket([]byte(store.BCallbackSubs))
	if b == nil {
		return nil, false, fmt.Errorf("callback_subs bucket missing")
	}
	raw := b.Get([]byte(id))
	if raw == nil {
		return nil, false, nil
	}
	var sub persistedSub
	if err := json.Unmarshal(raw, &sub); err != nil {
		return nil, false, err
	}
	return &sub, true, nil
}

func putSubTx(tx *store.Tx, sub *persistedSub) error {
	b := tx.Bucket([]byte(store.BCallbackSubs))
	if b == nil {
		return fmt.Errorf("callback_subs bucket missing")
	}
	raw, err := json.Marshal(sub)
	if err != nil {
		return err
	}
	return b.Put([]byte(sub.CallbackID), raw)
}

func listSubsTx(tx *store.Tx) ([]*persistedSub, error) {
	b := tx.Bucket([]byte(store.BCallbackSubs))
	out := []*persistedSub{}
	if b == nil {
		return out, nil
	}
	err := b.ForEach(func(k, v []byte) error {
		var sub persistedSub
		if err := json.Unmarshal(v, &sub); err != nil {
			return err
		}
		out = append(out, &sub)
		return nil
	})
	return out, err
}

func getItemTx(tx *store.Tx, callbackID string, seq int64) (*persistedItem, bool, error) {
	b := tx.Bucket([]byte(store.BCallbackInbox))
	if b == nil {
		return nil, false, fmt.Errorf("callback_inbox bucket missing")
	}
	raw := b.Get(inboxKey(callbackID, seq))
	if raw == nil {
		return nil, false, nil
	}
	var it persistedItem
	if err := json.Unmarshal(raw, &it); err != nil {
		return nil, false, err
	}
	return &it, true, nil
}

func putItemTx(tx *store.Tx, callbackID string, it *persistedItem) error {
	b := tx.Bucket([]byte(store.BCallbackInbox))
	if b == nil {
		return fmt.Errorf("callback_inbox bucket missing")
	}
	raw, err := json.Marshal(it)
	if err != nil {
		return err
	}
	return b.Put(inboxKey(callbackID, it.Seq), raw)
}

func delItemTx(tx *store.Tx, callbackID string, seq int64) error {
	b := tx.Bucket([]byte(store.BCallbackInbox))
	if b == nil {
		return nil
	}
	return b.Delete(inboxKey(callbackID, seq))
}

func listItemsTx(tx *store.Tx, callbackID string) ([]*persistedItem, error) {
	b := tx.Bucket([]byte(store.BCallbackInbox))
	out := []*persistedItem{}
	if b == nil {
		return out, nil
	}
	prefix := inboxPrefix(callbackID)
	c := b.Cursor()
	for k, v := c.Seek(prefix); k != nil; k, v = c.Next() {
		if !bytes.HasPrefix(k, prefix) {
			break
		}
		var it persistedItem
		if err := json.Unmarshal(v, &it); err != nil {
			return nil, err
		}
		out = append(out, &it)
	}
	return out, nil
}

func getChallengeTx(tx *store.Tx, id string) (*persistedChallenge, bool, error) {
	b := tx.Bucket([]byte(store.BCallbackChalls))
	if b == nil {
		return nil, false, fmt.Errorf("callback_challenges bucket missing")
	}
	raw := b.Get([]byte(id))
	if raw == nil {
		return nil, false, nil
	}
	var ch persistedChallenge
	if err := json.Unmarshal(raw, &ch); err != nil {
		return nil, false, err
	}
	return &ch, true, nil
}

func putChallengeTx(tx *store.Tx, ch *persistedChallenge) error {
	b := tx.Bucket([]byte(store.BCallbackChalls))
	if b == nil {
		return fmt.Errorf("callback_challenges bucket missing")
	}
	raw, err := json.Marshal(ch)
	if err != nil {
		return err
	}
	return b.Put([]byte(ch.ChallengeID), raw)
}

func listChallengesTx(tx *store.Tx) ([]*persistedChallenge, error) {
	b := tx.Bucket([]byte(store.BCallbackChalls))
	out := []*persistedChallenge{}
	if b == nil {
		return out, nil
	}
	err := b.ForEach(func(k, v []byte) error {
		var ch persistedChallenge
		if err := json.Unmarshal(v, &ch); err != nil {
			return err
		}
		out = append(out, &ch)
		return nil
	})
	return out, err
}

func nonTerminalItem(it *persistedItem) bool {
	return it.State == itemStateQueued || it.State == itemStateInFlight || it.State == itemStateRetryWait
}

func queueDepthItems(items []*persistedItem, nowMs int64) int {
	depth := 0
	for _, it := range items {
		if nonTerminalItem(it) && (it.ExpiresAtMs == 0 || it.ExpiresAtMs > nowMs) {
			depth++
		}
	}
	return depth
}
