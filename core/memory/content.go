package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"agentos/core/config"
)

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
