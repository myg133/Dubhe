package ir

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"
)

const (
	DefaultAPISpecPath  = ".x-cli/ir.json"
	DefaultCLISpecPath  = ".x-cli/cli.json"
	DefaultWorkflowsDir = "workflows"
	DefaultMaxSteps     = 32
	MaxStepsHardLimit   = 32
	MaxTimeoutMs        = 120000
	DefaultTimeoutMs    = 5000
	DefaultMaxResponse  = 4 << 20
	MaxResponseHard     = 16 << 20
	DefaultMaxOutput    = 1 << 20
	MaxOutputHard       = 4 << 20
	MaxSpecFileBytes    = 4 << 20
	MaxEndpoints        = 200
	MaxWorkflowFiles    = 64
	MaxCLITools         = 100
	MaxSchemaDepth      = 16
	MaxPathParams       = 64
)

type CredentialDeclaration struct {
	Connection string `json:"connection"`
	Name       string `json:"name"`
	Header     string `json:"header"`
	Prefix     string `json:"prefix,omitempty"`
}

type CredentialEnvDeclaration struct {
	Connection string `json:"connection"`
	Name       string `json:"name"`
	Env        string `json:"env"`
}

type HTTPDeclaration struct {
	BaseURL          string                 `json:"base_url,omitempty"`
	HostAllowlist    []string               `json:"host_allowlist,omitempty"`
	TimeoutMs        int                    `json:"timeout_ms,omitempty"`
	MaxResponseBytes int                    `json:"max_response_bytes,omitempty"`
	Credential       *CredentialDeclaration `json:"credential,omitempty"`
}

type CLIDeclaration struct {
	Executable     string                    `json:"executable,omitempty"`
	SHA256         string                    `json:"sha256"`
	AllowedPaths   []string                  `json:"allowed_paths,omitempty"`
	Cwd            string                    `json:"cwd,omitempty"`
	EnvAllowlist   []string                  `json:"env_allowlist,omitempty"`
	TimeoutMs      int                       `json:"timeout_ms,omitempty"`
	MaxOutputBytes int                       `json:"max_output_bytes,omitempty"`
	RedactPatterns []string                  `json:"redact_patterns,omitempty"`
	CredentialEnv  *CredentialEnvDeclaration `json:"credential_env,omitempty"`
}

type WorkflowDeclaration struct {
	MaxSteps         int   `json:"max_steps,omitempty"`
	TimeBudgetMs     int64 `json:"time_budget_ms,omitempty"`
	BoundedExecution bool  `json:"bounded_execution,omitempty"`
}

type ToolDeclaration struct {
	Name                 string               `json:"name"`
	Kind                 string               `json:"kind"`
	Target               string               `json:"target,omitempty"`
	Description          string               `json:"description,omitempty"`
	Sensitivity          string               `json:"sensitivity,omitempty"`
	SideEffect           string               `json:"side_effect,omitempty"`
	Permissions          []string             `json:"permissions"`
	Idempotent           *bool                `json:"idempotent,omitempty"`
	Rollback             string               `json:"rollback,omitempty"`
	CompensationTool     string               `json:"compensation_tool,omitempty"`
	ToolVersion          string               `json:"tool_version,omitempty"`
	Tags                 []string             `json:"tags,omitempty"`
	TimeoutMs            int                  `json:"timeout_ms,omitempty"`
	SensitivityConfirmed *bool                `json:"sensitivity_confirmed,omitempty"`
	HTTP                 *HTTPDeclaration     `json:"http,omitempty"`
	CLI                  *CLIDeclaration      `json:"cli,omitempty"`
	Workflow             *WorkflowDeclaration `json:"workflow,omitempty"`
}

type Declaration struct {
	Source               string            `json:"source,omitempty"`
	APISpec              string            `json:"api_spec,omitempty"`
	CLISpec              string            `json:"cli_spec,omitempty"`
	Workflows            []string          `json:"workflows,omitempty"`
	BaseURL              string            `json:"base_url,omitempty"`
	HostAllowlist        []string          `json:"host_allowlist,omitempty"`
	AllowedPaths         []string          `json:"allowed_paths,omitempty"`
	TimeoutMs            int               `json:"timeout_ms,omitempty"`
	MaxSteps             int               `json:"max_steps,omitempty"`
	MaxResponseBytes     int               `json:"max_response_bytes,omitempty"`
	MaxOutputBytes       int               `json:"max_output_bytes,omitempty"`
	SensitivityConfirmed *bool             `json:"sensitivity_confirmed,omitempty"`
	Tools                []ToolDeclaration `json:"tools"`
}

var (
	declToolNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	declTokenPattern    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,63}$`)
	declHostPattern     = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)
	declSHA256Pattern   = regexp.MustCompile(`^(sha256:)?[0-9a-fA-F]{64}$`)
	declSemverPattern   = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?(\+([0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*))?$`)
	declReservedPrefix  = map[string]bool{
		"osops": true, "armops": true, "desktop": true, "simcloud": true, "anchor": true,
		"ir": true, "wasm-sandbox": true, "bounded-loop": true,
	}
)

func ParseDeclaration(raw []byte) (*Declaration, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var d Declaration
	if err := dec.Decode(&d); err != nil {
		return nil, newError("files", "parse ir declaration: %v", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, newError("files", "ir declaration has trailing data")
	}
	if err := validateDeclaration(&d); err != nil {
		return nil, err
	}
	return &d, nil
}

func boolPtrValue(p *bool) bool {
	return p != nil && *p
}

func validateDeclaration(d *Declaration) error {
	if d.Source != "" && d.Source != "ir" {
		return newError("tools", "ir source must be \"ir\"")
	}
	if err := validateDeclLimits(d); err != nil {
		return err
	}
	if err := validateHostAllowlist(d.HostAllowlist); err != nil {
		return err
	}
	if err := validateAllowedPathList(d.AllowedPaths); err != nil {
		return err
	}
	if d.SensitivityConfirmed != nil && !*d.SensitivityConfirmed {
		return newError("tools", "ir sensitivity_confirmed must be true")
	}
	if len(d.Tools) == 0 {
		return newError("tools", "ir declaration exposes no tools")
	}
	if len(d.Tools) > MaxEndpoints {
		return newError("tools", "ir declaration has too many tools")
	}
	seen := map[string]bool{}
	for i := range d.Tools {
		if err := validateToolDeclaration(d, &d.Tools[i]); err != nil {
			return err
		}
		if seen[d.Tools[i].Name] {
			return newError("tools", "duplicate ir tool %q", d.Tools[i].Name)
		}
		seen[d.Tools[i].Name] = true
	}
	return nil
}

func validateDeclLimits(d *Declaration) error {
	if d.TimeoutMs < 0 || d.TimeoutMs > MaxTimeoutMs {
		return newError("files", "ir timeout_ms out of range")
	}
	if d.MaxSteps < 0 || d.MaxSteps > MaxStepsHardLimit {
		return newError("workflow", "ir max_steps out of range")
	}
	if d.MaxResponseBytes < 0 || d.MaxResponseBytes > MaxResponseHard {
		return newError("host", "ir max_response_bytes out of range")
	}
	if d.MaxOutputBytes < 0 || d.MaxOutputBytes > MaxOutputHard {
		return newError("cli", "ir max_output_bytes out of range")
	}
	return nil
}

func validateHostAllowlist(list []string) error {
	if list != nil && len(list) == 0 {
		return newError("host", "host allowlist must not be empty")
	}
	seen := map[string]bool{}
	for _, h := range list {
		if h == "" || strings.TrimSpace(h) != h || strings.ContainsAny(h, "*?:/ \t\r\n") || strings.Contains(h, "..") {
			return newError("host", "invalid host allowlist entry %q", h)
		}
		if !declHostPattern.MatchString(h) {
			return newError("host", "invalid host allowlist entry %q", h)
		}
		low := strings.ToLower(h)
		if seen[low] {
			return newError("host", "duplicate host allowlist entry %q", h)
		}
		seen[low] = true
	}
	return nil
}

func validateAllowedPathList(paths []string) error {
	if paths != nil && len(paths) == 0 {
		return newError("cli", "allowed_paths must not be empty")
	}
	seen := map[string]bool{}
	for _, p := range paths {
		if err := validateAbsPath(p); err != nil {
			return newError("cli", "invalid allowed path: %v", err)
		}
		if seen[p] {
			return newError("cli", "duplicate allowed path %q", p)
		}
		seen[p] = true
	}
	return nil
}

func validateToolDeclaration(d *Declaration, t *ToolDeclaration) error {
	if !declToolNamePattern.MatchString(t.Name) {
		return newError("tools", "invalid ir tool name %q", t.Name)
	}
	if !strings.Contains(t.Name, ".") {
		return newError("tools", "ir tool %q must be namespaced", t.Name)
	}
	prefix := t.Name[:strings.Index(t.Name, ".")]
	if declReservedPrefix[prefix] || declReservedPrefix[strings.ToLower(prefix)] {
		return newError("tools", "ir tool %q uses reserved namespace", t.Name)
	}
	if t.Kind != "workflow" && t.Kind != "cli" {
		return newError("tools", "ir tool %q kind must be workflow or cli", t.Name)
	}
	if t.Target == "" {
		t.Target = t.Name
	}
	if strings.TrimSpace(t.Target) == "" || len(t.Target) > 256 {
		return newError("tools", "ir tool %q target is invalid", t.Name)
	}
	if err := validateToolContractFields(d, t); err != nil {
		return err
	}
	return validateToolKindConfig(t)
}

func validateToolContractFields(d *Declaration, t *ToolDeclaration) error {
	if err := validateToolEffectDefaults(t); err != nil {
		return err
	}
	if err := validateToolPermissions(t); err != nil {
		return err
	}
	if err := validateToolConfirmations(d, t); err != nil {
		return err
	}
	if err := validateToolMetadataDecl(t); err != nil {
		return err
	}
	if t.Rollback == "" {
		t.Rollback = "none"
	}
	return nil
}

func validateToolEffectDefaults(t *ToolDeclaration) error {
	if t.Sensitivity == "" {
		t.Sensitivity = "S3"
	}
	if !validSensitivity(t.Sensitivity) {
		return newError("tools", "ir tool %q sensitivity is invalid", t.Name)
	}
	if t.SideEffect == "" {
		t.SideEffect = "irreversible_write"
	}
	if !validSideEffect(t.SideEffect) {
		return newError("tools", "ir tool %q side_effect is invalid", t.Name)
	}
	return nil
}

func validateToolPermissions(t *ToolDeclaration) error {
	if len(t.Permissions) == 0 {
		return newError("tools", "ir tool %q permissions must not be empty", t.Name)
	}
	if len(t.Permissions) > 32 {
		return newError("tools", "ir tool %q has too many permissions", t.Name)
	}
	seen := map[string]bool{}
	for _, p := range t.Permissions {
		if !declTokenPattern.MatchString(p) || seen[p] {
			return newError("tools", "ir tool %q permissions invalid or duplicated", t.Name)
		}
		seen[p] = true
	}
	return nil
}

func validateToolConfirmations(d *Declaration, t *ToolDeclaration) error {
	if t.SensitivityConfirmed != nil && !*t.SensitivityConfirmed {
		return newError("tools", "ir tool %q sensitivity_confirmed must be true", t.Name)
	}
	if !boolPtrValue(t.SensitivityConfirmed) && !boolPtrValue(d.SensitivityConfirmed) {
		return newError("tools", "ir tool %q requires sensitivity_confirmed=true", t.Name)
	}
	return nil
}

func validateToolMetadataDecl(t *ToolDeclaration) error {
	if t.TimeoutMs < 0 || t.TimeoutMs > MaxTimeoutMs {
		return newError("tools", "ir tool %q timeout_ms out of range", t.Name)
	}
	if t.ToolVersion != "" && (len(t.ToolVersion) > 64 || !declSemverPattern.MatchString(t.ToolVersion)) {
		return newError("tools", "ir tool %q tool_version is invalid", t.Name)
	}
	if len(t.Tags) > 32 {
		return newError("tools", "ir tool %q has too many tags", t.Name)
	}
	for _, tag := range t.Tags {
		if !declTokenPattern.MatchString(tag) {
			return newError("tools", "ir tool %q tag is invalid", t.Name)
		}
	}
	return nil
}

func validateToolKindConfig(t *ToolDeclaration) error {
	if t.Kind == "workflow" {
		if t.CLI != nil {
			return newError("tools", "workflow tool %q must not declare cli config", t.Name)
		}
		if t.Workflow != nil {
			if err := validateWorkflowDeclaration(t); err != nil {
				return err
			}
		}
		if t.HTTP != nil {
			if err := validateHTTPDeclaration(t); err != nil {
				return err
			}
		}
		return nil
	}
	if t.Workflow != nil {
		return newError("tools", "cli tool %q must not declare workflow config", t.Name)
	}
	if t.HTTP != nil {
		return newError("tools", "cli tool %q must not declare http config", t.Name)
	}
	if t.CLI == nil {
		return newError("cli", "cli tool %q requires cli declaration", t.Name)
	}
	return validateCLIDeclaration(t)
}

func validSensitivity(s string) bool {
	switch s {
	case "S1", "S2", "S3":
		return true
	}
	return false
}

func validSideEffect(s string) bool {
	switch s {
	case "read_only", "reversible_write", "irreversible_write":
		return true
	}
	return false
}

func validateWorkflowDeclaration(t *ToolDeclaration) error {
	w := t.Workflow
	if w.MaxSteps < 0 || w.MaxSteps > MaxStepsHardLimit {
		return newError("workflow", "workflow tool %q max_steps out of range", t.Name)
	}
	if w.TimeBudgetMs < 0 || w.TimeBudgetMs > MaxTimeoutMs {
		return newError("workflow", "workflow tool %q time_budget_ms out of range", t.Name)
	}
	if w.BoundedExecution {
		if t.Sensitivity != "S2" || t.SideEffect != "reversible_write" {
			return newError("workflow", "workflow tool %q bounded execution requires S2 reversible_write (got %s/%s)", t.Name, t.Sensitivity, t.SideEffect)
		}
	}
	return nil
}

func validateHTTPDeclaration(t *ToolDeclaration) error {
	h := t.HTTP
	if h.TimeoutMs < 0 || h.TimeoutMs > MaxTimeoutMs {
		return newError("host", "http tool %q timeout_ms out of range", t.Name)
	}
	if h.MaxResponseBytes < 0 || h.MaxResponseBytes > MaxResponseHard {
		return newError("host", "http tool %q max_response_bytes out of range", t.Name)
	}
	if err := validateHostAllowlist(h.HostAllowlist); err != nil {
		return err
	}
	if h.BaseURL != "" {
		if err := validateBaseURLString(h.BaseURL); err != nil {
			return newError("host", "http tool %q base_url: %v", t.Name, err)
		}
	}
	if h.Credential != nil {
		if err := validateCredentialDeclaration(h.Credential); err != nil {
			return newError("host", "http tool %q credential: %v", t.Name, err)
		}
	}
	return nil
}

func validateCredentialDeclaration(c *CredentialDeclaration) error {
	if !declTokenPattern.MatchString(c.Connection) || !declTokenPattern.MatchString(c.Name) {
		return newError("host", "connection/name invalid")
	}
	if !validHeaderName(c.Header) {
		return newError("host", "invalid credential header")
	}
	if strings.ContainsAny(c.Prefix, "\r\n") || len(c.Prefix) > 64 {
		return newError("host", "invalid credential prefix")
	}
	return nil
}

func validateCLIDeclaration(t *ToolDeclaration) error {
	c := t.CLI
	if err := validateCLIBasicLimits(t, c); err != nil {
		return err
	}
	if err := validateCLIEnvAndCwd(t, c); err != nil {
		return err
	}
	return validateCLIRedactionAndCredential(t, c)
}

func validateCLIBasicLimits(t *ToolDeclaration, c *CLIDeclaration) error {
	if c.SHA256 == "" || !declSHA256Pattern.MatchString(strings.TrimSpace(c.SHA256)) {
		return newError("cli", "cli tool %q requires sha256", t.Name)
	}
	if c.TimeoutMs < 0 || c.TimeoutMs > MaxTimeoutMs {
		return newError("cli", "cli tool %q timeout_ms out of range", t.Name)
	}
	if c.MaxOutputBytes < 0 || c.MaxOutputBytes > MaxOutputHard {
		return newError("cli", "cli tool %q max_output_bytes out of range", t.Name)
	}
	return validateAllowedPathList(c.AllowedPaths)
}

func validateCLIEnvAndCwd(t *ToolDeclaration, c *CLIDeclaration) error {
	if c.Cwd != "" {
		if err := validateAbsPath(c.Cwd); err != nil {
			return newError("cli", "cli tool %q cwd invalid: %v", t.Name, err)
		}
	}
	if len(c.EnvAllowlist) > 64 {
		return newError("cli", "cli tool %q env_allowlist too long", t.Name)
	}
	seen := map[string]bool{}
	for _, name := range c.EnvAllowlist {
		if !envNamePattern.MatchString(name) || seen[name] {
			return newError("cli", "cli tool %q env_allowlist invalid", t.Name)
		}
		seen[name] = true
	}
	return nil
}

func validateCLIRedactionAndCredential(t *ToolDeclaration, c *CLIDeclaration) error {
	if len(c.RedactPatterns) > 32 {
		return newError("cli", "cli tool %q has too many redact patterns", t.Name)
	}
	if c.CredentialEnv == nil {
		return nil
	}
	ce := c.CredentialEnv
	if !declTokenPattern.MatchString(ce.Connection) || !declTokenPattern.MatchString(ce.Name) || !envNamePattern.MatchString(ce.Env) {
		return newError("cli", "cli tool %q credential_env invalid", t.Name)
	}
	return nil
}

var (
	envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	headerNamePat  = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

func validHeaderName(name string) bool {
	if !headerNamePat.MatchString(name) {
		return false
	}
	return true
}
