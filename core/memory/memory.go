package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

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

type SemanticInput struct {
	Category     string
	Summary      string
	ContentRef   string
	Scope        string
	DeptID       string
	OwnerSubject string
	Sensitivity  string
	Confidence   float64
	ValidUntil   int64
	SourceRef    string
	SourceTaskID string
	SystemID     string
	EntityID     string
	Tags         []string
	RuleID       string
	Admission    string
}

type ProceduralInput struct {
	Ref          string
	Summary      string
	Scope        string
	DeptID       string
	OwnerSubject string
	Sensitivity  string
	Confidence   float64
	ValidUntil   int64
	SourceRef    string
	SourceTaskID string
	Tags         []string
	Body         string
}

type EpisodicInput struct {
	TaskID        string
	RunID         string
	DeptID        string
	Requester     string
	Status        string
	Reason        string
	IntentSummary string
	SkillRef      string
	ModelSummary  string
	TriggerID     string
	PolicyVersion string
	TraceID       string
	ManifestID    string
	ManifestHash  string
	ApprovalIDs   []string
	ReceiptIDs    []string
	Steps         []EpisodicStep
	Sensitivity   string
	CreatedAtMs   int64
	FinishedAtMs  int64
	ValidUntil    int64
}

type EpisodicStep struct {
	StepID     string
	ToolName   string
	Status     string
	Outcome    string
	ApprovalID string
	ReceiptID  string
}

type CorrectionMemoryInput struct {
	CorrectionID string
	Kind         string
	Key          string
	Actor        string
	DeptID       string
	Reason       string
	Sensitivity  string
}

type ReviewInput struct {
	MemoryID string
	Decision string
	Comment  string
	ExtendMs int64
}

type CorrectInput struct {
	MemoryID     string
	Summary      string
	ContentRef   string
	Category     string
	SourceTaskID string
	SourceRef    string
	Reason       string
	Sensitivity  string
	Tags         []string
}

type Query struct {
	Kinds             []string
	Category          string
	Scope             string
	Keyword           string
	SystemID          string
	EntityID          string
	IncludeSuperseded bool
	IncludeExpired    bool
	Limit             int
}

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

func callerCeilingRank(v string) int {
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
		return 0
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

func hasRole(caller Caller, allowed ...string) bool {
	for _, r := range caller.Roles {
		if r == "*" {
			return true
		}
		for _, a := range allowed {
			if r == a {
				return true
			}
		}
	}
	return false
}

func privileged(caller Caller) bool {
	return hasRole(caller, "platform_ops", "domain_owner", "security_oncall", "oncall")
}

func identityToken(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if config.IsRefToken(v) {
		return v
	}
	sum := sha256.Sum256([]byte(v))
	return "id-" + hex.EncodeToString(sum[:8])
}

func requireDeptToken(dept string) error {
	if dept != "" && !config.IsRefToken(dept) {
		return fmt.Errorf("%w: dept_id must be an identifier", ErrInvalid)
	}
	return nil
}

func normalizeScope(caller Caller, scope, inDept, owner string) (string, string, string, error) {
	callerDept := caller.DeptID
	callerSubject := caller.Subject
	sc := strings.ToLower(strings.TrimSpace(scope))
	if sc == "" {
		if strings.TrimSpace(callerDept) != "" || strings.TrimSpace(inDept) != "" {
			sc = ScopeDept
		} else {
			sc = ScopeGlobal
		}
	}
	switch sc {
	case ScopePersonal:
		sub := strings.TrimSpace(owner)
		if sub == "" {
			sub = callerSubject
		}
		if sub == "" {
			return "", "", "", fmt.Errorf("%w: personal scope requires subject", ErrInvalid)
		}
		dept := strings.TrimSpace(inDept)
		if dept == "" {
			dept = callerDept
		}
		if err := requireDeptToken(dept); err != nil {
			return "", "", "", err
		}
		return sc, dept, identityToken(sub), nil
	case ScopeDept:
		dept := strings.TrimSpace(inDept)
		if dept == "" {
			dept = callerDept
		}
		if dept == "" {
			return "", "", "", fmt.Errorf("%w: dept scope requires dept_id", ErrInvalid)
		}
		if err := requireDeptToken(dept); err != nil {
			return "", "", "", err
		}
		if callerDept != "" && dept != callerDept && !privileged(caller) {
			return "", "", "", fmt.Errorf("%w: cannot write another department scope", ErrForbidden)
		}
		return sc, dept, "", nil
	case ScopeGlobal:
		if !privileged(caller) {
			return "", "", "", fmt.Errorf("%w: global scope write requires privileged role", ErrForbidden)
		}
		dept := strings.TrimSpace(inDept)
		if err := requireDeptToken(dept); err != nil {
			return "", "", "", err
		}
		return sc, dept, "", nil
	default:
		return "", "", "", fmt.Errorf("%w: unknown scope %q", ErrInvalid, scope)
	}
}

var allowedSemanticCategories = map[string]bool{
	CategorySystemCatalog:      true,
	CategoryOwnership:          true,
	CategoryRelationship:       true,
	CategoryTerminology:        true,
	CategoryReviewedPreference: true,
	CategoryReviewedRule:       true,
	CategoryConclusionSummary:  true,
}

var ruleAdmits = map[string]bool{
	CategorySystemCatalog:     true,
	CategoryOwnership:         true,
	CategoryRelationship:      true,
	CategoryTerminology:       true,
	CategoryConclusionSummary: true,
}

func validateContentField(field string) error {
	if err := config.ValidateMemoryScope(field); err != nil {
		return fmt.Errorf("%w: %s", ErrOutOfScope, err.Error())
	}
	return nil
}

func validateTagTokens(tags []string) error {
	for _, tag := range tags {
		if !config.IsRefToken(strings.TrimSpace(tag)) {
			return fmt.Errorf("%w: memory tag must be an identifier", ErrOutOfScope)
		}
	}
	return nil
}

func validateRefIDFields(values ...string) error {
	for _, value := range values {
		v := strings.TrimSpace(value)
		if v != "" && !config.IsRefToken(v) {
			return fmt.Errorf("%w: identifier field must be an identifier", ErrOutOfScope)
		}
	}
	return nil
}

func validateRefValues(refs []string) error {
	for _, ref := range refs {
		if !config.IsMemoryRef(strings.TrimSpace(ref)) {
			return fmt.Errorf("%w: memory ref must be an identifier", ErrOutOfScope)
		}
	}
	return nil
}

func ValidateContentField(field string) error {
	return validateContentField(field)
}

func ValidateContentFields(fields ...string) error {
	return validateContentFields(fields...)
}

func validateContentFields(fields ...string) error {
	for _, field := range fields {
		if err := validateContentField(field); err != nil {
			return err
		}
	}
	return nil
}

func validateSemanticContent(category, summary, contentRef, sourceRef string, tags []string, extra ...string) error {
	cat := strings.ToLower(strings.TrimSpace(category))
	if cat == "" || !allowedSemanticCategories[cat] {
		return fmt.Errorf("%w: category %q is outside narrowed semantic memory", ErrOutOfScope, category)
	}
	fields := []string{cat, summary, contentRef, sourceRef}
	fields = append(fields, tags...)
	fields = append(fields, extra...)
	if err := validateContentFields(fields...); err != nil {
		return err
	}
	if err := validateTagTokens(tags); err != nil {
		return err
	}
	if strings.TrimSpace(summary) == "" {
		return fmt.Errorf("%w: summary is required", ErrInvalid)
	}
	if strings.TrimSpace(contentRef) == "" {
		return fmt.Errorf("%w: content_ref is required", ErrInvalid)
	}
	return nil
}

func validateSemantic(category, summary, contentRef string) error {
	return validateSemanticContent(category, summary, contentRef, "", nil)
}

func validateProceduralRef(ref string) error {
	ref = strings.TrimSpace(ref)
	if !config.IsProgramRef(ref) {
		return fmt.Errorf("%w: procedural memory reference must match [touchpoint/]id@version#sha256:<64hex>", ErrOutOfScope)
	}
	return nil
}

func validateProceduralContent(ref, summary, sourceRef string, tags []string, extra ...string) error {
	if err := validateProceduralRef(ref); err != nil {
		return err
	}
	fields := []string{ref, summary, sourceRef}
	fields = append(fields, tags...)
	fields = append(fields, extra...)
	if err := validateContentFields(fields...); err != nil {
		return err
	}
	return validateTagTokens(tags)
}

func validateEpisodicContent(summary, contentRef, sourceRef string, tags []string, extra ...string) error {
	fields := []string{summary, contentRef, sourceRef}
	fields = append(fields, tags...)
	fields = append(fields, extra...)
	return validateContentFields(fields...)
}

func validateRecordContent(rec *Record) error {
	if rec == nil {
		return nil
	}
	if err := validateTagTokens(rec.Tags); err != nil {
		return err
	}
	if err := validateRefValues(rec.Refs); err != nil {
		return err
	}
	extra := []string{rec.SourceTaskID, rec.SystemID, rec.EntityID}
	extra = append(extra, rec.Refs...)
	switch rec.Kind {
	case KindSemantic:
		return validateSemanticContent(rec.Category, rec.Summary, rec.ContentRef, rec.SourceRef, rec.Tags, extra...)
	case KindProcedural:
		return validateProceduralContent(rec.ContentRef, rec.Summary, rec.SourceRef, rec.Tags, extra...)
	case KindEpisodic:
		return validateEpisodicContent(rec.Summary, rec.ContentRef, rec.SourceRef, rec.Tags, extra...)
	}
	return nil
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

func (s *Service) AddSemantic(caller Caller, in SemanticInput) (*Record, error) {
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject required", ErrForbidden)
	}
	if err := validateSemanticContent(in.Category, in.Summary, in.ContentRef, in.SourceRef, in.Tags, in.RuleID, in.SourceTaskID, in.SystemID, in.EntityID); err != nil {
		if s.au != nil {
			_, _ = s.au.Append(audit.Record{
				EventType: audit.TypeMemory, DeptID: caller.DeptID, RequesterID: caller.Subject,
				Principal: &audit.Principal{UserID: caller.Subject, AgentID: "memory-service"},
				Decision:  "rejected_out_of_scope", Detail: err.Error(),
			})
		}
		return nil, err
	}
	if err := validateRefIDFields(in.RuleID, in.SourceTaskID, in.SystemID, in.EntityID); err != nil {
		return nil, err
	}
	scope, dept, owner, err := normalizeScope(caller, in.Scope, in.DeptID, in.OwnerSubject)
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	sens := in.Sensitivity
	if strings.TrimSpace(sens) == "" {
		sens = caller.MaxSensitivity
	}
	sens = NormalizeSensitivity(sens)
	if SensitivityRank(sens) > callerCeilingRank(caller.MaxSensitivity) {
		return nil, fmt.Errorf("%w: sensitivity exceeds caller ceiling", ErrForbidden)
	}
	validUntil := in.ValidUntil
	if validUntil <= 0 {
		validUntil = now + s.semanticDays()*dayMs
	}
	conf := in.Confidence
	if conf <= 0 {
		conf = 0.8
	}
	cat := strings.ToLower(strings.TrimSpace(in.Category))
	status := StatusCandidate
	decision := "semantic_candidate"
	if strings.EqualFold(strings.TrimSpace(in.Admission), "rule") && strings.TrimSpace(in.RuleID) != "" && ruleAdmits[cat] {
		status = StatusActive
		decision = "semantic_rule_admitted"
	}
	sourceRef := strings.TrimSpace(in.SourceRef)
	if sourceRef == "" {
		sourceRef = "semantic:" + cat + ":" + strings.TrimSpace(in.ContentRef)
	}
	rec := &Record{
		MemoryID: "mem-" + uuid.NewString()[:12], Kind: KindSemantic, Scope: scope,
		DeptID: dept, OwnerSubject: owner, Category: cat,
		ContentRef: strings.TrimSpace(in.ContentRef), Summary: strings.TrimSpace(in.Summary),
		SourceRef: sourceRef, SourceTaskID: strings.TrimSpace(in.SourceTaskID),
		SystemID: strings.TrimSpace(in.SystemID), EntityID: strings.TrimSpace(in.EntityID),
		Tags: append([]string(nil), in.Tags...), Confidence: conf, Sensitivity: sens,
		ValidUntil: validUntil, ReviewDueAt: validUntil, Status: status,
		CreatedBy: identityToken(caller.Subject), CreatedAt: now, UpdatedAt: now,
	}
	if strings.TrimSpace(in.RuleID) != "" {
		rec.Refs = append(rec.Refs, "rule:"+in.RuleID)
	}
	if err := s.addRecord(rec); err != nil {
		return nil, err
	}
	s.approveAudit(caller, decision, fmt.Sprintf("memory=%s category=%s scope=%s status=%s", rec.MemoryID, rec.Category, rec.Scope, rec.Status), rec)
	return rec, nil
}

func (s *Service) AddProcedural(caller Caller, in ProceduralInput) (*Record, error) {
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject required", ErrForbidden)
	}
	if strings.TrimSpace(in.Body) != "" {
		return nil, fmt.Errorf("%w: procedural memory stores references only; body is forbidden", ErrOutOfScope)
	}
	if err := validateProceduralContent(in.Ref, in.Summary, in.SourceRef, in.Tags, in.SourceTaskID); err != nil {
		if s.au != nil {
			_, _ = s.au.Append(audit.Record{
				EventType: audit.TypeMemory, DeptID: caller.DeptID, RequesterID: caller.Subject,
				Principal: &audit.Principal{UserID: caller.Subject, AgentID: "memory-service"},
				Decision:  "rejected_out_of_scope", Detail: err.Error(),
			})
		}
		return nil, err
	}
	if err := validateRefIDFields(in.SourceTaskID); err != nil {
		return nil, err
	}
	scope, dept, owner, err := normalizeScope(caller, in.Scope, in.DeptID, in.OwnerSubject)
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	sens := in.Sensitivity
	if strings.TrimSpace(sens) == "" {
		sens = caller.MaxSensitivity
	}
	sens = NormalizeSensitivity(sens)
	if SensitivityRank(sens) > callerCeilingRank(caller.MaxSensitivity) {
		return nil, fmt.Errorf("%w: sensitivity exceeds caller ceiling", ErrForbidden)
	}
	conf := in.Confidence
	if conf <= 0 {
		conf = 0.9
	}
	validUntil := in.ValidUntil
	if validUntil <= 0 {
		validUntil = now + s.episodicDays()*dayMs
	}
	rec := &Record{
		MemoryID: "mem-" + uuid.NewString()[:12], Kind: KindProcedural, Scope: scope,
		DeptID: dept, OwnerSubject: owner, ContentRef: strings.TrimSpace(in.Ref),
		Summary: strings.TrimSpace(in.Summary), SourceRef: strings.TrimSpace(in.SourceRef),
		SourceTaskID: strings.TrimSpace(in.SourceTaskID), Tags: append([]string(nil), in.Tags...),
		Confidence: conf, Sensitivity: sens, ValidUntil: validUntil, ReviewDueAt: validUntil,
		Status: StatusActive, CreatedBy: identityToken(caller.Subject), CreatedAt: now, UpdatedAt: now,
	}
	if rec.SourceRef == "" {
		rec.SourceRef = "procedural:" + rec.ContentRef
	}
	if err := s.addRecord(rec); err != nil {
		return nil, err
	}
	s.approveAudit(caller, "procedural_created", fmt.Sprintf("memory=%s ref=%s scope=%s", rec.MemoryID, rec.ContentRef, rec.Scope), rec)
	return rec, nil
}

func sanitizeID(v string) string {
	var b strings.Builder
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := b.String()
	if out == "" {
		return "task"
	}
	return out
}

func episodicToken(v string) string {
	v = strings.TrimSpace(v)
	if config.IsRefToken(v) {
		return v
	}
	return ""
}

func (s *Service) RecordTaskTerminal(in EpisodicInput) (*Record, error) {
	taskID := strings.TrimSpace(in.TaskID)
	if taskID == "" {
		return nil, fmt.Errorf("%w: task_id is required", ErrInvalid)
	}
	if !config.IsRefToken(taskID) {
		return nil, fmt.Errorf("%w: task_id must be an identifier", ErrInvalid)
	}
	dept := strings.TrimSpace(in.DeptID)
	if dept != "" && !config.IsRefToken(dept) {
		return nil, fmt.Errorf("%w: dept_id must be an identifier", ErrInvalid)
	}
	id := "epi-" + taskID
	var existing Record
	var found bool
	_ = s.st.View(func(tx *store.Tx) error {
		var err error
		found, err = store.GetJSON(tx.Bucket([]byte(store.BMemories)), id, &existing)
		return err
	})
	if found {
		return &existing, nil
	}
	now := s.nowMs()
	if in.FinishedAtMs > 0 {
		now = in.FinishedAtMs
	}
	sens := in.Sensitivity
	if strings.TrimSpace(sens) == "" {
		sens = "S3"
	}
	sens = NormalizeSensitivity(sens)
	scope := ScopeGlobal
	if dept != "" {
		scope = ScopeDept
	}
	status := episodicToken(in.Status)
	if status == "" {
		status = "unknown"
	}
	refs := []string{"task:" + taskID}
	if token := episodicToken(in.ManifestID); token != "" {
		refs = append(refs, "manifest:"+token)
	}
	for _, a := range in.ApprovalIDs {
		if token := episodicToken(a); token != "" {
			refs = append(refs, "approval:"+token)
		}
	}
	for _, r := range in.ReceiptIDs {
		if token := episodicToken(r); token != "" {
			refs = append(refs, "receipt:"+token)
		}
	}
	for _, st := range in.Steps {
		if token := episodicToken(st.StepID); token != "" {
			stepStatus := episodicToken(st.Status)
			if stepStatus == "" {
				stepStatus = "unknown"
			}
			refs = append(refs, fmt.Sprintf("step:%s:%s", token, stepStatus))
		}
	}
	summary := fmt.Sprintf("task %s status=%s steps=%d receipts=%d approvals=%d",
		taskID, status, len(in.Steps), len(in.ReceiptIDs), len(in.ApprovalIDs))
	if dept != "" {
		summary += " dept=" + dept
	}
	if skill := strings.TrimSpace(in.SkillRef); config.IsProgramRef(skill) {
		summary += " skill=" + skill
	}
	validUntil := in.ValidUntil
	if validUntil <= 0 {
		validUntil = now + s.episodicDays()*dayMs
	}
	rec := &Record{
		MemoryID: id, Kind: KindEpisodic, Scope: scope, DeptID: dept, ContentRef: "task:" + taskID,
		Summary: summary, SourceRef: "task:" + taskID, SourceTaskID: taskID, Refs: refs,
		Tags: []string{status}, Confidence: 0.9, Sensitivity: sens, ValidUntil: validUntil,
		ReviewDueAt: validUntil, Status: StatusActive, CreatedBy: "system:star-core",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := s.addRecord(rec); err != nil {
		if strings.Contains(err.Error(), "already exists") {
			return rec, nil
		}
		return nil, err
	}
	s.approveAudit(Caller{Subject: "system:star-core", DeptID: dept, Roles: []string{"system"}}, "episodic_created",
		fmt.Sprintf("memory=%s task=%s status=%s", rec.MemoryID, taskID, status), rec)
	return rec, nil
}

func (s *Service) RecordCorrectionEvent(in CorrectionMemoryInput) (*Record, error) {
	correctionID := strings.TrimSpace(in.CorrectionID)
	if correctionID == "" {
		return nil, fmt.Errorf("%w: correction_id is required", ErrInvalid)
	}
	if !config.IsRefToken(correctionID) {
		return nil, fmt.Errorf("%w: correction_id must be an identifier", ErrInvalid)
	}
	id := "cor-epi-" + correctionID
	var existing Record
	var found bool
	_ = s.st.View(func(tx *store.Tx) error {
		var err error
		found, err = store.GetJSON(tx.Bucket([]byte(store.BMemories)), id, &existing)
		return err
	})
	if found {
		return &existing, nil
	}
	now := s.nowMs()
	dept := strings.TrimSpace(in.DeptID)
	if dept != "" && !config.IsRefToken(dept) {
		return nil, fmt.Errorf("%w: dept_id must be an identifier", ErrInvalid)
	}
	scope := ScopeGlobal
	if dept != "" {
		scope = ScopeDept
	}
	sens := in.Sensitivity
	if strings.TrimSpace(sens) == "" {
		sens = "S2"
	}
	sens = NormalizeSensitivity(sens)
	actor := episodicToken(in.Actor)
	if actor == "" {
		actor = "operator"
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	switch kind {
	case "system", "entity", "anomaly", "edge", "capability":
	default:
		kind = "unknown"
	}
	summary := fmt.Sprintf("manual correction kind=%s correction=%s", kind, correctionID)
	refs := []string{"correction:" + correctionID}
	rec := &Record{
		MemoryID: id, Kind: KindEpisodic, Scope: scope, DeptID: dept, ContentRef: "correction:" + correctionID,
		Summary: summary, SourceRef: "correction:" + correctionID,
		Refs: refs, Tags: []string{"correction", kind}, Confidence: 0.9, Sensitivity: sens,
		ValidUntil: now + s.episodicDays()*dayMs, ReviewDueAt: now + s.episodicDays()*dayMs,
		Status: StatusActive, CreatedBy: actor, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.addRecord(rec); err != nil {
		if strings.Contains(err.Error(), "already exists") {
			return rec, nil
		}
		return nil, err
	}
	s.approveAudit(Caller{Subject: actor, DeptID: dept, Roles: []string{"operator"}}, "correction_episodic",
		fmt.Sprintf("memory=%s correction=%s kind=%s", rec.MemoryID, correctionID, kind), rec)
	return rec, nil
}

func (s *Service) Visible(caller Caller, rec *Record) bool {
	if rec == nil {
		return false
	}
	if SensitivityRank(rec.Sensitivity) > callerCeilingRank(caller.MaxSensitivity) {
		return false
	}
	switch rec.Scope {
	case ScopeGlobal:
		return true
	case ScopeDept:
		return rec.DeptID != "" && rec.DeptID == caller.DeptID
	case ScopePersonal:
		return rec.OwnerSubject != "" && rec.OwnerSubject == identityToken(caller.Subject) && (rec.DeptID == "" || rec.DeptID == caller.DeptID)
	}
	return false
}

func (s *Service) isPrivileged(caller Caller) bool {
	if privileged(caller) {
		return true
	}
	if s.cfg != nil && len(s.cfg.Security.Control.Roles.Ops) > 0 && hasRole(caller, s.cfg.Security.Control.Roles.Ops...) {
		return true
	}
	return false
}

func (s *Service) canReview(caller Caller, rec *Record) bool {
	if rec == nil || !s.Visible(caller, rec) {
		return false
	}
	if rec.Scope == ScopePersonal {
		return rec.CreatedBy == identityToken(caller.Subject) || rec.OwnerSubject == identityToken(caller.Subject)
	}
	if rec.Scope == ScopeDept {
		return rec.DeptID == caller.DeptID && s.isPrivileged(caller)
	}
	return s.isPrivileged(caller)
}

func (s *Service) listAllRecords() ([]Record, error) {
	var out []Record
	err := s.st.View(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BMemories)).ForEach(func(k, v []byte) error {
			var rec Record
			if err := json.Unmarshal(v, &rec); err != nil {
				return err
			}
			out = append(out, rec)
			return nil
		})
	})
	return out, err
}

func (s *Service) supersededSet(all []Record) map[string]bool {
	out := map[string]bool{}
	for _, r := range all {
		if r.SupersedesID != "" && r.Status == StatusActive {
			out[r.SupersedesID] = true
		}
	}
	return out
}

func recordMatchesKeyword(rec *Record, kw string) bool {
	if kw == "" {
		return true
	}
	fields := []string{rec.Summary, rec.ContentRef, rec.SourceRef, rec.SourceTaskID, rec.Category, rec.SystemID, rec.EntityID}
	fields = append(fields, rec.Tags...)
	fields = append(fields, rec.Refs...)
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), kw) {
			return true
		}
	}
	return false
}

func (s *Service) Retrieve(caller Caller, q Query) ([]Record, error) {
	all, err := s.listAllRecords()
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	superseded := s.supersededSet(all)
	kinds := map[string]bool{}
	for _, k := range q.Kinds {
		if strings.TrimSpace(k) != "" {
			kinds[strings.ToLower(strings.TrimSpace(k))] = true
		}
	}
	kw := strings.ToLower(strings.TrimSpace(q.Keyword))
	out := make([]Record, 0)
	for i := range all {
		rec := all[i]
		if !s.Visible(caller, &rec) {
			continue
		}
		if len(kinds) > 0 && !kinds[rec.Kind] {
			continue
		}
		if q.Category != "" && rec.Category != strings.ToLower(strings.TrimSpace(q.Category)) {
			continue
		}
		if q.Scope != "" && rec.Scope != strings.ToLower(strings.TrimSpace(q.Scope)) {
			continue
		}
		if q.SystemID != "" && rec.SystemID != q.SystemID {
			continue
		}
		if q.EntityID != "" && rec.EntityID != q.EntityID {
			continue
		}
		if rec.Status != StatusActive {
			continue
		}
		if !q.IncludeSuperseded && superseded[rec.MemoryID] {
			continue
		}
		if !q.IncludeExpired && rec.ValidUntil > 0 && rec.ValidUntil <= now {
			continue
		}
		if !recordMatchesKeyword(&rec, kw) {
			continue
		}
		out = append(out, rec)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt == out[j].CreatedAt {
			return out[i].MemoryID < out[j].MemoryID
		}
		return out[i].CreatedAt > out[j].CreatedAt
	})
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func (s *Service) Get(caller Caller, id string) (*Record, error) {
	var rec Record
	var found bool
	err := s.st.View(func(tx *store.Tx) error {
		var err error
		found, err = store.GetJSON(tx.Bucket([]byte(store.BMemories)), strings.TrimSpace(id), &rec)
		return err
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrNotFound
	}
	if !s.Visible(caller, &rec) {
		return nil, ErrForbidden
	}
	return &rec, nil
}

func (s *Service) Review(caller Caller, in ReviewInput) (*Record, error) {
	rec, err := s.Get(caller, in.MemoryID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, err
		}
		return nil, err
	}
	if rec.Status == StatusRejected && strings.ToLower(strings.TrimSpace(in.Decision)) != "reject" {
		return nil, fmt.Errorf("%w: rejected memory cannot be reviewed again", ErrConflict)
	}
	if !s.canReview(caller, rec) {
		return nil, fmt.Errorf("%w: caller cannot review this memory", ErrForbidden)
	}
	if rec.Kind != KindSemantic {
		return nil, fmt.Errorf("%w: only semantic memory requires review", ErrInvalid)
	}
	if err := config.ValidateCredential(in.Comment); err != nil {
		return nil, fmt.Errorf("%w: review comment rejected by credential policy", ErrOutOfScope)
	}
	decision := strings.ToLower(strings.TrimSpace(in.Decision))
	now := s.nowMs()
	switch decision {
	case "approve", "refresh":
		if rec.Status == StatusRejected {
			return nil, fmt.Errorf("%w: rejected memory cannot be approved", ErrConflict)
		}
		if err := validateRecordContent(rec); err != nil {
			return nil, err
		}
		extend := in.ExtendMs
		if extend <= 0 {
			extend = s.semanticDays() * dayMs
		}
		rec.Status = StatusActive
		rec.ArchivedAt = 0
		rec.LastReviewedAt = now
		rec.ReviewedBy = identityToken(caller.Subject)
		rec.ValidUntil = now + extend
		rec.ReviewDueAt = rec.ValidUntil
		rec.UpdatedAt = now
		rec.RejectedReason = ""
	case "reject":
		rec.Status = StatusRejected
		rec.LastReviewedAt = now
		rec.ReviewedBy = identityToken(caller.Subject)
		rec.RejectedReason = ""
		rec.UpdatedAt = now
	default:
		return nil, fmt.Errorf("%w: unsupported review decision %q", ErrInvalid, in.Decision)
	}
	rec.Digest = computeDigest(rec)
	if err := s.st.Update(func(tx *store.Tx) error {
		if err := store.PutJSON(tx.Bucket([]byte(store.BMemories)), rec.MemoryID, rec); err != nil {
			return err
		}
		return bumpMemoryRevisionTx(tx)
	}); err != nil {
		return nil, err
	}
	auditDecision := ""
	if decision == "refresh" {
		auditDecision = "semantic_refreshed"
	} else if decision == "approve" {
		auditDecision = "semantic_approved"
	} else if decision == "reject" {
		auditDecision = "semantic_rejected"
	}
	s.approveAudit(caller, auditDecision, fmt.Sprintf("memory=%s status=%s valid_until=%d comment=%s", rec.MemoryID, rec.Status, rec.ValidUntil, strings.TrimSpace(in.Comment)), rec)
	return rec, nil
}

func (s *Service) Correct(caller Caller, in CorrectInput) (*Record, error) {
	if strings.TrimSpace(in.Sensitivity) != "" {
		return nil, fmt.Errorf("%w: correction cannot change sensitivity", ErrForbidden)
	}
	old, err := s.Get(caller, in.MemoryID)
	if err != nil {
		if errors.Is(err, ErrForbidden) {
			return nil, fmt.Errorf("%w: target memory not visible", ErrForbidden)
		}
		return nil, err
	}
	if !s.canReview(caller, old) {
		return nil, fmt.Errorf("%w: caller cannot correct this memory", ErrForbidden)
	}
	if old.Status == StatusRejected {
		return nil, fmt.Errorf("%w: rejected memory cannot be corrected", ErrConflict)
	}
	if err := validateContentField(in.Reason); err != nil {
		return nil, err
	}
	for _, field := range []string{in.Summary, in.ContentRef, in.SourceRef} {
		if err := validateContentField(field); err != nil {
			return nil, err
		}
	}
	if err := validateTagTokens(in.Tags); err != nil {
		return nil, err
	}
	if sourceTask := strings.TrimSpace(in.SourceTaskID); sourceTask != "" {
		if err := validateContentField(sourceTask); err != nil {
			return nil, err
		}
		if !config.IsRefToken(sourceTask) {
			return nil, fmt.Errorf("%w: source_task_id must be an identifier", ErrOutOfScope)
		}
	}
	now := s.nowMs()
	newRec := *old
	newRec.MemoryID = "mem-" + uuid.NewString()[:12]
	newRec.SupersedesID = old.MemoryID
	newRec.Status = StatusActive
	newRec.ArchivedAt = 0
	newRec.RejectedReason = ""
	newRec.CreatedBy = identityToken(caller.Subject)
	newRec.CreatedAt = now
	newRec.UpdatedAt = now
	newRec.LastReviewedAt = now
	newRec.ReviewedBy = identityToken(caller.Subject)
	if newRec.Kind == KindEpisodic {
		if newRec.SourceTaskID != "" && !config.IsRefToken(newRec.SourceTaskID) {
			newRec.SourceTaskID = ""
		}
		newRec.ContentRef = "correction:" + newRec.MemoryID
		newRec.SourceRef = "correction:" + newRec.MemoryID
		newRec.Tags = []string{"correction", KindEpisodic}
		newRec.Category = ""
		newRec.SystemID = ""
		newRec.EntityID = ""
		newRec.RejectedReason = ""
		if newRec.SourceTaskID != "" {
			newRec.Summary = fmt.Sprintf("correction memory=%s supersedes=%s source_task=%s", newRec.MemoryID, old.MemoryID, newRec.SourceTaskID)
		} else {
			newRec.Summary = fmt.Sprintf("correction memory=%s supersedes=%s", newRec.MemoryID, old.MemoryID)
		}
	} else {
		if strings.TrimSpace(in.Summary) != "" {
			newRec.Summary = strings.TrimSpace(in.Summary)
		}
		if strings.TrimSpace(in.ContentRef) != "" {
			newRec.ContentRef = strings.TrimSpace(in.ContentRef)
		}
		if newRec.Kind == KindSemantic && strings.TrimSpace(in.Category) != "" {
			newRec.Category = strings.ToLower(strings.TrimSpace(in.Category))
		}
		if len(in.Tags) > 0 {
			newRec.Tags = append([]string(nil), in.Tags...)
		}
		if strings.TrimSpace(in.SourceTaskID) != "" {
			newRec.SourceTaskID = strings.TrimSpace(in.SourceTaskID)
		}
		if strings.TrimSpace(in.SourceRef) != "" {
			newRec.SourceRef = strings.TrimSpace(in.SourceRef)
		}
		if strings.TrimSpace(in.SourceTaskID) != "" && strings.TrimSpace(in.SourceRef) == "" {
			newRec.SourceRef = "task:" + strings.TrimSpace(in.SourceTaskID)
		}
		if newRec.SourceRef == "" {
			newRec.SourceRef = old.SourceRef
		}
	}
	if err := validateRecordContent(&newRec); err != nil {
		return nil, err
	}
	if newRec.Kind == KindSemantic && newRec.ValidUntil <= now {
		newRec.ValidUntil = now + s.semanticDays()*dayMs
		newRec.ReviewDueAt = newRec.ValidUntil
	}
	refs := append([]string(nil), old.Refs...)
	refs = append(refs, "supersedes:"+old.MemoryID)
	if sourceTask := strings.TrimSpace(newRec.SourceTaskID); sourceTask != "" && config.IsRefToken(sourceTask) {
		refs = append(refs, "task:"+sourceTask)
	}
	newRec.Refs = refs
	newRec.Digest = computeDigest(&newRec)
	if err := s.st.Update(func(tx *store.Tx) error {
		if err := store.PutJSON(tx.Bucket([]byte(store.BMemories)), newRec.MemoryID, &newRec); err != nil {
			return err
		}
		return bumpMemoryRevisionTx(tx)
	}); err != nil {
		return nil, err
	}
	s.approveAudit(caller, "corrected", fmt.Sprintf("memory=%s supersedes=%s source_task=%s reason=%s", newRec.MemoryID, old.MemoryID, newRec.SourceTaskID, strings.TrimSpace(in.Reason)), &newRec)
	corrRefs := []string{"memory:" + newRec.MemoryID, "memory:" + old.MemoryID}
	corrSourceRef := "correction:" + newRec.MemoryID
	corrSummary := fmt.Sprintf("correction memory=%s supersedes=%s", newRec.MemoryID, old.MemoryID)
	if sourceTask := strings.TrimSpace(newRec.SourceTaskID); sourceTask != "" && config.IsRefToken(sourceTask) {
		corrRefs = append(corrRefs, "task:"+sourceTask)
		corrSourceRef = "task:" + sourceTask
		corrSummary += " source_task=" + sourceTask
	}
	corrEp := &Record{
		MemoryID: "cor-epi-" + newRec.MemoryID, Kind: KindEpisodic,
		Scope: newRec.Scope, DeptID: newRec.DeptID, OwnerSubject: newRec.OwnerSubject,
		ContentRef: "correction:" + newRec.MemoryID,
		Summary:    corrSummary,
		SourceRef:  corrSourceRef, SourceTaskID: newRec.SourceTaskID,
		Refs: corrRefs,
		Tags: []string{"correction", newRec.Kind}, Confidence: 0.9, Sensitivity: newRec.Sensitivity,
		ValidUntil: now + s.episodicDays()*dayMs, ReviewDueAt: now + s.episodicDays()*dayMs,
		Status: StatusActive, CreatedBy: identityToken(caller.Subject), CreatedAt: now, UpdatedAt: now,
	}
	_ = s.addRecord(corrEp)
	return &newRec, nil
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

func be64(v uint64) []byte {
	b := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		b[i] = byte(v)
		v >>= 8
	}
	return b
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
