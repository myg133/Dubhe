package loopcheck

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"agentos/shared/anchorloop"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

type BoundsHintManifest struct {
	MaxSteps      int   `json:"max_steps"`
	MaxActions    int   `json:"max_actions"`
	MaxChars      int   `json:"max_chars"`
	MaxRetries    int   `json:"max_retries"`
	TimeBudgetMs  int64 `json:"time_budget_ms"`
	StepTimeoutMs int64 `json:"step_timeout_ms"`
	TTLMs         int64 `json:"ttl_ms"`
}

type FunctionToolManifest struct {
	Name           string             `json:"name"`
	Description    string             `json:"description,omitempty"`
	ParamsSchema   json.RawMessage    `json:"params_schema"`
	ResultSchema   string             `json:"result_schema,omitempty"`
	Postconditions []string           `json:"postconditions,omitempty"`
	EvidenceTypes  []string           `json:"evidence_types,omitempty"`
	AllowedActions []string           `json:"allowed_actions,omitempty"`
	BoundsHint     BoundsHintManifest `json:"bounds_hint"`
	ModelRef       string             `json:"model_ref,omitempty"`
}

type Manifest struct {
	ExecutionMode    string                 `json:"execution_mode,omitempty"`
	InternalTools    []string               `json:"internal_tools,omitempty"`
	BoundTools       []string               `json:"bound_tools"`
	FunctionTools    []FunctionToolManifest `json:"function_tools,omitempty"`
	AllowedActions   []string               `json:"allowed_actions,omitempty"`
	AllowedProcesses []string               `json:"allowed_processes,omitempty"`
	AllowedRegions   []string               `json:"allowed_regions,omitempty"`
	RegionLock       json.RawMessage        `json:"region_lock,omitempty"`
	ModelRef         string                 `json:"model_ref,omitempty"`
	Sensitivity      string                 `json:"sensitivity"`
	SideEffects      string                 `json:"side_effects"`
}

type SkillLintLoopResult struct {
	RuleID string
	Passed bool
	Reason string
}

var modelRefPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+@[0-9]+\.[0-9]+\.[0-9]+#sha256:[0-9a-f]{64}$`)

func EffectiveBoundTools(mf Manifest) []string {
	if mf.ExecutionMode != anchorloop.ExecutionModeBoundedLoop {
		return append([]string(nil), mf.BoundTools...)
	}
	out := make([]string, 0, len(mf.FunctionTools))
	for _, ft := range mf.FunctionTools {
		out = append(out, ft.Name)
	}
	return out
}

func EvidenceTypes(mf Manifest) []string {
	if mf.ExecutionMode != anchorloop.ExecutionModeBoundedLoop {
		return nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, ft := range mf.FunctionTools {
		for _, et := range ft.EvidenceTypes {
			if !seen[et] {
				seen[et] = true
				out = append(out, et)
			}
		}
	}
	return out
}

func BoundsHint(f BoundsHintManifest) anchorloop.Bounds {
	return anchorloop.Bounds{
		MaxSteps: f.MaxSteps, MaxActions: f.MaxActions, MaxChars: f.MaxChars,
		MaxRetries: f.MaxRetries, TimeBudgetMs: f.TimeBudgetMs,
		StepTimeoutMs: f.StepTimeoutMs, TTLMs: f.TTLMs,
	}.WithDefaults()
}

func FunctionToolProtos(mf Manifest) []*pb.FunctionTool {
	if mf.ExecutionMode != anchorloop.ExecutionModeBoundedLoop {
		return nil
	}
	out := make([]*pb.FunctionTool, 0, len(mf.FunctionTools))
	for _, ft := range mf.FunctionTools {
		modelRef := ft.ModelRef
		if modelRef == "" {
			modelRef = mf.ModelRef
		}
		actions := ft.AllowedActions
		if len(actions) == 0 {
			actions = mf.AllowedActions
		}
		if len(actions) == 0 {
			actions = anchorloop.DefaultAllowedActions
		}
		out = append(out, &pb.FunctionTool{
			Name: ft.Name, Description: ft.Description, ParamsSchema: string(ft.ParamsSchema),
			ResultSchema: ft.ResultSchema, Postconditions: append([]string(nil), ft.Postconditions...),
			EvidenceTypes:  append([]string(nil), ft.EvidenceTypes...),
			AllowedActions: append([]string(nil), actions...), ModelRef: modelRef,
			BoundsHint: anchorloop.BoundsToProto(BoundsHint(ft.BoundsHint)),
		})
	}
	return out
}

func validFunctionToolName(name string) bool {
	if name == "" || len(name) > 96 || strings.HasPrefix(name, "desktop.") {
		return false
	}
	for i, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			continue
		}
		if i == 0 {
			return false
		}
		return false
	}
	return true
}

func ValidateSkillLoopManifest(mf Manifest, dir string) error {
	switch mf.ExecutionMode {
	case "", anchorloop.ExecutionModePerAction, anchorloop.ExecutionModeVerifyOnly:
		return nil
	case anchorloop.ExecutionModeBoundedLoop:
	default:
		return fmt.Errorf("execution_mode %q is invalid", mf.ExecutionMode)
	}
	if mf.Sensitivity != "S2" {
		return errors.New("bounded_tool_forbidden: bounded_loop skill sensitivity must be S2")
	}
	if strings.Contains(strings.ToLower(mf.SideEffects), "irreversible") || strings.Contains(mf.SideEffects, "不可逆") {
		return errors.New("bounded_tool_forbidden: irreversible side effects cannot use bounded_loop")
	}
	if len(mf.FunctionTools) == 0 {
		return errors.New("bounded_loop requires function_tools")
	}
	if mf.ModelRef != "" && !modelRefPattern.MatchString(mf.ModelRef) {
		return errors.New("model_ref must bind model version digest (name@semver#sha256:<64 hex>)")
	}
	if err := validateLoopDeclaredWildcards(mf); err != nil {
		return err
	}
	if err := validateInternalTools(mf); err != nil {
		return err
	}
	seen := map[string]bool{}
	for i, ft := range mf.FunctionTools {
		if err := validateFunctionTool(mf, ft); err != nil {
			return fmt.Errorf("function_tools[%d]: %w", i, err)
		}
		if seen[ft.Name] {
			return fmt.Errorf("duplicate function tool %q", ft.Name)
		}
		seen[ft.Name] = true
	}
	return validateModelRefBinding(mf, dir)
}

func containsWildcard(s string) bool {
	return strings.Contains(s, "*")
}

func validateLoopDeclaredWildcards(mf Manifest) error {
	lists := [][]string{mf.AllowedProcesses, mf.AllowedRegions, mf.InternalTools, mf.BoundTools}
	for _, list := range lists {
		for _, item := range list {
			if containsWildcard(item) {
				return fmt.Errorf("wildcard process/region target %q is forbidden", item)
			}
		}
	}
	if len(mf.RegionLock) > 0 && containsWildcard(string(mf.RegionLock)) {
		return errors.New("wildcard region_lock target is forbidden")
	}
	return nil
}

func skillVersionContentDigest(dir string) (string, error) {
	var files []*pb.FileDigest
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(dir, path)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		if rel == "manifest.json" {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("skill package entry %s is not a regular file", rel)
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		files = append(files, &pb.FileDigest{Path: rel, Sha256: sign.FileSHA256Hex(data), Size: int64(len(data))})
		return nil
	})
	if err != nil {
		return "", err
	}
	return sign.PackageDigest(files), nil
}

func validateModelRefBinding(mf Manifest, dir string) error {
	expected, err := skillVersionContentDigest(dir)
	if err != nil {
		return fmt.Errorf("skill version digest: %w", err)
	}
	refs := []string{}
	if mf.ModelRef != "" {
		refs = append(refs, mf.ModelRef)
	}
	for _, ft := range mf.FunctionTools {
		ref := ft.ModelRef
		if ref == "" {
			ref = mf.ModelRef
		}
		if ref != "" {
			refs = append(refs, ref)
		}
	}
	for _, ref := range refs {
		if !modelRefPattern.MatchString(ref) {
			return errors.New("model_ref must bind model version digest (name@semver#sha256:<64 hex>)")
		}
		idx := strings.LastIndex(ref, "#")
		got := ref[idx+1:]
		if !strings.EqualFold(got, expected) {
			return fmt.Errorf("model_ref digest does not match skill version package digest: got %s want %s", got, expected)
		}
	}
	return nil
}

func validateInternalTools(mf Manifest) error {
	if len(mf.InternalTools) == 0 {
		return errors.New("bounded_loop requires internal_tools")
	}
	bound := map[string]bool{}
	for _, b := range mf.BoundTools {
		bound[b] = true
	}
	for _, it := range mf.InternalTools {
		if !bound[it] {
			return fmt.Errorf("internal tool %q must be listed in bound_tools", it)
		}
	}
	return nil
}

func validateFunctionToolBasics(mf Manifest, ft FunctionToolManifest) error {
	if !validFunctionToolName(ft.Name) {
		return fmt.Errorf("invalid function tool name %q", ft.Name)
	}
	if strings.TrimSpace(ft.Description) == "" {
		return errors.New("function tool description is required")
	}
	if len(ft.Postconditions) == 0 {
		return errors.New("postconditions are required")
	}
	if len(ft.EvidenceTypes) == 0 {
		return errors.New("evidence_types are required")
	}
	modelRef := ft.ModelRef
	if modelRef == "" {
		modelRef = mf.ModelRef
	}
	if modelRef == "" || !modelRefPattern.MatchString(modelRef) {
		return errors.New("model_ref must bind model version digest")
	}
	actions := ft.AllowedActions
	if len(actions) == 0 {
		actions = mf.AllowedActions
	}
	if len(actions) > 0 {
		return validateLoopActions(actions)
	}
	return nil
}

func validateFunctionToolBounds(ft FunctionToolManifest) error {
	h := ft.BoundsHint
	if h.MaxSteps <= 0 || h.MaxActions <= 0 || h.MaxChars <= 0 ||
		h.MaxRetries <= 0 || h.TimeBudgetMs <= 0 || h.StepTimeoutMs <= 0 {
		return errors.New("bounds_hint numeric budgets are required")
	}
	if err := BoundsHint(h).ValidateWithinHard(); err != nil {
		return fmt.Errorf("bounds_hint exceeds anchor hard limits: %w", err)
	}
	return nil
}

var primitiveXYPattern = regexp.MustCompile(`(?i)(^|[^a-z0-9_])(x|y)([^a-z0-9_]|$)`)

var primitiveExposureTokens = []string{
	"desktop.", "mouse_click", "type_text", "key_press", "window_focus", "window_list", "process_list",
	"coord", "bbox", "script", "prompt", "tool_name", "command", "shell", "url", "坐标", "脚本", "提示词",
}

func containsPrimitiveExposure(text string) bool {
	if primitiveXYPattern.MatchString(text) {
		return true
	}
	lc := strings.ToLower(text)
	for _, tok := range primitiveExposureTokens {
		if strings.Contains(lc, tok) {
			return true
		}
	}
	return false
}

func validateFunctionalText(field, text string) error {
	if containsWildcard(text) {
		return fmt.Errorf("%s wildcard target is forbidden", field)
	}
	if containsPrimitiveExposure(text) {
		return fmt.Errorf("%s exposes primitive coordinate/script/prompt detail", field)
	}
	return nil
}

func validateResultSchema(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var parsed any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			return scanSchema(parsed, 0)
		}
	}
	return validateFunctionalText("result_schema", trimmed)
}

func validateFunctionTool(mf Manifest, ft FunctionToolManifest) error {
	if err := validateFunctionToolBasics(mf, ft); err != nil {
		return err
	}
	if err := validateFunctionalText("description", ft.Description); err != nil {
		return err
	}
	if err := validateResultSchema(ft.ResultSchema); err != nil {
		return err
	}
	if err := validateFunctionToolBounds(ft); err != nil {
		return err
	}
	return validateParamsSchema(ft.ParamsSchema)
}

func ValidateParamsSchema(raw json.RawMessage) error {
	return validateParamsSchema(raw)
}

func validateParamsSchema(raw json.RawMessage) error {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return errors.New("params_schema is required")
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		return errors.New("params_schema must be a JSON object")
	}
	if schema == nil || schema["type"] != "object" {
		return errors.New("params_schema must be an object schema")
	}
	return scanSchema(schema, 0)
}

var forbiddenSchemaKeys = map[string]bool{
	"x": true, "y": true, "coords": true, "coordinate": true, "script": true,
	"prompt": true, "tool_name": true, "command": true, "shell": true, "url": true,
}

func scanSchemaString(t string) error {
	if containsWildcard(t) {
		return errors.New("params_schema wildcard target is forbidden")
	}
	if containsPrimitiveExposure(t) {
		return errors.New("params_schema exposes primitive coordinate/script/prompt detail")
	}
	return nil
}

func scanSchemaMap(t map[string]any, depth int) error {
	for k, vv := range t {
		if containsWildcard(k) {
			return fmt.Errorf("params_schema wildcard target %q is forbidden", k)
		}
		if forbiddenSchemaKeys[strings.ToLower(k)] {
			return fmt.Errorf("params_schema exposes primitive field %q", k)
		}
		if strings.EqualFold(k, "pattern") || strings.EqualFold(k, "$ref") {
			return fmt.Errorf("params_schema field %q is forbidden", k)
		}
		if err := scanSchema(vv, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func scanSchemaList(t []any, depth int) error {
	for _, vv := range t {
		if err := scanSchema(vv, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func scanSchema(v any, depth int) error {
	if depth > 16 {
		return errors.New("params_schema nesting too deep")
	}
	switch t := v.(type) {
	case map[string]any:
		return scanSchemaMap(t, depth)
	case []any:
		return scanSchemaList(t, depth)
	case string:
		return scanSchemaString(t)
	}
	return nil
}

func validateLoopActions(actions []string) error {
	if len(actions) > len(anchorloop.DefaultAllowedActions) {
		return errors.New("execution_loop.allowed_actions has too many entries")
	}
	for _, a := range actions {
		if !anchorloop.ValidAction(a) {
			return fmt.Errorf("execution_loop.allowed_actions contains invalid action %q", a)
		}
	}
	return nil
}

func loopLintResult(ruleID string, passed bool, reason string) SkillLintLoopResult {
	if reason == "" {
		if passed {
			reason = "ok"
		} else {
			reason = "rejected"
		}
	}
	return SkillLintLoopResult{RuleID: ruleID, Passed: passed, Reason: reason}
}

func LintSkillLoopRules(dir string, rawManifest []byte) []SkillLintLoopResult {
	var mf Manifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		return loopLintAllFail("manifest.json parse error: " + err.Error())
	}
	if mf.ExecutionMode != anchorloop.ExecutionModeBoundedLoop {
		return loopLintNonBounded(mf, dir)
	}
	fullErr := ValidateSkillLoopManifest(mf, dir)
	out := []SkillLintLoopResult{
		loopLint21(mf),
		loopLint22(mf, fullErr),
		loopLint23(mf),
		loopLint24(mf),
		loopLint25(mf),
		loopLint26(mf, dir),
		loopLint27(mf),
		loopLint28(mf),
	}
	if fullErr != nil && allLoopLintPassed(out) {
		out[7] = loopLintResult("LINT-28", false, fullErr.Error())
	}
	return out
}

func loopLintAllFail(reason string) []SkillLintLoopResult {
	ids := []string{"LINT-21", "LINT-22", "LINT-23", "LINT-24", "LINT-25", "LINT-26", "LINT-27", "LINT-28"}
	out := make([]SkillLintLoopResult, 0, len(ids))
	for _, id := range ids {
		out = append(out, loopLintResult(id, false, reason))
	}
	return out
}

func loopLintNonBounded(mf Manifest, dir string) []SkillLintLoopResult {
	ids := []string{"LINT-21", "LINT-22", "LINT-23", "LINT-24", "LINT-25", "LINT-26", "LINT-27", "LINT-28"}
	err := ValidateSkillLoopManifest(mf, dir)
	if err == nil {
		out := make([]SkillLintLoopResult, 0, len(ids))
		for _, id := range ids {
			out = append(out, loopLintResult(id, true, "not bounded_loop; rule not applicable"))
		}
		return out
	}
	reason := err.Error()
	if strings.Contains(reason, "bounded_tool_forbidden") || strings.Contains(reason, "execution_mode") {
		out := make([]SkillLintLoopResult, 0, len(ids))
		for _, id := range ids {
			if id == "LINT-22" {
				out = append(out, loopLintResult(id, false, reason))
				continue
			}
			out = append(out, loopLintResult(id, true, "not bounded_loop; rule not applicable"))
		}
		return out
	}
	return loopLintAllFail(reason)
}

func allLoopLintPassed(results []SkillLintLoopResult) bool {
	for _, r := range results {
		if !r.Passed {
			return false
		}
	}
	return true
}

func probeFunctionToolForBasics(mf Manifest, ft FunctionToolManifest) FunctionToolManifest {
	probe := ft
	if !validFunctionToolName(probe.Name) {
		probe.Name = "probe.tool"
	}
	if strings.TrimSpace(probe.Description) == "" {
		probe.Description = "probe"
	}
	if probe.ModelRef == "" {
		probe.ModelRef = mf.ModelRef
	}
	if probe.ModelRef == "" || !modelRefPattern.MatchString(probe.ModelRef) {
		probe.ModelRef = "probe@1.0.0#sha256:" + strings.Repeat("0", 64)
	}
	probe.AllowedActions = nil
	return probe
}

func loopLint21(mf Manifest) SkillLintLoopResult {
	if len(mf.FunctionTools) == 0 {
		return loopLintResult("LINT-21", false, "bounded_loop requires function_tools with postconditions and evidence_types")
	}
	for i, ft := range mf.FunctionTools {
		probe := probeFunctionToolForBasics(mf, ft)
		err := validateFunctionToolBasics(mf, probe)
		if err != nil && (strings.Contains(err.Error(), "postconditions") || strings.Contains(err.Error(), "evidence_types")) {
			return loopLintResult("LINT-21", false, fmt.Sprintf("function_tools[%d]: %v", i, err))
		}
	}
	return loopLintResult("LINT-21", true, "function tools declare postconditions and evidence_types")
}

func loopLint22(mf Manifest, fullErr error) SkillLintLoopResult {
	if mf.Sensitivity != "S2" {
		return loopLintResult("LINT-22", false, "bounded_tool_forbidden: bounded_loop skill sensitivity must be S2")
	}
	side := strings.ToLower(mf.SideEffects)
	if strings.Contains(side, "irreversible") || strings.Contains(mf.SideEffects, "不可逆") {
		return loopLintResult("LINT-22", false, "bounded_tool_forbidden: irreversible side effects cannot use bounded_loop")
	}
	if fullErr != nil && (strings.Contains(fullErr.Error(), "bounded_tool_forbidden") || strings.Contains(fullErr.Error(), "execution_mode")) {
		return loopLintResult("LINT-22", false, fullErr.Error())
	}
	return loopLintResult("LINT-22", true, "bounded_loop is limited to S2 reversible writes")
}

func loopLint23(mf Manifest) SkillLintLoopResult {
	for i, ft := range mf.FunctionTools {
		if err := validateFunctionToolBounds(ft); err != nil {
			return loopLintResult("LINT-23", false, fmt.Sprintf("function_tools[%d]: %v", i, err))
		}
	}
	return loopLintResult("LINT-23", true, "bounds_hint present and within anchor hard limits")
}

func loopLint24(mf Manifest) SkillLintLoopResult {
	if err := validateLoopDeclaredWildcards(mf); err != nil {
		return loopLintResult("LINT-24", false, err.Error())
	}
	for i, ft := range mf.FunctionTools {
		if len(strings.TrimSpace(string(ft.ParamsSchema))) == 0 {
			continue
		}
		if err := validateParamsSchema(ft.ParamsSchema); err != nil && strings.Contains(err.Error(), "wildcard") {
			return loopLintResult("LINT-24", false, fmt.Sprintf("function_tools[%d] params_schema: %v", i, err))
		}
	}
	return loopLintResult("LINT-24", true, "no wildcard process/region targets")
}

func loopLint25(mf Manifest) SkillLintLoopResult {
	for i, ft := range mf.FunctionTools {
		if err := validateFunctionalText("description", ft.Description); err != nil {
			return loopLintResult("LINT-25", false, fmt.Sprintf("function_tools[%d]: %v", i, err))
		}
		if err := validateResultSchema(ft.ResultSchema); err != nil {
			if strings.Contains(err.Error(), "wildcard") {
				continue
			}
			return loopLintResult("LINT-25", false, fmt.Sprintf("function_tools[%d]: %v", i, err))
		}
		if err := validateParamsSchema(ft.ParamsSchema); err != nil && !strings.Contains(err.Error(), "wildcard") {
			if strings.Contains(err.Error(), "primitive") || strings.Contains(err.Error(), "exposes") || strings.Contains(err.Error(), "forbidden") {
				return loopLintResult("LINT-25", false, fmt.Sprintf("function_tools[%d] params_schema: %v", i, err))
			}
		}
	}
	return loopLintResult("LINT-25", true, "function surface does not expose primitive coordinates/scripts/prompts")
}

func loopLint26(mf Manifest, dir string) SkillLintLoopResult {
	if err := validateModelRefBinding(mf, dir); err != nil {
		return loopLintResult("LINT-26", false, err.Error())
	}
	for i, ft := range mf.FunctionTools {
		probe := probeFunctionToolForBasics(mf, ft)
		probe.Postconditions = []string{"probe"}
		probe.EvidenceTypes = []string{"probe"}
		probe.ModelRef = ft.ModelRef
		if probe.ModelRef == "" {
			probe.ModelRef = mf.ModelRef
		}
		err := validateFunctionToolBasics(mf, probe)
		if err != nil && strings.Contains(err.Error(), "model_ref") {
			return loopLintResult("LINT-26", false, fmt.Sprintf("function_tools[%d]: %v", i, err))
		}
	}
	return loopLintResult("LINT-26", true, "model_ref binds skill version digest")
}

func loopLint27(mf Manifest) SkillLintLoopResult {
	if len(mf.FunctionTools) == 0 {
		return loopLintResult("LINT-27", false, "bounded_loop requires function_tools")
	}
	if err := validateInternalTools(mf); err != nil {
		return loopLintResult("LINT-27", false, err.Error())
	}
	seen := map[string]bool{}
	for i, ft := range mf.FunctionTools {
		if !validFunctionToolName(ft.Name) {
			return loopLintResult("LINT-27", false, fmt.Sprintf("function_tools[%d]: invalid function tool name %q", i, ft.Name))
		}
		if strings.TrimSpace(ft.Description) == "" {
			return loopLintResult("LINT-27", false, fmt.Sprintf("function_tools[%d]: function tool description is required", i))
		}
		if seen[ft.Name] {
			return loopLintResult("LINT-27", false, fmt.Sprintf("duplicate function tool %q", ft.Name))
		}
		seen[ft.Name] = true
	}
	return loopLintResult("LINT-27", true, "function_tools and internal_tools bindings are complete")
}

func loopLint28(mf Manifest) SkillLintLoopResult {
	for i, ft := range mf.FunctionTools {
		err := validateParamsSchema(ft.ParamsSchema)
		if err != nil && !strings.Contains(err.Error(), "wildcard") && !strings.Contains(err.Error(), "primitive") &&
			!strings.Contains(err.Error(), "exposes") && !strings.Contains(err.Error(), "forbidden") {
			return loopLintResult("LINT-28", false, fmt.Sprintf("function_tools[%d] params_schema: %v", i, err))
		}
		actions := ft.AllowedActions
		if len(actions) == 0 {
			actions = mf.AllowedActions
		}
		if len(actions) > 0 {
			if err := validateLoopActions(actions); err != nil {
				return loopLintResult("LINT-28", false, fmt.Sprintf("function_tools[%d]: %v", i, err))
			}
		}
	}
	return loopLintResult("LINT-28", true, "params_schema and allowed_actions are valid")
}
