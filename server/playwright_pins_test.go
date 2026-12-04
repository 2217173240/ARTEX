package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Minimum release versions that bundle Chromium >= 157.0.8103.50 (fixing CVE-2026-125350):
//   - playwright 1.65.0
//   - @playwright/mcp 0.0.85
//   - @playwright/cli 0.1.24
var playwrightMinimumPins = map[string]string{
	"PLAYWRIGHT_VERSION":     "1.65.0",
	"PLAYWRIGHT_MCP_VERSION": "0.0.85",
	"PLAYWRIGHT_CLI_VERSION": "0.1.24",
}

func dockerfilePlaywrightPins(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "Dockerfile"))
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
	pins := map[string]string{}
	re := regexp.MustCompile(`(?m)^ARG (PLAYWRIGHT(?:_MCP|_CLI)?_VERSION)=(\S+)\s*$`)
	for _, m := range re.FindAllStringSubmatch(string(raw), -1) {
		if prev, ok := pins[m[1]]; ok && prev != m[2] {
			t.Fatalf("Dockerfile declares %s twice: %s and %s", m[1], prev, m[2])
		}
		pins[m[1]] = m[2]
	}
	for name := range playwrightMinimumPins {
		if pins[name] == "" {
			t.Fatalf("Dockerfile has no ARG %s", name)
		}
	}
	return pins
}

func parseReleaseVersion(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || strconv.Itoa(n) != p {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func versionAtLeast(got, floor [3]int) bool {
	for i := range got {
		if got[i] != floor[i] {
			return got[i] > floor[i]
		}
	}
	return true
}

// TestDockerfilePlaywrightPinsBundleFixedChromium enforces that Dockerfile
// Playwright pins stay on exact release versions bundling Chromium >= 157.0.8103.50.
func TestDockerfilePlaywrightPinsBundleFixedChromium(t *testing.T) {
	pins := dockerfilePlaywrightPins(t)
	for name, floor := range playwrightMinimumPins {
		got, ok := parseReleaseVersion(pins[name])
		if !ok {
			t.Errorf("Dockerfile ARG %s=%s is not an exact release version", name, pins[name])
			continue
		}
		want, _ := parseReleaseVersion(floor)
		if !versionAtLeast(got, want) {
			t.Errorf("Dockerfile ARG %s=%s bundles Chromium older than 157.0.8103.50; need %s or later", name, pins[name], floor)
		}
	}
}

// TestSkillPlaywrightInstallsMatchDockerfilePins ensures skill docs never use
// floating tags like @latest and stay pinned to the exact Dockerfile versions.
func TestSkillPlaywrightInstallsMatchDockerfilePins(t *testing.T) {
	pins := dockerfilePlaywrightPins(t)
	want := map[string]string{
		"@playwright/cli":  pins["PLAYWRIGHT_CLI_VERSION"],
		"@playwright/mcp":  pins["PLAYWRIGHT_MCP_VERSION"],
		"@playwright/test": pins["PLAYWRIGHT_VERSION"],
		"playwright":       pins["PLAYWRIGHT_VERSION"],
	}
	re := regexp.MustCompile(`(@playwright/(?:cli|mcp|test)|playwright)@([0-9A-Za-z.\-]+)`)
	root := filepath.Join("..", "skills")
	seen := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".md" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(raw)
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			pkg, ver := text[m[2]:m[3]], text[m[4]:m[5]]
			if pkg == "playwright" && m[2] > 0 {
				if c := text[m[2]-1]; c == '/' || c == '-' || c == '_' || c == '.' ||
					(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
					continue
				}
			}
			seen++
			if ver != want[pkg] {
				t.Errorf("%s: %s@%s, want %s@%s (the Dockerfile pin)", path, pkg, ver, pkg, want[pkg])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk skills: %v", err)
	}
	if seen == 0 {
		t.Fatal("no Playwright install found in skills/")
	}
}
