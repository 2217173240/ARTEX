package tool

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestWebFetchBrokenEgressProxyFailsClosed(t *testing.T) {
	var targetHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("should not be reached directly"))
	}))
	defer targetSrv.Close()

	// Closed local proxy listener triggers connection refused (a proxyLikelyErr).
	deadProxy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadProxyURL := deadProxy.URL
	deadProxy.Close()

	// Abruptly closing TCP proxy triggers EOF (also a proxyLikelyErr).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	for _, tc := range []struct {
		name  string
		proxy string
	}{
		{"connection refused egress proxy", deadProxyURL},
		{"eof egress proxy", "http://" + ln.Addr().String()},
		{"invalid egress proxy URL", "://bad-proxy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := targetHits.Load()
			wf := NewWebFetch(WebFetchConfig{Proxy: tc.proxy})
			input, _ := json.Marshal(map[string]any{"url": targetSrv.URL + "/probe"})
			res, err := wf.Call(context.Background(), input, nil)
			if err != nil {
				t.Fatalf("Run returned unexpected Go error: %v", err)
			}
			if !res.IsError {
				t.Fatalf("expected tool error when egress proxy fails, got: %s", res.Flatten())
			}
			if targetHits.Load() != before {
				t.Fatalf("WebFetch fell back to direct dial despite Proxy=%q (targetHits %d -> %d)",
					tc.proxy, before, targetHits.Load())
			}
		})
	}
}

func TestWebFetchProxyFuncAndSocks5hMapping(t *testing.T) {
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.Header().Set("content-type", "text/html")
		_, _ = w.Write([]byte("<h1>Proxied OK</h1>"))
	}))
	defer proxySrv.Close()

	active := "http://127.0.0.1:1"
	wf := NewWebFetch(WebFetchConfig{
		ProxyFunc: func() (string, string) { return active, "" },
	})
	raw, _ := json.Marshal(map[string]any{"url": "http://example.invalid/test"})
	res1, err := wf.Call(context.Background(), raw, nil)
	if err != nil {
		t.Fatalf("first call error: %v", err)
	}
	if !res1.IsError {
		t.Fatalf("expected error on dead proxy, got: %s", res1.Flatten())
	}

	active = proxySrv.URL
	res2, err := wf.Call(context.Background(), raw, nil)
	if err != nil {
		t.Fatalf("second call error: %v", err)
	}
	if res2.IsError || proxyHits.Load() != 1 {
		t.Fatalf("expected ProxyFunc switch to hit working proxy once, hits=%d out=%s", proxyHits.Load(), res2.Flatten())
	}

	u, err := parseFetchProxyURL("socks5h://user:pass@127.0.0.1:1080")
	if err != nil || u.Scheme != "socks5" || u.Host != "127.0.0.1:1080" {
		t.Fatalf("parseFetchProxyURL socks5h=%v err=%v", u, err)
	}
}
