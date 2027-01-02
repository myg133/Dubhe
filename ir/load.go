package ir

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type CredentialResolver func(ctx context.Context, connection, name string) (string, error)

type Options struct {
	HostAllowlist       []string
	AllowedPaths        []string
	TimeoutMs           int
	MaxSteps            int
	MaxResponseBytes    int
	MaxOutputBytes      int
	DefaultTimeoutMs    int
	SkipExecutableCheck bool
}

type Tool struct {
	Name             string
	Kind             string
	Description      string
	InputSchema      string
	Sensitivity      string
	SideEffect       string
	Permissions      []string
	Idempotent       bool
	Rollback         string
	CompensationTool string
	ToolVersion      string
	Tags             []string
	TimeoutMs        int

	inputSchema map[string]any
	workflow    *workflowExec
	cli         *cliExec
}

type Package struct {
	Dir       string
	Decl      *Declaration
	Spec      *ApiSpec
	CLI       *CliSpec
	Workflows map[string]*Workflow
	Tools     []*Tool
}

type httpExec struct {
	baseURL     *url.URL
	hostLists   [][]string
	timeoutMs   int
	maxResponse int
	credential  *CredentialDeclaration
	client      *http.Client
}

type workflowExec struct {
	workflow     *Workflow
	endpoints    map[string]Endpoint
	maxSteps     int
	timeBudgetMs int64
	bounded      bool
	http         *httpExec
}

type cliExec struct {
	tool          *CliTool
	executable    string
	sha256        string
	cwd           string
	envAllowlist  []string
	timeoutMs     int
	maxOutput     int
	redact        []*regexp.Regexp
	credentialEnv *CredentialEnvDeclaration
}

func LoadPackage(dir string, rawDecl []byte, opts Options) (*Package, error) {
	decl, err := ParseDeclaration(rawDecl)
	if err != nil {
		return nil, err
	}
	if decl == nil {
		return nil, newError("files", "ir declaration is required")
	}
	if err := validateOptions(opts); err != nil {
		return nil, err
	}
	specPath := decl.APISpec
	if specPath == "" {
		specPath = DefaultAPISpecPath
	}
	specData, err := readSpecFile(dir, specPath, "", "files")
	if err != nil {
		return nil, err
	}
	spec, err := parseAPISpec(specData)
	if err != nil {
		return nil, err
	}
	cliSpec, err := loadCLISpec(dir, decl)
	if err != nil {
		return nil, err
	}
	userWorkflows, err := loadUserWorkflows(dir, decl)
	if err != nil {
		return nil, err
	}
	allWorkflows, err := buildWorkflowMap(spec, userWorkflows)
	if err != nil {
		return nil, err
	}
	maxSteps := resolveLimit(DefaultMaxSteps, decl.MaxSteps, opts.MaxSteps)
	if maxSteps > MaxStepsHardLimit {
		return nil, newError("workflow", "max_steps exceeds hard limit")
	}
	if err := validateWorkflowMap(allWorkflows, spec, maxSteps); err != nil {
		return nil, err
	}
	tools, err := buildTools(dir, decl, spec, cliSpec, allWorkflows, opts, maxSteps)
	if err != nil {
		return nil, err
	}
	return &Package{Dir: dir, Decl: decl, Spec: spec, CLI: cliSpec, Workflows: allWorkflows, Tools: tools}, nil
}

func validateOptions(opts Options) error {
	if opts.TimeoutMs < 0 || opts.TimeoutMs > MaxTimeoutMs {
		return newError("files", "ir timeout limit out of range")
	}
	if opts.MaxSteps < 0 || opts.MaxSteps > MaxStepsHardLimit {
		return newError("workflow", "ir max_steps out of range")
	}
	if opts.MaxResponseBytes < 0 || opts.MaxResponseBytes > MaxResponseHard {
		return newError("host", "ir max_response_bytes out of range")
	}
	if opts.MaxOutputBytes < 0 || opts.MaxOutputBytes > MaxOutputHard {
		return newError("cli", "ir max_output_bytes out of range")
	}
	if opts.DefaultTimeoutMs < 0 || opts.DefaultTimeoutMs > MaxTimeoutMs {
		return newError("files", "ir default timeout out of range")
	}
	if err := validateHostAllowlist(opts.HostAllowlist); err != nil {
		return err
	}
	if err := validateAllowedPathList(opts.AllowedPaths); err != nil {
		return err
	}
	return nil
}

func loadCLISpec(dir string, decl *Declaration) (*CliSpec, error) {
	explicit := decl.CLISpec != ""
	path := decl.CLISpec
	if path == "" {
		path = DefaultCLISpecPath
	}
	target, err := resolveWithinDir(dir, path, "")
	if err != nil {
		if !explicit && os.IsNotExist(err) {
			return nil, nil
		}
		if !explicit {
			if _, statErr := os.Stat(filepath.Join(dir, filepath.FromSlash(path))); os.IsNotExist(statErr) {
				return nil, nil
			}
		}
		return nil, newError("cli", "cli_spec %s: %v", path, err)
	}
	data, err := readExactFile(target, path, "cli")
	if err != nil {
		return nil, err
	}
	var spec CliSpec
	if err := decodeStrictJSON(data, &spec, "cli", "cli.json"); err != nil {
		return nil, err
	}
	if err := validateCLISpecSpec(&spec); err != nil {
		return nil, err
	}
	return &spec, nil
}

func readExactFile(target, display, category string) ([]byte, error) {
	info, err := os.Stat(target)
	if err != nil {
		return nil, newError(category, "%s: %v", display, err)
	}
	if info.Size() > MaxSpecFileBytes {
		return nil, newError(category, "%s exceeds 4 MiB", display)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return nil, newError(category, "%s: %v", display, err)
	}
	return data, nil
}

func loadUserWorkflows(dir string, decl *Declaration) (map[string]*Workflow, error) {
	files, err := workflowFileList(dir, decl)
	if err != nil {
		return nil, err
	}
	out := map[string]*Workflow{}
	for _, rel := range files {
		data, rerr := readSpecFile(dir, rel, "", "workflow")
		if rerr != nil {
			return nil, rerr
		}
		wf, perr := parseWorkflowYAML(data)
		if perr != nil {
			return nil, newError("workflow", "%s: %v", rel, perr)
		}
		if _, dup := out[wf.Name]; dup {
			return nil, newError("workflow", "duplicate workflow name %q", wf.Name)
		}
		out[wf.Name] = wf
	}
	return out, nil
}

func workflowFileList(dir string, decl *Declaration) ([]string, error) {
	if len(decl.Workflows) > 0 {
		return explicitWorkflowFiles(decl.Workflows)
	}
	return discoverWorkflowFiles(dir)
}

func explicitWorkflowFiles(paths []string) ([]string, error) {
	if len(paths) > MaxWorkflowFiles {
		return nil, newError("workflow", "too many workflow files")
	}
	out := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, p := range paths {
		clean := strings.TrimSpace(p)
		if !isYAMLName(clean) {
			return nil, newError("workflow", "workflow %q must be .yaml or .yml", p)
		}
		if seen[clean] {
			return nil, newError("workflow", "duplicate workflow file %q", p)
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out, nil
}

func discoverWorkflowFiles(dir string) ([]string, error) {
	wd := filepath.Join(dir, DefaultWorkflowsDir)
	info, err := os.Lstat(wd)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, newError("workflow", "workflows dir: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, newError("workflow", "workflows entry must be a directory")
	}
	entries, err := os.ReadDir(wd)
	if err != nil {
		return nil, newError("workflow", "read workflows dir: %v", err)
	}
	out := []string{}
	for _, ent := range entries {
		if !ent.IsDir() && isYAMLName(ent.Name()) {
			out = append(out, DefaultWorkflowsDir+"/"+ent.Name())
		}
	}
	sort.Strings(out)
	if len(out) > MaxWorkflowFiles {
		return nil, newError("workflow", "too many workflow files")
	}
	return out, nil
}

func isYAMLName(name string) bool {
	low := strings.ToLower(name)
	return strings.HasSuffix(low, ".yaml") || strings.HasSuffix(low, ".yml")
}

func validateWorkflowMap(all map[string]*Workflow, spec *ApiSpec, maxSteps int) error {
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return newError("workflow", "no workflows available")
	}
	for _, name := range names {
		if err := validateWorkflow(all[name], spec, maxSteps); err != nil {
			return err
		}
	}
	return nil
}

func buildTools(dir string, decl *Declaration, spec *ApiSpec, cliSpec *CliSpec, workflows map[string]*Workflow, opts Options, maxSteps int) ([]*Tool, error) {
	out := make([]*Tool, 0, len(decl.Tools))
	for i := range decl.Tools {
		td := &decl.Tools[i]
		var tool *Tool
		var err error
		if td.Kind == "workflow" {
			tool, err = buildWorkflowTool(dir, decl, td, spec, workflows, opts, maxSteps)
		} else {
			tool, err = buildCLITool(dir, decl, td, cliSpec, opts)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, tool)
	}
	return out, nil
}

func buildWorkflowTool(dir string, decl *Declaration, td *ToolDeclaration, spec *ApiSpec, workflows map[string]*Workflow, opts Options, maxSteps int) (*Tool, error) {
	wf, ok := workflows[td.Target]
	if !ok {
		return nil, newError("tools", "ir tool %q target workflow %q not found", td.Name, td.Target)
	}
	if err := ValidateWorkflowToolContract(td, wf, spec); err != nil {
		return nil, newError("workflow", "%v", err)
	}
	httpCfg, err := buildHTTPExec(decl, td, spec, opts)
	if err != nil {
		return nil, err
	}
	limit := maxSteps
	timeBudget := int64(0)
	bounded := false
	if td.Workflow != nil {
		if td.Workflow.MaxSteps > 0 && td.Workflow.MaxSteps < limit {
			limit = td.Workflow.MaxSteps
		}
		timeBudget = td.Workflow.TimeBudgetMs
		bounded = td.Workflow.BoundedExecution
	}
	if len(wf.Steps) > limit {
		return nil, newError("workflow", "ir tool %q workflow steps %d exceed max_steps %d", td.Name, len(wf.Steps), limit)
	}
	timeoutMs, err := resolveWorkflowTimeout(td, decl, opts, httpCfg, timeBudget)
	if err != nil {
		return nil, err
	}
	httpCfg.timeoutMs = timeoutMs
	schema, schemaRaw, err := workflowInputSchema(wf)
	if err != nil {
		return nil, err
	}
	desc := td.Description
	if desc == "" {
		desc = wf.Description
	}
	if desc == "" {
		desc = wf.Name
	}
	return &Tool{
		Name: td.Name, Kind: "workflow", Description: desc, InputSchema: schemaRaw,
		Sensitivity: td.Sensitivity, SideEffect: td.SideEffect, Permissions: append([]string(nil), td.Permissions...),
		Idempotent: boolPtrValue(td.Idempotent), Rollback: td.Rollback, CompensationTool: td.CompensationTool,
		ToolVersion: td.ToolVersion, Tags: append([]string(nil), td.Tags...), TimeoutMs: timeoutMs,
		inputSchema: schema,
		workflow:    &workflowExec{workflow: wf, endpoints: spec.Endpoints, maxSteps: limit, timeBudgetMs: timeBudget, bounded: bounded, http: httpCfg},
	}, nil
}

func resolveWorkflowTimeout(td *ToolDeclaration, decl *Declaration, opts Options, httpCfg *httpExec, timeBudget int64) (int, error) {
	if timeBudget > MaxTimeoutMs {
		return 0, newError("workflow", "ir tool %q time_budget_ms out of range", td.Name)
	}
	return effectiveTimeout(opts.TimeoutMs, int(timeBudget), td.TimeoutMs, httpTimeout(td), decl.TimeoutMs, opts.TimeoutMs, opts.DefaultTimeoutMs)
}

func httpTimeout(td *ToolDeclaration) int {
	if td.HTTP != nil {
		return td.HTTP.TimeoutMs
	}
	return 0
}

func effectiveTimeout(capMs int, values ...int) (int, error) {
	selected := 0
	for _, v := range values {
		if v > 0 {
			selected = v
			break
		}
	}
	if selected == 0 {
		selected = DefaultTimeoutMs
	}
	if capMs > 0 && selected > capMs {
		selected = capMs
	}
	if selected > MaxTimeoutMs {
		return 0, newError("files", "timeout_ms exceeds hard limit")
	}
	return selected, nil
}

func buildHTTPExec(decl *Declaration, td *ToolDeclaration, spec *ApiSpec, opts Options) (*httpExec, error) {
	baseRaw, toolHosts, maxResp, cred := httpDeclarationValues(td, decl, spec)
	declHosts := decl.HostAllowlist
	if len(declHosts) == 0 && len(toolHosts) == 0 {
		return nil, newError("host", "ir tool %q requires host_allowlist", td.Name)
	}
	if err := validateHostAllowlist(toolHosts); err != nil {
		return nil, err
	}
	if baseRaw == "" {
		return nil, newError("host", "ir tool %q requires base_url", td.Name)
	}
	baseURL, err := parseBaseURL(baseRaw)
	if err != nil {
		return nil, newError("host", "ir tool %q base_url: %v", td.Name, err)
	}
	lists := [][]string{declHosts, toolHosts, opts.HostAllowlist}
	if err := checkHostLists(baseURL.Hostname(), lists...); err != nil {
		return nil, newError("host", "ir tool %q base_url: %v", td.Name, err)
	}
	maxBytes := resolveLimit(DefaultMaxResponse, maxResp, decl.MaxResponseBytes, opts.MaxResponseBytes)
	if maxBytes > MaxResponseHard {
		return nil, newError("host", "ir tool %q max_response_bytes exceeds hard limit", td.Name)
	}
	if cred != nil {
		if err := validateCredentialDeclaration(cred); err != nil {
			return nil, newError("host", "ir tool %q credential: %v", td.Name, err)
		}
	}
	return &httpExec{
		baseURL: baseURL, hostLists: lists, maxResponse: maxBytes, credential: cred,
		client: newHTTPClient(),
	}, nil
}

func httpDeclarationValues(td *ToolDeclaration, decl *Declaration, spec *ApiSpec) (string, []string, int, *CredentialDeclaration) {
	baseRaw := decl.BaseURL
	if baseRaw == "" {
		baseRaw = spec.BaseURL
	}
	var toolHosts []string
	maxResp := 0
	var cred *CredentialDeclaration
	if td.HTTP != nil {
		if td.HTTP.BaseURL != "" {
			baseRaw = td.HTTP.BaseURL
		}
		toolHosts = td.HTTP.HostAllowlist
		maxResp = td.HTTP.MaxResponseBytes
		cred = td.HTTP.Credential
	}
	return baseRaw, toolHosts, maxResp, cred
}

func buildCLITool(dir string, decl *Declaration, td *ToolDeclaration, cliSpec *CliSpec, opts Options) (*Tool, error) {
	if cliSpec == nil {
		return nil, newError("cli", "ir tool %q target cli tool %q requires cli spec", td.Name, td.Target)
	}
	cliTool := findCLITool(cliSpec, td.Target)
	if cliTool == nil {
		return nil, newError("cli", "ir tool %q target cli tool %q not found", td.Name, td.Target)
	}
	exec, err := compileCLIExec(dir, decl, td, cliTool, opts)
	if err != nil {
		return nil, err
	}
	schema, schemaRaw, err := cliInputSchema(cliTool)
	if err != nil {
		return nil, newError("cli", "ir tool %q: %v", td.Name, err)
	}
	desc := td.Description
	if desc == "" {
		desc = cliTool.Description
	}
	if desc == "" {
		desc = "CLI tool " + cliTool.Name
	}
	return &Tool{
		Name: td.Name, Kind: "cli", Description: desc, InputSchema: schemaRaw,
		Sensitivity: td.Sensitivity, SideEffect: td.SideEffect, Permissions: append([]string(nil), td.Permissions...),
		Idempotent: boolPtrValue(td.Idempotent), Rollback: td.Rollback, CompensationTool: td.CompensationTool,
		ToolVersion: td.ToolVersion, Tags: append([]string(nil), td.Tags...), TimeoutMs: exec.timeoutMs,
		inputSchema: schema, cli: exec,
	}, nil
}

func findCLITool(spec *CliSpec, name string) *CliTool {
	for i := range spec.Tools {
		if spec.Tools[i].Name == name {
			return &spec.Tools[i]
		}
	}
	return nil
}

func compileCLIExec(dir string, decl *Declaration, td *ToolDeclaration, cliTool *CliTool, opts Options) (*cliExec, error) {
	c := td.CLI
	if c == nil {
		return nil, newError("cli", "ir tool %q missing cli declaration", td.Name)
	}
	execPath := c.Executable
	if execPath == "" {
		execPath = cliTool.Command
	}
	resolved, err := resolveExecutable(execPath, decl, td, opts)
	if err != nil {
		return nil, err
	}
	if !opts.SkipExecutableCheck {
		if err := verifyExecutableHash(resolved, c.SHA256); err != nil {
			return nil, newError("cli", "ir tool %q executable: %v", td.Name, err)
		}
	}
	cwd, err := resolveCLICwd(dir, c.Cwd, opts.SkipExecutableCheck)
	if err != nil {
		return nil, newError("cli", "ir tool %q cwd: %v", td.Name, err)
	}
	redact, err := compileRedactions(c.RedactPatterns)
	if err != nil {
		return nil, newError("cli", "ir tool %q redact pattern: %v", td.Name, err)
	}
	timeoutMs, err := effectiveTimeout(opts.TimeoutMs, c.TimeoutMs, td.TimeoutMs, decl.TimeoutMs, opts.TimeoutMs, opts.DefaultTimeoutMs)
	if err != nil {
		return nil, err
	}
	maxOut := resolveLimit(DefaultMaxOutput, c.MaxOutputBytes, decl.MaxOutputBytes, opts.MaxOutputBytes)
	if maxOut > MaxOutputHard {
		return nil, newError("cli", "ir tool %q max_output_bytes exceeds hard limit", td.Name)
	}
	return &cliExec{
		tool: cliTool, executable: resolved, sha256: normalizeSHA256(c.SHA256), cwd: cwd,
		envAllowlist: append([]string(nil), c.EnvAllowlist...), timeoutMs: timeoutMs,
		maxOutput: maxOut, redact: redact, credentialEnv: c.CredentialEnv,
	}, nil
}

func resolveExecutable(execPath string, decl *Declaration, td *ToolDeclaration, opts Options) (string, error) {
	if err := validateAbsPath(execPath); err != nil {
		return "", newError("cli", "ir tool %q executable: %v", td.Name, err)
	}
	clean := filepath.Clean(execPath)
	if isForbiddenExecutable(filepath.Base(clean)) {
		return "", newError("cli", "ir tool %q executable is forbidden interpreter/wrapper", td.Name)
	}
	resolved := clean
	if !opts.SkipExecutableCheck {
		info, err := os.Stat(clean)
		if err != nil || !info.Mode().IsRegular() {
			return "", newError("cli", "ir tool %q executable not a regular file", td.Name)
		}
		resolved, err = filepath.EvalSymlinks(clean)
		if err != nil {
			return "", newError("cli", "ir tool %q executable resolve: %v", td.Name, err)
		}
	}
	lists := [][]string{decl.AllowedPaths, td.CLI.AllowedPaths, opts.AllowedPaths}
	if err := requireAllowedPaths(td.Name, resolved, lists...); err != nil {
		return "", err
	}
	if isForbiddenExecutable(filepath.Base(resolved)) {
		return "", newError("cli", "ir tool %q executable is forbidden interpreter/wrapper", td.Name)
	}
	return resolved, nil
}

func requireAllowedPaths(toolName, exe string, lists ...[]string) error {
	anyList := false
	for _, list := range lists {
		if len(list) == 0 {
			continue
		}
		anyList = true
		if !pathAllowedByList(exe, list) {
			return newError("cli", "ir tool %q executable not in allowed_paths", toolName)
		}
	}
	if !anyList {
		return newError("cli", "ir tool %q requires allowed_paths", toolName)
	}
	return nil
}

func pathAllowedByList(abs string, list []string) bool {
	for _, entry := range list {
		entryClean := filepath.Clean(entry)
		if abs == entryClean || pathWithin(entryClean, abs) {
			return true
		}
		if resolvedEntry, err := filepath.EvalSymlinks(entryClean); err == nil {
			if abs == resolvedEntry || pathWithin(resolvedEntry, abs) {
				return true
			}
		}
	}
	return false
}

func pathWithin(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

var forbiddenExecutables = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ash": true, "fish": true, "csh": true,
	"tcsh": true, "ksh": true, "busybox": true, "python": true, "python2": true, "python3": true,
	"perl": true, "ruby": true, "node": true, "nodejs": true, "deno": true, "bun": true,
	"php": true, "lua": true, "java": true, "cmd": true, "powershell": true, "pwsh": true,
	"wscript": true, "cscript": true, "mshta": true, "rundll32": true, "regsvr32": true,
	"sudo": true, "su": true, "doas": true, "pkexec": true, "env": true, "xargs": true,
	"find": true, "awk": true, "sed": true, "make": true, "tclsh": true, "expect": true,
}

func isForbiddenExecutable(name string) bool {
	low := strings.ToLower(name)
	low = strings.TrimSuffix(low, ".exe")
	return forbiddenExecutables[low]
}

func verifyExecutableHash(path, want string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != normalizeSHA256(want) {
		return fmt.Errorf("sha256 mismatch")
	}
	return nil
}

func resolveCLICwd(pkgDir, cwd string, skipCheck bool) (string, error) {
	if cwd == "" {
		abs, err := filepath.Abs(pkgDir)
		if err != nil {
			return "", err
		}
		return abs, nil
	}
	if err := validateAbsPath(cwd); err != nil {
		return "", err
	}
	if !skipCheck {
		info, err := os.Stat(cwd)
		if err != nil || !info.IsDir() {
			return "", fmt.Errorf("cwd is not a directory")
		}
	}
	return filepath.Clean(cwd), nil
}

func compileRedactions(patterns []string) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		if p == "" || len(p) > 256 {
			return nil, fmt.Errorf("invalid pattern")
		}
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, err
		}
		out = append(out, re)
	}
	return out, nil
}

func resolveLimit(defaultVal int, values ...int) int {
	limit := 0
	for _, v := range values {
		if v <= 0 {
			continue
		}
		if limit == 0 || v < limit {
			limit = v
		}
	}
	if limit == 0 {
		return defaultVal
	}
	return limit
}

func workflowInputSchema(wf *Workflow) (map[string]any, string, error) {
	props := map[string]any{}
	required := []string{}
	for _, in := range wf.Inputs {
		prop := map[string]any{"type": schemaTypeToMCP(in.Type)}
		if in.Description != "" {
			prop["description"] = in.Description
		}
		props[in.Name] = prop
		if in.Default == nil {
			required = append(required, in.Name)
		}
	}
	schema := map[string]any{"type": "object", "properties": props, "required": required}
	raw, err := json.Marshal(schema)
	if err != nil {
		return nil, "", newError("files", "encode workflow input schema: %v", err)
	}
	return schema, string(raw), nil
}

func cliInputSchema(tool *CliTool) (map[string]any, string, error) {
	props := map[string]any{}
	required := []string{}
	for i := range tool.Args {
		arg := &tool.Args[i]
		prop, err := cliArgSchema(arg)
		if err != nil {
			return nil, "", err
		}
		props[arg.Name] = prop
		if arg.Required {
			required = append(required, arg.Name)
		}
	}
	schema := map[string]any{"type": "object", "properties": props, "required": required}
	raw, err := json.Marshal(schema)
	if err != nil {
		return nil, "", newError("cli", "encode cli input schema: %v", err)
	}
	return schema, string(raw), nil
}

func cliArgSchema(arg *CliArg) (map[string]any, error) {
	prop := map[string]any{}
	if len(arg.Schema.JSONSchema) > 0 {
		var raw map[string]any
		if err := json.Unmarshal(arg.Schema.JSONSchema, &raw); err != nil {
			return nil, fmt.Errorf("arg %q schema invalid", arg.Name)
		}
		for k, v := range raw {
			prop[k] = v
		}
	}
	if _, ok := prop["type"]; !ok {
		if t := schemaTypeToMCP(arg.Schema.Name); t != "" {
			prop["type"] = t
		}
	}
	desc := arg.Description
	if arg.Flag != "" {
		desc += "（参数形式：" + arg.Flag
		if arg.Shorthand != "" {
			desc += " / " + arg.Shorthand
		}
		desc += "）"
	} else if arg.Position != nil {
		desc += fmt.Sprintf("（位置参数 #%d）", *arg.Position)
	}
	if desc != "" {
		prop["description"] = desc
	}
	return prop, nil
}

func checkHostLists(host string, lists ...[]string) error {
	low := strings.ToLower(host)
	for _, list := range lists {
		if len(list) == 0 {
			continue
		}
		found := false
		for _, h := range list {
			if strings.EqualFold(h, low) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("host %q not in allowlist", low)
		}
	}
	return nil
}
