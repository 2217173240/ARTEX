package enrich

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestEngineCloseWithoutEnqueueIsLazyAndRaceFree(t *testing.T) {
	e := New(nil, nil, 0)
	if e.workers != 4 {
		t.Fatalf("expected default workers=4, got %d", e.workers)
	}
	e.mu.Lock()
	startedBefore := e.started
	resolvBefore := e.resolv
	e.mu.Unlock()
	if startedBefore || resolvBefore != nil {
		t.Fatalf("expected lazy startup before enqueue, started=%v resolv=%v", startedBefore, resolvBefore)
	}

	e.Close()
	e.Close() // idempotent

	e.mu.Lock()
	startedAfter := e.started
	resolvAfter := e.resolv
	closed := e.isClosed
	e.mu.Unlock()
	if startedAfter || resolvAfter != nil || !closed {
		t.Fatalf("expected closed without starting workers, started=%v resolv=%v closed=%v", startedAfter, resolvAfter, closed)
	}
}

func TestEngineLazyStartProcessesJobAndStopsCleanly(t *testing.T) {
	hit := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case hit <- r.URL.Path:
		default:
		}
		_, _ = w.Write([]byte("<title>ok</title>"))
	}))
	defer srv.Close()

	e := New(nil, nil, 2)
	e.mu.Lock()
	startedBefore := e.started
	e.mu.Unlock()
	if startedBefore {
		t.Fatal("expected workers not started before enqueue")
	}

	e.ProbeSite(1, srv.URL+"/probe")

	select {
	case path := <-hit:
		if path != "/probe" {
			t.Fatalf("unexpected request path %q", path)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for lazily started worker to process HTTP probe")
	}

	e.mu.Lock()
	startedAfter := e.started
	e.mu.Unlock()
	if !startedAfter {
		t.Fatal("expected workers to be marked started after enqueue")
	}

	e.Close()
}

func TestEngineEnqueueAfterCloseIsNoOp(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	e := New(nil, nil, 2)
	e.Close()

	e.ProbeSite(1, srv.URL)
	e.ResolveDomain(2, "example.com")

	e.mu.Lock()
	started := e.started
	resolv := e.resolv
	e.mu.Unlock()
	if started || resolv != nil {
		t.Fatalf("expected no lazy start after Close, started=%v resolv=%v", started, resolv)
	}
	if got := len(e.jobs); got != 0 {
		t.Fatalf("expected empty queue after Close, got %d", got)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("expected 0 HTTP hits after Close, got %d", got)
	}
}

func TestEngineConcurrentEnqueueAndClose(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	for iter := 0; iter < 10; iter++ {
		e := New(nil, nil, 2)
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id int64) {
				defer wg.Done()
				e.ProbeSite(id, srv.URL)
			}(int64(g + 1))
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.Close()
		}()
		wg.Wait()
		e.Close()
	}
}

func TestEngineCooldownIsBounded(t *testing.T) {
	e := New(nil, nil, 1)
	defer e.Close()
	for i := int64(1); i <= maxCooldownEntries+250; i++ {
		if skipped := e.onCooldown(job{kind: jobHTTP, id: i}); skipped {
			t.Fatalf("first run of id %d was unexpectedly skipped", i)
		}
	}
	e.coolMu.Lock()
	size := len(e.cool)
	e.coolMu.Unlock()
	if size > maxCooldownEntries {
		t.Fatalf("cooldown map grew unbounded: got %d, max %d", size, maxCooldownEntries)
	}
}

func TestEngineHTTPProbeRejectsUnsafeTargetsAndInvalidProxy(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Invalid proxy must fail closed (must not fall back to direct dial).
	eBadProxy := New(nil, func() string { return "ftp://invalid-proxy:21" }, 1)
	defer eBadProxy.Close()
	eBadProxy.doHTTP(1, srv.URL)
	if hits.Load() != 0 {
		t.Fatalf("invalid proxy fell back to direct request (%d hits)", hits.Load())
	}

	// Non-http(s) and cloud metadata targets must be rejected before dialing.
	e := New(nil, nil, 1)
	defer e.Close()
	for _, badURL := range []string{
		"file:///etc/passwd",
		"gopher://127.0.0.1:6379/_INFO",
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.200/latest/meta-data/",
		"http://168.63.129.16/machine/",
		"http://[fd00:ec2::254]/latest/",
		"http://[64:ff9b::169.254.169.254]/",
	} {
		e.doHTTP(2, badURL)
	}
}

func TestHTTPProxyPolicyUsesOneSnapshotPerRequest(t *testing.T) {
	var proxyRequests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyRequests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer proxy.Close()
	var reads int
	engine := New(nil, func() string {
		reads++
		if reads == 1 {
			return proxy.URL
		}
		return "invalid"
	}, 1)
	defer engine.Close()
	engine.doHTTP(1, "http://asset.invalid/")
	engine.doHTTP(2, "http://asset.invalid/")
	if reads != 2 || proxyRequests.Load() != 1 {
		t.Fatalf("two requests read the proxy %d times and sent %d requests through it", reads, proxyRequests.Load())
	}
}
