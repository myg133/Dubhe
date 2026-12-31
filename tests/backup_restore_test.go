package tests

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"agentos/core/app"
	"agentos/core/archive"
	"agentos/core/audit"
	"agentos/core/backup"
	"agentos/core/config"
	"agentos/core/objectstore"
	"agentos/core/orchestration"
	"agentos/core/store"
	pgstore "agentos/core/store/postgres"
	"agentos/shared/sign"
	pb "agentos/var/gen/proto/touchpoint/v1"
	"github.com/jackc/pgx/v5/pgxpool"
)

type ms10S3Fake struct {
	mu      sync.Mutex
	bucket  string
	objects map[string][]byte
	server  *httptest.Server
}

type ms10ListResult struct {
	XMLName     xml.Name         `xml:"ListBucketResult"`
	Xmlns       string           `xml:"xmlns,attr"`
	Name        string           `xml:"Name"`
	Prefix      string           `xml:"Prefix"`
	IsTruncated bool             `xml:"IsTruncated"`
	Contents    []ms10ListObject `xml:"Contents"`
}

type ms10ListObject struct {
	Key  string `xml:"Key"`
	Size int64  `xml:"Size"`
}

func newMS10S3Fake(t *testing.T, bucket string) *ms10S3Fake {
	t.Helper()
	f := &ms10S3Fake{bucket: bucket, objects: map[string][]byte{}}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *ms10S3Fake) handle(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/")
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) == 0 || parts[0] == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if parts[0] != f.bucket {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	key := ""
	if len(parts) > 1 {
		key = parts[1]
	}
	if key == "" {
		switch {
		case r.Method == http.MethodHead:
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut:
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Query().Get("location") != "":
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`))
		case r.Method == http.MethodGet:
			prefix := r.URL.Query().Get("prefix")
			f.mu.Lock()
			res := ms10ListResult{Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/", Name: f.bucket, Prefix: prefix}
			for k, v := range f.objects {
				if strings.HasPrefix(k, prefix) {
					res.Contents = append(res.Contents, ms10ListObject{Key: k, Size: int64(len(v))})
				}
			}
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			_ = xml.NewEncoder(w).Encode(res)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}
	switch r.Method {
	case http.MethodPut:
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 64<<20))
		if strings.Contains(r.Header.Get("Content-Encoding"), "aws-chunked") || r.Header.Get("X-Amz-Decoded-Content-Length") != "" {
			if decoded, derr := decodeMS10AWSChunks(raw); derr == nil {
				raw = decoded
			}
		}
		md5sum := md5.Sum(raw)
		f.mu.Lock()
		f.objects[key] = raw
		f.mu.Unlock()
		w.Header().Set("ETag", `"`+hex.EncodeToString(md5sum[:])+`"`)
		w.WriteHeader(http.StatusOK)
	case http.MethodGet, http.MethodHead:
		f.mu.Lock()
		raw, ok := f.objects[key]
		f.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		md5sum := md5.Sum(raw)
		w.Header().Set("Content-Length", fmt.Sprint(len(raw)))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("ETag", `"`+hex.EncodeToString(md5sum[:])+`"`)
		w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
		if r.Method == http.MethodGet {
			_, _ = w.Write(raw)
		}
	case http.MethodDelete:
		f.mu.Lock()
		delete(f.objects, key)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func decodeMS10AWSChunks(raw []byte) ([]byte, error) {
	var out bytes.Buffer
	rest := raw
	for {
		idx := bytes.Index(rest, []byte("\r\n"))
		if idx < 0 {
			return nil, fmt.Errorf("invalid chunked body")
		}
		line := string(rest[:idx])
		rest = rest[idx+2:]
		sizeHex := strings.SplitN(line, ";", 2)[0]
		size, err := strconv.ParseInt(sizeHex, 16, 64)
		if err != nil {
			return nil, err
		}
		if size == 0 {
			return out.Bytes(), nil
		}
		if int64(len(rest)) < size+2 {
			return nil, fmt.Errorf("truncated chunk")
		}
		out.Write(rest[:size])
		rest = rest[size+2:]
	}
}

func TestMS10ObjectStoreDigestRoundTripFileAndS3(t *testing.T) {
	ctx := context.Background()
	payload := []byte(`{"kind":"skill-package","name":"alert-triage"}`)
	fileStore, err := objectstore.Open(config.ObjectStoreConfig{Driver: "file", Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	digest, err := fileStore.Put(ctx, payload)
	if err != nil || digest != sign.DigestBytes(payload) {
		t.Fatalf("file store put: digest=%s err=%v", digest, err)
	}
	got, err := fileStore.Get(ctx, digest)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("file store get: got=%q err=%v", string(got), err)
	}
	if ok, err := fileStore.Exists(ctx, digest); err != nil || !ok {
		t.Fatalf("file store exists: ok=%v err=%v", ok, err)
	}
	list, err := fileStore.List(ctx)
	if err != nil || len(list) != 1 || list[0] != digest {
		t.Fatalf("file store list: %v err=%v", list, err)
	}
	if err := fileStore.Delete(ctx, digest); err != nil {
		t.Fatal(err)
	}
	if ok, _ := fileStore.Exists(ctx, digest); ok {
		t.Fatalf("file store delete failed")
	}
	fake := newMS10S3Fake(t, "agentos-test")
	endpoint := strings.TrimPrefix(fake.server.URL, "http://")
	t.Setenv("MS10_S3_ACCESS", "test-access")
	t.Setenv("MS10_S3_SECRET", "test-secret-not-real")
	s3Store, err := objectstore.Open(config.ObjectStoreConfig{
		Driver: "s3", Endpoint: endpoint, Bucket: "agentos-test", Region: "us-east-1",
		AccessKeyEnv: "MS10_S3_ACCESS", SecretKeyEnv: "MS10_S3_SECRET", Prefix: "ms10",
	})
	if err != nil {
		t.Fatalf("open fake s3 store: %v", err)
	}
	s3Digest, err := s3Store.Put(ctx, payload)
	if err != nil || s3Digest != digest {
		t.Fatalf("s3 store put: digest=%s err=%v", s3Digest, err)
	}
	got, err = s3Store.Get(ctx, s3Digest)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("s3 store get: got=%q err=%v", string(got), err)
	}
	if ok, err := s3Store.Exists(ctx, s3Digest); err != nil || !ok {
		t.Fatalf("s3 store exists: ok=%v err=%v", ok, err)
	}
	list, err = s3Store.List(ctx)
	if err != nil || len(list) != 1 || list[0] != s3Digest {
		t.Fatalf("s3 store list: %v err=%v", list, err)
	}
	if err := s3Store.Delete(ctx, s3Digest); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s3Store.Exists(ctx, s3Digest); ok {
		t.Fatalf("s3 store delete failed")
	}
}

func TestMS10ArchiveSkillPackagesAndManifestByDigest(t *testing.T) {
	ctx := context.Background()
	obj, err := objectstore.Open(config.ObjectStoreConfig{Driver: "file", Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	refs, err := archive.ArchiveSkillPackages(ctx, obj, filepath.Join("..", "demo", "skills"))
	if err != nil || len(refs) < 2 {
		t.Fatalf("archive skills: refs=%v err=%v", refs, err)
	}
	for _, ref := range refs {
		if !strings.HasPrefix(ref.Digest, "sha256:") {
			t.Fatalf("archive digest invalid: %+v", ref)
		}
		if ok, err := obj.Exists(ctx, ref.Digest); err != nil || !ok {
			t.Fatalf("archived digest missing: %+v err=%v", ref, err)
		}
		restoreRoot := t.TempDir()
		dir, err := archive.RestoreSkillPackage(ctx, obj, ref.Digest, restoreRoot)
		if err != nil {
			t.Fatalf("restore skill package %+v: %v", ref, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil {
			t.Fatalf("restored skill missing SKILL.md: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
			t.Fatalf("restored skill missing manifest.json: %v", err)
		}
	}
	manifest := map[string]any{"manifest_id": "man-ms10-archive", "task_id": "task-archive", "manifest_hash": "sha256:abc"}
	digest, err := archive.ArchiveManifest(ctx, obj, manifest)
	if err != nil || !strings.HasPrefix(digest, "sha256:") {
		t.Fatalf("archive manifest: digest=%s err=%v", digest, err)
	}
	raw, err := obj.Get(ctx, digest)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded["manifest_id"] != "man-ms10-archive" {
		t.Fatalf("archived manifest content mismatch: %s err=%v", string(raw), err)
	}
}

func ms10DSNWithDatabase(t *testing.T, dsn, dbName string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + dbName
	return u.String()
}

func ms10SeedBackupData(t *testing.T, st *store.Store) {
	t.Helper()
	now := time.Now().UnixMilli()
	if res, err := st.AppendEvent("tp-backup", &pb.Event{
		EventId: "evt-backup-1", Source: "alerting", Cursor: 1, EventType: "alert.raised",
		TouchpointId: "tp-backup", DedupKey: "dedup-backup-1", Sensitivity: "S1", TraceId: "trace-backup", OccurredAtMs: now,
	}, now, 60000); err != nil || res.Duplicate {
		t.Fatalf("seed backup event: res=%+v err=%v", res, err)
	}
	if err := st.Update(func(tx *store.Tx) error {
		return tx.Bucket([]byte(store.BKv)).Put([]byte("backup:marker"), []byte("restored"))
	}); err != nil {
		t.Fatalf("seed backup kv: %v", err)
	}
	au := audit.New(st)
	for i := 0; i < 3; i++ {
		if _, err := au.Append(audit.Record{
			EventType: audit.TypeAdmin, DeptID: "it-ops", RequesterID: "operator",
			Principal: &audit.Principal{UserID: "operator", AgentID: "star-core"},
			Decision:  "backup_seed", TraceID: "trace-backup", Detail: fmt.Sprintf("seed-%d", i),
		}); err != nil {
			t.Fatalf("seed audit: %v", err)
		}
	}
	state := orchestration.NewStateStore(st)
	if err := state.CreateTask(&orchestration.TaskState{
		TaskID: "task-backup-1", RunID: "run-1", WorkflowID: "wf-task-backup-1", Status: orchestration.TaskSucceeded,
		TriggerID: "trg-alert", PolicyVersion: "trg-alert@v1", DeptID: "it-ops", Requester: "requester",
		RequesterScope: []string{"alerting.read"}, MaxSensitivity: "S1", IntentSummary: "backup restore drill task",
		Source: "alerting", SourceTouchpoint: "tp-backup", EventID: "evt-backup-1", EventType: "alert.raised",
		TraceID: "trace-backup", CreatedAtMs: now, UpdatedAtMs: now,
	}); err != nil {
		t.Fatalf("seed task: %v", err)
	}
}

func TestMS10BackupRestoreDrillPostgresAndObjects(t *testing.T) {
	if _, err := exec.LookPath("pg_dump"); err != nil {
		t.Skipf("pg_dump unavailable: %v", err)
	}
	if _, err := exec.LookPath("pg_restore"); err != nil {
		t.Skipf("pg_restore unavailable: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	dsn := resetMS10Postgres(t)
	sourceStore, err := pgstore.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open source postgres: %v", err)
	}
	ms10SeedBackupData(t, sourceStore)
	if v, err := audit.New(sourceStore).Verify(); err != nil || !v.Valid {
		t.Fatalf("source audit invalid: %+v err=%v", v, err)
	}
	objDir := t.TempDir()
	sourceObj, err := objectstore.Open(config.ObjectStoreConfig{Driver: "file", Dir: objDir})
	if err != nil {
		t.Fatal(err)
	}
	refs, err := archive.ArchiveSkillPackages(ctx, sourceObj, filepath.Join("..", "demo", "skills"))
	if err != nil || len(refs) == 0 {
		t.Fatalf("archive skills into source object store: %v", err)
	}
	manifestDigest, err := archive.ArchiveManifest(ctx, sourceObj, map[string]any{"manifest_id": "man-backup-drill"})
	if err != nil {
		t.Fatal(err)
	}
	_ = sourceStore.Close()
	backupDir := t.TempDir()
	dumpPath := filepath.Join(backupDir, "postgres.dump")
	size, err := backup.BackupPostgres(ctx, dsn, dumpPath)
	if err != nil || size <= 0 {
		t.Fatalf("pg backup: size=%d err=%v", size, err)
	}
	objCount, digests, err := backup.BackupObjects(ctx, sourceObj, filepath.Join(backupDir, "objects"))
	if err != nil || objCount == 0 {
		t.Fatalf("object backup: count=%d err=%v", objCount, err)
	}
	adminPool, err := pgxpool.New(ctx, ms10DSNWithDatabase(t, dsn, "postgres"))
	if err != nil {
		t.Fatal(err)
	}
	defer adminPool.Close()
	dbName := "agentos_restore_" + strings.ReplaceAll(fmt.Sprint(time.Now().UnixNano()%1_000_000_000), "-", "")
	if _, err := adminPool.Exec(ctx, `DROP DATABASE IF EXISTS `+dbName+` WITH (FORCE)`); err != nil {
		t.Fatalf("drop stale restore db: %v", err)
	}
	if _, err := adminPool.Exec(ctx, `CREATE DATABASE `+dbName); err != nil {
		t.Fatalf("create restore db: %v", err)
	}
	t.Cleanup(func() {
		_, _ = adminPool.Exec(context.Background(), `DROP DATABASE IF EXISTS `+dbName+` WITH (FORCE)`)
	})
	targetDSN := ms10DSNWithDatabase(t, dsn, dbName)
	if err := backup.RestorePostgres(ctx, targetDSN, dumpPath); err != nil {
		t.Fatalf("pg restore: %v", err)
	}
	restoredObjDir := t.TempDir()
	targetObj, err := objectstore.Open(config.ObjectStoreConfig{Driver: "file", Dir: restoredObjDir})
	if err != nil {
		t.Fatal(err)
	}
	restoredCount, err := backup.RestoreObjects(ctx, targetObj, filepath.Join(backupDir, "objects"))
	if err != nil || restoredCount != objCount {
		t.Fatalf("object restore: restored=%d want=%d err=%v", restoredCount, objCount, err)
	}
	restoredList, err := targetObj.List(ctx)
	if err != nil || len(restoredList) != objCount {
		t.Fatalf("restored object list: len=%d want=%d err=%v", len(restoredList), objCount, err)
	}
	for _, d := range append(digests, manifestDigest) {
		if ok, err := targetObj.Exists(ctx, d); err != nil || !ok {
			t.Fatalf("restored object missing digest %s: ok=%v err=%v", d, ok, err)
		}
	}
	restoredStore, err := pgstore.Open(ctx, targetDSN)
	if err != nil {
		t.Fatalf("open restored postgres: %v", err)
	}
	verify, err := audit.New(restoredStore).Verify()
	if err != nil || !verify.Valid || verify.Count != 3 {
		restoredStore.Close()
		t.Fatalf("restored audit invalid: %+v err=%v", verify, err)
	}
	_ = restoredStore.View(func(tx *store.Tx) error {
		if v := tx.Bucket([]byte(store.BKv)).Get([]byte("backup:marker")); string(v) != "restored" {
			t.Fatalf("restored kv marker=%q", string(v))
		}
		return nil
	})
	task, ok, err := orchestration.NewStateStore(restoredStore).GetTask("task-backup-1")
	if err != nil || !ok || task.Status != orchestration.TaskSucceeded {
		restoredStore.Close()
		t.Fatalf("restored task mismatch: ok=%v task=%+v err=%v", ok, task, err)
	}
	_ = restoredStore.Close()
	t.Setenv("AGENTOS_RESTORE_DSN", targetDSN)
	t.Setenv("AGENTOS_TEST_ADMIN_TOKEN", "test-admin-token")
	cfg := baseCoreConfig(t)
	cfg.DataDir = t.TempDir()
	cfg.KeyFile = filepath.Join(cfg.DataDir, "core.key")
	cfg.GRPCListen = freeAddr(t)
	cfg.ControlListen = "127.0.0.1:0"
	cfg.NorthboundListen = ""
	cfg.Storage.Driver = "postgres"
	cfg.Storage.Postgres.DSNEnv = "AGENTOS_RESTORE_DSN"
	cfg.ObjectStore = config.ObjectStoreConfig{Driver: "file", Dir: restoredObjDir}
	cfg.Assets = config.AssetsConfig{ContentRoot: filepath.Join(cfg.DataDir, "assets")}
	cfg.Eval.SetPath = filepath.Join("..", "eval", "sets", "minimal-v1.json")
	cfg.ApplyDefaults()
	cfg.KeyFile = filepath.Join(cfg.DataDir, "core.key")
	restoredApp, err := app.New(cfg, app.Options{TemporalDisabled: true})
	if err != nil {
		t.Fatalf("start app on restored postgres: %v", err)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://" + restoredApp.ControlAddr() + "/healthz")
	if err != nil {
		restoredApp.Stop()
		t.Fatalf("restored app healthz: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		restoredApp.Stop()
		t.Fatalf("restored app healthz status=%d", resp.StatusCode)
	}
	appVerify, err := restoredApp.Audit.Verify()
	if err != nil || !appVerify.Valid || appVerify.Count != 3 {
		restoredApp.Stop()
		t.Fatalf("restored app audit invalid: %+v err=%v", appVerify, err)
	}
	if _, ok, err := restoredApp.State.GetTask("task-backup-1"); err != nil || !ok {
		restoredApp.Stop()
		t.Fatalf("restored app cannot read task: ok=%v err=%v", ok, err)
	}
	restoredApp.Stop()
	t.Logf("backup restore drill passed: dump_bytes=%d objects=%d restored_objects=%d audit_valid=%v audit_count=%d db=%s", size, objCount, restoredCount, appVerify.Valid, appVerify.Count, dbName)
}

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
