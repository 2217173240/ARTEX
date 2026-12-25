package llmpool

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTrimErrPreservesUTF8Boundary(t *testing.T) {
	// 101 CJK chars = 303 bytes, so byte index 300 lands cleanly; shift by 1 ASCII byte to split a rune.
	msg := "x" + strings.Repeat("中", 120)
	got := trimErr(errors.New(msg))
	if !utf8.ValidString(got) {
		t.Fatalf("trimErr produced invalid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("trimErr missing ellipsis: %q", got)
	}
}
