package db

import (
	"regexp"
	"strings"
	"testing"
)

var (
	refReNumeric = regexp.MustCompile(`^\d+$`)
	refReUUID    = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	refReHex     = regexp.MustCompile(`^[0-9a-fA-F]{16,}$`)
	refReLong    = regexp.MustCompile(`^[A-Za-z0-9_-]{24,}$`)
)

func refTemplatePath(path string) string {
	if path == "" {
		return "/"
	}
	segs := strings.Split(path, "/")
	for i, s := range segs {
		switch {
		case s == "":
			continue
		case refReNumeric.MatchString(s):
			segs[i] = "{id}"
		case refReUUID.MatchString(s):
			segs[i] = "{uuid}"
		case refReHex.MatchString(s):
			segs[i] = "{hex}"
		case refReLong.MatchString(s):
			segs[i] = "{token}"
		}
	}
	return strings.Join(segs, "/")
}

func TestTemplatePathEquivalence(t *testing.T) {
	paths := []string{
		"",
		"/",
		"//",
		"/123",
		"/123/",
		"123",
		"123/456",
		"/user/123",
		"/api/v1/users/123456/orders/98765/items",
		"/api/v2/sessions/550e8400-e29b-41d4-a716-446655440000/profile",
		"/api/v2/sessions/550E8400-E29B-41D4-A716-446655440000/profile",
		"/api/v2/sessions/550e8400-e29b-41d4-a716-44665544000/profile",   // len 35
		"/api/v2/sessions/550e8400-e29b-41d4-a716-4466554400000/profile", // len 37
		"/api/v2/sessions/550e8400_e29b-41d4-a716-446655440000/profile",  // wrong sep -> token
		"/api/v2/sessions/550e8400-e29b-41d4-a716-44665544000g/profile",  // non-hex -> token
		"/obj/0123456789abcdef",                                          // len 16 hex
		"/obj/0123456789abcde",                                           // len 15 hex -> unchanged
		"/obj/0123456789abcdef01234567",                                  // len 24 hex -> {hex}
		"/obj/123456789012345678901234",                                  // len 24 digits -> {id}
		"/tok/abcdefghijklmnopqrstuvw",                                   // len 23 -> unchanged
		"/tok/abcdefghijklmnopqrstuvwx",                                  // len 24 -> {token}
		"/tok/abc_def-GHI_0123456789_xyz",                                // token with _ and -
		"/tok/abc.def-GHI_0123456789_xyz",                                // contains '.' -> unchanged
		"/assets/js/main.chunk.0123456789abcdef0123456789abcdef.js",
		"/static/css/app.css",
		"/healthz",
		"/中文/路径/123/正常",
		"/api/v1/projects/alpha/deployments/beta/status",
		"/download/file_2026_report_final_version_1234567890",
		"///a//123//550e8400-e29b-41d4-a716-446655440000//",
	}
	for _, p := range paths {
		got := TemplatePath(p)
		want := refTemplatePath(p)
		if got != want {
			t.Fatalf("TemplatePath(%q) = %q, want %q", p, got, want)
		}
	}
}

func TestTemplatePathUnchangedZeroAllocs(t *testing.T) {
	path := "/api/v1/projects/alpha/deployments/beta/status"
	allocs := testing.AllocsPerRun(100, func() {
		if got := TemplatePath(path); got != path {
			t.Fatalf("got %q, want %q", got, path)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs for unchanged path, got %v", allocs)
	}
}
