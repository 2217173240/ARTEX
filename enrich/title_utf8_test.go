package enrich

import (
	"net/http"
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

func TestTitleInDeclaredCharset(t *testing.T) {
	tests := []struct {
		name, contentType, body, want string
	}{
		{"header latin-1", "text/html; charset=ISO-8859-1", "<title>Administraci\xf3n</title>", "Administración"},
		{"meta charset", "text/html", "<meta charset=\"windows-1252\"><title>Administraci\xf3n</title>", "Administración"},
		{"meta http-equiv", "text/html", `<meta http-equiv="Content-Type" content="text/html; charset=gbk">` + "<title>\xc4\xe3\xba\xc3</title>", "你好"},
		{"header wins over meta", "text/html; charset=utf-8", "<meta charset=iso-8859-1><title>Administración</title>", "Administración"},
		{"utf-8", "text/html; charset=utf-8", "<title>Administración</title>", "Administración"},
		{"unknown charset", "text/html; charset=nope", "<title>Plain</title>", "Plain"},
		{"meta claims utf-16", "text/html", "<meta charset=utf-16><title>Plain</title>", "Plain"},
		{"undeclared latin-1", "text/html", "<title>Caf\xe9</title>", "Café"},
		{"undeclared utf-8 after 1 KiB", "text/html", strings.Repeat(" ", 2000) + "<title>Café</title>\xc3", "Café"},
		{"meta in a comment", "text/html", "<!-- <meta charset=windows-1252> --><title>Café</title>", "Café"},
		{"byte order mark wins over header", "text/html; charset=ISO-8859-1", "\xef\xbb\xbf<title>Café</title>", "Café"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractTitle(declaredToUTF8([]byte(tt.body), tt.contentType)); got != tt.want {
				t.Errorf("title = %q, want %q", got, tt.want)
			}
		})
	}

	_, _, got := probeTestServer(t, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/html; charset=gbk")
		_, _ = w.Write([]byte("<title>\xc4\xe3\xba\xc3</title>"))
	})
	if got != "你好" {
		t.Fatalf("live HTTP probe GBK title = %q, want %q", got, "你好")
	}
}
