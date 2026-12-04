package mcphttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNegotiatedProtocol(t *testing.T) {
	for _, tc := range []struct {
		input  string
		legacy bool
		want   string
	}{
		{`{"protocolVersion":"2025-06-18"}`, false, "2025-06-18"},
		{`{"protocolVersion":"2025-03-26"}`, false, "2025-03-26"},
		{`{"protocolVersion":"2024-11-05"}`, true, "2024-11-05"},
		{`{"protocolVersion":"2025-06-18"}`, true, ""},
		{`{"protocolVersion":"2024-11-05"}`, false, ""},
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
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"t","version":"0"}}}`, req.ID)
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
