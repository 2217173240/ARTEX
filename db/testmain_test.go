package db

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestMain acquires TestSuiteAdvisoryLockKey for the entire db test suite.
// Packages agent and server hold the same lock, so parallel `go test ./...`
// runs serialize across packages on the shared dev DB and avoid cross-package
// cleanup races.
func TestMain(m *testing.M) {
	// Only acquire the suite lock when an explicit isolated PG fixture is configured;
	// running focused unit tests must not resolve or probe the application's config.
	if strings.TrimSpace(os.Getenv("ARTEX_PG_DSN")) == "" {
		os.Exit(m.Run())
	}
	dsn, _, err := DSN()
	if err != nil {
		// No DB configured — tests that need PG will skip themselves.
		os.Exit(m.Run())
	}
	conn, err := sql.Open("pgx", dsn)
	if err != nil || conn.Ping() != nil {
		os.Exit(m.Run())
	}
	defer conn.Close()
	if _, err := conn.Exec(`SELECT pg_advisory_lock($1)`, TestSuiteAdvisoryLockKey); err != nil {
		os.Exit(m.Run())
	}
	defer func() { _, _ = conn.Exec(`SELECT pg_advisory_unlock($1)`, TestSuiteAdvisoryLockKey) }()
	os.Exit(m.Run())
}
