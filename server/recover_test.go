package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func getViaHandler(h http.Handler, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// A handler panic becomes a 500 with the app's JSON error shape, the panic value
// never leaks to the client, and the server keeps serving later requests.
func TestPanicBecomes500AndServerSurvives(t *testing.T) {
	s := &Server{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/auth/boom", func(http.ResponseWriter, *http.Request) {
		panic("kaboom secret internals")
	})
	healthyHits := 0
	mux.HandleFunc("GET /api/auth/ok", func(w http.ResponseWriter, _ *http.Request) {
		healthyHits++
		w.WriteHeader(204)
	})
	h := s.handlerFor(mux)

	rec := getViaHandler(h, "/api/auth/boom")
	if rec.Code != 500 {
		t.Fatalf("panic route: status=%d, want 500", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("panic route body not JSON: %v (%q)", err, rec.Body.String())
	}
	if _, ok := body["error"]; !ok {
		t.Errorf("panic route body missing \"error\" field: %v", body)
	}
	if got, _ := body["error"].(string); got == "kaboom secret internals" {
		t.Errorf("panic value leaked to client: %q", got)
	}

	for i := 0; i < 2; i++ {
		rec := getViaHandler(h, "/api/auth/ok")
		if rec.Code != 204 {
			t.Fatalf("healthy route after panic: status=%d, want 204", rec.Code)
		}
	}
	if healthyHits != 2 {
		t.Errorf("healthy handler ran %d times, want 2", healthyHits)
	}
}

// Once the response has begun (streaming / SSE), a clean 500 is impossible, so
// recoverPanic logs and re-panics with http.ErrAbortHandler to drop the
// connection rather than corrupting the already-sent stream.
func TestPanicAfterResponseStartedAborts(t *testing.T) {
	s := &Server{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/auth/stream", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		_, _ = w.Write([]byte("data: partial\n\n"))
		panic("mid-stream failure")
	})
	h := s.handlerFor(mux)

	rec := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/auth/stream", nil)
	func() {
		defer func() {
			if got := recover(); got != http.ErrAbortHandler {
				t.Fatalf("streaming panic: recovered %v, want http.ErrAbortHandler", got)
			}
		}()
		h.ServeHTTP(rec, r)
	}()
	if rec.Code != 200 {
		t.Errorf("streaming panic rewrote the already-sent status to %d, want 200", rec.Code)
	}
}
