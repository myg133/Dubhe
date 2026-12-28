package hub

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"agentos/core/memory"
	"agentos/core/situation"
)

type MemoryQuery struct {
	Kind              string
	Category          string
	Scope             string
	Keyword           string
	SystemID          string
	EntityID          string
	IncludeSuperseded bool
	IncludeExpired    bool
	Limit             int
}

type SemanticMemoryRequest struct {
	Category     string   `json:"category"`
	Summary      string   `json:"summary"`
	ContentRef   string   `json:"content_ref"`
	Scope        string   `json:"scope"`
	DeptID       string   `json:"dept_id"`
	Sensitivity  string   `json:"sensitivity"`
	Confidence   float64  `json:"confidence"`
	ValidUntil   int64    `json:"valid_until"`
	SourceRef    string   `json:"source_ref"`
	SourceTaskID string   `json:"source_task_id"`
	SystemID     string   `json:"system_id"`
	EntityID     string   `json:"entity_id"`
	Tags         []string `json:"tags"`
	RuleID       string   `json:"rule_id"`
	Admission    string   `json:"admission"`
	OwnerSubject string   `json:"owner_subject"`
}

type ProceduralMemoryRequest struct {
	Ref          string   `json:"ref"`
	Summary      string   `json:"summary"`
	Scope        string   `json:"scope"`
	DeptID       string   `json:"dept_id"`
	Sensitivity  string   `json:"sensitivity"`
	Confidence   float64  `json:"confidence"`
	ValidUntil   int64    `json:"valid_until"`
	SourceRef    string   `json:"source_ref"`
	SourceTaskID string   `json:"source_task_id"`
	Tags         []string `json:"tags"`
	OwnerSubject string   `json:"owner_subject"`
	Body         string   `json:"body"`
}

type MemoryReviewRequest struct {
	MemoryID string `json:"memory_id"`
	Decision string `json:"decision"`
	Comment  string `json:"comment"`
	ExtendMs int64  `json:"extend_ms"`
}

type MemoryCorrectRequest struct {
	MemoryID     string   `json:"memory_id"`
	Summary      string   `json:"summary"`
	ContentRef   string   `json:"content_ref"`
	Category     string   `json:"category"`
	SourceTaskID string   `json:"source_task_id"`
	SourceRef    string   `json:"source_ref"`
	Reason       string   `json:"reason"`
	Sensitivity  string   `json:"sensitivity"`
	Tags         []string `json:"tags"`
}

type FlowPackageRequest struct {
	FlowID    string `json:"flow_id"`
	Version   string `json:"version"`
	Digest    string `json:"digest"`
	SourceURL string `json:"source_url"`
	Signature string `json:"signature"`
	Content   string `json:"content"`
	Procedure string `json:"procedure"`
	SkillMD   string `json:"skill_md"`
}

type MemoryBackend interface {
	QueryMemories(ctx context.Context, ident Identity, q MemoryQuery) (map[string]any, *HubError)
	AddSemanticMemory(ctx context.Context, ident Identity, req SemanticMemoryRequest) (map[string]any, *HubError)
	AddProceduralMemory(ctx context.Context, ident Identity, req ProceduralMemoryRequest) (map[string]any, *HubError)
	ReviewMemory(ctx context.Context, ident Identity, req MemoryReviewRequest) (map[string]any, *HubError)
	CorrectMemory(ctx context.Context, ident Identity, req MemoryCorrectRequest) (map[string]any, *HubError)
	RegisterFlowPackage(ctx context.Context, ident Identity, req FlowPackageRequest) (map[string]any, *HubError)
}

func structToMap(v any) map[string]any {
	out := map[string]any{}
	raw, err := json.Marshal(v)
	if err != nil {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

func memoryError(err error) *HubError {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, memory.ErrOutOfScope):
		return NewError(CodeMemoryOutOfScope, err.Error())
	case errors.Is(err, memory.ErrForbidden):
		return NewError(CodeMemoryForbidden, err.Error())
	case errors.Is(err, memory.ErrNotFound):
		return NewError(CodeMemoryNotFound, err.Error())
	case errors.Is(err, memory.ErrConflict):
		return NewError(CodeConflict, err.Error())
	default:
		return NewError(CodeUnsupportedType, err.Error())
	}
}

func memoryCaller(ident Identity) memory.Caller {
	return memory.Caller{
		Subject: ident.Subject, DeptID: ident.DeptID, Roles: ident.Roles,
		Scope: ident.Scope, MaxSensitivity: ident.MaxSensitivity,
	}
}

func (s *Service) QueryMemories(ctx context.Context, ident Identity, q MemoryQuery) (map[string]any, *HubError) {
	if s.d.Memory == nil {
		return nil, NewError(CodeNotFound, "memory service unavailable")
	}
	kinds := []string{}
	for _, k := range strings.Split(q.Kind, ",") {
		if strings.TrimSpace(k) != "" {
			kinds = append(kinds, strings.TrimSpace(k))
		}
	}
	limit := q.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	recs, err := s.d.Memory.Retrieve(memoryCaller(ident), memory.Query{
		Kinds: kinds, Category: q.Category, Scope: q.Scope, Keyword: q.Keyword,
		SystemID: q.SystemID, EntityID: q.EntityID,
		IncludeSuperseded: q.IncludeSuperseded, IncludeExpired: q.IncludeExpired, Limit: limit,
	})
	if err != nil {
		return nil, NewError(CodeInternal, err.Error())
	}
	return map[string]any{"memories": recs, "count": len(recs)}, nil
}

func (s *Service) AddSemanticMemory(ctx context.Context, ident Identity, req SemanticMemoryRequest) (map[string]any, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return nil, herr
	}
	if s.d.Memory == nil {
		return nil, NewError(CodeNotFound, "memory service unavailable")
	}
	rec, err := s.d.Memory.AddSemantic(memoryCaller(ident), memory.SemanticInput{
		Category: req.Category, Summary: req.Summary, ContentRef: req.ContentRef,
		Scope: req.Scope, DeptID: req.DeptID, OwnerSubject: req.OwnerSubject,
		Sensitivity: req.Sensitivity, Confidence: req.Confidence, ValidUntil: req.ValidUntil,
		SourceRef: req.SourceRef, SourceTaskID: req.SourceTaskID, SystemID: req.SystemID,
		EntityID: req.EntityID, Tags: req.Tags, RuleID: req.RuleID, Admission: req.Admission,
	})
	if err != nil {
		return nil, memoryError(err)
	}
	return structToMap(rec), nil
}

func (s *Service) AddProceduralMemory(ctx context.Context, ident Identity, req ProceduralMemoryRequest) (map[string]any, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return nil, herr
	}
	if s.d.Memory == nil {
		return nil, NewError(CodeNotFound, "memory service unavailable")
	}
	rec, err := s.d.Memory.AddProcedural(memoryCaller(ident), memory.ProceduralInput{
		Ref: req.Ref, Summary: req.Summary, Scope: req.Scope, DeptID: req.DeptID,
		OwnerSubject: req.OwnerSubject, Sensitivity: req.Sensitivity, Confidence: req.Confidence,
		ValidUntil: req.ValidUntil, SourceRef: req.SourceRef, SourceTaskID: req.SourceTaskID,
		Tags: req.Tags, Body: req.Body,
	})
	if err != nil {
		return nil, memoryError(err)
	}
	return structToMap(rec), nil
}

func (s *Service) ReviewMemory(ctx context.Context, ident Identity, req MemoryReviewRequest) (map[string]any, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return nil, herr
	}
	if s.d.Memory == nil {
		return nil, NewError(CodeNotFound, "memory service unavailable")
	}
	rec, err := s.d.Memory.Review(memoryCaller(ident), memory.ReviewInput{
		MemoryID: req.MemoryID, Decision: req.Decision, Comment: req.Comment, ExtendMs: req.ExtendMs,
	})
	if err != nil {
		return nil, memoryError(err)
	}
	return structToMap(rec), nil
}

func (s *Service) CorrectMemory(ctx context.Context, ident Identity, req MemoryCorrectRequest) (map[string]any, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return nil, herr
	}
	if s.d.Memory == nil {
		return nil, NewError(CodeNotFound, "memory service unavailable")
	}
	rec, err := s.d.Memory.Correct(memoryCaller(ident), memory.CorrectInput{
		MemoryID: req.MemoryID, Summary: req.Summary, ContentRef: req.ContentRef,
		Category: req.Category, SourceTaskID: req.SourceTaskID, SourceRef: req.SourceRef,
		Reason: req.Reason, Sensitivity: req.Sensitivity, Tags: req.Tags,
	})
	if err != nil {
		return nil, memoryError(err)
	}
	return structToMap(rec), nil
}

func (s *Service) RegisterFlowPackage(ctx context.Context, ident Identity, req FlowPackageRequest) (map[string]any, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return nil, herr
	}
	if s.d.Memory == nil {
		return nil, NewError(CodeNotFound, "memory service unavailable")
	}
	if !s.isOps(ident) && !hasAnyRole(ident.Roles, s.privilegeRoles()) {
		return nil, NewError(CodeForbidden, "flow package registration requires ops or domain owner role")
	}
	ref := memory.FlowPackageRef{
		FlowID: req.FlowID, Version: req.Version, Digest: req.Digest,
		SourceURL: req.SourceURL, Signature: req.Signature,
		Content: req.Content, Procedure: req.Procedure, SkillMD: req.SkillMD,
	}
	if err := s.d.Memory.Flows().Register(ref); err != nil {
		return nil, memoryError(err)
	}
	ref.Content = ""
	ref.Procedure = ""
	ref.SkillMD = ""
	return map[string]any{
		"flow_id": ref.FlowID, "version": ref.Version, "digest": ref.Digest,
		"flow_ref": ref.Ref(), "registered": true, "loaded_body": false, "persisted": false,
	}, nil
}

func (s *Service) CorrectSituation(ctx context.Context, ident Identity, in situation.CorrectionInput) (map[string]any, *HubError) {
	if herr := s.denyAuditorWrite(ident); herr != nil {
		return nil, herr
	}
	if s.d.Situation == nil {
		return nil, NewError(CodeNotFound, "situation service unavailable")
	}
	if !s.isOps(ident) && !hasAnyRole(ident.Roles, s.privilegeRoles()) {
		return nil, Errorf(CodeForbidden, "principal %q lacks role for situation correction", ident.Subject)
	}
	in.Actor = ident.Subject
	if in.DeptID == "" {
		in.DeptID = ident.DeptID
	}
	corr, err := s.d.Situation.Correct(situation.Caller{
		Subject: ident.Subject, DeptID: ident.DeptID, Roles: ident.Roles,
		Scope: ident.Scope, MaxSensitivity: ident.MaxSensitivity,
	}, in)
	if err != nil {
		switch {
		case errors.Is(err, situation.ErrUnknownTarget):
			return nil, NewError(CodeNotFound, err.Error())
		case errors.Is(err, situation.ErrForbidden):
			return nil, NewError(CodeForbidden, err.Error())
		default:
			return nil, NewError(CodeUnsupportedType, err.Error())
		}
	}
	return map[string]any{"correction": structToMap(corr)}, nil
}
