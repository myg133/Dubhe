package contextasm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"agentos/core/memory"
	"agentos/core/situation"
)

type Caller struct {
	Subject        string
	DeptID         string
	MaxSensitivity string
	Roles          []string
	Scope          []string
}

type Query struct {
	Text       string   `json:"text,omitempty"`
	Keyword    string   `json:"keyword,omitempty"`
	SystemID   string   `json:"system_id,omitempty"`
	EntityID   string   `json:"entity_id,omitempty"`
	EntityType string   `json:"entity_type,omitempty"`
	Category   string   `json:"category,omitempty"`
	Kinds      []string `json:"kinds,omitempty"`
	Limit      int      `json:"limit,omitempty"`
}

type MemoryRef struct {
	MemoryID     string  `json:"memory_id"`
	Kind         string  `json:"kind"`
	Scope        string  `json:"scope"`
	DeptID       string  `json:"dept_id,omitempty"`
	Category     string  `json:"category,omitempty"`
	Summary      string  `json:"summary"`
	ContentRef   string  `json:"content_ref,omitempty"`
	SourceRef    string  `json:"source_ref,omitempty"`
	SourceTaskID string  `json:"source_task_id,omitempty"`
	SupersedesID string  `json:"supersedes_id,omitempty"`
	Digest       string  `json:"digest"`
	Confidence   float64 `json:"confidence"`
	Sensitivity  string  `json:"sensitivity"`
	ValidUntil   int64   `json:"valid_until,omitempty"`
}

type MemoryUsage struct {
	MemoryID string `json:"memory_id"`
	Kind     string `json:"kind,omitempty"`
	TaskID   string `json:"task_id"`
	Query    string `json:"query,omitempty"`
	CacheKey string `json:"cache_key"`
	UsedAt   int64  `json:"used_at"`
}

type Evidence struct {
	Type        string `json:"type"`
	Ref         string `json:"ref"`
	Digest      string `json:"digest"`
	Sensitivity string `json:"sensitivity,omitempty"`
}

type PinnedToolVersion struct {
	Name         string `json:"name"`
	ToolVersion  string `json:"tool_version,omitempty"`
	SchemaDigest string `json:"schema_digest,omitempty"`
}

type PinnedVersions struct {
	SkillRef      string              `json:"skill_ref,omitempty"`
	SkillID       string              `json:"skill_id,omitempty"`
	SkillVersion  string              `json:"skill_version,omitempty"`
	SkillDigest   string              `json:"skill_digest,omitempty"`
	Tools         []PinnedToolVersion `json:"tools,omitempty"`
	ModelTier     string              `json:"model_tier,omitempty"`
	ModelProfile  string              `json:"model_profile,omitempty"`
	PolicyVersion string              `json:"policy_version,omitempty"`
}

type Bundle struct {
	CacheKey              string             `json:"cache_key"`
	GeneratedAt           int64              `json:"generated_at"`
	Query                 string             `json:"query,omitempty"`
	SituationRef          string             `json:"situation_ref"`
	Situation             situation.Snapshot `json:"situation_snapshot"`
	MemoryRefs            []MemoryRef        `json:"memory_refs"`
	MemoryUsage           []MemoryUsage      `json:"memory_usage"`
	Evidence              []Evidence         `json:"evidence"`
	CacheHit              bool               `json:"cache_hit,omitempty"`
	PinnedVersions        *PinnedVersions    `json:"pinned_versions,omitempty"`
	CandidateToolCount    int                `json:"candidate_tool_count,omitempty"`
	CandidateToolLimit    int                `json:"candidate_tool_limit,omitempty"`
	CandidateToolsTrimmed int                `json:"candidate_tools_trimmed,omitempty"`
}

func SelectCandidateTools(names []string, limit int) ([]string, int) {
	selected := normalizeList(names)
	if limit <= 0 || len(selected) <= limit {
		return selected, 0
	}
	return selected[:limit], len(selected) - limit
}

type CacheStats struct {
	Hits   int `json:"hits"`
	Misses int `json:"misses"`
	Size   int `json:"size"`
}

type cacheEntry struct {
	bundle    Bundle
	expiresAt int64
}

type Assembler struct {
	sit *situation.Service
	mem *memory.Service

	now        func() time.Time
	ttlMs      int64
	maxEntries int

	mu     sync.Mutex
	cache  map[string]cacheEntry
	hits   int
	misses int
}

func New(sit *situation.Service, mem *memory.Service) *Assembler {
	return &Assembler{
		sit: sit, mem: mem, now: time.Now, ttlMs: 30_000, maxEntries: 256,
		cache: map[string]cacheEntry{},
	}
}

func (a *Assembler) SetClock(fn func() time.Time) {
	if fn != nil {
		a.now = fn
	}
}

func (a *Assembler) nowMs() int64 {
	if a.now == nil {
		return time.Now().UnixMilli()
	}
	return a.now().UnixMilli()
}

func normalizeList(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, v := range in {
		s := strings.TrimSpace(v)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func CacheKey(dept, subject, maxSensitivity string, scope, roles []string, queryKey string) string {
	raw, _ := json.Marshal(map[string]any{
		"dept": strings.TrimSpace(dept), "subject": strings.TrimSpace(subject), "max_sensitivity": strings.ToUpper(strings.TrimSpace(maxSensitivity)),
		"scope": normalizeList(scope), "roles": normalizeList(roles), "query": queryKey,
	})
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func normalLower(v string) string { return strings.ToLower(strings.TrimSpace(v)) }

func (a *Assembler) KeyFor(caller Caller, q Query) string {
	sitRev, memRev := uint64(0), uint64(0)
	if a.sit != nil {
		sitRev = a.sit.Revision()
	}
	if a.mem != nil {
		memRev = a.mem.Revision()
	}
	qk, _ := json.Marshal(map[string]any{
		"text": normalLower(q.Text), "keyword": normalLower(q.Keyword),
		"system_id": strings.TrimSpace(q.SystemID), "entity_id": strings.TrimSpace(q.EntityID),
		"entity_type": strings.TrimSpace(q.EntityType), "category": strings.ToLower(strings.TrimSpace(q.Category)),
		"kinds": normalizeList(q.Kinds), "limit": q.Limit,
		"sit_rev": sitRev, "mem_rev": memRev,
	})
	return CacheKey(caller.DeptID, caller.Subject, caller.MaxSensitivity, caller.Scope, caller.Roles, string(qk))
}

func (a *Assembler) Stats() CacheStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return CacheStats{Hits: a.hits, Misses: a.misses, Size: len(a.cache)}
}

func (a *Assembler) invalidate(now int64) {
	for k, e := range a.cache {
		if e.expiresAt <= now {
			delete(a.cache, k)
		}
	}
}

func memoryDigest(rec memory.Record) string {
	if rec.Digest != "" {
		return rec.Digest
	}
	raw, _ := json.Marshal(rec)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func refFromRecord(rec memory.Record) MemoryRef {
	return MemoryRef{
		MemoryID: rec.MemoryID, Kind: rec.Kind, Scope: rec.Scope, DeptID: rec.DeptID,
		Category: rec.Category, Summary: rec.Summary, ContentRef: rec.ContentRef,
		SourceRef: rec.SourceRef, SourceTaskID: rec.SourceTaskID, SupersedesID: rec.SupersedesID,
		Digest: memoryDigest(rec), Confidence: rec.Confidence, Sensitivity: rec.Sensitivity,
		ValidUntil: rec.ValidUntil,
	}
}

func snapshotDigest(snap situation.Snapshot) string {
	raw, _ := json.Marshal(snap)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func snapshotMetaDeadline(m situation.Meta) int64 {
	if m.TTLAt > 0 {
		return m.TTLAt
	}
	if m.UpdatedAt > 0 && m.TTL > 0 {
		return m.UpdatedAt + m.TTL
	}
	return 0
}

func bundleDeadline(b Bundle) int64 {
	var earliest int64
	consider := func(v int64) {
		if v > 0 && (earliest == 0 || v < earliest) {
			earliest = v
		}
	}
	for _, rec := range b.Situation.Systems {
		consider(snapshotMetaDeadline(rec.Meta))
	}
	for _, rec := range b.Situation.Entities {
		consider(snapshotMetaDeadline(rec.Meta))
	}
	for _, rec := range b.Situation.Anomalies {
		consider(snapshotMetaDeadline(rec.Meta))
	}
	for _, rec := range b.Situation.Edges {
		consider(snapshotMetaDeadline(rec.Meta))
	}
	for _, rec := range b.Situation.Capabilities {
		consider(snapshotMetaDeadline(rec.Meta))
	}
	for _, ref := range b.MemoryRefs {
		consider(ref.ValidUntil)
	}
	return earliest
}

func (a *Assembler) Assemble(ctx context.Context, taskID string, caller Caller, q Query) (Bundle, error) {
	key := a.KeyFor(caller, q)
	now := a.nowMs()
	a.mu.Lock()
	a.invalidate(now)
	entry, ok := a.cache[key]
	a.mu.Unlock()
	var bundle Bundle
	hit := false
	if ok && entry.expiresAt > now {
		bundle = entry.bundle
		hit = true
		a.mu.Lock()
		a.hits++
		a.mu.Unlock()
	} else {
		built, err := a.build(ctx, key, caller, q, now)
		if err != nil {
			return Bundle{}, err
		}
		bundle = built
		a.mu.Lock()
		a.misses++
		if len(a.cache) >= a.maxEntries {
			oldestKey := ""
			var oldestExp int64
			for k, e := range a.cache {
				if oldestKey == "" || e.expiresAt < oldestExp {
					oldestKey = k
					oldestExp = e.expiresAt
				}
			}
			if oldestKey != "" {
				delete(a.cache, oldestKey)
			}
		}
		a.cache[key] = cacheEntry{bundle: bundle, expiresAt: now + a.ttlMs}
		if deadline := bundleDeadline(bundle); deadline > 0 && deadline < now+a.ttlMs {
			a.cache[key] = cacheEntry{bundle: bundle, expiresAt: deadline}
		}
		if a.cache[key].expiresAt <= now {
			delete(a.cache, key)
		}
		a.mu.Unlock()
	}
	bundle.CacheHit = hit
	bundle.MemoryUsage = nil
	if a.mem != nil {
		usages := make([]MemoryUsage, 0, len(bundle.MemoryRefs))
		for _, ref := range bundle.MemoryRefs {
			if taskID != "" {
				ur, err := a.mem.RecordUsage(memory.UsageInput{
					MemoryID: ref.MemoryID, TaskID: taskID,
				})
				if err == nil {
					usages = append(usages, MemoryUsage{
						MemoryID: ref.MemoryID, Kind: ref.Kind, TaskID: taskID,
						CacheKey: key, UsedAt: ur.UsedAt,
					})
					continue
				}
			}
			usages = append(usages, MemoryUsage{
				MemoryID: ref.MemoryID, Kind: ref.Kind, TaskID: taskID,
				CacheKey: key, UsedAt: now,
			})
		}
		bundle.MemoryUsage = usages
	}
	if bundle.MemoryRefs == nil {
		bundle.MemoryRefs = []MemoryRef{}
	}
	if bundle.MemoryUsage == nil {
		bundle.MemoryUsage = []MemoryUsage{}
	}
	if bundle.Evidence == nil {
		bundle.Evidence = []Evidence{}
	}
	return bundle, nil
}

func (a *Assembler) build(ctx context.Context, key string, caller Caller, q Query, now int64) (Bundle, error) {
	bundle := Bundle{
		CacheKey: key, GeneratedAt: now,
		Situation: situation.Snapshot{
			GeneratedAt: now, Systems: []situation.System{}, Entities: []situation.Entity{},
			Anomalies: []situation.Anomaly{}, Edges: []situation.Edge{}, Ownership: map[string]string{},
			EntityTypes: []string{}, Counts: map[string]int{}, AnomalyCounts: map[string]int{},
		},
		MemoryRefs: []MemoryRef{}, MemoryUsage: []MemoryUsage{}, Evidence: []Evidence{},
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_ = ctx
	if a.sit != nil {
		snap, err := a.sit.Query(situation.Caller{
			Subject: caller.Subject, DeptID: caller.DeptID, Roles: caller.Roles,
			Scope: caller.Scope, MaxSensitivity: caller.MaxSensitivity,
		}, situation.QueryFilter{
			SystemID: q.SystemID, EntityID: q.EntityID, EntityType: q.EntityType,
		})
		if err != nil {
			return Bundle{}, err
		}
		if snap.Systems == nil {
			snap.Systems = []situation.System{}
		}
		if snap.Entities == nil {
			snap.Entities = []situation.Entity{}
		}
		if snap.Anomalies == nil {
			snap.Anomalies = []situation.Anomaly{}
		}
		if snap.Edges == nil {
			snap.Edges = []situation.Edge{}
		}
		bundle.Situation = snap
		bundle.SituationRef = snapshotDigest(snap)
		bundle.Evidence = append(bundle.Evidence, Evidence{
			Type: "situation", Ref: "situation:" + bundle.SituationRef, Digest: bundle.SituationRef,
			Sensitivity: strings.ToUpper(strings.TrimSpace(caller.MaxSensitivity)),
		})
	}
	if a.mem != nil {
		limit := q.Limit
		if limit <= 0 {
			limit = 20
		}
		recs, err := a.mem.Retrieve(memory.Caller{
			Subject: caller.Subject, DeptID: caller.DeptID, Roles: caller.Roles,
			Scope: caller.Scope, MaxSensitivity: caller.MaxSensitivity,
		}, memory.Query{
			Kinds: q.Kinds, Category: q.Category, Keyword: q.Keyword,
			SystemID: q.SystemID, EntityID: q.EntityID, Limit: limit,
		})
		if err != nil {
			return Bundle{}, err
		}
		for _, rec := range recs {
			ref := refFromRecord(rec)
			bundle.MemoryRefs = append(bundle.MemoryRefs, ref)
			bundle.Evidence = append(bundle.Evidence, Evidence{
				Type: "memory", Ref: "memory:" + rec.MemoryID, Digest: ref.Digest, Sensitivity: ref.Sensitivity,
			})
		}
	}
	return bundle, nil
}
