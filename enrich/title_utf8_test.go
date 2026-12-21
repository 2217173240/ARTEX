package enrich

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExtractTitleKeepsTitleValidUTF8(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"gbk bytes", "<title>Admin \xc4\xe3\xba\xc3 Login</title>", "Admin \uFFFD Login"},
		{"latin-1 bytes", "<title>Caf\xe9 Portal</title>", "Caf\uFFFD Portal"},
		{"nul byte", "<title>Log\x00in</title>", "Login"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractTitle([]byte(tt.body))
			if !utf8.ValidString(got) {
				t.Fatalf("extractTitle(%q) = %q, not valid UTF-8", tt.body, got)
			}
			if strings.IndexByte(got, 0) >= 0 {
				t.Fatalf("extractTitle(%q) = %q, still holds a NUL byte", tt.body, got)
			}
			if got != tt.want {
				t.Errorf("extractTitle(%q) = %q, want %q", tt.body, got, tt.want)
			}
		})
	}
}
