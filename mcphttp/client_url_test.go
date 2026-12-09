package mcphttp

import (
	"strings"
	"testing"
)

func TestParseMCPURL(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"ftp://x/y", "not-a-url", "http:///nohost", ""} {
		if _, err := ParseMCPURL(raw); err == nil {
			t.Errorf("%q accepted, want refusal", raw)
		}
	}
	for _, raw := range []string{"http://x/y", "https://x:8443/y"} {
		if _, err := ParseMCPURL(raw); err != nil {
			t.Errorf("%q refused: %v", raw, err)
		}
	}
}

func TestParseMCPURLDoesNotEchoTheValue(t *testing.T) {
	t.Parallel()
	const pastedEntry = "demo-fixture-pasted-value-0000"
	for _, raw := range []string{pastedEntry, "ftp://" + pastedEntry, "https://", "http://%zz" + pastedEntry} {
		u, err := ParseMCPURL(raw)
		if err == nil {
			t.Fatalf("ParseMCPURL(%q) accepted as %v", raw, u)
		}
		if strings.Contains(err.Error(), pastedEntry) {
			t.Fatalf("error echoes the value: %q", err.Error())
		}
		if !strings.Contains(err.Error(), "mcp url") {
			t.Fatalf("error does not name the field: %q", err.Error())
		}
	}
}
