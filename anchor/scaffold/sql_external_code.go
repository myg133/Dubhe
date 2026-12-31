package scaffold

const generatedSQLExecGo = `package anchor

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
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
	"unicode/utf8"
)

var (
	sqlIDPattern     = regexp.MustCompile({{BT}}^[a-z][a-z0-9_-]{1,63}${{BT}})
	sqlSkillPattern  = regexp.MustCompile({{BT}}^[a-z][a-z0-9._-]{0,63}${{BT}})
	sqlEnvPattern    = regexp.MustCompile({{BT}}^[A-Z][A-Z0-9_]{1,63}${{BT}})
	sqlParamPattern  = regexp.MustCompile({{BT}}^[a-z][a-z0-9_]{0,63}${{BT}})
	sqlColumnPattern = regexp.MustCompile({{BT}}^[A-Za-z_][A-Za-z0-9_]{0,63}${{BT}})
	sqlSHA256Pattern = regexp.MustCompile({{BT}}^[0-9a-f]{64}${{BT}})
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
	ID                  string                      {{BT}}json:"id"{{BT}}
	SkillID             string                      {{BT}}json:"skill_id,omitempty"{{BT}}
	Name                string                      {{BT}}json:"name,omitempty"{{BT}}
	Description         string                      {{BT}}json:"description,omitempty"{{BT}}
	Engine              string                      {{BT}}json:"engine,omitempty"{{BT}}
	SQL                 string                      {{BT}}json:"sql"{{BT}}
	Params              map[string]SQLTemplateParam {{BT}}json:"params,omitempty"{{BT}}
	Mode                string                      {{BT}}json:"mode"{{BT}}
	SideEffect          string                      {{BT}}json:"side_effect"{{BT}}
	Sensitivity         string                      {{BT}}json:"sensitivity"{{BT}}
	Approval            string                      {{BT}}json:"approval,omitempty"{{BT}}
	Confirm             bool                        {{BT}}json:"confirm,omitempty"{{BT}}
	RowLimit            int                         {{BT}}json:"row_limit"{{BT}}
	ColumnLimit         int                         {{BT}}json:"column_limit"{{BT}}
	StatementTimeoutMs  int                         {{BT}}json:"statement_timeout_ms"{{BT}}
	MaxAffectedRows     int                         {{BT}}json:"max_affected_rows,omitempty"{{BT}}
	SensitiveColumns    []string                    {{BT}}json:"sensitive_columns,omitempty"{{BT}}
	Idempotent          *bool                       {{BT}}json:"idempotent,omitempty"{{BT}}
	Rollback            string                      {{BT}}json:"rollback,omitempty"{{BT}}
	AllowMultiStatement bool                        {{BT}}json:"allow_multi_statement,omitempty"{{BT}}
	AllowDDL            bool                        {{BT}}json:"allow_ddl,omitempty"{{BT}}
	AllowProcedure      bool                        {{BT}}json:"allow_procedure,omitempty"{{BT}}
	AllowCopy           bool                        {{BT}}json:"allow_copy,omitempty"{{BT}}
	Columns             []string                    {{BT}}json:"columns,omitempty"{{BT}}
}

type SQLExternalCredential struct {
	Source     string {{BT}}json:"source"{{BT}}
	SourceEnv  string {{BT}}json:"source_env,omitempty"{{BT}}
	SourceFile string {{BT}}json:"source_file,omitempty"{{BT}}
	Delivery   string {{BT}}json:"delivery"{{BT}}
	TargetEnv  string {{BT}}json:"target_env,omitempty"{{BT}}
}

type SQLExternal struct {
	Executable       string                 {{BT}}json:"executable"{{BT}}
	ExecutableSHA256 string                 {{BT}}json:"executable_sha256"{{BT}}
	ArgTemplate      []string               {{BT}}json:"arg_template"{{BT}}
	Cwd              string                 {{BT}}json:"cwd"{{BT}}
	InputFormat      string                 {{BT}}json:"input_format,omitempty"{{BT}}
	OutputFormat     string                 {{BT}}json:"output_format"{{BT}}
	FieldDelimiter   string                 {{BT}}json:"field_delimiter,omitempty"{{BT}}
	MaxOutputBytes   int                    {{BT}}json:"max_output_bytes"{{BT}}
	EnvAllowlist     []string               {{BT}}json:"env_allowlist,omitempty"{{BT}}
	RedactPatterns   []string               {{BT}}json:"redact_patterns,omitempty"{{BT}}
	Credential       *SQLExternalCredential {{BT}}json:"credential"{{BT}}
}

type SQLManifest struct {
	External     *SQLExternal  {{BT}}json:"external,omitempty"{{BT}}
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
	Manifest     *SQLManifest
	Allowed      map[string]bool
	AllowedPaths []string
	redact       []*regexp.Regexp
	templates    map[string]*sqlPrepared
}

type sqlExternalRequest struct {
	TemplateID string {{BT}}json:"template_id"{{BT}}
	Mode       string {{BT}}json:"mode"{{BT}}
	Engine     string {{BT}}json:"engine"{{BT}}
	SQL        string {{BT}}json:"sql"{{BT}}
	Params     []any  {{BT}}json:"params"{{BT}}
	Credential string {{BT}}json:"credential,omitempty"{{BT}}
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
	if m.External != nil {
		if err := sqlValidateExternal(m.External); err != nil {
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
		if err := sqlValidateTemplate(t, m.External.OutputFormat); err != nil {
			return fmt.Errorf("template %q: %w", t.ID, err)
		}
		if seen[t.ID] {
			return fmt.Errorf("duplicate template id %q", t.ID)
		}
		seen[t.ID] = true
	}
	return nil
}

func sqlValidateExternal(ext *SQLExternal) error {
	if err := sqlValidateExternalCommand(ext); err != nil {
		return err
	}
	if err := sqlValidateExternalCredential(ext); err != nil {
		return err
	}
	return sqlValidateExternalEnvRedact(ext)
}

func sqlValidateExternalCommand(ext *SQLExternal) error {
	if ext.Executable == "" || len(ext.Executable) > 1024 || !sqlPathCanonical(ext.Executable) {
		return errors.New("executable must be a canonical absolute path")
	}
	if sqlForbiddenExternalExecutable(sqlPathBase(ext.Executable)) {
		return errors.New("executable must not be a shell, interpreter or wrapper")
	}
	if !sqlSHA256Pattern.MatchString(ext.ExecutableSHA256) {
		return errors.New("executable_sha256 must be 64 lowercase hex characters")
	}
	if len(ext.ArgTemplate) > 32 {
		return errors.New("too many arg_template entries")
	}
	for _, tok := range ext.ArgTemplate {
		if err := sqlValidateArgToken(tok); err != nil {
			return err
		}
	}
	if ext.Cwd == "" || len(ext.Cwd) > 1024 || !sqlPathCanonical(ext.Cwd) {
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
	if err := sqlValidateDelimiter(ext); err != nil {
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

func sqlValidateDelimiter(ext *SQLExternal) error {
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

func sqlValidateArgToken(tok string) error {
	if len(tok) > 256 || strings.ContainsRune(tok, 0) || strings.ContainsAny(tok, "\r\n") {
		return errors.New("invalid arg_template token")
	}
	if strings.TrimSpace(tok) == "" {
		return errors.New("empty arg_template literal")
	}
	if strings.ContainsAny(tok, "{}") {
		return errors.New("arg_template tokens must be fixed literals")
	}
	if sqlSensitiveArgToken(tok) {
		return errors.New("arg_template must not contain credential flags")
	}
	return nil
}

func sqlSensitiveArgToken(tok string) bool {
	lower := strings.ToLower(tok)
	for _, bad := range []string{"password", "passwd", "secret", "token", "credential", "api_key", "apikey", "pgpassword", "mysql_pwd", "sqlcmdpassword"} {
		if strings.Contains(lower, bad) {
			return true
		}
	}
	if lower == "-p" || (strings.HasPrefix(lower, "-p") && len(lower) > 2 && !sqlDigitsOnly(lower[2:])) {
		return true
	}
	return false
}

func sqlDigitsOnly(s string) bool {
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

func sqlValidateExternalCredential(ext *SQLExternal) error {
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
	if c.Source == "env" {
		if c.SourceFile != "" {
			return errors.New("credential source_file only applies to source=file")
		}
		if !sqlEnvPattern.MatchString(c.SourceEnv) {
			return errors.New("invalid credential source_env")
		}
	} else {
		if c.SourceEnv != "" {
			return errors.New("credential source_env only applies to source=env")
		}
		if !sqlPathCanonical(c.SourceFile) {
			return errors.New("credential source_file must be a canonical absolute path")
		}
	}
	if c.Delivery == "env" {
		if !sqlEnvPattern.MatchString(c.TargetEnv) {
			return errors.New("invalid credential target_env")
		}
	} else {
		if c.TargetEnv != "" {
			return errors.New("credential target_env only applies to delivery=env")
		}
		if ext.InputFormat != "json" {
			return errors.New("credential delivery stdin requires input_format json")
		}
	}
	return nil
}

func sqlValidateExternalEnvRedact(ext *SQLExternal) error {
	if len(ext.EnvAllowlist) > 32 {
		return errors.New("too many env_allowlist entries")
	}
	seen := map[string]bool{}
	for _, name := range ext.EnvAllowlist {
		if !sqlEnvPattern.MatchString(name) {
			return errors.New("invalid env_allowlist entry")
		}
		if sqlSensitiveEnvName(name) {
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

func sqlSensitiveEnvName(name string) bool {
	upper := strings.ToUpper(name)
	for _, bad := range []string{"PASSWORD", "PASSWD", "SECRET", "TOKEN", "CREDENTIAL", "APIKEY", "API_KEY", "PRIVATE_KEY", "ACCESS_KEY", "MYSQL_PWD", "PGPASSFILE", "DSN"} {
		if strings.Contains(upper, bad) {
			return true
		}
	}
	return strings.HasSuffix(upper, "_KEY") || strings.HasSuffix(upper, "_PASS")
}

func sqlValidateTemplate(t *SQLTemplate, outputFormat string) error {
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
	if err := sqlValidateExtendedPolicy(t, outputFormat); err != nil {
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

func sqlValidateExtendedPolicy(t *SQLTemplate, outputFormat string) error {
	if err := sqlValidateTemplateColumns(t, outputFormat); err != nil {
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

func sqlValidateTemplateColumns(t *SQLTemplate, outputFormat string) error {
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
			if !sqlColumnPattern.MatchString(c) {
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
	stmts, err := sqlSplitStatements(tokens, t.AllowMultiStatement)
	if err != nil {
		return err
	}
	for _, st := range stmts {
		if err := sqlValidateSingleStatement(t, st); err != nil {
			return err
		}
	}
	return nil
}

func sqlSplitStatements(tokens []sqlToken, allowMulti bool) ([][]sqlToken, error) {
	if !allowMulti {
		for _, tok := range tokens {
			if tok.kind == "semi" {
				return nil, errors.New("sql must not contain semicolon")
			}
		}
		return [][]sqlToken{tokens}, nil
	}
	out := [][]sqlToken{}
	cur := []sqlToken{}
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

func sqlValidateSingleStatement(t *SQLTemplate, tokens []sqlToken) error {
	words := sqlWords(tokens)
	if len(words) == 0 {
		return errors.New("sql statement is empty")
	}
	for _, w := range words {
		if sqlEscapeWords[w] {
			return fmt.Errorf("sql uses forbidden keyword or function %s", w)
		}
		if sqlDDLWords[w] && !t.AllowDDL {
			return fmt.Errorf("sql must not contain DDL keyword %s", w)
		}
		if sqlCopyWords[w] && !t.AllowCopy {
			return errors.New("sql must not contain COPY keyword")
		}
		if sqlProcedureWords[w] && !t.AllowProcedure {
			return fmt.Errorf("sql must not contain procedure keyword %s", w)
		}
	}
	if t.Mode == "read_only" {
		return sqlValidateReadOnlyStatement(words)
	}
	return sqlValidateWriteStatement(t, words)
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

func sqlValidateWriteStatement(t *SQLTemplate, words []string) error {
	first := words[0]
	if first == "INSERT" || first == "UPDATE" || first == "DELETE" {
		if first == "UPDATE" || first == "DELETE" {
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
	if first == "COPY" && t.AllowCopy {
		for _, w := range words {
			if w == "PROGRAM" {
				return errors.New("sql must not use COPY PROGRAM")
			}
		}
		return nil
	}
	if t.AllowDDL && sqlDDLWords[first] {
		return nil
	}
	if t.AllowProcedure && sqlProcedureWords[first] {
		return nil
	}
	return errors.New("write template must start with INSERT, UPDATE or DELETE")
}

var sqlDDLWords = map[string]bool{
	"CREATE": true, "ALTER": true, "DROP": true, "TRUNCATE": true,
	"GRANT": true, "REVOKE": true, "ATTACH": true, "DETACH": true,
	"VACUUM": true, "PRAGMA": true, "MERGE": true,
}

var sqlProcedureWords = map[string]bool{
	"CALL": true, "DO": true, "EXECUTE": true, "EXEC": true,
}

var sqlCopyWords = map[string]bool{
	"COPY": true,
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
			tokens = append(tokens, sqlToken{kind: "semi", text: ";", start: i, end: i + 1})
			i++
			continue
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

func NewSQLExecutor(templatesDir string, allowedIDs []string, allowedPaths []string) (*SQLExecutor, error) {
	m, err := LoadSQLManifestDir(templatesDir)
	if err != nil {
		return nil, errors.New("sql_templates_invalid")
	}
	cliInitProcessTracking()
	e := &SQLExecutor{Manifest: m, Allowed: map[string]bool{}, AllowedPaths: append([]string(nil), allowedPaths...), templates: map[string]*sqlPrepared{}}
	for _, id := range allowedIDs {
		if id != "" {
			e.Allowed[id] = true
		}
	}
	if m.External != nil {
		for _, pat := range m.External.RedactPatterns {
			re, rerr := regexp.Compile(pat)
			if rerr != nil {
				return nil, errors.New("sql_templates_invalid")
			}
			e.redact = append(e.redact, re)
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

func sqlRenderSQL(src, engine string, order []string, bound []any) (string, error) {
	tokens, err := sqlScanSQL(src)
	if err != nil {
		return "", errors.New("sql_template_invalid")
	}
	var b strings.Builder
	last := 0
	idx := 0
	for _, tok := range tokens {
		if tok.kind != "placeholder" {
			continue
		}
		if idx >= len(order) || idx >= len(bound) || tok.text != order[idx] {
			return "", errors.New("sql_template_invalid")
		}
		lit, lerr := sqlLiteral(bound[idx], engine)
		if lerr != nil {
			return "", lerr
		}
		b.WriteString(src[last:tok.start])
		b.WriteString(lit)
		last = tok.end
		idx++
	}
	b.WriteString(src[last:])
	return b.String(), nil
}

func sqlLiteral(v any, engine string) (string, error) {
	switch t := v.(type) {
	case string:
		if strings.ContainsRune(t, 0) {
			return "", errors.New("sql_argument_invalid")
		}
		if engine == "postgres" {
			esc := strings.ReplaceAll(t, "\\", "\\\\")
			esc = strings.ReplaceAll(esc, "'", "''")
			return "E'" + esc + "'", nil
		}
		if engine == "mysql" {
			esc := strings.ReplaceAll(t, "\\", "\\\\")
			esc = strings.ReplaceAll(esc, "'", "''")
			return "'" + esc + "'", nil
		}
		return "'" + strings.ReplaceAll(t, "'", "''") + "'", nil
	case int64:
		return strconv.FormatInt(t, 10), nil
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return "", errors.New("sql_argument_invalid")
		}
		return strconv.FormatFloat(t, 'g', -1, 64), nil
	case bool:
		if t {
			return "TRUE", nil
		}
		return "FALSE", nil
	default:
		return "", errors.New("sql_argument_invalid")
	}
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
	digest := sqlParamsDigest(norm)
	ext := e.Manifest.External
	if ext == nil {
		return nil, errors.New("external_executor_unavailable")
	}
	exe, hashHex, err := e.sqlResolveExecutable(ext)
	if err != nil {
		return nil, err
	}
	env, secret, err := sqlPrepareCredential(ext, e.AllowedPaths)
	if err != nil {
		return nil, err
	}
	input, err := sqlBuildInput(ext, p, bound, secret)
	if err != nil {
		return nil, err
	}
	res, reason := execRunProcess(execProcessSpec{
		Path: exe, Args: ext.ArgTemplate, Dir: ext.Cwd, Env: env, Stdin: input,
		TimeoutMs: p.Template.StatementTimeoutMs, MaxOutput: ext.MaxOutputBytes,
	})
	switch reason {
	case "output_limit":
		return nil, errors.New("output_limit_exceeded")
	case "timeout":
		return nil, errors.New("statement_timeout")
	case "exit_nonzero":
		return nil, fmt.Errorf("external_exit_nonzero:%d", res.ExitCode)
	case "exec_failed":
		return nil, errors.New("external_exec_failed")
	}
	outText, redOut := sqlRedactText(string(res.Stdout), secret, e.redact)
	_, redErr := sqlRedactText(string(res.Stderr), secret, e.redact)
	redacted := redOut || redErr
	if p.Template.Mode == "read_only" {
		return e.execExternalRead(p, digest, hashHex, res, outText, redacted, secret)
	}
	return e.execExternalWrite(p, digest, hashHex, res, outText, redacted)
}

func (e *SQLExecutor) execExternalRead(p *sqlPrepared, digest, hashHex string, res execProcessResult, outText string, redacted bool, secret string) (map[string]any, error) {
	ext := e.Manifest.External
	cols, rows, err := sqlParseReadOutput(ext.OutputFormat, ext.FieldDelimiter, p.Template, outText)
	if err != nil {
		return nil, err
	}
	var redactedRows bool
	cols, rows, redactedRows = sqlSanitizeResult(cols, rows, secret, e.redact)
	if redactedRows {
		redacted = true
	}
	evidence := sqlExternalEvidence(p, digest, hashHex, res, redacted)
	evidence["row_count"] = len(rows)
	evidence["column_count"] = len(cols)
	return map[string]any{
		"template_id": p.Template.ID, "mode": "read_only", "executor": "external",
		"columns": cols, "rows": rows, "row_count": len(rows), "column_count": len(cols),
		"evidence": evidence,
	}, nil
}

func (e *SQLExecutor) execExternalWrite(p *sqlPrepared, digest, hashHex string, res execProcessResult, outText string, redacted bool) (map[string]any, error) {
	ext := e.Manifest.External
	affected, err := sqlParseWriteOutput(ext.OutputFormat, ext.FieldDelimiter, outText)
	if err != nil {
		return nil, err
	}
	if affected > int64(p.Template.MaxAffectedRows) {
		return nil, errors.New("max_affected_rows_exceeded")
	}
	evidence := sqlExternalEvidence(p, digest, hashHex, res, redacted)
	evidence["affected_rows"] = affected
	evidence["max_affected_rows"] = p.Template.MaxAffectedRows
	return map[string]any{
		"template_id": p.Template.ID, "mode": "write", "executor": "external",
		"affected_rows": affected, "committed": true, "evidence": evidence,
	}, nil
}

func sqlExternalEvidence(p *sqlPrepared, digest, hashHex string, res execProcessResult, redacted bool) map[string]any {
	return map[string]any{
		"statement_id": p.Template.ID, "mode": p.Template.Mode,
		"params_digest": digest, "elapsed_ms": res.ElapsedMs, "timeout_ms": p.Template.StatementTimeoutMs,
		"executor": "external", "executable_sha256": hashHex, "exit_code": 0,
		"stdout_bytes": len(res.Stdout), "stderr_bytes": len(res.Stderr),
		"stdout_sha256": sqlSHA256Hex(res.Stdout), "stderr_sha256": sqlSHA256Hex(res.Stderr),
		"redacted": redacted,
	}
}

func sqlBuildInput(ext *SQLExternal, p *sqlPrepared, bound []any, secret string) ([]byte, error) {
	if ext.InputFormat == "" || ext.InputFormat == "sql" {
		if ext.Credential != nil && ext.Credential.Delivery == "stdin" {
			return nil, errors.New("credential_invalid")
		}
		text, err := sqlRenderSQL(p.Template.SQL, p.Template.Engine, p.Order, bound)
		if err != nil {
			return nil, err
		}
		return []byte(text), nil
	}
	if ext.InputFormat != "json" {
		return nil, errors.New("input_format_invalid")
	}
	req := sqlExternalRequest{TemplateID: p.Template.ID, Mode: p.Template.Mode, Engine: p.Template.Engine, SQL: p.Query, Params: bound}
	if ext.Credential != nil && ext.Credential.Delivery == "stdin" {
		req.Credential = secret
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, errors.New("input_encode_failed")
	}
	return raw, nil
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

func sqlParseReadOutput(format, delim string, t SQLTemplate, text string) ([]string, []map[string]any, error) {
	switch format {
	case "csv":
		return sqlParseCSVRead(t, text)
	case "lines":
		return sqlParseLinesRead(t, delim, text)
	case "json":
		return sqlParseJSONRead(t, text)
	default:
		return nil, nil, errors.New("result_parse_failed")
	}
}

func sqlParseWriteOutput(format, delim, text string) (int64, error) {
	switch format {
	case "csv":
		return sqlParseCSVWrite(text)
	case "lines":
		return sqlParseLinesWrite(text)
	case "json":
		return sqlParseJSONWrite(text)
	default:
		return 0, errors.New("write_result_parse_failed")
	}
}

func sqlValidateColumnsOut(cols []string, limit int) ([]string, error) {
	if len(cols) > limit {
		return nil, errors.New("result_column_limit_exceeded")
	}
	if len(cols) == 0 {
		return nil, errors.New("result_parse_failed")
	}
	seen := map[string]bool{}
	for _, c := range cols {
		if c == "" || len(c) > 128 || strings.ContainsRune(c, 0) || strings.ContainsAny(c, "\r\n") {
			return nil, errors.New("result_parse_failed")
		}
		for i := 0; i < len(c); i++ {
			if c[i] < 0x20 || c[i] == 0x7f {
				return nil, errors.New("result_parse_failed")
			}
		}
		lower := strings.ToLower(c)
		if seen[lower] {
			return nil, errors.New("result_parse_failed")
		}
		seen[lower] = true
	}
	return append([]string(nil), cols...), nil
}

func sqlParseCSVRead(t SQLTemplate, text string) ([]string, []map[string]any, error) {
	if !utf8.ValidString(text) {
		return nil, nil, errors.New("result_parse_failed")
	}
	r := csv.NewReader(strings.NewReader(text))
	r.FieldsPerRecord = -1
	r.LazyQuotes = false
	r.TrimLeadingSpace = false
	header, err := r.Read()
	if err != nil {
		return nil, nil, errors.New("result_parse_failed")
	}
	cols, cerr := sqlValidateColumnsOut(header, t.ColumnLimit)
	if cerr != nil {
		return nil, nil, cerr
	}
	rows := []map[string]any{}
	for {
		rec, rerr := r.Read()
		if rerr == io.EOF {
			break
		}
		if rerr != nil || len(rec) != len(cols) {
			return nil, nil, errors.New("result_parse_failed")
		}
		if len(rows) >= t.RowLimit {
			return nil, nil, errors.New("result_row_limit_exceeded")
		}
		vals := make([]any, len(rec))
		for i, v := range rec {
			vals[i] = v
		}
		rows = append(rows, sqlRowMap(cols, vals, t.SensitiveColumns))
	}
	return cols, rows, nil
}

func sqlParseCSVWrite(text string) (int64, error) {
	if !utf8.ValidString(text) {
		return 0, errors.New("write_result_parse_failed")
	}
	r := csv.NewReader(strings.NewReader(text))
	r.FieldsPerRecord = -1
	r.LazyQuotes = false
	header, err := r.Read()
	if err != nil || len(header) != 1 || header[0] != "affected_rows" {
		return 0, errors.New("write_result_parse_failed")
	}
	rec, err := r.Read()
	if err != nil || len(rec) != 1 {
		return 0, errors.New("write_result_parse_failed")
	}
	if _, eerr := r.Read(); eerr != io.EOF {
		return 0, errors.New("write_result_parse_failed")
	}
	return sqlParseAffected(rec[0])
}

func sqlParseAffected(raw string) (int64, error) {
	if raw == "" || strings.TrimSpace(raw) != raw || !sqlDigitsOnly(raw) {
		return 0, errors.New("write_result_parse_failed")
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("write_result_parse_failed")
	}
	return n, nil
}

func sqlDecodeStrictJSON(text string, out any) error {
	if !utf8.ValidString(text) {
		return errors.New("invalid")
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

func sqlJSONScalar(v any) (any, error) {
	switch t := v.(type) {
	case nil, string, bool:
		return t, nil
	case json.Number:
		if iv, err := t.Int64(); err == nil {
			return iv, nil
		}
		fv, err := t.Float64()
		if err != nil || math.IsNaN(fv) || math.IsInf(fv, 0) {
			return nil, errors.New("invalid")
		}
		return fv, nil
	default:
		return nil, errors.New("invalid")
	}
}

func sqlParseJSONRead(t SQLTemplate, text string) ([]string, []map[string]any, error) {
	var payload struct {
		Columns *[]string {{BT}}json:"columns"{{BT}}
		Rows    *[][]any  {{BT}}json:"rows"{{BT}}
	}
	if err := sqlDecodeStrictJSON(text, &payload); err != nil {
		return nil, nil, errors.New("result_parse_failed")
	}
	if payload.Columns == nil || payload.Rows == nil {
		return nil, nil, errors.New("result_parse_failed")
	}
	cols, cerr := sqlValidateColumnsOut(*payload.Columns, t.ColumnLimit)
	if cerr != nil {
		return nil, nil, cerr
	}
	if len(*payload.Rows) > t.RowLimit {
		return nil, nil, errors.New("result_row_limit_exceeded")
	}
	rows := []map[string]any{}
	for _, rawRow := range *payload.Rows {
		if len(rawRow) != len(cols) {
			return nil, nil, errors.New("result_parse_failed")
		}
		vals := make([]any, len(cols))
		for i, v := range rawRow {
			cv, cerr := sqlJSONScalar(v)
			if cerr != nil {
				return nil, nil, errors.New("result_parse_failed")
			}
			vals[i] = cv
		}
		rows = append(rows, sqlRowMap(cols, vals, t.SensitiveColumns))
	}
	return cols, rows, nil
}

func sqlParseJSONWrite(text string) (int64, error) {
	var payload struct {
		AffectedRows *int64 {{BT}}json:"affected_rows"{{BT}}
	}
	if err := sqlDecodeStrictJSON(text, &payload); err != nil {
		return 0, errors.New("write_result_parse_failed")
	}
	if payload.AffectedRows == nil || *payload.AffectedRows < 0 {
		return 0, errors.New("write_result_parse_failed")
	}
	return *payload.AffectedRows, nil
}

func sqlSplitOutputLines(text string) ([]string, error) {
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return nil, errors.New("result_parse_failed")
	}
	if text == "" {
		return []string{}, nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasSuffix(line, "\r") {
			line = line[:len(line)-1]
		}
		if line == "" || strings.ContainsRune(line, '\r') {
			return nil, errors.New("result_parse_failed")
		}
		out = append(out, line)
	}
	return out, nil
}

func sqlParseLinesRead(t SQLTemplate, delim, text string) ([]string, []map[string]any, error) {
	if len(t.Columns) == 0 || delim == "" {
		return nil, nil, errors.New("result_parse_failed")
	}
	cols, cerr := sqlValidateColumnsOut(t.Columns, t.ColumnLimit)
	if cerr != nil {
		return nil, nil, cerr
	}
	lines, err := sqlSplitOutputLines(text)
	if err != nil {
		return nil, nil, errors.New("result_parse_failed")
	}
	rows := []map[string]any{}
	for _, line := range lines {
		fields := strings.Split(line, delim)
		if len(fields) != len(cols) {
			return nil, nil, errors.New("result_parse_failed")
		}
		if len(rows) >= t.RowLimit {
			return nil, nil, errors.New("result_row_limit_exceeded")
		}
		vals := make([]any, len(fields))
		for i, v := range fields {
			vals[i] = v
		}
		rows = append(rows, sqlRowMap(cols, vals, t.SensitiveColumns))
	}
	return cols, rows, nil
}

func sqlParseLinesWrite(text string) (int64, error) {
	lines, err := sqlSplitOutputLines(text)
	if err != nil || len(lines) != 1 {
		return 0, errors.New("write_result_parse_failed")
	}
	return sqlParseAffected(lines[0])
}

func sqlRedactText(text, secret string, patterns []*regexp.Regexp) (string, bool) {
	redacted := false
	if secret != "" && strings.Contains(text, secret) {
		redacted = true
		text = strings.ReplaceAll(text, secret, "[REDACTED]")
	}
	for _, re := range patterns {
		if re.MatchString(text) {
			redacted = true
			text = re.ReplaceAllString(text, "[REDACTED]")
		}
	}
	return text, redacted
}

func sqlSanitizeResult(cols []string, rows []map[string]any, secret string, patterns []*regexp.Regexp) ([]string, []map[string]any, bool) {
	redacted := false
	newCols := make([]string, len(cols))
	for i, c := range cols {
		nc, r := sqlRedactText(c, secret, patterns)
		newCols[i] = nc
		if r {
			redacted = true
		}
	}
	newRows := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		newRow := map[string]any{}
		for k, v := range row {
			nk, rk := sqlRedactText(k, secret, patterns)
			if rk {
				redacted = true
			}
			if s, ok := v.(string); ok {
				ns, rv := sqlRedactText(s, secret, patterns)
				if rv {
					redacted = true
				}
				newRow[nk] = ns
				continue
			}
			newRow[nk] = v
		}
		newRows = append(newRows, newRow)
	}
	return newCols, newRows, redacted
}

func sqlReadCredentialFile(path string, allowedPaths []string) (string, error) {
	if !sqlPathCanonical(path) {
		return "", errors.New("credential_file_invalid")
	}
	linfo, err := os.Lstat(path)
	if err != nil || linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return "", errors.New("credential_file_invalid")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", errors.New("credential_file_invalid")
	}
	resolvedAbs, err := filepath.Abs(resolved)
	if err != nil {
		return "", errors.New("credential_file_invalid")
	}
	if !sqlPathAllowed(resolvedAbs, allowedPaths) {
		return "", errors.New("out_of_territory")
	}
	f, err := os.Open(resolvedAbs)
	if err != nil {
		return "", errors.New("credential_file_invalid")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 65536 {
		return "", errors.New("credential_file_invalid")
	}
	if !sqlCredentialFileSecure(info) {
		return "", errors.New("credential_file_insecure")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil || len(raw) > 65536 {
		return "", errors.New("credential_file_invalid")
	}
	text := string(raw)
	if strings.ContainsRune(text, 0) {
		return "", errors.New("credential_file_invalid")
	}
	if strings.HasSuffix(text, "\r\n") {
		text = text[:len(text)-2]
	} else if strings.HasSuffix(text, "\n") {
		text = text[:len(text)-1]
	}
	if text == "" || strings.ContainsAny(text, "\r\n") {
		return "", errors.New("credential_file_invalid")
	}
	return text, nil
}

func sqlPrepareCredential(ext *SQLExternal, allowedPaths []string) ([]string, string, error) {
	c := ext.Credential
	if c == nil {
		return nil, "", errors.New("credential_invalid")
	}
	var secret string
	switch c.Source {
	case "env":
		val, ok := os.LookupEnv(c.SourceEnv)
		if !ok || val == "" {
			return nil, "", errors.New("credential_missing:" + c.SourceEnv)
		}
		secret = val
	case "file":
		val, err := sqlReadCredentialFile(c.SourceFile, allowedPaths)
		if err != nil {
			return nil, "", err
		}
		secret = val
	default:
		return nil, "", errors.New("credential_invalid")
	}
	env := cliFilteredEnv(ext.EnvAllowlist)
	if c.Delivery == "env" {
		env = append(env, c.TargetEnv+"="+secret)
	} else if c.Delivery != "stdin" {
		return nil, "", errors.New("credential_invalid")
	}
	return env, secret, nil
}

func (e *SQLExecutor) sqlResolveExecutable(ext *SQLExternal) (string, string, error) {
	if !sqlPathCanonical(ext.Executable) {
		return "", "", errors.New("executable_invalid")
	}
	exe := filepath.Clean(ext.Executable)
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
	if sqlForbiddenExternalExecutable(sqlPathBase(resolved)) {
		return "", "", errors.New("executable_invalid")
	}
	if !sqlPathAllowed(resolved, e.AllowedPaths) {
		return "", "", errors.New("out_of_territory")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256<<20 {
		return "", "", errors.New("executable_invalid")
	}
	hashHex, err := sqlFileSHA256(resolved)
	if err != nil {
		return "", "", errors.New("executable_invalid")
	}
	if hashHex != strings.ToLower(ext.ExecutableSHA256) {
		return "", "", errors.New("executable_hash_mismatch")
	}
	return resolved, hashHex, nil
}

func sqlPathAllowed(path string, dirs []string) bool {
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

func sqlFileSHA256(path string) (string, error) {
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

func sqlSHA256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func sqlPathCanonical(p string) bool {
	if p == "" || len(p) > 1024 || strings.ContainsRune(p, 0) || strings.ContainsAny(p, "\r\n*?") || strings.Contains(p, "..") || !sqlPathControlFree(p) {
		return false
	}
	if strings.HasPrefix(p, "/") {
		if strings.Contains(p, {{BT}}\{{BT}}) {
			return false
		}
		return sqlPathSegmentsCanonical(p, "/")
	}
	if len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		sep := p[2:3]
		other := "/"
		if sep == "/" {
			other = {{BT}}\{{BT}}
		}
		if strings.Contains(p[3:], other) {
			return false
		}
		if len(p) > 3 && strings.HasPrefix(p[3:], sep) {
			return false
		}
		return sqlPathSegmentsCanonical(p[2:], sep)
	}
	return false
}

func sqlPathSegmentsCanonical(rest string, sep string) bool {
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

func sqlPathControlFree(p string) bool {
	for i := 0; i < len(p); i++ {
		if p[i] < 0x20 || p[i] == 0x7f {
			return false
		}
	}
	return true
}

func sqlPathBase(p string) string {
	idx := strings.LastIndexAny(p, "/\\")
	if idx < 0 {
		return p
	}
	return p[idx+1:]
}

func sqlForbiddenExternalExecutable(base string) bool {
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
		out[c] = vals[i]
	}
	return out
}
`
