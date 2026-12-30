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

func sampleSQLImportManifest() sqlImportManifest {
	maxLen := 64
	return sqlImportManifest{
		Driver: "pgx",
		DSNEnv: "AGENTOS_SYS_IT_OPS__ERP__DB_DSN",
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
		"sql_templates/manifest.json",
		"skills/order.lookup/1.0.0/manifest.json",
		"skills/order.mark_refunded/1.0.0/manifest.json",
	} {
		if _, statErr := os.Stat(filepath.Join(res.Dir, filepath.FromSlash(rel))); statErr != nil {
			t.Fatalf("missing generated file %s: %v", rel, statErr)
		}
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
	creds, cerr := os.ReadFile(filepath.Join(res.Dir, "deploy", "credentials.env.example"))
	if cerr != nil || !strings.Contains(string(creds), "AGENTOS_SYS_IT_OPS__ERP__DB_DSN=") {
		t.Fatalf("dsn env placeholder missing: %v %s", cerr, string(creds))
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
