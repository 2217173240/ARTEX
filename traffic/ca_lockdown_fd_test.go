//go:build unix

package traffic

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lqqyt2423/go-mitmproxy/cert"
)

func outsideCA(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if _, err := cert.NewSelfSignCA(dir); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, caKeyName)
	if err := os.Chmod(key, 0o644); err != nil {
		t.Fatal(err)
	}
	return key
}

func wantKeyMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != want {
		t.Fatalf("%s has mode %o, want %o", path, got, want)
	}
}

func openRefuses(t *testing.T, dir, victim, what string) {
	t.Helper()
	tr, err := Open(dir, "127.0.0.1:0")
	if err == nil {
		tr.Close()
		t.Errorf("Open accepted %s", what)
	}
	wantKeyMode(t, victim, 0o644)
}

func TestOpenRefusesSymlinkAndHardlinkCA(t *testing.T) {
	t.Run("symlinked CA key", func(t *testing.T) {
		victim := outsideCA(t)
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, caDirName), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(dir, caDirName, caKeyName)); err != nil {
			t.Fatal(err)
		}
		openRefuses(t, dir, victim, "symlinked CA key")
	})

	t.Run("hardlinked CA key", func(t *testing.T) {
		victim := outsideCA(t)
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, caDirName), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(victim, filepath.Join(dir, caDirName, caKeyName)); err != nil {
			t.Skipf("hard link: %v", err)
		}
		openRefuses(t, dir, victim, "hardlinked CA key")
	})

	t.Run("symlinked _ca dir", func(t *testing.T) {
		victim := outsideCA(t)
		dir := t.TempDir()
		if err := os.Symlink(filepath.Dir(victim), filepath.Join(dir, caDirName)); err != nil {
			t.Fatal(err)
		}
		openRefuses(t, dir, victim, "symlinked _ca dir")
	})

	t.Run("symlinked traffic dir", func(t *testing.T) {
		victim := outsideCA(t)
		outside := filepath.Dir(victim)
		caDir := filepath.Join(outside, caDirName)
		if err := os.MkdirAll(caDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(victim, filepath.Join(caDir, caKeyName)); err != nil {
			t.Fatal(err)
		}
		victim = filepath.Join(caDir, caKeyName)
		link := filepath.Join(t.TempDir(), "traffic")
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		openRefuses(t, link, victim, "symlinked traffic dir")
	})

	t.Run("dangling symlink target untouched", func(t *testing.T) {
		dir, outside := t.TempDir(), t.TempDir()
		target := filepath.Join(outside, "created-outside")
		if err := os.MkdirAll(filepath.Join(dir, caDirName), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, caDirName, caKeyName)); err != nil {
			t.Fatal(err)
		}
		if tr, err := Open(dir, "127.0.0.1:0"); err == nil {
			tr.Close()
			t.Fatal("Open accepted dangling CA symlink")
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Fatalf("dangling symlink target was created: %v", err)
		}
	})
}
