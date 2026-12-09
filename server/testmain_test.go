package server

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestMain acquires a PostgreSQL advisory lock (7337741002) for the entire
// server test suite so cross-package DELETE cleanup races with db/agent
// packages are avoided when running `go test ./...`.
func TestMain(m *testing.M) {
	// Only acquire the suite lock for an explicit isolated fixture; starting
	// focused unit tests must not resolve or probe the application's config.
	if strings.TrimSpace(os.Getenv("ARTEX_PG_DSN")) == "" {
		os.Exit(m.Run())
	}
	dsn, _, err := db.DSN()
	if err != nil {
		os.Exit(m.Run())
	}
	conn, err := sql.Open("pgx", dsn)
	if err != nil || conn.Ping() != nil {
		os.Exit(m.Run())
	}
	defer conn.Close()
	if _, err := conn.Exec(`SELECT pg_advisory_lock($1)`, db.TestSuiteAdvisoryLockKey); err != nil {
		os.Exit(m.Run())
	}
	defer func() { _, _ = conn.Exec(`SELECT pg_advisory_unlock($1)`, db.TestSuiteAdvisoryLockKey) }()
	os.Exit(m.Run())
}
