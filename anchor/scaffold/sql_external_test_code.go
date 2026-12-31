package scaffold

const generatedSQLExecTestGo = `package anchor

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSQLHelperProcess(t *testing.T) {
	if os.Getenv("AGENTOS_SQL_HELPER") != "1" {
		return
	}
	parts := sqlTestHelperArgs(os.Args)
	if len(parts) == 0 {
		os.Exit(2)
	}
	if logPath := os.Getenv("AGENTOS_SQL_ARGV_LOG"); logPath != "" {
		raw, _ := json.Marshal(os.Args)
		_ = os.WriteFile(logPath, raw, 0o600)
	}
	raw, _ := io.ReadAll(os.Stdin)
	sqlText := string(raw)
	if logPath := os.Getenv("AGENTOS_SQL_STDIN_LOG"); logPath != "" {
		_ = os.WriteFile(logPath, raw, 0o600)
	}
	switch parts[0] {
	case "csv":
		sqlTestHelperCSV(sqlText)
	case "json":
		sqlTestHelperJSON(sqlText)
	case "lines":
		sqlTestHelperLines(sqlText)
	case "tree":
		sqlTestHelperTree(parts)
	case "treechild":
		sqlTestHelperTreeChild(parts)
	default:
		os.Exit(2)
	}
	os.Exit(0)
}

func sqlTestHelperArgs(args []string) []string {
	for i, a := range args {
		if a == "--" {
			return args[i+1:]
		}
	}
	return nil
}

func sqlTestHelperCSV(sqlText string) {
	if strings.Contains(sqlText, "slow_items") {
		time.Sleep(5 * time.Second)
		fmt.Println("id")
		fmt.Println("slow")
		os.Exit(0)
	}
	if strings.Contains(sqlText, "flood_items") {
		for i := 0; i < 200; i++ {
			fmt.Println(strings.Repeat("x", 1024))
		}
		os.Exit(0)
	}
	if strings.Contains(sqlText, "exit_items") {
		fmt.Fprintln(os.Stderr, "failed with "+os.Getenv("PGPASSWORD"))
		os.Exit(3)
	}
	if strings.Contains(sqlText, "bad_items") {
		fmt.Println("id,status")
		fmt.Println("o-1")
		os.Exit(0)
	}
	if strings.Contains(sqlText, "secret_items") {
		fmt.Println("id,status")
		fmt.Println("O-100," + os.Getenv("PGPASSWORD"))
		os.Exit(0)
	}
	if strings.Contains(sqlText, "UPDATE") {
		if strings.Contains(sqlText, "bad_write") {
			fmt.Println("oops")
			os.Exit(0)
		}
		if strings.Contains(sqlText, "many") {
			fmt.Println("affected_rows")
			fmt.Println("9")
			os.Exit(0)
		}
		fmt.Println("affected_rows")
		fmt.Println("1")
		os.Exit(0)
	}
	fmt.Println("id,status,phone")
	fmt.Println("O-100,paid,13800000000")
}

func sqlTestHelperJSON(sqlText string) {
	var req struct {
		Credential string ` + "`json:\"credential\"`" + `
	}
	_ = json.Unmarshal([]byte(sqlText), &req)
	if strings.Contains(sqlText, "exit_items") {
		fmt.Fprintln(os.Stderr, "failed with "+os.Getenv("PGPASSWORD"))
		os.Exit(3)
	}
	if strings.Contains(sqlText, "bad_items") {
		fmt.Println("{\"columns\":[\"id\"],\"rows\":[[\"O-100\"]],\"extra\":1}")
		return
	}
	if strings.Contains(sqlText, "secret_items") {
		secret := req.Credential
		if secret == "" {
			secret = os.Getenv("PGPASSWORD")
		}
		payload, _ := json.Marshal(map[string]any{"columns": []string{"id", "status"}, "rows": [][]any{{"O-100", secret}}})
		fmt.Println(string(payload))
		return
	}
	if strings.Contains(sqlText, "UPDATE") {
		fmt.Println("{\"affected_rows\":1}")
		return
	}
	fmt.Println("{\"columns\":[\"id\",\"status\",\"phone\"],\"rows\":[[\"O-100\",\"paid\",\"13800000000\"]]}")
}

func sqlTestHelperLines(sqlText string) {
	if strings.Contains(sqlText, "exit_items") {
		fmt.Fprintln(os.Stderr, "failed with "+os.Getenv("PGPASSWORD"))
		os.Exit(3)
	}
	if strings.Contains(sqlText, "bad_items") {
		fmt.Println("O-100|paid|extra")
		return
	}
	if strings.Contains(sqlText, "UPDATE") {
		fmt.Println("1")
		return
	}
	if strings.Contains(sqlText, "id") && !strings.Contains(sqlText, "phone") {
		fmt.Println("O-100|paid")
		return
	}
	fmt.Println("O-100|paid|13800000000")
}

func sqlTestHelperTree(parts []string) {
	marker := os.Getenv("AGENTOS_SQL_MARKER")
	if marker == "" {
		os.Exit(2)
	}
	exe, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	child := exec.Command(exe, "-test.run=TestSQLHelperProcess", "--", "treechild", marker)
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	_ = child.Run()
	os.Exit(0)
}

func sqlTestHelperTreeChild(parts []string) {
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
}

func sqlTestIntPtr(v int) *int {
	return &v
}

func sqlTestExecutable(t *testing.T) (string, string, string) {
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
	hash, err := sqlFileSHA256(exe)
	if err != nil {
		t.Fatal(err)
	}
	return exe, hash, filepath.Dir(exe)
}

func sqlTestExternal(exe, hash, cwd, mode, outputFormat string) SQLExternal {
	ext := SQLExternal{
		Executable: exe, ExecutableSHA256: hash, Cwd: cwd,
		ArgTemplate:    []string{"-test.run=TestSQLHelperProcess", "--", mode},
		InputFormat:    "sql",
		OutputFormat:   outputFormat,
		MaxOutputBytes: 65536,
		EnvAllowlist:   []string{"AGENTOS_SQL_HELPER", "SYSTEMROOT", "TEMP", "TMP"},
		Credential:     &SQLExternalCredential{Source: "env", SourceEnv: "AGENTOS_SQL_DB_PASSWORD", Delivery: "env", TargetEnv: "PGPASSWORD"},
	}
	if outputFormat == "lines" {
		ext.FieldDelimiter = "|"
	}
	return ext
}

func sqlTestManifest(exe, hash, cwd, mode, outputFormat string) SQLManifest {
	id := SQLTemplateParam{Type: "string", Pattern: ".*", MaxLength: sqlTestIntPtr(128)}
	status := SQLTemplateParam{Type: "string", Pattern: "^[a-z_]+$", MaxLength: sqlTestIntPtr(32)}
	lookupCols := []string(nil)
	secretCols := []string(nil)
	singleCol := []string(nil)
	badCols := []string(nil)
	if outputFormat == "lines" {
		lookupCols = []string{"id", "status", "phone"}
		secretCols = []string{"id", "status"}
		singleCol = []string{"id"}
		badCols = []string{"id", "status"}
	}
	tpls := []SQLTemplate{
		{
			ID: "order_lookup", SkillID: "order.lookup", Description: "read one order by id",
			Engine: "postgres", SQL: "SELECT id, status, phone FROM orders WHERE id = :id",
			Params: map[string]SQLTemplateParam{"id": id}, Mode: "read_only", SideEffect: "read_only",
			Sensitivity: "S1", RowLimit: 5, ColumnLimit: 5, StatementTimeoutMs: 1500,
			SensitiveColumns: []string{"phone"}, Columns: lookupCols,
		},
		{
			ID: "order_update", SkillID: "order.update", Description: "update one order",
			Engine: "postgres", SQL: "UPDATE orders SET status = :status WHERE id = :id",
			Params: map[string]SQLTemplateParam{"status": status, "id": id}, Mode: "write",
			SideEffect: "reversible_write", Sensitivity: "S2", Approval: "per_call", Confirm: true,
			RowLimit: 1, ColumnLimit: 1, StatementTimeoutMs: 1500, MaxAffectedRows: 1,
			Rollback: "none (reversible write: re-apply previous status)",
		},
		{
			ID: "order_slow", SkillID: "order.slow", Description: "slow read for timeout test",
			Engine: "postgres", SQL: "SELECT id FROM slow_items WHERE id = :id",
			Params: map[string]SQLTemplateParam{"id": id}, Mode: "read_only", SideEffect: "read_only",
			Sensitivity: "S1", RowLimit: 1, ColumnLimit: 1, StatementTimeoutMs: 150, Columns: singleCol,
		},
		{
			ID: "order_flood", SkillID: "order.flood", Description: "flood for output limit test",
			Engine: "postgres", SQL: "SELECT id FROM flood_items WHERE id = :id",
			Params: map[string]SQLTemplateParam{"id": id}, Mode: "read_only", SideEffect: "read_only",
			Sensitivity: "S1", RowLimit: 1, ColumnLimit: 1, StatementTimeoutMs: 1500, Columns: singleCol,
		},
		{
			ID: "order_bad", SkillID: "order.bad", Description: "malformed output test",
			Engine: "postgres", SQL: "SELECT id FROM bad_items WHERE id = :id",
			Params: map[string]SQLTemplateParam{"id": id}, Mode: "read_only", SideEffect: "read_only",
			Sensitivity: "S1", RowLimit: 5, ColumnLimit: 5, StatementTimeoutMs: 1500, Columns: badCols,
		},
		{
			ID: "order_secret", SkillID: "order.secret", Description: "credential redaction test",
			Engine: "postgres", SQL: "SELECT id, status FROM secret_items WHERE id = :id",
			Params: map[string]SQLTemplateParam{"id": id}, Mode: "read_only", SideEffect: "read_only",
			Sensitivity: "S1", RowLimit: 5, ColumnLimit: 5, StatementTimeoutMs: 1500, Columns: secretCols,
		},
		{
			ID: "order_fail", SkillID: "order.fail", Description: "non-zero exit test",
			Engine: "postgres", SQL: "SELECT id FROM exit_items WHERE id = :id",
			Params: map[string]SQLTemplateParam{"id": id}, Mode: "read_only", SideEffect: "read_only",
			Sensitivity: "S1", RowLimit: 1, ColumnLimit: 1, StatementTimeoutMs: 1500, Columns: singleCol,
		},
		{
			ID: "order_multi", SkillID: "order.multi", Description: "explicit multi statement template",
			Engine: "postgres", SQL: "UPDATE orders SET status = :status WHERE id = :id; UPDATE orders SET status = :status WHERE id = :id;",
			Params: map[string]SQLTemplateParam{"status": status, "id": id}, Mode: "write",
			SideEffect: "reversible_write", Sensitivity: "S2", Approval: "per_call", Confirm: true,
			RowLimit: 1, ColumnLimit: 1, StatementTimeoutMs: 1500, MaxAffectedRows: 1,
			AllowMultiStatement: true,
		},
	}
	ext := sqlTestExternal(exe, hash, cwd, mode, outputFormat)
	return SQLManifest{External: &ext, SQLTemplates: tpls}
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

func sqlTestExecutor(t *testing.T, mode, outputFormat string) *SQLExecutor {
	t.Helper()
	exe, hash, cwd := sqlTestExecutable(t)
	m := sqlTestManifest(exe, hash, cwd, mode, outputFormat)
	if err := m.Validate(); err != nil {
		t.Fatalf("test manifest invalid: %v", err)
	}
	dir := sqlTestWriteManifest(t, m)
	allowed := []string{"order_lookup", "order_update", "order_slow", "order_flood", "order_bad", "order_secret", "order_fail", "order_multi", "ghost"}
	exec, err := NewSQLExecutor(dir, allowed, []string{cwd})
	if err != nil {
		t.Fatal(err)
	}
	return exec
}

func sqlTestJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSQLExternalCSV(t *testing.T) {
	t.Setenv("AGENTOS_SQL_HELPER", "1")
	t.Setenv("AGENTOS_SQL_DB_PASSWORD", "super-secret-token")
	ex := sqlTestExecutor(t, "csv", "csv")
	res, err := ex.Execute("order_lookup", map[string]any{"id": "O-100"})
	if err != nil {
		t.Fatalf("read execute failed: %v", err)
	}
	rows, _ := res["rows"].([]map[string]any)
	if len(rows) != 1 || rows[0]["phone"] != "[REDACTED]" || rows[0]["status"] != "paid" {
		t.Fatalf("unexpected read rows: %+v", res["rows"])
	}
	ev, _ := res["evidence"].(map[string]any)
	if ev["statement_id"] != "order_lookup" || ev["row_count"] != 1 || ev["executor"] != "external" {
		t.Fatalf("unexpected read evidence: %+v", ev)
	}
	raw := sqlTestJSON(t, res)
	if strings.Contains(raw, "super-secret-token") {
		t.Fatalf("result leaked credential: %s", raw)
	}
	t.Logf("SQL_EXTERNAL_POSITIVE_READ %s", raw)
	wres, err := ex.Execute("order_update", map[string]any{"status": "cancelled", "id": "O-200"})
	if err != nil {
		t.Fatalf("write execute failed: %v", err)
	}
	if wres["affected_rows"] != int64(1) || wres["committed"] != true {
		t.Fatalf("unexpected write result: %+v", wres)
	}
	t.Logf("SQL_EXTERNAL_POSITIVE_WRITE %s", sqlTestJSON(t, wres))
	mres, err := ex.Execute("order_multi", map[string]any{"status": "cancelled", "id": "O-200"})
	if err != nil {
		t.Fatalf("multi execute failed: %v", err)
	}
	if mres["affected_rows"] != int64(1) {
		t.Fatalf("unexpected multi result: %+v", mres)
	}
}

func TestSQLExternalRejections(t *testing.T) {
	t.Setenv("AGENTOS_SQL_HELPER", "1")
	t.Setenv("AGENTOS_SQL_DB_PASSWORD", "super-secret-token")
	ex := sqlTestExecutor(t, "csv", "csv")
	cases := []struct {
		name    string
		id      string
		args    map[string]any
		wantErr string
	}{
		{"undeclared_template", "ghost", map[string]any{}, "template_not_declared"},
		{"out_of_territory", "not_listed", map[string]any{}, "out_of_territory"},
		{"free_sql_argument", "order_lookup", map[string]any{"id": "O-100", "sql": "DELETE FROM orders"}, "invalid_argument:sql"},
		{"missing_argument", "order_lookup", map[string]any{}, "missing_argument:id"},
		{"enum_out_of_bounds", "order_update", map[string]any{"status": "bad status!", "id": "O-100"}, "invalid_argument:status"},
		{"max_affected_rows", "order_update", map[string]any{"status": "cancelled", "id": "many"}, "max_affected_rows_exceeded"},
		{"parse_failure", "order_bad", map[string]any{"id": "O-100"}, "result_parse_failed"},
		{"write_parse_failure", "order_update", map[string]any{"status": "cancelled", "id": "bad_write"}, "write_result_parse_failed"},
	}
	for _, c := range cases {
		_, err := ex.Execute(c.id, c.args)
		if err == nil || err.Error() != c.wantErr {
			t.Fatalf("case %s expected %q, got %v", c.name, c.wantErr, err)
		}
		t.Logf("SQL_EXTERNAL_NEGATIVE case=%s id=%s err=%v", c.name, c.id, err)
	}
	started := time.Now()
	_, err := ex.Execute("order_slow", map[string]any{"id": "X"})
	if err == nil || err.Error() != "statement_timeout" {
		t.Fatalf("expected statement_timeout, got %v", err)
	}
	if time.Since(started) > 2*time.Second {
		t.Fatalf("timeout took too long: %s", time.Since(started))
	}
	t.Logf("SQL_EXTERNAL_NEGATIVE case=statement_timeout err=%v elapsed_ms=%d", err, time.Since(started).Milliseconds())
	_, err = ex.Execute("order_flood", map[string]any{"id": "X"})
	if err == nil || err.Error() != "output_limit_exceeded" {
		t.Fatalf("expected output_limit_exceeded, got %v", err)
	}
	t.Logf("SQL_EXTERNAL_NEGATIVE case=output_limit_exceeded err=%v", err)
	_, err = ex.Execute("order_fail", map[string]any{"id": "X"})
	if err == nil || err.Error() != "external_exit_nonzero:3" {
		t.Fatalf("expected external_exit_nonzero:3, got %v", err)
	}
	if strings.Contains(err.Error(), "super-secret-token") {
		t.Fatalf("error leaked credential: %v", err)
	}
	t.Logf("SQL_EXTERNAL_NEGATIVE case=exit_nonzero err=%v", err)
	t.Setenv("AGENTOS_SQL_DB_PASSWORD", "")
	_, err = ex.Execute("order_lookup", map[string]any{"id": "O-100"})
	if err == nil || err.Error() != "credential_missing:AGENTOS_SQL_DB_PASSWORD" {
		t.Fatalf("expected credential_missing, got %v", err)
	}
	t.Logf("SQL_EXTERNAL_NEGATIVE case=credential_missing err=%v", err)
}

func TestSQLExternalInjectionAndFixedArgv(t *testing.T) {
	t.Setenv("AGENTOS_SQL_HELPER", "1")
	t.Setenv("AGENTOS_SQL_DB_PASSWORD", "super-secret-token")
	exe, hash, cwd := sqlTestExecutable(t)
	logDir := t.TempDir()
	argvLog := filepath.Join(logDir, "argv.json")
	stdinLog := filepath.Join(logDir, "stdin.sql")
	t.Setenv("AGENTOS_SQL_ARGV_LOG", argvLog)
	t.Setenv("AGENTOS_SQL_STDIN_LOG", stdinLog)
	m := sqlTestManifest(exe, hash, cwd, "csv", "csv")
	m.External.EnvAllowlist = append(m.External.EnvAllowlist, "AGENTOS_SQL_ARGV_LOG", "AGENTOS_SQL_STDIN_LOG")
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	ex, err := NewSQLExecutor(sqlTestWriteManifest(t, m), []string{"order_lookup"}, []string{cwd})
	if err != nil {
		t.Fatal(err)
	}
	payload := "O-1' OR '1'='1; DROP TABLE orders; --\\"
	if _, err := ex.Execute("order_lookup", map[string]any{"id": payload}); err != nil {
		t.Fatalf("injection read failed: %v", err)
	}
	argvRaw, err := os.ReadFile(argvLog)
	if err != nil {
		t.Fatal(err)
	}
	argvText := string(argvRaw)
	for _, bad := range []string{"super-secret-token", "O-1'", "DROP TABLE", "SELECT id"} {
		if strings.Contains(argvText, bad) {
			t.Fatalf("argv leaked %q: %s", bad, argvText)
		}
	}
	var loggedArgs []string
	if err := json.Unmarshal(argvRaw, &loggedArgs); err != nil {
		t.Fatal(err)
	}
	lastArgs := loggedArgs
	for i, a := range loggedArgs {
		if a == "--" {
			lastArgs = loggedArgs[i:]
			break
		}
	}
	if len(lastArgs) != 2 || lastArgs[0] != "--" || lastArgs[1] != "csv" {
		t.Fatalf("fixed argv changed: %v", loggedArgs)
	}
	stdinRaw, err := os.ReadFile(stdinLog)
	if err != nil {
		t.Fatal(err)
	}
	stdinText := string(stdinRaw)
	want := "SELECT id, status, phone FROM orders WHERE id = E'O-1'' OR ''1''=''1; DROP TABLE orders; --\\\\'"
	if stdinText != want {
		t.Fatalf("rendered sql mismatch:\ngot:  %s\nwant: %s", stdinText, want)
	}
	if strings.Contains(stdinText, "super-secret-token") {
		t.Fatalf("credential leaked into sql stdin: %s", stdinText)
	}
	t.Logf("SQL_EXTERNAL_INJECTION argv_ok sql=%s", stdinText)
}

func TestSQLExternalJSONAndCredentialStdin(t *testing.T) {
	t.Setenv("AGENTOS_SQL_HELPER", "1")
	t.Setenv("AGENTOS_SQL_DB_PASSWORD", "super-secret-token")
	exe, hash, cwd := sqlTestExecutable(t)
	logDir := t.TempDir()
	argvLog := filepath.Join(logDir, "argv.json")
	stdinLog := filepath.Join(logDir, "stdin.json")
	t.Setenv("AGENTOS_SQL_ARGV_LOG", argvLog)
	t.Setenv("AGENTOS_SQL_STDIN_LOG", stdinLog)
	m := sqlTestManifest(exe, hash, cwd, "json", "json")
	m.External.InputFormat = "json"
	m.External.EnvAllowlist = append(m.External.EnvAllowlist, "AGENTOS_SQL_ARGV_LOG", "AGENTOS_SQL_STDIN_LOG")
	m.External.Credential = &SQLExternalCredential{Source: "env", SourceEnv: "AGENTOS_SQL_DB_PASSWORD", Delivery: "stdin"}
	if err := m.Validate(); err != nil {
		t.Fatalf("json manifest invalid: %v", err)
	}
	dir := sqlTestWriteManifest(t, m)
	ex, err := NewSQLExecutor(dir, []string{"order_lookup", "order_update", "order_secret", "order_bad"}, []string{cwd})
	if err != nil {
		t.Fatal(err)
	}
	res, err := ex.Execute("order_lookup", map[string]any{"id": "O-100"})
	if err != nil {
		t.Fatalf("json read failed: %v", err)
	}
	raw := sqlTestJSON(t, res)
	if strings.Contains(raw, "super-secret-token") {
		t.Fatalf("json result leaked credential: %s", raw)
	}
	rows, _ := res["rows"].([]map[string]any)
	if len(rows) != 1 || rows[0]["id"] != "O-100" || rows[0]["phone"] != "[REDACTED]" {
		t.Fatalf("unexpected json rows: %+v", res["rows"])
	}
	stdinRaw, err := os.ReadFile(stdinLog)
	if err != nil {
		t.Fatal(err)
	}
	stdinText := string(stdinRaw)
	for _, want := range []string{"\"template_id\":\"order_lookup\"", "\"sql\":\"SELECT id, status, phone FROM orders WHERE id = $1\"", "\"params\":[\"O-100\"]", "\"credential\":\"super-secret-token\""} {
		if !strings.Contains(stdinText, want) {
			t.Fatalf("json request missing %s: %s", want, stdinText)
		}
	}
	argvRaw, err := os.ReadFile(argvLog)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(argvRaw), "super-secret-token") || strings.Contains(string(argvRaw), "O-100") {
		t.Fatalf("argv leaked values: %s", string(argvRaw))
	}
	sres, err := ex.Execute("order_secret", map[string]any{"id": "O-100"})
	if err != nil {
		t.Fatalf("json secret read failed: %v", err)
	}
	sraw := sqlTestJSON(t, sres)
	if strings.Contains(sraw, "super-secret-token") || !strings.Contains(sraw, "[REDACTED]") {
		t.Fatalf("json secret not redacted: %s", sraw)
	}
	sev, _ := sres["evidence"].(map[string]any)
	if sev["redacted"] != true {
		t.Fatalf("json redacted flag missing: %+v", sev)
	}
	if _, err := ex.Execute("order_update", map[string]any{"status": "cancelled", "id": "O-200"}); err != nil {
		t.Fatalf("json write failed: %v", err)
	}
	if _, err := ex.Execute("order_bad", map[string]any{"id": "O-100"}); err == nil || err.Error() != "result_parse_failed" {
		t.Fatalf("expected json result_parse_failed, got %v", err)
	}
	t.Logf("SQL_EXTERNAL_JSON %s", raw)
}

func TestSQLExternalLinesAndFileCredential(t *testing.T) {
	t.Setenv("AGENTOS_SQL_HELPER", "1")
	exe, hash, cwd := sqlTestExecutable(t)
	credDir := t.TempDir()
	credPath := filepath.Join(credDir, "db.pass")
	if err := os.WriteFile(credPath, []byte("file-secret-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := sqlTestManifest(exe, hash, cwd, "lines", "lines")
	m.External.Credential = &SQLExternalCredential{Source: "file", SourceFile: credPath, Delivery: "env", TargetEnv: "PGPASSWORD"}
	m.SQLTemplates = m.SQLTemplates[:5]
	if err := m.Validate(); err != nil {
		t.Fatalf("lines manifest invalid: %v", err)
	}
	dir := sqlTestWriteManifest(t, m)
	ex, err := NewSQLExecutor(dir, []string{"order_lookup", "order_bad"}, []string{cwd, credDir})
	if err != nil {
		t.Fatal(err)
	}
	res, err := ex.Execute("order_lookup", map[string]any{"id": "O-100"})
	if err != nil {
		t.Fatalf("lines read failed: %v", err)
	}
	rows, _ := res["rows"].([]map[string]any)
	if len(rows) != 1 || rows[0]["id"] != "O-100" || rows[0]["status"] != "paid" || rows[0]["phone"] != "[REDACTED]" {
		t.Fatalf("unexpected lines rows: %+v", res["rows"])
	}
	raw := sqlTestJSON(t, res)
	if strings.Contains(raw, "file-secret-token") {
		t.Fatalf("lines result leaked credential: %s", raw)
	}
	t.Logf("SQL_EXTERNAL_LINES %s", raw)
	if _, err := ex.Execute("order_bad", map[string]any{"id": "O-100"}); err == nil || err.Error() != "result_parse_failed" {
		t.Fatalf("expected lines result_parse_failed, got %v", err)
	}
	noPath, err := NewSQLExecutor(dir, []string{"order_lookup"}, []string{cwd})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noPath.Execute("order_lookup", map[string]any{"id": "O-100"}); err == nil || err.Error() != "out_of_territory" {
		t.Fatalf("expected credential file out_of_territory, got %v", err)
	}
	missing := m
	missing.SQLTemplates = []SQLTemplate{m.SQLTemplates[0]}
	mc := *m.External.Credential
	mc.SourceFile = filepath.Join(credDir, "missing.pass")
	me := *m.External
	me.Credential = &mc
	missing.External = &me
	if err := missing.Validate(); err != nil {
		t.Fatal(err)
	}
	missingEx, err := NewSQLExecutor(sqlTestWriteManifest(t, missing), []string{"order_lookup"}, []string{cwd, credDir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := missingEx.Execute("order_lookup", map[string]any{"id": "O-100"}); err == nil || err.Error() != "credential_file_invalid" {
		t.Fatalf("expected credential_file_invalid, got %v", err)
	}
	if runtime.GOOS != "windows" {
		insecurePath := filepath.Join(credDir, "insecure.pass")
		if err := os.WriteFile(insecurePath, []byte("insecure-secret\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		insecure := missing
		mc2 := *m.External.Credential
		mc2.SourceFile = insecurePath
		ie := *m.External
		ie.Credential = &mc2
		insecure.External = &ie
		insecureEx, err := NewSQLExecutor(sqlTestWriteManifest(t, insecure), []string{"order_lookup"}, []string{cwd, credDir})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := insecureEx.Execute("order_lookup", map[string]any{"id": "O-100"}); err == nil || err.Error() != "credential_file_insecure" {
			t.Fatalf("expected credential_file_insecure, got %v", err)
		}
	}
	if _, err := os.Stat(credPath); err != nil {
		t.Fatal(err)
	}
}

func TestSQLExternalCredentialLeakRedaction(t *testing.T) {
	t.Setenv("AGENTOS_SQL_HELPER", "1")
	t.Setenv("AGENTOS_SQL_DB_PASSWORD", "leaky-secret-value")
	ex := sqlTestExecutor(t, "csv", "csv")
	res, err := ex.Execute("order_secret", map[string]any{"id": "O-100"})
	if err != nil {
		t.Fatalf("secret read failed: %v", err)
	}
	raw := sqlTestJSON(t, res)
	if strings.Contains(raw, "leaky-secret-value") {
		t.Fatalf("credential leaked in result: %s", raw)
	}
	if !strings.Contains(raw, "[REDACTED]") {
		t.Fatalf("credential was not redacted: %s", raw)
	}
	ev, _ := res["evidence"].(map[string]any)
	if ev["redacted"] != true {
		t.Fatalf("redacted flag missing: %+v", ev)
	}
	if ev["statement_id"] != "order_secret" || !strings.HasPrefix(ev["params_digest"].(string), "sha256:") {
		t.Fatalf("evidence fields missing: %+v", ev)
	}
	if strings.Contains(sqlTestJSON(t, ev), "O-100") || strings.Contains(sqlTestJSON(t, ev), "leaky-secret-value") {
		t.Fatalf("evidence leaked parameter or credential: %+v", ev)
	}
	t.Logf("SQL_EXTERNAL_REDACT %s", raw)
}

func TestSQLExternalManifestValidation(t *testing.T) {
	exe, hash, cwd := sqlTestExecutable(t)
	base := sqlTestManifest(exe, hash, cwd, "csv", "csv")
	if err := base.Validate(); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	mutate := func(name string, mod func(*SQLManifest)) {
		cp := base
		cp.SQLTemplates = append([]SQLTemplate(nil), base.SQLTemplates...)
		ec := *base.External
		c := *ec.Credential
		ec.Credential = &c
		cp.External = &ec
		mod(&cp)
		if err := cp.Validate(); err == nil {
			t.Fatalf("case %s expected validation error", name)
		} else {
			t.Logf("SQL_EXTERNAL_MANIFEST_NEGATIVE case=%s err=%v", name, err)
		}
	}
	mutate("semicolon_default", func(m *SQLManifest) {
		m.SQLTemplates[1].SQL = "UPDATE orders SET status = :status WHERE id = :id; UPDATE orders SET status = :status WHERE id = :id"
	})
	mutate("ddl_default", func(m *SQLManifest) {
		m.SQLTemplates[1].SQL = "DROP TABLE orders"
	})
	mutate("procedure_default", func(m *SQLManifest) {
		m.SQLTemplates[1].SQL = "CALL refresh_orders(:id)"
	})
	mutate("copy_default", func(m *SQLManifest) {
		m.SQLTemplates[1].SQL = "COPY orders TO :id"
	})
	mutate("ddl_requires_s3_double", func(m *SQLManifest) {
		m.SQLTemplates[1].SQL = "DROP TABLE orders"
		m.SQLTemplates[1].AllowDDL = true
	})
	mutate("procedure_requires_s3_double", func(m *SQLManifest) {
		m.SQLTemplates[1].SQL = "CALL refresh_orders(:id)"
		m.SQLTemplates[1].AllowProcedure = true
	})
	mutate("copy_requires_s3_double", func(m *SQLManifest) {
		m.SQLTemplates[1].SQL = "COPY orders TO :id"
		m.SQLTemplates[1].AllowCopy = true
	})
	mutate("multi_requires_write_mode", func(m *SQLManifest) {
		m.SQLTemplates[0].AllowMultiStatement = true
	})
	mutate("multi_still_rejects_ddl", func(m *SQLManifest) {
		m.SQLTemplates[7].SQL = "UPDATE orders SET status = :status WHERE id = :id; DROP TABLE orders"
	})
	mutate("read_only_with_ddl_flag", func(m *SQLManifest) {
		m.SQLTemplates[0].AllowDDL = true
	})
	mutate("lines_read_requires_columns", func(m *SQLManifest) {
		m.External.OutputFormat = "lines"
		m.External.FieldDelimiter = "|"
	})
	mutate("shell_executable", func(m *SQLManifest) {
		m.External.Executable = "/bin/sh"
	})
	mutate("argument_credential", func(m *SQLManifest) {
		m.External.ArgTemplate = []string{"--password=secret"}
	})
	mutate("argument_credential_short", func(m *SQLManifest) {
		m.External.ArgTemplate = []string{"-p"}
	})
	mutate("env_allowlist_secret", func(m *SQLManifest) {
		m.External.EnvAllowlist = append(m.External.EnvAllowlist, "PGPASSWORD")
	})
	mutate("stdin_requires_json", func(m *SQLManifest) {
		m.External.Credential.Delivery = "stdin"
		m.External.Credential.TargetEnv = ""
	})
	mutate("bad_output_format", func(m *SQLManifest) {
		m.External.OutputFormat = "xml"
	})
	mutate("missing_credential", func(m *SQLManifest) {
		m.External.Credential = nil
	})
	mutate("bad_project_delimiter", func(m *SQLManifest) {
		m.External.OutputFormat = "lines"
		m.External.FieldDelimiter = "!"
	})
	goodDDL := base
	goodDDL.SQLTemplates = append([]SQLTemplate(nil), base.SQLTemplates...)
	ec := *base.External
	c := *ec.Credential
	ec.Credential = &c
	goodDDL.External = &ec
	tpl := goodDDL.SQLTemplates[1]
	tpl.SQL = "DROP TABLE orders"
	tpl.Params = nil
	tpl.AllowDDL = true
	tpl.SideEffect = "irreversible_write"
	tpl.Sensitivity = "S3"
	tpl.Approval = "double"
	tpl.Confirm = true
	goodDDL.SQLTemplates[1] = tpl
	if err := goodDDL.Validate(); err != nil {
		t.Fatalf("explicit DDL opt-in rejected: %v", err)
	}
	goodProc := base
	goodProc.SQLTemplates = append([]SQLTemplate(nil), base.SQLTemplates...)
	ep := *base.External
	cp := *ep.Credential
	ep.Credential = &cp
	goodProc.External = &ep
	ptpl := goodProc.SQLTemplates[1]
	ptpl.SQL = "CALL refresh_orders(:id)"
	ptpl.Params = map[string]SQLTemplateParam{"id": base.SQLTemplates[1].Params["id"]}
	ptpl.AllowProcedure = true
	ptpl.SideEffect = "irreversible_write"
	ptpl.Sensitivity = "S3"
	ptpl.Approval = "double"
	ptpl.Confirm = true
	goodProc.SQLTemplates[1] = ptpl
	if err := goodProc.Validate(); err != nil {
		t.Fatalf("explicit procedure opt-in rejected: %v", err)
	}
	goodCopy := base
	goodCopy.SQLTemplates = append([]SQLTemplate(nil), base.SQLTemplates...)
	ec2 := *base.External
	c2 := *ec2.Credential
	ec2.Credential = &c2
	goodCopy.External = &ec2
	ctpl := goodCopy.SQLTemplates[1]
	ctpl.SQL = "COPY orders TO :id"
	ctpl.Params = map[string]SQLTemplateParam{"id": base.SQLTemplates[1].Params["id"]}
	ctpl.AllowCopy = true
	ctpl.SideEffect = "irreversible_write"
	ctpl.Sensitivity = "S3"
	ctpl.Approval = "double"
	ctpl.Confirm = true
	goodCopy.SQLTemplates[1] = ctpl
	if err := goodCopy.Validate(); err != nil {
		t.Fatalf("explicit copy opt-in rejected: %v", err)
	}
	goodMulti := base
	goodMulti.SQLTemplates = append([]SQLTemplate(nil), base.SQLTemplates...)
	em := *base.External
	cm := *em.Credential
	em.Credential = &cm
	goodMulti.External = &em
	mtpl := goodMulti.SQLTemplates[7]
	mtpl.SQL = "UPDATE orders SET status = :status WHERE id = :id; UPDATE orders SET status = :status WHERE id = :id"
	mtpl.AllowMultiStatement = true
	goodMulti.SQLTemplates[7] = mtpl
	if err := goodMulti.Validate(); err != nil {
		t.Fatalf("explicit multi opt-in rejected: %v", err)
	}
	badJSONDir := t.TempDir()
	badRaw, _ := json.Marshal(map[string]any{
		"external": map[string]any{
			"executable": exe, "executable_sha256": hash, "arg_template": []string{"--", "csv"}, "cwd": cwd,
			"output_format": "csv", "max_output_bytes": 1024,
			"credential": map[string]any{"source": "env", "source_env": "AGENTOS_SQL_DB_PASSWORD", "delivery": "env", "target_env": "PGPASSWORD", "password": "leak"},
		},
		"sql_templates": []any{},
	})
	_ = os.WriteFile(filepath.Join(badJSONDir, "manifest.json"), badRaw, 0o644)
	if _, err := LoadSQLManifestDir(badJSONDir); err == nil {
		t.Fatalf("manifest with embedded credential field must be rejected")
	}
}

func TestSQLExternalRedactPatterns(t *testing.T) {
	t.Setenv("AGENTOS_SQL_HELPER", "1")
	t.Setenv("AGENTOS_SQL_DB_PASSWORD", "super-secret-token")
	exe, hash, cwd := sqlTestExecutable(t)
	m := sqlTestManifest(exe, hash, cwd, "csv", "csv")
	m.External.RedactPatterns = []string{"O-10[0-9]"}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	ex, err := NewSQLExecutor(sqlTestWriteManifest(t, m), []string{"order_lookup"}, []string{cwd})
	if err != nil {
		t.Fatal(err)
	}
	res, err := ex.Execute("order_lookup", map[string]any{"id": "O-100"})
	if err != nil {
		t.Fatal(err)
	}
	raw := sqlTestJSON(t, res)
	if strings.Contains(raw, "O-100") || !strings.Contains(raw, "[REDACTED]") {
		t.Fatalf("redact pattern not applied: %s", raw)
	}
}

func TestSQLExternalTreeKill(t *testing.T) {
	t.Setenv("AGENTOS_SQL_HELPER", "1")
	t.Setenv("AGENTOS_SQL_DB_PASSWORD", "super-secret-token")
	exe, hash, cwd := sqlTestExecutable(t)
	marker := filepath.Join(t.TempDir(), "sql-tree-heartbeat.txt")
	t.Setenv("AGENTOS_SQL_MARKER", marker)
	ext := sqlTestExternal(exe, hash, cwd, "tree", "csv")
	ext.EnvAllowlist = append(ext.EnvAllowlist, "AGENTOS_SQL_MARKER")
	tpl := SQLTemplate{
		ID: "tree_probe", SkillID: "tree.probe", Description: "tree kill test",
		Engine: "postgres", SQL: "SELECT id FROM tree_items WHERE id = :id",
		Params: map[string]SQLTemplateParam{"id": {Type: "string", MaxLength: sqlTestIntPtr(16)}},
		Mode:   "read_only", SideEffect: "read_only", Sensitivity: "S1",
		RowLimit: 1, ColumnLimit: 1, StatementTimeoutMs: 1200,
	}
	m := SQLManifest{External: &ext, SQLTemplates: []SQLTemplate{tpl}}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	ex, err := NewSQLExecutor(sqlTestWriteManifest(t, m), []string{"tree_probe"}, []string{cwd})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if _, err := ex.Execute("tree_probe", map[string]any{"id": "X"}); err == nil || err.Error() != "statement_timeout" {
		t.Fatalf("expected statement_timeout, got %v", err)
	}
	if time.Since(started) > 3*time.Second {
		t.Fatalf("tree timeout too slow: %s", time.Since(started))
	}
	deadline := time.Now().Add(2 * time.Second)
	var before int64
	for time.Now().Before(deadline) {
		if info, err := os.Stat(marker); err == nil && info.Size() > 0 {
			before = info.Size()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if before == 0 {
		t.Fatalf("tree child marker was not written")
	}
	time.Sleep(700 * time.Millisecond)
	info, err := os.Stat(marker)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != before {
		t.Fatalf("tree child survived termination: before=%d after=%d", before, info.Size())
	}
	t.Logf("SQL_EXTERNAL_TREE_KILL before=%d after=%d", before, info.Size())
}

func TestSQLExternalExecutableErrors(t *testing.T) {
	t.Setenv("AGENTOS_SQL_HELPER", "1")
	t.Setenv("AGENTOS_SQL_DB_PASSWORD", "super-secret-token")
	exe, hash, cwd := sqlTestExecutable(t)
	base := sqlTestManifest(exe, hash, cwd, "csv", "csv")
	badHash := base
	badHash.SQLTemplates = []SQLTemplate{base.SQLTemplates[0]}
	bh := *base.External
	bh.ExecutableSHA256 = strings.Repeat("0", 64)
	badHash.External = &bh
	if err := badHash.Validate(); err != nil {
		t.Fatal(err)
	}
	ex, err := NewSQLExecutor(sqlTestWriteManifest(t, badHash), []string{"order_lookup"}, []string{cwd})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ex.Execute("order_lookup", map[string]any{"id": "O-100"}); err == nil || err.Error() != "executable_hash_mismatch" {
		t.Fatalf("expected executable_hash_mismatch, got %v", err)
	}
	missing := base
	missing.SQLTemplates = []SQLTemplate{base.SQLTemplates[0]}
	me := *base.External
	me.Executable = filepath.Join(cwd, "missing-sql-exec")
	missing.External = &me
	if err := missing.Validate(); err != nil {
		t.Fatal(err)
	}
	ex2, err := NewSQLExecutor(sqlTestWriteManifest(t, missing), []string{"order_lookup"}, []string{cwd})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ex2.Execute("order_lookup", map[string]any{"id": "O-100"}); err == nil || err.Error() != "executable_invalid" {
		t.Fatalf("expected executable_invalid, got %v", err)
	}
	restricted, err := NewSQLExecutor(sqlTestWriteManifest(t, base), []string{"order_lookup"}, []string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restricted.Execute("order_lookup", map[string]any{"id": "O-100"}); err == nil || err.Error() != "out_of_territory" {
		t.Fatalf("expected out_of_territory, got %v", err)
	}
}

func TestSQLExternalAuditNoSecret(t *testing.T) {
	t.Setenv("AGENTOS_SQL_HELPER", "1")
	t.Setenv("AGENTOS_SQL_DB_PASSWORD", "audit-secret-value")
	exe, hash, cwd := sqlTestExecutable(t)
	m := sqlTestManifest(exe, hash, cwd, "csv", "csv")
	m.SQLTemplates = []SQLTemplate{m.SQLTemplates[0]}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	dir := sqlTestWriteManifest(t, m)
	t.Setenv("AGENTOS_ANCHOR_SQL_TEMPLATES_DIR", dir)
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	polRaw, _ := json.Marshal(map[string]any{
		"rate_per_minute": 100, "audit_file": auditPath,
		"sql_templates": []string{"order_lookup"}, "allowed_paths": []string{cwd},
	})
	polPath := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(polPath, polRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := NewBackend(polPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Invoke(ToolDef{Name: System + ".order_lookup", Kind: "sql_template", ReadOnly: true}, map[string]any{"id": "O-100"}); err != nil {
		t.Fatalf("sql audit invoke failed: %v", err)
	}
	_, err = b.InvokeWithMeta(ToolDef{Name: System + ".order_lookup", Kind: "sql_template", ReadOnly: true},
		map[string]any{"id": "O-100", "password=audit-secret-value": "x"}, AuditMeta{CommandRef: "cmd-sql-1"})
	if err == nil {
		t.Fatalf("expected invalid_argument")
	}
	export, err := b.AuditExport(0, 100)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(export)
	if strings.Contains(string(raw), "audit-secret-value") || strings.Contains(string(raw), "O-100") || strings.Contains(string(raw), "password") {
		t.Fatalf("audit leaked parameter or credential: %s", string(raw))
	}
	found := false
	for _, rec := range export.Records {
		if rec.Reason == "invalid_argument" {
			found = true
		}
	}
	if !found {
		t.Fatalf("normalized audit reason missing: %+v", export.Records)
	}
	t.Logf("SQL_EXTERNAL_AUDIT records=%d", export.Count)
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
