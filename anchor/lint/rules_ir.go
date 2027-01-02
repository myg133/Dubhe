package lint

import (
	"bytes"
	"fmt"

	"agentos/ir"
)

func pkgHasIR(p *pkg) bool {
	if p == nil {
		return false
	}
	trimmed := bytes.TrimSpace(p.Manifest.IR)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func irRuleOutcome(ctx *evalCtx, p *pkg, ruleID, category string, extra func(*evalCtx, *pkg, *ir.Package) *RuleOutcome) RuleOutcome {
	if out := manifestParseErrOutcome(p, ctx); !out.Passed {
		return out
	}
	if !pkgHasIR(p) {
		return okOutcome("not applicable: no ir block")
	}
	pkg, err := ir.LoadPackage(p.Dir, p.Manifest.IR, ir.Options{SkipExecutableCheck: true})
	if err != nil {
		cat := ir.ErrorCategory(err)
		if cat == category || (ruleID == "LINT-30" && cat == "") {
			return failOutcome(err.Error(), p.relPath(ctx, "manifest.json"), 0, "fix ir declaration and package files")
		}
		return okOutcome("deferred: ir validation blocked by " + cat + " rule")
	}
	if extra != nil {
		if failed := extra(ctx, p, pkg); failed != nil {
			return *failed
		}
	}
	return okOutcome("ir rules satisfied for " + ruleID)
}

func rule30(ctx *evalCtx, p *pkg) RuleOutcome {
	return irRuleOutcome(ctx, p, "LINT-30", "files", nil)
}

func rule31(ctx *evalCtx, p *pkg) RuleOutcome {
	return irRuleOutcome(ctx, p, "LINT-31", "tools", checkIRToolMapping)
}

func checkIRToolMapping(ctx *evalCtx, p *pkg, pkg *ir.Package) *RuleOutcome {
	declared := map[string]bool{}
	for _, t := range pkg.Decl.Tools {
		declared[t.Name] = true
		if failed := checkIRSkillContract(ctx, p, &t); failed != nil {
			return failed
		}
	}
	bound := map[string]bool{}
	for _, b := range p.Manifest.BoundTools {
		bound[b] = true
		if !declared[b] {
			out := failOutcome(fmt.Sprintf("bound tool %q is not declared in ir tools", b), p.relPath(ctx, "manifest.json"), 0, "declare the tool in the ir block or remove it from bound_tools")
			return &out
		}
	}
	for name := range declared {
		if !bound[name] {
			out := failOutcome(fmt.Sprintf("ir tool %q is not listed in bound_tools", name), p.relPath(ctx, "manifest.json"), 0, "bind every exposed ir tool in bound_tools")
			return &out
		}
	}
	return nil
}

func checkIRSkillContract(ctx *evalCtx, p *pkg, t *ir.ToolDeclaration) *RuleOutcome {
	skillSens, ok := sensitivityRank(p.Manifest.Sensitivity)
	if !ok {
		skillSens = 0
	}
	if ir.SensitivityStrength(t.Sensitivity) > skillSens {
		out := failOutcome(fmt.Sprintf("skill sensitivity %s is below ir tool %q sensitivity %s", p.Manifest.Sensitivity, t.Name, t.Sensitivity), p.relPath(ctx, "manifest.json"), 0, "raise skill sensitivity to the max bound ir tool sensitivity")
		return &out
	}
	declared := declaredSideEffect(p)
	if declared != "" && ir.SideEffectStrength(t.SideEffect) > ir.SideEffectStrength(declared) {
		out := failOutcome(fmt.Sprintf("skill side_effects %s is below ir tool %q side_effect %s", declared, t.Name, t.SideEffect), p.relPath(ctx, "manifest.json"), 0, "raise skill side_effects or split the skill")
		return &out
	}
	return nil
}

func rule32(ctx *evalCtx, p *pkg) RuleOutcome {
	return irRuleOutcome(ctx, p, "LINT-32", "host", nil)
}

func rule33(ctx *evalCtx, p *pkg) RuleOutcome {
	return irRuleOutcome(ctx, p, "LINT-33", "cli", nil)
}

func rule34(ctx *evalCtx, p *pkg) RuleOutcome {
	return irRuleOutcome(ctx, p, "LINT-34", "workflow", checkIRWorkflowContracts)
}

func checkIRWorkflowContracts(ctx *evalCtx, p *pkg, pkg *ir.Package) *RuleOutcome {
	for _, t := range pkg.Decl.Tools {
		if t.Kind != "workflow" {
			continue
		}
		if failed := checkIRWorkflowTool(ctx, p, pkg, &t); failed != nil {
			return failed
		}
	}
	return nil
}

func checkIRWorkflowTool(ctx *evalCtx, p *pkg, pkg *ir.Package, t *ir.ToolDeclaration) *RuleOutcome {
	wf, ok := pkg.Workflows[t.Target]
	if !ok {
		out := failOutcome(fmt.Sprintf("workflow tool %q target %q not found", t.Name, t.Target), p.relPath(ctx, "manifest.json"), 0, "fix ir tool target")
		return &out
	}
	if err := ir.ValidateWorkflowToolContract(t, wf, pkg.Spec); err != nil {
		out := failOutcome(err.Error(), p.relPath(ctx, "manifest.json"), 0, "raise tool side_effect/sensitivity to workflow step maximum")
		return &out
	}
	return nil
}
