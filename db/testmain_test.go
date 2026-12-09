package db

import (
	"os"
	"testing"

	"github.com/Autumn-27/artex/internal/testpg"
)

func TestMain(m *testing.M) {
	os.Exit(testpg.RunMain(m, TestSuiteAdvisoryLockKey))
}

func openTestDB(t *testing.T) *DB {
	t.Helper()
	return openTestDBAt(t, testpg.RequireDSN(t))
}

func openIsolatedTestDB(t *testing.T, prefix string) (*DB, string) {
	t.Helper()
	dsn := testpg.CreateTempDB(t, prefix)
	return openTestDBAt(t, dsn), dsn
}

func openTestDBAt(t *testing.T, dsn string) *DB {
	t.Helper()
	d, err := Open(dsn)
	if err != nil {
		t.Fatalf("open PostgreSQL test database: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}
