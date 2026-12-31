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

type sqlImportParam struct {
	Type        string   `json:"type"`
	Pattern     string   `json:"pattern,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	MaxLength   *int     `json:"max_length,omitempty"`
	Description string   `json:"description,omitempty"`
}

type sqlImportTemplate struct {
	ID                  string                    `json:"id"`
	SkillID             string                    `json:"skill_id,omitempty"`
	Name                string                    `json:"name,omitempty"`
	Description         string                    `json:"description,omitempty"`
	Engine              string                    `json:"engine,omitempty"`
	SQL                 string                    `json:"sql"`
	Params              map[string]sqlImportParam `json:"params,omitempty"`
	Mode                string                    `json:"mode"`
	SideEffect          string                    `json:"side_effect"`
	Sensitivity         string                    `json:"sensitivity"`
	Approval            string                    `json:"approval,omitempty"`
	Confirm             bool                      `json:"confirm,omitempty"`
	RowLimit            int                       `json:"row_limit"`
	ColumnLimit         int                       `json:"column_limit"`
	StatementTimeoutMs  int                       `json:"statement_timeout_ms"`
	MaxAffectedRows     int                       `json:"max_affected_rows,omitempty"`
	SensitiveColumns    []string                  `json:"sensitive_columns,omitempty"`
	Idempotent          *bool                     `json:"idempotent,omitempty"`
	Rollback            string                    `json:"rollback,omitempty"`
	AllowMultiStatement bool                      `json:"allow_multi_statement,omitempty"`
	AllowDDL            bool                      `json:"allow_ddl,omitempty"`
	AllowProcedure      bool                      `json:"allow_procedure,omitempty"`
	AllowCopy           bool                      `json:"allow_copy,omitempty"`
	Columns             []string                  `json:"columns,omitempty"`
}

type sqlImportCredential struct {
	Source     string `json:"source"`
	SourceEnv  string `json:"source_env,omitempty"`
	SourceFile string `json:"source_file,omitempty"`
	Delivery   string `json:"delivery"`
	TargetEnv  string `json:"target_env,omitempty"`
}

type sqlImportExternal struct {
	Executable       string               `json:"executable"`
	ExecutableSHA256 string               `json:"executable_sha256"`
	ArgTemplate      []string             `json:"arg_template"`
	Cwd              string               `json:"cwd"`
	InputFormat      string               `json:"input_format,omitempty"`
	OutputFormat     string               `json:"output_format"`
	FieldDelimiter   string               `json:"field_delimiter,omitempty"`
	MaxOutputBytes   int                  `json:"max_output_bytes"`
	EnvAllowlist     []string             `json:"env_allowlist,omitempty"`
	RedactPatterns   []string             `json:"redact_patterns,omitempty"`
	Credential       *sqlImportCredential `json:"credential"`
}

type sqlImportManifest struct {
	External     *sqlImportExternal  `json:"external,omitempty"`
	SQLTemplates []sqlImportTemplate `json:"sql_templates"`
}

type sqlImportPlan struct {
	Manifest      sqlImportManifest
	Raw           []byte
	Tools         []ToolDef
	Contracts     map[string]ToolContract
	Drafts        []SkillDraft
	Warnings      []string
	TemplateIDs   []string
	AllowedPaths  []string
	CredentialEnv []string
}

var (
	sqlImpIDPattern     = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,63}$`)
	sqlImpSkillPattern  = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)
	sqlImpEnvPattern    = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,63}$`)
	sqlImpParamPattern  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	sqlImpColumnPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	sqlImpSHA256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func parseSQLImport(opts Options) (*sqlImportPlan, error) {
	raw, err := readManifestPath(opts.SQLTemplates)
	if err != nil {
		return nil, err
	}
	var m sqlImportManifest
	if err := decodeStrictJSON(raw, &m); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	if err := sqlImportValidateManifest(&m); err != nil {
		return nil, err
	}
	normalized, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	plan := &sqlImportPlan{Manifest: m, Raw: append(normalized, '\n'), Contracts: map[string]ToolContract{}}
	for _, t := range m.SQLTemplates {
		plan.addTemplate(opts, t)
	}
	if m.External != nil {
		plan.AllowedPaths = sqlImportAllowedPaths(m.External)
		if m.External.Credential != nil && m.External.Credential.Source == "env" {
			plan.CredentialEnv = []string{m.External.Credential.SourceEnv}
		}
	}
	if len(plan.Drafts) > 0 {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("sql templates generated %d draft skill(s) with sensitivity_confirmed=false; they are blocked by LINT-10 until confirmed", len(plan.Drafts)))
	}
	return plan, nil
}

func sqlImportAllowedPaths(ext *sqlImportExternal) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(path string) {
		dir := sqlImportDir(path)
		if dir == "" || seen[dir] {
			return
		}
		seen[dir] = true
		out = append(out, dir)
	}
	add(ext.Executable)
	if ext.Credential != nil && ext.Credential.Source == "file" {
		add(ext.Credential.SourceFile)
	}
	sort.Strings(out)
	return out
}

func sqlImportDir(p string) string {
	idx := strings.LastIndexAny(p, `/\`)
	if idx < 0 {
		return ""
	}
	if idx == 0 {
		return p[:1]
	}
	if idx == 2 && len(p) > 2 && p[1] == ':' {
		return p[:idx+1]
	}
	return p[:idx]
}

func (p *sqlImportPlan) addTemplate(opts Options, t sqlImportTemplate) {
	readOnly := t.Mode == "read_only"
	toolName := opts.System + "." + t.ID
	permission := opts.System + "." + t.ID + ".execute"
	p.TemplateIDs = append(p.TemplateIDs, t.ID)
	p.Tools = append(p.Tools, ToolDef{
		Name: toolName, Description: sqlImportToolDescription(t), InputSchema: sqlImportInputSchema(t.Params),
		Annotations: readOnlyAnnotations(readOnly), Kind: "sql_template", ReadOnly: readOnly,
	})
	p.Contracts[toolName] = sqlImportContract(t, toolName, permission)
	p.Drafts = append(p.Drafts, sqlImportSkillDraft(opts, t, toolName, permission, readOnly))
}

func sqlImportEnabledCapabilities(t sqlImportTemplate) []string {
	out := []string{}
	if t.AllowMultiStatement {
		out = append(out, "multi_statement")
	}
	if t.AllowDDL {
		out = append(out, "ddl")
	}
	if t.AllowProcedure {
		out = append(out, "procedure")
	}
	if t.AllowCopy {
		out = append(out, "copy")
	}
	return out
}

func sqlImportToolDescription(t sqlImportTemplate) string {
	base := t.Description
	if base == "" {
		base = t.Name
	}
	if base == "" {
		base = "执行受控 SQL 模板 " + t.ID
	}
	if len([]rune(base)) > 160 {
		base = truncateRunes(base, 160)
	}
	extra := ""
	if caps := sqlImportEnabledCapabilities(t); len(caps) > 0 {
		extra = "；显式能力 " + strings.Join(caps, ",")
	}
	return base + "（SQL 模板 " + t.ID + "；" + t.Mode + "；" + t.Sensitivity + extra + "）"
}

func sqlImportContract(t sqlImportTemplate, toolName, permission string) ToolContract {
	readOnly := t.Mode == "read_only"
	rollback := "none（只读）"
	sideEffect := t.SideEffect
	idempotent := true
	tags := []string{"sql", "read"}
	if !readOnly {
		rollback = sqlImportWriteRollback(t)
		idempotent = false
		if t.Idempotent != nil {
			idempotent = *t.Idempotent
		}
		tags = []string{"sql", "write"}
	}
	tags = append(tags, sqlImportEnabledCapabilities(t)...)
	_ = toolName
	return ToolContract{
		Permissions: []string{permission}, Sensitivity: t.Sensitivity, Rollback: rollback,
		SideEffect: sideEffect, Idempotent: idempotent, Tags: tags,
	}
}

func sqlImportWriteRollback(t sqlImportTemplate) string {
	if strings.TrimSpace(t.Rollback) != "" {
		return t.Rollback
	}
	if t.SideEffect == "irreversible_write" {
		return "none（不可逆写：需人工对账与补偿；锚不自动回滚）"
	}
	return "none（可逆写：由流程重新操作覆盖；锚不自动回滚）"
}

func sqlImportParamNames(params map[string]sqlImportParam) []string {
	names := make([]string, 0, len(params))
	for name := range params {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func sqlImportInputSchema(params map[string]sqlImportParam) map[string]any {
	props := map[string]any{}
	req := sqlImportParamNames(params)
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

func sqlImportSkillDraft(opts Options, t sqlImportTemplate, toolName, permission string, readOnly bool) SkillDraft {
	names := sqlImportParamNames(t.Params)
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
	sideText := "只读：" + toolName + "（READ_ONLY，" + t.Sensitivity + "，无审批、无副作用）"
	outputs := "结构化结果集（columns、rows，敏感列脱敏为 [REDACTED]）与 evidence（statement_id、params_digest、row_count、column_count、executable_sha256、elapsed_ms）"
	if !readOnly {
		approvalText := "逐条审批"
		if t.Approval == "double" {
			approvalText = "双人审批 + 强确认"
		}
		sideText = "写操作：" + toolName + "（" + strings.ToUpper(t.SideEffect) + "，" + t.Sensitivity + "，需人工" + approvalText + " + 幂等键）；敏感度与 side_effects 待人工确认"
		outputs = "受影响行数与 evidence（statement_id、params_digest、affected_rows、max_affected_rows、executable_sha256、elapsed_ms）"
	}
	if caps := sqlImportEnabledCapabilities(t); len(caps) > 0 {
		sideText += "；显式开启能力：" + strings.Join(caps, "、") + "（已按模板 opt-in 并走高敏审批）"
	}
	desc := t.Description
	if desc == "" {
		desc = t.Name
	}
	if desc == "" {
		desc = "执行 SQL 模板 " + t.ID
	}
	skillID := t.SkillID
	if skillID == "" {
		skillID = t.ID
	}
	name := t.Name
	if name == "" {
		name = t.ID
	}
	tag := "read"
	if !readOnly {
		tag = "write"
	}
	tags := []string{"sql", "draft", tag}
	tags = append(tags, sqlImportEnabledCapabilities(t)...)
	return SkillDraft{
		SkillID: skillID, Version: "1.0.0", Name: truncateRunes(name, 120),
		Purpose: truncateRunes(desc, 300),
		Summary: truncateRunes("SQL 模板草稿："+desc+"；经外部 CLI/代理执行器执行受控模板，固定 argv、不走 shell、凭据不经命令行参数；敏感度与权限需人工确认后方可发布（sensitivity_confirmed=false）。", 3500),
		Inputs:  inputs, Outputs: outputs, SideEffects: sideText,
		Permissions: []string{permission}, Sensitivity: t.Sensitivity,
		BoundTools: []string{toolName}, Category: "sql-template",
		Tags: tags, ProcedureParams: procParams,
		SkillMD: sqlImportSkillMD(t, toolName, inputs, readOnly), Confirmed: false, Draft: true,
	}
}

func sqlImportSkillMD(t sqlImportTemplate, toolName, inputs string, readOnly bool) string {
	desc := t.Description
	if desc == "" {
		desc = t.Name
	}
	if desc == "" {
		desc = "执行 SQL 模板 " + t.ID
	}
	var b strings.Builder
	b.WriteString("# SQL 模板草稿：" + t.ID + "（" + toolName + "）\n\n")
	b.WriteString("## 何时使用\n\n" + desc + "。本技能由 SQL 模板清单自动生成的草稿，人工确认前不得发布。\n\n")
	b.WriteString("## 输入\n\n" + inputs + "\n\n")
	b.WriteString("## 流程\n\n1. 调用 `" + toolName + "`，参数来自事件上下文。\n2. 读取结构化结果与 evidence 字段并汇报。\n\n")
	b.WriteString("## 边界\n\n")
	b.WriteString("- 仅执行受控模板目录中声明且在策略白名单内的 SQL 模板；模板外语句、自由 SQL 与注释一律拒绝。\n")
	b.WriteString("- 由外部 CLI 或代理执行器经固定 argv 直接 exec（不经 shell）落地；凭据只经受保护凭据文件、环境变量白名单或固定 stdin 注入，不经命令行参数，不落审计、日志、清单与错误信息。\n")
	b.WriteString("- 输出按声明格式（csv/lines/json）解析并受行数/列数/输出字节上限与超时约束，解析失败、超时与超限一律 fail-closed 并返回可区分原因码。\n")
	b.WriteString("- 参数只能经命名占位符绑定；多语句、DDL、存储过程与 COPY 默认拒绝，仅模板显式开启且需高敏审批。\n")
	b.WriteString("- 敏感度候选为 " + t.Sensitivity + "；请按业务后果核对并设置 `sensitivity_confirmed: true`。\n")
	if caps := sqlImportEnabledCapabilities(t); len(caps) > 0 {
		b.WriteString("- 本模板显式开启能力：" + strings.Join(caps, "、") + "；请核对审批级别、回滚语义与数据库账号权限。\n")
	}
	if readOnly {
		b.WriteString("- 只读模板按只读语义执行；无审批、无副作用。\n\n")
		b.WriteString("## 只读说明\n\n- 只读操作：无审批、无幂等键、无副作用。\n- 敏感度 " + t.Sensitivity + "：结果按 sensitive_columns 脱敏。\n")
	} else {
		b.WriteString("- 写模板按既有敏感度与审批口径走治理关口，不在锚侧绕过审批；写操作需幂等键并声明 max_affected_rows。\n")
		b.WriteString("- 回滚：" + sqlImportWriteRollback(t) + "；影子模式：先在 shadow_read 只读运行并核对审计后再放开写。\n\n")
		b.WriteString("## 只读说明\n\n- 本技能为写操作草稿：需人工确认敏感度、回滚语义与审批要求。\n")
	}
	return b.String()
}

func sqlImportValidateManifest(m *sqlImportManifest) error {
	if len(m.SQLTemplates) > 100 {
		return errors.New("too many sql templates")
	}
	if m.External != nil {
		if err := sqlImportValidateExternal(m.External); err != nil {
			return err
		}
	}
	if len(m.SQLTemplates) == 0 {
		return nil
	}
	if m.External == nil {
		return errors.New("external executor is required")
	}
	seen := map[string]bool{}
	for i := range m.SQLTemplates {
		t := &m.SQLTemplates[i]
		if err := sqlImportValidateTemplate(t, m.External.OutputFormat); err != nil {
			return fmt.Errorf("template %q: %w", t.ID, err)
		}
		if seen[t.ID] {
			return fmt.Errorf("duplicate template id %q", t.ID)
		}
		seen[t.ID] = true
	}
	return nil
}

func sqlImportValidateExternal(ext *sqlImportExternal) error {
	if err := sqlImportValidateExternalCommand(ext); err != nil {
		return err
	}
	if err := sqlImportValidateExternalCredential(ext); err != nil {
		return err
	}
	return sqlImportValidateExternalEnvRedact(ext)
}

func sqlImportValidateExternalCommand(ext *sqlImportExternal) error {
	if err := sqlImportValidateExternalExecutable(ext); err != nil {
		return err
	}
	if err := sqlImportValidateExternalArgs(ext); err != nil {
		return err
	}
	return sqlImportValidateExternalFormats(ext)
}

func sqlImportValidateExternalExecutable(ext *sqlImportExternal) error {
	if ext.Executable == "" || len(ext.Executable) > 1024 || !cliImportPathCanonical(ext.Executable) {
		return errors.New("executable must be a canonical absolute path")
	}
	if sqlImpForbiddenExe(cliImportBase(ext.Executable)) {
		return errors.New("executable must not be a shell, interpreter or wrapper")
	}
	if !sqlImpSHA256Pattern.MatchString(ext.ExecutableSHA256) {
		return errors.New("executable_sha256 must be 64 lowercase hex characters")
	}
	return nil
}

func sqlImportValidateExternalArgs(ext *sqlImportExternal) error {
	if len(ext.ArgTemplate) > 32 {
		return errors.New("too many arg_template entries")
	}
	for _, tok := range ext.ArgTemplate {
		if err := sqlImportValidateArgToken(tok); err != nil {
			return err
		}
	}
	return nil
}

func sqlImportValidateExternalFormats(ext *sqlImportExternal) error {
	if ext.Cwd == "" || len(ext.Cwd) > 1024 || !cliImportPathCanonical(ext.Cwd) {
		return errors.New("cwd must be a canonical absolute path")
	}
	if ext.InputFormat == "" {
		ext.InputFormat = "sql"
	}
	if ext.InputFormat != "sql" && ext.InputFormat != "json" {
		return errors.New("input_format must be sql or json")
	}
	if ext.OutputFormat != "csv" && ext.OutputFormat != "lines" && ext.OutputFormat != "json" {
		return errors.New("output_format must be csv, lines or json")
	}
	if err := sqlImportValidateDelimiter(ext); err != nil {
		return err
	}
	if ext.MaxOutputBytes < 1 || ext.MaxOutputBytes > 4<<20 {
		return errors.New("max_output_bytes must be within 1..4194304")
	}
	if ext.Credential == nil {
		return errors.New("credential is required")
	}
	return nil
}

func sqlImportValidateDelimiter(ext *sqlImportExternal) error {
	if ext.OutputFormat != "lines" {
		if ext.FieldDelimiter != "" {
			return errors.New("field_delimiter only applies to lines output_format")
		}
		return nil
	}
	if ext.FieldDelimiter == "" {
		ext.FieldDelimiter = "|"
	}
	if ext.FieldDelimiter != "\t" && ext.FieldDelimiter != "," && ext.FieldDelimiter != "|" && ext.FieldDelimiter != ";" {
		return errors.New("field_delimiter must be tab, comma, pipe or semicolon")
	}
	return nil
}

func sqlImportValidateArgToken(tok string) error {
	if len(tok) > 256 || strings.ContainsRune(tok, 0) || strings.ContainsAny(tok, "\r\n") {
		return errors.New("invalid arg_template token")
	}
	if strings.TrimSpace(tok) == "" {
		return errors.New("empty arg_template literal")
	}
	if strings.ContainsAny(tok, "{}") {
		return errors.New("arg_template tokens must be fixed literals")
	}
	if sqlImportSensitiveArgToken(tok) {
		return errors.New("arg_template must not contain credential flags")
	}
	return nil
}

func sqlImportSensitiveArgToken(tok string) bool {
	lower := strings.ToLower(tok)
	for _, bad := range []string{"password", "passwd", "secret", "token", "credential", "api_key", "apikey", "pgpassword", "mysql_pwd", "sqlcmdpassword"} {
		if strings.Contains(lower, bad) {
			return true
		}
	}
	if lower == "-p" || (strings.HasPrefix(lower, "-p") && len(lower) > 2 && !sqlImportDigitsOnly(lower[2:])) {
		return true
	}
	return false
}

func sqlImportDigitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func sqlImportValidateExternalCredential(ext *sqlImportExternal) error {
	c := ext.Credential
	if c == nil {
		return errors.New("credential is required")
	}
	if c.Source != "env" && c.Source != "file" {
		return errors.New("credential source must be env or file")
	}
	if c.Delivery != "env" && c.Delivery != "stdin" {
		return errors.New("credential delivery must be env or stdin")
	}
	if err := sqlImportValidateCredentialSource(c); err != nil {
		return err
	}
	return sqlImportValidateCredentialDelivery(ext, c)
}

func sqlImportValidateCredentialSource(c *sqlImportCredential) error {
	if c.Source == "env" {
		if c.SourceFile != "" {
			return errors.New("credential source_file only applies to source=file")
		}
		if !sqlImpEnvPattern.MatchString(c.SourceEnv) {
			return errors.New("invalid credential source_env")
		}
		return nil
	}
	if c.SourceEnv != "" {
		return errors.New("credential source_env only applies to source=env")
	}
	if !cliImportPathCanonical(c.SourceFile) {
		return errors.New("credential source_file must be a canonical absolute path")
	}
	return nil
}

func sqlImportValidateCredentialDelivery(ext *sqlImportExternal, c *sqlImportCredential) error {
	if c.Delivery == "env" {
		if !sqlImpEnvPattern.MatchString(c.TargetEnv) {
			return errors.New("invalid credential target_env")
		}
		return nil
	}
	if c.TargetEnv != "" {
		return errors.New("credential target_env only applies to delivery=env")
	}
	if ext.InputFormat != "json" {
		return errors.New("credential delivery stdin requires input_format json")
	}
	return nil
}

func sqlImportValidateExternalEnvRedact(ext *sqlImportExternal) error {
	if len(ext.EnvAllowlist) > 32 {
		return errors.New("too many env_allowlist entries")
	}
	seen := map[string]bool{}
	for _, name := range ext.EnvAllowlist {
		if !sqlImpEnvPattern.MatchString(name) {
			return errors.New("invalid env_allowlist entry")
		}
		if sqlImpSensitiveEnvName(name) {
			return errors.New("env_allowlist must not contain credential entries")
		}
		if seen[name] {
			return errors.New("duplicate env_allowlist entry")
		}
		seen[name] = true
		if ext.Credential != nil && (name == ext.Credential.SourceEnv || name == ext.Credential.TargetEnv) {
			return errors.New("env_allowlist must not overlap credential env")
		}
	}
	if len(ext.RedactPatterns) > 16 {
		return errors.New("too many redact_patterns")
	}
	for _, pat := range ext.RedactPatterns {
		if pat == "" || len(pat) > 256 {
			return errors.New("invalid redact pattern")
		}
		if _, err := regexp.Compile(pat); err != nil {
			return errors.New("invalid redact pattern")
		}
	}
	return nil
}

func sqlImpSensitiveEnvName(name string) bool {
	upper := strings.ToUpper(name)
	for _, bad := range []string{"PASSWORD", "PASSWD", "SECRET", "TOKEN", "CREDENTIAL", "APIKEY", "API_KEY", "PRIVATE_KEY", "ACCESS_KEY", "MYSQL_PWD", "PGPASSFILE", "DSN"} {
		if strings.Contains(upper, bad) {
			return true
		}
	}
	return strings.HasSuffix(upper, "_KEY") || strings.HasSuffix(upper, "_PASS")
}

func sqlImportValidateTemplate(t *sqlImportTemplate, outputFormat string) error {
	if err := sqlImportValidateIdentity(t); err != nil {
		return err
	}
	if err := sqlImportValidateEngineSQL(t); err != nil {
		return err
	}
	if err := sqlImportValidateLimits(t); err != nil {
		return err
	}
	if err := sqlImportValidatePolicy(t); err != nil {
		return err
	}
	if err := sqlImportValidateExtendedPolicy(t, outputFormat); err != nil {
		return err
	}
	tokens, err := sqlImportScan(t.SQL)
	if err != nil {
		return err
	}
	if err := sqlImportValidateStatement(t, tokens); err != nil {
		return err
	}
	return sqlImportValidateParams(t, tokens)
}

func sqlImportValidateExtendedPolicy(t *sqlImportTemplate, outputFormat string) error {
	if err := sqlImportValidateTemplateColumns(t, outputFormat); err != nil {
		return err
	}
	if !t.AllowMultiStatement && !t.AllowDDL && !t.AllowProcedure && !t.AllowCopy {
		return nil
	}
	if t.Mode != "write" {
		return errors.New("extended capability opt-in requires write mode")
	}
	if t.AllowDDL || t.AllowProcedure || t.AllowCopy {
		if t.SideEffect != "irreversible_write" || t.Sensitivity != "S3" || t.Approval != "double" || !t.Confirm {
			return errors.New("ddl, procedure or copy opt-in requires irreversible_write, S3, approval double and confirm=true")
		}
	}
	return nil
}

func sqlImportValidateTemplateColumns(t *sqlImportTemplate, outputFormat string) error {
	if len(t.Columns) > 0 {
		if outputFormat != "lines" || t.Mode != "read_only" {
			return errors.New("columns only allowed for lines output_format read_only templates")
		}
		if len(t.Columns) > t.ColumnLimit {
			return errors.New("columns exceed column_limit")
		}
		if len(t.Columns) > 256 {
			return errors.New("too many columns")
		}
		seen := map[string]bool{}
		for _, c := range t.Columns {
			if !sqlImpColumnPattern.MatchString(c) {
				return errors.New("invalid columns entry")
			}
			lower := strings.ToLower(c)
			if seen[lower] {
				return errors.New("duplicate columns entry")
			}
			seen[lower] = true
		}
	}
	if outputFormat == "lines" && t.Mode == "read_only" && len(t.Columns) == 0 {
		return errors.New("read_only lines template requires columns")
	}
	return nil
}

func sqlImportValidateIdentity(t *sqlImportTemplate) error {
	if !sqlImpIDPattern.MatchString(t.ID) {
		return errors.New("id must match ^[a-z][a-z0-9_-]{1,63}$")
	}
	if t.SkillID != "" && !sqlImpSkillPattern.MatchString(t.SkillID) {
		return errors.New("invalid skill_id")
	}
	if t.Mode != "read_only" && t.Mode != "write" {
		return errors.New("mode must be read_only or write")
	}
	return nil
}

func sqlImportValidateEngineSQL(t *sqlImportTemplate) error {
	if t.Engine == "" {
		t.Engine = "postgres"
	}
	if t.Engine != "postgres" && t.Engine != "mysql" && t.Engine != "sqlite" {
		return errors.New("engine must be postgres, mysql or sqlite")
	}
	if strings.TrimSpace(t.SQL) == "" || len(t.SQL) > 8192 {
		return errors.New("sql is required and limited to 8192 bytes")
	}
	return nil
}

func sqlImportValidateLimits(t *sqlImportTemplate) error {
	if t.RowLimit < 1 || t.RowLimit > 1000 {
		return errors.New("row_limit must be within 1..1000")
	}
	if t.ColumnLimit < 1 || t.ColumnLimit > 256 {
		return errors.New("column_limit must be within 1..256")
	}
	if t.StatementTimeoutMs < 1 || t.StatementTimeoutMs > 60000 {
		return errors.New("statement_timeout_ms must be within 1..60000")
	}
	return nil
}

func sqlImportValidatePolicy(t *sqlImportTemplate) error {
	if err := sqlImportValidateSensitiveColumns(t); err != nil {
		return err
	}
	switch t.SideEffect {
	case "read_only":
		return sqlImportValidateReadOnlyPolicy(t)
	case "reversible_write", "irreversible_write":
		return sqlImportValidateWritePolicy(t)
	default:
		return errors.New("side_effect must be read_only, reversible_write or irreversible_write")
	}
}

func sqlImportValidateSensitiveColumns(t *sqlImportTemplate) error {
	if len(t.SensitiveColumns) > 32 {
		return errors.New("too many sensitive_columns")
	}
	cols := map[string]bool{}
	for _, col := range t.SensitiveColumns {
		if !sqlImpColumnPattern.MatchString(col) {
			return errors.New("invalid sensitive column name")
		}
		lower := strings.ToLower(col)
		if cols[lower] {
			return errors.New("duplicate sensitive column")
		}
		cols[lower] = true
	}
	return nil
}

func sqlImportValidateReadOnlyPolicy(t *sqlImportTemplate) error {
	if t.Mode != "read_only" {
		return errors.New("read_only side_effect requires read_only mode")
	}
	if t.Sensitivity != "S0" && t.Sensitivity != "S1" {
		return errors.New("read_only template sensitivity must be S0 or S1")
	}
	if t.Approval != "" && t.Approval != "none" {
		return errors.New("read_only template approval must be none")
	}
	if t.MaxAffectedRows != 0 || t.Confirm {
		return errors.New("read_only template must not set max_affected_rows or confirm")
	}
	return nil
}

func sqlImportValidateWritePolicy(t *sqlImportTemplate) error {
	if err := sqlImportValidateWriteBasics(t); err != nil {
		return err
	}
	return sqlImportValidateWriteApproval(t)
}

func sqlImportValidateWriteBasics(t *sqlImportTemplate) error {
	if t.Mode != "write" {
		return errors.New("write side_effect requires write mode")
	}
	if t.Sensitivity != "S2" && t.Sensitivity != "S3" {
		return errors.New("write template sensitivity must be S2 or S3")
	}
	if t.Approval != "per_call" && t.Approval != "double" {
		return errors.New("write template approval must be per_call or double")
	}
	if t.MaxAffectedRows < 1 || t.MaxAffectedRows > 100000 {
		return errors.New("write template requires max_affected_rows in 1..100000")
	}
	return nil
}

func sqlImportValidateWriteApproval(t *sqlImportTemplate) error {
	if t.SideEffect == "irreversible_write" && t.Approval != "double" {
		return errors.New("irreversible_write requires approval double")
	}
	if t.Sensitivity == "S3" && t.Approval != "double" {
		return errors.New("S3 write template requires approval double")
	}
	if (t.SideEffect == "irreversible_write" || t.Sensitivity == "S3" || t.Approval == "double") && !t.Confirm {
		return errors.New("double or irreversible write template requires confirm=true")
	}
	if len(t.Rollback) > 512 {
		return errors.New("rollback description too long")
	}
	return nil
}

type sqlImpToken struct {
	kind string
	text string
}

var sqlImpDDL = map[string]bool{
	"CREATE": true, "ALTER": true, "DROP": true, "TRUNCATE": true,
	"GRANT": true, "REVOKE": true, "ATTACH": true, "DETACH": true,
	"VACUUM": true, "PRAGMA": true, "MERGE": true,
}

var sqlImpProcedure = map[string]bool{
	"CALL": true, "DO": true, "EXECUTE": true, "EXEC": true,
}

var sqlImpCopy = map[string]bool{
	"COPY": true,
}

var sqlImpEscape = map[string]bool{
	"PG_READ_FILE": true, "PG_LS_DIR": true, "LO_IMPORT": true, "LO_EXPORT": true,
	"DBLINK": true, "XP_CMDSHELL": true, "PG_TERMINATE_BACKEND": true, "PG_CANCEL_BACKEND": true,
}

var sqlImpReadOnlyForbidden = map[string]bool{
	"INSERT": true, "UPDATE": true, "DELETE": true, "INTO": true, "RETURNING": true,
	"NEXTVAL": true, "SETVAL": true,
}

func sqlImpWordStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func sqlImpWordRune(c byte) bool {
	return sqlImpWordStart(c) || (c >= '0' && c <= '9')
}

func sqlImportScan(src string) ([]sqlImpToken, error) {
	var tokens []sqlImpToken
	i := 0
	for i < len(src) {
		tok, next, ok, err := sqlImportScanStep(src, i)
		if err != nil {
			return nil, err
		}
		if ok {
			tokens = append(tokens, tok)
		}
		i = next
	}
	return tokens, nil
}

func sqlImpSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

func sqlImportScanStep(src string, i int) (sqlImpToken, int, bool, error) {
	c := src[i]
	if sqlImpSpace(c) {
		return sqlImpToken{}, i + 1, false, nil
	}
	if c == ';' {
		return sqlImpToken{kind: "semi", text: ";"}, i + 1, true, nil
	}
	if err := sqlImpRejectMarker(src, i); err != nil {
		return sqlImpToken{}, 0, false, err
	}
	if c == '\'' || c == '"' || c == '`' {
		next, err := sqlImpSkipQuoted(src, i, c)
		return sqlImpToken{}, next, false, err
	}
	if c == ':' {
		return sqlImpColonStep(src, i)
	}
	if c == '$' {
		return sqlImpToken{}, 0, false, errors.New("sql must use named parameters")
	}
	if sqlImpWordStart(c) {
		tok, next := sqlImpWordToken(src, i)
		return tok, next, true, nil
	}
	return sqlImpToken{}, i + 1, false, nil
}

func sqlImpRejectMarker(src string, i int) error {
	c := src[i]
	n := len(src)
	if c == '-' && i+1 < n && src[i+1] == '-' {
		return errors.New("sql must not contain comments")
	}
	if (c == '/' && i+1 < n && src[i+1] == '*') || (c == '*' && i+1 < n && src[i+1] == '/') {
		return errors.New("sql must not contain comments")
	}
	return nil
}

func sqlImpColonStep(src string, i int) (sqlImpToken, int, bool, error) {
	n := len(src)
	if i+1 < n && src[i+1] == ':' {
		return sqlImpToken{}, i + 2, false, nil
	}
	if i+1 >= n || !sqlImpWordStart(src[i+1]) {
		return sqlImpToken{}, 0, false, errors.New("invalid placeholder")
	}
	j := i + 1
	for j < n && sqlImpWordRune(src[j]) {
		j++
	}
	return sqlImpToken{kind: "placeholder", text: src[i+1 : j]}, j, true, nil
}

func sqlImpWordToken(src string, i int) (sqlImpToken, int) {
	j := i
	for j < len(src) && sqlImpWordRune(src[j]) {
		j++
	}
	return sqlImpToken{kind: "word", text: strings.ToUpper(src[i:j])}, j
}

func sqlImpSkipQuoted(src string, start int, quote byte) (int, error) {
	i := start + 1
	for i < len(src) {
		if src[i] == quote {
			if i+1 < len(src) && src[i+1] == quote {
				i += 2
				continue
			}
			return i + 1, nil
		}
		i++
	}
	return 0, errors.New("unterminated sql literal")
}

func sqlImpWords(tokens []sqlImpToken) []string {
	out := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if tok.kind == "word" {
			out = append(out, tok.text)
		}
	}
	return out
}

func sqlImportValidateStatement(t *sqlImportTemplate, tokens []sqlImpToken) error {
	stmts, err := sqlImportSplitStatements(tokens, t.AllowMultiStatement)
	if err != nil {
		return err
	}
	for _, st := range stmts {
		if err := sqlImportValidateSingleStatement(t, st); err != nil {
			return err
		}
	}
	return nil
}

func sqlImportSplitStatements(tokens []sqlImpToken, allowMulti bool) ([][]sqlImpToken, error) {
	if !allowMulti {
		for _, tok := range tokens {
			if tok.kind == "semi" {
				return nil, errors.New("sql must not contain semicolon")
			}
		}
		return [][]sqlImpToken{tokens}, nil
	}
	out := [][]sqlImpToken{}
	cur := []sqlImpToken{}
	for _, tok := range tokens {
		if tok.kind == "semi" {
			if len(cur) == 0 {
				return nil, errors.New("empty sql statement")
			}
			out = append(out, cur)
			cur = nil
			continue
		}
		cur = append(cur, tok)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	if len(out) == 0 {
		return nil, errors.New("sql statement is empty")
	}
	return out, nil
}

func sqlImportValidateSingleStatement(t *sqlImportTemplate, tokens []sqlImpToken) error {
	words := sqlImpWords(tokens)
	if len(words) == 0 {
		return errors.New("sql statement is empty")
	}
	for _, w := range words {
		if sqlImpEscape[w] {
			return fmt.Errorf("sql uses forbidden keyword or function %s", w)
		}
		if sqlImpDDL[w] && !t.AllowDDL {
			return fmt.Errorf("sql must not contain DDL keyword %s", w)
		}
		if sqlImpCopy[w] && !t.AllowCopy {
			return errors.New("sql must not contain COPY keyword")
		}
		if sqlImpProcedure[w] && !t.AllowProcedure {
			return fmt.Errorf("sql must not contain procedure keyword %s", w)
		}
	}
	if t.Mode == "read_only" {
		return sqlImportValidateReadOnlySQL(words)
	}
	return sqlImportValidateWriteSQL(t, words)
}

func sqlImportValidateReadOnlySQL(words []string) error {
	if words[0] != "SELECT" && words[0] != "EXPLAIN" {
		return errors.New("read_only template must start with SELECT or EXPLAIN")
	}
	for _, w := range words {
		if w == "ANALYZE" && words[0] == "EXPLAIN" {
			return errors.New("EXPLAIN ANALYZE is forbidden in read_only template")
		}
		if sqlImpReadOnlyForbidden[w] {
			return fmt.Errorf("read_only template must not contain %s", w)
		}
	}
	return nil
}

func sqlImportValidateWriteSQL(t *sqlImportTemplate, words []string) error {
	first := words[0]
	if first == "INSERT" || first == "UPDATE" || first == "DELETE" {
		return sqlImportValidateBasicWrite(first, words)
	}
	return sqlImportValidateExtendedWrite(t, first, words)
}

func sqlImportValidateBasicWrite(first string, words []string) error {
	if first == "INSERT" {
		return nil
	}
	for _, w := range words {
		if w == "WHERE" {
			return nil
		}
	}
	return errors.New("update/delete template requires WHERE clause")
}

func sqlImportValidateExtendedWrite(t *sqlImportTemplate, first string, words []string) error {
	if first == "COPY" && t.AllowCopy {
		for _, w := range words {
			if w == "PROGRAM" {
				return errors.New("sql must not use COPY PROGRAM")
			}
		}
		return nil
	}
	if t.AllowDDL && sqlImpDDL[first] {
		return nil
	}
	if t.AllowProcedure && sqlImpProcedure[first] {
		return nil
	}
	return errors.New("write template must start with INSERT, UPDATE or DELETE")
}

func sqlImportValidateParams(t *sqlImportTemplate, tokens []sqlImpToken) error {
	if len(t.Params) > 32 {
		return errors.New("too many params")
	}
	places := map[string]bool{}
	for _, tok := range tokens {
		if tok.kind == "placeholder" {
			places[tok.text] = true
		}
	}
	for name, p := range t.Params {
		if !sqlImpParamPattern.MatchString(name) {
			return fmt.Errorf("invalid param name %q", name)
		}
		if !places[name] {
			return fmt.Errorf("param %q is not referenced in sql", name)
		}
		if err := sqlImportValidateParamSchema(p); err != nil {
			return fmt.Errorf("param %q: %w", name, err)
		}
	}
	for name := range places {
		if _, ok := t.Params[name]; !ok {
			return fmt.Errorf("placeholder :%s has no param schema", name)
		}
	}
	return nil
}

func sqlImportValidateParamSchema(p sqlImportParam) error {
	var err error
	switch p.Type {
	case "string":
		err = sqlImportValidateStringParam(p)
	case "integer", "number":
		err = sqlImportValidateNumberParam(p)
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
		if eerr := sqlImportValidateEnumText(p, ev); eerr != nil {
			return eerr
		}
	}
	return nil
}

func sqlImportValidateStringParam(p sqlImportParam) error {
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

func sqlImportValidateNumberParam(p sqlImportParam) error {
	if p.Pattern != "" || p.MaxLength != nil {
		return errors.New("numeric param must not set pattern or max_length")
	}
	if p.Min != nil && p.Max != nil && *p.Min > *p.Max {
		return errors.New("min greater than max")
	}
	return nil
}

func sqlImportValidateEnumText(p sqlImportParam, ev string) error {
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

func sqlImpForbiddenExe(base string) bool {
	b := strings.TrimSuffix(strings.ToLower(base), ".exe")
	switch b {
	case "sh", "bash", "zsh", "dash", "ksh", "mksh", "ash", "yash", "fish", "csh", "tcsh",
		"cmd", "powershell", "pwsh", "env", "xargs", "sudo", "su", "doas", "pkexec", "nohup",
		"nice", "chrt", "setsid", "timeout", "chroot", "runuser", "setpriv", "nsenter", "unshare",
		"watch", "parallel", "start-stop-daemon", "run-parts", "make", "gmake", "sed", "tar",
		"zip", "unzip", "less", "more", "man", "vim", "vi", "nano", "emacs", "crontab", "at",
		"batch", "screen", "tmux", "script", "expect", "socat", "nc", "ncat", "netcat", "curl",
		"wget", "ssh", "scp", "rsync", "git", "docker", "podman", "kubectl", "strace", "ltrace",
		"fakeroot", "firejail", "bwrap", "proot", "emerge", "go", "dotnet", "r", "deno", "bun",
		"erl", "escript", "iex", "groovy", "julia", "tclsh", "wish", "guile", "ruby", "php",
		"lua", "awk", "gawk", "mawk", "nawk", "java", "perl", "python", "node":
		return true
	}
	prefixes := []string{
		"busybox", "toybox", "python", "perl", "ruby", "php", "node", "lua", "rscript", "julia",
		"tclsh", "wish", "awk", "gawk", "mawk", "nawk", "java", "pip", "npm", "npx", "yarn",
		"pnpm", "cargo", "rustc", "composer", "conda", "mamba", "micromamba", "brew", "gem",
		"uv", "gradle", "mvn", "sbt", "rake", "bundle", "nix", "snap", "flatpak", "opkg",
		"zypper", "pacman", "apt", "dpkg", "rpm", "yum", "dnf", "apk", "make", "gmake", "sed",
		"tar", "zip", "unzip",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(b, p) {
			return true
		}
	}
	return false
}
