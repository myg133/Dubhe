package situation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/store"
)

const (
	KindSystem     = "system"
	KindEntity     = "entity"
	KindAnomaly    = "anomaly"
	KindEdge       = "edge"
	KindCapability = "capability"
)

var (
	ErrUnknownTarget = errors.New("situation_target_not_found")
	ErrInvalid       = errors.New("situation_invalid_input")
	ErrForbidden     = errors.New("situation_forbidden")
)

type Meta struct {
	Source      string  `json:"source"`
	UpdatedAt   int64   `json:"updated_at"`
	Confidence  float64 `json:"confidence"`
	Sensitivity string  `json:"sensitivity"`
	TTL         int64   `json:"ttl"`
	TTLAt       int64   `json:"ttl_at,omitempty"`
	Stale       bool    `json:"stale"`
	Trimmed     bool    `json:"trimmed,omitempty"`
}

type System struct {
	SystemID          string   `json:"system_id"`
	Name              string   `json:"name"`
	DeptID            string   `json:"dept_id"`
	DeptHash          string   `json:"dept_hash,omitempty"`
	Owner             string   `json:"owner"`
	AccessLevels      []string `json:"access_levels"`
	TouchpointID      string   `json:"touchpoint_id"`
	CapabilitySummary string   `json:"capability_summary"`
	Health            string   `json:"health"`
	Exists            bool     `json:"exists"`
	AnomalyCount      int      `json:"anomaly_count"`
	Meta
}

type Entity struct {
	EntityType   string         `json:"entity_type"`
	EntityID     string         `json:"entity_id"`
	SystemID     string         `json:"system_id"`
	Label        string         `json:"label"`
	State        map[string]any `json:"state"`
	Exists       bool           `json:"exists"`
	Health       string         `json:"health"`
	AnomalyCount int            `json:"anomaly_count"`
	Meta
}

type Anomaly struct {
	AnomalyID string `json:"anomaly_id"`
	EntityRef string `json:"entity_ref"`
	RefHash   string `json:"ref_hash,omitempty"`
	Severity  string `json:"severity"`
	StartedAt int64  `json:"started_at"`
	Status    string `json:"status"`
	Active    bool   `json:"active,omitempty"`
	DeptID    string `json:"dept_id,omitempty"`
	DeptHash  string `json:"dept_hash,omitempty"`
	Meta
}

type Edge struct {
	FromRef  string `json:"from_ref"`
	ToRef    string `json:"to_ref"`
	Type     string `json:"type"`
	DeptID   string `json:"dept_id,omitempty"`
	DeptHash string `json:"dept_hash,omitempty"`
	Meta
}

type CapabilityWrite struct {
	Tool       string `json:"tool"`
	SideEffect string `json:"side_effect"`
	Approval   string `json:"approval"`
}

type CapabilityMatrix struct {
	SystemID     string            `json:"system_id"`
	DeptID       string            `json:"dept_id"`
	DeptHash     string            `json:"dept_hash,omitempty"`
	Owner        string            `json:"owner"`
	AccessLevels []string          `json:"access_levels"`
	Read         []string          `json:"read"`
	Write        []CapabilityWrite `json:"write"`
	EventSources []string          `json:"event_sources"`
	SLA          string            `json:"sla"`
	Limits       map[string]any    `json:"limits"`
	SurveyedAt   int64             `json:"surveyed_at"`
	ReviewAt     int64             `json:"review_at"`
	Meta
}

type CorrectionRecord struct {
	CorrectionID string         `json:"correction_id"`
	Kind         string         `json:"kind"`
	Key          string         `json:"key"`
	Changes      map[string]any `json:"changes"`
	Actor        string         `json:"actor"`
	DeptID       string         `json:"dept_id,omitempty"`
	Reason       string         `json:"reason"`
	CreatedAt    int64          `json:"created_at"`
	AuditID      string         `json:"audit_id,omitempty"`
	BaseHash     string         `json:"base_hash,omitempty"`
	MemoryRef    string         `json:"memory_ref,omitempty"`
}

type CorrectionInput struct {
	Kind       string
	Key        string
	SystemID   string
	EntityType string
	EntityID   string
	AnomalyID  string
	FromRef    string
	ToRef      string
	EdgeType   string
	Changes    map[string]any
	Reason     string
	Actor      string
	DeptID     string
}

type SourceSnapshot struct {
	Source                 string
	ObservedAt             int64
	Confidence             float64
	Systems                []System
	Entities               []Entity
	Anomalies              []Anomaly
	Edges                  []Edge
	Capabilities           []CapabilityMatrix
	AuthoritativeSystems   bool
	AuthoritativeEntities  bool
	AuthoritativeEdges     bool
	AuthoritativeAnomalies bool
}

type ReconcileResult struct {
	Source      string `json:"source"`
	Upserted    int    `json:"upserted"`
	DriftFixed  int    `json:"drift_fixed"`
	StaleMarked int    `json:"stale_marked"`
	ObservedAt  int64  `json:"observed_at"`
}

type Caller struct {
	Subject        string
	DeptID         string
	Roles          []string
	Scope          []string
	MaxSensitivity string
}

type QueryFilter struct {
	SystemID            string
	EntityID            string
	EntityType          string
	AnomalyID           string
	AnomalyStatus       string
	EdgeFrom            string
	EdgeTo              string
	EdgeType            string
	DependencyOnly      bool
	IncludeCapabilities bool
}

type Snapshot struct {
	GeneratedAt   int64              `json:"generated_at"`
	Systems       []System           `json:"systems"`
	Entities      []Entity           `json:"entities"`
	Anomalies     []Anomaly          `json:"anomalies"`
	Edges         []Edge             `json:"edges"`
	Capabilities  []CapabilityMatrix `json:"capabilities,omitempty"`
	Ownership     map[string]string  `json:"ownership"`
	EntityTypes   []string           `json:"entity_types"`
	Counts        map[string]int     `json:"counts"`
	AnomalyCounts map[string]int     `json:"anomaly_counts"`
	StaleCount    int                `json:"stale_count"`
	TrimmedCount  int                `json:"trimmed_count"`
	Revision      uint64             `json:"revision"`
}

type Service struct {
	cfg *config.Config
	st  *store.Store
	au  *audit.Logger
	now func() time.Time

	mu          sync.Mutex
	hook        func(CorrectionRecord)
	revision    uint64
	invalidKeys uint64
}

func New(cfg *config.Config, st *store.Store, au *audit.Logger) *Service {
	return &Service{cfg: cfg, st: st, au: au, now: time.Now}
}

func (s *Service) SetClock(fn func() time.Time) {
	if fn != nil {
		s.now = fn
	}
}

func (s *Service) nowMs() int64 { return s.now().UnixMilli() }

func (s *Service) SetCorrectionHook(fn func(CorrectionRecord)) {
	s.mu.Lock()
	s.hook = fn
	s.mu.Unlock()
}

func (s *Service) correctionHook() func(CorrectionRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hook
}

func (s *Service) InvalidKeyCount() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.invalidKeys
}

func (s *Service) bumpInvalidKey() {
	s.mu.Lock()
	s.invalidKeys++
	s.mu.Unlock()
}

func SensitivityRank(v string) int {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "S0":
		return 0
	case "S1":
		return 1
	case "S2":
		return 2
	case "S3":
		return 3
	default:
		return 3
	}
}

func NormalizeSensitivity(v string) string {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "S0":
		return "S0"
	case "S1":
		return "S1"
	case "S2":
		return "S2"
	case "S3":
		return "S3"
	default:
		return "S3"
	}
}

func (s *Service) sensitivityFor(source string) string {
	return "S1"
}

func (s *Service) sourceTTL(source string) int64 {
	if s.cfg != nil {
		for i := range s.cfg.Situation.Sources {
			src := &s.cfg.Situation.Sources[i]
			if src.Source == source && src.TTLMs > 0 {
				return src.TTLMs
			}
		}
		if s.cfg.Situation.DefaultTTLMs > 0 {
			return s.cfg.Situation.DefaultTTLMs
		}
	}
	return 900_000
}

func (s *Service) sourceInterval(source string) int64 {
	if s.cfg != nil {
		for i := range s.cfg.Situation.Sources {
			src := &s.cfg.Situation.Sources[i]
			if src.Source == source && src.ReconcileIntervalMs > 0 {
				return src.ReconcileIntervalMs
			}
		}
		if s.cfg.Situation.ReconcileIntervalMs > 0 {
			return s.cfg.Situation.ReconcileIntervalMs
		}
	}
	return 900_000
}

func (s *Service) sourceConfig(source string) *config.SituationSourceConfig {
	if s.cfg == nil {
		return nil
	}
	for i := range s.cfg.Situation.Sources {
		if s.cfg.Situation.Sources[i].Source == source {
			return &s.cfg.Situation.Sources[i]
		}
	}
	return nil
}

func reviseMeta(m *Meta, source string, updatedAt int64, sensitivity string, ttl int64, confidence float64) {
	m.Source = source
	m.UpdatedAt = updatedAt
	m.Sensitivity = NormalizeSensitivity(sensitivity)
	m.TTL = ttl
	m.TTLAt = updatedAt + ttl
	m.Confidence = confidence
	m.Stale = false
	m.Trimmed = false
}

func summarizeForStorage(meta *Meta, label string, state map[string]any, health string) (string, map[string]any, string) {
	rank := SensitivityRank(meta.Sensitivity)
	h := strings.TrimSpace(health)
	if rank >= 2 {
		st := map[string]any{"exists": true, "health": defaultHealth(h), "anomaly_count": 0}
		return "", st, defaultHealth(h)
	}
	out := map[string]any{}
	if state != nil {
		for k, v := range state {
			if !allowedStateKeys[k] {
				continue
			}
			switch v.(type) {
			case string, float64, bool, int, int64, json.Number:
				out[k] = v
			}
		}
	}
	out["exists"] = true
	out["health"] = defaultHealth(h)
	if _, ok := out["status"]; !ok && h != "" {
		out["status"] = h
	}
	return label, out, defaultHealth(h)
}

func defaultHealth(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "unknown"
	}
	return v
}

func SystemKey(id string) string { return id }

func EntityKey(systemID, entityType, entityID string) string {
	return systemID + "|" + entityType + "|" + entityID
}

func EntityIndexKey(entityID, systemID, entityType string) string {
	return entityID + "\x00" + systemID + "|" + entityType
}

func EdgeKey(from, to, typ string) string {
	return from + "|" + to + "|" + typ
}

func EdgeRevKey(to, from, typ string) string {
	return to + "\x00" + from + "|" + typ
}

func hashAnyValue(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

var allowedStateKeys = map[string]bool{
	"status": true, "state": true, "health": true, "severity": true,
	"level": true, "service": true, "title": true, "ticket_id": true,
	"alert_id": true, "count": true, "anomaly_count": true,
}

func combineDeptMarker(dept, hash string) string {
	dept = strings.TrimSpace(dept)
	if dept != "" {
		return dept
	}
	hash = strings.TrimSpace(hash)
	if hash == "" {
		return ""
	}
	if strings.HasPrefix(hash, "h:") {
		return hash
	}
	return "h:" + hash
}

func deptMarkerAllowed(callerDept, marker string) bool {
	marker = strings.TrimSpace(marker)
	if marker == "" {
		return true
	}
	callerDept = strings.TrimSpace(callerDept)
	if strings.HasPrefix(marker, "h:") {
		if callerDept == "" {
			return false
		}
		return marker == "h:"+hashAnyValue(callerDept)
	}
	if callerDept == "" {
		return false
	}
	return marker == callerDept
}

func edgeStorageKey(from, to, typ, sens string) string {
	key := EdgeKey(from, to, typ)
	if SensitivityRank(sens) >= 2 {
		return "h:" + hashAnyValue(key)
	}
	return key
}

func edgeRevStorageKey(to, from, typ, sens string) string {
	key := EdgeRevKey(to, from, typ)
	if SensitivityRank(sens) >= 2 {
		return "h:" + hashAnyValue(key)
	}
	return key
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
