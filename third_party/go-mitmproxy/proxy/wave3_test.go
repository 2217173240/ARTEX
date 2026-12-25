package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/lqqyt2423/go-mitmproxy/cert"
)

func TestProxyCloseStopsAttackerListener(t *testing.T) {
	ca, err := cert.NewSelfSignCAMemory()
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewProxy(&Options{
		Addr:        "127.0.0.1:0",
		SslInsecure: true,
		NewCaFunc:   func() (cert.CA, error) { return ca, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	attackerDone := make(chan error, 1)
	go func() {
		attackerDone <- p.attacker.start()
	}()
	// Give attacker.start a moment to park in Accept().
	time.Sleep(20 * time.Millisecond)
	if err := p.Close(); err != nil {
		t.Fatalf("Close err=%v", err)
	}
	select {
	case <-attackerDone:
	case <-time.After(time.Second):
		t.Fatal("attacker.start did not exit after Proxy.Close()")
	}
}

func TestConnContextConcurrentCloseAndAssignNoRace(t *testing.T) {
	ca, err := cert.NewSelfSignCAMemory()
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewProxy(&Options{
		Addr:        "127.0.0.1:0",
		SslInsecure: true,
		NewCaFunc:   func() (cert.CA, error) { return ca, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 50 {
		c1, c2 := net.Pipe()
		defer c2.Close()
		s1, s2 := net.Pipe()
		defer s2.Close()
		wc := newWrapClientConn(c1, p)
		cc := newConnContext(wc, p)
		wc.connCtx = cc
		ws := &wrapServerConn{Conn: s1, proxy: p, connCtx: cc}
		sc := newServerConn()
		sc.Conn = ws

		var wg sync.WaitGroup
		wg.Add(4)
		go func() {
			defer wg.Done()
			_ = wc.Close()
		}()
		go func() {
			defer wg.Done()
			if !cc.setServerConn(sc) {
				_ = ws.Close()
			}
		}()
		go func() {
			defer wg.Done()
			cc.setClientTLS(true)
			cc.setCloseAfterResponse(true)
		}()
		go func() {
			defer wg.Done()
			_ = ws.Close()
		}()
		wg.Wait()
		// Server connection MUST be closed regardless of race interleaving.
		ws.closeMu.Lock()
		closed := ws.closed
		ws.closeMu.Unlock()
		if !closed {
			t.Fatal("serverConn leaked past wrapClientConn.Close()")
		}
	}
}

type failingDialerResponseWriter struct {
	header http.Header
	code   int
}

func (w *failingDialerResponseWriter) Header() http.Header         { return w.header }
func (w *failingDialerResponseWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *failingDialerResponseWriter) WriteHeader(c int)           { w.code = c }

func TestHandleWSSClosesServerConnOnDialError(t *testing.T) {
	ca, err := cert.NewSelfSignCAMemory()
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewProxy(&Options{
		Addr:        "127.0.0.1:0",
		SslInsecure: true,
		NewCaFunc:   func() (cert.CA, error) { return ca, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	// Upstream accepts TCP then immediately closes during TLS handshake so dialer.Dial fails.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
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
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	wc := newWrapClientConn(c1, p)
	cc := newConnContext(wc, p)
	wc.connCtx = cc

	req, err := http.NewRequest("GET", "https://"+ln.Addr().String()+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = ln.Addr().String()
	req = req.Clone(context.WithValue(req.Context(), connContextKey, cc))

	rw := &failingDialerResponseWriter{header: http.Header{}}
	if err := p.webSocketHandler.handleWSS(rw, req); err == nil {
		t.Fatal("expected dial error from handleWSS")
	}
	sc := cc.getServerConn()
	if sc == nil {
		t.Fatal("expected serverConn to be set")
	}
	ws := sc.Conn.(*wrapServerConn)
	ws.closeMu.Lock()
	closed := ws.closed
	ws.closeMu.Unlock()
	if !closed {
		t.Fatal("handleWSS leaked serverConn on dial error")
	}
}

func TestWebSocketHandlePreservesPipelinedBytes(t *testing.T) {
	// 1. Direct contract: connResponseWriter.Hijack preserves buffered bytes
	// from handle's bufio.Reader rather than replacing it with an empty reader.
	raw := bytes.NewBufferString("GET /ws HTTP/1.1\r\nHost: example\r\n\r\npipelined-bytes")
	br := bufio.NewReader(raw)
	if _, err := http.ReadRequest(br); err != nil {
		t.Fatal(err)
	}
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	rw := newConnResponseWriter(c1, br)
	_, hijacked, err := rw.Hijack()
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len("pipelined-bytes"))
	if _, err := io.ReadFull(hijacked.Reader, got); err != nil || string(got) != "pipelined-bytes" {
		t.Fatalf("hijacked reader lost pipelined bytes: got=%q err=%v", got, err)
	}

	// 2. End-to-end RFC 6455 upgrade + frame echo through webSocketHandler.handle.
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srvLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srvLn.Close()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		mt, msg, err := ws.ReadMessage()
		if err != nil {
			return
		}
		_ = ws.WriteMessage(mt, msg)
	})}
	go srv.Serve(srvLn)
	defer srv.Close()

	ca, _ := cert.NewSelfSignCAMemory()
	p, _ := NewProxy(&Options{Addr: "127.0.0.1:0", SslInsecure: true, NewCaFunc: func() (cert.CA, error) { return ca, nil }})

	serverConn, err := net.Dial("tcp", srvLn.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer serverConn.Close()
	clientEnd, proxyEnd := net.Pipe()
	defer clientEnd.Close()
	defer proxyEnd.Close()

	wc := newWrapClientConn(proxyEnd, p)
	cc := newConnContext(wc, p)
	wc.connCtx = cc
	f := newFlow()
	f.ConnContext = cc

	done := make(chan error, 1)
	go func() {
		done <- p.webSocketHandler.handle(serverConn, wc, f)
	}()

	wsKey := base64.StdEncoding.EncodeToString([]byte("the sample nonce"))
	upgrade := fmt.Sprintf("GET / HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", srvLn.Addr().String(), wsKey)
	if _, err := clientEnd.Write([]byte(upgrade)); err != nil {
		t.Fatal(err)
	}
	respBuf := bufio.NewReader(clientEnd)
	resp, err := http.ReadResponse(respBuf, nil)
	if err != nil {
		t.Fatalf("read upgrade resp: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	mask := []byte{1, 2, 3, 4}
	payload := []byte("ping")
	frame := []byte{0x81, 0x80 | byte(len(payload))}
	frame = append(frame, mask...)
	for i, b := range payload {
		frame = append(frame, b^mask[i%4])
	}
	if _, err := clientEnd.Write(frame); err != nil {
		t.Fatal(err)
	}
	_ = clientEnd.SetReadDeadline(time.Now().Add(time.Second))
	head := make([]byte, 2)
	if _, err := io.ReadFull(respBuf, head); err != nil {
		t.Fatalf("did not receive echoed frame: %v", err)
	}
	echo := make([]byte, int(head[1]&0x7f))
	if _, err := io.ReadFull(respBuf, echo); err != nil || string(echo) != "ping" {
		t.Fatalf("echo=%q err=%v", echo, err)
	}
	_ = clientEnd.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
	}
	_ = tls.Client
}

type testSSEAddon struct {
	BaseAddon
	events int
	ended  int
	last   string
}

func (a *testSSEAddon) SSEMessage(f *Flow) {
	a.events++
	if f.SSE != nil && len(f.SSE.Events) > 0 {
		a.last = f.SSE.Events[len(f.SSE.Events)-1].Data
	}
}
func (a *testSSEAddon) SSEEnd(*Flow) { a.ended++ }

type singleReadEOF struct {
	data []byte
	done bool
}

func (r *singleReadEOF) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	n := copy(p, r.data)
	return n, io.EOF
}

func TestSSEReaderSingleReadEOFAndCompaction(t *testing.T) {
	p, err := NewProxy(&Options{Addr: "127.0.0.1:0", SslInsecure: true, NewCaFunc: func() (cert.CA, error) { return cert.NewSelfSignCAMemory() }})
	if err != nil {
		t.Fatal(err)
	}
	addon := &testSSEAddon{}
	p.AddAddon(addon)
	req, _ := http.NewRequest("GET", "https://sse.example/stream", nil)
	f := newFlow()
	f.Request = newRequest(req)
	f.ConnContext = &ConnContext{proxy: p}
	f.SSE = newSSEData()

	sr := newSSEReader(f, &singleReadEOF{data: []byte("data: one-shot")}).(*sseReader)
	// Match attacker's 32 KiB read buffer so bufio.Reader passes (n, io.EOF) straight through.
	buf := make([]byte, 32*1024)
	n, err := sr.Read(buf)
	if n == 0 || err != io.EOF {
		t.Fatalf("Read=(%d,%v)", n, err)
	}
	if addon.events != 1 || addon.last != "one-shot" || addon.ended != 1 {
		t.Fatalf("single-read EOF missed flush/end: events=%d last=%q ended=%d", addon.events, addon.last, addon.ended)
	}

	// Verify split \n | \n across reads and buffer compaction.
	f2 := newFlow()
	f2.Request = newRequest(req)
	f2.ConnContext = &ConnContext{proxy: p}
	f2.SSE = newSSEData()
	addon2 := &testSSEAddon{}
	p2, _ := NewProxy(&Options{Addr: "127.0.0.1:0", SslInsecure: true, NewCaFunc: func() (cert.CA, error) { return cert.NewSelfSignCAMemory() }})
	p2.AddAddon(addon2)
	f2.ConnContext.proxy = p2
	pr, pw := io.Pipe()
	sr2 := newSSEReader(f2, pr).(*sseReader)
	go func() {
		_, _ = pw.Write([]byte("data: alpha\n"))
		time.Sleep(10 * time.Millisecond)
		_, _ = pw.Write([]byte("\ndata: beta\n\n"))
		_ = pw.Close()
	}()
	out, err := io.ReadAll(sr2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, []byte("data: alpha\n\ndata: beta\n\n")) {
		t.Fatalf("unexpected passthrough bytes: %q", out)
	}
	if addon2.events != 2 || addon2.last != "beta" || addon2.ended != 1 {
		t.Fatalf("split SSE failed: events=%d last=%q ended=%d", addon2.events, addon2.last, addon2.ended)
	}
	if len(sr2.buffer) != 0 {
		t.Fatalf("expected compacted empty buffer, got len=%d", len(sr2.buffer))
	}
	// Verify bounded retention.
	for i := range 300 {
		f2.SSE.addEvent(&SSEEvent{Data: fmt.Sprintf("e-%d", i)})
	}
	if len(f2.SSE.Events) > maxRetainedStreamItems {
		t.Fatalf("SSE.Events grew unbounded: %d", len(f2.SSE.Events))
	}
	if f2.SSE.Events[len(f2.SSE.Events)-1].Data != "e-299" {
		t.Fatalf("latest SSE event lost: %q", f2.SSE.Events[len(f2.SSE.Events)-1].Data)
	}
	ws := newWebSocketData()
	for i := range 300 {
		ws.addMessage(websocket.TextMessage, []byte(fmt.Sprintf("m-%d", i)), true)
	}
	if len(ws.Messages) > maxRetainedStreamItems {
		t.Fatalf("WebSocket.Messages grew unbounded: %d", len(ws.Messages))
	}
	if string(ws.Messages[len(ws.Messages)-1].Content) != "m-299" {
		t.Fatalf("latest WS message lost: %q", ws.Messages[len(ws.Messages)-1].Content)
	}
	_ = strings.TrimSpace
}
