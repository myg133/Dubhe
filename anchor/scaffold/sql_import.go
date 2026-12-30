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
	ID                 string                    `json:"id"`
	SkillID            string                    `json:"skill_id,omitempty"`
	Name               string                    `json:"name,omitempty"`
	Description        string                    `json:"description,omitempty"`
	Engine             string                    `json:"engine,omitempty"`
	SQL                string                    `json:"sql"`
	Params             map[string]sqlImportParam `json:"params,omitempty"`
	Mode               string                    `json:"mode"`
	SideEffect         string                    `json:"side_effect"`
	Sensitivity        string                    `json:"sensitivity"`
	Approval           string                    `json:"approval,omitempty"`
	Confirm            bool                      `json:"confirm,omitempty"`
	RowLimit           int                       `json:"row_limit"`
	ColumnLimit        int                       `json:"column_limit"`
	StatementTimeoutMs int                       `json:"statement_timeout_ms"`
	MaxAffectedRows    int                       `json:"max_affected_rows,omitempty"`
	SensitiveColumns   []string                  `json:"sensitive_columns,omitempty"`
	Idempotent         *bool                     `json:"idempotent,omitempty"`
	Rollback           string                    `json:"rollback,omitempty"`
}

type sqlImportManifest struct {
	Driver       string              `json:"driver"`
	DSNEnv       string              `json:"dsn_env"`
	SQLTemplates []sqlImportTemplate `json:"sql_templates"`
}

type sqlImportPlan struct {
	Manifest    sqlImportManifest
	Raw         []byte
	Tools       []ToolDef
	Contracts   map[string]ToolContract
	Drafts      []SkillDraft
	Warnings    []string
	TemplateIDs []string
}

var (
	sqlImpIDPattern     = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,63}$`)
	sqlImpSkillPattern  = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)
	sqlImpDriverPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)
	sqlImpEnvPattern    = regexp.MustCompile(`^[A-Z][A-Z0-9_]{3,63}$`)
	sqlImpParamPattern  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	sqlImpColumnPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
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
	if len(plan.Drafts) > 0 {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("sql templates generated %d draft skill(s) with sensitivity_confirmed=false; they are blocked by LINT-10 until confirmed", len(plan.Drafts)))
	}
	return plan, nil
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
	return base + "（SQL 模板 " + t.ID + "；" + t.Mode + "；" + t.Sensitivity + "）"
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
	outputs := "结构化结果集（columns、rows，敏感列脱敏为 [REDACTED]）与 evidence（statement_id、params_digest、row_count、column_count、elapsed_ms）"
	if !readOnly {
		approvalText := "逐条审批"
		if t.Approval == "double" {
			approvalText = "双人审批 + 强确认"
		}
		sideText = "写操作：" + toolName + "（" + strings.ToUpper(t.SideEffect) + "，" + t.Sensitivity + "，需人工" + approvalText + " + 幂等键）；敏感度与 side_effects 待人工确认"
		outputs = "受影响行数与 evidence（statement_id、params_digest、affected_rows、max_affected_rows、elapsed_ms）"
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
	return SkillDraft{
		SkillID: skillID, Version: "1.0.0", Name: truncateRunes(name, 120),
		Purpose: truncateRunes(desc, 300),
		Summary: truncateRunes("SQL 模板草稿："+desc+"；仅执行受控模板目录中声明的语句，敏感度与权限需人工确认后方可发布（sensitivity_confirmed=false）。", 3500),
		Inputs:  inputs, Outputs: outputs, SideEffects: sideText,
		Permissions: []string{permission}, Sensitivity: t.Sensitivity,
		BoundTools: []string{toolName}, Category: "sql-template",
		Tags: []string{"sql", "draft", tag}, ProcedureParams: procParams,
		SkillMD: sqlImportSkillMD(t, toolName, inputs, readOnly), Confirmed: false, Draft: true,
	}
}

func sqlImportSkillMD(t sqlImportTemplate, toolName, inputs string, readOnly bool) string {
	desc := t.Description
	if desc == "" {
		desc = t.Name
	}
	if desc == "" {
		desc = "执行受控 SQL 模板 " + t.ID
	}
	var b strings.Builder
	b.WriteString("# SQL 模板草稿：" + t.ID + "（" + toolName + "）\n\n")
	b.WriteString("## 何时使用\n\n" + desc + "。本技能由 SQL 模板清单自动生成的草稿，人工确认前不得发布。\n\n")
	b.WriteString("## 输入\n\n" + inputs + "\n\n")
	b.WriteString("## 流程\n\n1. 调用 `" + toolName + "`，参数来自事件上下文。\n2. 读取结构化结果与 evidence 字段并汇报。\n\n")
	b.WriteString("## 边界\n\n")
	b.WriteString("- 仅执行受控模板目录中声明的 SQL 模板；模板外语句、自由 SQL、多语句、注释与 DDL 一律拒绝。\n")
	b.WriteString("- 参数只能经命名占位符绑定，结果集受 row_limit/column_limit 约束，超限拒绝；查询超时强制取消；敏感列脱敏。\n")
	b.WriteString("- 敏感度候选为 " + t.Sensitivity + "；请按业务后果核对并设置 `sensitivity_confirmed: true`。\n")
	if readOnly {
		b.WriteString("- 只读模板在只读事务中执行；无审批、无副作用。\n\n")
		b.WriteString("## 只读说明\n\n- 只读操作：无审批、无幂等键、无副作用。\n- 敏感度 " + t.Sensitivity + "：结果按 sensitive_columns 脱敏。\n")
	} else {
		b.WriteString("- 写模板按既有敏感度与审批口径走治理关口，不在锚侧绕过审批；写操作需幂等键并以事务限制影响行数。\n")
		b.WriteString("- 回滚：" + sqlImportWriteRollback(t) + "；影子模式：先在 shadow_read 只读运行并核对审计后再放开写。\n\n")
		b.WriteString("## 只读说明\n\n- 本技能为写操作草稿：需人工确认敏感度、回滚语义与审批要求。\n")
	}
	return b.String()
}

func sqlImportValidateManifest(m *sqlImportManifest) error {
	if len(m.SQLTemplates) > 100 {
		return errors.New("too many sql templates")
	}
	if m.Driver != "" && !sqlImpDriverPattern.MatchString(m.Driver) {
		return errors.New("invalid driver")
	}
	if m.DSNEnv != "" && !sqlImpEnvPattern.MatchString(m.DSNEnv) {
		return errors.New("invalid dsn_env")
	}
	if len(m.SQLTemplates) == 0 {
		return nil
	}
	if m.Driver == "" {
		return errors.New("driver is required")
	}
	if m.DSNEnv == "" {
		return errors.New("dsn_env is required")
	}
	seen := map[string]bool{}
	for i := range m.SQLTemplates {
		t := &m.SQLTemplates[i]
		if err := sqlImportValidateTemplate(t); err != nil {
			return fmt.Errorf("template %q: %w", t.ID, err)
		}
		if seen[t.ID] {
			return fmt.Errorf("duplicate template id %q", t.ID)
		}
		seen[t.ID] = true
	}
	return nil
}

func sqlImportValidateTemplate(t *sqlImportTemplate) error {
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
	tokens, err := sqlImportScan(t.SQL)
	if err != nil {
		return err
	}
	if err := sqlImportValidateStatement(t, tokens); err != nil {
		return err
	}
	return sqlImportValidateParams(t, tokens)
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
	return nil
}

type sqlImpToken struct {
	kind string
	text string
}

var sqlImpDDL = map[string]bool{
	"CREATE": true, "ALTER": true, "DROP": true, "TRUNCATE": true,
	"GRANT": true, "REVOKE": true, "ATTACH": true, "DETACH": true,
	"VACUUM": true, "PRAGMA": true, "COPY": true, "CALL": true,
	"DO": true, "EXECUTE": true, "MERGE": true,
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
	if c == ';' {
		return errors.New("sql must not contain semicolon")
	}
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
	words := sqlImpWords(tokens)
	if len(words) == 0 {
		return errors.New("sql statement is empty")
	}
	if err := sqlImportCheckForbiddenWords(words); err != nil {
		return err
	}
	if t.Mode == "read_only" {
		return sqlImportValidateReadOnlySQL(words)
	}
	return sqlImportValidateWriteSQL(words)
}

func sqlImportCheckForbiddenWords(words []string) error {
	for _, w := range words {
		if sqlImpEscape[w] {
			return fmt.Errorf("sql uses forbidden keyword or function %s", w)
		}
		if sqlImpDDL[w] {
			return fmt.Errorf("sql must not contain DDL keyword %s", w)
		}
	}
	return nil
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

func sqlImportValidateWriteSQL(words []string) error {
	if words[0] != "INSERT" && words[0] != "UPDATE" && words[0] != "DELETE" {
		return errors.New("write template must start with INSERT, UPDATE or DELETE")
	}
	if words[0] != "UPDATE" && words[0] != "DELETE" {
		return nil
	}
	for _, w := range words {
		if w == "WHERE" {
			return nil
		}
	}
	return errors.New("update/delete template requires WHERE clause")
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
