package server

import (
	"log"
	"net/http"
	"runtime/debug"
)

// recoverPanic is the outermost middleware in the HTTP handler chain. It
// converts pre-write handler panics into a logged JSON 500 without leaking
// panic details or stack traces to clients, and aborts mid-stream (SSE) panics
// cleanly with http.ErrAbortHandler instead of corrupting an active stream.
func (s *Server) recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pw := &panicWriter{ResponseWriter: w}
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			// net/http uses ErrAbortHandler to abort a connection intentionally;
			// let its own machinery handle it rather than turning it into a 500.
			if rec == http.ErrAbortHandler {
				panic(rec)
			}
			log.Printf("[panic] %s %s: %v\n%s", r.Method, r.URL.Path, rec, debug.Stack())
			if pw.wrote {
				panic(http.ErrAbortHandler)
			}
			writeErr(pw, http.StatusInternalServerError, "internal server error")
		}()
		next.ServeHTTP(pw, r)
	})
}

// panicWriter tracks whether response bytes or headers have started flowing so
// recoverPanic knows when a 500 JSON error is no longer safe, while forwarding
// Flush and Unwrap for SSE and http.ResponseController.
type panicWriter struct {
	http.ResponseWriter
	wrote bool
}

func (p *panicWriter) WriteHeader(code int) {
	p.wrote = true
	p.ResponseWriter.WriteHeader(code)
}

func (p *panicWriter) Write(b []byte) (int, error) {
	p.wrote = true
	return p.ResponseWriter.Write(b)
}

func (p *panicWriter) Flush() {
	p.wrote = true
	if f, ok := p.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (p *panicWriter) Unwrap() http.ResponseWriter { return p.ResponseWriter }
