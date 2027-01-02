package touchpoint

import "agentos/anchor/loopcheck"

type SkillLintLoopResult = loopcheck.SkillLintLoopResult

func LintSkillLoopRules(dir string, rawManifest []byte) []SkillLintLoopResult {
	return loopcheck.LintSkillLoopRules(dir, rawManifest)
}
