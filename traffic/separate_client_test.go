package traffic

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

func TestPlainHTTPKeepAliveRoutesEachHostToItsOwnUpstream(t *testing.T) {
	var mu sync.Mutex
	var hitsA, hitsB []string

	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hitsA = append(hitsA, r.Host+"|"+r.Header.Get("Cookie"))
		mu.Unlock()
		_, _ = io.WriteString(w, "resp-A")
	}))
	defer srvA.Close()

	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hitsB = append(hitsB, r.Host+"|"+r.Header.Get("Cookie"))
		mu.Unlock()
		_, _ = io.WriteString(w, "resp-B")
	}))
	defer srvB.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	tr, err := Open(t.TempDir(), addr)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()

	errCh := make(chan error, 1)
	go func() { errCh <- tr.Start() }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr == nil {
			_ = c.Close()
			break
		}
		select {
		case startErr := <-errCh:
			t.Fatalf("proxy exited early: %v", startErr)
		default:
			time.Sleep(25 * time.Millisecond)
		}
	}

	proxyURL, err := url.Parse(tr.ProxyAddr())
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy:           http.ProxyURL(proxyURL),
			MaxIdleConns:    1,
			MaxConnsPerHost: 1,
		},
	}
	defer client.CloseIdleConnections()

	reqA, _ := http.NewRequest(http.MethodGet, srvA.URL+"/a", nil)
	reqA.Header.Set("Cookie", "session=alpha")
	respA, err := client.Do(reqA)
	if err != nil {
		t.Fatal(err)
	}
	bodyA, _ := io.ReadAll(respA.Body)
	respA.Body.Close()
	if string(bodyA) != "resp-A" {
		t.Fatalf("bodyA=%q, want resp-A", bodyA)
	}

	// Reuses the same keep-alive proxy connection for a different plain-HTTP upstream host.
	reqB, _ := http.NewRequest(http.MethodGet, srvB.URL+"/b", nil)
	reqB.Header.Set("Cookie", "session=beta")
	respB, err := client.Do(reqB)
	if err != nil {
		t.Fatal(err)
	}
	bodyB, _ := io.ReadAll(respB.Body)
	respB.Body.Close()
	if string(bodyB) != "resp-B" {
		t.Fatalf("bodyB=%q, want resp-B", bodyB)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(hitsA) != 1 || len(hitsB) != 1 {
		t.Fatalf("unexpected hit counts: hitsA=%v hitsB=%v", hitsA, hitsB)
	}
	if hitsA[0] != stringsTrimHTTP(srvA.URL)+"|session=alpha" {
		t.Fatalf("hitsA=%v", hitsA)
	}
	if hitsB[0] != stringsTrimHTTP(srvB.URL)+"|session=beta" {
		t.Fatalf("hitsB=%v", hitsB)
	}
}

func stringsTrimHTTP(raw string) string {
	u, _ := url.Parse(raw)
	return u.Host
}
