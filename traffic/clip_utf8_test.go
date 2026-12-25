package traffic

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClipUTF8(t *testing.T) {
	const notice = "\n... [截断，"
	tests := []struct {
		name string
		s    string
		max  int
	}{
		{name: "two-byte rune", s: "abcé", max: 4},
		{name: "three-byte rune", s: "abc漢", max: 4},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := clip(tt.s, tt.max)
			if !utf8.ValidString(got) {
				t.Fatalf("clip returned invalid UTF-8: %q", got)
			}
			cut := strings.Index(got, notice)
			if cut < 0 {
				t.Fatalf("clip result missing truncation notice: %q", got)
			}
			if cut > tt.max {
				t.Fatalf("clipped prefix is %d bytes, want at most %d", cut, tt.max)
			}
		})
	}
}
