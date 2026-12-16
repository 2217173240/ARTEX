//go:build !windows

package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadOrCreateJWTKeyTightensLooseFileAndAcceptsOwnerOnly(t *testing.T) {
	t.Run("tightens_0644_to_0600", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, jwtKeyFilename)
		want := "existing-key-0123456789abcdefghijk"
		if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := loadOrCreateJWTKey(dir, dir)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Fatalf("key=%q want %q", got, want)
		}
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode=%v want 0600", fi.Mode().Perm())
		}
	})
	t.Run("preserves_0400_owner_only", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, jwtKeyFilename)
		want := "readonly-key-0123456789abcdefghijk"
		if err := os.WriteFile(path, []byte(want), 0o400); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o400); err != nil {
			t.Fatal(err)
		}
		got, err := loadOrCreateJWTKey(dir, dir)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Fatalf("key=%q want %q", got, want)
		}
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o400 {
			t.Fatalf("mode=%v want 0400", fi.Mode().Perm())
		}
	})
}
