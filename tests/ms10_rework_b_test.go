package tests

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"agentos/core/archive"
	"agentos/core/backup"
	"agentos/core/config"
	"agentos/core/funnel"
	"agentos/core/migrate"
	"agentos/core/objectstore"
	"agentos/core/orchestration"
	"agentos/core/store"
	pgstore "agentos/core/store/postgres"
	"agentos/shared/sign"
)

func ms10FlipLastByte(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read tamper target %s: %v", path, err)
	}
	if len(raw) == 0 {
		t.Fatalf("tamper target %s is empty", path)
	}
	raw[len(raw)-1] ^= 0x01
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write tamper target %s: %v", path, err)
	}
}

func TestMS10ReworkObjectDigestAndRestoreVerification(t *testing.T) {
	ctx := context.Background()
	payload := []byte(`{"kind":"skill-package","name":"rework-object"}`)
	digest := sign.DigestBytes(payload)
	hexDigest := strings.TrimPrefix(digest, "sha256:")

	fileDir := t.TempDir()
	fileStore, err := objectstore.Open(config.ObjectStoreConfig{Driver: "file", Dir: fileDir})
	if err != nil {
		t.Fatal(err)
	}
	gotDigest, err := fileStore.Put(ctx, payload)
	if err != nil || gotDigest != digest {
		t.Fatalf("file put: digest=%s want=%s err=%v", gotDigest, digest, err)
	}
	ms10FlipLastByte(t, filepath.Join(fileDir, "sha256", hexDigest))
	if _, err := fileStore.Get(ctx, digest); err == nil {
		t.Fatalf("file Get accepted tampered object content")
	}

	fake := newMS10S3Fake(t, "agentos-test")
	endpoint := strings.TrimPrefix(fake.server.URL, "http://")
	t.Setenv("MS10_REWORK_S3_ACCESS", "test-access")
	t.Setenv("MS10_REWORK_S3_SECRET", "test-secret-not-real")
	s3Store, err := objectstore.Open(config.ObjectStoreConfig{
		Driver: "s3", Endpoint: endpoint, Bucket: "agentos-test", Region: "us-east-1",
		AccessKeyEnv: "MS10_REWORK_S3_ACCESS", SecretKeyEnv: "MS10_REWORK_S3_SECRET", Prefix: "ms10",
	})
	if err != nil {
		t.Fatalf("open fake s3 store: %v", err)
	}
	s3Digest, err := s3Store.Put(ctx, payload)
	if err != nil || s3Digest != digest {
		t.Fatalf("s3 put: digest=%s err=%v", s3Digest, err)
	}
	fake.mu.Lock()
	obj := append([]byte(nil), fake.objects["ms10/sha256/"+hexDigest]...)
	if len(obj) == 0 {
		fake.mu.Unlock()
		t.Fatalf("s3 fake object missing")
	}
	obj[len(obj)-1] ^= 0x01
	fake.objects["ms10/sha256/"+hexDigest] = obj
	fake.mu.Unlock()
	if _, err := s3Store.Get(ctx, s3Digest); err == nil {
		t.Fatalf("s3 Get accepted tampered object content")
	}

	srcStore, err := objectstore.Open(config.ObjectStoreConfig{Driver: "file", Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srcStore.Put(ctx, payload); err != nil {
		t.Fatal(err)
	}
	backupDir := t.TempDir()
	objCount, digests, err := backup.BackupObjects(ctx, srcStore, filepath.Join(backupDir, "objects"))
	if err != nil || objCount != 1 || len(digests) != 1 || digests[0] != digest {
		t.Fatalf("backup objects: count=%d digests=%v err=%v", objCount, digests, err)
	}
	ms10FlipLastByte(t, filepath.Join(backupDir, "objects", "sha256", hexDigest))
	targetStore, err := objectstore.Open(config.ObjectStoreConfig{Driver: "file", Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backup.RestoreObjects(ctx, targetStore, filepath.Join(backupDir, "objects")); err == nil {
		t.Fatalf("RestoreObjects accepted tampered backup object")
	}
	if restored, err := targetStore.List(ctx); err != nil || len(restored) != 0 {
		t.Fatalf("tampered backup object was restored: list=%v err=%v", restored, err)
	}

	archDir := t.TempDir()
	archStore, err := objectstore.Open(config.ObjectStoreConfig{Driver: "file", Dir: archDir})
	if err != nil {
		t.Fatal(err)
	}
	refs, err := archive.ArchiveSkillPackages(ctx, archStore, filepath.Join("..", "demo", "skills"))
	if err != nil || len(refs) == 0 {
		t.Fatalf("archive skills: refs=%v err=%v", refs, err)
	}
	refHex := strings.TrimPrefix(refs[0].Digest, "sha256:")
	ms10FlipLastByte(t, filepath.Join(archDir, "sha256", refHex))
	if _, err := archive.RestoreSkillPackage(ctx, archStore, refs[0].Digest, t.TempDir()); err == nil {
		t.Fatalf("RestoreSkillPackage accepted tampered archived bundle")
	}

	srcDir := t.TempDir()
	srcTamperStore, err := objectstore.Open(config.ObjectStoreConfig{Driver: "file", Dir: srcDir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srcTamperStore.Put(ctx, payload); err != nil {
		t.Fatal(err)
	}
	ms10FlipLastByte(t, filepath.Join(srcDir, "sha256", hexDigest))
	if _, _, err := backup.BackupObjects(ctx, srcTamperStore, filepath.Join(t.TempDir(), "objects")); err == nil {
		t.Fatalf("BackupObjects accepted tampered source object")
	}
}

func TestMS10ReworkTemporalManifestConsistency(t *testing.T) {
	root := filepath.Join("..", "deploy", "temporal")
	raw, err := os.ReadFile(filepath.Join(root, "deployment.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mf struct {
		Namespace string `json:"namespace"`
		TaskQueue string `json:"task_queue"`
		MTLS      struct {
			Enabled bool `json:"enabled"`
		} `json:"mtls"`
	}
	if err := json.Unmarshal(raw, &mf); err != nil {
		t.Fatal(err)
	}
	if mf.Namespace != "agent-os-prod" || mf.TaskQueue != "agent-os-core" {
		t.Fatalf("deployment manifest namespace/task queue wrong: %+v", mf)
	}
	if mf.MTLS.Enabled {
		t.Fatalf("deployment manifest claims mtls enabled while compose/core client do not wire TLS")
	}
	composeRaw, err := os.ReadFile(filepath.Join(root, "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	compose := string(composeRaw)
	if !strings.Contains(compose, "DEFAULT_NAMESPACE") || !strings.Contains(compose, "agent-os-prod") {
		t.Fatalf("compose does not configure the agent-os-prod default namespace")
	}
	if !strings.Contains(compose, "namespace create") || !strings.Contains(compose, "namespace describe") {
		t.Fatalf("admin-tools must create and then verify the agent-os-prod namespace")
	}
	if strings.Contains(compose, "server-tls.example.yaml") || strings.Contains(compose, "/etc/temporal/certs") {
		t.Fatalf("compose mounts mTLS materials although mTLS is declared disabled")
	}
	readmeRaw, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	readme := string(readmeRaw)
	if !strings.Contains(readme, "mTLS 未启用") {
		t.Fatalf("README must explicitly state that mTLS is not enabled")
	}
	if strings.Contains(readme, "mTLS（本地/测试 CA 与文件证书") {
		t.Fatalf("README still claims active mTLS")
	}
}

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

func ms10DiffsContain(diffs []string, needle string) bool {
	for _, d := range diffs {
		if strings.Contains(d, needle) {
			return true
		}
	}
	return false
}

func TestMS10ReworkTemporalNamespaceHealthCheck(t *testing.T) {
	proc := startMS10TemporalProc(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	state := orchestration.NewStateStore(st)
	cfg := baseCoreConfig(t)
	cfg.Temporal = config.TemporalConfig{Address: proc.addr, Namespace: "default", TaskQueue: "agent-os-core"}
	orch := orchestration.NewOrchestrator(cfg, state, &orchestration.Activities{Cfg: cfg, State: state})
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err := orch.Start(ctx); err != nil {
		t.Fatalf("start orchestrator: %v", err)
	}
	defer orch.Stop()
	cfg.Temporal.Namespace = "agent-os-missing-ns"
	req := funnel.TaskStartRequest{
		TriggerID: "trg-alert", PolicyVersion: "trg-alert@v1", DeptID: "it-ops", Requester: "requester",
		RequesterScope: []string{"alerting.read"}, MaxSensitivity: "S1",
		SourceTouchpoint: "tp-missing-ns", Source: "alerting", EventID: "evt-missing-ns", EventType: "alert.raised",
		EventCursor: 1, DedupKey: "dedup-missing-ns", TraceID: "trace-missing-ns",
		IntentSummary: "namespace health check", TargetSkill: "alert-triage", SkillVersion: "1.0.0",
		ModelTier: "mock", Budget: cfg.Triggers[0].Budget, OccurredAtMs: time.Now().UnixMilli(),
	}
	taskID, err := orch.StartTask(ctx, req)
	if err == nil {
		t.Fatalf("task started with missing namespace: task=%s", taskID)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "namespace") {
		t.Fatalf("rejection reason does not mention namespace: %v", err)
	}
	tasks, err := state.ListTasks()
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("missing namespace left %d persisted task(s): %+v", len(tasks), tasks)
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
