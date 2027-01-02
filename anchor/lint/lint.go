package lint

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var ruleDefs = []ruleDef{
	{ID: "LINT-01", Name: "manifest required fields", Level: "error", Check: rule01},
	{ID: "LINT-02", Name: "layout and semver", Level: "error", Check: rule02},
	{ID: "LINT-03", Name: "tool binding", Level: "error", Check: rule03},
	{ID: "LINT-04", Name: "mcp server binding", Level: "error", Check: rule04},
	{ID: "LINT-05", Name: "procedure binding and variables", Level: "error", Check: rule05},
	{ID: "LINT-06", Name: "procedure structure", Level: "error", Check: rule06},
	{ID: "LINT-07", Name: "least privilege permissions", Level: "error", Check: rule07},
	{ID: "LINT-08", Name: "sensitivity fail-closed", Level: "error", Check: rule08},
	{ID: "LINT-09", Name: "write rollback and idempotency", Level: "error", Check: rule09},
	{ID: "LINT-10", Name: "explicit confirmation", Level: "error", Check: rule10},
	{ID: "LINT-11", Name: "SKILL.md readability and zero secrets", Level: "error", Check: rule11},
	{ID: "LINT-12", Name: "package integrity and bounds", Level: "error", Check: rule12},
	{ID: "LINT-13", Name: "credential scan", Level: "error", Check: rule13},
	{ID: "LINT-14", Name: "metadata and triggers consistency", Level: "warning", Check: rule14},
	{ID: "LINT-15", Name: "wasm sandbox boundary", Level: "error", Check: rule15},
	{ID: "LINT-16", Name: "side_effect semantics", Level: "error", Check: rule16},
	{ID: "LINT-17", Name: "shadow mode compatibility", Level: "warning", Check: rule17},
	{ID: "LINT-18", Name: "desktop territory checks", Level: "error", Check: rule18},
	{ID: "LINT-19", Name: "template variable type safety", Level: "error", Check: rule19},
	{ID: "LINT-20", Name: "lint report provenance", Level: "warning", Check: rule20},
	{ID: "LINT-21", Name: "function tool postconditions and evidence", Level: "error", Check: rule21},
	{ID: "LINT-22", Name: "bounded_loop S3/irreversible ban", Level: "error", Check: rule22},
	{ID: "LINT-23", Name: "bounded_loop budgets", Level: "error", Check: rule23},
	{ID: "LINT-24", Name: "bounded_loop wildcard ban", Level: "error", Check: rule24},
	{ID: "LINT-25", Name: "function surface no primitive exposure", Level: "error", Check: rule25},
	{ID: "LINT-26", Name: "model_ref digest binding", Level: "error", Check: rule26},
	{ID: "LINT-27", Name: "function/internal tool declarations", Level: "error", Check: rule27},
	{ID: "LINT-28", Name: "params schema and allowed actions", Level: "error", Check: rule28},
	{ID: "LINT-29", Name: "step result references", Level: "error", Check: rule29},
	{ID: "LINT-30", Name: "IR declaration and files", Level: "error", Check: rule30},
	{ID: "LINT-31", Name: "IR tool mapping and contracts", Level: "error", Check: rule31},
	{ID: "LINT-32", Name: "IR HTTP host allowlist", Level: "error", Check: rule32},
	{ID: "LINT-33", Name: "IR CLI executable declaration", Level: "error", Check: rule33},
	{ID: "LINT-34", Name: "IR workflow budget and bounded execution", Level: "error", Check: rule34},
}

func Lint(target string, opts Options) (*Report, error) {
	dirs, err := discoverDirs(target)
	if err != nil {
		return nil, err
	}
	absTarget, _ := filepath.Abs(target)
	baseDir := absTarget
	if info, statErr := os.Stat(absTarget); statErr == nil && !info.IsDir() {
		baseDir = filepath.Dir(absTarget)
	}
	cfg, cfgPath := loadConfig(opts.ConfigPath, baseDir)
	ctx := &evalCtx{Opts: opts, Config: cfg, displayBase: displayBaseFor(target)}
	rep := &Report{
		LinterVersion: LinterVersion,
		RulesDigest:   rulesDigest(ruleDefs),
		Strict:        opts.Strict,
		Target:        filepath.ToSlash(target),
		WithDesktop:   opts.WithDesktop,
		AnchorConfig:  cfgPath,
	}
	for _, dir := range dirs {
		p := loadPackage(dir)
		pr := lintPackage(ctx, p)
		rep.Packages = append(rep.Packages, pr)
		rep.Errors += pr.Errors
		rep.Warnings += pr.Warnings
	}
	rep.Passed = rep.Errors == 0
	rep.ReportDigest = reportDigest(*rep)
	return rep, nil
}

func lintPackage(ctx *evalCtx, p *pkg) PackageReport {
	rel := p.displayRel(ctx)
	pr := PackageReport{
		Target:        rel,
		SkillID:       p.Manifest.SkillID,
		Version:       p.Manifest.Version,
		PackageDigest: p.Digest,
		Passed:        true,
	}
	for _, def := range ruleDefs {
		outcome := def.Check(ctx, p)
		result := RuleResult{RuleID: def.ID, Name: def.Name, Level: def.Level}
		if outcome.Passed {
			result.Status = "pass"
			result.Message = outcome.Message
			result.File = outcome.File
			result.Line = outcome.Line
			pr.Results = append(pr.Results, result)
			continue
		}
		result.File = outcome.File
		if result.File == "" {
			result.File = rel
		}
		result.Line = outcome.Line
		result.Message = outcome.Message
		result.FixHint = outcome.FixHint
		if def.Level == "warning" && !ctx.Opts.Strict {
			result.Status = "warn"
			pr.Warnings++
		} else {
			result.Status = "reject"
			pr.Errors++
		}
		pr.Results = append(pr.Results, result)
	}
	pr.Passed = pr.Errors == 0
	return pr
}

func WriteText(w io.Writer, rep *Report) {
	for _, pr := range rep.Packages {
		for _, r := range pr.Results {
			prefix := r.File
			if prefix == "" {
				prefix = pr.Target
			}
			label := r.Status
			if r.Status == "reject" {
				label = "reject"
			}
			if r.Message == "" {
				continue
			}
			fmt.Fprintf(w, "%s:%s %s: %s\n", prefix, r.RuleID, label, r.Message)
		}
	}
	fmt.Fprintf(w, "%d error(s), %d warning(s); linter_version=%s rules_digest=%s lint_report_digest=%s\n",
		rep.Errors, rep.Warnings, rep.LinterVersion, rep.RulesDigest, rep.ReportDigest)
}

func packageSummary(rep *Report) string {
	names := make([]string, 0, len(rep.Packages))
	for _, p := range rep.Packages {
		names = append(names, p.Target)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
