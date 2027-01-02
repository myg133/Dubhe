package lint

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

var skillSemverPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?(\+([0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*))?$`)
var lowerTokenPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
var skillIDPattern = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)

func rule01(ctx *evalCtx, p *pkg) RuleOutcome {
	if out := manifestParseErrOutcome(p, ctx); !out.Passed {
		return out
	}
	reqStrings := []string{"skill_id", "version", "name", "purpose", "summary", "inputs", "outputs", "side_effects", "system", "sensitivity", "bound_mcp_server", "procedure_file"}
	for _, key := range reqStrings {
		v, ok := p.MapManifest[key]
		if !ok {
			return failOutcome("missing required field "+key, p.relPath(ctx, "manifest.json"), 0, "add "+key)
		}
		s, ok := v.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return failOutcome("field "+key+" must be a non-empty string", p.relPath(ctx, "manifest.json"), 0, "set "+key)
		}
	}
	if err := requireStringArray(p.MapManifest, "permissions"); err != nil {
		return failOutcome(err.Error(), p.relPath(ctx, "manifest.json"), 0, "permissions must be an array of strings")
	}
	if err := requireStringArray(p.MapManifest, "bound_tools"); err != nil {
		return failOutcome(err.Error(), p.relPath(ctx, "manifest.json"), 0, "bound_tools must be an array of strings")
	}
	return okOutcome("manifest required fields present with valid types")
}

func requireStringArray(m map[string]any, key string) error {
	v, ok := m[key]
	if !ok {
		return fmt.Errorf("missing required field %s", key)
	}
	arr, ok := v.([]any)
	if !ok {
		return fmt.Errorf("field %s must be an array of strings", key)
	}
	for i, item := range arr {
		if _, ok := item.(string); !ok {
			return fmt.Errorf("field %s[%d] must be a string", key, i)
		}
	}
	return nil
}

func rule02(ctx *evalCtx, p *pkg) RuleOutcome {
	if out := manifestParseErrOutcome(p, ctx); !out.Passed {
		return out
	}
	versionDir := filepath.Base(p.Dir)
	skillDir := filepath.Base(filepath.Dir(p.Dir))
	if versionDir != p.Manifest.Version {
		return failOutcome(fmt.Sprintf("directory version %q does not match manifest version %q", versionDir, p.Manifest.Version), p.relPath(ctx, "manifest.json"), 0, "use <skill_id>/<semver> layout")
	}
	if skillDir != p.Manifest.SkillID {
		return failOutcome(fmt.Sprintf("directory skill %q does not match manifest skill_id %q", skillDir, p.Manifest.SkillID), p.relPath(ctx, "manifest.json"), 0, "use <skill_id>/<semver> layout")
	}
	if !skillSemverPattern.MatchString(p.Manifest.Version) {
		return failOutcome(fmt.Sprintf("version %q is not valid semver", p.Manifest.Version), p.relPath(ctx, "manifest.json"), 0, "use semver x.y.z")
	}
	return okOutcome("directory layout and semver match manifest")
}

func checkTokenList(list []string, field string) error {
	seen := map[string]bool{}
	for _, item := range list {
		if item == "" {
			return fmt.Errorf("%s contains empty entry", field)
		}
		if strings.ContainsAny(item, "*?") {
			return fmt.Errorf("%s entry %q contains wildcard", field, item)
		}
		if seen[item] {
			return fmt.Errorf("%s contains duplicate entry %q", field, item)
		}
		seen[item] = true
	}
	return nil
}

func rule03(ctx *evalCtx, p *pkg) RuleOutcome {
	if out := manifestParseErrOutcome(p, ctx); !out.Passed {
		return out
	}
	if len(p.Manifest.BoundTools) == 0 {
		return failOutcome("bound_tools must not be empty", p.relPath(ctx, "manifest.json"), 0, "bind at least one tool")
	}
	if err := checkTokenList(p.Manifest.BoundTools, "bound_tools"); err != nil {
		return failOutcome(err.Error(), p.relPath(ctx, "manifest.json"), 0, "remove wildcards/duplicates from bound_tools")
	}
	if ctx.Config != nil && !pkgHasIR(p) {
		for _, tool := range p.Manifest.BoundTools {
			if _, ok := ctx.Config.ToolContracts[tool]; !ok {
				return failOutcome(fmt.Sprintf("bound tool %q not found in anchor tool_contracts", tool), p.relPath(ctx, "manifest.json"), 0, "declare tool in touchpoint.json tool_contracts")
			}
		}
	}
	msg := "bound_tools non-empty, unique and wildcard-free"
	if ctx.Config == nil {
		msg += "; no anchor tool_contracts provided"
	}
	return okOutcome(msg)
}

func rule04(ctx *evalCtx, p *pkg) RuleOutcome {
	if out := manifestParseErrOutcome(p, ctx); !out.Passed {
		return out
	}
	server := strings.TrimSpace(p.Manifest.BoundMCPServer)
	if server == "" || strings.ContainsAny(server, "*?") {
		return failOutcome("bound_mcp_server must be non-empty without wildcards", p.relPath(ctx, "manifest.json"), 0, "set bound_mcp_server to the anchor MCP server name")
	}
	if pkgHasIR(p) {
		if server != "ir" {
			return failOutcome(fmt.Sprintf("ir package bound_mcp_server %q must be \"ir\"", server), p.relPath(ctx, "manifest.json"), 0, "set bound_mcp_server to ir for IR-driven skills")
		}
	} else if ctx.Config != nil && ctx.Config.MCPServerName != "" && server != ctx.Config.MCPServerName {
		return failOutcome(fmt.Sprintf("bound_mcp_server %q does not match anchor mcp_server_name %q", server, ctx.Config.MCPServerName), p.relPath(ctx, "manifest.json"), 0, "align bound_mcp_server with anchor mcp_server_name")
	}
	for _, tool := range p.Manifest.BoundTools {
		if !strings.Contains(tool, ".") {
			return failOutcome(fmt.Sprintf("bound tool %q has no server prefix", tool), p.relPath(ctx, "manifest.json"), 0, "use <server>.<tool> naming")
		}
	}
	msg := "bound_mcp_server declared and tool names namespaced"
	if ctx.Config == nil {
		msg += "; anchor mcp_server_name not provided"
	}
	return okOutcome(msg)
}

func permissionUnion(ctx *evalCtx, p *pkg) (map[string]bool, int) {
	union := map[string]bool{}
	known := 0
	if ctx.Config == nil || p.Manifest.ExecutionMode == "bounded_loop" {
		return union, known
	}
	for _, tool := range p.Manifest.BoundTools {
		tc, ok := ctx.Config.ToolContracts[tool]
		if !ok {
			continue
		}
		known++
		for _, perm := range tc.Permissions {
			union[perm] = true
		}
	}
	return union, known
}

func checkPermissionTokens(perms []string) *RuleOutcome {
	if len(perms) == 0 {
		out := failOutcome("permissions must not be empty (explicit [\"*\"] only for platform baseline)", "", 0, "declare least-privilege permissions")
		return &out
	}
	for _, perm := range perms {
		if strings.TrimSpace(perm) == "" || strings.ContainsAny(perm, "*?") {
			out := failOutcome(fmt.Sprintf("permission %q is empty or contains wildcard", perm), "", 0, "use explicit permission names without wildcards")
			return &out
		}
	}
	return nil
}

func rule07(ctx *evalCtx, p *pkg) RuleOutcome {
	if out := manifestParseErrOutcome(p, ctx); !out.Passed {
		return out
	}
	perms := p.Manifest.Permissions
	if failed := checkPermissionTokens(perms); failed != nil {
		failed.File = p.relPath(ctx, "manifest.json")
		return *failed
	}
	union, known := permissionUnion(ctx, p)
	if known > 0 {
		for _, perm := range perms {
			if !union[perm] {
				return failOutcome(fmt.Sprintf("permission %q is not granted by any bound tool", perm), p.relPath(ctx, "manifest.json"), 0, "remove permission or add it to bound tool contracts")
			}
		}
	}
	msg := "permissions are explicit and least-privilege"
	if ctx.Config == nil {
		msg += "; tool permission union not provided"
	}
	return okOutcome(msg)
}

func sensitivityRank(v string) (int, bool) {
	s := strings.ToUpper(strings.TrimSpace(v))
	if !strings.HasPrefix(s, "S") || len(s) != 2 {
		return -1, false
	}
	d := int(s[1] - '0')
	if d < 0 || d > 3 {
		return -1, false
	}
	return d, true
}

func declaredSideEffect(p *pkg) string {
	text := strings.ToLower(p.Manifest.SideEffects)
	if strings.Contains(text, "不可逆") || strings.Contains(text, "irreversible") {
		return "irreversible_write"
	}
	if strings.Contains(text, "可逆") || strings.Contains(text, "reversible") {
		return "reversible_write"
	}
	if strings.Contains(text, "只读") || strings.Contains(text, "read_only") || strings.Contains(text, "readonly") {
		return "read_only"
	}
	return ""
}

func normalizedSideEffect(v string) string {
	lc := strings.ToLower(strings.TrimSpace(v))
	if strings.Contains(lc, "irreversible") || strings.Contains(lc, "不可逆") {
		return "irreversible_write"
	}
	if strings.Contains(lc, "reversible") || strings.Contains(lc, "可逆") {
		return "reversible_write"
	}
	if strings.Contains(lc, "read") || strings.Contains(lc, "只读") {
		return "read_only"
	}
	return ""
}

func hasExplicitConfirmationField(p *pkg) bool {
	return p.Manifest.SensitivityConfirmed != nil || p.Manifest.PermissionsConfirmed != nil ||
		p.Manifest.WhitelistConfirmed != nil || p.Manifest.Confirmed != nil
}

func checkToolSensitivity(ctx *evalCtx, tools []string, rank int, declared string) *RuleOutcome {
	if ctx.Config == nil {
		return nil
	}
	for _, tool := range tools {
		tc, found := ctx.Config.ToolContracts[tool]
		if !found {
			continue
		}
		toolRank, ok := sensitivityRank(tc.Sensitivity)
		if !ok {
			toolRank = 3
		}
		if rank < toolRank {
			out := failOutcome(fmt.Sprintf("skill sensitivity %s < bound tool %s sensitivity %s", sensitivityName(rank), tool, tc.Sensitivity), "", 0, "raise skill sensitivity to at least the max bound tool sensitivity")
			return &out
		}
		if declared == "read_only" && normalizedSideEffect(tc.SideEffect) != "read_only" {
			out := failOutcome(fmt.Sprintf("read_only skill binds write tool %s (%s)", tool, tc.SideEffect), "", 0, "remove write tool or declare write side_effects")
			return &out
		}
	}
	return nil
}

func sensitivityName(rank int) string {
	if rank < 0 || rank > 9 {
		return "S?"
	}
	return fmt.Sprintf("S%d", rank)
}

func rule08(ctx *evalCtx, p *pkg) RuleOutcome {
	if out := manifestParseErrOutcome(p, ctx); !out.Passed {
		return out
	}
	rank, ok := sensitivityRank(p.Manifest.Sensitivity)
	if !ok {
		return failOutcome(fmt.Sprintf("sensitivity %q is invalid", p.Manifest.Sensitivity), p.relPath(ctx, "manifest.json"), 0, "use S0..S3")
	}
	declared := declaredSideEffect(p)
	if failed := checkToolSensitivity(ctx, p.Manifest.BoundTools, rank, declared); failed != nil {
		failed.File = p.relPath(ctx, "manifest.json")
		return *failed
	}
	isWrite := declared == "reversible_write" || declared == "irreversible_write"
	if isWrite && rank < 2 && hasExplicitConfirmationField(p) {
		return failOutcome("write skill must not be marked S0/S1 when sensitivity_confirmed is present", p.relPath(ctx, "manifest.json"), 0, "raise sensitivity to S2 or S3")
	}
	if isWrite && rank == 0 {
		return failOutcome("write skill must not be marked S0", p.relPath(ctx, "manifest.json"), 0, "raise sensitivity")
	}
	return okOutcome("sensitivity is fail-closed and consistent with bound tools")
}

func checkWriteToolContract(tool string, tc ToolContract) *RuleOutcome {
	se := normalizedSideEffect(tc.SideEffect)
	if se == "read_only" {
		return nil
	}
	if se == "" {
		out := failOutcome(fmt.Sprintf("bound tool %q side_effect is missing", tool), "", 0, "declare side_effect on tool contract")
		return &out
	}
	if strings.TrimSpace(tc.Rollback) == "" || strings.EqualFold(strings.TrimSpace(tc.Rollback), "none") {
		out := failOutcome(fmt.Sprintf("write tool %q requires non-empty rollback declaration", tool), "", 0, "declare rollback semantics, e.g. none (irreversible...)")
		return &out
	}
	if tc.Idempotent == nil {
		out := failOutcome(fmt.Sprintf("write tool %q requires idempotent declaration", tool), "", 0, "set idempotent true/false on tool contract")
		return &out
	}
	return nil
}

func rule09(ctx *evalCtx, p *pkg) RuleOutcome {
	if out := manifestParseErrOutcome(p, ctx); !out.Passed {
		return out
	}
	declared := declaredSideEffect(p)
	if declared == "irreversible_write" {
		text := strings.ToLower(p.Manifest.SideEffects + " " + p.Manifest.Summary)
		if !strings.Contains(text, "审批") && !strings.Contains(text, "approval") && !strings.Contains(text, "双人") {
			return failOutcome("irreversible write declaration must state approval requirement", p.relPath(ctx, "manifest.json"), 0, "state approval/double-approval in side_effects")
		}
	}
	if ctx.Config != nil {
		for _, tool := range p.Manifest.BoundTools {
			tc, found := ctx.Config.ToolContracts[tool]
			if !found {
				continue
			}
			if failed := checkWriteToolContract(tool, tc); failed != nil {
				failed.File = p.relPath(ctx, "manifest.json")
				return *failed
			}
		}
	}
	msg := "write tool rollback/idempotent/approval declarations checked"
	if ctx.Config == nil {
		msg += "; tool contracts not provided"
	}
	return okOutcome(msg)
}

func confirmedKeyFalse(k string, item any) bool {
	lk := strings.ToLower(k)
	if lk != "confirmed" && !strings.HasSuffix(lk, "_confirmed") {
		return false
	}
	b, ok := item.(bool)
	return ok && !b
}

func scanConfirmedMap(t map[string]any, path string) string {
	for k, item := range t {
		if confirmedKeyFalse(k, item) {
			return path + "." + k
		}
		if found := scanConfirmedFalse(item, path+"."+k); found != "" {
			return found
		}
	}
	return ""
}

func scanConfirmedFalse(v any, path string) string {
	switch t := v.(type) {
	case map[string]any:
		return scanConfirmedMap(t, path)
	case []any:
		for i, item := range t {
			if found := scanConfirmedFalse(item, fmt.Sprintf("%s[%d]", path, i)); found != "" {
				return found
			}
		}
	}
	return ""
}

func rule10(ctx *evalCtx, p *pkg) RuleOutcome {
	if out := manifestParseErrOutcome(p, ctx); !out.Passed {
		return out
	}
	if found := scanConfirmedFalse(p.MapManifest, "manifest"); found != "" {
		return failOutcome("explicit confirmation required: "+found+" is false", p.relPath(ctx, "manifest.json"), 0, "review sensitivity/permissions/whitelist and set confirmed true")
	}
	return okOutcome("sensitivity/permission/whitelist confirmations are explicit or legacy-compatible")
}

func metadataTokenIssues(p *pkg) []string {
	var issues []string
	if p.Manifest.SkillID != "" && !skillIDPattern.MatchString(p.Manifest.SkillID) {
		issues = append(issues, "skill_id namespace is not lowercase token")
	}
	if p.Manifest.Category != "" && !lowerTokenPattern.MatchString(p.Manifest.Category) {
		issues = append(issues, fmt.Sprintf("category %q is not lowercase hyphen token", p.Manifest.Category))
	}
	for _, tag := range p.Manifest.Tags {
		if !lowerTokenPattern.MatchString(tag) {
			issues = append(issues, fmt.Sprintf("tag %q is not lowercase hyphen token", tag))
			break
		}
	}
	return issues
}

func triggerIssues(ctx *evalCtx, p *pkg) []string {
	if ctx.Config == nil || len(ctx.Config.Sources) == 0 || len(p.Manifest.Triggers) == 0 {
		return nil
	}
	sources := map[string]bool{}
	for _, s := range ctx.Config.Sources {
		sources[s.SchemaID] = true
		sources[s.Source] = true
	}
	var issues []string
	for _, tr := range p.Manifest.Triggers {
		if !sources[tr] {
			issues = append(issues, fmt.Sprintf("trigger %q does not match anchor sources", tr))
			break
		}
	}
	return issues
}

func rule14(ctx *evalCtx, p *pkg) RuleOutcome {
	if out := manifestParseErrOutcome(p, ctx); !out.Passed {
		return out
	}
	issues := append(metadataTokenIssues(p), triggerIssues(ctx, p)...)
	if len(issues) > 0 {
		return failOutcome(strings.Join(issues, "; "), p.relPath(ctx, "manifest.json"), 0, "normalize metadata and triggers")
	}
	return okOutcome("metadata namespace, tags and triggers are consistent")
}

func rule16(ctx *evalCtx, p *pkg) RuleOutcome {
	if out := manifestParseErrOutcome(p, ctx); !out.Passed {
		return out
	}
	declared := declaredSideEffect(p)
	if ctx.Config == nil {
		return okOutcome("side_effect declaration checked statically; tool contracts not provided: " + declared)
	}
	for _, tool := range p.Manifest.BoundTools {
		tc, found := ctx.Config.ToolContracts[tool]
		if !found {
			continue
		}
		actual := normalizedSideEffect(tc.SideEffect)
		if declared == "read_only" && actual != "read_only" {
			return failOutcome(fmt.Sprintf("read_only skill binds non-read-only tool %s (%s)", tool, tc.SideEffect), p.relPath(ctx, "manifest.json"), 0, "remove write tool from read_only skill")
		}
		if declared == "reversible_write" && actual == "irreversible_write" {
			return failOutcome(fmt.Sprintf("reversible_write skill binds irreversible tool %s", tool), p.relPath(ctx, "manifest.json"), 0, "declare irreversible_write or split skill")
		}
	}
	return okOutcome("declared side_effect matches bound tool side effects")
}

func rule17(ctx *evalCtx, p *pkg) RuleOutcome {
	if out := manifestParseErrOutcome(p, ctx); !out.Passed {
		return out
	}
	declared := declaredSideEffect(p)
	if declared == "read_only" {
		return okOutcome("read-only baseline skill")
	}
	text := strings.ToLower(string(p.SkillMD) + " " + p.Manifest.SideEffects + " " + p.Manifest.Summary)
	for _, kw := range []string{"回滚", "rollback", "shadow", "影子"} {
		if strings.Contains(text, kw) {
			return okOutcome("rollback/shadow compatibility note present")
		}
	}
	return failOutcome("write skill lacks rollback verification or shadow-mode compatibility note", p.relPath(ctx, "SKILL.md"), 0, "document rollback and shadow-mode rollout in SKILL.md")
}
