//go:build unix

package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func callWorkspaceHandlerFast(t *testing.T, h func() *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- h() }()
	select {
	case rr := <-done:
		return rr
	case <-time.After(5 * time.Second):
		t.Fatal("workspace handler blocked on a FIFO")
		return nil
	}
}

func TestWorkspaceReadDownloadRejectFIFOAndReservedDirs(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(workDir, "pipe"), 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	for _, rel := range []string{"archives/tasks/a.tar.zst", "traffic/_blobs/abc", "traffic/_delete_staging/old"} {
		mustWriteArchiveTestFile(t, filepath.Join(workDir, filepath.FromSlash(rel)), "SECRET")
	}

	s := &Server{m: &Manager{dir: workDir}}
	wsDo := func(target string, h http.HandlerFunc) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rr := httptest.NewRecorder()
		h(rr, req)
		return rr
	}

	t.Run("read_fifo_errors_fast", func(t *testing.T) {
		rr := callWorkspaceHandlerFast(t, func() *httptest.ResponseRecorder {
			return wsDo("/api/workspace/read?path="+url.QueryEscape("pipe"), s.wsRead)
		})
		if rr.Code == http.StatusOK {
			t.Fatalf("wsRead served a FIFO: %d (%s)", rr.Code, rr.Body.String())
		}
	})

	t.Run("download_fifo_errors_fast", func(t *testing.T) {
		rr := callWorkspaceHandlerFast(t, func() *httptest.ResponseRecorder {
			return wsDo("/api/workspace/download?path="+url.QueryEscape("pipe"), s.wsDownload)
		})
		if rr.Code == http.StatusOK {
			t.Fatalf("wsDownload served a FIFO: %d (%s)", rr.Code, rr.Body.String())
		}
	})

	for _, denied := range []string{"archives/tasks/a.tar.zst", "traffic/_blobs/abc", "traffic/_delete_staging/old"} {
		t.Run("reserved_"+denied, func(t *testing.T) {
			rr := wsDo("/api/workspace/read?path="+url.QueryEscape(denied), s.wsRead)
			if rr.Code != http.StatusForbidden {
				t.Fatalf("wsRead(%q) = %d (%s), want 403", denied, rr.Code, rr.Body.String())
			}
			rr = wsDo("/api/workspace/download?path="+url.QueryEscape(denied), s.wsDownload)
			if rr.Code != http.StatusForbidden {
				t.Fatalf("wsDownload(%q) = %d (%s), want 403", denied, rr.Code, rr.Body.String())
			}
		})
	}
}
