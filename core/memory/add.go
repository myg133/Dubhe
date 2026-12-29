package memory

import (
	"fmt"
	"strings"

	"github.com/google/uuid"

	"agentos/core/audit"
	"agentos/core/config"
	"agentos/core/store"
)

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
