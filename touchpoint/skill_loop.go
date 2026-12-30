package touchpoint

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"agentos/shared/anchorloop"
	pb "agentos/var/gen/proto/touchpoint/v1"
)

func effectiveBoundTools(mf SkillManifest) []string {
	if mf.ExecutionMode != anchorloop.ExecutionModeBoundedLoop {
		return append([]string(nil), mf.BoundTools...)
	}
	out := make([]string, 0, len(mf.FunctionTools))
	for _, ft := range mf.FunctionTools {
		out = append(out, ft.Name)
	}
	return out
}

func evidenceTypes(mf SkillManifest) []string {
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

func boundsHint(f BoundsHintManifest) anchorloop.Bounds {
	return anchorloop.Bounds{
		MaxSteps: f.MaxSteps, MaxActions: f.MaxActions, MaxChars: f.MaxChars,
		MaxRetries: f.MaxRetries, TimeBudgetMs: f.TimeBudgetMs,
		StepTimeoutMs: f.StepTimeoutMs, TTLMs: f.TTLMs,
	}.WithDefaults()
}

func functionToolProtos(mf SkillManifest) []*pb.FunctionTool {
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
			BoundsHint: anchorloop.BoundsToProto(boundsHint(ft.BoundsHint)),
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

func validateSkillLoopManifest(mf SkillManifest) error {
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
	return nil
}

func validateInternalTools(mf SkillManifest) error {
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

func validateFunctionToolBasics(mf SkillManifest, ft FunctionToolManifest) error {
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
	if err := boundsHint(h).ValidateWithinHard(); err != nil {
		return fmt.Errorf("bounds_hint exceeds anchor hard limits: %w", err)
	}
	return nil
}

func validateFunctionTool(mf SkillManifest, ft FunctionToolManifest) error {
	if err := validateFunctionToolBasics(mf, ft); err != nil {
		return err
	}
	if err := validateFunctionToolBounds(ft); err != nil {
		return err
	}
	return validateParamsSchema(ft.ParamsSchema)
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
	if strings.TrimSpace(t) == "*" {
		return errors.New("params_schema wildcard target is forbidden")
	}
	if strings.Contains(t, "*") && strings.Contains(strings.ToLower(t), "window") {
		return errors.New("params_schema wildcard target is forbidden")
	}
	return nil
}

func scanSchemaMap(t map[string]any, depth int) error {
	for k, vv := range t {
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
