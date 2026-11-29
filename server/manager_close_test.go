package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Autumn-27/artex/enrich"
)

func TestManagerCloseDrainsEnrichWithoutDeadlock(t *testing.T) {
	reqStarted := make(chan struct{})
	releaseReq := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-reqStarted:
		default:
			close(reqStarted)
		}
		select {
		case <-releaseReq:
		case <-time.After(3 * time.Second):
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	m := &Manager{globalProxy: srv.URL}
	m.enrich = enrich.New(nil, m.ProxyAddr, 1)

	// Lazily start enrich while m.ProxyAddr() (which acquires m.mu.RLock) is used.
	m.enrich.ProbeSite(1, "http://example.invalid/probe")

	select {
	case <-reqStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for enrich probe to reach proxy")
	}

	closeErr := make(chan error, 1)
	go func() {
		closeErr <- m.Close()
	}()

	// Allow m.Close() to enter enrich.Close() (wg.Wait), then verify m.ProxyAddr()
	// can still acquire m.mu.RLock() without deadlocking against m.Close().
	time.Sleep(20 * time.Millisecond)

	proxyDone := make(chan string, 1)
	go func() {
		proxyDone <- m.ProxyAddr()
	}()

	select {
	case got := <-proxyDone:
		if got != srv.URL {
			t.Fatalf("ProxyAddr() = %q, want %q", got, srv.URL)
		}
	case <-time.After(2 * time.Second):
		close(releaseReq)
		t.Fatal("ProxyAddr deadlocked while Manager.Close was waiting for enrich")
	}

	close(releaseReq)
	select {
	case err := <-closeErr:
		if err != nil {
			t.Fatalf("Manager.Close() = %v, want nil", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Manager.Close() to drain enrich")
	}
}
