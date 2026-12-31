package scaffold

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type cliImportParam struct {
	Type        string   `json:"type"`
	Pattern     string   `json:"pattern,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	MaxLength   *int     `json:"max_length,omitempty"`
	Description string   `json:"description,omitempty"`
}

type cliImportSudo struct {
	Enabled      bool       `json:"enabled"`
	Binary       string     `json:"binary,omitempty"`
	BinarySHA256 string     `json:"binary_sha256,omitempty"`
	User         string     `json:"user,omitempty"`
	Rules        [][]string `json:"rules,omitempty"`
}

type cliImportCommand struct {
	ID                 string                    `json:"id"`
	SkillID            string                    `json:"skill_id,omitempty"`
	Name               string                    `json:"name,omitempty"`
	Description        string                    `json:"description,omitempty"`
	Executable         string                    `json:"executable"`
	ExecutableSHA256   string                    `json:"executable_sha256"`
	Subcommand         string                    `json:"subcommand,omitempty"`
	AllowedSubcommands []string                  `json:"allowed_subcommands,omitempty"`
	ArgTemplate        []string                  `json:"arg_template,omitempty"`
	Params             map[string]cliImportParam `json:"params,omitempty"`
	Cwd                string                    `json:"cwd"`
	TimeoutMs          int                       `json:"timeout_ms"`
	EnvAllowlist       []string                  `json:"env_allowlist,omitempty"`
	MaxOutputBytes     int                       `json:"max_output_bytes"`
	RedactPatterns     []string                  `json:"redact_patterns,omitempty"`
	SideEffect         string                    `json:"side_effect"`
	Sensitivity        string                    `json:"sensitivity"`
	Approval           string                    `json:"approval,omitempty"`
	Confirm            bool                      `json:"confirm,omitempty"`
	Idempotent         *bool                     `json:"idempotent,omitempty"`
	Rollback           string                    `json:"rollback,omitempty"`
	StdinMode          string                    `json:"stdin_mode,omitempty"`
	Sudo               *cliImportSudo            `json:"sudo,omitempty"`
	Capabilities       []string                  `json:"capabilities,omitempty"`
}

type cliImportManifest struct {
	CLICommands []cliImportCommand `json:"cli_commands"`
}

type cliImportPlan struct {
	Manifest   cliImportManifest
	Raw        []byte
	Tools      []ToolDef
	Contracts  map[string]ToolContract
	Drafts     []SkillDraft
	Warnings   []string
	CommandIDs []string
	ExecDirs   []string
}

var (
	cliImpIDPattern       = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,63}$`)
	cliImpSkillPattern    = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)
	cliImpSHA256Pattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	cliImpParamPattern    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	cliImpEnvPattern      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	cliImpSubPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	cliImpSudoUserPattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
)

func parseCLIImport(opts Options) (*cliImportPlan, error) {
	raw, err := readManifestPath(opts.CLICommands)
	if err != nil {
		return nil, err
	}
	var m cliImportManifest
	if err := decodeStrictJSON(raw, &m); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	if err := cliImportValidateManifest(&m); err != nil {
		return nil, err
	}
	normalized, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	plan := &cliImportPlan{Manifest: m, Raw: append(normalized, '\n'), Contracts: map[string]ToolContract{}}
	dirSeen := map[string]bool{}
	for _, c := range m.CLICommands {
		plan.addCommand(opts, c)
		dir := cliImportExeDir(c.Executable)
		if dir != "" && !dirSeen[dir] {
			dirSeen[dir] = true
			plan.ExecDirs = append(plan.ExecDirs, dir)
		}
	}
	sort.Strings(plan.ExecDirs)
	if len(plan.Drafts) > 0 {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("cli commands generated %d draft skill(s) with sensitivity_confirmed=false; they are blocked by LINT-10 until confirmed", len(plan.Drafts)))
	}
	return plan, nil
}

func cliImportExeDir(exe string) string {
	idx := strings.LastIndexAny(exe, `/\`)
	if idx <= 0 {
		return ""
	}
	if idx == 2 && len(exe) > 2 && exe[1] == ':' {
		return exe[:idx+1]
	}
	return exe[:idx]
}

func (p *cliImportPlan) addCommand(opts Options, c cliImportCommand) {
	readOnly := c.SideEffect == "read_only"
	toolName := opts.System + "." + c.ID
	permission := opts.System + "." + c.ID + ".execute"
	p.CommandIDs = append(p.CommandIDs, c.ID)
	p.Tools = append(p.Tools, ToolDef{
		Name: toolName, Description: cliImportToolDescription(c), InputSchema: cliImportInputSchema(c.Params),
		Annotations: readOnlyAnnotations(readOnly), Kind: "cli_command", ReadOnly: readOnly,
	})
	p.Contracts[toolName] = cliImportContract(c, permission)
	p.Drafts = append(p.Drafts, cliImportSkillDraft(c, toolName, permission, readOnly))
}

func cliImportToolDescription(c cliImportCommand) string {
	base := c.Description
	if base == "" {
		base = c.Name
	}
	if base == "" {
		base = "运行受控命令 " + c.ID
	}
	if len([]rune(base)) > 160 {
		base = truncateRunes(base, 160)
	}
	return base + "（CLI 白名单命令 " + c.ID + "；" + c.SideEffect + "；" + c.Sensitivity + "）"
}

func cliImportContract(c cliImportCommand, permission string) ToolContract {
	readOnly := c.SideEffect == "read_only"
	rollback := "none（只读）"
	idempotent := true
	tags := []string{"cli", "read"}
	if !readOnly {
		rollback = cliImportWriteRollback(c)
		idempotent = false
		if c.Idempotent != nil {
			idempotent = *c.Idempotent
		}
		tags = []string{"cli", "write"}
	}
	return ToolContract{
		Permissions: []string{permission}, Sensitivity: c.Sensitivity, Rollback: rollback,
		SideEffect: c.SideEffect, Idempotent: idempotent, Tags: tags,
	}
}

func cliImportWriteRollback(c cliImportCommand) string {
	if strings.TrimSpace(c.Rollback) != "" {
		return c.Rollback
	}
	if c.SideEffect == "irreversible_write" {
		return "none（不可逆写：需人工对账与补偿；锚不自动回滚）"
	}
	return "none（可逆写：由流程重新操作覆盖；锚不自动回滚）"
}

func cliImportParamNames(params map[string]cliImportParam) []string {
	names := make([]string, 0, len(params))
	for name := range params {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func cliImportInputSchema(params map[string]cliImportParam) map[string]any {
	props := map[string]any{}
	req := cliImportParamNames(params)
	for name, p := range params {
		m := map[string]any{"type": p.Type}
		if p.Description != "" {
			m["description"] = p.Description
		}
		if p.Pattern != "" {
			m["pattern"] = p.Pattern
		}
		if len(p.Enum) > 0 {
			m["enum"] = append([]string(nil), p.Enum...)
		}
		if p.Min != nil {
			m["minimum"] = *p.Min
		}
		if p.Max != nil {
			m["maximum"] = *p.Max
		}
		if p.Type == "string" {
			ml := 256
			if p.MaxLength != nil {
				ml = *p.MaxLength
			}
			m["maxLength"] = ml
		}
		props[name] = m
	}
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(req) > 0 {
		schema["required"] = req
	}
	return schema
}

func cliImportSkillDraft(c cliImportCommand, toolName, permission string, readOnly bool) SkillDraft {
	names := cliImportParamNames(c.Params)
	procParams := map[string]any{}
	for _, name := range names {
		procParams[name] = "{{event.payload." + name + "}}"
	}
	inputs := "无"
	if len(names) > 0 {
		parts := make([]string, 0, len(names))
		for _, name := range names {
			parts = append(parts, "event.payload."+name)
		}
		inputs = strings.Join(parts, "、")
	}
	sideText := "只读：" + toolName + "（READ_ONLY，" + c.Sensitivity + "，无审批、无副作用）"
	outputs := "退出码、stdout/stderr 摘要（脱敏截断）与 evidence（command_id、executable_sha256、args_digest、exit_code、stdout_sha256、stderr_sha256、elapsed_ms）"
	if !readOnly {
		approvalText := "逐条审批"
		if c.Approval == "double" {
			approvalText = "双人审批 + 强确认"
		}
		sideText = "写操作：" + toolName + "（" + strings.ToUpper(c.SideEffect) + "，" + c.Sensitivity + "，需人工" + approvalText + " + 幂等键）；敏感度与 side_effects 待人工确认"
	}
	desc := c.Description
	if desc == "" {
		desc = c.Name
	}
	if desc == "" {
		desc = "运行受控命令 " + c.ID
	}
	skillID := c.SkillID
	if skillID == "" {
		skillID = c.ID
	}
	name := c.Name
	if name == "" {
		name = c.ID
	}
	tag := "read"
	if !readOnly {
		tag = "write"
	}
	return SkillDraft{
		SkillID: skillID, Version: "1.0.0", Name: truncateRunes(name, 120),
		Purpose: truncateRunes(desc, 300),
		Summary: truncateRunes("CLI 包装草稿："+desc+"；仅运行白名单内且哈希匹配的命令，不经 shell，敏感度与权限需人工确认后方可发布（sensitivity_confirmed=false）。", 3500),
		Inputs:  inputs, Outputs: outputs, SideEffects: sideText,
		Permissions: []string{permission}, Sensitivity: c.Sensitivity,
		BoundTools: []string{toolName}, Category: "cli-wrap",
		Tags: []string{"cli", "draft", tag}, ProcedureParams: procParams,
		SkillMD: cliImportSkillMD(c, toolName, inputs, readOnly), Confirmed: false, Draft: true,
	}
}

func cliImportSkillMD(c cliImportCommand, toolName, inputs string, readOnly bool) string {
	desc := c.Description
	if desc == "" {
		desc = c.Name
	}
	if desc == "" {
		desc = "运行受控命令 " + c.ID
	}
	var b strings.Builder
	b.WriteString("# CLI 包装草稿：" + c.ID + "（" + toolName + "）\n\n")
	b.WriteString("## 何时使用\n\n" + desc + "。本技能由 CLI 命令清单自动生成的草稿，人工确认前不得发布。\n\n")
	b.WriteString("## 输入\n\n" + inputs + "\n\n")
	b.WriteString("## 流程\n\n1. 调用 `" + toolName + "`，参数来自事件上下文。\n2. 读取退出码、输出摘要与 evidence 字段并汇报。\n\n")
	b.WriteString("## 边界\n\n")
	b.WriteString("- 仅以子进程直接 exec 运行白名单内且 SHA-256 哈希匹配的可执行文件；不经 shell，不接受任意命令行字符串。\n")
	b.WriteString("- 参数按模板绑定并校验 schema；工作目录、环境变量白名单、超时与输出上限由锚侧强制，超限/超时拒绝。\n")
	b.WriteString("- 敏感度候选为 " + c.Sensitivity + "；请按业务后果核对并设置 `sensitivity_confirmed: true`。\n")
	if readOnly {
		b.WriteString("- 只读命令：无审批、无副作用；输出摘要经脱敏与截断。\n\n")
		b.WriteString("## 只读说明\n\n- 只读操作：无审批、无幂等键、无副作用。\n")
	} else {
		b.WriteString("- 写命令按既有敏感度与审批口径走治理关口，不在锚侧绕过审批；写操作需幂等键。\n")
		b.WriteString("- 回滚：" + cliImportWriteRollback(c) + "；影子模式：先在 shadow_read 只读运行并核对审计后再放开写。\n\n")
		b.WriteString("## 只读说明\n\n- 本技能为写操作草稿：需人工确认敏感度、回滚语义与审批要求。\n")
	}
	return b.String()
}

func cliImportValidateManifest(m *cliImportManifest) error {
	if len(m.CLICommands) > 100 {
		return errors.New("too many cli commands")
	}
	seen := map[string]bool{}
	needSudo := false
	hasCaps := false
	for i := range m.CLICommands {
		c := &m.CLICommands[i]
		if err := cliImportValidateCommand(c); err != nil {
			return fmt.Errorf("command %q: %w", c.ID, err)
		}
		if seen[c.ID] {
			return fmt.Errorf("duplicate command id %q", c.ID)
		}
		seen[c.ID] = true
		if c.Sudo != nil && c.Sudo.Enabled {
			needSudo = true
		}
		if len(c.Capabilities) > 0 {
			hasCaps = true
		}
	}
	if needSudo && hasCaps {
		return errors.New("manifest must not mix sudo and capabilities")
	}
	return nil
}

func cliImportValidateCommand(c *cliImportCommand) error {
	if !cliImpIDPattern.MatchString(c.ID) {
		return errors.New("id must match ^[a-z][a-z0-9_-]{1,63}$")
	}
	if c.SkillID != "" && !cliImpSkillPattern.MatchString(c.SkillID) {
		return errors.New("invalid skill_id")
	}
	if err := cliImportValidatePath(c); err != nil {
		return err
	}
	if err := cliImportValidateSubcommands(c); err != nil {
		return err
	}
	if err := cliImportValidateLimits(c); err != nil {
		return err
	}
	if err := cliImportValidateEnvRedact(c); err != nil {
		return err
	}
	if err := cliImportValidateArgs(c); err != nil {
		return err
	}
	if err := cliImportValidateCapabilities(c); err != nil {
		return err
	}
	if err := cliImportValidateSudo(c); err != nil {
		return err
	}
	return cliImportValidatePolicy(c)
}

func cliImportValidateCapabilities(c *cliImportCommand) error {
	if len(c.Capabilities) > 16 {
		return errors.New("too many capabilities")
	}
	seen := map[string]bool{}
	for _, name := range c.Capabilities {
		if !cliKnownCapability(name) {
			return errors.New("unknown capability " + name)
		}
		if seen[name] {
			return errors.New("duplicate capability " + name)
		}
		seen[name] = true
	}
	if c.Sudo != nil && c.Sudo.Enabled && len(c.Capabilities) > 0 {
		return errors.New("command must not combine sudo and capabilities")
	}
	return nil
}

func cliImportValidateSudo(c *cliImportCommand) error {
	if c.Sudo == nil || !c.Sudo.Enabled {
		return cliImportValidateSudoDisabled(c.Sudo)
	}
	if err := cliImportValidateSudoHeader(c); err != nil {
		return err
	}
	if len(c.Sudo.Rules) == 0 || len(c.Sudo.Rules) > 16 {
		return errors.New("sudo requires 1..16 exact rules")
	}
	for _, rule := range c.Sudo.Rules {
		if err := cliImportValidateSudoRule(c, rule); err != nil {
			return err
		}
	}
	return cliImportValidateSudoExpansion(c)
}

func cliImportValidateSudoDisabled(s *cliImportSudo) error {
	if s != nil && (s.Binary != "" || s.User != "" || len(s.Rules) > 0) {
		return errors.New("disabled sudo must not declare binary, user or rules")
	}
	return nil
}

func cliImportValidateSudoHeader(c *cliImportCommand) error {
	if err := cliImportValidateSudoBinary(c.Sudo); err != nil {
		return err
	}
	if c.Sudo.User != "" && !cliImpSudoUserPattern.MatchString(c.Sudo.User) {
		return errors.New("invalid sudo user")
	}
	return nil
}

func cliImportValidateSudoExpansion(c *cliImportCommand) error {
	expanded, err := cliImportExpandSudoRules(c)
	if err != nil {
		return err
	}
	if len(expanded) == 0 || len(expanded) > 128 {
		return errors.New("sudo rules exceed expansion limit")
	}
	return nil
}

func cliImportValidateSudoBinary(s *cliImportSudo) error {
	bin := s.Binary
	if bin == "" {
		bin = "/usr/bin/sudo"
	}
	if !cliImportPathCanonical(bin) {
		return errors.New("invalid sudo binary path")
	}
	if !cliImpSHA256Pattern.MatchString(strings.ToLower(s.BinarySHA256)) {
		return errors.New("sudo binary_sha256 must be 64 lowercase hex characters")
	}
	return nil
}

func cliImportValidateSudoRule(c *cliImportCommand, rule []string) error {
	if len(rule) == 0 || len(rule) > 33 {
		return errors.New("sudo rule must have 1..33 tokens")
	}
	if rule[0] != c.Executable {
		return errors.New("sudo rule must start with the exact executable")
	}
	if !cliImportPathCanonical(rule[0]) {
		return errors.New("sudo rule executable must be a canonical absolute path")
	}
	if cliImportForbiddenSudoExe(cliImportBase(rule[0])) {
		return errors.New("sudo rule forbids shell, interpreter or wrapper executable")
	}
	for i, tok := range rule {
		if i == 0 {
			if !cliImportSudoExecTokenValid(tok) {
				return errors.New("invalid sudo rule token")
			}
			continue
		}
		if err := cliImportValidateSudoToken(c, tok); err != nil {
			return err
		}
	}
	if len(rule) == 1 && len(c.ArgTemplate) > 0 {
		return errors.New("sudo rule omits required arguments")
	}
	return nil
}

func cliImportBase(p string) string {
	idx := strings.LastIndexAny(p, `/\`)
	if idx < 0 {
		return p
	}
	return p[idx+1:]
}

func cliImportSudoTokenCharsSafe(tok string, maxLen int) bool {
	if tok == "" || len(tok) > maxLen {
		return false
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '/' || c == '-' || c == '+' {
			continue
		}
		return false
	}
	return true
}

func cliImportSudoExecTokenValid(tok string) bool {
	return cliImportSudoTokenCharsSafe(tok, 1024) && !strings.EqualFold(tok, "ALL")
}

func cliImportSudoValueTokenValid(tok string) bool {
	return cliImportSudoTokenCharsSafe(tok, 256) && !strings.EqualFold(tok, "ALL")
}

func cliImportValidateSudoToken(c *cliImportCommand, tok string) error {
	if tok == "" || len(tok) > 256 || strings.ContainsRune(tok, 0) {
		return errors.New("invalid sudo rule token")
	}
	if strings.EqualFold(tok, "ALL") {
		return errors.New("sudo rule must not contain ALL")
	}
	if strings.HasPrefix(tok, "{") || strings.HasSuffix(tok, "}") {
		if !strings.HasPrefix(tok, "{") || !strings.HasSuffix(tok, "}") || len(tok) < 3 {
			return errors.New("malformed sudo placeholder")
		}
		name := tok[1 : len(tok)-1]
		if !cliImpParamPattern.MatchString(name) {
			return errors.New("invalid sudo placeholder name")
		}
		p, ok := c.Params[name]
		if !ok || len(p.Enum) == 0 {
			return errors.New("sudo placeholder requires enum param")
		}
		return nil
	}
	if !cliImportSudoValueTokenValid(tok) {
		return errors.New("invalid sudo rule token")
	}
	if err := cliImportValidateSudoArgToken(tok); err != nil {
		return err
	}
	return nil
}

func cliImportValidateSudoArgToken(tok string) error {
	if tok == "." || tok == ".." {
		return errors.New("sudo rule path token must be canonical")
	}
	if strings.ContainsAny(tok, `/\`) && !cliImportPathCanonical(tok) {
		return errors.New("sudo rule path token must be canonical")
	}
	if cliImportForbiddenSudoArgToken(cliImportBase(tok)) {
		return errors.New("sudo rule forbids shell, interpreter or wrapper token")
	}
	return nil
}

func cliImportSudoExeBase(base string) string {
	return strings.TrimSuffix(strings.ToLower(base), ".exe")
}

var cliImportSudoArgExactNames = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "mksh": true, "ash": true, "yash": true, "fish": true, "csh": true, "tcsh": true,
	"xargs": true, "nice": true, "chrt": true, "setsid": true, "start-stop-daemon": true, "run-parts": true,
	"systemd-inhibit": true, "systemd-run": true, "systemd-cat": true, "pkexec": true, "timeout": true, "nohup": true,
	"env": true, "sudo": true, "su": true, "doas": true, "chroot": true, "setpriv": true, "runuser": true,
	"nsenter": true, "unshare": true, "stdbuf": true, "ionice": true, "taskset": true, "flock": true, "watch": true,
	"parallel": true, "find": true, "make": true, "gmake": true, "sed": true, "tar": true, "zip": true, "unzip": true,
	"less": true, "more": true, "man": true, "vim": true, "vi": true, "nano": true, "emacs": true, "crontab": true,
	"at": true, "batch": true, "screen": true, "tmux": true, "script": true, "expect": true, "socat": true, "nc": true,
	"ncat": true, "netcat": true, "curl": true, "wget": true, "strace": true, "ltrace": true, "fakeroot": true,
	"firejail": true, "bwrap": true, "proot": true, "uv": true, "uvx": true, "gradle": true, "mvn": true, "sbt": true,
	"rake": true, "bundle": true, "emerge": true, "snap": true, "flatpak": true, "opkg": true, "zypper": true,
	"pacman": true, "erl": true, "escript": true, "iex": true, "groovy": true, "ghci": true, "runghc": true,
	"runhaskell": true,
	"python":     true, "perl": true, "ruby": true, "php": true, "node": true, "lua": true, "rscript": true, "julia": true,
	"tclsh": true, "wish": true, "pwsh": true, "powershell": true, "cmd": true, "deno": true, "bun": true, "awk": true,
	"gawk": true, "mawk": true, "nawk": true, "java": true, "go": true, "dotnet": true, "pip": true, "npm": true,
	"npx": true, "yarn": true, "pnpm": true, "poetry": true, "pdm": true, "composer": true, "cargo": true, "rustc": true,
	"rustup": true, "swift": true, "gem": true, "dpkg": true, "rpm": true, "apt": true, "apt-get": true, "apt-cache": true,
	"apt-mark": true, "apt-config": true, "apt-key": true, "yum": true, "dnf": true, "apk": true, "brew": true,
	"conda": true, "mamba": true, "micromamba": true, "elixir": true, "erlang": true, "r": true, "busybox": true,
	"toybox": true, "nix": true, "nix-shell": true, "nix-build": true, "nix-env": true, "nix-store": true, "guix": true,
}

func cliImportForbiddenSudoArgToken(base string) bool {
	b := cliImportSudoExeBase(base)
	if cliImportSudoArgExactNames[b] {
		return true
	}
	if cliImportSudoArgVersionOrVariant(b) {
		return true
	}
	return cliImportSudoArgShellVersion(b)
}

func cliImportSudoArgVersionOrVariant(b string) bool {
	families := []string{
		"busybox", "toybox", "python", "perl", "ruby", "php", "node", "lua", "rscript", "julia",
		"tclsh", "wish", "pwsh", "powershell", "awk", "gawk", "mawk", "nawk", "java", "go", "pip",
		"npm", "npx", "yarn", "pnpm", "dotnet", "dpkg", "rpm", "apt", "yum", "dnf", "apk", "gem",
		"cargo", "composer", "conda", "mamba", "micromamba", "brew", "poetry", "pdm", "swift", "rustc",
		"rustup", "nix", "guix", "snap", "flatpak", "opkg", "zypper", "pacman", "elixir", "erlang",
		"groovy", "r",
	}
	for _, f := range families {
		if !strings.HasPrefix(b, f) {
			continue
		}
		rest := b[len(f):]
		if cliImportSudoDigitsDots(rest) {
			return true
		}
		if (f == "busybox" || f == "toybox") && cliImportSudoBusyboxVariant(rest) {
			return true
		}
	}
	return false
}

func cliImportSudoArgShellVersion(b string) bool {
	shells := []string{"sh", "bash", "zsh", "dash", "ksh", "mksh", "ash", "yash", "fish", "csh", "tcsh"}
	for _, s := range shells {
		if strings.HasPrefix(b, s+"-") && cliImportSudoDigitsDots(b[len(s)+1:]) {
			return true
		}
	}
	return false
}

func cliImportSudoDigitsDots(s string) bool {
	if s == "" {
		return false
	}
	dot := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			dot = false
			continue
		}
		if c == '.' && i > 0 && i < len(s)-1 && !dot {
			dot = true
			continue
		}
		return false
	}
	return !dot
}

func cliImportSudoBusyboxVariant(rest string) bool {
	switch rest {
	case "-suid", "-nosuid", ".suid", ".nosuid", "-static", ".static", "-dynamic", "-musl", "-glibc":
		return true
	}
	return false
}

func cliImportForbiddenSudoExe(base string) bool {
	b := cliImportSudoExeBase(base)
	switch b {
	case "sh", "bash", "zsh", "dash", "ksh", "mksh", "ash", "yash", "fish", "csh", "tcsh",
		"xargs", "nice", "chrt", "setsid", "start-stop-daemon", "run-parts", "systemd-inhibit",
		"systemd-run", "systemd-cat", "pkexec", "timeout", "nohup", "env", "sudo", "su", "doas",
		"chroot", "setpriv", "runuser", "nsenter", "unshare", "stdbuf", "ionice", "taskset",
		"flock", "watch", "parallel", "find", "make", "gmake", "sed", "ssh", "scp", "rsync", "tar",
		"zip", "unzip", "less", "more", "man", "vim", "vi", "nano", "emacs", "git", "docker",
		"podman", "kubectl", "crontab", "at", "batch", "screen", "tmux", "script", "expect",
		"socat", "nc", "ncat", "netcat", "curl", "wget",
		"go", "r", "strace", "ltrace", "fakeroot", "firejail", "bwrap", "proot", "uv", "uvx",
		"gradle", "mvn", "sbt", "rake", "bundle", "nix", "guix", "emerge", "snap", "flatpak",
		"erl", "escript", "iex":
		return true
	}
	prefixes := []string{
		"busybox", "toybox", "python", "perl", "ruby", "php", "node", "lua", "rscript", "julia",
		"tclsh", "wish", "pwsh", "powershell", "cmd", "deno", "bun", "awk", "gawk", "mawk", "nawk",
		"java", "pip", "npm", "npx", "yarn", "pnpm", "dotnet", "dpkg", "rpm", "apt", "yum", "dnf",
		"apk", "gem", "cargo", "composer", "conda", "mamba", "micromamba", "brew", "poetry", "pdm",
		"swift", "rustc", "rustup", "nix", "guix", "snap", "flatpak", "opkg", "zypper", "pacman",
		"elixir", "erlang", "groovy", "ghci", "runghc", "runhaskell",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(b, p) {
			return true
		}
	}
	return false
}

func cliImportExpandSudoRules(c *cliImportCommand) ([][]string, error) {
	out := [][]string{}
	for _, rule := range c.Sudo.Rules {
		expanded, err := cliImportExpandOneSudoRule(c, rule)
		if err != nil {
			return nil, err
		}
		out = append(out, expanded...)
		if len(out) > 128 {
			return nil, errors.New("sudo rules exceed expansion limit")
		}
	}
	return out, nil
}

func cliImportSudoTokenValues(c *cliImportCommand, tok string) ([]string, error) {
	if !strings.HasPrefix(tok, "{") || !strings.HasSuffix(tok, "}") {
		return []string{tok}, nil
	}
	name := tok[1 : len(tok)-1]
	p, ok := c.Params[name]
	if !ok || len(p.Enum) == 0 {
		return nil, errors.New("sudo placeholder requires enum param")
	}
	return p.Enum, nil
}

func cliImportSudoExpandedValueValid(idx int, v string) bool {
	if idx == 0 {
		return cliImportSudoExecTokenValid(v)
	}
	return cliImportSudoValueTokenValid(v)
}

func cliImportValidateExpandedSudoValue(idx int, v string) error {
	if !cliImportSudoExpandedValueValid(idx, v) {
		return errors.New("sudo rule expanded value invalid")
	}
	if idx == 0 {
		if !cliImportPathCanonical(v) || cliImportForbiddenSudoExe(cliImportBase(v)) {
			return errors.New("sudo rule expanded value invalid")
		}
		return nil
	}
	return cliImportValidateSudoArgToken(v)
}

func cliImportExpandOneSudoRule(c *cliImportCommand, rule []string) ([][]string, error) {
	acc := [][]string{{}}
	for idx, tok := range rule {
		values, err := cliImportSudoTokenValues(c, tok)
		if err != nil {
			return nil, err
		}
		next := make([][]string, 0, len(acc)*len(values))
		for _, prefix := range acc {
			for _, v := range values {
				if err := cliImportValidateExpandedSudoValue(idx, v); err != nil {
					return nil, err
				}
				row := append([]string(nil), prefix...)
				row = append(row, v)
				next = append(next, row)
			}
		}
		acc = next
	}
	return acc, nil
}

func cliImportSudoRuleTokensSafe(rule []string) bool {
	for i, tok := range rule {
		if i == 0 {
			if !cliImportSudoExecTokenValid(tok) || !cliImportPathCanonical(tok) {
				return false
			}
			if cliImportForbiddenSudoExe(cliImportBase(tok)) {
				return false
			}
			continue
		}
		if !cliImportSudoValueTokenValid(tok) {
			return false
		}
		if cliImportValidateSudoArgToken(tok) != nil {
			return false
		}
	}
	return true
}

func cliImportSudoersContent(p *plan) string {
	if p.cliImport == nil {
		return ""
	}
	lines := []string{}
	seen := map[string]bool{}
	for _, c := range p.cliImport.Manifest.CLICommands {
		if c.Sudo == nil || !c.Sudo.Enabled {
			continue
		}
		expanded, err := cliImportExpandSudoRules(&c)
		if err != nil {
			return ""
		}
		runas := c.Sudo.User
		if runas == "" {
			runas = "root"
		}
		for _, rule := range expanded {
			if len(rule) == 0 || !cliImportSudoRuleTokensSafe(rule) {
				return ""
			}
			line := "agentos-tp ALL=(" + runas + ") NOPASSWD: " + strings.Join(rule, " ")
			if !seen[line] {
				seen[line] = true
				lines = append(lines, line)
			}
		}
	}
	sort.Strings(lines)
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

func cliKnownCapability(name string) bool {
	switch name {
	case "CAP_CHOWN", "CAP_DAC_OVERRIDE", "CAP_DAC_READ_SEARCH", "CAP_FOWNER", "CAP_FSETID",
		"CAP_KILL", "CAP_SETGID", "CAP_SETUID", "CAP_SETPCAP", "CAP_LINUX_IMMUTABLE",
		"CAP_NET_BIND_SERVICE", "CAP_NET_BROADCAST", "CAP_NET_ADMIN", "CAP_NET_RAW",
		"CAP_IPC_LOCK", "CAP_IPC_OWNER", "CAP_SYS_MODULE", "CAP_SYS_RAWIO", "CAP_SYS_CHROOT",
		"CAP_SYS_PTRACE", "CAP_SYS_PACCT", "CAP_SYS_ADMIN", "CAP_SYS_BOOT", "CAP_SYS_NICE",
		"CAP_SYS_RESOURCE", "CAP_SYS_TIME", "CAP_SYS_TTY_CONFIG", "CAP_MKNOD", "CAP_LEASE",
		"CAP_AUDIT_WRITE", "CAP_AUDIT_CONTROL", "CAP_SETFCAP", "CAP_MAC_OVERRIDE", "CAP_MAC_ADMIN",
		"CAP_SYSLOG", "CAP_WAKE_ALARM", "CAP_BLOCK_SUSPEND", "CAP_AUDIT_READ", "CAP_PERFMON",
		"CAP_BPF", "CAP_CHECKPOINT_RESTORE":
		return true
	}
	return false
}

func cliImportValidatePath(c *cliImportCommand) error {
	exe := c.Executable
	if exe == "" || len(exe) > 1024 || strings.ContainsRune(exe, 0) || strings.ContainsAny(exe, "\r\n") {
		return errors.New("invalid executable path")
	}
	if !cliImportPathCanonical(exe) {
		return errors.New("executable must be a canonical absolute path")
	}
	if !cliImpSHA256Pattern.MatchString(c.ExecutableSHA256) {
		return errors.New("executable_sha256 must be 64 lowercase hex characters")
	}
	if c.Cwd == "" || len(c.Cwd) > 1024 || strings.ContainsRune(c.Cwd, 0) || strings.ContainsAny(c.Cwd, "\r\n") {
		return errors.New("invalid cwd")
	}
	if !cliImportPathCanonical(c.Cwd) {
		return errors.New("cwd must be a canonical absolute path")
	}
	return nil
}

func cliImportPathControlFree(p string) bool {
	for i := 0; i < len(p); i++ {
		if p[i] < 0x20 || p[i] == 0x7f {
			return false
		}
	}
	return true
}

func cliImportPathValidChars(p string) bool {
	if p == "" || len(p) > 1024 || strings.ContainsRune(p, 0) || strings.ContainsAny(p, "\r\n*?") || strings.Contains(p, "..") || !cliImportPathControlFree(p) {
		return false
	}
	return true
}

func cliImportPathCanonical(p string) bool {
	if !cliImportPathValidChars(p) {
		return false
	}
	if strings.HasPrefix(p, "/") {
		if strings.Contains(p, `\`) {
			return false
		}
		return cliImportPathSegmentsCanonical(p, "/")
	}
	if len(p) < 3 || p[1] != ':' || (p[2] != '\\' && p[2] != '/') {
		return false
	}
	return cliImportDrivePathCanonical(p)
}

func cliImportDrivePathCanonical(p string) bool {
	sep := p[2:3]
	other := "/"
	if sep == "/" {
		other = `\`
	}
	if strings.Contains(p[3:], other) {
		return false
	}
	if len(p) > 3 && strings.HasPrefix(p[3:], sep) {
		return false
	}
	return cliImportPathSegmentsCanonical(p[2:], sep)
}

func cliImportPathSegmentsCanonical(rest string, sep string) bool {
	if rest == sep {
		return true
	}
	if !strings.HasPrefix(rest, sep) || strings.HasSuffix(rest, sep) {
		return false
	}
	for _, part := range strings.Split(rest[1:], sep) {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func cliImportValidateSubcommands(c *cliImportCommand) error {
	if len(c.AllowedSubcommands) > 32 {
		return errors.New("too many allowed_subcommands")
	}
	seen := map[string]bool{}
	for _, s := range c.AllowedSubcommands {
		if !cliImpSubPattern.MatchString(s) {
			return errors.New("invalid allowed_subcommands entry")
		}
		if seen[s] {
			return errors.New("duplicate allowed_subcommands entry")
		}
		seen[s] = true
	}
	if c.Subcommand != "" && (!cliImpSubPattern.MatchString(c.Subcommand) || !seen[c.Subcommand]) {
		return errors.New("subcommand must be listed in allowed_subcommands")
	}
	return nil
}

func cliImportValidateLimits(c *cliImportCommand) error {
	if c.TimeoutMs < 1 || c.TimeoutMs > 300000 {
		return errors.New("timeout_ms must be within 1..300000")
	}
	if c.MaxOutputBytes < 1 || c.MaxOutputBytes > 4<<20 {
		return errors.New("max_output_bytes must be within 1..4194304")
	}
	if c.StdinMode != "" && c.StdinMode != "none" {
		return errors.New("stdin_mode must be none")
	}
	if len(c.Rollback) > 512 {
		return errors.New("rollback description too long")
	}
	return nil
}

func cliImportValidateEnvRedact(c *cliImportCommand) error {
	if len(c.EnvAllowlist) > 32 {
		return errors.New("too many env_allowlist entries")
	}
	seen := map[string]bool{}
	for _, name := range c.EnvAllowlist {
		if !cliImpEnvPattern.MatchString(name) {
			return errors.New("invalid env_allowlist entry")
		}
		if seen[name] {
			return errors.New("duplicate env_allowlist entry")
		}
		seen[name] = true
	}
	if len(c.RedactPatterns) > 16 {
		return errors.New("too many redact_patterns")
	}
	for _, pat := range c.RedactPatterns {
		if len(pat) > 256 {
			return errors.New("redact pattern too long")
		}
		if _, err := regexp.Compile(pat); err != nil {
			return errors.New("invalid redact pattern")
		}
	}
	return nil
}

func cliImportValidateArgs(c *cliImportCommand) error {
	if len(c.ArgTemplate) > 32 {
		return errors.New("too many arg_template entries")
	}
	if len(c.Params) > 32 {
		return errors.New("too many params")
	}
	used, err := cliImportCollectPlaceholders(c.ArgTemplate)
	if err != nil {
		return err
	}
	if err := cliImportValidateParamDefinitions(c.Params, used); err != nil {
		return err
	}
	return cliImportCheckPlaceholdersDefined(used, c.Params)
}

func cliImportCollectPlaceholders(tokens []string) (map[string]bool, error) {
	used := map[string]bool{}
	for _, tok := range tokens {
		name, isPlaceholder, err := cliImportParseArgToken(tok)
		if err != nil {
			return nil, err
		}
		if isPlaceholder {
			used[name] = true
		}
	}
	return used, nil
}

func cliImportParseArgToken(tok string) (string, bool, error) {
	if len(tok) > 256 || strings.ContainsRune(tok, 0) || strings.ContainsAny(tok, "\r\n") {
		return "", false, errors.New("invalid arg_template token")
	}
	isOpen := strings.HasPrefix(tok, "{")
	isClose := strings.HasSuffix(tok, "}")
	if isOpen || isClose {
		if !isOpen || !isClose || len(tok) < 3 {
			return "", false, errors.New("malformed arg_template placeholder")
		}
		name := tok[1 : len(tok)-1]
		if strings.ContainsAny(name, "{}") || !cliImpParamPattern.MatchString(name) {
			return "", false, errors.New("invalid arg_template placeholder name")
		}
		return name, true, nil
	}
	if strings.TrimSpace(tok) == "" {
		return "", false, errors.New("empty arg_template literal")
	}
	return "", false, nil
}

func cliImportValidateParamDefinitions(params map[string]cliImportParam, used map[string]bool) error {
	for name, p := range params {
		if !cliImpParamPattern.MatchString(name) {
			return fmt.Errorf("invalid param name %q", name)
		}
		if !used[name] {
			return fmt.Errorf("param %q is not referenced in arg_template", name)
		}
		if err := cliImportValidateParamSchema(p); err != nil {
			return fmt.Errorf("param %q: %w", name, err)
		}
	}
	return nil
}

func cliImportCheckPlaceholdersDefined(used map[string]bool, params map[string]cliImportParam) error {
	for name := range used {
		if _, ok := params[name]; !ok {
			return fmt.Errorf("placeholder {%s} has no param schema", name)
		}
	}
	return nil
}

func cliImportValidateParamSchema(p cliImportParam) error {
	var err error
	switch p.Type {
	case "string":
		err = cliImportValidateStringParam(p)
	case "integer", "number":
		err = cliImportValidateNumberParam(p)
	case "boolean":
		if p.Pattern != "" || p.MaxLength != nil || p.Min != nil || p.Max != nil {
			err = errors.New("boolean param has unsupported constraints")
		}
	default:
		return errors.New("param type must be string, integer, number or boolean")
	}
	if err != nil {
		return err
	}
	if len(p.Enum) > 64 {
		return errors.New("enum too large")
	}
	for _, ev := range p.Enum {
		if eerr := cliImportValidateEnumText(p, ev); eerr != nil {
			return eerr
		}
	}
	return nil
}

func cliImportValidateStringParam(p cliImportParam) error {
	if p.Min != nil || p.Max != nil {
		return errors.New("string param must not set min/max")
	}
	if p.MaxLength != nil && (*p.MaxLength < 1 || *p.MaxLength > 4096) {
		return errors.New("max_length must be within 1..4096")
	}
	if p.Pattern == "" {
		return nil
	}
	if len(p.Pattern) > 256 {
		return errors.New("pattern too long")
	}
	if _, err := regexp.Compile(p.Pattern); err != nil {
		return errors.New("invalid pattern")
	}
	return nil
}

func cliImportValidateNumberParam(p cliImportParam) error {
	if p.Pattern != "" || p.MaxLength != nil {
		return errors.New("numeric param must not set pattern or max_length")
	}
	if p.Min != nil && p.Max != nil && *p.Min > *p.Max {
		return errors.New("min greater than max")
	}
	return nil
}

func cliImportValidateEnumText(p cliImportParam, ev string) error {
	switch p.Type {
	case "string":
		maxLen := 256
		if p.MaxLength != nil {
			maxLen = *p.MaxLength
		}
		if len(ev) > maxLen {
			return errors.New("enum value exceeds max_length")
		}
		if p.Pattern != "" {
			re, err := regexp.Compile(p.Pattern)
			if err != nil || !re.MatchString(ev) {
				return errors.New("enum value does not match pattern")
			}
		}
	case "integer":
		if _, err := strconv.ParseInt(ev, 10, 64); err != nil {
			return errors.New("integer enum value invalid")
		}
	case "number":
		if _, err := strconv.ParseFloat(ev, 64); err != nil {
			return errors.New("number enum value invalid")
		}
	case "boolean":
		if ev != "true" && ev != "false" {
			return errors.New("boolean enum value invalid")
		}
	}
	return nil
}

func cliImportValidatePolicy(c *cliImportCommand) error {
	switch c.SideEffect {
	case "read_only":
		return cliImportValidateReadOnlyPolicy(c)
	case "reversible_write", "irreversible_write":
		return cliImportValidateWritePolicy(c)
	default:
		return errors.New("side_effect must be read_only, reversible_write or irreversible_write")
	}
}

func cliImportValidateReadOnlyPolicy(c *cliImportCommand) error {
	if c.Sensitivity != "S0" && c.Sensitivity != "S1" {
		return errors.New("read_only command sensitivity must be S0 or S1")
	}
	if c.Approval != "" && c.Approval != "none" {
		return errors.New("read_only command approval must be none")
	}
	if c.Confirm {
		return errors.New("read_only command must not require confirm")
	}
	return nil
}

func cliImportValidateWritePolicy(c *cliImportCommand) error {
	if c.Sensitivity != "S2" && c.Sensitivity != "S3" {
		return errors.New("write command sensitivity must be S2 or S3")
	}
	if c.Approval != "per_call" && c.Approval != "double" {
		return errors.New("write command approval must be per_call or double")
	}
	return cliImportValidateWriteApproval(c)
}

func cliImportValidateWriteApproval(c *cliImportCommand) error {
	if c.SideEffect == "irreversible_write" && c.Approval != "double" {
		return errors.New("irreversible_write requires approval double")
	}
	if c.Sensitivity == "S3" && c.Approval != "double" {
		return errors.New("S3 write command requires approval double")
	}
	if (c.SideEffect == "irreversible_write" || c.Sensitivity == "S3" || c.Approval == "double") && !c.Confirm {
		return errors.New("double or irreversible write command requires confirm=true")
	}
	return nil
}
