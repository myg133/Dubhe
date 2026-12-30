package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func TestExistingSkillPackagesPassLint(t *testing.T) {
	root := repoRoot(t)
	targets := []string{
		filepath.Join(root, "skills"),
		filepath.Join(root, "deploy", "simcloud", "skills"),
		filepath.Join(root, "deploy", "win10-anchor", "skills"),
		filepath.Join(root, "demo", "skills"),
	}
	for _, target := range targets {
		rep, err := Lint(target, Options{})
		if err != nil {
			t.Fatalf("lint %s: %v", target, err)
		}
		for _, pr := range rep.Packages {
			if !pr.Passed || pr.Errors > 0 {
				for _, r := range pr.Results {
					if r.Status == "reject" {
						t.Errorf("%s %s %s: %s", pr.Target, r.RuleID, r.Status, r.Message)
					}
				}
				t.Fatalf("%s rejected in %s", target, pr.Target)
			}
		}
		if !rep.Passed {
			t.Fatalf("%s failed", target)
		}
	}
}

func TestExistingSkillPackagesReportAllRules(t *testing.T) {
	root := repoRoot(t)
	rep, err := Lint(filepath.Join(root, "deploy", "simcloud", "skills"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Packages) != 3 {
		t.Fatalf("expected 3 simcloud packages, got %d", len(rep.Packages))
	}
	for _, pr := range rep.Packages {
		if len(pr.Results) != len(ruleDefs) {
			t.Fatalf("package %s reported %d rules, want %d", pr.Target, len(pr.Results), len(ruleDefs))
		}
		seen := map[string]bool{}
		for _, r := range pr.Results {
			if seen[r.RuleID] {
				t.Fatalf("duplicate rule %s", r.RuleID)
			}
			seen[r.RuleID] = true
			if r.Status == "pass" && strings.TrimSpace(r.Message) == "" {
				t.Fatalf("rule %s pass without reason", r.RuleID)
			}
		}
	}
}
