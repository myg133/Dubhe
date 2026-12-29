package hub

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"agentos/core/audit"
	"agentos/core/orchestration"
)

func (s *Service) AuthenticateToken(raw string) (Identity, *HubError) {
	if strings.TrimSpace(raw) == "" {
		return Identity{}, NewError(CodeAuthInvalid, "missing idp token")
	}
	rt := s.d.Gov.Identity()
	if rt == nil || rt.UserVerifier == nil {
		return Identity{}, NewError(CodeAuthInvalid, "idp verifier is not configured")
	}
	claims, err := rt.UserVerifier.Verify(raw)
	if err != nil {
		return Identity{}, NewError(CodeAuthInvalid, "invalid idp token: "+err.Error())
	}
	if strings.TrimSpace(claims.Subject) == "" {
		return Identity{}, NewError(CodeAuthInvalid, "idp token has no subject")
	}
	maxSens := strings.ToUpper(strings.TrimSpace(claims.MaxSensitivity))
	switch maxSens {
	case "S0", "S1", "S2", "S3":
	default:
		maxSens = "S0"
	}
	chain := claims.EffectiveActChain()
	if len(chain) == 0 {
		chain = []string{claims.Subject}
	}
	if chain[len(chain)-1] != "agentos-core" {
		chain = append(chain, "agentos-core")
	}
	return Identity{
		Subject:        claims.Subject,
		DeptID:         claims.DeptID,
		Roles:          append([]string(nil), claims.Roles...),
		Scope:          append([]string(nil), claims.Scope...),
		MaxSensitivity: maxSens,
		JTI:            claims.JTI,
		ActChain:       chain,
	}, nil
}

func (s *Service) RecordAuthDenied(ident Identity, rec AuthDeniedRecord) {
	if s == nil || s.d.Audit == nil {
		return
	}
	if rec.Principal == "" {
		rec.Principal = ident.Subject
	}
	if rec.DeptID == "" {
		rec.DeptID = ident.DeptID
	}
	raw, _ := json.Marshal(rec)
	s.auditRecord(ident, audit.Record{
		DeptID: rec.DeptID, RequesterID: rec.Principal,
		EventType: audit.TypeAuth, Decision: "denied",
		TraceID: rec.CorrelationID, Detail: string(raw),
	})
}

func hasAnyRole(roles []string, want []string) bool {
	for _, r := range roles {
		if r == "*" {
			return true
		}
		for _, w := range want {
			if r == w {
				return true
			}
		}
	}
	return false
}

func sensitivityRank(v string) int {
	s := strings.ToUpper(strings.TrimSpace(v))
	switch {
	case s == "S0":
		return 0
	case s == "S1":
		return 1
	case s == "S2":
		return 2
	case s == "S3":
		return 3
	default:
		return 3
	}
}

func sensitivityCeilingRank(v string) int {
	s := strings.ToUpper(strings.TrimSpace(v))
	switch s {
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

func sensitivityAllowed(ceiling, required string) bool {
	return sensitivityRank(required) <= sensitivityCeilingRank(ceiling)
}

func legacyDeptAllowed(deptID, deptHash, callerDept string) bool {
	plain := strings.TrimSpace(deptID)
	hash := strings.TrimSpace(deptHash)
	callerDept = strings.TrimSpace(callerDept)
	if plain == "" && hash == "" {
		return true
	}
	if plain != "" {
		if callerDept == "" {
			return false
		}
		return plain == callerDept
	}
	if callerDept == "" {
		return false
	}
	raw, _ := json.Marshal(callerDept)
	sum := sha256.Sum256(raw)
	return hash == "sha256:"+hex.EncodeToString(sum[:])
}

func (s *Service) isOps(ident Identity) bool {
	return hasAnyRole(ident.Roles, s.d.Cfg.Security.Control.Roles.Ops)
}

func (s *Service) privilegeRoles() []string {
	if s.d.Cfg == nil {
		return []string{"platform_ops", "oncall", "security_oncall", "domain_owner"}
	}
	return append([]string{"platform_ops", "oncall", "security_oncall", "domain_owner"}, s.d.Cfg.Security.Control.Roles.Ops...)
}

func (s *Service) auditorRoles() []string {
	if s.d.Cfg != nil && len(s.d.Cfg.Security.Control.Roles.Auditor) > 0 {
		return s.d.Cfg.Security.Control.Roles.Auditor
	}
	return []string{"auditor"}
}

func (s *Service) isAuditor(ident Identity) bool {
	return hasAnyRole(ident.Roles, s.auditorRoles())
}

func (s *Service) readRoles() []string {
	roles := s.privilegeRoles()
	for _, r := range s.auditorRoles() {
		if !containsString(roles, r) {
			roles = append(roles, r)
		}
	}
	return roles
}

func (s *Service) canEngageGlobalEstop(ident Identity) bool {
	if strings.TrimSpace(ident.Subject) == "" || s.isAuditor(ident) {
		return false
	}
	return true
}

func (s *Service) denyAuditorWrite(ident Identity) *HubError {
	if s.isAuditor(ident) {
		return Errorf(CodeForbidden, "principal %q has read-only auditor role", ident.Subject)
	}
	return nil
}

func (s *Service) canSeeTask(ident Identity, t *orchestration.TaskState) bool {
	if t == nil {
		return false
	}
	if t.Requester == ident.Subject {
		return true
	}
	if t.DeptID != "" && t.DeptID == ident.DeptID {
		return true
	}
	return hasAnyRole(ident.Roles, s.readRoles())
}

type Identity struct {
	Subject        string
	DeptID         string
	Roles          []string
	Scope          []string
	MaxSensitivity string
	JTI            string
	ActChain       []string
	ClientID       string
}

type AuthDeniedRecord struct {
	Principal     string `json:"principal"`
	DeptID        string `json:"dept_id"`
	Method        string `json:"method"`
	Path          string `json:"path"`
	Code          string `json:"code"`
	CorrelationID string `json:"correlation_id"`
}

type AuthDenialAuditor interface {
	RecordAuthDenied(ident Identity, rec AuthDeniedRecord)
}
