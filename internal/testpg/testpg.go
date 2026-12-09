package testpg

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	// EnvDSN points to a PostgreSQL database dedicated to tests.
	EnvDSN = "ARTEX_PG_DSN"
	// EnvAdminDSN points to a PostgreSQL database with CREATEDB privilege for isolated temp databases.
	EnvAdminDSN = "ARTEX_TEST_PG_ADMIN_DSN"
	// EnvRequired forces missing or unreachable PostgreSQL fixtures to fail tests instead of skipping.
	EnvRequired = "ARTEX_TEST_PG_REQUIRED"
)

var validDBIdentRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// IsRequired reports whether CI or scripts/test-pg-local.sh requires PostgreSQL tests to run fail-closed.
func IsRequired() bool {
	v := strings.TrimSpace(os.Getenv(EnvRequired))
	return v == "1" || strings.EqualFold(v, "true")
}

// skipOrFail is the single centralized PostgreSQL fixture gate across the repository.
// When ARTEX_TEST_PG_REQUIRED=1, any missing or unreachable PostgreSQL fixture fails loudly.
func skipOrFail(t testing.TB, format string, args ...any) {
	t.Helper()
	if IsRequired() {
		t.Fatalf("postgres fixture required ("+EnvRequired+"=1): "+format, args...)
	}
	t.Skipf(format, args...)
}

// RawDSN returns the explicitly configured PostgreSQL test DSN without skipping.
func RawDSN() string {
	return strings.TrimSpace(os.Getenv(EnvDSN))
}

// RawAdminDSN returns the explicitly configured admin DSN (falling back to ARTEX_PG_DSN).
func RawAdminDSN() string {
	if v := strings.TrimSpace(os.Getenv(EnvAdminDSN)); v != "" {
		return v
	}
	return RawDSN()
}

// RequireDSN returns a verified reachable PostgreSQL DSN for tests.
// If ARTEX_PG_DSN is empty but ARTEX_TEST_PG_ADMIN_DSN is set, an isolated temporary database is created.
// If neither is configured (or PostgreSQL is unreachable), it fails when ARTEX_TEST_PG_REQUIRED=1 or skips otherwise.
func RequireDSN(t testing.TB) string {
	t.Helper()
	dsn := RawDSN()
	if dsn == "" {
		if strings.TrimSpace(os.Getenv(EnvAdminDSN)) != "" {
			return CreateTempDB(t, "artex_t")
		}
		skipOrFail(t, "no PostgreSQL test fixture configured (%s / %s unset)", EnvDSN, EnvAdminDSN)
	}
	ensureReachable(t, dsn)
	return dsn
}

// RequireAdminDSN returns a verified reachable admin PostgreSQL DSN capable of CREATE/DROP DATABASE.
func RequireAdminDSN(t testing.TB) string {
	t.Helper()
	dsn := RawAdminDSN()
	if dsn == "" {
		skipOrFail(t, "no PostgreSQL admin test fixture configured (%s / %s unset)", EnvAdminDSN, EnvDSN)
	}
	ensureReachable(t, dsn)
	return dsn
}

func ensureReachable(t testing.TB, dsn string) {
	t.Helper()
	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		skipOrFail(t, "open postgres fixture failed: %v", err)
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.PingContext(ctx); err != nil {
		skipOrFail(t, "postgres fixture unreachable: %v", err)
	}
}

// OpenSQL opens and pings a *sql.DB connection against dsn and registers t.Cleanup to close it.
func OpenSQL(t testing.TB, dsn string) *sql.DB {
	t.Helper()
	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open sql connection: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.PingContext(ctx); err != nil {
		_ = conn.Close()
		skipOrFail(t, "postgres connection unreachable: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// CreateTempDB provisions a freshly created isolated PostgreSQL database using RequireAdminDSN(t),
// returns a DSN pointing to it, and registers t.Cleanup to terminate connections and drop it.
func CreateTempDB(t testing.TB, prefix string) string {
	t.Helper()
	adminDSN := RequireAdminDSN(t)
	dbName := randomDBName(prefix)
	if !validDBIdentRE.MatchString(dbName) {
		t.Fatalf("invalid generated test database identifier %q", dbName)
	}
	targetDSN, err := ReplaceDBName(adminDSN, dbName)
	if err != nil {
		t.Fatalf("rewrite admin DSN for temp database %q: %v", dbName, err)
	}

	adminConn, err := sql.Open("pgx", adminDSN)
	if err != nil {
		t.Fatalf("open admin postgres connection: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := adminConn.ExecContext(ctx, `CREATE DATABASE `+dbName); err != nil {
		_ = adminConn.Close()
		t.Fatalf("create isolated test database %q: %v", dbName, err)
	}
	_ = adminConn.Close()

	t.Cleanup(func() {
		dropConn, err := sql.Open("pgx", adminDSN)
		if err != nil {
			return
		}
		defer func() { _ = dropConn.Close() }()
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer dropCancel()
		_, _ = dropConn.ExecContext(
			dropCtx,
			`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`,
			dbName,
		)
		_, _ = dropConn.ExecContext(dropCtx, `DROP DATABASE IF EXISTS `+dbName)
	})

	return targetDSN
}

// RunMain acquires a PostgreSQL advisory lock when ARTEX_PG_DSN is explicitly set and reachable,
// serializing cross-package test suites sharing the same database without probing user config files.
func RunMain(m *testing.M, lockKey int64) int {
	dsn := RawDSN()
	if dsn == "" {
		return m.Run()
	}
	conn, err := sql.Open("pgx", dsn)
	if err != nil {
		return m.Run()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err = conn.PingContext(ctx)
	cancel()
	if err != nil {
		_ = conn.Close()
		return m.Run()
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Exec(`SELECT pg_advisory_lock($1)`, lockKey); err != nil {
		return m.Run()
	}
	defer func() { _, _ = conn.Exec(`SELECT pg_advisory_unlock($1)`, lockKey) }()
	return m.Run()
}

// ReplaceDBName rewrites the database name in a postgres:// URL or libpq keyword/value DSN.
func ReplaceDBName(rawDSN, dbName string) (string, error) {
	if !validDBIdentRE.MatchString(dbName) {
		return "", fmt.Errorf("invalid database identifier %q", dbName)
	}
	trimmed := strings.TrimSpace(rawDSN)
	if trimmed == "" {
		return "", errors.New("empty DSN")
	}
	if strings.HasPrefix(trimmed, "postgres://") || strings.HasPrefix(trimmed, "postgresql://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return "", err
		}
		u.Path = "/" + dbName
		return u.String(), nil
	}
	fields := strings.Fields(trimmed)
	replaced := false
	for i, f := range fields {
		if strings.HasPrefix(f, "dbname=") {
			fields[i] = "dbname=" + dbName
			replaced = true
			break
		}
	}
	if !replaced {
		fields = append(fields, "dbname="+dbName)
	}
	return strings.Join(fields, " "), nil
}

func randomDBName(prefix string) string {
	clean := strings.ToLower(strings.TrimSpace(prefix))
	var b strings.Builder
	for _, r := range clean {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	base := strings.Trim(b.String(), "_")
	if base == "" || base[0] < 'a' || base[0] > 'z' {
		base = "artex_t"
	}
	if len(base) > 40 {
		base = base[:40]
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return fmt.Sprintf("%s_%d", base, time.Now().UnixNano())
	}
	return base + "_" + hex.EncodeToString(rnd[:])
}
