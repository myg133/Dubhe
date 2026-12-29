package memory

import (
	"encoding/json"
	"fmt"
	"strings"

	"agentos/core/config"
	"agentos/core/store"
)

type UsageInput struct {
	MemoryID string
	TaskID   string
	Query    string
	CacheKey string
}

type UsageRecord struct {
	UsageID  string `json:"usage_id"`
	MemoryID string `json:"memory_id"`
	Kind     string `json:"kind,omitempty"`
	TaskID   string `json:"task_id"`
	Query    string `json:"query,omitempty"`
	CacheKey string `json:"cache_key,omitempty"`
	UsedAt   int64  `json:"used_at"`
}

func (s *Service) RecordUsage(in UsageInput) (UsageRecord, error) {
	memoryID := strings.TrimSpace(in.MemoryID)
	taskID := strings.TrimSpace(in.TaskID)
	if memoryID == "" || taskID == "" {
		return UsageRecord{}, fmt.Errorf("%w: memory_id and task_id required", ErrInvalid)
	}
	if !config.IsRefToken(memoryID) || !config.IsRefToken(taskID) {
		return UsageRecord{}, fmt.Errorf("%w: memory_id and task_id must be identifiers", ErrInvalid)
	}
	now := s.nowMs()
	var usage UsageRecord
	err := s.st.Update(func(tx *store.Tx) error {
		meta := tx.Bucket([]byte(store.BMemoryMeta))
		seq := store.DecodeBE64(meta.Get([]byte("usage_seq"))) + 1
		usage = UsageRecord{
			UsageID: fmt.Sprintf("use-%06d", seq), MemoryID: memoryID, TaskID: taskID,
			UsedAt: now,
		}
		var mem Record
		if found, err := store.GetJSON(tx.Bucket([]byte(store.BMemories)), memoryID, &mem); err == nil && found {
			usage.Kind = mem.Kind
		}
		key := fmt.Sprintf("%010d|%s|%s", seq, taskID, memoryID)
		if err := store.PutJSON(tx.Bucket([]byte(store.BMemoryUsage)), key, &usage); err != nil {
			return err
		}
		return meta.Put([]byte("usage_seq"), be64(seq))
	})
	if err != nil {
		return UsageRecord{}, err
	}
	return usage, nil
}

func (s *Service) ListUsage(taskID string) ([]UsageRecord, error) {
	var out []UsageRecord
	err := s.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BMemoryUsage)).ForEach(func(k, v []byte) error {
			var rec UsageRecord
			if err := json.Unmarshal(v, &rec); err != nil {
				return nil
			}
			if taskID == "" || rec.TaskID == taskID {
				out = append(out, rec)
			}
			return nil
		})
	})
	return out, err
}
