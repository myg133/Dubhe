package memory

import (
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"agentos/core/config"
	"agentos/core/store"
)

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
