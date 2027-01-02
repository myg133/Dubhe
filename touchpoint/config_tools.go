package touchpoint

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"agentos/builtin"
	"agentos/osops"
	"agentos/tool"
)

const maxToolTimeoutMs = 300000

func toolSourceDecodeError(label string, err error) error {
	if isToolSourceConfigError(err) {
		return err
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		if typeErr.Field != "" {
			return toolSourceError("%s: invalid type for field %s", label, typeErr.Field)
		}
		return toolSourceError("%s: invalid json type", label)
	}
	var synErr *json.SyntaxError
	if errors.As(err, &synErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return toolSourceError("%s: invalid json", label)
	}
	return toolSourceError("%s: %v", label, err)
}

func decodeStrictToolSourceJSON(data []byte, dst any, label string) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return toolSourceError("%s must be a json object", label)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return toolSourceDecodeError(label, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return toolSourceError("%s: trailing data", label)
	}
	return nil
}

func validToolTimeoutMs(v int) bool {
	return v >= 0 && v <= maxToolTimeoutMs
}

type BuiltinToolsConfig map[string]BuiltinToolGroupConfig

func (b *BuiltinToolsConfig) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		*b = nil
		return nil
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return toolSourceError("builtin_tools must be a json object")
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return toolSourceDecodeError("builtin_tools", err)
	}
	out := make(BuiltinToolsConfig, len(raw))
	for name, item := range raw {
		var g BuiltinToolGroupConfig
		if err := json.Unmarshal(item, &g); err != nil {
			if isToolSourceConfigError(err) {
				return err
			}
			return toolSourceDecodeError("builtin_tools."+name, err)
		}
		out[name] = g
	}
	*b = out
	return nil
}

type BuiltinToolGroupConfig struct {
	Enabled             bool     `json:"enabled"`
	ReadOnly            *bool    `json:"read_only,omitempty"`
	WriteTools          []string `json:"write_tools,omitempty"`
	AllowedUnits        []string `json:"allowed_units,omitempty"`
	AllowedRestartUnits []string `json:"allowed_restart_units,omitempty"`
	AllowedPaths        []string `json:"allowed_paths,omitempty"`
	AllowedLogs         []string `json:"allowed_logs,omitempty"`
	AllowedServices     []string `json:"allowed_services,omitempty"`
	StateFile           string   `json:"state_file,omitempty"`
	TimeoutMs           int      `json:"timeout_ms,omitempty"`
}

func (g *BuiltinToolGroupConfig) UnmarshalJSON(data []byte) error {
	type plain BuiltinToolGroupConfig
	var out plain
	if err := decodeStrictToolSourceJSON(data, &out, "builtin_tools group"); err != nil {
		return err
	}
	*g = BuiltinToolGroupConfig(out)
	return nil
}

func (g BuiltinToolGroupConfig) EffectiveReadOnly() bool {
	return g.ReadOnly == nil || *g.ReadOnly
}

type IRToolsConfig struct {
	Enabled          bool     `json:"enabled"`
	TrustFile        string   `json:"trust_file,omitempty"`
	HostAllowlist    []string `json:"host_allowlist,omitempty"`
	AllowedPaths     []string `json:"allowed_paths,omitempty"`
	TimeoutMs        int      `json:"timeout_ms,omitempty"`
	MaxSteps         int      `json:"max_steps,omitempty"`
	MaxResponseBytes int      `json:"max_response_bytes,omitempty"`
	MaxOutputBytes   int      `json:"max_output_bytes,omitempty"`
}

func (ir *IRToolsConfig) UnmarshalJSON(data []byte) error {
	type plain IRToolsConfig
	var out plain
	if err := decodeStrictToolSourceJSON(data, &out, "ir_tools"); err != nil {
		return err
	}
	*ir = IRToolsConfig(out)
	return nil
}

type MCPUpstreamsConfig []MCPUpstreamConfig

func (m *MCPUpstreamsConfig) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		*m = nil
		return nil
	}
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return toolSourceError("mcp_upstreams must be a json array")
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return toolSourceDecodeError("mcp_upstreams", err)
	}
	out := make(MCPUpstreamsConfig, 0, len(raw))
	for i, item := range raw {
		var u MCPUpstreamConfig
		if err := json.Unmarshal(item, &u); err != nil {
			if isToolSourceConfigError(err) {
				return err
			}
			return toolSourceDecodeError(fmt.Sprintf("mcp_upstreams[%d]", i), err)
		}
		out = append(out, u)
	}
	*m = out
	return nil
}

type MCPUpstreamConfig struct {
	Name       string `json:"name"`
	URL        string `json:"url"`
	TimeoutMs  int    `json:"timeout_ms,omitempty"`
	Enabled    *bool  `json:"enabled,omitempty"`
	HeadersRef string `json:"headers_ref,omitempty"`
}

func (u *MCPUpstreamConfig) UnmarshalJSON(data []byte) error {
	type plain MCPUpstreamConfig
	var out plain
	if err := decodeStrictToolSourceJSON(data, &out, "mcp_upstreams entry"); err != nil {
		return err
	}
	*u = MCPUpstreamConfig(out)
	return nil
}

func (u MCPUpstreamConfig) EffectiveEnabled() bool {
	return u.Enabled == nil || *u.Enabled
}

var (
	upstreamNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	toolNamePattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	hostEntryPattern    = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)
	headersRefPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)
)

type toolSourceConfigKind string

const (
	toolSourceKindNone                  toolSourceConfigKind = ""
	toolSourceKindCredentialUnavailable toolSourceConfigKind = "credential_unavailable"
	toolSourceKindCredentialInvalid     toolSourceConfigKind = "credential_invalid"
)

type toolSourceConfigError struct {
	msg  string
	kind toolSourceConfigKind
}

func (e *toolSourceConfigError) Error() string { return e.msg }

func toolSourceError(format string, args ...any) error {
	return &toolSourceConfigError{msg: fmt.Sprintf("touchpoint: ERR-CFG-32: "+format, args...)}
}

func toolSourceKindError(kind toolSourceConfigKind, format string, args ...any) error {
	return &toolSourceConfigError{msg: fmt.Sprintf("touchpoint: ERR-CFG-32: "+format, args...), kind: kind}
}

func isToolSourceConfigError(err error) bool {
	var target *toolSourceConfigError
	return errors.As(err, &target)
}

func validHeadersRef(ref string) bool {
	if !headersRefPattern.MatchString(ref) {
		return false
	}
	return !strings.Contains(ref, "..")
}

func (c *Config) validateToolSources() error {
	if err := c.validateMCPUpstreams(); err != nil {
		return err
	}
	if err := c.validateBuiltinTools(); err != nil {
		return err
	}
	if err := c.validateIRTools(); err != nil {
		return err
	}
	if !c.hasEnabledToolSource() {
		return toolSourceError("at least one tool source is required")
	}
	return nil
}

func (c *Config) hasEnabledToolSource() bool {
	if c.MCPServerURL != "" || c.IRTools.Enabled {
		return true
	}
	for _, u := range c.MCPUpstreams {
		if u.EffectiveEnabled() {
			return true
		}
	}
	for _, g := range c.BuiltinTools {
		if g.Enabled {
			return true
		}
	}
	return false
}

func (c *Config) validateMCPUpstreams() error {
	if c.MCPServerURL != "" && len(c.MCPUpstreams) > 0 {
		return toolSourceError("mcp_server_url and mcp_upstreams are mutually exclusive")
	}
	seen := map[string]bool{}
	for i, u := range c.MCPUpstreams {
		if err := validateMCPUpstream(i, u, seen); err != nil {
			return err
		}
	}
	return nil
}

func validateMCPUpstream(i int, u MCPUpstreamConfig, seen map[string]bool) error {
	if u.Name == "" || strings.TrimSpace(u.Name) != u.Name || !upstreamNamePattern.MatchString(u.Name) {
		return toolSourceError("mcp_upstreams[%d].name is invalid", i)
	}
	if tool.ReservedSourceName(u.Name) {
		return toolSourceError("mcp_upstreams[%d].name %q is reserved", i, u.Name)
	}
	if seen[u.Name] {
		return toolSourceError("mcp_upstreams[%d].name %q is duplicated", i, u.Name)
	}
	seen[u.Name] = true
	if err := validateUpstreamURL(u.URL); err != nil {
		return toolSourceError("mcp_upstreams[%d].url is invalid", i)
	}
	if !validToolTimeoutMs(u.TimeoutMs) {
		return toolSourceError("mcp_upstreams[%d].timeout_ms must be within 0..%d", i, maxToolTimeoutMs)
	}
	if u.HeadersRef != "" && !validHeadersRef(u.HeadersRef) {
		return toolSourceError("mcp_upstreams[%d].headers_ref is invalid", i)
	}
	return nil
}

func validateUpstreamURL(raw string) error {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return fmt.Errorf("empty or padded url")
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return fmt.Errorf("url contains whitespace")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported scheme")
	}
	if u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("missing host")
	}
	if u.User != nil {
		return fmt.Errorf("userinfo not allowed")
	}
	return nil
}

func (c *Config) validateBuiltinTools() error {
	names := make([]string, 0, len(c.BuiltinTools))
	for name := range c.BuiltinTools {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		g := c.BuiltinTools[name]
		if err := c.validateBuiltinGroupDependencies(name, g); err != nil {
			return err
		}
		if err := validateBuiltinToolGroup(name, g); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validateBuiltinGroupDependencies(name string, g BuiltinToolGroupConfig) error {
	if name != tool.SourceNameDesktop || !g.Enabled {
		return nil
	}
	if !c.Desktop.Enabled {
		return toolSourceError("builtin_tools.desktop requires desktop.enabled")
	}
	if _, err := c.Desktop.Normalize(); err != nil {
		return toolSourceError("builtin_tools.desktop: %v", err)
	}
	return nil
}

func validateBuiltinGroupLists(name string, g BuiltinToolGroupConfig) error {
	if err := validateToolNames(name, "write_tools", g.WriteTools); err != nil {
		return err
	}
	if err := validateUnitList(name, "allowed_units", g.AllowedUnits); err != nil {
		return err
	}
	if err := validateUnitList(name, "allowed_restart_units", g.AllowedRestartUnits); err != nil {
		return err
	}
	if err := validateUnitList(name, "allowed_services", g.AllowedServices); err != nil {
		return err
	}
	if err := validatePathList(name, "allowed_paths", g.AllowedPaths); err != nil {
		return err
	}
	if err := validatePathList(name, "allowed_logs", g.AllowedLogs); err != nil {
		return err
	}
	return validateStateFile(name, g.StateFile)
}

func validateBuiltinToolGroup(name string, g BuiltinToolGroupConfig) error {
	if !tool.KnownBuiltinGroup(name) {
		return toolSourceError("builtin_tools.%s is not a known builtin group", name)
	}
	if !validToolTimeoutMs(g.TimeoutMs) {
		return toolSourceError("builtin_tools.%s.timeout_ms must be within 0..%d", name, maxToolTimeoutMs)
	}
	if !g.runtimeReadOnly() && len(g.WriteTools) == 0 {
		return toolSourceError("builtin_tools.%s.read_only=false requires write_tools", name)
	}
	if g.ReadOnly != nil && *g.ReadOnly && len(g.WriteTools) > 0 {
		return toolSourceError("builtin_tools.%s.write_tools conflicts with read_only=true", name)
	}
	if err := validateBuiltinGroupLists(name, g); err != nil {
		return err
	}
	if g.Enabled && !tool.BuiltinGroupRegistered(name) {
		return toolSourceError("builtin_tools.%s is not supported on this platform or build", name)
	}
	if tool.BuiltinGroupRegistered(name) {
		if err := builtin.Validate(name, toBuiltinGroupConfig(g)); err != nil {
			return toolSourceError("builtin_tools.%s: %v", name, err)
		}
	}
	return nil
}

func cloneStringSlice(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func (g BuiltinToolGroupConfig) runtimeReadOnly() bool {
	if g.ReadOnly == nil && len(g.WriteTools) > 0 {
		return false
	}
	return g.EffectiveReadOnly()
}

func toBuiltinGroupConfig(g BuiltinToolGroupConfig) builtin.GroupConfig {
	return builtin.GroupConfig{
		Enabled:             g.Enabled,
		ReadOnly:            g.runtimeReadOnly(),
		WriteTools:          cloneStringSlice(g.WriteTools),
		AllowedUnits:        cloneStringSlice(g.AllowedUnits),
		AllowedRestartUnits: cloneStringSlice(g.AllowedRestartUnits),
		AllowedPaths:        cloneStringSlice(g.AllowedPaths),
		AllowedLogs:         cloneStringSlice(g.AllowedLogs),
		AllowedServices:     cloneStringSlice(g.AllowedServices),
		StateFile:           g.StateFile,
		TimeoutMs:           g.TimeoutMs,
	}
}

func validateToolNames(group, field string, names []string) error {
	seen := map[string]bool{}
	for _, n := range names {
		if !toolNamePattern.MatchString(n) {
			return toolSourceError("builtin_tools.%s.%s contains invalid tool name", group, field)
		}
		if seen[n] {
			return toolSourceError("builtin_tools.%s.%s contains duplicate tool name", group, field)
		}
		seen[n] = true
	}
	return nil
}

func validateUnitList(group, field string, units []string) error {
	if units != nil && len(units) == 0 {
		return toolSourceError("builtin_tools.%s.%s whitelist must not be empty", group, field)
	}
	seen := map[string]bool{}
	for _, u := range units {
		if !osops.ValidUnitName(u) {
			return toolSourceError("builtin_tools.%s.%s contains invalid unit", group, field)
		}
		if seen[u] {
			return toolSourceError("builtin_tools.%s.%s contains duplicate unit", group, field)
		}
		seen[u] = true
	}
	return nil
}

func validatePathList(group, field string, paths []string) error {
	if paths != nil && len(paths) == 0 {
		return toolSourceError("builtin_tools.%s.%s whitelist must not be empty", group, field)
	}
	seen := map[string]bool{}
	for _, p := range paths {
		if err := validateAbsPathToken(p); err != nil {
			return toolSourceError("builtin_tools.%s.%s contains invalid path", group, field)
		}
		if seen[p] {
			return toolSourceError("builtin_tools.%s.%s contains duplicate path", group, field)
		}
		seen[p] = true
	}
	return nil
}

func validateStateFile(group, stateFile string) error {
	if stateFile == "" {
		return nil
	}
	if err := validateAbsPathToken(stateFile); err != nil {
		return toolSourceError("builtin_tools.%s.state_file is invalid", group)
	}
	return nil
}

func validateAbsPathToken(path string) error {
	if path == "" || strings.TrimSpace(path) != path {
		return fmt.Errorf("empty or padded path")
	}
	if strings.ContainsAny(path, "*?\"'<>|\x00") {
		return fmt.Errorf("path contains forbidden characters")
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("path contains control characters")
		}
	}
	if strings.Contains(path, "..") {
		return fmt.Errorf("path contains ..")
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("path must be absolute")
	}
	return nil
}

func (c *Config) validateIRTools() error {
	ir := c.IRTools
	if !validToolTimeoutMs(ir.TimeoutMs) || ir.MaxSteps < 0 || ir.MaxResponseBytes < 0 || ir.MaxOutputBytes < 0 {
		return toolSourceError("ir_tools limits are out of range")
	}
	for _, h := range ir.HostAllowlist {
		if !hostEntryPattern.MatchString(h) {
			return toolSourceError("ir_tools.host_allowlist contains invalid host")
		}
	}
	seen := map[string]bool{}
	for _, p := range ir.AllowedPaths {
		if err := validateAbsPathToken(p); err != nil {
			return toolSourceError("ir_tools.allowed_paths contains invalid path")
		}
		if seen[p] {
			return toolSourceError("ir_tools.allowed_paths contains duplicate path")
		}
		seen[p] = true
	}
	if !ir.Enabled {
		return nil
	}
	if err := validateTrustFile(ir.TrustFile); err != nil {
		return err
	}
	return nil
}

func validateTrustFile(path string) error {
	if path == "" || strings.TrimSpace(path) != path {
		return toolSourceError("ir_tools.trust_file is required when ir_tools is enabled")
	}
	info, err := os.Stat(path)
	if err != nil {
		return toolSourceError("ir_tools.trust_file not found")
	}
	if info.IsDir() {
		return toolSourceError("ir_tools.trust_file must be a file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return toolSourceError("ir_tools.trust_file is unreadable")
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return toolSourceError("ir_tools.trust_file is invalid json")
	}
	if doc == nil {
		return toolSourceError("ir_tools.trust_file must be a json object")
	}
	return nil
}
