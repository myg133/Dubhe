package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentos/core/audit"
	"agentos/core/backup"
	"agentos/core/config"
	"agentos/core/objectstore"
	"agentos/core/store"
	pgstore "agentos/core/store/postgres"
)

func loadConfig(path string) (*config.Config, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return nil, err
	}
	cfg.KeyFile = strings.TrimSpace(cfg.KeyFile)
	return cfg, nil
}

func openDSN(ctx context.Context, cfg *config.Config) (string, *store.Store, error) {
	envName := cfg.Storage.Postgres.DSNEnv
	dsn := strings.TrimSpace(os.Getenv(envName))
	if dsn == "" {
		return "", nil, fmt.Errorf("environment variable %s is not set", envName)
	}
	st, err := pgstore.Open(ctx, dsn)
	if err != nil {
		return "", nil, err
	}
	return dsn, st, nil
}

func emit(v any, out string) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(raw))
	if strings.TrimSpace(out) != "" {
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		return os.WriteFile(out, raw, 0o644)
	}
	return nil
}

func runBackup(args []string) int {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	configPath := fs.String("config", "", "core config JSON (object_store and postgres dsn env)")
	dir := fs.String("backup-dir", "", "backup output directory")
	out := fs.String("report", "", "write JSON report to path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *configPath == "" || *dir == "" {
		fmt.Fprintln(os.Stderr, "backup: -config and -backup-dir are required")
		return 2
	}
	cfg, err := loadConfig(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "backup:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	dsn, st, err := openDSN(ctx, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "backup:", err)
		return 1
	}
	defer st.Close()
	verify, err := audit.New(st).Verify()
	if err != nil || !verify.Valid {
		fmt.Fprintln(os.Stderr, "backup: source audit chain invalid")
		return 1
	}
	obj, err := objectstore.Open(cfg.ObjectStore)
	if err != nil {
		fmt.Fprintln(os.Stderr, "backup:", err)
		return 1
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "backup:", err)
		return 1
	}
	dumpPath := filepath.Join(*dir, "postgres.dump")
	size, err := backup.BackupPostgres(ctx, dsn, dumpPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "backup:", err)
		return 1
	}
	count, digests, err := backup.BackupObjects(ctx, obj, filepath.Join(*dir, "objects"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "backup:", err)
		return 1
	}
	rep := backup.Report{
		OK: true, BackupDir: *dir, PGDumpFile: dumpPath, PGDumpBytes: size,
		ObjectCount: count, ObjectDigests: digests, AuditCount: verify.Count,
	}
	if err := emit(rep, *out); err != nil {
		fmt.Fprintln(os.Stderr, "backup report:", err)
		return 1
	}
	return 0
}

func runRestore(args []string) int {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	configPath := fs.String("config", "", "target core config JSON")
	dir := fs.String("backup-dir", "", "backup input directory")
	out := fs.String("report", "", "write JSON report to path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *configPath == "" || *dir == "" {
		fmt.Fprintln(os.Stderr, "restore: -config and -backup-dir are required")
		return 2
	}
	cfg, err := loadConfig(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "restore:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	dsn, _, err := openDSN(ctx, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "restore:", err)
		return 1
	}
	dumpPath := filepath.Join(*dir, "postgres.dump")
	if err := backup.RestorePostgres(ctx, dsn, dumpPath); err != nil {
		fmt.Fprintln(os.Stderr, "restore:", err)
		return 1
	}
	obj, err := objectstore.Open(cfg.ObjectStore)
	if err != nil {
		fmt.Fprintln(os.Stderr, "restore:", err)
		return 1
	}
	restored, err := backup.RestoreObjects(ctx, obj, filepath.Join(*dir, "objects"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "restore:", err)
		return 1
	}
	st, err := pgstore.Open(ctx, dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "restore verify:", err)
		return 1
	}
	defer st.Close()
	verify, err := audit.New(st).Verify()
	if err != nil || !verify.Valid {
		fmt.Fprintln(os.Stderr, "restore: restored audit chain invalid")
		return 1
	}
	rep := backup.Report{
		OK: true, BackupDir: *dir, PGDumpFile: dumpPath,
		Restored: restored, AuditValid: verify.Valid, AuditCount: verify.Count,
	}
	if err := emit(rep, *out); err != nil {
		fmt.Fprintln(os.Stderr, "restore report:", err)
		return 1
	}
	return 0
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: agentos-backup <backup|restore> [flags]")
		os.Exit(2)
	}
	var code int
	switch os.Args[1] {
	case "backup":
		code = runBackup(os.Args[2:])
	case "restore":
		code = runRestore(os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, "unknown subcommand:", os.Args[1])
		code = 2
	}
	os.Exit(code)
}
