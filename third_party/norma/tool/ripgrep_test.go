package tool

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveRipgrepRequiresOptInAndPinsPackage(t *testing.T) {
	if !strings.HasPrefix(ripgrepNpmPkg, "@vscode/ripgrep@1.") {
		t.Fatalf("ripgrepNpmPkg must be pinned: %q", ripgrepNpmPkg)
	}

	// Empty PATH with a fake npm that would write a marker if invoked.
	binDir := t.TempDir()
	marker := filepath.Join(binDir, "npm-ran")
	fakeNpm := filepath.Join(binDir, "npm")
	if err := os.WriteFile(fakeNpm, []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", binDir)
	t.Setenv("NORMA_RIPGREP_INSTALL", "")
	t.Setenv("NORMA_RIPGREP_NO_INSTALL", "")
	if got := resolveRipgrep(); got != "" {
		t.Fatalf("expected empty rg without opt-in, got %q", got)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("npm was executed without NORMA_RIPGREP_INSTALL=1")
	}

	// Explicit NO_INSTALL overrides INSTALL=1.
	t.Setenv("NORMA_RIPGREP_INSTALL", "1")
	t.Setenv("NORMA_RIPGREP_NO_INSTALL", "1")
	if got := resolveRipgrep(); got != "" {
		t.Fatalf("expected empty rg with NORMA_RIPGREP_NO_INSTALL=1, got %q", got)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("npm was executed despite NORMA_RIPGREP_NO_INSTALL=1")
	}
}
