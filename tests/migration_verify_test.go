package tests

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentos/core/migrate"
	"agentos/core/store"
	pgstore "agentos/core/store/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMS10ReworkMigrationVerifyShadowTypedContent(t *testing.T) {
	dir := t.TempDir()
	boltPath := filepath.Join(dir, "core.db")
	st, err := store.Open(boltPath)
	if err != nil {
		t.Fatal(err)
	}
	seedMigrationState(t, st)
	now := time.Now().UnixMilli()
	if err := st.Update(func(tx *store.Tx) error {
		edge := map[string]any{
			"from_ref": "svc/alerting", "to_ref": "svc/ticket", "type": "depends_on",
			"source": "alerting", "confidence": 0.9, "updated_at": now,
			"sensitivity": "S1", "ttl": 60000, "ttl_at": now + 60000, "stale": false,
		}
		if err := store.PutJSON(tx.Bucket([]byte(store.BSitEdges)), "svc/alerting|svc/ticket|depends_on", edge); err != nil {
			return err
		}
		return tx.Bucket([]byte(store.BSitEdgeRev)).Put([]byte("svc/ticket\x00svc/alerting|depends_on"), []byte("svc/alerting|svc/ticket|depends_on"))
	}); err != nil {
		t.Fatalf("seed situation edge: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	src, err := store.OpenReadOnly(boltPath)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, pool := openMS10PGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rep, err := migrate.Migrate(ctx, src, dst)
	if err != nil || !rep.OK {
		t.Fatalf("baseline migration failed: err=%v report=%+v", err, rep)
	}
	if rep.PGTables["situation_edges"] != 1 {
		t.Fatalf("situation_edges projection count=%d want=1 (tables=%+v)", rep.PGTables["situation_edges"], rep.PGTables)
	}
	var fromRef, toRef, edgeType, source string
	var confidence float64
	if err := pool.QueryRow(ctx, `SELECT from_ref, to_ref, edge_type, source, confidence FROM situation_edges`).Scan(&fromRef, &toRef, &edgeType, &source, &confidence); err != nil {
		t.Fatalf("query situation_edges: %v", err)
	}
	if fromRef != "svc/alerting" || toRef != "svc/ticket" || edgeType != "depends_on" || source != "alerting" || confidence < 0.89 {
		t.Fatalf("situation_edges row wrong: from=%s to=%s type=%s source=%s confidence=%v", fromRef, toRef, edgeType, source, confidence)
	}
	snap, err := migrate.Dump(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := migrate.VerifyPostgres(ctx, dst, snap); err != nil {
		t.Fatalf("baseline verify failed: %v", err)
	}
	if _, _, diffs, err := migrate.ShadowCompare(src, dst); err != nil || len(diffs) != 0 {
		t.Fatalf("baseline shadow should match: diffs=%v err=%v", diffs, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM manifests`); err != nil {
		t.Fatalf("delete manifests row: %v", err)
	}
	if _, _, _, err := migrate.VerifyPostgres(ctx, dst, snap); err == nil || !strings.Contains(err.Error(), "manifests") {
		t.Fatalf("verify did not detect deleted manifests row: err=%v", err)
	}
	if _, _, diffs, err := migrate.ShadowCompare(src, dst); err != nil || !ms10DiffsContain(diffs, "manifests") {
		t.Fatalf("shadow did not detect deleted manifests row: diffs=%v err=%v", diffs, err)
	}
	rep2, err := migrate.Migrate(ctx, src, dst)
	if err != nil || !rep2.OK {
		t.Fatalf("restore manifests via migration failed: err=%v report=%+v", err, rep2)
	}
	if _, err := pool.Exec(ctx, `UPDATE events_log SET trace_id = 'tampered-trace' WHERE seq = (SELECT min(seq) FROM events_log)`); err != nil {
		t.Fatalf("tamper events_log column: %v", err)
	}
	if _, _, _, err := migrate.VerifyPostgres(ctx, dst, snap); err == nil || !strings.Contains(err.Error(), "events_log") {
		t.Fatalf("verify did not detect tampered events_log column: err=%v", err)
	}
	if _, _, diffs, err := migrate.ShadowCompare(src, dst); err != nil || !ms10DiffsContain(diffs, "events_log") {
		t.Fatalf("shadow did not detect tampered events_log column: diffs=%v err=%v", diffs, err)
	}
}

func TestMS10ReworkMigrationDropsLegacyTables(t *testing.T) {
	dsn := resetMS10Postgres(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("open admin pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `CREATE TABLE schema_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ('0001_expand'), ('0002_migrate'), ('0003_contract')`); err != nil {
		t.Fatalf("seed schema_migrations: %v", err)
	}
	for _, ddl := range []string{
		`CREATE TABLE trigger_policies (policy_id text PRIMARY KEY)`,
		`CREATE TABLE eval_sets (set_id text PRIMARY KEY)`,
		`CREATE TABLE eval_runs (run_id text PRIMARY KEY)`,
	} {
		if _, err := pool.Exec(ctx, ddl); err != nil {
			t.Fatalf("create legacy table: %v", err)
		}
	}
	if err := pgstore.ApplyMigrations(ctx, pool); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	for _, table := range []string{"trigger_policies", "eval_sets", "eval_runs"} {
		var regclass string
		if err := pool.QueryRow(ctx, `SELECT COALESCE(to_regclass('public.' || $1)::text, '')`, table).Scan(&regclass); err != nil {
			t.Fatalf("query legacy table %s: %v", table, err)
		}
		if regclass != "" {
			t.Fatalf("legacy table %s still exists: %s", table, regclass)
		}
	}
	var version string
	if err := pool.QueryRow(ctx, `SELECT version FROM schema_migrations WHERE version = '0004_drop_legacy'`).Scan(&version); err != nil {
		t.Fatalf("migration 0004 not recorded: %v", err)
	}
}

func ms10DiffsContain(diffs []string, needle string) bool {
	for _, d := range diffs {
		if strings.Contains(d, needle) {
			return true
		}
	}
	return false
}
