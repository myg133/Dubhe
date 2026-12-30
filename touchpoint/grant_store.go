package touchpoint

import (
	"encoding/json"
	"time"

	"go.etcd.io/bbolt"
)

type GrantState struct {
	GrantID     string `json:"grant_id"`
	TaskID      string `json:"task_id"`
	StepID      string `json:"step_id"`
	StepsUsed   int    `json:"steps_used"`
	ActionsUsed int    `json:"actions_used"`
	CharsUsed   int    `json:"chars_used"`
	RetriesUsed int    `json:"retries_used"`
	ElapsedMs   int64  `json:"elapsed_ms"`
	Consumed    bool   `json:"consumed"`
	Running     bool   `json:"running"`
	StartedAtMs int64  `json:"started_at_ms"`
	StopReason  string `json:"stop_reason,omitempty"`
	UpdatedAtMs int64  `json:"updated_at_ms"`
}

func (s *Store) GetGrantState(id string) (GrantState, bool, error) {
	var st GrantState
	var found bool
	err := s.db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(tbGrants))
		if b == nil {
			return nil
		}
		raw := b.Get([]byte(id))
		if raw == nil {
			return nil
		}
		if err := json.Unmarshal(raw, &st); err != nil {
			return err
		}
		found = true
		return nil
	})
	return st, found, err
}

func (s *Store) SaveGrantState(st GrantState) error {
	if st.UpdatedAtMs == 0 {
		st.UpdatedAtMs = time.Now().UnixMilli()
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(tbGrants))
		if b == nil {
			return nil
		}
		return b.Put([]byte(st.GrantID), raw)
	})
}
