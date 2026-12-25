package db

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestStartupConnectTimeoutDefaultAndOverride(t *testing.T) {
	t.Setenv(startupConnectTimeoutEnv, "")
	if got := StartupConnectTimeout(); got != DefaultStartupConnectTimeout {
		t.Fatalf("default = %v, want %v", got, DefaultStartupConnectTimeout)
	}
	for raw, want := range map[string]time.Duration{
		"30s":                      30 * time.Second,
		"2m":                       2 * time.Minute,
		"5":                        5 * time.Second,
		"1500ms":                   1500 * time.Millisecond,
		"0":                        DefaultStartupConnectTimeout,
		"-3s":                      DefaultStartupConnectTimeout,
		"soon":                     DefaultStartupConnectTimeout,
		"0.1":                      DefaultStartupConnectTimeout,
		"  ":                       DefaultStartupConnectTimeout,
		"9223372037":               DefaultStartupConnectTimeout,
		"2562047h47m16.854775807s": DefaultStartupConnectTimeout,
		"100000h":                  DefaultStartupConnectTimeout,
	} {
		t.Run(raw, func(t *testing.T) {
			t.Setenv(startupConnectTimeoutEnv, raw)
			if got := StartupConnectTimeout(); got != want {
				t.Fatalf("%q = %v, want %v", raw, got, want)
			}
		})
	}
	t.Setenv(startupConnectTimeoutEnv, "24h")
	if got := StartupConnectTimeout(); got != maxStartupConnectTimeout {
		t.Fatalf("24h = %v, want %v", got, maxStartupConnectTimeout)
	}
}

type pgxConnIdentity struct {
	Host, Database, User, Password, ApplicationName string
	Port                                            uint16
}

func assertPGXIdentity(t *testing.T, dsn string, want pgxConnIdentity) {
	t.Helper()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("pgx.ParseConfig(%q): %v", dsn, err)
	}
	got := pgxConnIdentity{
		Host:            cfg.Host,
		Port:            cfg.Port,
		Database:        cfg.Database,
		User:            cfg.User,
		Password:        cfg.Password,
		ApplicationName: cfg.RuntimeParams["application_name"],
	}
	if got != want {
		t.Fatalf("pgx parsed %q as %+v, want %+v", dsn, got, want)
	}
}

func clearPGXEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"PGCONNECT_TIMEOUT", "PGSERVICE", "PGSERVICEFILE", "PGPASSWORD", "PGAPPNAME",
	} {
		t.Setenv(name, "")
	}
}

func assertConnectTimeout(t *testing.T, dsn string, want time.Duration) {
	t.Helper()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("pgx.ParseConfig(%q): %v", dsn, err)
	}
	if cfg.ConnectTimeout != want {
		t.Fatalf("pgx parsed %q with connect_timeout %v, want %v", dsn, cfg.ConnectTimeout, want)
	}
}

func TestWithConnectTimeout(t *testing.T) {
	clearPGXEnv(t)
	const dsn = "postgres://artex:pw@db.example:5432/artex?sslmode=disable"
	got := withConnectTimeout(dsn, 30*time.Second)
	if want := dsn + "&connect_timeout=30"; got != want {
		t.Fatalf("withConnectTimeout = %q, want %q", got, want)
	}
	base := pgxConnIdentity{Host: "db.example", Port: 5432, Database: "artex", User: "artex", Password: "pw"}
	assertPGXIdentity(t, got, base)
	assertConnectTimeout(t, got, 30*time.Second)

	const bare = "postgres://artex:pw@db.example:5432/artex"
	if got, want := withConnectTimeout(bare, time.Minute), bare+"?connect_timeout=60"; got != want {
		t.Fatalf("withConnectTimeout(%q) = %q, want %q", bare, got, want)
	}

	for _, tc := range []struct {
		dsn  string
		want pgxConnIdentity
	}{
		{"postgres://artex:pw@db.example:5432/artex?password=p%20w&sslmode=disable&ssl=true", pgxConnIdentity{Host: "db.example", Port: 5432, Database: "artex", User: "artex", Password: "p w"}},
		{"postgres://artex:pw@db.example:5432/artex?password=a;b&sslmode=disable", pgxConnIdentity{Host: "db.example", Port: 5432, Database: "artex", User: "artex", Password: "a;b"}},
		{"postgres://artex:pw@db.example:5432/artex?sslmode=disable&ssl=true", base},
	} {
		got := withConnectTimeout(tc.dsn, time.Minute)
		if want := tc.dsn + "&connect_timeout=60"; got != want {
			t.Fatalf("withConnectTimeout(%q) = %q, want %q", tc.dsn, got, want)
		}
		assertPGXIdentity(t, got, tc.want)
	}

	for _, tc := range []struct {
		dsn  string
		want pgxConnIdentity
	}{
		{"postgres://u:a#b@h/db", pgxConnIdentity{Host: "h", Port: 5432, Database: "db", User: "u", Password: "a#b"}},
		{"postgres://u:a?b@h/db", pgxConnIdentity{Host: "h", Port: 5432, Database: "db", User: "u", Password: "a?b"}},
		{"postgres://u:p@h/db?application_name=a#b", pgxConnIdentity{Host: "h", Port: 5432, Database: "db", User: "u", Password: "p", ApplicationName: "a#b"}},
		{"postgres://u:p@h/db#frag", pgxConnIdentity{Host: "h", Port: 5432, Database: "db#frag", User: "u", Password: "p"}},
	} {
		got := withConnectTimeout(tc.dsn, time.Minute)
		assertPGXIdentity(t, got, tc.want)
		assertConnectTimeout(t, got, time.Minute)
	}

	const trailing = "postgres://u:p@h/db?x=1&"
	if got, want := withConnectTimeout(trailing, time.Minute), "postgres://u:p@h/db?x=1&connect_timeout=60"; got != want {
		t.Fatalf("trailing separator = %q, want %q", got, want)
	}
	assertPGXIdentity(t, withConnectTimeout(trailing, time.Minute), pgxConnIdentity{Host: "h", Port: 5432, Database: "db", User: "u", Password: "p"})

	for _, raw := range []string{
		"sslmode=disable&connect_timeout=2",
		"sslmode=disable&connect%5Ftimeout=2",
		"sslmode=disable&connect_timeout=",
	} {
		d := "postgres://artex:pw@db.example:5432/artex?" + raw
		if got := withConnectTimeout(d, time.Minute); got != d {
			t.Fatalf("existing connect_timeout in %q rewritten: %s", raw, got)
		}
	}
	t.Setenv("PGCONNECT_TIMEOUT", "7")
	if d := "postgres://artex:pw@db.example:5432/artex"; withConnectTimeout(d, time.Minute) != d {
		t.Fatalf("PGCONNECT_TIMEOUT=7 overridden")
	}
	t.Setenv("PGCONNECT_TIMEOUT", "0")
	if d := "postgres://artex:pw@db.example:5432/artex"; withConnectTimeout(d, time.Minute) != d {
		t.Fatalf("PGCONNECT_TIMEOUT=0 overridden")
	}
	t.Setenv("PGCONNECT_TIMEOUT", "")
	const zero = "postgres://artex:pw@db.example:5432/artex?connect_timeout=0"
	if got := withConnectTimeout(zero, time.Minute); got != zero {
		t.Fatalf("explicit connect_timeout=0 rewritten: %q", got)
	}
	assertConnectTimeout(t, zero, 0)

	const multi = "postgres://artex:pw@h1:5432,h2:5432/artex?sslmode=disable"
	if got, want := withConnectTimeout(multi, time.Minute), multi+"&connect_timeout=60"; got != want {
		t.Fatalf("multi-host = %q, want %q", got, want)
	}
	assertPGXIdentity(t, withConnectTimeout(multi, time.Minute), pgxConnIdentity{Host: "h1", Port: 5432, Database: "artex", User: "artex", Password: "pw"})

	if got, want := withConnectTimeout(dsn, 300*time.Millisecond), dsn+"&connect_timeout=1"; got != want {
		t.Fatalf("sub-second = %q, want %q", got, want)
	}
	if got := withConnectTimeout("", time.Minute); got != "" {
		t.Fatalf("withConnectTimeout(\"\") = %q, want unchanged", got)
	}
	if got := withConnectTimeout(dsn, 0); got != dsn {
		t.Fatalf("zero timeout changed the DSN: %s", got)
	}
	if got := withConnectTimeout(dsn, time.Duration(math.MaxInt64)); got != dsn {
		t.Fatalf("max timeout changed the DSN: %s", got)
	}
}

func TestWithConnectTimeoutKeywordValue(t *testing.T) {
	clearPGXEnv(t)
	const kv = "host=db.example port=5432 dbname=artex user=artex"
	base := pgxConnIdentity{Host: "db.example", Port: 5432, Database: "artex", User: "artex"}

	got := withConnectTimeout(kv, time.Minute)
	if want := "connect_timeout=60 " + kv; got != want {
		t.Fatalf("keyword/value = %q, want %q", got, want)
	}
	assertPGXIdentity(t, got, base)
	assertConnectTimeout(t, got, time.Minute)

	for _, tc := range []struct {
		name string
		dsn  string
		want pgxConnIdentity
	}{
		{"trailing backslash", kv + ` password=abc\`, pgxConnIdentity{Host: "db.example", Port: 5432, Database: "artex", User: "artex", Password: "abc"}},
		{"terminal empty assignment", kv + " password=", base},
	} {
		got := withConnectTimeout(tc.dsn, time.Minute)
		if want := "connect_timeout=60 " + tc.dsn; got != want {
			t.Fatalf("%s: withConnectTimeout(%q) = %q, want %q", tc.name, tc.dsn, got, want)
		}
		assertPGXIdentity(t, got, tc.want)
		assertConnectTimeout(t, got, time.Minute)
	}

	for _, explicit := range []string{
		kv + " connect_timeout=7",
		"connect_timeout=7 " + kv,
		kv + " connect_timeout=0",
		"connect_timeout=0 " + kv,
	} {
		if got := withConnectTimeout(explicit, time.Minute); got != explicit {
			t.Fatalf("explicit connect_timeout in %q rewritten: %q", explicit, got)
		}
	}

	serviceFile := filepath.Join(t.TempDir(), "pg_service.conf")
	if err := os.WriteFile(serviceFile, []byte("[artex]\nhost=svc.example\nconnect_timeout=5\n"), 0o600); err != nil {
		t.Fatalf("write service file: %v", err)
	}
	t.Setenv("PGSERVICEFILE", serviceFile)
	const withService = "service=artex dbname=artex"
	if got := withConnectTimeout(withService, time.Minute); got != withService {
		t.Fatalf("service-supplied connect_timeout overridden: %q", got)
	}
	assertConnectTimeout(t, withService, 5*time.Second)

	t.Setenv("PGSERVICEFILE", "")
	if got, want := withConnectTimeout("dbname=artex", time.Minute), "connect_timeout=60 dbname=artex"; got != want {
		t.Fatalf("service-free keyword/value = %q, want %q", got, want)
	}

	const broken = "host=db.example port"
	if got := withConnectTimeout(broken, time.Minute); got != broken {
		t.Fatalf("malformed keyword/value rewritten: %q", got)
	}
}

func TestKVNamesConnectTimeout(t *testing.T) {
	clearPGXEnv(t)
	for _, tc := range []struct {
		dsn  string
		want bool
	}{
		{"host=h dbname=d connect_timeout=0", true},
		{"connect_timeout=0 host=h dbname=d", true},
		{"connect_timeout=7 host=h", true},
		{"host=h\tconnect_timeout=0\tdbname=d", true},
		{"host=h options='connect_timeout=0'", false},
		{"host=h password='a connect_timeout=0'", false},
		{`host=h password=a\ connect_timeout=0`, false},
		{"host=h  connect_timeout =0", true},
		{"host=h dbname=d", false},
		{`host=h password=abc\`, false},
		{"host=db.example port", false},
	} {
		if got := kvNamesConnectTimeout(tc.dsn); got != tc.want {
			t.Fatalf("kvNamesConnectTimeout(%q) = %v, want %v", tc.dsn, got, tc.want)
		}
	}
}

func TestMaintenanceCreateFailureAndConnectionError(t *testing.T) {
	if err := maintenanceCreateFailure("artex", errors.New("connection refused")); err != nil {
		t.Fatalf("a non-timeout ping error was surfaced: %v", err)
	}
	wrapped := fmt.Errorf("failed to connect: %w", context.DeadlineExceeded)
	provErr := maintenanceCreateFailure("artex", wrapped)
	if provErr == nil || !errors.Is(provErr, context.DeadlineExceeded) || !strings.Contains(provErr.Error(), `"artex"`) {
		t.Fatalf("maintenanceCreateFailure = %v", provErr)
	}

	missingDB := &pgconn.PgError{Code: "3D000", Message: "secret_password"}
	plain := &connectionError{operation: "ping postgres", cause: missingDB}
	if strings.Contains(plain.Error(), "automatic database creation") || strings.Contains(plain.Error(), "secret_password") {
		t.Fatalf("plain connectionError = %q", plain.Error())
	}

	both := &connectionError{operation: "ping postgres", cause: missingDB, provisioningErr: provErr}
	for _, want := range []string{"database does not exist", "automatic database creation", "maintenance database: connection deadline exceeded"} {
		if !strings.Contains(both.Error(), want) {
			t.Fatalf("%q missing from %q", want, both.Error())
		}
	}
	if strings.Contains(both.Error(), "secret_password") {
		t.Fatalf("connectionError leaked secret: %q", both.Error())
	}
	if !errors.Is(both, missingDB) {
		t.Fatal("cause identity lost when provisioningErr is set")
	}
}
