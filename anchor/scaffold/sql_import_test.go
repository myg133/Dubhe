package scaffold

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentos/anchor/lint"
)

func writeSQLManifestForTest(t *testing.T, m sqlImportManifest) string {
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

func sampleSQLExternal() *sqlImportExternal {
	return &sqlImportExternal{
		Executable:       "/usr/bin/psql",
		ExecutableSHA256: strings.Repeat("a", 64),
		ArgTemplate:      []string{"-X", "-A", "-t", "-F", ",", "-f", "-"},
		Cwd:              "/",
		InputFormat:      "sql",
		OutputFormat:     "csv",
		MaxOutputBytes:   65536,
		EnvAllowlist:     []string{"PGHOST", "PGPORT", "PGUSER", "PGDATABASE"},
		RedactPatterns:   []string{"token=[a-z0-9]+"},
		Credential:       &sqlImportCredential{Source: "env", SourceEnv: "AGENTOS_SYS_IT_OPS__ERP__DB_PASSWORD", Delivery: "env", TargetEnv: "PGPASSWORD"},
	}
}

func sampleSQLImportManifest() sqlImportManifest {
	maxLen := 64
	return sqlImportManifest{
		External: sampleSQLExternal(),
		SQLTemplates: []sqlImportTemplate{
			{
				ID: "order_lookup", SkillID: "order.lookup", Name: "订单查询",
				Description: "按订单号只读查询订单状态", Engine: "postgres",
				SQL: "SELECT id, status, phone FROM orders WHERE id = :id LIMIT 1",
				Params: map[string]sqlImportParam{
					"id": {Type: "string", Pattern: `^[A-Za-z0-9_-]{1,64}$`, MaxLength: &maxLen, Description: "订单号"},
				},
				Mode: "read_only", SideEffect: "read_only", Sensitivity: "S1",
				RowLimit: 10, ColumnLimit: 8, StatementTimeoutMs: 3000,
				SensitiveColumns: []string{"phone"},
			},
			{
				ID: "order_mark_refunded", SkillID: "order.mark_refunded", Name: "订单标记退款",
				Description: "将已支付订单标记为已退款", Engine: "postgres",
				SQL: "UPDATE orders SET status = 'refunded' WHERE id = :id AND status = :paid",
				Params: map[string]sqlImportParam{
					"id":   {Type: "string", Pattern: `^[A-Za-z0-9_-]{1,64}$`, MaxLength: &maxLen},
					"paid": {Type: "string", Enum: []string{"paid"}, MaxLength: &maxLen},
				},
				Mode: "write", SideEffect: "irreversible_write", Sensitivity: "S3",
				Approval: "double", Confirm: true, MaxAffectedRows: 1,
				RowLimit: 1, ColumnLimit: 1, StatementTimeoutMs: 3000,
			},
		},
	}
}

func TestScaffoldSQLTemplateAnchor(t *testing.T) {
	manifestDir := writeSQLManifestForTest(t, sampleSQLImportManifest())
	opts := validBlankOpts(t)
	opts.Template = "sql"
	opts.ID = "erp-anchor"
	opts.System = "erp"
	opts.SQLTemplates = manifestDir
	res, err := New(opts)
	if err != nil {
		t.Fatalf("scaffold sql failed: %+v", err)
	}
	if res.DraftSkills != 2 {
		t.Fatalf("expected 2 draft skills, got %d", res.DraftSkills)
	}
	for _, rel := range []string{
		"internal/anchor/sql_exec.go",
		"internal/anchor/sql_exec_test.go",
		"internal/anchor/sql_glue.go",
		"internal/anchor/exec_proc.go",
		"internal/anchor/cli_proc_windows.go",
		"internal/anchor/cli_proc_linux.go",
		"internal/anchor/cli_proc_darwin.go",
		"sql_templates/manifest.json",
		"skills/order.lookup/1.0.0/manifest.json",
		"skills/order.mark_refunded/1.0.0/manifest.json",
	} {
		if _, statErr := os.Stat(filepath.Join(res.Dir, filepath.FromSlash(rel))); statErr != nil {
			t.Fatalf("missing generated file %s: %v", rel, statErr)
		}
	}
	sqlExecRaw, rerr := os.ReadFile(filepath.Join(res.Dir, "internal", "anchor", "sql_exec.go"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	if strings.Contains(string(sqlExecRaw), "database/sql") {
		t.Fatalf("generated sql executor must not use database/sql")
	}
	if !strings.Contains(string(sqlExecRaw), "execRunProcess") {
		t.Fatalf("generated sql executor must reuse shared process runner")
	}
	toolsGen, rerr := os.ReadFile(filepath.Join(res.Dir, "internal", "anchor", "tools_gen.go"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, tool := range []string{"erp.order_lookup", "erp.order_mark_refunded"} {
		if !strings.Contains(string(toolsGen), tool) {
			t.Fatalf("tools_gen.go missing %s", tool)
		}
	}
	policyRaw, perr := os.ReadFile(filepath.Join(res.Dir, "deploy", "anchor-policy.json"))
	if perr != nil {
		t.Fatal(perr)
	}
	var policy map[string]any
	if jerr := json.Unmarshal(policyRaw, &policy); jerr != nil {
		t.Fatal(jerr)
	}
	templates, _ := policy["sql_templates"].([]any)
	if len(templates) != 2 || templates[0] != "order_lookup" || templates[1] != "order_mark_refunded" {
		t.Fatalf("unexpected sql_templates whitelist: %v", policy["sql_templates"])
	}
	paths, _ := policy["allowed_paths"].([]any)
	if len(paths) != 1 || paths[0] != "/usr/bin" {
		t.Fatalf("unexpected allowed_paths whitelist: %v", policy["allowed_paths"])
	}
	creds, cerr := os.ReadFile(filepath.Join(res.Dir, "deploy", "credentials.env.example"))
	if cerr != nil || !strings.Contains(string(creds), "AGENTOS_SYS_IT_OPS__ERP__DB_PASSWORD=") {
		t.Fatalf("credential env placeholder missing: %v %s", cerr, string(creds))
	}
	if strings.Contains(string(creds), "supersecret") {
		t.Fatalf("credentials example leaked secret value")
	}
	manifestRaw, merr := os.ReadFile(filepath.Join(res.Dir, "sql_templates", "manifest.json"))
	if merr != nil {
		t.Fatal(merr)
	}
	var decoded sqlImportManifest
	if derr := decodeStrictJSON(manifestRaw, &decoded); derr != nil {
		t.Fatalf("generated sql manifest invalid: %v", derr)
	}
	if decoded.External == nil || decoded.External.InputFormat != "sql" || decoded.External.OutputFormat != "csv" {
		t.Fatalf("generated sql manifest external unexpected: %+v", decoded.External)
	}
	cfgPath := filepath.Join(res.Dir, "deploy", "touchpoint.json")
	cfgRaw, cfgErr := os.ReadFile(cfgPath)
	if cfgErr != nil {
		t.Fatal(cfgErr)
	}
	var cfg map[string]any
	if jerr := json.Unmarshal(cfgRaw, &cfg); jerr != nil {
		t.Fatal(jerr)
	}
	contracts, _ := cfg["tool_contracts"].(map[string]any)
	writeContract, _ := contracts["erp.order_mark_refunded"].(map[string]any)
	if writeContract["sensitivity"] != "S3" || writeContract["side_effect"] != "irreversible_write" {
		t.Fatalf("write contract governance fields unexpected: %v", writeContract)
	}
	readDir := filepath.Join(res.Dir, "skills", "order.lookup", "1.0.0")
	rep, lerr := lint.Lint(readDir, lint.Options{ConfigPath: cfgPath})
	if lerr != nil {
		t.Fatal(lerr)
	}
	if rep.Passed || resultStatus(rep, "LINT-10") != "reject" {
		t.Fatalf("draft skill should be blocked by LINT-10 until confirmed: %+v", rep)
	}
	confirmDraft(t, readDir)
	confirmDraft(t, filepath.Join(res.Dir, "skills", "order.mark_refunded", "1.0.0"))
	rep, lerr = lint.Lint(filepath.Join(res.Dir, "skills"), lint.Options{ConfigPath: cfgPath})
	if lerr != nil || !rep.Passed {
		t.Fatalf("confirmed sql skills should pass lint: %+v %v", rep, lerr)
	}
}

func TestScaffoldSQLTemplateRejectsBadManifest(t *testing.T) {
	m := sampleSQLImportManifest()
	m.SQLTemplates[0].SQL = "SELECT id FROM orders WHERE id = :id; DROP TABLE orders"
	manifestDir := writeSQLManifestForTest(t, m)
	opts := validBlankOpts(t)
	opts.Template = "sql"
	opts.ID = "bad-sql-anchor"
	opts.System = "erp"
	opts.SQLTemplates = manifestDir
	_, err := New(opts)
	if err == nil || err.Code != 2 || !strings.Contains(err.Message, "semicolon") {
		t.Fatalf("expected exit 2 semicolon rejection, got %+v", err)
	}
	if _, statErr := os.Stat(filepath.Join(opts.Out, opts.ID)); statErr == nil {
		t.Fatalf("rejected manifest must not create target dir")
	}
	opts2 := validBlankOpts(t)
	opts2.SQLTemplates = manifestDir
	if _, err := New(opts2); err == nil || err.Code != 2 {
		t.Fatalf("expected --sql-templates rejected for non-sql template, got %+v", err)
	}
}

func TestScaffoldSQLExternalValidation(t *testing.T) {
	mutate := func(name string, mod func(*sqlImportManifest)) {
		m := sampleSQLImportManifest()
		mod(&m)
		if err := sqlImportValidateManifest(&m); err == nil {
			t.Fatalf("case %s expected validation error", name)
		}
	}
	mutate("missing_external", func(m *sqlImportManifest) { m.External = nil })
	mutate("old_driver_field", func(m *sqlImportManifest) {
		m.External = nil
		m.SQLTemplates[0].SQL = "SELECT id FROM orders WHERE id = :id"
	})
	mutate("shell_executable", func(m *sqlImportManifest) { m.External.Executable = "/bin/sh" })
	mutate("wrapper_executable", func(m *sqlImportManifest) { m.External.Executable = "/usr/bin/env" })
	mutate("bad_hash", func(m *sqlImportManifest) { m.External.ExecutableSHA256 = strings.Repeat("g", 64) })
	mutate("arg_placeholder", func(m *sqlImportManifest) { m.External.ArgTemplate = []string{"--", "{sql}"} })
	mutate("arg_password", func(m *sqlImportManifest) { m.External.ArgTemplate = []string{"--password=secret"} })
	mutate("arg_mysql_password", func(m *sqlImportManifest) { m.External.ArgTemplate = []string{"-psecret"} })
	mutate("arg_mysql_password_short", func(m *sqlImportManifest) { m.External.ArgTemplate = []string{"-p"} })
	mutate("env_allowlist_password", func(m *sqlImportManifest) { m.External.EnvAllowlist = append(m.External.EnvAllowlist, "PGPASSWORD") })
	mutate("doc_hash_upper", func(m *sqlImportManifest) { m.External.ExecutableSHA256 = strings.Repeat("A", 64) })
	mutate("credential_missing", func(m *sqlImportManifest) { m.External.Credential = nil })
	mutate("credential_env_both", func(m *sqlImportManifest) { m.External.Credential.SourceFile = "/etc/agentos/db.pass" })
	mutate("credential_file_relative", func(m *sqlImportManifest) {
		m.External.Credential = &sqlImportCredential{Source: "file", SourceFile: "db.pass", Delivery: "env", TargetEnv: "PGPASSWORD"}
	})
	mutate("credential_stdin_sql", func(m *sqlImportManifest) {
		m.External.Credential = &sqlImportCredential{Source: "env", SourceEnv: "AGENTOS_DB_PASSWORD", Delivery: "stdin"}
	})
	mutate("input_format_bad", func(m *sqlImportManifest) { m.External.InputFormat = "xml" })
	mutate("output_format_bad", func(m *sqlImportManifest) { m.External.OutputFormat = "xml" })
	mutate("delimiter_on_csv", func(m *sqlImportManifest) { m.External.FieldDelimiter = "|" })
	mutate("lines_requires_columns", func(m *sqlImportManifest) {
		m.External.OutputFormat = "lines"
		m.External.FieldDelimiter = "|"
	})
	mutate("columns_on_csv", func(m *sqlImportManifest) { m.SQLTemplates[0].Columns = []string{"id"} })
	mutate("max_output_zero", func(m *sqlImportManifest) { m.External.MaxOutputBytes = 0 })
	mutate("redact_bad", func(m *sqlImportManifest) { m.External.RedactPatterns = []string{"("} })
	mutate("semicolon_default", func(m *sqlImportManifest) {
		m.SQLTemplates[1].SQL = "UPDATE orders SET status = :paid WHERE id = :id; UPDATE orders SET status = :paid WHERE id = :id"
	})
	mutate("ddl_default", func(m *sqlImportManifest) { m.SQLTemplates[1].SQL = "DROP TABLE orders" })
	mutate("procedure_default", func(m *sqlImportManifest) { m.SQLTemplates[1].SQL = "CALL refresh_orders(:id)" })
	mutate("copy_default", func(m *sqlImportManifest) { m.SQLTemplates[1].SQL = "COPY orders TO :paid" })
	mutate("ddl_optin_insufficient", func(m *sqlImportManifest) {
		m.SQLTemplates[1].SQL = "DROP TABLE orders"
		m.SQLTemplates[1].AllowDDL = true
		m.SQLTemplates[1].SideEffect = "reversible_write"
		m.SQLTemplates[1].Sensitivity = "S2"
		m.SQLTemplates[1].Approval = "per_call"
	})
	mutate("multi_readonly", func(m *sqlImportManifest) { m.SQLTemplates[0].AllowMultiStatement = true })
	mutate("copy_program", func(m *sqlImportManifest) {
		m.SQLTemplates[1].SQL = "COPY orders TO PROGRAM :paid"
		m.SQLTemplates[1].AllowCopy = true
	})
	mutate("comment_hidden", func(m *sqlImportManifest) { m.SQLTemplates[0].SQL = "SELECT id FROM orders WHERE id = :id -- bypass" })
	rawCred := `{"external":{"executable":"/usr/bin/psql","executable_sha256":"` + strings.Repeat("a", 64) + `","arg_template":[],"cwd":"/","output_format":"csv","max_output_bytes":1024,"credential":{"source":"env","source_env":"AGENTOS_DB_PASSWORD","delivery":"env","target_env":"PGPASSWORD","password":"leak"}},"sql_templates":[]}`
	var parsed sqlImportManifest
	if err := decodeStrictJSON([]byte(rawCred), &parsed); err == nil {
		t.Fatalf("unknown credential field must be rejected")
	}
	m := sampleSQLImportManifest()
	m.SQLTemplates[1].SQL = "DROP TABLE orders"
	m.SQLTemplates[1].Params = nil
	m.SQLTemplates[1].AllowDDL = true
	if err := sqlImportValidateManifest(&m); err != nil {
		t.Fatalf("valid DDL opt-in rejected: %v", err)
	}
	m = sampleSQLImportManifest()
	m.SQLTemplates[1].SQL = "CALL refresh_orders(:id)"
	m.SQLTemplates[1].Params = map[string]sqlImportParam{"id": {Type: "string", Pattern: `^[A-Za-z0-9_-]{1,64}$`, MaxLength: sqlImportIntPtr(64)}}
	m.SQLTemplates[1].AllowProcedure = true
	if err := sqlImportValidateManifest(&m); err != nil {
		t.Fatalf("valid procedure opt-in rejected: %v", err)
	}
	m = sampleSQLImportManifest()
	m.SQLTemplates[1].SQL = "COPY orders TO :paid"
	m.SQLTemplates[1].Params = map[string]sqlImportParam{"paid": {Type: "string", Enum: []string{"paid"}, MaxLength: sqlImportIntPtr(64)}}
	m.SQLTemplates[1].AllowCopy = true
	if err := sqlImportValidateManifest(&m); err != nil {
		t.Fatalf("valid copy opt-in rejected: %v", err)
	}
	m = sampleSQLImportManifest()
	m.SQLTemplates[1].SQL = "UPDATE orders SET status = :paid WHERE id = :id; UPDATE orders SET status = :paid WHERE id = :id"
	m.SQLTemplates[1].SideEffect = "reversible_write"
	m.SQLTemplates[1].Sensitivity = "S2"
	m.SQLTemplates[1].Approval = "per_call"
	m.SQLTemplates[1].Confirm = false
	m.SQLTemplates[1].AllowMultiStatement = true
	if err := sqlImportValidateManifest(&m); err != nil {
		t.Fatalf("valid multi opt-in rejected: %v", err)
	}
	m = sampleSQLImportManifest()
	m.External.InputFormat = "json"
	m.External.Credential = &sqlImportCredential{Source: "env", SourceEnv: "AGENTOS_DB_PASSWORD", Delivery: "stdin"}
	if err := sqlImportValidateManifest(&m); err != nil {
		t.Fatalf("valid stdin credential json rejected: %v", err)
	}
	m = sampleSQLImportManifest()
	m.External.OutputFormat = "lines"
	m.External.FieldDelimiter = "|"
	m.SQLTemplates[0].Columns = []string{"id", "status", "phone"}
	if err := sqlImportValidateManifest(&m); err != nil {
		t.Fatalf("valid lines manifest rejected: %v", err)
	}
	m = sampleSQLImportManifest()
	credPath := filepath.Join(t.TempDir(), "db.pass")
	m.External.Credential = &sqlImportCredential{Source: "file", SourceFile: credPath, Delivery: "env", TargetEnv: "PGPASSWORD"}
	if err := sqlImportValidateManifest(&m); err != nil {
		t.Fatalf("valid file credential rejected: %v", err)
	}
	plan, err := parseSQLImport(Options{SQLTemplates: writeSQLManifestForTest(t, m)})
	if err != nil {
		t.Fatalf("parse file credential manifest failed: %v", err)
	}
	if len(plan.AllowedPaths) != 2 || len(plan.CredentialEnv) != 0 {
		t.Fatalf("file credential allowed paths unexpected: %+v env=%v", plan.AllowedPaths, plan.CredentialEnv)
	}
}

func sqlImportIntPtr(v int) *int {
	return &v
}
