package scaffold

const generatedSQLExecGo = `package anchor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	sqlIDPattern     = regexp.MustCompile({{BT}}^[a-z][a-z0-9_-]{1,63}${{BT}})
	sqlSkillPattern  = regexp.MustCompile({{BT}}^[a-z][a-z0-9._-]{0,63}${{BT}})
	sqlDriverPattern = regexp.MustCompile({{BT}}^[a-z][a-z0-9_]{1,31}${{BT}})
	sqlEnvPattern    = regexp.MustCompile({{BT}}^[A-Z][A-Z0-9_]{3,63}${{BT}})
	sqlParamPattern  = regexp.MustCompile({{BT}}^[a-z][a-z0-9_]{0,63}${{BT}})
	sqlColumnPattern = regexp.MustCompile({{BT}}^[A-Za-z_][A-Za-z0-9_]{0,63}${{BT}})
)

type SQLTemplateParam struct {
	Type        string   {{BT}}json:"type"{{BT}}
	Pattern     string   {{BT}}json:"pattern,omitempty"{{BT}}
	Enum        []string {{BT}}json:"enum,omitempty"{{BT}}
	Min         *float64 {{BT}}json:"min,omitempty"{{BT}}
	Max         *float64 {{BT}}json:"max,omitempty"{{BT}}
	MaxLength   *int     {{BT}}json:"max_length,omitempty"{{BT}}
	Description string   {{BT}}json:"description,omitempty"{{BT}}
}

type SQLTemplate struct {
	ID                 string                      {{BT}}json:"id"{{BT}}
	SkillID            string                      {{BT}}json:"skill_id,omitempty"{{BT}}
	Name               string                      {{BT}}json:"name,omitempty"{{BT}}
	Description        string                      {{BT}}json:"description,omitempty"{{BT}}
	Engine             string                      {{BT}}json:"engine,omitempty"{{BT}}
	SQL                string                      {{BT}}json:"sql"{{BT}}
	Params             map[string]SQLTemplateParam {{BT}}json:"params,omitempty"{{BT}}
	Mode               string                      {{BT}}json:"mode"{{BT}}
	SideEffect         string                      {{BT}}json:"side_effect"{{BT}}
	Sensitivity        string                      {{BT}}json:"sensitivity"{{BT}}
	Approval           string                      {{BT}}json:"approval,omitempty"{{BT}}
	Confirm            bool                        {{BT}}json:"confirm,omitempty"{{BT}}
	RowLimit           int                         {{BT}}json:"row_limit"{{BT}}
	ColumnLimit        int                         {{BT}}json:"column_limit"{{BT}}
	StatementTimeoutMs int                         {{BT}}json:"statement_timeout_ms"{{BT}}
	MaxAffectedRows    int                         {{BT}}json:"max_affected_rows,omitempty"{{BT}}
	SensitiveColumns   []string                    {{BT}}json:"sensitive_columns,omitempty"{{BT}}
	Idempotent         *bool                       {{BT}}json:"idempotent,omitempty"{{BT}}
	Rollback           string                      {{BT}}json:"rollback,omitempty"{{BT}}
}

type SQLManifest struct {
	Driver       string        {{BT}}json:"driver"{{BT}}
	DSNEnv       string        {{BT}}json:"dsn_env"{{BT}}
	SQLTemplates []SQLTemplate {{BT}}json:"sql_templates"{{BT}}
}

type sqlToken struct {
	kind  string
	text  string
	start int
	end   int
}

type sqlPrepared struct {
	Template SQLTemplate
	Query    string
	Order    []string
}

type SQLExecutor struct {
	Manifest  *SQLManifest
	Allowed   map[string]bool
	templates map[string]*sqlPrepared
}

func LoadSQLManifestFile(path string) (*SQLManifest, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > 4<<20 {
		return nil, errors.New("manifest exceeds 4 MiB")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var m SQLManifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("manifest has trailing data")
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

func LoadSQLManifestDir(dir string) (*SQLManifest, error) {
	return LoadSQLManifestFile(filepath.Join(dir, "manifest.json"))
}

func (m *SQLManifest) Validate() error {
	if len(m.SQLTemplates) > 100 {
		return errors.New("too many sql templates")
	}
	if m.Driver != "" && !sqlDriverPattern.MatchString(m.Driver) {
		return errors.New("invalid driver")
	}
	if m.DSNEnv != "" && !sqlEnvPattern.MatchString(m.DSNEnv) {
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
		if err := sqlValidateTemplate(t); err != nil {
			return fmt.Errorf("template %q: %w", t.ID, err)
		}
		if seen[t.ID] {
			return fmt.Errorf("duplicate template id %q", t.ID)
		}
		seen[t.ID] = true
	}
	return nil
}

func sqlValidateTemplate(t *SQLTemplate) error {
	if !sqlIDPattern.MatchString(t.ID) {
		return errors.New("id must match ^[a-z][a-z0-9_-]{1,63}$")
	}
	if t.SkillID != "" && !sqlSkillPattern.MatchString(t.SkillID) {
		return errors.New("invalid skill_id")
	}
	if t.Mode != "read_only" && t.Mode != "write" {
		return errors.New("mode must be read_only or write")
	}
	if t.Engine == "" {
		t.Engine = "postgres"
	}
	if t.Engine != "postgres" && t.Engine != "mysql" && t.Engine != "sqlite" {
		return errors.New("engine must be postgres, mysql or sqlite")
	}
	if strings.TrimSpace(t.SQL) == "" || len(t.SQL) > 8192 {
		return errors.New("sql is required and limited to 8192 bytes")
	}
	if t.RowLimit < 1 || t.RowLimit > 1000 {
		return errors.New("row_limit must be within 1..1000")
	}
	if t.ColumnLimit < 1 || t.ColumnLimit > 256 {
		return errors.New("column_limit must be within 1..256")
	}
	if t.StatementTimeoutMs < 1 || t.StatementTimeoutMs > 60000 {
		return errors.New("statement_timeout_ms must be within 1..60000")
	}
	if err := sqlValidatePolicy(t); err != nil {
		return err
	}
	tokens, err := sqlScanSQL(t.SQL)
	if err != nil {
		return err
	}
	if err := sqlValidateStatement(t, tokens); err != nil {
		return err
	}
	return sqlValidateParams(t, tokens)
}

func sqlValidatePolicy(t *SQLTemplate) error {
	if err := sqlValidateSensitiveColumns(t); err != nil {
		return err
	}
	switch t.SideEffect {
	case "read_only":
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
	case "reversible_write", "irreversible_write":
		return sqlValidateWritePolicy(t)
	default:
		return errors.New("side_effect must be read_only, reversible_write or irreversible_write")
	}
	return nil
}

func sqlValidateWritePolicy(t *SQLTemplate) error {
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

func sqlValidateSensitiveColumns(t *SQLTemplate) error {
	if len(t.SensitiveColumns) > 32 {
		return errors.New("too many sensitive_columns")
	}
	seen := map[string]bool{}
	for _, col := range t.SensitiveColumns {
		if !sqlColumnPattern.MatchString(col) {
			return errors.New("invalid sensitive column name")
		}
		lower := strings.ToLower(col)
		if seen[lower] {
			return errors.New("duplicate sensitive column")
		}
		seen[lower] = true
	}
	return nil
}

func sqlValidateStatement(t *SQLTemplate, tokens []sqlToken) error {
	words := sqlWords(tokens)
	if len(words) == 0 {
		return errors.New("sql statement is empty")
	}
	for _, w := range words {
		if sqlEscapeWords[w] {
			return fmt.Errorf("sql uses forbidden keyword or function %s", w)
		}
		if sqlDDLWords[w] {
			return fmt.Errorf("sql must not contain DDL keyword %s", w)
		}
	}
	if t.Mode == "read_only" {
		return sqlValidateReadOnlyStatement(words)
	}
	return sqlValidateWriteStatement(words)
}

func sqlValidateReadOnlyStatement(words []string) error {
	if words[0] != "SELECT" && words[0] != "EXPLAIN" {
		return errors.New("read_only template must start with SELECT or EXPLAIN")
	}
	if words[0] == "EXPLAIN" {
		for _, w := range words {
			if w == "ANALYZE" {
				return errors.New("EXPLAIN ANALYZE is forbidden in read_only template")
			}
		}
	}
	for _, w := range words {
		if sqlReadOnlyForbidden[w] {
			return fmt.Errorf("read_only template must not contain %s", w)
		}
	}
	return nil
}

func sqlValidateWriteStatement(words []string) error {
	if words[0] != "INSERT" && words[0] != "UPDATE" && words[0] != "DELETE" {
		return errors.New("write template must start with INSERT, UPDATE or DELETE")
	}
	if words[0] == "UPDATE" || words[0] == "DELETE" {
		hasWhere := false
		for _, w := range words {
			if w == "WHERE" {
				hasWhere = true
			}
		}
		if !hasWhere {
			return errors.New("update/delete template requires WHERE clause")
		}
	}
	return nil
}

var sqlDDLWords = map[string]bool{
	"CREATE": true, "ALTER": true, "DROP": true, "TRUNCATE": true,
	"GRANT": true, "REVOKE": true, "ATTACH": true, "DETACH": true,
	"VACUUM": true, "PRAGMA": true, "COPY": true, "CALL": true,
	"DO": true, "EXECUTE": true, "MERGE": true,
}

var sqlEscapeWords = map[string]bool{
	"PG_READ_FILE": true, "PG_LS_DIR": true, "LO_IMPORT": true, "LO_EXPORT": true,
	"DBLINK": true, "XP_CMDSHELL": true, "PG_TERMINATE_BACKEND": true, "PG_CANCEL_BACKEND": true,
}

var sqlReadOnlyForbidden = map[string]bool{
	"INSERT": true, "UPDATE": true, "DELETE": true, "INTO": true, "RETURNING": true,
	"NEXTVAL": true, "SETVAL": true,
}

func sqlWords(tokens []sqlToken) []string {
	out := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if tok.kind == "word" {
			out = append(out, tok.text)
		}
	}
	return out
}

func sqlScanSQL(src string) ([]sqlToken, error) {
	var tokens []sqlToken
	i := 0
	n := len(src)
	for i < n {
		c := src[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			i++
			continue
		}
		if c == ';' {
			return nil, errors.New("sql must not contain semicolon")
		}
		if c == '-' && i+1 < n && src[i+1] == '-' {
			return nil, errors.New("sql must not contain comments")
		}
		if (c == '/' && i+1 < n && src[i+1] == '*') || (c == '*' && i+1 < n && src[i+1] == '/') {
			return nil, errors.New("sql must not contain comments")
		}
		if c == '\'' || c == '"' || c == '{{BT}}' {
			next, err := sqlSkipQuoted(src, i, c)
			if err != nil {
				return nil, err
			}
			i = next
			continue
		}
		if c == ':' {
			if i+1 < n && src[i+1] == ':' {
				i += 2
				continue
			}
			tok, next, err := sqlScanPlaceholder(src, i)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, tok)
			i = next
			continue
		}
		if c == '$' {
			return nil, errors.New("sql must use named parameters")
		}
		if sqlWordStart(c) {
			start := i
			for i < n && sqlWordRune(src[i]) {
				i++
			}
			tokens = append(tokens, sqlToken{kind: "word", text: strings.ToUpper(src[start:i]), start: start, end: i})
			continue
		}
		if c >= '0' && c <= '9' {
			start := i
			for i < n && ((src[i] >= '0' && src[i] <= '9') || src[i] == '.') {
				i++
			}
			tokens = append(tokens, sqlToken{kind: "num", text: src[start:i], start: start, end: i})
			continue
		}
		i++
	}
	return tokens, nil
}

func sqlWordStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func sqlWordRune(c byte) bool {
	return sqlWordStart(c) || (c >= '0' && c <= '9')
}

func sqlSkipQuoted(src string, start int, quote byte) (int, error) {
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

func sqlScanPlaceholder(src string, start int) (sqlToken, int, error) {
	i := start + 1
	if i >= len(src) || !sqlWordStart(src[i]) {
		return sqlToken{}, 0, errors.New("invalid placeholder")
	}
	for i < len(src) && sqlWordRune(src[i]) {
		i++
	}
	return sqlToken{kind: "placeholder", text: src[start+1 : i], start: start, end: i}, i, nil
}

func sqlValidateParams(t *SQLTemplate, tokens []sqlToken) error {
	if len(t.Params) > 32 {
		return errors.New("too many params")
	}
	places := map[string]bool{}
	for _, tok := range tokens {
		if tok.kind == "placeholder" {
			places[tok.text] = true
		}
	}
	for name := range t.Params {
		if !sqlParamPattern.MatchString(name) {
			return fmt.Errorf("invalid param name %q", name)
		}
		if !places[name] {
			return fmt.Errorf("param %q is not referenced in sql", name)
		}
		if err := sqlValidateParamSchema(t.Params[name]); err != nil {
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

func sqlValidateParamSchema(p SQLTemplateParam) error {
	switch p.Type {
	case "string":
		if p.Min != nil || p.Max != nil {
			return errors.New("string param must not set min/max")
		}
		if p.MaxLength != nil && (*p.MaxLength < 1 || *p.MaxLength > 4096) {
			return errors.New("max_length must be within 1..4096")
		}
		if p.Pattern != "" {
			if len(p.Pattern) > 256 {
				return errors.New("pattern too long")
			}
			if _, err := regexp.Compile(p.Pattern); err != nil {
				return errors.New("invalid pattern")
			}
		}
	case "integer", "number":
		if p.Pattern != "" || p.MaxLength != nil {
			return errors.New("numeric param must not set pattern or max_length")
		}
		if p.Min != nil && p.Max != nil && *p.Min > *p.Max {
			return errors.New("min greater than max")
		}
	case "boolean":
		if p.Pattern != "" || p.MaxLength != nil || p.Min != nil || p.Max != nil {
			return errors.New("boolean param has unsupported constraints")
		}
	default:
		return errors.New("param type must be string, integer, number or boolean")
	}
	if len(p.Enum) > 64 {
		return errors.New("enum too large")
	}
	for _, ev := range p.Enum {
		if err := sqlValidateEnumText(p, ev); err != nil {
			return err
		}
	}
	return nil
}

func sqlValidateEnumText(p SQLTemplateParam, ev string) error {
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

func SQLInputSchema(t SQLTemplate) map[string]any {
	props := map[string]any{}
	req := make([]string, 0, len(t.Params))
	for name, p := range t.Params {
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
		req = append(req, name)
	}
	sort.Strings(req)
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(req) > 0 {
		schema["required"] = req
	}
	return schema
}

func NewSQLExecutor(templatesDir string, allowedIDs []string) (*SQLExecutor, error) {
	m, err := LoadSQLManifestDir(templatesDir)
	if err != nil {
		return nil, errors.New("sql_templates_invalid")
	}
	e := &SQLExecutor{Manifest: m, Allowed: map[string]bool{}, templates: map[string]*sqlPrepared{}}
	for _, id := range allowedIDs {
		if id != "" {
			e.Allowed[id] = true
		}
	}
	for i := range m.SQLTemplates {
		t := m.SQLTemplates[i]
		query, order := sqlRewrite(t.SQL, t.Engine)
		e.templates[t.ID] = &sqlPrepared{Template: t, Query: query, Order: order}
	}
	return e, nil
}

func sqlRewrite(src, engine string) (string, []string) {
	tokens, _ := sqlScanSQL(src)
	var b strings.Builder
	order := []string{}
	last := 0
	for _, tok := range tokens {
		if tok.kind != "placeholder" {
			continue
		}
		b.WriteString(src[last:tok.start])
		if engine == "postgres" {
			b.WriteString("$" + strconv.Itoa(len(order)+1))
		} else {
			b.WriteByte('?')
		}
		order = append(order, tok.text)
		last = tok.end
	}
	b.WriteString(src[last:])
	return b.String(), order
}

func (e *SQLExecutor) Execute(templateID string, args map[string]any) (map[string]any, error) {
	if !e.Allowed[templateID] {
		return nil, errors.New("out_of_territory")
	}
	p, ok := e.templates[templateID]
	if !ok {
		return nil, errors.New("template_not_declared")
	}
	bound, norm, err := sqlBindArgs(p.Template, p.Order, args)
	if err != nil {
		return nil, err
	}
	dsn := os.Getenv(e.Manifest.DSNEnv)
	if dsn == "" {
		return nil, errors.New("credential_missing:" + e.Manifest.DSNEnv)
	}
	digest := sqlParamsDigest(norm)
	if p.Template.Mode == "read_only" {
		return e.execSQLRead(p, bound, digest, dsn)
	}
	return e.execSQLWrite(p, bound, digest, dsn)
}

func sqlBindArgs(tpl SQLTemplate, order []string, args map[string]any) ([]any, map[string]any, error) {
	if len(args) > len(tpl.Params) {
		for name := range args {
			if _, ok := tpl.Params[name]; !ok {
				return nil, nil, errors.New("invalid_argument:" + name)
			}
		}
	}
	bound := make([]any, 0, len(order))
	norm := map[string]any{}
	for _, name := range order {
		raw, ok := args[name]
		if !ok || raw == nil {
			return nil, nil, errors.New("missing_argument:" + name)
		}
		val, err := sqlValidateArgValue(name, tpl.Params[name], raw)
		if err != nil {
			return nil, nil, err
		}
		bound = append(bound, val)
		norm[name] = val
	}
	return bound, norm, nil
}

func sqlValidateArgValue(name string, p SQLTemplateParam, raw any) (any, error) {
	if p.Type == "string" {
		s, ok := raw.(string)
		if !ok {
			return nil, errors.New("invalid_argument:" + name)
		}
		maxLen := 256
		if p.MaxLength != nil {
			maxLen = *p.MaxLength
		}
		if len(s) > maxLen || strings.ContainsRune(s, 0) {
			return nil, errors.New("invalid_argument:" + name)
		}
		if p.Pattern != "" {
			re, err := regexp.Compile(p.Pattern)
			if err != nil || !re.MatchString(s) {
				return nil, errors.New("invalid_argument:" + name)
			}
		}
		if len(p.Enum) > 0 && !sqlEnumHas(p.Enum, s) {
			return nil, errors.New("invalid_argument:" + name)
		}
		return s, nil
	}
	if p.Type == "boolean" {
		b, ok := raw.(bool)
		if !ok {
			return nil, errors.New("invalid_argument:" + name)
		}
		if len(p.Enum) > 0 && !sqlEnumHas(p.Enum, strconv.FormatBool(b)) {
			return nil, errors.New("invalid_argument:" + name)
		}
		return b, nil
	}
	f, ok := sqlNumberValue(raw)
	if !ok {
		return nil, errors.New("invalid_argument:" + name)
	}
	if p.Min != nil && f < *p.Min {
		return nil, errors.New("invalid_argument:" + name)
	}
	if p.Max != nil && f > *p.Max {
		return nil, errors.New("invalid_argument:" + name)
	}
	if p.Type == "integer" {
		if math.Trunc(f) != f || f > float64(math.MaxInt64) || f < float64(math.MinInt64) {
			return nil, errors.New("invalid_argument:" + name)
		}
		iv := int64(f)
		if len(p.Enum) > 0 && !sqlEnumHas(p.Enum, strconv.FormatInt(iv, 10)) {
			return nil, errors.New("invalid_argument:" + name)
		}
		return iv, nil
	}
	if len(p.Enum) > 0 && !sqlEnumHas(p.Enum, strconv.FormatFloat(f, 'f', -1, 64)) {
		return nil, errors.New("invalid_argument:" + name)
	}
	return f, nil
}

func sqlNumberValue(raw any) (float64, bool) {
	switch v := raw.(type) {
	case int:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case float32:
		f := float64(v)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case float64:
		return v, !math.IsNaN(v) && !math.IsInf(v, 0)
	default:
		return 0, false
	}
}

func sqlEnumHas(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func sqlParamsDigest(norm map[string]any) string {
	raw, _ := json.Marshal(norm)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func sqlDBError(ctx context.Context, err error, fallback string) error {
	if ctx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded) {
		return errors.New("statement_timeout")
	}
	return errors.New(fallback)
}

func (e *SQLExecutor) execSQLRead(p *sqlPrepared, bound []any, digest, dsn string) (map[string]any, error) {
	db, err := sql.Open(e.Manifest.Driver, dsn)
	if err != nil {
		return nil, errors.New("db_driver_unavailable")
	}
	defer db.Close()
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(p.Template.StatementTimeoutMs)*time.Millisecond)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, sqlDBError(ctx, err, "db_open_failed")
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, p.Query, bound...)
	if err != nil {
		return nil, sqlDBError(ctx, err, "query_failed")
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, errors.New("query_failed")
	}
	if len(cols) > p.Template.ColumnLimit {
		return nil, errors.New("result_column_limit_exceeded")
	}
	resultRows := []map[string]any{}
	for rows.Next() {
		if len(resultRows) >= p.Template.RowLimit {
			return nil, errors.New("result_row_limit_exceeded")
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, sqlDBError(ctx, err, "query_failed")
		}
		resultRows = append(resultRows, sqlRowMap(cols, vals, p.Template.SensitiveColumns))
	}
	if err := rows.Err(); err != nil {
		return nil, sqlDBError(ctx, err, "query_failed")
	}
	elapsed := time.Since(start).Milliseconds()
	evidence := map[string]any{
		"statement_id": p.Template.ID, "mode": "read_only", "params_digest": digest,
		"row_count": len(resultRows), "column_count": len(cols),
		"elapsed_ms": elapsed, "timeout_ms": p.Template.StatementTimeoutMs,
	}
	return map[string]any{
		"template_id": p.Template.ID, "mode": "read_only", "columns": cols,
		"rows": resultRows, "row_count": len(resultRows), "column_count": len(cols),
		"evidence": evidence,
	}, nil
}

func (e *SQLExecutor) execSQLWrite(p *sqlPrepared, bound []any, digest, dsn string) (map[string]any, error) {
	db, err := sql.Open(e.Manifest.Driver, dsn)
	if err != nil {
		return nil, errors.New("db_driver_unavailable")
	}
	defer db.Close()
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(p.Template.StatementTimeoutMs)*time.Millisecond)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, sqlDBError(ctx, err, "db_open_failed")
	}
	res, err := tx.ExecContext(ctx, p.Query, bound...)
	if err != nil {
		_ = tx.Rollback()
		return nil, sqlDBError(ctx, err, "exec_failed")
	}
	affected, err := res.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return nil, errors.New("exec_failed")
	}
	if affected > int64(p.Template.MaxAffectedRows) {
		_ = tx.Rollback()
		return nil, errors.New("max_affected_rows_exceeded")
	}
	if err := tx.Commit(); err != nil {
		return nil, sqlDBError(ctx, err, "commit_failed")
	}
	elapsed := time.Since(start).Milliseconds()
	evidence := map[string]any{
		"statement_id": p.Template.ID, "mode": "write", "params_digest": digest,
		"affected_rows": affected, "max_affected_rows": p.Template.MaxAffectedRows,
		"elapsed_ms": elapsed, "timeout_ms": p.Template.StatementTimeoutMs,
	}
	return map[string]any{
		"template_id": p.Template.ID, "mode": "write", "affected_rows": affected,
		"committed": true, "evidence": evidence,
	}, nil
}

func sqlRowMap(cols []string, vals []any, sensitive []string) map[string]any {
	masked := map[string]bool{}
	for _, c := range sensitive {
		masked[strings.ToLower(c)] = true
	}
	out := map[string]any{}
	for i, c := range cols {
		if masked[strings.ToLower(c)] {
			out[c] = "[REDACTED]"
			continue
		}
		out[c] = sqlExportValue(vals[i])
	}
	return out
}

func sqlExportValue(v any) any {
	switch t := v.(type) {
	case nil:
		return nil
	case []byte:
		return "base64:" + base64.StdEncoding.EncodeToString(t)
	case time.Time:
		return t.UTC().Format(time.RFC3339Nano)
	default:
		return t
	}
}
`

const generatedSQLExecTestGo = `package anchor

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

var sqlTestDriverSeq int

type sqlTestStore struct {
	orders []map[string]any
}

type sqlTestDriver struct {
	store *sqlTestStore
}

func (d *sqlTestDriver) Open(name string) (driver.Conn, error) {
	return &sqlTestConn{store: d.store}, nil
}

type sqlTestPending struct {
	id     string
	column string
	value  any
}

type sqlTestTx struct {
	conn    *sqlTestConn
	pending []sqlTestPending
}

func (t *sqlTestTx) Commit() error {
	for _, p := range t.pending {
		sqlTestApply(t.conn.store, p)
	}
	t.pending = nil
	t.conn.tx = nil
	return nil
}

func (t *sqlTestTx) Rollback() error {
	t.pending = nil
	t.conn.tx = nil
	return nil
}

func sqlTestApply(store *sqlTestStore, p sqlTestPending) {
	for _, row := range store.orders {
		if row["id"] == p.id {
			row[p.column] = p.value
		}
	}
}

type sqlTestConn struct {
	store *sqlTestStore
	tx    *sqlTestTx
}

func (c *sqlTestConn) Prepare(query string) (driver.Stmt, error) {
	return nil, errors.New("prepare not supported")
}

func (c *sqlTestConn) Close() error {
	return nil
}

func (c *sqlTestConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *sqlTestConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx := &sqlTestTx{conn: c}
	c.tx = tx
	return tx, nil
}

func (c *sqlTestConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "FROM slow_items") {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if strings.Contains(query, "FROM orders") {
		return sqlTestQueryOrders(c.store, query, args), nil
	}
	return nil, errors.New("unsupported query")
}

func (c *sqlTestConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if !strings.Contains(query, "UPDATE orders SET status = $1") {
		return nil, errors.New("unsupported exec")
	}
	if len(args) != 2 {
		return nil, errors.New("unexpected arg count")
	}
	value, _ := args[0].Value.(string)
	filter, _ := args[1].Value.(string)
	if c.tx == nil {
		return nil, errors.New("exec outside transaction")
	}
	affected := int64(0)
	if strings.Contains(query, "WHERE id = $2") {
		for _, row := range c.store.orders {
			if row["id"] == filter {
				c.tx.pending = append(c.tx.pending, sqlTestPending{id: filter, column: "status", value: value})
				affected++
			}
		}
		return driver.RowsAffected(affected), nil
	}
	if strings.Contains(query, "WHERE status = $2") {
		for _, row := range c.store.orders {
			if row["status"] == filter {
				id, _ := row["id"].(string)
				c.tx.pending = append(c.tx.pending, sqlTestPending{id: id, column: "status", value: value})
				affected++
			}
		}
		return driver.RowsAffected(affected), nil
	}
	return nil, errors.New("unsupported where")
}

type sqlTestRows struct {
	cols []string
	data [][]driver.Value
	pos  int
}

func (r *sqlTestRows) Columns() []string {
	return r.cols
}

func (r *sqlTestRows) Close() error {
	return nil
}

func (r *sqlTestRows) Next(dest []driver.Value) error {
	if r.pos >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.pos])
	r.pos++
	return nil
}

func sqlTestQueryOrders(store *sqlTestStore, query string, args []driver.NamedValue) *sqlTestRows {
	withPhone := strings.Contains(query, "phone")
	cols := []string{"id", "status"}
	if withPhone {
		cols = []string{"id", "status", "phone"}
	}
	filter, _ := args[0].Value.(string)
	rows := &sqlTestRows{cols: cols}
	for _, row := range store.orders {
		match := false
		if strings.Contains(query, "WHERE id = $1") {
			match = row["id"] == filter
		} else {
			match = row["status"] == filter
		}
		if !match {
			continue
		}
		values := []driver.Value{row["id"], row["status"]}
		if withPhone {
			values = append(values, row["phone"])
		}
		rows.data = append(rows.data, values)
	}
	return rows
}

func sqlTestManifest(driverName string) SQLManifest {
	pat := map[string]SQLTemplateParam{
		"id":     {Type: "string", Pattern: {{BT}}^O-[0-9]{1,4}${{BT}}, MaxLength: sqlTestIntPtr(8), Description: "order id"},
		"status": {Type: "string", Enum: []string{"paid", "cancelled", "refunded"}, MaxLength: sqlTestIntPtr(16)},
	}
	templates := []SQLTemplate{
		{
			ID: "order_lookup", SkillID: "order.lookup", Description: "read one order by id",
			Engine: "postgres", SQL: "SELECT id, status, phone FROM orders WHERE id = :id",
			Params: map[string]SQLTemplateParam{"id": pat["id"]}, Mode: "read_only", SideEffect: "read_only",
			Sensitivity: "S1", RowLimit: 5, ColumnLimit: 5, StatementTimeoutMs: 1000,
			SensitiveColumns: []string{"phone"},
		},
		{
			ID: "order_update", SkillID: "order.update", Description: "update one order status",
			Engine: "postgres", SQL: "UPDATE orders SET status = :status WHERE id = :id",
			Params: map[string]SQLTemplateParam{"status": pat["status"], "id": pat["id"]}, Mode: "write",
			SideEffect: "reversible_write", Sensitivity: "S2", Approval: "per_call", Confirm: true,
			RowLimit: 1, ColumnLimit: 1, StatementTimeoutMs: 1000, MaxAffectedRows: 1,
			Rollback: "none (reversible write: re-apply previous status)",
		},
		{
			ID: "order_by_status", SkillID: "order.list", Description: "list orders by status",
			Engine: "postgres", SQL: "SELECT id, status FROM orders WHERE status = :status",
			Params: map[string]SQLTemplateParam{"status": pat["status"]}, Mode: "read_only", SideEffect: "read_only",
			Sensitivity: "S1", RowLimit: 2, ColumnLimit: 2, StatementTimeoutMs: 1000,
		},
		{
			ID: "order_wide", SkillID: "order.wide", Description: "list orders with phone",
			Engine: "postgres", SQL: "SELECT id, status, phone FROM orders WHERE status = :status",
			Params: map[string]SQLTemplateParam{"status": pat["status"]}, Mode: "read_only", SideEffect: "read_only",
			Sensitivity: "S1", RowLimit: 10, ColumnLimit: 2, StatementTimeoutMs: 1000,
			SensitiveColumns: []string{"phone"},
		},
		{
			ID: "order_slow", SkillID: "order.slow", Description: "slow read for timeout test",
			Engine: "postgres", SQL: "SELECT id FROM slow_items WHERE id = :id",
			Params: map[string]SQLTemplateParam{"id": {Type: "string", MaxLength: sqlTestIntPtr(8)}}, Mode: "read_only",
			SideEffect: "read_only", Sensitivity: "S1", RowLimit: 1, ColumnLimit: 1, StatementTimeoutMs: 50,
		},
		{
			ID: "order_bulk_update", SkillID: "order.bulk", Description: "bulk update by status",
			Engine: "postgres", SQL: "UPDATE orders SET status = :status WHERE status = :from_status",
			Params: map[string]SQLTemplateParam{"status": pat["status"], "from_status": pat["status"]}, Mode: "write",
			SideEffect: "reversible_write", Sensitivity: "S2", Approval: "per_call", Confirm: true,
			RowLimit: 1, ColumnLimit: 1, StatementTimeoutMs: 1000, MaxAffectedRows: 1,
			Rollback: "none (reversible write: re-apply previous status)",
		},
	}
	return SQLManifest{Driver: driverName, DSNEnv: "AGENTOS_TEST_DB_DSN", SQLTemplates: templates}
}

func sqlTestIntPtr(v int) *int {
	return &v
}

func sqlTestWriteManifest(t *testing.T, m SQLManifest) string {
	t.Helper()
	dir := t.TempDir()
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func sqlTestExecutor(t *testing.T) (*SQLExecutor, *sqlTestStore) {
	t.Helper()
	store := &sqlTestStore{orders: []map[string]any{
		{"id": "O-100", "status": "paid", "phone": "13800000000"},
		{"id": "O-200", "status": "paid", "phone": "13900000000"},
		{"id": "O-300", "status": "paid", "phone": "13700000000"},
	}}
	sqlTestDriverSeq++
	name := "anchortest" + strconv.Itoa(sqlTestDriverSeq)
	sql.Register(name, &sqlTestDriver{store: store})
	m := sqlTestManifest(name)
	if verr := m.Validate(); verr != nil {
		t.Fatalf("test manifest invalid: %v", verr)
	}
	dir := sqlTestWriteManifest(t, m)
	allowed := []string{"order_lookup", "order_update", "order_by_status", "order_wide", "order_slow", "order_bulk_update", "ghost"}
	exec, err := NewSQLExecutor(dir, allowed)
	if err != nil {
		t.Fatal(err)
	}
	return exec, store
}

func sqlTestJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSQLExecutorReadAndWrite(t *testing.T) {
	t.Setenv("AGENTOS_TEST_DB_DSN", "stub://user:supersecret@localhost/db")
	exec, store := sqlTestExecutor(t)
	res, err := exec.Execute("order_lookup", map[string]any{"id": "O-100"})
	if err != nil {
		t.Fatalf("read execute failed: %v", err)
	}
	rows, _ := res["rows"].([]map[string]any)
	if len(rows) != 1 || rows[0]["phone"] != "[REDACTED]" || rows[0]["status"] != "paid" {
		t.Fatalf("unexpected read rows: %+v", res["rows"])
	}
	ev, _ := res["evidence"].(map[string]any)
	if ev["statement_id"] != "order_lookup" || ev["row_count"] != 1 {
		t.Fatalf("unexpected read evidence: %+v", ev)
	}
	digest, _ := ev["params_digest"].(string)
	if !strings.HasPrefix(digest, "sha256:") {
		t.Fatalf("params digest missing: %+v", ev)
	}
	raw := sqlTestJSON(t, res)
	if strings.Contains(raw, "supersecret") || strings.Contains(raw, "stub://") {
		t.Fatalf("result leaked connection string: %s", raw)
	}
	if strings.Contains(sqlTestJSON(t, ev), "O-100") {
		t.Fatalf("evidence leaked raw parameter: %+v", ev)
	}
	t.Logf("SQL_POSITIVE_READ %s", raw)
	wres, err := exec.Execute("order_update", map[string]any{"status": "cancelled", "id": "O-200"})
	if err != nil {
		t.Fatalf("write execute failed: %v", err)
	}
	if wres["affected_rows"] != int64(1) || wres["committed"] != true {
		t.Fatalf("unexpected write result: %+v", wres)
	}
	if store.orders[1]["status"] != "cancelled" {
		t.Fatalf("write was not committed: %+v", store.orders[1])
	}
	t.Logf("SQL_POSITIVE_WRITE %s", sqlTestJSON(t, wres))
}

func TestSQLExecutorRejections(t *testing.T) {
	t.Setenv("AGENTOS_TEST_DB_DSN", "stub://user:supersecret@localhost/db")
	exec, store := sqlTestExecutor(t)
	cases := []struct {
		name    string
		id      string
		args    map[string]any
		wantErr string
	}{
		{"undeclared_template", "ghost", map[string]any{}, "template_not_declared"},
		{"out_of_territory", "not_listed", map[string]any{}, "out_of_territory"},
		{"free_sql_argument", "order_lookup", map[string]any{"id": "O-100", "sql": "DELETE FROM orders"}, "invalid_argument:sql"},
		{"pattern_out_of_bounds", "order_lookup", map[string]any{"id": "bad id!"}, "invalid_argument:id"},
		{"length_out_of_bounds", "order_lookup", map[string]any{"id": "O-1234567"}, "invalid_argument:id"},
		{"missing_argument", "order_lookup", map[string]any{}, "missing_argument:id"},
		{"enum_out_of_bounds", "order_update", map[string]any{"status": "hacked", "id": "O-100"}, "invalid_argument:status"},
		{"row_limit", "order_by_status", map[string]any{"status": "paid"}, "result_row_limit_exceeded"},
		{"column_limit", "order_wide", map[string]any{"status": "paid"}, "result_column_limit_exceeded"},
		{"max_affected_rows", "order_bulk_update", map[string]any{"status": "cancelled", "from_status": "paid"}, "max_affected_rows_exceeded"},
	}
	for _, c := range cases {
		_, err := exec.Execute(c.id, c.args)
		if err == nil || err.Error() != c.wantErr {
			t.Fatalf("case %s expected %q, got %v", c.name, c.wantErr, err)
		}
		t.Logf("SQL_NEGATIVE case=%s id=%s err=%v", c.name, c.id, err)
	}
	if store.orders[0]["status"] != "paid" || store.orders[1]["status"] != "paid" || store.orders[2]["status"] != "paid" {
		t.Fatalf("rejected write must rollback: %+v", store.orders)
	}
	started := time.Now()
	_, err := exec.Execute("order_slow", map[string]any{"id": "X"})
	if err == nil || err.Error() != "statement_timeout" {
		t.Fatalf("expected statement_timeout, got %v", err)
	}
	if time.Since(started) > 2*time.Second {
		t.Fatalf("timeout took too long: %s", time.Since(started))
	}
	t.Logf("SQL_NEGATIVE case=statement_timeout id=order_slow err=%v elapsed_ms=%d", err, time.Since(started).Milliseconds())
	t.Setenv("AGENTOS_TEST_DB_DSN", "")
	_, err = exec.Execute("order_lookup", map[string]any{"id": "O-100"})
	if err == nil || err.Error() != "credential_missing:AGENTOS_TEST_DB_DSN" {
		t.Fatalf("expected credential_missing, got %v", err)
	}
	t.Logf("SQL_NEGATIVE case=credential_missing err=%v", err)
}

func TestSQLManifestValidation(t *testing.T) {
	base := func() SQLTemplate {
		return SQLTemplate{
			ID: "t1", Engine: "postgres", SQL: "SELECT id FROM orders WHERE id = :id",
			Params: map[string]SQLTemplateParam{"id": {Type: "string", MaxLength: sqlTestIntPtr(8)}},
			Mode:   "read_only", SideEffect: "read_only", Sensitivity: "S1",
			RowLimit: 10, ColumnLimit: 10, StatementTimeoutMs: 1000,
		}
	}
	bad := []struct {
		name string
		mod  func(*SQLTemplate)
	}{
		{"semicolon", func(t *SQLTemplate) { t.SQL = "SELECT id FROM orders WHERE id = :id;" }},
		{"comment", func(t *SQLTemplate) { t.SQL = "SELECT id FROM orders WHERE id = :id -- bypass" }},
		{"block_comment", func(t *SQLTemplate) { t.SQL = "SELECT /* x */ id FROM orders WHERE id = :id" }},
		{"write_in_read_only", func(t *SQLTemplate) { t.SQL = "UPDATE orders SET status = 'x' WHERE id = :id" }},
		{"ddl_in_write", func(t *SQLTemplate) {
			t.Mode, t.SideEffect, t.Sensitivity, t.Approval, t.MaxAffectedRows, t.Confirm = "write", "reversible_write", "S2", "per_call", 1, true
			t.SQL = "DROP TABLE orders"
		}},
		{"write_without_approval", func(t *SQLTemplate) {
			t.Mode, t.SideEffect, t.Sensitivity, t.MaxAffectedRows = "write", "reversible_write", "S2", 1
			t.SQL = "UPDATE orders SET status = 'x' WHERE id = :id"
		}},
		{"write_without_where", func(t *SQLTemplate) {
			t.Mode, t.SideEffect, t.Sensitivity, t.Approval, t.MaxAffectedRows, t.Confirm = "write", "reversible_write", "S2", "per_call", 1, true
			t.SQL = "UPDATE orders SET status = 'x'"
		}},
		{"undefined_placeholder", func(t *SQLTemplate) { t.SQL = "SELECT id FROM orders WHERE id = :missing" }},
		{"unused_param", func(t *SQLTemplate) { t.Params["unused"] = SQLTemplateParam{Type: "string"} }},
		{"timeout_zero", func(t *SQLTemplate) { t.StatementTimeoutMs = 0 }},
		{"row_limit_zero", func(t *SQLTemplate) { t.RowLimit = 0 }},
		{"column_limit_zero", func(t *SQLTemplate) { t.ColumnLimit = 0 }},
		{"irreversible_needs_double", func(t *SQLTemplate) {
			t.Mode, t.SideEffect, t.Sensitivity, t.Approval, t.MaxAffectedRows, t.Confirm = "write", "irreversible_write", "S2", "per_call", 1, true
			t.SQL = "DELETE FROM orders WHERE id = :id"
		}},
	}
	for _, c := range bad {
		tpl := base()
		c.mod(&tpl)
		m := SQLManifest{Driver: "pgx", DSNEnv: "AGENTOS_TEST_DB_DSN", SQLTemplates: []SQLTemplate{tpl}}
		if err := m.Validate(); err == nil {
			t.Fatalf("case %s expected validation error", c.name)
		} else {
			t.Logf("SQL_MANIFEST_NEGATIVE case=%s err=%v", c.name, err)
		}
	}
	good := base()
	m := SQLManifest{Driver: "pgx", DSNEnv: "AGENTOS_TEST_DB_DSN", SQLTemplates: []SQLTemplate{good}}
	if err := m.Validate(); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
}

func TestSQLGeneratedManifestLoads(t *testing.T) {
	var lastErr error
	for _, dir := range []string{filepath.Join("..", "..", "sql_templates"), "sql_templates"} {
		if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
			lastErr = err
			continue
		}
		if _, err := LoadSQLManifestDir(dir); err != nil {
			t.Fatalf("generated sql manifest invalid: %v", err)
		}
		return
	}
	t.Fatalf("generated sql manifest missing: %v", lastErr)
}
`

const generatedCLIExecGo = `package anchor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	cliIDPattern     = regexp.MustCompile({{BT}}^[a-z][a-z0-9_-]{1,63}${{BT}})
	cliSkillPattern  = regexp.MustCompile({{BT}}^[a-z][a-z0-9._-]{0,63}${{BT}})
	cliSHA256Pattern = regexp.MustCompile({{BT}}^[0-9a-f]{64}${{BT}})
	cliParamPattern  = regexp.MustCompile({{BT}}^[a-z][a-z0-9_]{0,63}${{BT}})
	cliEnvPattern    = regexp.MustCompile({{BT}}^[A-Za-z_][A-Za-z0-9_]{0,63}${{BT}})
	cliSubPattern    = regexp.MustCompile({{BT}}^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}${{BT}})
	cliSudoUserPattern = regexp.MustCompile({{BT}}^[a-z_][a-z0-9_-]{0,31}${{BT}})
)

type CLISudo struct {
	Enabled      bool       {{BT}}json:"enabled"{{BT}}
	Binary       string     {{BT}}json:"binary,omitempty"{{BT}}
	BinarySHA256 string     {{BT}}json:"binary_sha256,omitempty"{{BT}}
	User         string     {{BT}}json:"user,omitempty"{{BT}}
	Rules        [][]string {{BT}}json:"rules,omitempty"{{BT}}
}

type cliRunSpec struct {
	Path      string
	Args      []string
	Caps      []uintptr
	Elevation string
}

type CLIParam struct {
	Type        string   {{BT}}json:"type"{{BT}}
	Pattern     string   {{BT}}json:"pattern,omitempty"{{BT}}
	Enum        []string {{BT}}json:"enum,omitempty"{{BT}}
	Min         *float64 {{BT}}json:"min,omitempty"{{BT}}
	Max         *float64 {{BT}}json:"max,omitempty"{{BT}}
	MaxLength   *int     {{BT}}json:"max_length,omitempty"{{BT}}
	Description string   {{BT}}json:"description,omitempty"{{BT}}
}

type CLICommand struct {
	ID                 string              {{BT}}json:"id"{{BT}}
	SkillID            string              {{BT}}json:"skill_id,omitempty"{{BT}}
	Name               string              {{BT}}json:"name,omitempty"{{BT}}
	Description        string              {{BT}}json:"description,omitempty"{{BT}}
	Executable         string              {{BT}}json:"executable"{{BT}}
	ExecutableSHA256   string              {{BT}}json:"executable_sha256"{{BT}}
	Subcommand         string              {{BT}}json:"subcommand,omitempty"{{BT}}
	AllowedSubcommands []string            {{BT}}json:"allowed_subcommands,omitempty"{{BT}}
	ArgTemplate        []string            {{BT}}json:"arg_template,omitempty"{{BT}}
	Params             map[string]CLIParam {{BT}}json:"params,omitempty"{{BT}}
	Cwd                string              {{BT}}json:"cwd"{{BT}}
	TimeoutMs          int                 {{BT}}json:"timeout_ms"{{BT}}
	EnvAllowlist       []string            {{BT}}json:"env_allowlist,omitempty"{{BT}}
	MaxOutputBytes     int                 {{BT}}json:"max_output_bytes"{{BT}}
	RedactPatterns     []string            {{BT}}json:"redact_patterns,omitempty"{{BT}}
	SideEffect         string              {{BT}}json:"side_effect"{{BT}}
	Sensitivity        string              {{BT}}json:"sensitivity"{{BT}}
	Approval           string              {{BT}}json:"approval,omitempty"{{BT}}
	Confirm            bool                {{BT}}json:"confirm,omitempty"{{BT}}
	Idempotent         *bool               {{BT}}json:"idempotent,omitempty"{{BT}}
	Rollback           string              {{BT}}json:"rollback,omitempty"{{BT}}
	StdinMode          string              {{BT}}json:"stdin_mode,omitempty"{{BT}}
	Sudo               *CLISudo            {{BT}}json:"sudo,omitempty"{{BT}}
	Capabilities       []string            {{BT}}json:"capabilities,omitempty"{{BT}}
}

type CLIManifest struct {
	CLICommands []CLICommand {{BT}}json:"cli_commands"{{BT}}
}

type cliPrepared struct {
	Command CLICommand
	Redact  []*regexp.Regexp
}

type CLIExecutor struct {
	Manifest            *CLIManifest
	AllowedCommands     map[string]bool
	AllowedPaths        []string
	AllowedCapabilities map[string]bool
	commands            map[string]*cliPrepared
}

func LoadCLIManifestFile(path string) (*CLIManifest, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.Size() > 4<<20 {
		return nil, errors.New("manifest exceeds 4 MiB")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var m CLIManifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("manifest has trailing data")
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

func LoadCLIManifestDir(dir string) (*CLIManifest, error) {
	return LoadCLIManifestFile(filepath.Join(dir, "manifest.json"))
}

func (m *CLIManifest) Validate() error {
	if len(m.CLICommands) > 100 {
		return errors.New("too many cli commands")
	}
	seen := map[string]bool{}
	needSudo := false
	hasCaps := false
	for i := range m.CLICommands {
		c := &m.CLICommands[i]
		if err := cliValidateCommand(c); err != nil {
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

func cliValidateCommand(c *CLICommand) error {
	if !cliIDPattern.MatchString(c.ID) {
		return errors.New("id must match ^[a-z][a-z0-9_-]{1,63}$")
	}
	if c.SkillID != "" && !cliSkillPattern.MatchString(c.SkillID) {
		return errors.New("invalid skill_id")
	}
	if err := cliValidateExecutable(c); err != nil {
		return err
	}
	if err := cliValidateSubcommands(c); err != nil {
		return err
	}
	if err := cliValidateLimits(c); err != nil {
		return err
	}
	if err := cliValidateEnvRedact(c); err != nil {
		return err
	}
	if err := cliValidateArgs(c); err != nil {
		return err
	}
	if err := cliValidateCapabilities(c); err != nil {
		return err
	}
	if err := cliValidateSudo(c); err != nil {
		return err
	}
	return cliValidatePolicy(c)
}

func cliValidateCapabilities(c *CLICommand) error {
	if len(c.Capabilities) > 16 {
		return errors.New("too many capabilities")
	}
	seen := map[string]bool{}
	for _, name := range c.Capabilities {
		if _, ok := cliCapabilityNumber(name); !ok {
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

func cliValidateSudo(c *CLICommand) error {
	if c.Sudo == nil || !c.Sudo.Enabled {
		if c.Sudo != nil && (c.Sudo.Binary != "" || c.Sudo.User != "" || len(c.Sudo.Rules) > 0) {
			return errors.New("disabled sudo must not declare binary, user or rules")
		}
		return nil
	}
	if err := cliValidateSudoBinary(c.Sudo); err != nil {
		return err
	}
	if c.Sudo.User != "" && !cliSudoUserPattern.MatchString(c.Sudo.User) {
		return errors.New("invalid sudo user")
	}
	if len(c.Sudo.Rules) == 0 || len(c.Sudo.Rules) > 16 {
		return errors.New("sudo requires 1..16 exact rules")
	}
	for _, rule := range c.Sudo.Rules {
		if err := cliValidateSudoRule(c, rule); err != nil {
			return err
		}
	}
	expanded, err := cliExpandSudoRules(c)
	if err != nil {
		return err
	}
	if len(expanded) == 0 || len(expanded) > 128 {
		return errors.New("sudo rules exceed expansion limit")
	}
	return nil
}

func cliValidateSudoBinary(s *CLISudo) error {
	bin := s.Binary
	if bin == "" {
		bin = "/usr/bin/sudo"
	}
	if !cliPathCanonical(bin) {
		return errors.New("invalid sudo binary path")
	}
	if !cliSHA256Pattern.MatchString(strings.ToLower(s.BinarySHA256)) {
		return errors.New("sudo binary_sha256 must be 64 lowercase hex characters")
	}
	return nil
}

func cliValidateSudoRule(c *CLICommand, rule []string) error {
	if len(rule) == 0 || len(rule) > 33 {
		return errors.New("sudo rule must have 1..33 tokens")
	}
	if rule[0] != c.Executable {
		return errors.New("sudo rule must start with the exact executable")
	}
	if !cliPathCanonical(rule[0]) {
		return errors.New("sudo rule executable must be a canonical absolute path")
	}
	if cliSudoForbiddenExe(cliPathBase(rule[0])) {
		return errors.New("sudo rule forbids shell, interpreter or wrapper executable")
	}
	for i, tok := range rule {
		if i == 0 {
			if !cliSudoExecTokenValid(tok) {
				return errors.New("invalid sudo rule token")
			}
			continue
		}
		if err := cliValidateSudoToken(c, tok); err != nil {
			return err
		}
	}
	if len(rule) == 1 && len(c.ArgTemplate) > 0 {
		return errors.New("sudo rule omits required arguments")
	}
	return nil
}

func cliSudoTokenCharsSafe(tok string, maxLen int) bool {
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

func cliSudoExecTokenValid(tok string) bool {
	return cliSudoTokenCharsSafe(tok, 1024) && !strings.EqualFold(tok, "ALL")
}

func cliSudoValueTokenValid(tok string) bool {
	return cliSudoTokenCharsSafe(tok, 256) && !strings.EqualFold(tok, "ALL")
}

func cliValidateSudoToken(c *CLICommand, tok string) error {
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
		if !cliParamPattern.MatchString(name) {
			return errors.New("invalid sudo placeholder name")
		}
		p, ok := c.Params[name]
		if !ok || len(p.Enum) == 0 {
			return errors.New("sudo placeholder requires enum param")
		}
		return nil
	}
	if !cliSudoValueTokenValid(tok) {
		return errors.New("invalid sudo rule token")
	}
	if err := cliValidateSudoArgToken(tok); err != nil {
		return err
	}
	return nil
}

func cliValidateSudoArgToken(tok string) error {
	if tok == "." || tok == ".." {
		return errors.New("sudo rule path token must be canonical")
	}
	if strings.ContainsAny(tok, "/\\") && !cliPathCanonical(tok) {
		return errors.New("sudo rule path token must be canonical")
	}
	if cliSudoForbiddenArgToken(cliPathBase(tok)) {
		return errors.New("sudo rule forbids shell, interpreter or wrapper token")
	}
	return nil
}

func cliSudoExeBase(base string) string {
	return strings.TrimSuffix(strings.ToLower(base), ".exe")
}

var cliSudoArgExactNames = map[string]bool{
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
	"python": true, "perl": true, "ruby": true, "php": true, "node": true, "lua": true, "rscript": true, "julia": true,
	"tclsh": true, "wish": true, "pwsh": true, "powershell": true, "cmd": true, "deno": true, "bun": true, "awk": true,
	"gawk": true, "mawk": true, "nawk": true, "java": true, "go": true, "dotnet": true, "pip": true, "npm": true,
	"npx": true, "yarn": true, "pnpm": true, "poetry": true, "pdm": true, "composer": true, "cargo": true, "rustc": true,
	"rustup": true, "swift": true, "gem": true, "dpkg": true, "rpm": true, "apt": true, "apt-get": true, "apt-cache": true,
	"apt-mark": true, "apt-config": true, "apt-key": true, "yum": true, "dnf": true, "apk": true, "brew": true,
	"conda": true, "mamba": true, "micromamba": true, "elixir": true, "erlang": true, "r": true, "busybox": true,
	"toybox": true, "nix": true, "nix-shell": true, "nix-build": true, "nix-env": true, "nix-store": true, "guix": true,
}

func cliSudoForbiddenArgToken(base string) bool {
	b := cliSudoExeBase(base)
	if cliSudoArgExactNames[b] {
		return true
	}
	if cliSudoArgVersionOrVariant(b) {
		return true
	}
	return cliSudoArgShellVersion(b)
}

func cliSudoArgVersionOrVariant(b string) bool {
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
		if cliSudoDigitsDots(rest) {
			return true
		}
		if (f == "busybox" || f == "toybox") && cliSudoBusyboxVariant(rest) {
			return true
		}
	}
	return false
}

func cliSudoArgShellVersion(b string) bool {
	shells := []string{"sh", "bash", "zsh", "dash", "ksh", "mksh", "ash", "yash", "fish", "csh", "tcsh"}
	for _, s := range shells {
		if strings.HasPrefix(b, s+"-") && cliSudoDigitsDots(b[len(s)+1:]) {
			return true
		}
	}
	return false
}

func cliSudoDigitsDots(s string) bool {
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

func cliSudoBusyboxVariant(rest string) bool {
	switch rest {
	case "-suid", "-nosuid", ".suid", ".nosuid", "-static", ".static", "-dynamic", "-musl", "-glibc":
		return true
	}
	return false
}

func cliSudoForbiddenExe(base string) bool {
	b := cliSudoExeBase(base)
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

func cliExpandSudoRules(c *CLICommand) ([][]string, error) {
	out := [][]string{}
	for _, rule := range c.Sudo.Rules {
		expanded, err := cliExpandOneSudoRule(c, rule)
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

func cliExpandOneSudoRule(c *CLICommand, rule []string) ([][]string, error) {
	acc := [][]string{{}}
	for idx, tok := range rule {
		values := []string{tok}
		if strings.HasPrefix(tok, "{") && strings.HasSuffix(tok, "}") {
			name := tok[1 : len(tok)-1]
			p, ok := c.Params[name]
			if !ok || len(p.Enum) == 0 {
				return nil, errors.New("sudo placeholder requires enum param")
			}
			values = p.Enum
		}
		next := make([][]string, 0, len(acc)*len(values))
		for _, prefix := range acc {
			for _, v := range values {
				if idx == 0 {
					if !cliSudoExecTokenValid(v) || !cliPathCanonical(v) || cliSudoForbiddenExe(cliPathBase(v)) {
						return nil, errors.New("sudo rule expanded value invalid")
					}
				} else if !cliSudoValueTokenValid(v) {
					return nil, errors.New("sudo rule expanded value invalid")
				} else if err := cliValidateSudoArgToken(v); err != nil {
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

func cliCapabilityNumber(name string) (uintptr, bool) {
	switch name {
	case "CAP_CHOWN":
		return 0, true
	case "CAP_DAC_OVERRIDE":
		return 1, true
	case "CAP_DAC_READ_SEARCH":
		return 2, true
	case "CAP_FOWNER":
		return 3, true
	case "CAP_FSETID":
		return 4, true
	case "CAP_KILL":
		return 5, true
	case "CAP_SETGID":
		return 6, true
	case "CAP_SETUID":
		return 7, true
	case "CAP_SETPCAP":
		return 8, true
	case "CAP_LINUX_IMMUTABLE":
		return 9, true
	case "CAP_NET_BIND_SERVICE":
		return 10, true
	case "CAP_NET_BROADCAST":
		return 11, true
	case "CAP_NET_ADMIN":
		return 12, true
	case "CAP_NET_RAW":
		return 13, true
	case "CAP_IPC_LOCK":
		return 14, true
	case "CAP_IPC_OWNER":
		return 15, true
	case "CAP_SYS_MODULE":
		return 16, true
	case "CAP_SYS_RAWIO":
		return 17, true
	case "CAP_SYS_CHROOT":
		return 18, true
	case "CAP_SYS_PTRACE":
		return 19, true
	case "CAP_SYS_PACCT":
		return 20, true
	case "CAP_SYS_ADMIN":
		return 21, true
	case "CAP_SYS_BOOT":
		return 22, true
	case "CAP_SYS_NICE":
		return 23, true
	case "CAP_SYS_RESOURCE":
		return 24, true
	case "CAP_SYS_TIME":
		return 25, true
	case "CAP_SYS_TTY_CONFIG":
		return 26, true
	case "CAP_MKNOD":
		return 27, true
	case "CAP_LEASE":
		return 28, true
	case "CAP_AUDIT_WRITE":
		return 29, true
	case "CAP_AUDIT_CONTROL":
		return 30, true
	case "CAP_SETFCAP":
		return 31, true
	case "CAP_MAC_OVERRIDE":
		return 32, true
	case "CAP_MAC_ADMIN":
		return 33, true
	case "CAP_SYSLOG":
		return 34, true
	case "CAP_WAKE_ALARM":
		return 35, true
	case "CAP_BLOCK_SUSPEND":
		return 36, true
	case "CAP_AUDIT_READ":
		return 37, true
	case "CAP_PERFMON":
		return 38, true
	case "CAP_BPF":
		return 39, true
	case "CAP_CHECKPOINT_RESTORE":
		return 40, true
	default:
		return 0, false
	}
}

func cliPathBase(p string) string {
	idx := strings.LastIndexAny(p, "/\\")
	if idx < 0 {
		return p
	}
	return p[idx+1:]
}

func cliPathControlFree(p string) bool {
	for i := 0; i < len(p); i++ {
		if p[i] < 0x20 || p[i] == 0x7f {
			return false
		}
	}
	return true
}

func cliPathCanonical(p string) bool {
	if p == "" || len(p) > 1024 || strings.ContainsRune(p, 0) || strings.ContainsAny(p, "\r\n*?") || strings.Contains(p, "..") || !cliPathControlFree(p) {
		return false
	}
	if strings.HasPrefix(p, "/") {
		if strings.Contains(p, "\\") {
			return false
		}
		return cliPathSegmentsCanonical(p, "/")
	}
	if len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		sep := p[2:3]
		other := "/"
		if sep == "/" {
			other = "\\"
		}
		if strings.Contains(p[3:], other) {
			return false
		}
		if len(p) > 3 && strings.HasPrefix(p[3:], sep) {
			return false
		}
		return cliPathSegmentsCanonical(p[2:], sep)
	}
	return false
}

func cliPathSegmentsCanonical(rest string, sep string) bool {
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

func cliValidateExecutable(c *CLICommand) error {
	exe := c.Executable
	if exe == "" || len(exe) > 1024 || strings.ContainsRune(exe, 0) || strings.ContainsAny(exe, "\r\n") {
		return errors.New("invalid executable path")
	}
	if !cliPathCanonical(exe) {
		return errors.New("executable must be a canonical absolute path")
	}
	if !cliSHA256Pattern.MatchString(c.ExecutableSHA256) {
		return errors.New("executable_sha256 must be 64 lowercase hex characters")
	}
	return nil
}

func cliValidateSubcommands(c *CLICommand) error {
	if len(c.AllowedSubcommands) > 32 {
		return errors.New("too many allowed_subcommands")
	}
	seen := map[string]bool{}
	for _, s := range c.AllowedSubcommands {
		if !cliSubPattern.MatchString(s) {
			return errors.New("invalid allowed_subcommands entry")
		}
		if seen[s] {
			return errors.New("duplicate allowed_subcommands entry")
		}
		seen[s] = true
	}
	if c.Subcommand != "" {
		if !cliSubPattern.MatchString(c.Subcommand) || !seen[c.Subcommand] {
			return errors.New("subcommand must be listed in allowed_subcommands")
		}
	}
	return nil
}

func cliValidateLimits(c *CLICommand) error {
	if c.Cwd == "" || len(c.Cwd) > 1024 || strings.ContainsRune(c.Cwd, 0) || strings.ContainsAny(c.Cwd, "\r\n") {
		return errors.New("invalid cwd")
	}
	if !cliPathCanonical(c.Cwd) {
		return errors.New("cwd must be a canonical absolute path")
	}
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

func cliValidateEnvRedact(c *CLICommand) error {
	if len(c.EnvAllowlist) > 32 {
		return errors.New("too many env_allowlist entries")
	}
	seen := map[string]bool{}
	for _, name := range c.EnvAllowlist {
		if !cliEnvPattern.MatchString(name) {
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

func cliValidateArgs(c *CLICommand) error {
	if len(c.ArgTemplate) > 32 {
		return errors.New("too many arg_template entries")
	}
	if len(c.Params) > 32 {
		return errors.New("too many params")
	}
	used := map[string]bool{}
	for _, tok := range c.ArgTemplate {
		if len(tok) > 256 || strings.ContainsRune(tok, 0) || strings.ContainsAny(tok, "\r\n") {
			return errors.New("invalid arg_template token")
		}
		isOpen := strings.HasPrefix(tok, "{")
		isClose := strings.HasSuffix(tok, "}")
		if isOpen || isClose {
			if !isOpen || !isClose || len(tok) < 3 {
				return errors.New("malformed arg_template placeholder")
			}
			name := tok[1 : len(tok)-1]
			if strings.ContainsAny(name, "{}") || !cliParamPattern.MatchString(name) {
				return errors.New("invalid arg_template placeholder name")
			}
			used[name] = true
			continue
		}
		if strings.TrimSpace(tok) == "" {
			return errors.New("empty arg_template literal")
		}
	}
	for name, p := range c.Params {
		if !cliParamPattern.MatchString(name) {
			return fmt.Errorf("invalid param name %q", name)
		}
		if !used[name] {
			return fmt.Errorf("param %q is not referenced in arg_template", name)
		}
		if err := cliValidateParamSchema(p); err != nil {
			return fmt.Errorf("param %q: %w", name, err)
		}
	}
	for name := range used {
		if _, ok := c.Params[name]; !ok {
			return fmt.Errorf("placeholder {%s} has no param schema", name)
		}
	}
	return nil
}

func cliValidateParamSchema(p CLIParam) error {
	switch p.Type {
	case "string":
		if p.Min != nil || p.Max != nil {
			return errors.New("string param must not set min/max")
		}
		if p.MaxLength != nil && (*p.MaxLength < 1 || *p.MaxLength > 4096) {
			return errors.New("max_length must be within 1..4096")
		}
		if p.Pattern != "" {
			if len(p.Pattern) > 256 {
				return errors.New("pattern too long")
			}
			if _, err := regexp.Compile(p.Pattern); err != nil {
				return errors.New("invalid pattern")
			}
		}
	case "integer", "number":
		if p.Pattern != "" || p.MaxLength != nil {
			return errors.New("numeric param must not set pattern or max_length")
		}
		if p.Min != nil && p.Max != nil && *p.Min > *p.Max {
			return errors.New("min greater than max")
		}
	case "boolean":
		if p.Pattern != "" || p.MaxLength != nil || p.Min != nil || p.Max != nil {
			return errors.New("boolean param has unsupported constraints")
		}
	default:
		return errors.New("param type must be string, integer, number or boolean")
	}
	if len(p.Enum) > 64 {
		return errors.New("enum too large")
	}
	for _, ev := range p.Enum {
		if err := cliValidateEnumText(p, ev); err != nil {
			return err
		}
	}
	return nil
}

func cliValidateEnumText(p CLIParam, ev string) error {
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

func cliValidatePolicy(c *CLICommand) error {
	switch c.SideEffect {
	case "read_only":
		if c.Sensitivity != "S0" && c.Sensitivity != "S1" {
			return errors.New("read_only command sensitivity must be S0 or S1")
		}
		if c.Approval != "" && c.Approval != "none" {
			return errors.New("read_only command approval must be none")
		}
		if c.Confirm {
			return errors.New("read_only command must not require confirm")
		}
	case "reversible_write", "irreversible_write":
		if c.Sensitivity != "S2" && c.Sensitivity != "S3" {
			return errors.New("write command sensitivity must be S2 or S3")
		}
		if c.Approval != "per_call" && c.Approval != "double" {
			return errors.New("write command approval must be per_call or double")
		}
		if c.SideEffect == "irreversible_write" && c.Approval != "double" {
			return errors.New("irreversible_write requires approval double")
		}
		if c.Sensitivity == "S3" && c.Approval != "double" {
			return errors.New("S3 write command requires approval double")
		}
		if (c.SideEffect == "irreversible_write" || c.Sensitivity == "S3" || c.Approval == "double") && !c.Confirm {
			return errors.New("double or irreversible write command requires confirm=true")
		}
	default:
		return errors.New("side_effect must be read_only, reversible_write or irreversible_write")
	}
	return nil
}

func CLIInputSchema(c CLICommand) map[string]any {
	props := map[string]any{}
	req := make([]string, 0, len(c.Params))
	for name, p := range c.Params {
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
		req = append(req, name)
	}
	sort.Strings(req)
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(req) > 0 {
		schema["required"] = req
	}
	return schema
}

func NewCLIExecutor(commandsDir string, allowedCommands []string, allowedPaths []string, allowedCapabilities []string) (*CLIExecutor, error) {
	m, err := LoadCLIManifestDir(commandsDir)
	if err != nil {
		return nil, errors.New("cli_commands_invalid")
	}
	cliInitProcessTracking()
	e := &CLIExecutor{
		Manifest: m, AllowedCommands: map[string]bool{},
		AllowedPaths: append([]string(nil), allowedPaths...),
		AllowedCapabilities: map[string]bool{},
		commands:            map[string]*cliPrepared{},
	}
	for _, id := range allowedCommands {
		if id != "" {
			e.AllowedCommands[id] = true
		}
	}
	for _, name := range allowedCapabilities {
		if _, ok := cliCapabilityNumber(name); ok {
			e.AllowedCapabilities[name] = true
		}
	}
	for i := range m.CLICommands {
		c := m.CLICommands[i]
		prep := &cliPrepared{Command: c}
		for _, pat := range c.RedactPatterns {
			re, rerr := regexp.Compile(pat)
			if rerr != nil {
				return nil, errors.New("cli_commands_invalid")
			}
			prep.Redact = append(prep.Redact, re)
		}
		e.commands[c.ID] = prep
	}
	return e, nil
}

func (e *CLIExecutor) Execute(commandID string, args map[string]any) (map[string]any, error) {
	if !e.AllowedCommands[commandID] {
		return nil, errors.New("out_of_territory")
	}
	p, ok := e.commands[commandID]
	if !ok {
		return nil, errors.New("command_not_declared")
	}
	bound, err := cliBindArgs(p.Command, args)
	if err != nil {
		return nil, err
	}
	exe, hashHex, err := e.cliResolveExecutable(&p.Command)
	if err != nil {
		return nil, err
	}
	argv, err := cliBuildArgv(p.Command, bound)
	if err != nil {
		return nil, err
	}
	spec, err := cliPrepareExecution(p.Command, exe, argv, bound, e.AllowedCapabilities, e.AllowedPaths)
	if err != nil {
		return nil, err
	}
	return cliRunCommand(p, exe, hashHex, argv, spec)
}

func cliPrepareExecution(cmd CLICommand, exe string, argv []string, bound map[string]string, allowedCaps map[string]bool, allowedPaths []string) (cliRunSpec, error) {
	spec := cliRunSpec{Path: exe, Args: append([]string(nil), argv...), Elevation: "none"}
	if err := cliApplyCapabilities(cmd, allowedCaps, &spec); err != nil {
		return spec, err
	}
	if cmd.Sudo == nil || !cmd.Sudo.Enabled {
		return spec, nil
	}
	if !cliSudoSupported() {
		return spec, errors.New("sudo_unsupported")
	}
	return cliBuildSudoSpec(cmd, exe, argv, allowedPaths)
}

func cliBuildSudoSpec(cmd CLICommand, exe string, argv []string, allowedPaths []string) (cliRunSpec, error) {
	expanded, err := cliExpandSudoRules(&cmd)
	if err != nil {
		return cliRunSpec{}, errors.New("cli_template_invalid")
	}
	full := append([]string{exe}, argv...)
	if !cliSudoRuleMatch(expanded, full) {
		return cliRunSpec{}, errors.New("sudo_not_allowed")
	}
	sudoPath, err := cliResolveSudoBinary(cmd.Sudo, allowedPaths)
	if err != nil {
		return cliRunSpec{}, err
	}
	args := []string{"-n"}
	if cmd.Sudo.User != "" {
		args = append(args, "-u", cmd.Sudo.User)
	}
	args = append(args, exe)
	args = append(args, argv...)
	return cliRunSpec{Path: sudoPath, Args: args, Elevation: "sudo"}, nil
}

func cliApplyCapabilities(cmd CLICommand, allowedCaps map[string]bool, spec *cliRunSpec) error {
	if len(cmd.Capabilities) == 0 {
		return nil
	}
	nums := make([]uintptr, 0, len(cmd.Capabilities))
	for _, name := range cmd.Capabilities {
		n, ok := cliCapabilityNumber(name)
		if !ok {
			return errors.New("capability_not_allowed")
		}
		if !allowedCaps[name] {
			return errors.New("capability_not_allowed")
		}
		nums = append(nums, n)
	}
	if !cliCapsSupported() {
		return errors.New("capability_unsupported")
	}
	spec.Caps = nums
	spec.Elevation = "capabilities"
	return nil
}

func cliSudoRuleMatch(rules [][]string, full []string) bool {
	for _, rule := range rules {
		if len(rule) != len(full) {
			continue
		}
		ok := true
		for i := range rule {
			if rule[i] != full[i] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func cliResolveSudoBinary(s *CLISudo, allowedPaths []string) (string, error) {
	bin := s.Binary
	if bin == "" {
		bin = "/usr/bin/sudo"
	}
	p := filepath.Clean(bin)
	if !filepath.IsAbs(p) {
		return "", errors.New("sudo_unavailable")
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", errors.New("sudo_unavailable")
	}
	p = resolved
	if !cliPathAllowed(p, allowedPaths) {
		return "", errors.New("sudo_not_allowed")
	}
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256<<20 {
		return "", errors.New("sudo_unavailable")
	}
	hashHex, err := cliFileSHA256(p)
	if err != nil {
		return "", errors.New("sudo_unavailable")
	}
	if !strings.EqualFold(hashHex, s.BinarySHA256) {
		return "", errors.New("sudo_hash_mismatch")
	}
	return p, nil
}

func cliBindArgs(cmd CLICommand, args map[string]any) (map[string]string, error) {
	if len(args) > len(cmd.Params) {
		for name := range args {
			if _, ok := cmd.Params[name]; !ok {
				return nil, errors.New("invalid_argument:" + name)
			}
		}
	}
	bound := map[string]string{}
	for name, p := range cmd.Params {
		raw, ok := args[name]
		if !ok || raw == nil {
			return nil, errors.New("missing_argument:" + name)
		}
		val, err := cliValidateArgValue(name, p, raw)
		if err != nil {
			return nil, err
		}
		bound[name] = cliFormatArgValue(val)
	}
	return bound, nil
}

func cliValidateArgValue(name string, p CLIParam, raw any) (any, error) {
	if p.Type == "string" {
		s, ok := raw.(string)
		if !ok {
			return nil, errors.New("invalid_argument:" + name)
		}
		maxLen := 256
		if p.MaxLength != nil {
			maxLen = *p.MaxLength
		}
		if len(s) > maxLen || strings.ContainsRune(s, 0) || strings.ContainsAny(s, "\r\n") {
			return nil, errors.New("invalid_argument:" + name)
		}
		if strings.HasPrefix(s, "-") && !cliEnumHas(p.Enum, s) {
			return nil, errors.New("invalid_argument:" + name)
		}
		if p.Pattern != "" {
			re, err := regexp.Compile(p.Pattern)
			if err != nil || !re.MatchString(s) {
				return nil, errors.New("invalid_argument:" + name)
			}
		}
		if len(p.Enum) > 0 && !cliEnumHas(p.Enum, s) {
			return nil, errors.New("invalid_argument:" + name)
		}
		return s, nil
	}
	if p.Type == "boolean" {
		b, ok := raw.(bool)
		if !ok {
			return nil, errors.New("invalid_argument:" + name)
		}
		if len(p.Enum) > 0 && !cliEnumHas(p.Enum, strconv.FormatBool(b)) {
			return nil, errors.New("invalid_argument:" + name)
		}
		return b, nil
	}
	f, ok := cliNumberValue(raw)
	if !ok {
		return nil, errors.New("invalid_argument:" + name)
	}
	if p.Min != nil && f < *p.Min {
		return nil, errors.New("invalid_argument:" + name)
	}
	if p.Max != nil && f > *p.Max {
		return nil, errors.New("invalid_argument:" + name)
	}
	if p.Type == "integer" {
		if math.Trunc(f) != f || f > float64(math.MaxInt64) || f < float64(math.MinInt64) {
			return nil, errors.New("invalid_argument:" + name)
		}
		iv := int64(f)
		if len(p.Enum) > 0 && !cliEnumHas(p.Enum, strconv.FormatInt(iv, 10)) {
			return nil, errors.New("invalid_argument:" + name)
		}
		return iv, nil
	}
	if len(p.Enum) > 0 && !cliEnumHas(p.Enum, strconv.FormatFloat(f, 'f', -1, 64)) {
		return nil, errors.New("invalid_argument:" + name)
	}
	return f, nil
}

func cliNumberValue(raw any) (float64, bool) {
	switch v := raw.(type) {
	case int:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case float32:
		f := float64(v)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case float64:
		return v, !math.IsNaN(v) && !math.IsInf(v, 0)
	default:
		return 0, false
	}
}

func cliEnumHas(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func cliFormatArgValue(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	default:
		return fmt.Sprint(t)
	}
}

func cliBuildArgv(cmd CLICommand, bound map[string]string) ([]string, error) {
	argv := make([]string, 0, len(cmd.ArgTemplate)+1)
	if cmd.Subcommand != "" {
		argv = append(argv, cmd.Subcommand)
	}
	for _, tok := range cmd.ArgTemplate {
		if strings.HasPrefix(tok, "{") && strings.HasSuffix(tok, "}") {
			name := tok[1 : len(tok)-1]
			val, ok := bound[name]
			if !ok {
				return nil, errors.New("cli_template_invalid")
			}
			argv = append(argv, val)
			continue
		}
		argv = append(argv, tok)
	}
	return argv, nil
}

func (e *CLIExecutor) cliResolveExecutable(cmd *CLICommand) (string, string, error) {
	exe := filepath.Clean(cmd.Executable)
	if !filepath.IsAbs(exe) {
		return "", "", errors.New("executable_invalid")
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", "", errors.New("executable_invalid")
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return "", "", errors.New("executable_invalid")
	}
	if !cliPathAllowed(resolved, e.AllowedPaths) {
		return "", "", errors.New("out_of_territory")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256<<20 {
		return "", "", errors.New("executable_invalid")
	}
	hashHex, err := cliFileSHA256(resolved)
	if err != nil {
		return "", "", errors.New("executable_invalid")
	}
	if hashHex != strings.ToLower(cmd.ExecutableSHA256) {
		return "", "", errors.New("executable_hash_mismatch")
	}
	return resolved, hashHex, nil
}

func cliPathAllowed(path string, dirs []string) bool {
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		absDir, err := filepath.Abs(filepath.Clean(dir))
		if err != nil {
			continue
		}
		if evaled, eerr := filepath.EvalSymlinks(absDir); eerr == nil {
			absDir = evaled
		}
		rel, rerr := filepath.Rel(absDir, path)
		if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
			continue
		}
		return true
	}
	return false
}

func cliFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type cliOutputBudget struct {
	mu        sync.Mutex
	remaining int
	exceeded  bool
	cancel    context.CancelFunc
}

func (b *cliOutputBudget) consume(p []byte) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.remaining <= 0 {
		b.exceeded = true
		if b.cancel != nil {
			b.cancel()
		}
		return 0
	}
	if len(p) > b.remaining {
		n := b.remaining
		b.remaining = 0
		b.exceeded = true
		if b.cancel != nil {
			b.cancel()
		}
		return n
	}
	b.remaining -= len(p)
	return len(p)
}

func (b *cliOutputBudget) isExceeded() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.exceeded
}

type cliStreamWriter struct {
	budget *cliOutputBudget
	buf    *bytes.Buffer
}

func (w *cliStreamWriter) Write(p []byte) (int, error) {
	n := w.budget.consume(p)
	if n > 0 {
		w.buf.Write(p[:n])
	}
	return len(p), nil
}

func cliFilteredEnv(names []string) []string {
	env := make([]string, 0, len(names))
	for _, name := range names {
		if val, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+val)
		}
	}
	return env
}

func cliRunCommand(p *cliPrepared, exe, hashHex string, argv []string, spec cliRunSpec) (map[string]any, error) {
	cmd := p.Command
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cmd.TimeoutMs)*time.Millisecond)
	defer cancel()
	budget := &cliOutputBudget{remaining: cmd.MaxOutputBytes, cancel: cancel}
	stdoutBuf := &bytes.Buffer{}
	stderrBuf := &bytes.Buffer{}
	proc := exec.Command(spec.Path, spec.Args...)
	proc.Dir = cmd.Cwd
	proc.Env = cliFilteredEnv(cmd.EnvAllowlist)
	proc.Stdout = &cliStreamWriter{budget: budget, buf: stdoutBuf}
	proc.Stderr = &cliStreamWriter{budget: budget, buf: stderrBuf}
	proc.WaitDelay = 2 * time.Second
	if err := cliApplyProcessAttrs(proc, spec.Caps); err != nil {
		return nil, err
	}
	if err := proc.Start(); err != nil {
		return nil, errors.New("command_exec_failed")
	}
	identity := cliProcessIdentity(proc.Process)
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- proc.Wait()
	}()
	var runErr error
	select {
	case runErr = <-waitCh:
	case <-ctx.Done():
		select {
		case runErr = <-waitCh:
		default:
			_ = cliKillProcessTree(proc.Process, identity)
			timer := time.NewTimer(5 * time.Second)
			select {
			case runErr = <-waitCh:
				timer.Stop()
			case <-timer.C:
				_ = cliKillProcessTree(proc.Process, identity)
				runErr = errors.New("command_exec_failed")
			}
		}
	}
	elapsed := time.Since(start).Milliseconds()
	if budget.isExceeded() {
		return nil, errors.New("output_limit_exceeded")
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, errors.New("command_timeout")
	}
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			return nil, fmt.Errorf("command_exit_nonzero:%d", exitErr.ExitCode())
		}
		return nil, errors.New("command_exec_failed")
	}
	return cliEvidenceResult(p, hashHex, argv, spec.Elevation, stdoutBuf.Bytes(), stderrBuf.Bytes(), elapsed)
}

func cliEvidenceResult(p *cliPrepared, hashHex string, argv []string, elevation string, rawOut, rawErr []byte, elapsed int64) (map[string]any, error) {
	cmd := p.Command
	outText, redOut := cliRedactText(string(rawOut), p.Redact)
	errText, redErr := cliRedactText(string(rawErr), p.Redact)
	outExcerpt, outTrunc := cliExcerpt(outText, 8192)
	errExcerpt, errTrunc := cliExcerpt(errText, 8192)
	argsDigest := cliArgsDigest(argv)
	evidence := map[string]any{
		"command_id": cmd.ID, "executable_sha256": hashHex,
		"subcommand": cmd.Subcommand, "args_digest": argsDigest,
		"elevation":      elevation,
		"exit_code":     0,
		"stdout_sha256": cliSHA256Hex(rawOut), "stdout_bytes": len(rawOut),
		"stderr_sha256": cliSHA256Hex(rawErr), "stderr_bytes": len(rawErr),
		"elapsed_ms": elapsed, "redacted": redOut || redErr,
	}
	return map[string]any{
		"command_id": cmd.ID, "exit_code": 0,
		"stdout": outExcerpt, "stderr": errExcerpt,
		"stdout_truncated": outTrunc, "stderr_truncated": errTrunc,
		"evidence": evidence,
	}, nil
}

func cliRedactText(text string, patterns []*regexp.Regexp) (string, bool) {
	redacted := false
	for _, re := range patterns {
		if re.MatchString(text) {
			redacted = true
			text = re.ReplaceAllString(text, "[REDACTED]")
		}
	}
	return text, redacted
}

func cliExcerpt(text string, maxBytes int) (string, bool) {
	if len(text) <= maxBytes {
		return text, false
	}
	return text[:maxBytes], true
}

func cliSHA256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func cliArgsDigest(argv []string) string {
	raw, _ := json.Marshal(argv)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}
`

const generatedCLIExecTestGo = `package anchor

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("AGENTOS_CLI_FAKE_SUDO") == "1" {
		logPath := os.Getenv("AGENTOS_CLI_FAKE_SUDO_LOG")
		raw, _ := json.Marshal(os.Args[1:])
		if logPath != "" {
			_ = os.WriteFile(logPath, raw, 0o600)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestCLIHelperProcess(t *testing.T) {
	if os.Getenv("AGENTOS_CLI_HELPER") != "1" {
		return
	}
	parts := cliTestHelperArgs(os.Args)
	if len(parts) == 0 {
		os.Exit(2)
	}
	switch parts[0] {
	case "echo":
		if len(parts) < 2 {
			os.Exit(2)
		}
		fmt.Println("echo:" + parts[1])
		os.Exit(0)
	case "emit":
		if len(parts) < 2 {
			os.Exit(2)
		}
		fmt.Println("emit:" + parts[1])
		os.Exit(0)
	case "mark":
		if len(parts) < 2 {
			os.Exit(2)
		}
		fmt.Println("mark:" + parts[1])
		os.Exit(0)
	case "env":
		fmt.Println("env:" + os.Getenv("CLI_TEST_SECRET"))
		os.Exit(0)
	case "secret":
		fmt.Println("token=abcd1234efgh")
		os.Exit(0)
	case "sleep":
		time.Sleep(5 * time.Second)
		fmt.Println("done")
		os.Exit(0)
	case "flood":
		fmt.Print(strings.Repeat("x", 1048576))
		os.Exit(0)
	case "fail":
		os.Exit(3)
	case "cap":
		raw, err := os.ReadFile("/proc/self/status")
		if err != nil {
			fmt.Println("cap:unavailable")
			os.Exit(0)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "CapAmb:") || strings.HasPrefix(line, "CapEff:") || strings.HasPrefix(line, "CapPrm:") {
				fmt.Println(line)
			}
		}
		os.Exit(0)
	case "tree":
		if len(parts) < 2 {
			os.Exit(2)
		}
		exe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		child := exec.Command(exe, "-test.run=TestCLIHelperProcess", "--", "child", parts[1])
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		_ = child.Run()
		os.Exit(0)
	case "treeflood":
		if len(parts) < 2 {
			os.Exit(2)
		}
		exe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		child := exec.Command(exe, "-test.run=TestCLIHelperProcess", "--", "child", parts[1])
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		_ = child.Start()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if info, statErr := os.Stat(parts[1]); statErr == nil && info.Size() > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		chunk := strings.Repeat("x", 65536)
		for i := 0; i < 200; i++ {
			fmt.Print(chunk)
			time.Sleep(20 * time.Millisecond)
		}
		_ = child.Wait()
		os.Exit(0)
	case "treesetsid":
		if len(parts) < 2 {
			os.Exit(2)
		}
		exe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		childArgs := []string{"-test.run=TestCLIHelperProcess", "--", "child", parts[1]}
		child := cliTestNewSessionCommand(exe, childArgs)
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		_ = child.Run()
		os.Exit(0)
	case "child":
		if len(parts) < 2 {
			os.Exit(2)
		}
		for i := 0; i < 40; i++ {
			f, err := os.OpenFile(parts[1], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
			if err == nil {
				_, _ = f.WriteString("x")
				_ = f.Close()
			}
			time.Sleep(50 * time.Millisecond)
		}
		os.Exit(0)
	default:
		os.Exit(2)
	}
}

func cliTestHelperArgs(args []string) []string {
	for i, a := range args {
		if a == "--" {
			return args[i+1:]
		}
	}
	return nil
}

func cliTestIntPtr(v int) *int {
	return &v
}

func cliTestExecutable(t *testing.T) (string, string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		t.Fatal(err)
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := cliFileSHA256(exe)
	if err != nil {
		t.Fatal(err)
	}
	return exe, hash, filepath.Dir(exe)
}

func cliTestCommand(exe, hash, cwd, id string, mode string) CLICommand {
	cmd := CLICommand{
		ID: id, Executable: exe, ExecutableSHA256: hash, Cwd: cwd,
		ArgTemplate:    []string{"-test.run=TestCLIHelperProcess", "--", mode},
		TimeoutMs:      5000,
		EnvAllowlist:   []string{"AGENTOS_CLI_HELPER", "SYSTEMROOT", "TEMP", "TMP"},
		MaxOutputBytes: 65536,
		SideEffect:     "read_only", Sensitivity: "S1",
	}
	if mode != "" && mode != "sleep" && mode != "flood" && mode != "env" && mode != "secret" && mode != "fail" {
		cmd.ArgTemplate = append(cmd.ArgTemplate, "{id}")
		cmd.Params = map[string]CLIParam{
			"id": {Type: "string", Pattern: {{BT}}^[A-Za-z0-9_;&-]{1,16}${{BT}}, MaxLength: cliTestIntPtr(16), Description: "identifier"},
		}
	}
	return cmd
}

func cliTestManifest(t *testing.T) CLIManifest {
	t.Helper()
	exe, hash, cwd := cliTestExecutable(t)
	cmds := []CLICommand{
		cliTestCommand(exe, hash, cwd, "cli_echo", "echo"),
		cliTestCommand(exe, hash, cwd, "cli_mark", "mark"),
		cliTestCommand(exe, hash, cwd, "cli_sleep", "sleep"),
		cliTestCommand(exe, hash, cwd, "cli_flood", "flood"),
		cliTestCommand(exe, hash, cwd, "cli_env", "env"),
		cliTestCommand(exe, hash, cwd, "cli_secret", "secret"),
		cliTestCommand(exe, hash, cwd, "cli_bad_hash", "echo"),
		cliTestCommand(exe, hash, cwd, "cli_bad_path", "echo"),
		cliSudoTestCommand(exe, hash, cwd),
		cliTreeTestCommand(exe, hash, cwd),
		cliFloodTreeTestCommand(exe, hash, cwd, "cli_treeflood"),
		cliFloodTreeTestCommand(exe, hash, cwd, "cli_treesetsid"),
	}
	for i := range cmds {
		switch cmds[i].ID {
		case "cli_mark":
			cmds[i].SideEffect = "reversible_write"
			cmds[i].Sensitivity = "S2"
			cmds[i].Approval = "per_call"
			cmds[i].Confirm = true
			cmds[i].Rollback = "none (reversible write: re-apply previous value)"
		case "cli_sleep":
			cmds[i].TimeoutMs = 150
			cmds[i].MaxOutputBytes = 1024
		case "cli_flood":
			cmds[i].MaxOutputBytes = 1024
		case "cli_secret":
			cmds[i].RedactPatterns = []string{{{BT}}token=[a-z0-9]+{{BT}}}
		case "cli_bad_hash":
			cmds[i].ExecutableSHA256 = strings.Repeat("0", 64)
		case "cli_bad_path":
			cmds[i].Executable = filepath.Join(cwd, "missing-binary")
		}
	}
	return CLIManifest{CLICommands: cmds}
}

func cliSudoTestTarget(exe string) string {
	if runtime.GOOS == "windows" {
		return "/usr/bin/demo"
	}
	return exe
}

func cliSudoTestCommand(exe, hash, cwd string) CLICommand {
	target := cliSudoTestTarget(exe)
	return CLICommand{
		ID: "cli_sudo", Executable: target, ExecutableSHA256: hash, Cwd: cwd,
		ArgTemplate:    []string{"-test.run", "TestCLIHelperProcess", "--", "emit", "{unit}"},
		Params:         map[string]CLIParam{"unit": {Type: "string", Enum: []string{"cron.service", "rsyslog.service"}, MaxLength: cliTestIntPtr(64)}},
		TimeoutMs:      5000,
		EnvAllowlist:   []string{"AGENTOS_CLI_HELPER", "SYSTEMROOT", "TEMP", "TMP", "AGENTOS_CLI_FAKE_SUDO", "AGENTOS_CLI_FAKE_SUDO_LOG"},
		MaxOutputBytes: 65536,
		SideEffect:     "read_only", Sensitivity: "S1", Approval: "none",
		Sudo: &CLISudo{Enabled: true, Binary: exe, BinarySHA256: hash, User: "root", Rules: [][]string{{target, "-test.run", "TestCLIHelperProcess", "--", "emit", "cron.service"}}},
	}
}

func cliCapTestCommand(exe, hash, cwd string) CLICommand {
	return CLICommand{
		ID: "cli_cap", Executable: exe, ExecutableSHA256: hash, Cwd: cwd,
		ArgTemplate:    []string{"-test.run=TestCLIHelperProcess", "--", "cap"},
		TimeoutMs:      3000,
		EnvAllowlist:   []string{"AGENTOS_CLI_HELPER", "SYSTEMROOT", "TEMP", "TMP"},
		MaxOutputBytes: 65536,
		SideEffect:     "read_only", Sensitivity: "S1", Approval: "none",
		Capabilities: []string{"CAP_NET_BIND_SERVICE"},
	}
}

func cliFloodTreeTestCommand(exe, hash, cwd string, id string) CLICommand {
	return CLICommand{
		ID: id, Executable: exe, ExecutableSHA256: hash, Cwd: cwd,
		ArgTemplate:    []string{"-test.run=TestCLIHelperProcess", "--", map[string]string{"cli_treeflood": "treeflood", "cli_treesetsid": "treesetsid"}[id], "{marker}"},
		Params:         map[string]CLIParam{"marker": {Type: "string", Pattern: {{BT}}^[A-Za-z0-9_./:\\-]{1,240}${{BT}}, MaxLength: cliTestIntPtr(240)}},
		TimeoutMs:      1200,
		EnvAllowlist:   []string{"AGENTOS_CLI_HELPER", "SYSTEMROOT", "TEMP", "TMP"},
		MaxOutputBytes: 1024,
		SideEffect:     "read_only", Sensitivity: "S1", Approval: "none",
	}
}

func cliTreeTestCommand(exe, hash, cwd string) CLICommand {
	return CLICommand{
		ID: "cli_tree", Executable: exe, ExecutableSHA256: hash, Cwd: cwd,
		ArgTemplate:    []string{"-test.run=TestCLIHelperProcess", "--", "tree", "{marker}"},
		Params:         map[string]CLIParam{"marker": {Type: "string", Pattern: {{BT}}^[A-Za-z0-9_./:\\-]{1,240}${{BT}}, MaxLength: cliTestIntPtr(240)}},
		TimeoutMs:      1200,
		EnvAllowlist:   []string{"AGENTOS_CLI_HELPER", "SYSTEMROOT", "TEMP", "TMP"},
		MaxOutputBytes: 65536,
		SideEffect:     "read_only", Sensitivity: "S1", Approval: "none",
	}
}

func cliTestWriteManifest(t *testing.T, m CLIManifest) string {
	t.Helper()
	dir := t.TempDir()
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func cliTestExecutor(t *testing.T) *CLIExecutor {
	t.Helper()
	m := cliTestManifest(t)
	if err := m.Validate(); err != nil {
		t.Fatalf("test manifest invalid: %v", err)
	}
	dir := cliTestWriteManifest(t, m)
	allowed := []string{"cli_echo", "cli_mark", "cli_sleep", "cli_flood", "cli_env", "cli_secret", "cli_bad_hash", "cli_bad_path", "cli_missing", "cli_sudo", "cli_tree", "cli_treeflood", "cli_treesetsid"}
	exec, err := NewCLIExecutor(dir, allowed, []string{filepath.Dir(m.CLICommands[0].Executable)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return exec
}

func cliTestJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestCLIExecutorPositive(t *testing.T) {
	t.Setenv("AGENTOS_CLI_HELPER", "1")
	t.Setenv("CLI_TEST_SECRET", "topsecret-value")
	exec := cliTestExecutor(t)
	res, err := exec.Execute("cli_echo", map[string]any{"id": "abc-1"})
	if err != nil {
		t.Fatalf("echo execute failed: %v", err)
	}
	out, _ := res["stdout"].(string)
	if !strings.Contains(out, "echo:abc-1") || res["exit_code"] != 0 {
		t.Fatalf("unexpected echo result: %+v", res)
	}
	ev, _ := res["evidence"].(map[string]any)
	if ev["command_id"] != "cli_echo" || !strings.HasPrefix(ev["stdout_sha256"].(string), "sha256:") || !strings.HasPrefix(ev["args_digest"].(string), "sha256:") {
		t.Fatalf("unexpected evidence: %+v", ev)
	}
	if strings.Contains(cliTestJSON(t, ev), "abc-1") {
		t.Fatalf("evidence leaked raw argument: %+v", ev)
	}
	t.Logf("CLI_POSITIVE_READ %s", cliTestJSON(t, res))
	res, err = exec.Execute("cli_echo", map[string]any{"id": "a&b"})
	if err != nil {
		t.Fatalf("literal arg execute failed: %v", err)
	}
	if !strings.Contains(res["stdout"].(string), "echo:a&b") {
		t.Fatalf("argument was not passed literally without shell: %+v", res)
	}
	res, err = exec.Execute("cli_mark", map[string]any{"id": "ord-9"})
	if err != nil || !strings.Contains(res["stdout"].(string), "mark:ord-9") {
		t.Fatalf("write command execute failed: %v %+v", err, res)
	}
	t.Logf("CLI_POSITIVE_WRITE %s", cliTestJSON(t, res))
	res, err = exec.Execute("cli_secret", map[string]any{})
	if err != nil {
		t.Fatalf("redact execute failed: %v", err)
	}
	if strings.Contains(res["stdout"].(string), "abcd1234efgh") || !strings.Contains(res["stdout"].(string), "[REDACTED]") {
		t.Fatalf("secret output was not redacted: %+v", res)
	}
	if res["evidence"].(map[string]any)["redacted"] != true {
		t.Fatalf("redacted flag missing: %+v", res)
	}
	t.Logf("CLI_REDACT %s", cliTestJSON(t, res))
	res, err = exec.Execute("cli_env", map[string]any{})
	if err != nil {
		t.Fatalf("env execute failed: %v", err)
	}
	if strings.Contains(cliTestJSON(t, res), "topsecret-value") || res["stdout"].(string) != "env:\n" {
		t.Fatalf("env allowlist leaked environment: %+v", res)
	}
	t.Logf("CLI_ENV_ALLOWLIST %s", cliTestJSON(t, res))
}

func TestCLIExecutorRejections(t *testing.T) {
	t.Setenv("AGENTOS_CLI_HELPER", "1")
	exec := cliTestExecutor(t)
	if _, err := exec.Execute("cli_echo", map[string]any{"id": "bad id"}); err == nil || err.Error() != "invalid_argument:id" {
		t.Fatalf("expected invalid_argument:id, got %v", err)
	} else {
		t.Logf("CLI_NEGATIVE case=param_out_of_bounds err=%v", err)
	}
	if _, err := exec.Execute("cli_echo", map[string]any{}); err == nil || err.Error() != "missing_argument:id" {
		t.Fatalf("expected missing_argument:id, got %v", err)
	} else {
		t.Logf("CLI_NEGATIVE case=missing_argument err=%v", err)
	}
	if _, err := exec.Execute("cli_echo", map[string]any{"id": "abc", "shell": "rm -rf /"}); err == nil || err.Error() != "invalid_argument:shell" {
		t.Fatalf("expected invalid_argument:shell, got %v", err)
	} else {
		t.Logf("CLI_NEGATIVE case=extra_argument err=%v", err)
	}
	if _, err := exec.Execute("cli_bad_hash", map[string]any{"id": "abc"}); err == nil || err.Error() != "executable_hash_mismatch" {
		t.Fatalf("expected executable_hash_mismatch, got %v", err)
	} else {
		t.Logf("CLI_NEGATIVE case=hash_mismatch err=%v", err)
	}
	if _, err := exec.Execute("cli_bad_path", map[string]any{"id": "abc"}); err == nil || err.Error() != "executable_invalid" {
		t.Fatalf("expected executable_invalid, got %v", err)
	} else {
		t.Logf("CLI_NEGATIVE case=missing_executable err=%v", err)
	}
	if _, err := exec.Execute("cli_missing", map[string]any{}); err == nil || err.Error() != "command_not_declared" {
		t.Fatalf("expected command_not_declared, got %v", err)
	} else {
		t.Logf("CLI_NEGATIVE case=not_declared err=%v", err)
	}
	started := time.Now()
	if _, err := exec.Execute("cli_sleep", map[string]any{}); err == nil || err.Error() != "command_timeout" {
		t.Fatalf("expected command_timeout, got %v", err)
	} else if time.Since(started) > 2*time.Second {
		t.Fatalf("timeout enforcement too slow: %s", time.Since(started))
	} else {
		t.Logf("CLI_NEGATIVE case=timeout err=%v elapsed_ms=%d", err, time.Since(started).Milliseconds())
	}
	if _, err := exec.Execute("cli_flood", map[string]any{}); err == nil || err.Error() != "output_limit_exceeded" {
		t.Fatalf("expected output_limit_exceeded, got %v", err)
	} else {
		t.Logf("CLI_NEGATIVE case=output_limit err=%v", err)
	}
	dir := cliTestWriteManifest(t, cliTestManifest(t))
	restricted, err := NewCLIExecutor(dir, []string{"cli_echo"}, []string{t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restricted.Execute("cli_echo", map[string]any{"id": "abc"}); err == nil || err.Error() != "out_of_territory" {
		t.Fatalf("expected out_of_territory for executable path, got %v", err)
	} else {
		t.Logf("CLI_NEGATIVE case=executable_outside_allowed_path err=%v", err)
	}
	notAllowed, err := NewCLIExecutor(dir, []string{"other"}, []string{filepath.Dir(cliTestManifest(t).CLICommands[0].Executable)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := notAllowed.Execute("cli_echo", map[string]any{"id": "abc"}); err == nil || err.Error() != "out_of_territory" {
		t.Fatalf("expected out_of_territory for whitelist, got %v", err)
	} else {
		t.Logf("CLI_NEGATIVE case=outside_whitelist err=%v", err)
	}
}

func cliTestWaitMarker(t *testing.T, path string, timeout time.Duration) int64 {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if info, err := os.Stat(path); err == nil && info.Size() > 0 {
			return info.Size()
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("marker file not written: %s", path)
	return 0
}

func cliTestAssertTreeKilled(t *testing.T, marker string) {
	t.Helper()
	before := cliTestWaitMarker(t, marker, 2*time.Second)
	time.Sleep(700 * time.Millisecond)
	info, err := os.Stat(marker)
	if err != nil {
		t.Fatal(err)
	}
	after := info.Size()
	if after != before {
		t.Fatalf("descendant survived process termination: before=%d after=%d", before, after)
	}
	t.Logf("CLI_TREE_KILL before=%d after=%d", before, after)
}

func TestCLIProcessTreeTimeout(t *testing.T) {
	t.Setenv("AGENTOS_CLI_HELPER", "1")
	ex := cliTestExecutor(t)
	marker := filepath.Join(t.TempDir(), "tree-heartbeat.txt")
	if _, err := ex.Execute("cli_tree", map[string]any{"marker": marker}); err == nil || err.Error() != "command_timeout" {
		t.Fatalf("expected command_timeout, got %v", err)
	}
	cliTestAssertTreeKilled(t, marker)
}

func TestCLIProcessTreeOutputLimit(t *testing.T) {
	t.Setenv("AGENTOS_CLI_HELPER", "1")
	ex := cliTestExecutor(t)
	marker := filepath.Join(t.TempDir(), "flood-heartbeat.txt")
	if _, err := ex.Execute("cli_treeflood", map[string]any{"marker": marker}); err == nil || err.Error() != "output_limit_exceeded" {
		t.Fatalf("expected output_limit_exceeded, got %v", err)
	}
	cliTestAssertTreeKilled(t, marker)
}

func TestCLIProcessTreeSetsidLiveParent(t *testing.T) {
	t.Setenv("AGENTOS_CLI_HELPER", "1")
	ex := cliTestExecutor(t)
	marker := filepath.Join(t.TempDir(), "setsid-heartbeat.txt")
	if _, err := ex.Execute("cli_treesetsid", map[string]any{"marker": marker}); err == nil || err.Error() != "command_timeout" {
		t.Fatalf("expected command_timeout, got %v", err)
	}
	cliTestAssertTreeKilled(t, marker)
	t.Logf("CLI_TREE_SETSID os=%s", runtime.GOOS)
}

func cliTestCapPermitted(bit uint) bool {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "CapPrm:") {
			v, perr := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(line, "CapPrm:")), 16, 64)
			return perr == nil && v&(1<<bit) != 0
		}
	}
	return false
}

func cliTestAmbientBit(out string, bit uint) bool {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "CapAmb:") {
			v, err := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(line, "CapAmb:")), 16, 64)
			return err == nil && v&(1<<bit) != 0
		}
	}
	return false
}

func TestCLISudoWhitelistAndCapabilities(t *testing.T) {
	t.Setenv("AGENTOS_CLI_HELPER", "1")
	ex := cliTestExecutor(t)
	exe, hash, cwd := cliTestExecutable(t)
	cmd := cliSudoTestCommand(exe, hash, cwd)
	target := cmd.Executable
	args := []string{"-test.run", "TestCLIHelperProcess", "--", "emit", "cron.service"}
	spec, err := cliBuildSudoSpec(cmd, target, args, []string{cwd})
	if err != nil {
		t.Fatalf("sudo rule should allow exact cron rule: %v", err)
	}
	wantPrefix := []string{"-n", "-u", "root", target}
	if spec.Elevation != "sudo" || len(spec.Args) != len(wantPrefix)+len(args) {
		t.Fatalf("unexpected sudo invocation: %+v", spec)
	}
	for i, want := range wantPrefix {
		got := spec.Args[i]
		if strings.Contains(want, string(os.PathSeparator)) || strings.Contains(want, "/") {
			if !strings.EqualFold(filepath.Clean(got), filepath.Clean(want)) {
				t.Fatalf("sudo arg %d mismatch: got %q want %q", i, got, want)
			}
			continue
		}
		if got != want {
			t.Fatalf("sudo arg %d mismatch: got %q want %q", i, got, want)
		}
	}
	for i, want := range args {
		if spec.Args[len(wantPrefix)+i] != want {
			t.Fatalf("sudo target argv %d mismatch: %+v", i, spec.Args)
		}
	}
	badArgs := []string{"-test.run", "TestCLIHelperProcess", "--", "emit", "rsyslog.service"}
	if _, err := cliBuildSudoSpec(cmd, target, badArgs, []string{cwd}); err == nil || err.Error() != "sudo_not_allowed" {
		t.Fatalf("non-whitelisted sudo args must be denied, got %v", err)
	}
	if _, err := cliBuildSudoSpec(cmd, target, args, []string{t.TempDir()}); err == nil || err.Error() != "sudo_not_allowed" {
		t.Fatalf("sudo binary outside allowed_paths must be denied, got %v", err)
	}
	badHash := cmd
	sudoCopy := *cmd.Sudo
	sudoCopy.BinarySHA256 = strings.Repeat("0", 64)
	badHash.Sudo = &sudoCopy
	if _, err := cliBuildSudoSpec(badHash, target, args, []string{cwd}); err == nil || err.Error() != "sudo_hash_mismatch" {
		t.Fatalf("sudo binary hash mismatch must be denied, got %v", err)
	}
	if cliSudoSupported() {
		logPath := filepath.Join(t.TempDir(), "sudo-args.json")
		t.Setenv("AGENTOS_CLI_FAKE_SUDO", "1")
		t.Setenv("AGENTOS_CLI_FAKE_SUDO_LOG", logPath)
		res, err := ex.Execute("cli_sudo", map[string]any{"unit": "cron.service"})
		if err != nil {
			t.Fatalf("sudo execution failed: %v", err)
		}
		if ev, _ := res["evidence"].(map[string]any); ev["elevation"] != "sudo" {
			t.Fatalf("elevation evidence missing: %+v", res)
		}
		raw, rerr := os.ReadFile(logPath)
		if rerr != nil {
			t.Fatalf("read fake sudo log: %v", rerr)
		}
		var logged []string
		if jerr := json.Unmarshal(raw, &logged); jerr != nil {
			t.Fatalf("decode fake sudo log: %v", jerr)
		}
		if len(logged) != len(wantPrefix)+len(args) {
			t.Fatalf("unexpected sudo args length: %v", logged)
		}
		if logged[0] != "-n" || logged[1] != "-u" || logged[2] != "root" || !strings.EqualFold(filepath.Clean(logged[3]), filepath.Clean(target)) || logged[4] != args[0] || logged[len(logged)-1] != "cron.service" {
			t.Fatalf("unexpected sudo invoked args: %v", logged)
		}
		if _, err := ex.Execute("cli_sudo", map[string]any{"unit": "rsyslog.service"}); err == nil || err.Error() != "sudo_not_allowed" {
			t.Fatalf("unexpected sudo allow result: %v", err)
		}
	} else if _, err := cliPrepareExecution(cmd, target, args, map[string]string{"unit": "cron.service"}, nil, []string{cwd}); err == nil || err.Error() != "sudo_unsupported" {
		t.Fatalf("sudo must fail closed on unsupported platforms, got %v", err)
	}
	capCmd := cliCapTestCommand(exe, hash, cwd)
	capManifest := CLIManifest{CLICommands: []CLICommand{capCmd}}
	if err := capManifest.Validate(); err != nil {
		t.Fatalf("cap manifest invalid: %v", err)
	}
	capDir := cliTestWriteManifest(t, capManifest)
	capsDenied, err := NewCLIExecutor(capDir, []string{"cli_cap"}, []string{cwd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := capsDenied.Execute("cli_cap", map[string]any{}); err == nil || err.Error() != "capability_not_allowed" {
		t.Fatalf("capability outside policy whitelist must be denied, got %v", err)
	}
	capsEx, err := NewCLIExecutor(capDir, []string{"cli_cap"}, []string{cwd}, []string{"CAP_NET_BIND_SERVICE"})
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "linux" {
		if _, err := capsEx.Execute("cli_cap", map[string]any{}); err == nil || err.Error() != "capability_unsupported" {
			t.Fatalf("non-linux capability use must fail closed, got %v", err)
		}
	} else if cliTestCapPermitted(10) {
		res, err := capsEx.Execute("cli_cap", map[string]any{})
		if err != nil {
			t.Fatalf("linux capability execution failed: %v", err)
		}
		out, _ := res["stdout"].(string)
		if !cliTestAmbientBit(out, 10) {
			t.Fatalf("ambient capability not applied to child: %s", out)
		}
		t.Logf("CLI_CAP_AMBIENT ok stdout=%s", strings.ReplaceAll(strings.TrimSpace(out), "\n", " "))
	} else {
		t.Logf("SKIP_CLI_CAP_AMBIENT current user lacks CAP_NET_BIND_SERVICE")
	}
	t.Logf("CLI_SUDO_SPEC path=%s elevation=%s", spec.Path, spec.Elevation)
}

func TestCLISudoEnumInjectionRejected(t *testing.T) {
	exe, hash, cwd := cliTestExecutable(t)
	badValues := []string{"cron.service\nALL", "cron.service,/bin/sh", "ALL", "all", "cron service", "a=b", "a:b", "a[b]", "a*b", "a?b", "{unit}", "#", "x#y", "^.+$", "x\\", ";", "'", "\"", "%", "!", "~", "x\\y", "x\vALL", "x\fALL"}
	for _, bad := range badValues {
		cmd := cliSudoTestCommand(exe, hash, cwd)
		cmd.Params["unit"] = CLIParam{Type: "string", Enum: []string{"cron.service", bad}, MaxLength: cliTestIntPtr(128)}
		cmd.Sudo.Rules = [][]string{{cmd.Executable, "-test.run", "TestCLIHelperProcess", "--", "emit", "{unit}"}}
		cmd.ArgTemplate = []string{"-test.run", "TestCLIHelperProcess", "--", "emit", "{unit}"}
		m := CLIManifest{CLICommands: []CLICommand{cmd}}
		if err := m.Validate(); err == nil {
			t.Fatalf("bad sudo enum value %q must be rejected", bad)
		}
	}
}

func TestCLISudoRuleWrapperAndPathRejected(t *testing.T) {
	cmd := &CLICommand{Executable: "/usr/bin/systemctl"}
	badRules := [][]string{
		{"/usr/bin/systemctl", "chrt", "-r", "1", "/bin/sh", "-c", "id"},
		{"/usr/bin/systemctl", "xargs", "sh", "-c", "id"},
		{"/usr/bin/systemctl", "find", ".", "-exec", "sh"},
		{"/usr/bin/systemctl", "env", "sh"},
		{"/usr/bin/systemctl", "systemd-run", "sh"},
		{"/usr/bin/systemctl", "nice", "sh"},
		{"/usr/bin/systemctl", "timeout", "5", "sh"},
		{"/usr/bin/systemctl", "setsid", "/bin/sh"},
		{"/usr/bin/systemctl", "pkexec", "/bin/sh"},
		{"/usr/bin/systemctl", "start-stop-daemon", "--start", "--exec", "/bin/sh"},
		{"/usr/bin/systemctl", "nohup", "sh"},
		{"/usr/bin/systemctl", "run-parts", "/tmp/x"},
		{"/usr/bin/systemctl", "systemd-inhibit", "sleep", "1"},
		{"/usr/bin/systemctl", "java", "-jar", "/tmp/x.jar"},
		{"/usr/bin/systemctl", "go", "run", "/tmp/x.go"},
		{"/usr/bin/systemctl", "pip", "install", "/tmp/x"},
		{"/usr/bin/systemctl", "npm", "run", "build"},
		{"/usr/bin/systemctl", "dotnet", "exec", "app.dll"},
		{"/usr/bin/systemctl", "dpkg", "-i", "x.deb"},
		{"/usr/bin/systemctl", "apt-get", "install", "x"},
		{"/usr/bin/systemctl", "rpm", "-i", "x.rpm"},
		{"/usr/bin/systemctl", "gem", "install", "x"},
		{"/usr/bin/systemctl", "cargo", "run"},
		{"/usr/bin/systemctl", "composer", "exec", "x"},
		{"/usr/bin/systemctl", "conda", "run", "x"},
		{"/usr/bin/systemctl", "mamba", "run", "x"},
		{"/usr/bin/systemctl", "brew", "install", "x"},
		{"/usr/bin/systemctl", "restart", "/bin/bash"},
		{"/usr/bin/systemctl", "restart", "/usr/bin/SH"},
		{"/usr/bin/systemctl", "restart", "SH.EXE"},
		{"/usr/bin/systemctl", "restart", "BASH.EXE"},
		{"/usr/bin/systemctl", "restart", "python3.13"},
		{"/usr/bin/systemctl", "restart", "perl5"},
		{"/usr/bin/systemctl", "restart", "bash-5.1"},
		{"/usr/bin/systemctl", "restart", "busybox"},
		{"/usr/bin/systemctl", "restart", "busybox-suid"},
		{"/usr/bin/systemctl", "restart", "busybox.nosuid"},
		{"/usr/bin/systemctl", "restart", "busybox-static"},
		{"/usr/bin/systemctl", "restart", "/usr/bin/sh/"},
		{"/usr/bin/systemctl", "restart", "/usr/bin/xargs/."},
		{"/usr/bin/systemctl", "restart", "//usr/bin/xargs"},
		{"/usr/bin/systemctl", "restart", "/usr/bin/../bin/xargs"},
		{"/usr/bin/systemctl", "restart", ".."},
	}
	for _, rule := range badRules {
		if err := cliValidateSudoRule(cmd, rule); err == nil {
			t.Fatalf("sudo rule must be rejected: %v", rule)
		}
	}
	badExecutables := []string{
		"/bin/sh", "/bin/bash", "/usr/bin/SH", "/usr/bin/SH.EXE", "/usr/bin/BASH.EXE",
		"/usr/bin/chrt", "/usr/bin/setsid", "/usr/bin/start-stop-daemon", "/usr/bin/run-parts",
		"/usr/bin/systemd-inhibit", "/usr/bin/systemd-run", "/usr/bin/pkexec", "/usr/bin/xargs",
		"/usr/bin/find", "/usr/bin/env", "/usr/bin/nice", "/usr/bin/timeout", "/usr/bin/nohup",
		"/usr/bin/java", "/usr/bin/java17", "/usr/bin/go", "/usr/bin/pip",
		"/usr/bin/npm", "/usr/bin/dotnet", "/usr/bin/dpkg", "/usr/bin/rpm", "/usr/bin/apt-get",
		"/usr/bin/yum", "/usr/bin/dnf", "/usr/bin/apk", "/usr/bin/gem", "/usr/bin/cargo",
		"/usr/bin/composer", "/usr/bin/conda", "/usr/bin/mamba", "/usr/bin/brew",
		"/usr/bin/python3.13", "/bin/busybox-suid",
	}
	for _, exe := range badExecutables {
		badCmd := &CLICommand{Executable: exe}
		if err := cliValidateSudoRule(badCmd, []string{exe}); err == nil {
			t.Fatalf("sudo rule executable must be rejected: %s", exe)
		}
	}
	goodArgs := []string{
		"ssh", "sshd", "sshd.service", "docker", "docker.service", "docker-compose",
		"snapd", "snapd.service", "node_exporter", "node_exporter.service",
		"apt-daily.service", "apt-daily.timer", "dnf-makecache.service", "nix-daemon.service",
		"pipenv", "gemini", "cron.service", "nginx.service", "postgresql.service",
		"systemd-resolved.service", "/etc/systemd/system/x.service",
	}
	for _, arg := range goodArgs {
		rule := []string{"/usr/bin/systemctl", "restart", arg}
		if err := cliValidateSudoRule(cmd, rule); err != nil {
			t.Fatalf("good rule rejected for arg %q: %v", arg, err)
		}
	}
	if !cliPathCanonical("/") || !cliPathCanonical("/usr/bin/systemctl") || cliPathCanonical("/usr/bin/systemctl/") || cliPathCanonical("/usr/bin/./systemctl") || cliPathCanonical("//usr/bin/systemctl") || cliPathCanonical("/usr/bin/../bin/systemctl") || cliPathCanonical("/usr/bin/\tsystemctl") || cliPathCanonical("/usr/bin/systemctl\n") {
		t.Fatalf("path canonicalization unexpected")
	}
	goodRule := []string{"/usr/bin/systemctl", "restart", "cron.service"}
	if err := cliValidateSudoRule(cmd, goodRule); err != nil {
		t.Fatalf("good rule rejected: %v", err)
	}
}

func TestCLIAuditReasonSanitized(t *testing.T) {
	t.Setenv("AGENTOS_CLI_HELPER", "1")
	_, _, cwd := cliTestExecutable(t)
	m := cliTestManifest(t)
	dir := cliTestWriteManifest(t, m)
	t.Setenv("AGENTOS_ANCHOR_CLI_COMMANDS_DIR", dir)
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	polRaw, _ := json.Marshal(map[string]any{
		"rate_per_minute": 100, "audit_file": auditPath,
		"allowed_commands": []string{"cli_echo"}, "allowed_paths": []string{cwd},
	})
	polPath := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(polPath, polRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := NewBackend(polPath)
	if err != nil {
		t.Fatal(err)
	}
	_, callErr := b.InvokeWithMeta(ToolDef{Name: System + ".cli_echo", Kind: "cli_command", ReadOnly: true},
		map[string]any{"id": "abc", "password=supersecret": "x"}, AuditMeta{CommandRef: "cmd-audit-1"})
	if callErr == nil {
		t.Fatalf("expected invalid_argument error")
	}
	export, err := b.AuditExport(0, 100)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(export)
	if strings.Contains(string(raw), "supersecret") || strings.Contains(string(raw), "password") {
		t.Fatalf("audit leaked user-provided key/value: %s", string(raw))
	}
	found := false
	for _, rec := range export.Records {
		if rec.EventType == "tool_call" && rec.Outcome != "started" {
			if rec.Reason != "invalid_argument" {
				t.Fatalf("audit reason not normalized: %+v", rec)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("completion audit record missing: %+v", export.Records)
	}
}

func TestCLIManifestValidation(t *testing.T) {
	exe, hash, cwd := cliTestExecutable(t)
	base := func() CLICommand {
		return cliTestCommand(exe, hash, cwd, "c1", "echo")
	}
	ruleCmd := func(executable string, rule []string, bin string) func(*CLICommand) {
		return func(c *CLICommand) {
			c.Executable = executable
			c.ArgTemplate = nil
			c.Params = nil
			c.Sudo = &CLISudo{Enabled: true, Binary: bin, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{rule}}
		}
	}
	bad := []struct {
		name string
		mod  func(*CLICommand)
	}{
		{"relative_executable", func(c *CLICommand) { c.Executable = "usr/bin/echo" }},
		{"dotdot_executable", func(c *CLICommand) {
			c.Executable = cwd + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "x"
		}},
		{"exe_trailing_slash", func(c *CLICommand) { c.Executable = "/usr/bin/demo/" }},
		{"exe_dot_segment", func(c *CLICommand) { c.Executable = "/usr/bin/./demo" }},
		{"exe_double_slash", func(c *CLICommand) { c.Executable = "//usr/bin/demo" }},
		{"exe_dotdot_segment", func(c *CLICommand) { c.Executable = "/usr/bin/../bin/demo" }},
		{"sudo_binary_trailing_slash", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "restart", "cron.service"}, "/usr/bin/sudo/")},
		{"sudo_binary_dot_segment", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "restart", "cron.service"}, "/usr/bin/./sudo")},
		{"sudo_arg_chrt_shell", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "chrt", "-r", "1", "/bin/sh"}, "")},
		{"sudo_arg_setsid_shell", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "setsid", "/bin/sh", "-c", "id"}, "")},
		{"sudo_arg_start_stop_daemon", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "start-stop-daemon", "--start", "--exec", "/bin/sh"}, "")},
		{"sudo_arg_run_parts", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "run-parts", "/tmp/x"}, "")},
		{"sudo_arg_systemd_inhibit", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "systemd-inhibit", "sleep", "1"}, "")},
		{"sudo_arg_pkexec", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "pkexec", "/bin/sh"}, "")},
		{"sudo_arg_java", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "java", "-jar", "app.jar"}, "")},
		{"sudo_arg_go", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "go", "version"}, "")},
		{"sudo_arg_pip", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "pip", "install", "pkg"}, "")},
		{"sudo_arg_npm", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "npm", "run", "build"}, "")},
		{"sudo_arg_dotnet", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "dotnet", "exec", "app.dll"}, "")},
		{"sudo_arg_dpkg", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "dpkg", "-i", "x.deb"}, "")},
		{"sudo_arg_apt", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "apt-get", "install", "x"}, "")},
		{"sudo_arg_gem", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "gem", "install", "x"}, "")},
		{"sudo_arg_cargo", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "cargo", "run"}, "")},
		{"sudo_arg_composer", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "composer", "exec", "x"}, "")},
		{"sudo_arg_conda", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "conda", "run", "x"}, "")},
		{"sudo_arg_mamba", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "mamba", "run", "x"}, "")},
		{"sudo_arg_brew", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "brew", "install", "x"}, "")},
		{"sudo_arg_path_trailing_slash", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "restart", "/usr/bin/sh/"}, "")},
		{"sudo_arg_path_dot_segment", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "restart", "/usr/bin/xargs/."}, "")},
		{"sudo_arg_path_double_slash", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "restart", "//usr/bin/xargs"}, "")},
		{"sudo_arg_path_dotdot", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "restart", "/usr/bin/../bin/xargs"}, "")},
		{"sudo_arg_dotdot_token", ruleCmd("/usr/bin/systemctl", []string{"/usr/bin/systemctl", "restart", ".."}, "")},
		{"bad_hash", func(c *CLICommand) { c.ExecutableSHA256 = "abc" }},
		{"relative_cwd", func(c *CLICommand) { c.Cwd = "relative/dir" }},
		{"timeout_zero", func(c *CLICommand) { c.TimeoutMs = 0 }},
		{"output_zero", func(c *CLICommand) { c.MaxOutputBytes = 0 }},
		{"unknown_placeholder", func(c *CLICommand) { c.ArgTemplate = append(c.ArgTemplate, "{missing}") }},
		{"unused_param", func(c *CLICommand) { c.Params["unused"] = CLIParam{Type: "string"} }},
		{"bad_env_name", func(c *CLICommand) { c.EnvAllowlist = []string{"BAD-NAME"} }},
		{"bad_redact", func(c *CLICommand) { c.RedactPatterns = []string{"("} }},
		{"stdin_pipe", func(c *CLICommand) { c.StdinMode = "pipe" }},
		{"write_without_approval", func(c *CLICommand) {
			c.SideEffect, c.Sensitivity = "reversible_write", "S2"
		}},
		{"irreversible_without_double", func(c *CLICommand) {
			c.SideEffect, c.Sensitivity, c.Approval, c.Confirm = "irreversible_write", "S2", "per_call", true
		}},
		{"subcommand_not_allowed", func(c *CLICommand) { c.Subcommand = "danger" }},
		{"unknown_capability", func(c *CLICommand) { c.Capabilities = []string{"CAP_NOT_REAL"} }},
		{"duplicate_capability", func(c *CLICommand) { c.Capabilities = []string{"CAP_KILL", "CAP_KILL"} }},
		{"sudo_no_rules", func(c *CLICommand) { c.Sudo = &CLISudo{Enabled: true} }},
		{"sudo_rule_wrong_exe", func(c *CLICommand) { c.Sudo = &CLISudo{Enabled: true, Rules: [][]string{{"/usr/bin/other"}}} }},
		{"sudo_rule_wildcard", func(c *CLICommand) {
			c.Sudo = &CLISudo{Enabled: true, Rules: [][]string{{c.Executable, "*"}}}
		}},
		{"sudo_rule_all", func(c *CLICommand) {
			c.Sudo = &CLISudo{Enabled: true, Rules: [][]string{{c.Executable, "ALL"}}}
		}},
		{"sudo_disabled_with_rules", func(c *CLICommand) {
			c.Sudo = &CLISudo{Enabled: false, Rules: [][]string{{c.Executable}}}
		}},
		{"sudo_with_capability", func(c *CLICommand) {
			c.Capabilities = []string{"CAP_KILL"}
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{c.Executable, "-test.run=TestCLIHelperProcess", "--", "emit", "cron.service"}}}
		}},
		{"sudo_missing_binary_sha", func(c *CLICommand) {
			c.Sudo = &CLISudo{Enabled: true, Rules: [][]string{{c.Executable, "-test.run=TestCLIHelperProcess", "--", "emit", "cron.service"}}}
		}},
		{"sudo_bad_binary_sha", func(c *CLICommand) {
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: "abc", Rules: [][]string{{c.Executable, "-test.run=TestCLIHelperProcess", "--", "emit", "cron.service"}}}
		}},
		{"sudo_python312", func(c *CLICommand) {
			c.Executable = "/usr/bin/python3.12"
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{c.Executable}}}
		}},
		{"sudo_perl5", func(c *CLICommand) {
			c.Executable = "/usr/bin/perl5"
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{c.Executable}}}
		}},
		{"sudo_awk", func(c *CLICommand) {
			c.Executable = "/usr/bin/awk"
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{c.Executable}}}
		}},
		{"sudo_busybox", func(c *CLICommand) {
			c.Executable = "/bin/busybox"
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{c.Executable}}}
		}},
		{"sudo_Rscript", func(c *CLICommand) {
			c.Executable = "/usr/bin/Rscript"
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{c.Executable}}}
		}},
		{"sudo_xargs", func(c *CLICommand) {
			c.Executable = "/usr/bin/xargs"
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{c.Executable}}}
		}},
		{"sudo_nice", func(c *CLICommand) {
			c.Executable = "/usr/bin/nice"
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{c.Executable}}}
		}},
		{"sudo_find", func(c *CLICommand) {
			c.Executable = "/usr/bin/find"
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{c.Executable}}}
		}},
		{"sudo_timeout", func(c *CLICommand) {
			c.Executable = "/usr/bin/timeout"
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{c.Executable}}}
		}},
		{"sudo_systemd_run", func(c *CLICommand) {
			c.Executable = "/usr/bin/systemd-run"
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{c.Executable}}}
		}},
		{"sudo_nohup", func(c *CLICommand) {
			c.Executable = "/usr/bin/nohup"
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{c.Executable}}}
		}},
		{"sudo_busybox_static", func(c *CLICommand) {
			c.Executable = "/bin/busybox-static"
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{c.Executable}}}
		}},
		{"sudo_busybox_nosuid", func(c *CLICommand) {
			c.Executable = "/bin/busybox.nosuid"
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{c.Executable}}}
		}},
		{"sudo_token_hash", func(c *CLICommand) {
			c.Executable = "/usr/bin/demo"
			c.ArgTemplate = append(c.ArgTemplate, "#")
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{"/usr/bin/demo", "-test.run", "TestCLIHelperProcess", "--", "emit", "#"}}}
		}},
		{"sudo_token_regex", func(c *CLICommand) {
			c.Executable = "/usr/bin/demo"
			c.ArgTemplate = append(c.ArgTemplate, "^.+$")
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{"/usr/bin/demo", "-test.run", "TestCLIHelperProcess", "--", "emit", "^.+$"}}}
		}},
		{"sudo_token_backslash", func(c *CLICommand) {
			c.Executable = "/usr/bin/demo"
			c.ArgTemplate = append(c.ArgTemplate, "x\\")
			c.Sudo = &CLISudo{Enabled: true, BinarySHA256: c.ExecutableSHA256, Rules: [][]string{{"/usr/bin/demo", "-test.run", "TestCLIHelperProcess", "--", "emit", "x\\"}}}
		}},
	}
	for _, c := range bad {
		cmd := base()
		c.mod(&cmd)
		m := CLIManifest{CLICommands: []CLICommand{cmd}}
		if err := m.Validate(); err == nil {
			t.Fatalf("case %s expected validation error", c.name)
		} else {
			t.Logf("CLI_MANIFEST_NEGATIVE case=%s err=%v", c.name, err)
		}
	}
	good := base()
	goodManifest := CLIManifest{CLICommands: []CLICommand{good}}
	if err := goodManifest.Validate(); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	sudoGood := cliSudoTestCommand(exe, hash, cwd)
	sudoManifest := CLIManifest{CLICommands: []CLICommand{sudoGood}}
	if err := sudoManifest.Validate(); err != nil {
		t.Fatalf("valid sudo manifest rejected: %v", err)
	}
	mixedManifest := CLIManifest{CLICommands: []CLICommand{cliSudoTestCommand(exe, hash, cwd), cliCapTestCommand(exe, hash, cwd)}}
	if err := mixedManifest.Validate(); err == nil || !strings.Contains(err.Error(), "mix sudo and capabilities") {
		t.Fatalf("mixed sudo+capabilities manifest must be rejected, got %v", err)
	}
	dir := t.TempDir()
	raw := {{BT}}{"cli_commands":[],"unknown_field":true}{{BT}}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCLIManifestDir(dir); err == nil {
		t.Fatalf("unknown field must be rejected")
	}
}

func TestCLIGeneratedManifestLoads(t *testing.T) {
	var lastErr error
	for _, dir := range []string{filepath.Join("..", "..", "cli_commands"), "cli_commands"} {
		if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
			lastErr = err
			continue
		}
		if _, err := LoadCLIManifestDir(dir); err != nil {
			t.Fatalf("generated cli manifest invalid: %v", err)
		}
		return
	}
	t.Fatalf("generated cli manifest missing: %v", lastErr)
}
`
