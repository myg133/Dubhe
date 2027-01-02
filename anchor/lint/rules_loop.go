package lint

import (
	"os"
	"path/filepath"

	"agentos/anchor/loopcheck"
)

func loopRuleOutcome(ctx *evalCtx, p *pkg, ruleID string) RuleOutcome {
	raw, err := os.ReadFile(filepath.Join(p.Dir, "manifest.json"))
	if err != nil {
		return failOutcome("manifest.json unreadable: "+err.Error(), p.relPath(ctx, "manifest.json"), 0, "fix manifest.json")
	}
	results := loopcheck.LintSkillLoopRules(p.Dir, raw)
	for _, r := range results {
		if r.RuleID != ruleID {
			continue
		}
		if r.Passed {
			return okOutcome(r.Reason)
		}
		return failOutcome(r.Reason, p.relPath(ctx, "manifest.json"), 0, "fix bounded_loop execution contract")
	}
	return failOutcome("loop lint result missing for "+ruleID, p.relPath(ctx, "manifest.json"), 0, "internal linter error")
}

func rule21(ctx *evalCtx, p *pkg) RuleOutcome { return loopRuleOutcome(ctx, p, "LINT-21") }
func rule22(ctx *evalCtx, p *pkg) RuleOutcome { return loopRuleOutcome(ctx, p, "LINT-22") }
func rule23(ctx *evalCtx, p *pkg) RuleOutcome { return loopRuleOutcome(ctx, p, "LINT-23") }
func rule24(ctx *evalCtx, p *pkg) RuleOutcome { return loopRuleOutcome(ctx, p, "LINT-24") }
func rule25(ctx *evalCtx, p *pkg) RuleOutcome { return loopRuleOutcome(ctx, p, "LINT-25") }
func rule26(ctx *evalCtx, p *pkg) RuleOutcome { return loopRuleOutcome(ctx, p, "LINT-26") }
func rule27(ctx *evalCtx, p *pkg) RuleOutcome { return loopRuleOutcome(ctx, p, "LINT-27") }
func rule28(ctx *evalCtx, p *pkg) RuleOutcome { return loopRuleOutcome(ctx, p, "LINT-28") }
