package memory

import (
	"encoding/json"
	"sort"
	"strings"

	"agentos/core/store"
)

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
