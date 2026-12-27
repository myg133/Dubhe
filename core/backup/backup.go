package backup

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"agentos/core/objectstore"
	"agentos/shared/sign"
)

type Report struct {
	OK            bool     `json:"ok"`
	BackupDir     string   `json:"backup_dir"`
	PGDumpFile    string   `json:"pg_dump_file"`
	PGDumpBytes   int64    `json:"pg_dump_bytes"`
	ObjectCount   int      `json:"object_count"`
	ObjectDigests []string `json:"object_digests"`
	Restored      int      `json:"restored_objects,omitempty"`
	AuditValid    bool     `json:"audit_valid,omitempty"`
	AuditCount    int      `json:"audit_count,omitempty"`
}

func dsnSSLMode(dsn string) string {
	trimmed := strings.TrimSpace(dsn)
	if strings.HasPrefix(trimmed, "postgres://") || strings.HasPrefix(trimmed, "postgresql://") {
		if u, err := url.Parse(trimmed); err == nil {
			if m := strings.TrimSpace(u.Query().Get("sslmode")); m != "" {
				return m
			}
		}
		return "prefer"
	}
	for _, field := range strings.Fields(trimmed) {
		if strings.HasPrefix(field, "sslmode=") {
			m := strings.Trim(strings.TrimPrefix(field, "sslmode="), "'\"")
			if m != "" {
				return m
			}
		}
	}
	return "prefer"
}

func pgEnv(dsn string) ([]string, string, error) {
	cfg, err := pgconn.ParseConfig(strings.TrimSpace(dsn))
	if err != nil {
		return nil, "", fmt.Errorf("backup: parse postgres dsn: %w", err)
	}
	env := append([]string(nil), os.Environ()...)
	if cfg.Host != "" {
		env = append(env, "PGHOST="+cfg.Host)
	}
	if cfg.Port != 0 {
		env = append(env, "PGPORT="+strconv.Itoa(int(cfg.Port)))
	}
	if cfg.User != "" {
		env = append(env, "PGUSER="+cfg.User)
	}
	if cfg.Password != "" {
		env = append(env, "PGPASSWORD="+cfg.Password)
	}
	db := cfg.Database
	if db == "" {
		db = "postgres"
	}
	env = append(env, "PGDATABASE="+db)
	env = append(env, "PGSSLMODE="+dsnSSLMode(dsn))
	return env, db, nil
}

func BackupPostgres(ctx context.Context, dsn, dumpPath string) (int64, error) {
	bin, err := exec.LookPath("pg_dump")
	if err != nil {
		return 0, fmt.Errorf("backup: pg_dump not found: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(dumpPath), 0o755); err != nil {
		return 0, err
	}
	env, _, err := pgEnv(dsn)
	if err != nil {
		return 0, err
	}
	f, err := os.OpenFile(dumpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	cmd := exec.CommandContext(ctx, bin, "--format=custom", "--no-owner", "--no-privileges", "--file", dumpPath)
	cmd.Env = env
	raw, err := cmd.CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("backup: pg_dump: %w: %s", err, strings.TrimSpace(string(raw)))
	}
	if err := os.Chmod(dumpPath, 0o600); err != nil {
		return 0, err
	}
	st, err := os.Stat(dumpPath)
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

func RestorePostgres(ctx context.Context, dsn, dumpPath string) error {
	bin, err := exec.LookPath("pg_restore")
	if err != nil {
		return fmt.Errorf("backup: pg_restore not found: %w", err)
	}
	env, db, err := pgEnv(dsn)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, "--clean", "--if-exists", "--no-owner", "--no-privileges", "-d", db, dumpPath)
	cmd.Env = env
	raw, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("backup: pg_restore: %w: %s", err, strings.TrimSpace(string(raw)))
	}
	return nil
}

func BackupObjects(ctx context.Context, st objectstore.Store, dir string) (int, []string, error) {
	if st == nil {
		return 0, nil, fmt.Errorf("backup: object store is nil")
	}
	digests, err := st.List(ctx)
	if err != nil {
		return 0, nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "sha256"), 0o755); err != nil {
		return 0, nil, err
	}
	for _, d := range digests {
		h, err := digestHex(d)
		if err != nil {
			return 0, nil, err
		}
		raw, err := st.Get(ctx, d)
		if err != nil {
			return 0, nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, "sha256", h), raw, 0o600); err != nil {
			return 0, nil, err
		}
	}
	return len(digests), digests, nil
}

func RestoreObjects(ctx context.Context, st objectstore.Store, dir string) (int, error) {
	if st == nil {
		return 0, fmt.Errorf("backup: object store is nil")
	}
	entries, err := os.ReadDir(filepath.Join(dir, "sha256"))
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	count := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		digest := "sha256:" + e.Name()
		if _, err := digestHex(digest); err != nil {
			return count, fmt.Errorf("backup: object file %s: %w", e.Name(), err)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "sha256", e.Name()))
		if err != nil {
			return count, err
		}
		if sign.DigestBytes(raw) != digest {
			return count, fmt.Errorf("backup: object %s digest mismatch", e.Name())
		}
		if _, err := st.Put(ctx, raw); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

func digestHex(digest string) (string, error) {
	d := strings.TrimSpace(digest)
	if !strings.HasPrefix(d, "sha256:") || len(d) != 71 {
		return "", fmt.Errorf("backup: invalid digest %q", digest)
	}
	return strings.TrimPrefix(d, "sha256:"), nil
}
