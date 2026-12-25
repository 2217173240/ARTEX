package mcp

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"
)

type nopCloser struct{}

func (nopCloser) Close() error { return nil }

func TestClientAliveTransitionsFalseOnTransportClose(t *testing.T) {
	srvR, cliW := io.Pipe()
	cliR, srvW := io.Pipe()
	defer srvR.Close()
	defer cliW.Close()
	defer cliR.Close()

	go func() {
		dec := json.NewDecoder(srvR)
		var req rpcRequest
		if err := dec.Decode(&req); err != nil {
			return
		}
		_ = json.NewEncoder(srvW).Encode(rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  json.RawMessage(`{"protocolVersion":"2024-11-05"}`),
		})
		_, _ = io.Copy(io.Discard, srvR)
	}()

	cl, err := newClientWithConn(context.Background(), "srv", cliR, cliW, nopCloser{})
	if err != nil {
		t.Fatalf("newClientWithConn: %v", err)
	}
	if !cl.Alive() {
		t.Fatal("expected connected client to report Alive() == true")
	}

	_ = srvW.Close()
	deadline := time.Now().Add(2 * time.Second)
	for cl.Alive() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if cl.Alive() {
		t.Fatal("expected client to report Alive() == false after transport EOF")
	}
}
