package mcphttp

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckDialAddressSSRF(t *testing.T) {
	t.Setenv("ARTEX_MCP_ALLOW_LOCAL", "")

	blockedAlways := []struct {
		name string
		addr string
	}{
		{"aws metadata v4", "169.254.169.254:80"},
		{"azure wireserver metadata v4", "168.63.129.16:80"},
		{"alibaba metadata v4", "100.100.100.200:80"},
		{"aws metadata v6", "[fd00:ec2::254]:80"},
		{"mapped metadata v4", "[::ffff:169.254.169.254]:80"},
		{"mapped alibaba metadata", "[::ffff:100.100.100.200]:80"},
		{"link-local v4", "169.254.10.5:443"},
		{"link-local v6", "[fe80::1]:443"},
		{"link-local v6 zone", "[fe80::1%en0]:443"},
		{"multicast v4", "224.0.0.1:80"},
		{"multicast v6", "[ff02::1]:80"},
		{"unspecified v4", "0.0.0.0:80"},
		{"unspecified v6", "[::]:80"},
		{"mapped unspecified v4", "[::ffff:0.0.0.0]:80"},
		{"nat64 well-known", "[64:ff9b::169.254.169.254]:80"},
		{"nat64 local-use", "[64:ff9b:1::127.0.0.1]:80"},
		{"unparseable address", "not-an-ip:80"},
	}
	for _, tc := range blockedAlways {
		for _, allowLoop := range []bool{false, true} {
			if err := checkDialAddress(tc.addr, allowLoop); err == nil {
				t.Errorf("%s (%s) allowLoop=%v: expected block, got nil", tc.name, tc.addr, allowLoop)
			}
		}
	}

	// Loopback must be blocked when configured URL is non-loopback (DNS rebinding),
	// and allowed only when configured URL explicitly targets loopback/localhost.
	for _, loopAddr := range []string{"127.0.0.1:8080", "127.0.0.42:8080", "[::1]:8080", "[::ffff:127.0.0.1]:8080"} {
		if err := checkDialAddress(loopAddr, false); err == nil {
			t.Errorf("loopback %s with allowLoopback=false: expected block, got nil", loopAddr)
		}
		if err := checkDialAddress(loopAddr, true); err != nil {
			t.Errorf("loopback %s with allowLoopback=true: expected allow, got %v", loopAddr, err)
		}
	}

	// Public and operator LAN addresses are permitted.
	for _, okAddr := range []string{"93.184.216.34:443", "10.0.1.5:8080", "192.168.1.10:3000", "[2001:db8::1]:443"} {
		if err := checkDialAddress(okAddr, false); err != nil {
			t.Errorf("allowed addr %s rejected: %v", okAddr, err)
		}
	}

	// Explicit operator opt-in permits loopback on non-loopback hostnames, but
	// must NEVER bypass cloud metadata, link-local, multicast, unspecified, or NAT64.
	t.Setenv("ARTEX_MCP_ALLOW_LOCAL", "1")
	for _, tc := range blockedAlways {
		if err := checkDialAddress(tc.addr, false); err == nil {
			t.Errorf("ARTEX_MCP_ALLOW_LOCAL=1 must still block %s (%s), got nil", tc.name, tc.addr)
		}
	}
	for _, loopAddr := range []string{"127.0.0.1:8080", "[::1]:8080"} {
		if err := checkDialAddress(loopAddr, false); err != nil {
			t.Errorf("ARTEX_MCP_ALLOW_LOCAL=1 should allow loopback %s, got %v", loopAddr, err)
		}
	}
}

func TestIsExplicitLoopbackURL(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"http://localhost:8080/mcp", true},
		{"https://LOCALHOST./sse", true},
		{"http://127.0.0.1:3000/mcp", true},
		{"http://127.0.1.1:3000/mcp", true},
		{"http://[::1]:3000/mcp", true},
		{"http://mcp.example.com/mcp", false},
		{"http://10.0.0.5:3000/mcp", false},
		{"http://169.254.169.254/latest", false},
		{"", false},
	} {
		if got := isExplicitLoopbackURL(tc.url); got != tc.want {
			t.Errorf("isExplicitLoopbackURL(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func TestSSRFDialerBlocksRebindingAndAllowsLocalhost(t *testing.T) {
	t.Setenv("ARTEX_MCP_ALLOW_LOCAL", "")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var accepted atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			conn.Close()
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Non-loopback configured URL resolving to 127.0.0.1 must be blocked before connect().
	rebindTr := newSSRFTransport("https://evil.example/mcp", false)
	if _, err := rebindTr.DialContext(ctx, "tcp", ln.Addr().String()); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("expected loopback dial block for non-loopback host, got %v", err)
	}
	if accepted.Load() != 0 {
		t.Fatalf("blocked dial reached listener (%d accepted)", accepted.Load())
	}

	// Explicit localhost / 127.0.0.1 configured URLs must connect cleanly.
	for _, localURL := range []string{"http://localhost/mcp", "http://127.0.0.1/mcp"} {
		localTr := newSSRFTransport(localURL, false)
		conn, err := localTr.DialContext(ctx, "tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("explicit local URL %s dial failed: %v", localURL, err)
		}
		conn.Close()
	}

	// End-to-end Streamable HTTP initialize works against localhost/127.0.0.1 httptest server.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.ID == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  json.RawMessage(`{"protocolVersion":"` + ProtocolVersion + `","capabilities":{},"serverInfo":{"name":"local-mcp","version":"1"}}`),
		})
	}))
	defer srv.Close()

	c, err := New(ctx, "local", srv.URL, nil, false)
	if err != nil {
		t.Fatalf("New against local httptest server failed: %v", err)
	}
	c.Close()

	ln.Close()
	<-done
}
