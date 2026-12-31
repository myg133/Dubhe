package lint

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

const LinterVersion = "anchor-lint/1.0.0"

type RuleResult struct {
	RuleID  string `json:"rule_id"`
	Name    string `json:"name"`
	Level   string `json:"level"`
	Status  string `json:"status"`
	Message string `json:"message"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	FixHint string `json:"fix_hint,omitempty"`
}

type PackageReport struct {
	Target        string       `json:"target"`
	SkillID       string       `json:"skill_id,omitempty"`
	Version       string       `json:"version,omitempty"`
	PackageDigest string       `json:"package_digest,omitempty"`
	Passed        bool         `json:"passed"`
	Errors        int          `json:"errors"`
	Warnings      int          `json:"warnings"`
	Results       []RuleResult `json:"results"`
}

type Report struct {
	LinterVersion string          `json:"linter_version"`
	RulesDigest   string          `json:"rules_digest"`
	Strict        bool            `json:"strict"`
	Passed        bool            `json:"passed"`
	Errors        int             `json:"errors"`
	Warnings      int             `json:"warnings"`
	ReportDigest  string          `json:"lint_report_digest"`
	Packages      []PackageReport `json:"packages"`
	Target        string          `json:"target"`
	WithDesktop   bool            `json:"with_desktop,omitempty"`
	AnchorConfig  string          `json:"anchor_config,omitempty"`
}

type Options struct {
	Strict      bool
	WithDesktop bool
	ConfigPath  string
	DigestStore string
}

type ruleDef struct {
	ID    string
	Name  string
	Level string
	Check func(*evalCtx, *pkg) RuleOutcome
}

type RuleOutcome struct {
	Passed  bool
	Message string
	File    string
	Line    int
	FixHint string
}

func okOutcome(message string) RuleOutcome {
	return RuleOutcome{Passed: true, Message: message}
}

func failOutcome(message, file string, line int, hint string) RuleOutcome {
	return RuleOutcome{Passed: false, Message: message, File: file, Line: line, FixHint: hint}
}

func rulesDigest(defs []ruleDef) string {
	parts := make([]string, 0, len(defs))
	for _, d := range defs {
		parts = append(parts, d.ID+":"+d.Name+":"+d.Level)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func ComputeReportDigest(rep Report) string {
	return reportDigest(rep)
}

func reportDigest(rep Report) string {
	cp := rep
	cp.ReportDigest = ""
	raw, err := json.Marshal(cp)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}
