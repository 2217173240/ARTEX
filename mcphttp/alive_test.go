package mcphttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestClientAliveFalseAfterStreamableSession404(t *testing.T) {
	var expired atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch req.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", "sess-1")
			_ = json.NewEncoder(w).Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result:  json.RawMessage(`{"protocolVersion":"2025-06-18"}`),
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		default:
			if expired.Load() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result:  json.RawMessage(`{"tools":[]}`),
			})
		}
	}))
	defer srv.Close()

	cl, err := New(context.Background(), "srv", srv.URL, nil, false)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer cl.Close()
	if !cl.Alive() {
		t.Fatal("expected fresh Streamable HTTP client to be Alive")
	}

	expired.Store(true)
	if _, err := cl.Tools(context.Background()); err == nil {
		t.Fatal("expected 404 session expiry error")
	}
	if cl.Alive() {
		t.Fatal("expected Streamable HTTP client to report Alive() == false after session 404")
	}
}
