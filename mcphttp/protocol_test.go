package mcphttp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestNegotiatedProtocol(t *testing.T) {
	for _, tc := range []struct {
		input  string
		legacy bool
		want   string
	}{
		{`{"protocolVersion":"` + ProtocolVersion + `"}`, false, ProtocolVersion},
		{`{"protocolVersion":"2025-03-26"}`, false, "2025-03-26"},
		{`{"protocolVersion":"` + LegacySSEProtocolVersion + `"}`, true, LegacySSEProtocolVersion},
		{`{"protocolVersion":"` + ProtocolVersion + `"}`, true, ""},
		{`{"protocolVersion":"` + LegacySSEProtocolVersion + `"}`, false, ""},
		{`{"protocolVersion":"2025-11-25"}`, false, ""},
		{`{"protocolVersion":123}`, false, ""},
		{`{"protocolVersion":null}`, false, ""},
		{`{"protocolVersion":""}`, false, ""},
		{`{}`, false, ""},
		{`null`, false, ""},
		{`[]`, false, ""},
		{`{`, false, ""},
		{``, false, ""},
	} {
		t.Run(tc.input, func(t *testing.T) {
			got, err := negotiatedProtocol(json.RawMessage(tc.input), tc.legacy)
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestStreamableClientHostOverrideAcrossSession(t *testing.T) {
	type observed struct {
		method string
		host   string
		header string
	}
	var seen []observed
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := r.Method
		var req rpcRequest
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&req)
			method = req.Method
		}
		seen = append(seen, observed{method: method, host: r.Host, header: r.Header.Get("X-MCP-Test")})
		w.Header().Set("Content-Type", "application/json")
		switch method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "session-1")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"`+ProtocolVersion+`","capabilities":{},"serverInfo":{"name":"t","version":"0"}}}`, req.ID)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":[{"name":"echo","inputSchema":{"type":"object"}}]}}`, req.ID)
		case "tools/call":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"content":[{"type":"text","text":"ok"}]}}`, req.ID)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := New(context.Background(), "t", srv.URL, map[string]string{
		"Host":       "127.0.0.1:9876",
		"X-MCP-Test": "header-preserved",
	}, false)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := c.Tools(context.Background()); err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	if got, err := c.Call(context.Background(), "echo", map[string]any{}); err != nil || got != "ok" {
		t.Fatalf("tools/call = %q, %v", got, err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	wantMethods := []string{"initialize", "notifications/initialized", "tools/list", "tools/call", http.MethodDelete}
	if len(seen) != len(wantMethods) {
		t.Fatalf("requests = %+v, want %d methods", seen, len(wantMethods))
	}
	for i, want := range wantMethods {
		if seen[i].method != want {
			t.Errorf("request %d method = %q, want %q", i, seen[i].method, want)
		}
		if seen[i].host != "127.0.0.1:9876" {
			t.Errorf("%s Host = %q, want override", seen[i].method, seen[i].host)
		}
		if seen[i].header != "header-preserved" {
			t.Errorf("%s X-MCP-Test = %q", seen[i].method, seen[i].header)
		}
	}
}

func TestReadSSEEndpointRejectsUserinfoAndOffOrigin(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		base string
		want string
		ok   bool
	}{
		{
			name: "relative path on valid base",
			raw:  "event: endpoint\ndata: /msg?session=1\n\n",
			base: "https://127.0.0.1:8443/sse",
			want: "https://127.0.0.1:8443/msg?session=1",
			ok:   true,
		},
		{
			name: "reject explicit userinfo in endpoint",
			raw:  "event: endpoint\ndata: https://user:secret@127.0.0.1:8443/msg\n\n",
			base: "https://127.0.0.1:8443/sse",
		},
		{
			name: "reject protocol-relative userinfo in endpoint",
			raw:  "event: endpoint\ndata: //user:secret@127.0.0.1:8443/msg\n\n",
			base: "https://127.0.0.1:8443/sse",
		},
		{
			name: "reject userinfo in base",
			raw:  "event: endpoint\ndata: /msg?session=1\n\n",
			base: "https://user:secret@127.0.0.1:8443/sse",
		},
		{
			name: "reject off-origin endpoint",
			raw:  "event: endpoint\ndata: https://evil.example/msg\n\n",
			base: "https://127.0.0.1:8443/sse",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readSSEEndpoint(bufio.NewReader(strings.NewReader(tc.raw)), tc.base)
			if tc.ok {
				if err != nil || got != tc.want {
					t.Fatalf("got (%q, %v), want (%q, nil)", got, err, tc.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error, got %q", got)
			}
		})
	}
}

func TestProtocolHeadersOverrideCustomHeaders(t *testing.T) {
	type captured struct {
		method      string
		contentType string
		accept      string
		sessionID   string
		proto       string
		custom      string
	}
	var mu sync.Mutex
	var seen []captured

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := captured{
			method:      r.Method,
			contentType: r.Header.Get("Content-Type"),
			accept:      r.Header.Get("Accept"),
			sessionID:   r.Header.Get("Mcp-Session-Id"),
			proto:       r.Header.Get("MCP-Protocol-Version"),
			custom:      r.Header.Get("X-Custom-Auth"),
		}
		if r.Method == http.MethodDelete {
			mu.Lock()
			seen = append(seen, c)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		c.method = req.Method
		mu.Lock()
		seen = append(seen, c)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "server-session-1")
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"`+ProtocolVersion+`","capabilities":{}}}`, req.ID)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":[]}}`, req.ID)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := New(context.Background(), "proto-test", srv.URL, map[string]string{
		"Content-Type":         "text/plain",
		"Accept":               "text/plain",
		"Mcp-Session-Id":       "forged-session",
		"MCP-Protocol-Version": "1999-01-01",
		"X-Custom-Auth":        "kept",
	}, false)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := c.Tools(context.Background()); err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if len(seen) != 4 {
		t.Fatalf("seen = %+v, want 4 requests", seen)
	}
	if seen[0].sessionID != "" || seen[0].proto != "" {
		t.Fatalf("initialize leaked forged headers: %+v", seen[0])
	}
	for _, s := range seen[:3] {
		if s.contentType != "application/json" || s.accept != "application/json, text/event-stream" || s.custom != "kept" {
			t.Fatalf("POST protocol headers wrong: %+v", s)
		}
	}
	for _, s := range seen[1:] {
		if s.sessionID != "server-session-1" || s.proto != ProtocolVersion || s.custom != "kept" {
			t.Fatalf("post-init protocol headers wrong: %+v", s)
		}
	}
}

func TestDecodeRPCResponseStrictEnvelope(t *testing.T) {
	badPayloads := []struct {
		name    string
		payload string
	}{
		{"missing jsonrpc version", `{"id":1,"result":{"tools":[]}}`},
		{"wrong jsonrpc version", `{"jsonrpc":"1.0","id":1,"result":{"tools":[]}}`},
		{"both result and error", `{"jsonrpc":"2.0","id":1,"result":{},"error":{"code":-1,"message":"boom"}}`},
		{"neither result nor error", `{"jsonrpc":"2.0","id":1}`},
	}
	for _, tc := range badPayloads {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := decodeRPCResponse([]byte(tc.payload), 1); err == nil {
				t.Fatalf("decodeRPCResponse(%s) expected error, got nil", tc.payload)
			}
			sse := "event: message\ndata: " + tc.payload + "\n\n"
			if _, err := parseSSE(strings.NewReader(sse), 1); err == nil {
				t.Fatalf("parseSSE(%s) expected error, got nil", tc.name)
			}
		})
	}
}

func TestLegacySSEHeadersAndMalformedEnvelope(t *testing.T) {
	var sawHeaders []struct {
		method      string
		contentType string
		proto       string
		custom      string
	}
	var mu sync.Mutex
	var sseWrite func(string)
	sseReady := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sse" {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			fmt.Fprint(w, "event: endpoint\ndata: /messages\n\n")
			flusher.Flush()
			ch := make(chan string, 8)
			mu.Lock()
			sseWrite = func(msg string) { ch <- msg }
			mu.Unlock()
			close(sseReady)
			for {
				select {
				case <-r.Context().Done():
					return
				case msg := <-ch:
					fmt.Fprintf(w, "event: message\ndata: %s\n\n", msg)
					flusher.Flush()
				}
			}
		}
		if r.URL.Path == "/messages" {
			<-sseReady
			var req struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			mu.Lock()
			sawHeaders = append(sawHeaders, struct {
				method      string
				contentType string
				proto       string
				custom      string
			}{
				method:      req.Method,
				contentType: r.Header.Get("Content-Type"),
				proto:       r.Header.Get("MCP-Protocol-Version"),
				custom:      r.Header.Get("X-Custom-Auth"),
			})
			emit := sseWrite
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			switch req.Method {
			case "initialize":
				emit(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"`+LegacySSEProtocolVersion+`","capabilities":{}}}`, req.ID))
			case "tools/list":
				// Deliberately missing "jsonrpc": "2.0" — must fail immediately rather than hanging.
				emit(fmt.Sprintf(`{"id":%d,"result":{"tools":[]}}`, req.ID))
			}
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c, err := NewSSE(context.Background(), "sse-test", srv.URL+"/sse", map[string]string{
		"Content-Type":         "text/plain",
		"MCP-Protocol-Version": "1999-01-01",
		"X-Custom-Auth":        "kept",
	}, false)
	if err != nil {
		t.Fatalf("NewSSE: %v", err)
	}
	defer c.Close()

	if _, err := c.Tools(context.Background()); err == nil {
		t.Fatal("expected malformed JSON-RPC envelope over legacy SSE to fail")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(sawHeaders) < 3 {
		t.Fatalf("expected >=3 legacy SSE POSTs, got %+v", sawHeaders)
	}
	if sawHeaders[0].contentType != "application/json" || sawHeaders[0].proto != "" || sawHeaders[0].custom != "kept" {
		t.Fatalf("legacy initialize headers wrong: %+v", sawHeaders[0])
	}
	for _, h := range sawHeaders[1:] {
		if h.contentType != "application/json" || h.proto != LegacySSEProtocolVersion || h.custom != "kept" {
			t.Fatalf("legacy post-init headers wrong: %+v", h)
		}
	}
}
