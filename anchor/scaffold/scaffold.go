package scaffold

import (
	"bytes"
	"context"
	"fmt"
	"go/format"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"agentos/anchor/lint"
	"agentos/touchpoint"
)

var anchorIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,63}$`)
var tokenNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)
var modulePattern = regexp.MustCompile(`^[A-Za-z0-9._~/-]+$`)

func ValidateOptions(opts *Options) (TemplateSpec, *ExitError) {
	if opts.Template == "" {
		return TemplateSpec{}, &ExitError{Code: 2, Message: "--template is required"}
	}
	tmpl, ok := FindTemplate(opts.Template)
	if !ok {
		return TemplateSpec{}, &ExitError{Code: 2, Message: "unknown template " + opts.Template}
	}
	if opts.Kind == "" {
		opts.Kind = tmpl.Kind
	}
	if opts.Kind != tmpl.Kind {
		return TemplateSpec{}, &ExitError{Code: 2, Message: fmt.Sprintf("--kind %s does not match template %s (kind %s)", opts.Kind, tmpl.ID, tmpl.Kind)}
	}
	if !anchorIDPattern.MatchString(opts.ID) {
		return TemplateSpec{}, &ExitError{Code: 2, Message: "--id must match ^[a-z][a-z0-9_-]{1,63}$"}
	}
	if !tokenNamePattern.MatchString(opts.System) {
		return TemplateSpec{}, &ExitError{Code: 2, Message: "--system must match ^[a-z][a-z0-9_-]{1,31}$"}
	}
	if !tokenNamePattern.MatchString(opts.Dept) {
		return TemplateSpec{}, &ExitError{Code: 2, Message: "--dept must match ^[a-z][a-z0-9_-]{1,31}$"}
	}
	if strings.TrimSpace(opts.Out) == "" {
		return TemplateSpec{}, &ExitError{Code: 2, Message: "--out is required"}
	}
	if opts.Module != "" && !modulePattern.MatchString(opts.Module) {
		return TemplateSpec{}, &ExitError{Code: 2, Message: "--module contains invalid characters"}
	}
	if terr := validateTemplateOptions(opts, tmpl); terr != nil {
		return TemplateSpec{}, terr
	}
	return tmpl, nil
}

func validateTemplateOptions(opts *Options, tmpl TemplateSpec) *ExitError {
	if tmpl.ID == "openapi" && strings.TrimSpace(opts.Spec) == "" {
		return &ExitError{Code: 2, Message: "openapi template requires --spec <file>"}
	}
	if strings.TrimSpace(opts.SQLTemplates) != "" && tmpl.ID != "sql" {
		return &ExitError{Code: 2, Message: "--sql-templates only applies to the sql template"}
	}
	if strings.TrimSpace(opts.CLICommands) != "" && tmpl.ID != "cli" {
		return &ExitError{Code: 2, Message: "--cli-commands only applies to the cli template"}
	}
	if opts.AggregateByTag && tmpl.ID != "openapi" {
		return &ExitError{Code: 2, Message: "--aggregate-by-tag only applies to the openapi template"}
	}
	if opts.ResponseWhitelist && tmpl.ID != "openapi" {
		return &ExitError{Code: 2, Message: "--response-whitelist only applies to the openapi template"}
	}
	if opts.WithDesktopInput && tmpl.ID != "ui" {
		return &ExitError{Code: 2, Message: "--with-desktop-input only applies to the ui template"}
	}
	if opts.WithDesktopInput && !opts.Shadow {
		return &ExitError{Code: 2, Message: "--with-desktop-input requires --shadow (read-only shadow stage first)"}
	}
	return nil
}

func portPairFree(port int) bool {
	for _, p := range []int{port, port + 1} {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err != nil {
			return false
		}
		_ = ln.Close()
	}
	return true
}

func choosePort(requested int) (int, *ExitError) {
	if requested != 0 {
		if requested < 1024 || requested > 65000 {
			return 0, &ExitError{Code: 2, Message: "--port must be within 1024..65000"}
		}
		if !portPairFree(requested) {
			return 0, &ExitError{Code: 4, Message: fmt.Sprintf("port %d or health port %d is already in use", requested, requested+1)}
		}
		return requested, nil
	}
	for p := 18090; p <= 65000; p += 2 {
		if portPairFree(p) {
			return p, nil
		}
	}
	return 0, &ExitError{Code: 4, Message: "no free loopback port pair found"}
}

func dirNonEmpty(path string) bool {
	entries, err := os.ReadDir(path)
	if err != nil {
		return false
	}
	return len(entries) > 0
}

func hasSensitiveTargetFiles(path string) bool {
	found := false
	_ = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		base := strings.ToLower(d.Name())
		if base == "credentials.env" || strings.HasSuffix(base, ".key") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func buildFiles(p *plan) (map[string][]byte, *ExitError) {
	files := map[string][]byte{}
	meta := generatedMetaGo(p)
	toolsGen, err := generatedToolsGenGo(p)
	if err != nil {
		return nil, &ExitError{Code: 4, Message: "generate tools_gen.go: " + err.Error()}
	}
	backendSrc := generatedBackendGo(p)
	toolsSrc := generatedToolsGo
	if p.opts.ResponseWhitelist {
		whitelistBackend, werr := generatedResponseWhitelistBackendGo(p)
		if werr != nil {
			return nil, &ExitError{Code: 4, Message: "generate response whitelist backend: " + werr.Error()}
		}
		whitelistTools, terr := generatedResponseWhitelistToolsGo()
		if terr != nil {
			return nil, &ExitError{Code: 4, Message: "generate response whitelist tools: " + terr.Error()}
		}
		backendSrc = whitelistBackend
		toolsSrc = whitelistTools
	}
	mainSrc := generatedMainGo(p)
	if p.tmpl.ID == "ui" {
		mainSrc = generatedUIMainGo(p)
	}
	goFiles := map[string]string{
		"cmd/" + p.opts.ID + "-mcp/main.go": mainSrc,
		"internal/anchor/meta_gen.go":       meta,
		"internal/anchor/tools_gen.go":      toolsGen,
		"internal/anchor/tools.go":          toolsSrc,
		"internal/anchor/policy.go":         generatedPolicyGo,
		"internal/anchor/backend.go":        backendSrc,
		"internal/anchor/server.go":         generatedServerGo,
		"internal/anchor/server_test.go":    generatedServerTestGo,
		"internal/anchor/audit.go":          restoreGeneratedSource(generatedAuditFor(p)),
		"internal/anchor/audit_test.go":     restoreGeneratedSource(generatedAuditTestGo),
	}
	if p.opts.ResponseWhitelist {
		goFiles["internal/anchor/response_whitelist_test.go"] = generatedResponseWhitelistTestGo
	}
	if p.tmpl.ID == "sql" {
		goFiles["internal/anchor/sql_exec.go"] = restoreGeneratedSource(generatedSQLExecGo)
		goFiles["internal/anchor/sql_exec_test.go"] = restoreGeneratedSource(generatedSQLExecTestGo)
		goFiles["internal/anchor/sql_glue.go"] = sqlGlueTemplate
		goFiles["internal/anchor/exec_proc.go"] = restoreGeneratedSource(generatedExecProcessGo)
		goFiles["internal/anchor/cli_proc_windows.go"] = restoreGeneratedSource(generatedCLIProcWindowsGo)
		goFiles["internal/anchor/cli_proc_linux.go"] = restoreGeneratedSource(generatedCLIProcLinuxGo)
		goFiles["internal/anchor/cli_proc_darwin.go"] = restoreGeneratedSource(generatedCLIProcDarwinGo)
	}
	if p.tmpl.ID == "cli" {
		goFiles["internal/anchor/cli_exec.go"] = restoreGeneratedSource(generatedCLIExecGo)
		goFiles["internal/anchor/cli_exec_test.go"] = restoreGeneratedSource(generatedCLIExecTestGo)
		goFiles["internal/anchor/cli_glue.go"] = cliGlueTemplate
		goFiles["internal/anchor/exec_proc.go"] = restoreGeneratedSource(generatedExecProcessGo)
		goFiles["internal/anchor/cli_proc_windows.go"] = restoreGeneratedSource(generatedCLIProcWindowsGo)
		goFiles["internal/anchor/cli_proc_linux.go"] = restoreGeneratedSource(generatedCLIProcLinuxGo)
		goFiles["internal/anchor/cli_proc_darwin.go"] = restoreGeneratedSource(generatedCLIProcDarwinGo)
	}
	if p.tmpl.ID == "ui" {
		for name, src := range uiDesktopFileTemplates(p) {
			goFiles[name] = src
		}
	}
	for name, src := range goFiles {
		formatted, ferr := format.Source([]byte(src))
		if ferr != nil {
			return nil, &ExitError{Code: 4, Message: fmt.Sprintf("format %s: %v", name, ferr)}
		}
		files[name] = formatted
	}
	if err := addSkillFiles(files, p); err != nil {
		return nil, &ExitError{Code: 4, Message: "generate skills: " + err.Error()}
	}
	addExecManifestFiles(files, p)
	if err := addDeployFiles(files, p); err != nil {
		return nil, &ExitError{Code: 4, Message: "generate deploy files: " + err.Error()}
	}
	return files, nil
}

func runCommand(dir, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOMAXPROCS=2")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	text := out.String()
	if len(text) > 4000 {
		text = text[len(text)-4000:]
	}
	if err != nil {
		return text, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return text, nil
}

func selfCheckConfigs(dir string) error {
	for _, rel := range []string{"deploy/touchpoint.json", "deploy/touchpoint.single-process.example.json"} {
		if _, err := touchpoint.Load(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
	}
	return nil
}

func selfCheck(p *plan, dir string) (string, *ExitError) {
	if out, err := runCommand(dir, "go", "build", "./..."); err != nil {
		return "", &ExitError{Code: 5, Message: "self-check go build failed: " + err.Error() + "\n" + out}
	}
	if out, err := runCommand(dir, "go", "test", "./..."); err != nil {
		return "", &ExitError{Code: 5, Message: "self-check go test failed: " + err.Error() + "\n" + out}
	}
	cfgPath := filepath.Join(dir, "deploy", "touchpoint.json")
	if err := selfCheckConfigs(dir); err != nil {
		return "", &ExitError{Code: 5, Message: "self-check touchpoint config invalid: " + err.Error()}
	}
	passedBaseline := 0
	for _, d := range p.baseline {
		skillDir := filepath.Join(dir, "skills", d.SkillID, d.Version)
		rep, err := lint.Lint(skillDir, lint.Options{ConfigPath: cfgPath, WithDesktop: p.tmpl.ID == "ui"})
		if err != nil {
			return "", &ExitError{Code: 5, Message: "self-check baseline lint error: " + err.Error()}
		}
		if !rep.Passed {
			var reasons []string
			for _, pr := range rep.Packages {
				for _, r := range pr.Results {
					if r.Status == "reject" {
						reasons = append(reasons, r.RuleID+": "+r.Message)
					}
				}
			}
			return "", &ExitError{Code: 5, Message: "self-check baseline skill rejected: " + strings.Join(reasons, "; ")}
		}
		passedBaseline++
	}
	return fmt.Sprintf("go build ./... ok; go test ./... ok; touchpoint config load ok; baseline lint ok (%d/%d)", passedBaseline, len(p.baseline)), nil
}

func dryResult(p *plan, files map[string][]byte, warnings []string) *Result {
	names := sortedKeys(files)
	return &Result{
		OK: true, AnchorID: p.opts.ID, Template: p.tmpl.ID,
		Dir: filepath.Join(p.opts.Out, p.opts.ID), Files: names,
		Port: p.port, HealthPort: p.healthPort, Warnings: warnings,
		SelfCheck: "dry-run", DraftSkills: len(p.drafts),
	}
}

func sortedKeys(files map[string][]byte) []string {
	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func writeStaging(files map[string][]byte, staging string, p *plan) *ExitError {
	for _, name := range sortedKeys(files) {
		target := filepath.Join(staging, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return &ExitError{Code: 4, Message: "create dir for " + name + ": " + err.Error()}
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(name, ".sh") {
			mode = 0o755
		}
		if err := os.WriteFile(target, files[name], mode); err != nil {
			return &ExitError{Code: 4, Message: "write " + name + ": " + err.Error()}
		}
	}
	_ = p
	return nil
}

func swapIntoPlace(outAbs, id, target, staging string, force bool) *ExitError {
	backup := ""
	if _, err := os.Stat(target); err == nil {
		if dirNonEmpty(target) {
			if !force {
				return &ExitError{Code: 3, Message: "target directory is not empty; pass --force to overwrite"}
			}
			backup = filepath.Join(outAbs, fmt.Sprintf(".%s.backup-%d", id, time.Now().UnixNano()))
			if err := os.Rename(target, backup); err != nil {
				return &ExitError{Code: 4, Message: "backup existing target: " + err.Error()}
			}
		} else if err := os.Remove(target); err != nil {
			return &ExitError{Code: 4, Message: "remove empty target: " + err.Error()}
		}
	}
	if err := os.Rename(staging, target); err != nil {
		if backup != "" {
			_ = os.Rename(backup, target)
		}
		return &ExitError{Code: 4, Message: "finalize target directory: " + err.Error()}
	}
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	return nil
}

func dryRunResult(p *plan, target string, files map[string][]byte) *Result {
	warnings := append([]string(nil), p.warnings...)
	if dirNonEmpty(target) && !p.opts.Force {
		warnings = append(warnings, "target directory is not empty and --force is not set")
	}
	if hasSensitiveTargetFiles(target) {
		warnings = append(warnings, "target contains credentials.env or *.key; --force will refuse to overwrite")
	}
	return dryResult(p, files, warnings)
}

func writeAnchor(p *plan, outAbs, target string, files map[string][]byte) (*Result, *ExitError) {
	opts := p.opts
	if dirNonEmpty(target) && !opts.Force {
		return nil, &ExitError{Code: 3, Message: "target directory is not empty; pass --force to overwrite"}
	}
	if opts.Force && hasSensitiveTargetFiles(target) {
		return nil, &ExitError{Code: 3, Message: "refusing to overwrite existing credentials.env or *.key in target"}
	}
	if err := os.MkdirAll(outAbs, 0o755); err != nil {
		return nil, &ExitError{Code: 4, Message: "create --out directory: " + err.Error()}
	}
	staging, err := os.MkdirTemp(outAbs, "."+opts.ID+".staging-")
	if err != nil {
		return nil, &ExitError{Code: 4, Message: "create staging directory: " + err.Error()}
	}
	moved := false
	defer func() {
		if !moved {
			_ = os.RemoveAll(staging)
		}
	}()
	if werr := writeStaging(files, staging, p); werr != nil {
		return nil, werr
	}
	selfMsg, serr := selfCheck(p, staging)
	if serr != nil {
		return nil, serr
	}
	if err := swapIntoPlace(outAbs, opts.ID, target, staging, opts.Force); err != nil {
		return nil, err
	}
	moved = true
	return &Result{
		OK: true, AnchorID: opts.ID, Template: p.tmpl.ID, Dir: target,
		Files: sortedKeys(files), Port: p.port, HealthPort: p.healthPort,
		Warnings: append([]string(nil), p.warnings...), SelfCheck: selfMsg, DraftSkills: len(p.drafts),
	}, nil
}

func New(opts Options) (*Result, *ExitError) {
	tmpl, verr := ValidateOptions(&opts)
	if verr != nil {
		return nil, verr
	}
	port, perr := choosePort(opts.Port)
	if perr != nil {
		return nil, perr
	}
	p, berr := buildPlan(opts, tmpl, port, port+1)
	if berr != nil {
		return nil, berr
	}
	p.drafts = normalizeDraftSkillIDs(p.drafts)
	files, ferr := buildFiles(p)
	if ferr != nil {
		return nil, ferr
	}
	outAbs, err := filepath.Abs(opts.Out)
	if err != nil {
		return nil, &ExitError{Code: 2, Message: "invalid --out: " + err.Error()}
	}
	target := filepath.Join(outAbs, opts.ID)
	if opts.DryRun {
		return dryRunResult(p, target, files), nil
	}
	return writeAnchor(p, outAbs, target, files)
}
