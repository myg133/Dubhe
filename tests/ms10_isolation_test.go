package tests

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func ms10BasePGDSN() string {
	if dsn := os.Getenv("AGENTOS_TEST_POSTGRES_DSN"); dsn != "" {
		return dsn
	}
	return "postgres://postgres@127.0.0.1:5432/agentos_test?sslmode=disable"
}

func ms10DSNWithDBName(base, dbName string) (string, error) {
	trimmed := strings.TrimSpace(base)
	if strings.HasPrefix(trimmed, "postgres://") || strings.HasPrefix(trimmed, "postgresql://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return "", err
		}
		u.Path = "/" + dbName
		return u.String(), nil
	}
	fields := strings.Fields(trimmed)
	out := make([]string, 0, len(fields)+1)
	replaced := false
	for _, field := range fields {
		if strings.HasPrefix(field, "dbname=") {
			out = append(out, "dbname="+dbName)
			replaced = true
		} else {
			out = append(out, field)
		}
	}
	if !replaced {
		out = append(out, "dbname="+dbName)
	}
	return strings.Join(out, " "), nil
}

func ms10RandHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func TestMain(m *testing.M) {
	base := ms10BasePGDSN()
	adminDSN, dsnErr := ms10DSNWithDBName(base, "postgres")
	var createdDB string
	if dsnErr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		admin, err := pgxpool.New(ctx, adminDSN)
		if err == nil {
			err = admin.Ping(ctx)
		}
		if err == nil {
			name := fmt.Sprintf("agentos_test_%d_%s", os.Getpid(), ms10RandHex(4))
			if _, execErr := admin.Exec(ctx, `CREATE DATABASE `+name); execErr == nil {
				if testDSN, derr := ms10DSNWithDBName(base, name); derr == nil {
					_ = os.Setenv("AGENTOS_TEST_POSTGRES_DSN", testDSN)
					createdDB = name
				}
			}
		}
		if admin != nil {
			admin.Close()
		}
		cancel()
	}
	code := m.Run()
	if createdDB != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		admin, err := pgxpool.New(ctx, adminDSN)
		if err == nil {
			_, _ = admin.Exec(ctx, `DROP DATABASE IF EXISTS `+createdDB+` WITH (FORCE)`)
			admin.Close()
		}
		cancel()
	}
	os.Exit(code)
}
