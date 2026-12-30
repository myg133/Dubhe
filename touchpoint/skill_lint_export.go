package touchpoint

import (
	"encoding/json"
	"fmt"
	"strings"

	"agentos/shared/anchorloop"
)

type SkillLintLoopResult struct {
	RuleID string
	Passed bool
	Reason string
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
	var mf SkillManifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		return loopLintAllFail("manifest.json parse error: " + err.Error())
	}
	if mf.ExecutionMode != anchorloop.ExecutionModeBoundedLoop {
		return loopLintNonBounded(mf, dir)
	}
	fullErr := validateSkillLoopManifest(mf, dir)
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

func loopLintNonBounded(mf SkillManifest, dir string) []SkillLintLoopResult {
	ids := []string{"LINT-21", "LINT-22", "LINT-23", "LINT-24", "LINT-25", "LINT-26", "LINT-27", "LINT-28"}
	err := validateSkillLoopManifest(mf, dir)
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

func probeFunctionToolForBasics(mf SkillManifest, ft FunctionToolManifest) FunctionToolManifest {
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

func loopLint21(mf SkillManifest) SkillLintLoopResult {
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

func loopLint22(mf SkillManifest, fullErr error) SkillLintLoopResult {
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

func loopLint23(mf SkillManifest) SkillLintLoopResult {
	for i, ft := range mf.FunctionTools {
		if err := validateFunctionToolBounds(ft); err != nil {
			return loopLintResult("LINT-23", false, fmt.Sprintf("function_tools[%d]: %v", i, err))
		}
	}
	return loopLintResult("LINT-23", true, "bounds_hint present and within anchor hard limits")
}

func loopLint24(mf SkillManifest) SkillLintLoopResult {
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

func loopLint25(mf SkillManifest) SkillLintLoopResult {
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

func loopLint26(mf SkillManifest, dir string) SkillLintLoopResult {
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

func loopLint27(mf SkillManifest) SkillLintLoopResult {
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

func loopLint28(mf SkillManifest) SkillLintLoopResult {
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
