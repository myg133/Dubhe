package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/store"
)

const (
	KindEpisodic   = "episodic"
	KindSemantic   = "semantic"
	KindProcedural = "procedural"
)

const (
	ScopePersonal = "personal"
	ScopeDept     = "dept"
	ScopeGlobal   = "global"
)

const (
	StatusCandidate = "candidate"
	StatusActive    = "active"
	StatusRejected  = "rejected"
	StatusArchived  = "archived"
)

const RedactedContentPlaceholder = "[redacted: content policy]"

const (
	CategorySystemCatalog      = "system_catalog"
	CategoryOwnership          = "ownership"
	CategoryRelationship       = "relationship"
	CategoryTerminology        = "terminology"
	CategoryReviewedPreference = "reviewed_preference"
	CategoryReviewedRule       = "reviewed_rule"
	CategoryConclusionSummary  = "conclusion_summary"
)

var (
	ErrOutOfScope = errors.New("memory_out_of_scope")
	ErrForbidden  = errors.New("memory_forbidden")
	ErrNotFound   = errors.New("memory_not_found")
	ErrInvalid    = errors.New("memory_invalid")
	ErrConflict   = errors.New("memory_conflict")
)

var dayMs int64 = 86_400_000

type Record struct {
	MemoryID       string   `json:"memory_id"`
	Kind           string   `json:"kind"`
	Scope          string   `json:"scope"`
	DeptID         string   `json:"dept_id,omitempty"`
	OwnerSubject   string   `json:"owner_subject,omitempty"`
	Category       string   `json:"category,omitempty"`
	ContentRef     string   `json:"content_ref"`
	Summary        string   `json:"summary"`
	SourceRef      string   `json:"source_ref,omitempty"`
	SourceTaskID   string   `json:"source_task_id,omitempty"`
	Refs           []string `json:"refs,omitempty"`
	SystemID       string   `json:"system_id,omitempty"`
	EntityID       string   `json:"entity_id,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	Confidence     float64  `json:"confidence"`
	Sensitivity    string   `json:"sensitivity"`
	SupersedesID   string   `json:"supersedes_id,omitempty"`
	ValidUntil     int64    `json:"valid_until,omitempty"`
	ReviewDueAt    int64    `json:"review_due_at,omitempty"`
	LastReviewedAt int64    `json:"last_reviewed_at,omitempty"`
	ReviewedBy     string   `json:"reviewed_by,omitempty"`
	Status         string   `json:"status"`
	CreatedBy      string   `json:"created_by"`
	CreatedAt      int64    `json:"created_at"`
	UpdatedAt      int64    `json:"updated_at"`
	ArchivedAt     int64    `json:"archived_at,omitempty"`
	RejectedReason string   `json:"rejection_reason,omitempty"`
	Digest         string   `json:"digest,omitempty"`
}

type Caller struct {
	Subject        string
	DeptID         string
	Roles          []string
	Scope          []string
	MaxSensitivity string
}

type Service struct {
	cfg   *config.Config
	st    *store.Store
	au    *audit.Logger
	now   func() time.Time
	flows *FlowRegistry
	mu    sync.Mutex
}

func New(cfg *config.Config, st *store.Store, au *audit.Logger) *Service {
	return &Service{cfg: cfg, st: st, au: au, now: time.Now, flows: NewFlowRegistry()}
}

func (s *Service) SetClock(fn func() time.Time) {
	if fn != nil {
		s.now = fn
	}
}

func (s *Service) nowMs() int64 { return s.now().UnixMilli() }

func (s *Service) Flows() *FlowRegistry { return s.flows }

func (s *Service) episodicDays() int64 {
	if s.cfg != nil && s.cfg.Retention.MemoryEpisodicDays != 0 {
		return s.cfg.Retention.MemoryEpisodicDays
	}
	return 180
}

func (s *Service) semanticDays() int64 {
	if s.cfg != nil && s.cfg.Retention.MemorySemanticReviewDays != 0 {
		return s.cfg.Retention.MemorySemanticReviewDays
	}
	return 90
}

func getMemoryRevisionTx(tx *store.Tx) uint64 {
	b := tx.Bucket([]byte(store.BMemoryMeta))
	if b == nil {
		return 0
	}
	return store.DecodeBE64(b.Get([]byte("revision")))
}

func bumpMemoryRevisionTx(tx *store.Tx) error {
	b := tx.Bucket([]byte(store.BMemoryMeta))
	if b == nil {
		return nil
	}
	rev := store.DecodeBE64(b.Get([]byte("revision"))) + 1
	return b.Put([]byte("revision"), be64(rev))
}

func (s *Service) Revision() uint64 {
	var rev uint64
	_ = s.st.View(func(tx *store.Tx) error {
		rev = getMemoryRevisionTx(tx)
		return nil
	})
	return rev
}

func computeDigest(r *Record) string {
	c := *r
	c.Digest = ""
	raw, _ := json.Marshal(c)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (s *Service) approveAudit(caller Caller, decision, detail string, rec *Record) {
	if s.au == nil {
		return
	}
	_, _ = s.au.Append(audit.Record{
		EventType: audit.TypeMemory, DeptID: rec.DeptID, RequesterID: caller.Subject,
		Principal: &audit.Principal{UserID: caller.Subject, AgentID: "memory-service"},
		Decision:  decision, Detail: detail,
	})
}

func (s *Service) addRecord(rec *Record) error {
	rec.Digest = computeDigest(rec)
	return s.st.Update(func(tx *store.Tx) error {
		b := tx.Bucket([]byte(store.BMemories))
		if b.Get([]byte(rec.MemoryID)) != nil {
			return fmt.Errorf("%w: memory %s already exists", ErrConflict, rec.MemoryID)
		}
		if err := store.PutJSON(b, rec.MemoryID, rec); err != nil {
			return err
		}
		return bumpMemoryRevisionTx(tx)
	})
}

func be64(v uint64) []byte {
	b := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		b[i] = byte(v)
		v >>= 8
	}
	return b
}
