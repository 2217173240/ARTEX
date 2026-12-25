package enrich

import (
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func probeTestServer(t *testing.T, serve func(http.ResponseWriter)) (int, *int64, string) {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { serve(w) }))
	t.Cleanup(ts.Close)

	resp, err := ts.Client().Get(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return probeHTTPResponse(resp)
}

func lengthText(n *int64) string {
	if n == nil {
		return "unset"
	}
	return strconv.FormatInt(*n, 10)
}

func TestProbeHTTPResponseRecordsFullContentLength(t *testing.T) {
	large := strings.Repeat("x", 3<<20)
	for _, tc := range []struct {
		name  string
		serve func(http.ResponseWriter)
		want  int64
	}{
		{"declared length over the read cap", func(w http.ResponseWriter) {
			w.Header().Set("Content-Length", strconv.Itoa(len(large)))
			_, _ = w.Write([]byte(large))
		}, int64(len(large))},
		{"small body", func(w http.ResponseWriter) {
			_, _ = w.Write([]byte("hello"))
		}, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, got, _ := probeTestServer(t, tc.serve)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200", status)
			}
			if got == nil || *got != tc.want {
				t.Fatalf("content_length = %s, want %d", lengthText(got), tc.want)
			}
		})
	}
}

func TestProbeHTTPResponseUnknownContentLengthReturnsNil(t *testing.T) {
	for name, serve := range map[string]func(http.ResponseWriter){
		"chunked body over the read cap": func(w http.ResponseWriter) {
			_ = http.NewResponseController(w).Flush()
			_, _ = w.Write([]byte(strings.Repeat("x", 3<<20)))
		},
		"compressed body over the read cap": func(w http.ResponseWriter) {
			w.Header().Set("Content-Encoding", "gzip")
			gz := gzip.NewWriter(w)
			_, _ = gz.Write([]byte(strings.Repeat("x", 3<<20)))
			_ = gz.Close()
		},
		"chunked body cut by the server": func(w http.ResponseWriter) {
			_, _ = w.Write([]byte("partial"))
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, got, _ := probeTestServer(t, serve)
			if got != nil {
				t.Errorf("content_length = %s, want unset (nil)", lengthText(got))
			}
		})
	}
}
