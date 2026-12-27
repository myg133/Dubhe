package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"agentos/core/audit"
	"agentos/core/migrate"
	"agentos/core/store"
	pgstore "agentos/core/store/postgres"
)

type verifyReport struct {
	OK          bool              `json:"ok"`
	SourceHash  string            `json:"source_hash"`
	TargetHash  string            `json:"target_hash"`
	SourceRows  int               `json:"source_rows"`
	TargetRows  int               `json:"target_rows"`
	Counts      map[string]int    `json:"counts"`
	Digests     map[string]string `json:"digests"`
	AuditSource bool              `json:"audit_source_valid"`
	AuditTarget bool              `json:"audit_target_valid"`
	AuditCount  int               `json:"audit_count"`
	PKTables    map[string]int    `json:"pg_tables"`
	AckedEqual  bool              `json:"acked_equal"`
	ConsumerEq  bool              `json:"consumer_equal"`
	Diffs       []string          `json:"diffs,omitempty"`
}

func emit(v any, out string) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(raw))
	if strings.TrimSpace(out) != "" {
		return migrate.WriteReport(out, v)
	}
	return nil
}

func openPG(ctx context.Context, envName string) (*store.Store, error) {
	envName = strings.TrimSpace(envName)
	if envName == "" {
		envName = "AGENTOS_POSTGRES_DSN"
	}
	dsn := strings.TrimSpace(os.Getenv(envName))
	if dsn == "" {
		return nil, fmt.Errorf("environment variable %s is not set", envName)
	}
	return pgstore.Open(ctx, dsn)
}

func runMigrate(args []string) int {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	source := fs.String("source", "", "bbolt snapshot path")
	dsnEnv := fs.String("dsn-env", "AGENTOS_POSTGRES_DSN", "environment variable holding the PostgreSQL DSN")
	out := fs.String("out", "", "write JSON report to path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *source == "" {
		fmt.Fprintln(os.Stderr, "migrate: -source is required")
		return 2
	}
	src, err := store.OpenReadOnly(*source)
	if err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		return 1
	}
	defer src.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	dst, err := openPG(ctx, *dsnEnv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		return 1
	}
	defer dst.Close()
	rep, err := migrate.Migrate(ctx, src, dst)
	if err != nil && len(rep.Diffs) == 0 {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		return 1
	}
	if eerr := emit(rep, *out); eerr != nil {
		fmt.Fprintln(os.Stderr, "migrate write report:", eerr)
		return 1
	}
	if err != nil || !rep.OK {
		return 1
	}
	return 0
}

func runVerify(args []string) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	source := fs.String("source", "", "bbolt snapshot path")
	dsnEnv := fs.String("dsn-env", "AGENTOS_POSTGRES_DSN", "environment variable holding the PostgreSQL DSN")
	out := fs.String("out", "", "write JSON report to path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *source == "" {
		fmt.Fprintln(os.Stderr, "verify: -source is required")
		return 2
	}
	src, err := store.OpenReadOnly(*source)
	if err != nil {
		fmt.Fprintln(os.Stderr, "verify:", err)
		return 1
	}
	defer src.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dst, err := openPG(ctx, *dsnEnv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "verify:", err)
		return 1
	}
	defer dst.Close()
	srcSnap, err := migrate.Dump(src)
	if err != nil {
		fmt.Fprintln(os.Stderr, "verify dump source:", err)
		return 1
	}
	dstSnap, err := migrate.Dump(dst)
	if err != nil {
		fmt.Fprintln(os.Stderr, "verify dump target:", err)
		return 1
	}
	srcSum := migrate.Summarize(srcSnap)
	dstSum := migrate.Summarize(dstSnap)
	diffs := migrate.Diff(srcSnap, dstSnap)
	srcAud := audit.New(src)
	dstAud := audit.New(dst)
	sv, serr := srcAud.Verify()
	dv, derr := dstAud.Verify()
	rep := verifyReport{
		SourceHash: srcSum.BoltHash, TargetHash: dstSum.BoltHash,
		SourceRows: srcSum.Rows, TargetRows: dstSum.Rows,
		Counts: srcSum.Counts, Digests: srcSum.Digests,
		AuditSource: serr == nil && sv.Valid, AuditTarget: derr == nil && dv.Valid, AuditCount: dv.Count,
		Diffs: diffs,
	}
	tables, ackedEq, consEq, pgErr := migrate.VerifyPostgres(ctx, dst, srcSnap)
	rep.PKTables = tables
	rep.AckedEqual = ackedEq
	rep.ConsumerEq = consEq
	if pgErr != nil {
		rep.Diffs = append(rep.Diffs, pgErr.Error())
	}
	rep.OK = len(rep.Diffs) == 0 && rep.AuditSource && rep.AuditTarget && rep.AckedEqual && rep.ConsumerEq && pgErr == nil
	if eerr := emit(rep, *out); eerr != nil {
		fmt.Fprintln(os.Stderr, "verify write report:", eerr)
		return 1
	}
	if !rep.OK {
		return 1
	}
	return 0
}

func runShadow(args []string) int {
	fs := flag.NewFlagSet("shadow", flag.ContinueOnError)
	source := fs.String("source", "", "bbolt snapshot path")
	dsnEnv := fs.String("dsn-env", "AGENTOS_POSTGRES_DSN", "environment variable holding the PostgreSQL DSN")
	out := fs.String("out", "", "write JSON report to path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *source == "" {
		fmt.Fprintln(os.Stderr, "shadow: -source is required")
		return 2
	}
	src, err := store.OpenReadOnly(*source)
	if err != nil {
		fmt.Fprintln(os.Stderr, "shadow:", err)
		return 1
	}
	defer src.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dst, err := openPG(ctx, *dsnEnv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "shadow:", err)
		return 1
	}
	defer dst.Close()
	srcSum, dstSum, diffs, err := migrate.ShadowCompare(src, dst)
	if err != nil {
		fmt.Fprintln(os.Stderr, "shadow:", err)
		return 1
	}
	rep := map[string]any{
		"ok": len(diffs) == 0, "source_hash": srcSum.BoltHash, "target_hash": dstSum.BoltHash,
		"source_counts": srcSum.Counts, "target_counts": dstSum.Counts, "diffs": diffs,
	}
	if eerr := emit(rep, *out); eerr != nil {
		fmt.Fprintln(os.Stderr, "shadow write report:", eerr)
		return 1
	}
	if len(diffs) > 0 {
		return 1
	}
	return 0
}

func runSnapshot(args []string) int {
	fs := flag.NewFlagSet("snapshot", flag.ContinueOnError)
	source := fs.String("source", "", "bbolt core.db path")
	outPath := fs.String("out", "", "snapshot output path")
	report := fs.String("report", "", "write JSON report to path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *source == "" || *outPath == "" {
		fmt.Fprintln(os.Stderr, "snapshot: -source and -out are required")
		return 2
	}
	if err := migrate.SnapshotFile(*source, *outPath); err != nil {
		fmt.Fprintln(os.Stderr, "snapshot:", err)
		return 1
	}
	st, err := store.OpenReadOnly(*outPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "snapshot verify:", err)
		return 1
	}
	defer st.Close()
	snap, err := migrate.Dump(st)
	if err != nil {
		fmt.Fprintln(os.Stderr, "snapshot dump:", err)
		return 1
	}
	verify, err := audit.New(st).Verify()
	if err != nil || !verify.Valid {
		fmt.Fprintln(os.Stderr, "snapshot audit chain invalid")
		return 1
	}
	sum := migrate.Summarize(snap)
	rep := map[string]any{"ok": true, "snapshot": *outPath, "rows": sum.Rows, "bolt_hash": sum.BoltHash, "audit_valid": verify.Valid, "audit_count": verify.Count, "counts": sum.Counts}
	if err := emit(rep, *report); err != nil {
		fmt.Fprintln(os.Stderr, "snapshot report:", err)
		return 1
	}
	return 0
}

func runRollback(args []string) int {
	fs := flag.NewFlagSet("rollback", flag.ContinueOnError)
	snapshot := fs.String("snapshot", "", "bbolt snapshot path")
	target := fs.String("target", "", "target core.db path to restore")
	out := fs.String("out", "", "write JSON report to path")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *snapshot == "" || *target == "" {
		fmt.Fprintln(os.Stderr, "rollback: -snapshot and -target are required")
		return 2
	}
	sum, err := migrate.RollbackSnapshot(*snapshot, *target)
	if err != nil {
		fmt.Fprintln(os.Stderr, "rollback:", err)
		return 1
	}
	rep := map[string]any{"ok": true, "snapshot": *snapshot, "target": *target, "rows": sum.Rows, "bolt_hash": sum.BoltHash, "audit_valid": true, "counts": sum.Counts}
	if err := emit(rep, *out); err != nil {
		fmt.Fprintln(os.Stderr, "rollback report:", err)
		return 1
	}
	return 0
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: agentos-migrate <snapshot|migrate|verify|shadow|rollback> [flags]")
		os.Exit(2)
	}
	var code int
	switch os.Args[1] {
	case "snapshot":
		code = runSnapshot(os.Args[2:])
	case "migrate":
		code = runMigrate(os.Args[2:])
	case "verify":
		code = runVerify(os.Args[2:])
	case "shadow":
		code = runShadow(os.Args[2:])
	case "rollback":
		code = runRollback(os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, "unknown subcommand:", os.Args[1])
		code = 2
	}
	os.Exit(code)
}
