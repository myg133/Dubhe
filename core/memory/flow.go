package memory

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/store"
)

type FlowPackageRef struct {
	FlowID     string `json:"flow_id"`
	Version    string `json:"version"`
	Digest     string `json:"digest"`
	SourceURL  string `json:"source_url,omitempty"`
	Signature  string `json:"signature,omitempty"`
	Content    string `json:"content,omitempty"`
	Procedure  string `json:"procedure,omitempty"`
	SkillMD    string `json:"skill_md,omitempty"`
	LoadedBody bool   `json:"loaded_body,omitempty"`
}

func (r FlowPackageRef) Ref() string {
	return r.FlowID + "@" + r.Version + "#" + r.Digest
}

type FlowRegistry struct {
	mu    sync.RWMutex
	items map[string]FlowPackageRef
}

func NewFlowRegistry() *FlowRegistry {
	return &FlowRegistry{items: map[string]FlowPackageRef{}}
}

func (f *FlowRegistry) Register(ref FlowPackageRef) error {
	ref.FlowID = strings.TrimSpace(ref.FlowID)
	ref.Version = strings.TrimSpace(ref.Version)
	ref.Digest = strings.TrimSpace(ref.Digest)
	if ref.FlowID == "" || ref.Version == "" || ref.Digest == "" {
		return fmt.Errorf("%w: flow_id, version and digest are required", ErrInvalid)
	}
	if strings.TrimSpace(ref.Content) != "" || strings.TrimSpace(ref.Procedure) != "" || strings.TrimSpace(ref.SkillMD) != "" {
		return fmt.Errorf("%w: flow package body is independent of core and must not be persisted here", ErrOutOfScope)
	}
	ref.Content = ""
	ref.Procedure = ""
	ref.SkillMD = ""
	ref.LoadedBody = false
	f.mu.Lock()
	f.items[ref.Ref()] = ref
	f.mu.Unlock()
	return nil
}

func (f *FlowRegistry) Resolve(id, version string) (FlowPackageRef, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if version != "" {
		for _, ref := range f.items {
			if ref.FlowID == id && ref.Version == version {
				return ref, true
			}
		}
		return FlowPackageRef{}, false
	}
	var latest FlowPackageRef
	found := false
	for _, ref := range f.items {
		if ref.FlowID != id {
			continue
		}
		if !found || ref.Version > latest.Version {
			latest = ref
			found = true
		}
	}
	return latest, found
}

func (f *FlowRegistry) Len() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return len(f.items)
}

func (f *FlowRegistry) List() []FlowPackageRef {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]FlowPackageRef, 0, len(f.items))
	for _, ref := range f.items {
		out = append(out, ref)
	}
	return out
}

type CleanupStats struct {
	EpisodicDeleted  int `json:"episodic_deleted"`
	SemanticArchived int `json:"semantic_archived"`
}

func daysOrDefault(v, def int64) int64 {
	if v == 0 {
		return def
	}
	return v
}

func Cleanup(cfg *config.Config, st *store.Store, au *audit.Logger, nowMs int64) (CleanupStats, error) {
	return CleanupWithOptions(cfg, st, au, nowMs, false)
}

func CleanupWithOptions(cfg *config.Config, st *store.Store, au *audit.Logger, nowMs int64, dryRun bool) (CleanupStats, error) {
	var stats CleanupStats
	episodicDays := int64(180)
	semanticDays := int64(90)
	if cfg != nil {
		episodicDays = daysOrDefault(cfg.Retention.MemoryEpisodicDays, 180)
		semanticDays = daysOrDefault(cfg.Retention.MemorySemanticReviewDays, 90)
	}
	if episodicDays < 0 && semanticDays < 0 {
		return stats, nil
	}
	episodicCutoff := nowMs - episodicDays*dayMs
	err := st.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BMemories))
		arch := tx.Bucket([]byte(store.BArchive))
		type pending struct {
			key string
			raw []byte
		}
		var puts []pending
		var dels []string
		if err := b.ForEach(func(k, v []byte) error {
			var rec Record
			if err := json.Unmarshal(v, &rec); err != nil {
				return nil
			}
			archiveSummary := func(reason string) error {
				summary := map[string]any{
					"type": "memory", "memory_id": rec.MemoryID, "kind": rec.Kind, "scope": rec.Scope,
					"dept_id": rec.DeptID, "category": rec.Category, "summary": rec.Summary,
					"source_ref": rec.SourceRef, "source_task_id": rec.SourceTaskID,
					"supersedes_id": rec.SupersedesID, "sensitivity": rec.Sensitivity,
					"status": rec.Status, "archived_at_ms": nowMs, "reason": reason,
				}
				raw, err := json.Marshal(summary)
				if err != nil {
					return err
				}
				puts = append(puts, pending{key: "memory:" + rec.MemoryID, raw: raw})
				return nil
			}
			if rec.Kind == KindEpisodic && episodicDays >= 0 {
				ts := rec.CreatedAt
				if rec.UpdatedAt > ts {
					ts = rec.UpdatedAt
				}
				if ts > 0 && ts <= episodicCutoff {
					if err := archiveSummary("episodic_retention"); err != nil {
						return err
					}
					dels = append(dels, string(k))
					stats.EpisodicDeleted++
				}
				return nil
			}
			if rec.Kind == KindSemantic && semanticDays >= 0 {
				due := rec.ReviewDueAt
				if due == 0 {
					due = rec.ValidUntil
				}
				if due > 0 && due <= nowMs && (rec.Status == StatusActive || rec.Status == StatusCandidate) {
					rec.Status = StatusArchived
					rec.ArchivedAt = nowMs
					raw, err := json.Marshal(&rec)
					if err != nil {
						return err
					}
					if err := archiveSummary("semantic_review_due"); err != nil {
						return err
					}
					puts = append(puts, pending{key: string(k), raw: raw})
					stats.SemanticArchived++
				}
			}
			return nil
		}); err != nil {
			return err
		}
		if dryRun {
			return nil
		}
		for _, p := range puts {
			if strings.HasPrefix(p.key, "memory:") {
				if err := arch.Put([]byte(p.key), p.raw); err != nil {
					return err
				}
			} else if err := b.Put([]byte(p.key), p.raw); err != nil {
				return err
			}
		}
		for _, k := range dels {
			if err := b.Delete([]byte(k)); err != nil {
				return err
			}
		}
		if stats.EpisodicDeleted > 0 || stats.SemanticArchived > 0 {
			if err := bumpMemoryRevisionTx(tx); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return stats, err
	}
	if !dryRun && (stats.EpisodicDeleted > 0 || stats.SemanticArchived > 0) && au != nil {
		_, _ = au.Append(audit.Record{
			EventType: audit.TypeMemory, RequesterID: "system:retention",
			Principal: &audit.Principal{UserID: "system:retention", AgentID: "memory-retention"},
			Decision:  "retention_cleanup",
			Detail:    fmt.Sprintf("episodic_deleted=%d semantic_archived=%d", stats.EpisodicDeleted, stats.SemanticArchived),
		})
	}
	return stats, nil
}
