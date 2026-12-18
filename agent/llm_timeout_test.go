package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
)

func waitForGoroutinesToSettle(t *testing.T, maxAllowed int) {
	t.Helper()
	deadline := time.Now().Add(1 * time.Second)
	for {
		runtime.GC()
		if cur := runtime.NumGoroutine(); cur <= maxAllowed {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutine count did not settle: got %d, want <= %d", runtime.NumGoroutine(), maxAllowed)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLLMTimeoutEnvParsing(t *testing.T) {
	t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "")
	t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "")
	if got := LLMResponseHeaderTimeout(); got != DefaultLLMResponseHeaderTimeout {
		t.Fatalf("default header timeout = %v, want %v", got, DefaultLLMResponseHeaderTimeout)
	}
	if got := LLMStreamIdleTimeout(); got != DefaultLLMStreamIdleTimeout {
		t.Fatalf("default stream idle timeout = %v, want %v", got, DefaultLLMStreamIdleTimeout)
	}

	t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "45s")
	t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "90s")
	if got := LLMResponseHeaderTimeout(); got != 45*time.Second {
		t.Fatalf("override header timeout = %v, want 45s", got)
	}
	if got := LLMStreamIdleTimeout(); got != 90*time.Second {
		t.Fatalf("override stream idle timeout = %v, want 90s", got)
	}

	for _, bad := range []string{"0", "-5s", "not-a-duration"} {
		t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", bad)
		t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", bad)
		if got := LLMResponseHeaderTimeout(); got != DefaultLLMResponseHeaderTimeout {
			t.Fatalf("invalid header timeout %q = %v, want default %v", bad, got, DefaultLLMResponseHeaderTimeout)
		}
		if got := LLMStreamIdleTimeout(); got != DefaultLLMStreamIdleTimeout {
			t.Fatalf("invalid stream idle timeout %q = %v, want default %v", bad, got, DefaultLLMStreamIdleTimeout)
		}
	}

	t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "72h")
	t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "72h")
	if got := LLMResponseHeaderTimeout(); got != maxLLMTimeout {
		t.Fatalf("clamped header timeout = %v, want %v", got, maxLLMTimeout)
	}
	if got := LLMStreamIdleTimeout(); got != maxLLMTimeout {
		t.Fatalf("clamped stream idle timeout = %v, want %v", got, maxLLMTimeout)
	}
}

func TestLLMTransportResponseHeaderTimeout(t *testing.T) {
	t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "150ms")
	t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "5s")

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	cfg := ConfigFrom("openai", "gpt-4o", srv.URL+"/v1", "synthetic-key", "")
	cfg.Retry.ConnectAttempts = -1 // fail on first attempt for deterministic timing
	prov, err := cfg.NewProvider()
	if err != nil {
		t.Fatal(err)
	}

	baseline := runtime.NumGoroutine()
	start := time.Now()
	var gotErr error
	for _, err := range prov.Stream(context.Background(), llm.CompletionRequest{
		Messages: []llm.Message{llm.UserText("ping")},
	}) {
		if err != nil {
			gotErr = err
			break
		}
	}
	elapsed := time.Since(start)

	if gotErr == nil {
		t.Fatal("expected response header timeout error, got nil")
	}
	if !errors.Is(gotErr, ErrLLMResponseHeaderTimeout) {
		t.Fatalf("err = %v, want errors.Is(ErrLLMResponseHeaderTimeout)", gotErr)
	}
	if errors.Is(gotErr, context.Canceled) {
		t.Fatalf("err = %v, must not report raw context.Canceled", gotErr)
	}
	var ne net.Error
	if !errors.As(gotErr, &ne) || !ne.Timeout() {
		t.Fatalf("err = %v, want net.Error with Timeout() == true", gotErr)
	}
	var callTimeout interface{ LLMCallTimeout() bool }
	if !errors.As(gotErr, &callTimeout) || !callTimeout.LLMCallTimeout() {
		t.Fatalf("err = %v, want LLMCallTimeout() == true for llmpool failover", gotErr)
	}
	if elapsed < 100*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("header timeout elapsed = %v, want ~150ms", elapsed)
	}

	waitForGoroutinesToSettle(t, baseline+4)
}

func TestLLMTransportStreamIdleTimeout(t *testing.T) {
	t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "5s")
	t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "150ms")

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("ResponseWriter does not implement http.Flusher")
			return
		}
		_, _ = fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hello\"}}]}\n\n")
		flusher.Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	cfg := ConfigFrom("openai", "gpt-4o", srv.URL+"/v1", "synthetic-key", "")
	cfg.Retry.ConnectAttempts = -1
	prov, err := cfg.NewProvider()
	if err != nil {
		t.Fatal(err)
	}

	baseline := runtime.NumGoroutine()
	start := time.Now()
	var text strings.Builder
	var gotErr error
	for ev, err := range prov.Stream(context.Background(), llm.CompletionRequest{
		Messages: []llm.Message{llm.UserText("ping")},
	}) {
		if err != nil {
			gotErr = err
			break
		}
		if ev.Type == llm.SETextDelta {
			text.WriteString(ev.Text)
		}
	}
	elapsed := time.Since(start)

	if text.String() != "hello" {
		t.Fatalf("partial text = %q, want %q", text.String(), "hello")
	}
	if gotErr == nil {
		t.Fatal("expected stream idle timeout error, got nil")
	}
	if !errors.Is(gotErr, ErrLLMStreamIdleTimeout) {
		t.Fatalf("err = %v, want errors.Is(ErrLLMStreamIdleTimeout)", gotErr)
	}
	if errors.Is(gotErr, context.Canceled) {
		t.Fatalf("err = %v, must not report raw context.Canceled", gotErr)
	}
	var ne net.Error
	if !errors.As(gotErr, &ne) || !ne.Timeout() {
		t.Fatalf("err = %v, want net.Error with Timeout() == true", gotErr)
	}
	if elapsed < 100*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("stream idle timeout elapsed = %v, want ~150ms", elapsed)
	}

	waitForGoroutinesToSettle(t, baseline+4)
}

func TestLLMTransportActiveStreamSurvivesPastTimeout(t *testing.T) {
	t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "150ms")
	t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "150ms")

	const totalChunks = 10
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("ResponseWriter does not implement http.Flusher")
			return
		}
		for i := range totalChunks {
			_, _ = fmt.Fprintf(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"chunk-%d \"}}]}\n\n", i)
			flusher.Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
		_, _ = fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	cfg := ConfigFrom("openai", "gpt-4o", srv.URL+"/v1", "synthetic-key", "")
	cfg.Retry.ConnectAttempts = -1
	prov, err := cfg.NewProvider()
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	var text strings.Builder
	for ev, err := range prov.Stream(context.Background(), llm.CompletionRequest{
		Messages: []llm.Message{llm.UserText("stream long reasoning")},
	}) {
		if err != nil {
			t.Fatalf("active stream unexpectedly failed after %v: %v", time.Since(start), err)
		}
		if ev.Type == llm.SETextDelta {
			text.WriteString(ev.Text)
		}
	}
	elapsed := time.Since(start)
	if elapsed < 450*time.Millisecond {
		t.Fatalf("stream finished too quickly (%v), expected >= 450ms (> 3x 150ms timeout)", elapsed)
	}

	var want strings.Builder
	for i := range totalChunks {
		fmt.Fprintf(&want, "chunk-%d ", i)
	}
	if text.String() != want.String() {
		t.Fatalf("streamed text = %q, want %q", text.String(), want.String())
	}
}

func TestLLMTransportPreservesProxyAndSessionHeader(t *testing.T) {
	t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "5s")
	t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "5s")

	var proxyHits atomic.Int32
	gotSession := make(chan string, 1)
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		gotSession <- r.Header.Get("X-Session-ID")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}]}`))
	}))
	defer proxySrv.Close()

	cfg := ConfigFrom("openai-responses", "gpt-5.6-sol", "http://llm.example.invalid/v1", "synthetic-key", proxySrv.URL)
	cfg.Stream = false
	cfg.SessionHeaderKey = "X-Session-ID"
	cfg.Retry.ConnectAttempts = -1
	prov, err := cfg.NewProvider()
	if err != nil {
		t.Fatal(err)
	}
	ctx := transcript.WithSessionID(context.Background(), "sess-timeout-check")
	msg, _, _, err := prov.Complete(ctx, llm.CompletionRequest{
		Messages: []llm.Message{llm.UserText("ping")},
	})
	if err != nil {
		t.Fatalf("Complete via proxy failed: %v", err)
	}
	if proxyHits.Load() != 1 {
		t.Fatalf("proxy hits = %d, want 1", proxyHits.Load())
	}
	if got := strings.TrimSpace(msg.Text()); got != "OK" {
		t.Fatalf("reply = %q, want OK", got)
	}
	if sid := <-gotSession; sid != "sess-timeout-check" {
		t.Fatalf("proxy X-Session-ID = %q, want sess-timeout-check", sid)
	}
}

func TestLLMTransportCallerCancelNotMisclassifiedAsTimeout(t *testing.T) {
	t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "5s")
	t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "5s")

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			_, _ = fmt.Fprint(w, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n")
			f.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	cfg := ConfigFrom("openai", "gpt-4o", srv.URL+"/v1", "synthetic-key", "")
	cfg.Retry.ConnectAttempts = -1
	prov, err := cfg.NewProvider()
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var gotErr error
	for ev, err := range prov.Stream(ctx, llm.CompletionRequest{
		Messages: []llm.Message{llm.UserText("ping")},
	}) {
		if err != nil {
			gotErr = err
			break
		}
		if ev.Type == llm.SETextDelta {
			cancel()
		}
	}
	if !errors.Is(gotErr, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", gotErr)
	}
	if errors.Is(gotErr, ErrLLMStreamIdleTimeout) || errors.Is(gotErr, ErrLLMResponseHeaderTimeout) {
		t.Fatalf("caller cancel misclassified as LLM timeout: %v", gotErr)
	}
}

type eofOnCancelReadCloser struct {
	ctx       context.Context
	prefix    []byte
	prefixOut bool
	onBlock   func()
	eofBytes  []byte
	once      sync.Once
}

func (r *eofOnCancelReadCloser) Read(p []byte) (int, error) {
	if !r.prefixOut && len(r.prefix) > 0 {
		r.prefixOut = true
		n := copy(p, r.prefix)
		return n, nil
	}
	if r.onBlock != nil {
		r.once.Do(r.onBlock)
	}
	<-r.ctx.Done()
	if len(r.eofBytes) > 0 {
		n := copy(p, r.eofBytes)
		return n, io.EOF
	}
	return 0, io.EOF
}

func (r *eofOnCancelReadCloser) Close() error { return nil }

type scriptedReadResult struct {
	data []byte
	err  error
}

type scriptedReadCloser struct {
	reads []scriptedReadResult
	idx   int
}

func (s *scriptedReadCloser) Read(p []byte) (int, error) {
	if s.idx >= len(s.reads) {
		return 0, io.EOF
	}
	res := s.reads[s.idx]
	s.idx++
	n := copy(p, res.data)
	return n, res.err
}

func (s *scriptedReadCloser) Close() error { return nil }

type timeoutRoundTripperFunc func(*http.Request) (*http.Response, error)

func (f timeoutRoundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLLMIdleTimeoutReadCloserEOFHandling(t *testing.T) {
	const sseChunk = "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hello\"}}]}\n\n"
	const sseDone = "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"

	newProviderWithCustomRT := func(t *testing.T, rt http.RoundTripper) llm.Provider {
		t.Helper()
		cfg := ConfigFrom("openai", "gpt-4o", "http://llm.example.invalid/v1", "synthetic-key", "")
		cfg.Retry.ConnectAttempts = -1
		client := &http.Client{
			Transport: newLLMTimeoutTransport(rt, LLMResponseHeaderTimeout(), LLMStreamIdleTimeout()),
		}
		prov, err := cfg.newProvider(client, nil)
		if err != nil {
			t.Fatal(err)
		}
		return prov
	}

	t.Run("idle timeout with custom body returning io.EOF", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			eofBytes []byte
		}{
			{name: "zero bytes with io.EOF"},
			{name: "partial bytes with io.EOF", eofBytes: []byte("partial")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				reqCtx, cancelReq := context.WithCancel(context.Background())
				defer cancelReq()

				rc := &idleTimeoutReadCloser{
					body:        &eofOnCancelReadCloser{ctx: reqCtx, eofBytes: tc.eofBytes},
					parentCtx:   context.Background(),
					cancelReq:   cancelReq,
					idleTimeout: 50 * time.Millisecond,
				}
				defer rc.Close()

				buf := make([]byte, 64)
				n, err := rc.Read(buf)
				if n != len(tc.eofBytes) {
					t.Fatalf("n = %d, want %d", n, len(tc.eofBytes))
				}
				if !errors.Is(err, ErrLLMStreamIdleTimeout) {
					t.Fatalf("err = %v, want ErrLLMStreamIdleTimeout", err)
				}
				if errors.Is(err, io.EOF) {
					t.Fatalf("err = %v, must not return io.EOF after idle timeout", err)
				}
				if errors.Is(err, context.Canceled) {
					t.Fatalf("err = %v, must not return context.Canceled on idle timeout", err)
				}
			})
		}

		t.Run("custom RoundTripper end-to-end", func(t *testing.T) {
			t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "5s")
			t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "80ms")

			prov := newProviderWithCustomRT(t, timeoutRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       &eofOnCancelReadCloser{ctx: req.Context()},
					Request:    req,
				}, nil
			}))

			var gotErr error
			for _, err := range prov.Stream(context.Background(), llm.CompletionRequest{
				Messages: []llm.Message{llm.UserText("ping")},
			}) {
				if err != nil {
					gotErr = err
					break
				}
			}
			if !errors.Is(gotErr, ErrLLMStreamIdleTimeout) {
				t.Fatalf("err = %v, want ErrLLMStreamIdleTimeout", gotErr)
			}
		})
	})

	t.Run("parent cancel with custom body returning io.EOF", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			eofBytes []byte
		}{
			{name: "zero bytes with io.EOF"},
			{name: "partial bytes with io.EOF", eofBytes: []byte("partial")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				parentCtx, cancelParent := context.WithCancel(context.Background())
				reqCtx, cancelReq := context.WithCancel(parentCtx)
				defer cancelReq()

				blocking := make(chan struct{})
				rc := &idleTimeoutReadCloser{
					body: &eofOnCancelReadCloser{
						ctx:      reqCtx,
						eofBytes: tc.eofBytes,
						onBlock:  func() { close(blocking) },
					},
					parentCtx:   parentCtx,
					cancelReq:   cancelReq,
					idleTimeout: 5 * time.Second,
				}
				defer rc.Close()

				go func() {
					<-blocking
					cancelParent()
				}()

				buf := make([]byte, 64)
				n, err := rc.Read(buf)
				if n != len(tc.eofBytes) {
					t.Fatalf("n = %d, want %d", n, len(tc.eofBytes))
				}
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("err = %v, want context.Canceled", err)
				}
				if errors.Is(err, io.EOF) {
					t.Fatalf("err = %v, must not return io.EOF after parent cancel", err)
				}
				if errors.Is(err, ErrLLMStreamIdleTimeout) {
					t.Fatalf("err = %v, must not misclassify parent cancel as idle timeout", err)
				}
			})
		}

		t.Run("custom RoundTripper end-to-end", func(t *testing.T) {
			t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "5s")
			t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "5s")

			blocking := make(chan struct{})
			prov := newProviderWithCustomRT(t, timeoutRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body: &eofOnCancelReadCloser{
						ctx:     req.Context(),
						onBlock: func() { close(blocking) },
					},
					Request: req,
				}, nil
			}))

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				<-blocking
				cancel()
			}()

			var gotErr error
			for _, err := range prov.Stream(ctx, llm.CompletionRequest{
				Messages: []llm.Message{llm.UserText("ping")},
			}) {
				if err != nil {
					gotErr = err
					break
				}
			}
			if !errors.Is(gotErr, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", gotErr)
			}
			if errors.Is(gotErr, ErrLLMStreamIdleTimeout) {
				t.Fatalf("err = %v, must not misclassify parent cancel as idle timeout", gotErr)
			}
		})
	})

	t.Run("normal EOF controls succeed cleanly", func(t *testing.T) {
		t.Run("direct Read n > 0 with io.EOF", func(t *testing.T) {
			_, cancelReq := context.WithCancel(context.Background())
			defer cancelReq()

			rc := &idleTimeoutReadCloser{
				body:        &scriptedReadCloser{reads: []scriptedReadResult{{data: []byte("final"), err: io.EOF}}},
				parentCtx:   context.Background(),
				cancelReq:   cancelReq,
				idleTimeout: 5 * time.Second,
			}
			defer rc.Close()

			buf := make([]byte, 32)
			n, err := rc.Read(buf)
			if n != 5 || string(buf[:n]) != "final" || err != io.EOF {
				t.Fatalf("Read() = (%d %q, %v), want (5 \"final\", io.EOF)", n, string(buf[:n]), err)
			}
		})

		t.Run("direct Read 0 with io.EOF", func(t *testing.T) {
			_, cancelReq := context.WithCancel(context.Background())
			defer cancelReq()

			rc := &idleTimeoutReadCloser{
				body: &scriptedReadCloser{reads: []scriptedReadResult{
					{data: []byte("chunk"), err: nil},
					{data: nil, err: io.EOF},
				}},
				parentCtx:   context.Background(),
				cancelReq:   cancelReq,
				idleTimeout: 5 * time.Second,
			}
			defer rc.Close()

			buf := make([]byte, 32)
			n, err := rc.Read(buf)
			if n != 5 || string(buf[:n]) != "chunk" || err != nil {
				t.Fatalf("first Read() = (%d %q, %v), want (5 \"chunk\", nil)", n, string(buf[:n]), err)
			}
			n, err = rc.Read(buf)
			if n != 0 || err != io.EOF {
				t.Fatalf("second Read() = (%d, %v), want (0, io.EOF)", n, err)
			}
		})

		for _, tc := range []struct {
			name  string
			reads []scriptedReadResult
		}{
			{
				name:  "custom RoundTripper n > 0 with io.EOF",
				reads: []scriptedReadResult{{data: []byte(sseChunk + sseDone), err: io.EOF}},
			},
			{
				name: "custom RoundTripper 0 with io.EOF",
				reads: []scriptedReadResult{
					{data: []byte(sseChunk + sseDone), err: nil},
					{data: nil, err: io.EOF},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv("ARTEX_LLM_RESPONSE_HEADER_TIMEOUT", "5s")
				t.Setenv("ARTEX_LLM_STREAM_IDLE_TIMEOUT", "5s")

				prov := newProviderWithCustomRT(t, timeoutRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
						Body:       &scriptedReadCloser{reads: tc.reads},
						Request:    req,
					}, nil
				}))

				var text strings.Builder
				for ev, err := range prov.Stream(context.Background(), llm.CompletionRequest{
					Messages: []llm.Message{llm.UserText("ping")},
				}) {
					if err != nil {
						t.Fatalf("unexpected error: %v", err)
					}
					if ev.Type == llm.SETextDelta {
						text.WriteString(ev.Text)
					}
				}
				if text.String() != "hello" {
					t.Fatalf("text = %q, want %q", text.String(), "hello")
				}
			})
		}
	})
}
