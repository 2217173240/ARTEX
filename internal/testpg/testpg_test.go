package testpg

import (
	"strings"
	"testing"
)

func TestReplaceDBNameURL(t *testing.T) {
	got, err := ReplaceDBName("postgres://artex_ci:pw@127.0.0.1:5432/postgres?sslmode=disable", "artex_iso_1")
	if err != nil {
		t.Fatalf("ReplaceDBName URL error: %v", err)
	}
	want := "postgres://artex_ci:pw@127.0.0.1:5432/artex_iso_1?sslmode=disable"
	if got != want {
		t.Fatalf("ReplaceDBName URL = %q, want %q", got, want)
	}
}

func TestReplaceDBNameKeyValue(t *testing.T) {
	got, err := ReplaceDBName("host=127.0.0.1 port=5432 user=postgres dbname=postgres sslmode=disable", "artex_iso_2")
	if err != nil {
		t.Fatalf("ReplaceDBName kv error: %v", err)
	}
	if !strings.Contains(got, "dbname=artex_iso_2") || strings.Contains(got, "dbname=postgres") {
		t.Fatalf("ReplaceDBName kv = %q", got)
	}

	added, err := ReplaceDBName("host=127.0.0.1 user=postgres", "artex_iso_3")
	if err != nil {
		t.Fatalf("ReplaceDBName kv append error: %v", err)
	}
	if !strings.HasSuffix(added, "dbname=artex_iso_3") {
		t.Fatalf("ReplaceDBName kv append = %q", added)
	}
}

func TestReplaceDBNameRejectsUnsafeIdentifier(t *testing.T) {
	for _, bad := range []string{"", "1bad", "bad-name", "drop;table", "UPPER"} {
		if _, err := ReplaceDBName("postgres://u:p@127.0.0.1:5432/postgres", bad); err == nil {
			t.Errorf("expected error for unsafe database identifier %q", bad)
		}
	}
}

func TestRandomDBNameProducesValidIdentifier(t *testing.T) {
	for _, prefix := range []string{"", "123-bad", "Server Notes/Test", strings.Repeat("a", 80)} {
		name := randomDBName(prefix)
		if !validDBIdentRE.MatchString(name) {
			t.Fatalf("randomDBName(%q) = %q failed identifier validation", prefix, name)
		}
	}
}

func TestIsRequiredFlag(t *testing.T) {
	t.Setenv(EnvRequired, "")
	if IsRequired() {
		t.Fatal("expected IsRequired() == false when unset")
	}
	t.Setenv(EnvRequired, "1")
	if !IsRequired() {
		t.Fatal("expected IsRequired() == true for 1")
	}
	t.Setenv(EnvRequired, "true")
	if !IsRequired() {
		t.Fatal("expected IsRequired() == true for true")
	}
}
