package helper

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/url"
	"testing"
	"time"
)

func TestReaderToBufferExactLimitAndOverflow(t *testing.T) {
	const limit = 1024
	exact := bytes.Repeat([]byte("e"), limit)
	buf, rem, err := ReaderToBuffer(bytes.NewReader(exact), limit)
	if err != nil {
		t.Fatal(err)
	}
	if buf == nil || rem != nil || !bytes.Equal(buf, exact) {
		t.Fatalf("exact-limit body should stay buffered: buf=%v rem=%v len=%d", buf != nil, rem != nil, len(buf))
	}

	over := bytes.Repeat([]byte("o"), limit+1)
	buf, rem, err = ReaderToBuffer(bytes.NewReader(over), limit)
	if err != nil {
		t.Fatal(err)
	}
	if buf != nil || rem == nil {
		t.Fatalf("limit+1 body should stream: buf=%v rem=%v", buf != nil, rem != nil)
	}
	got, err := io.ReadAll(rem)
	if err != nil || !bytes.Equal(got, over) {
		t.Fatalf("streamed reader lost bytes: err=%v len=%d", err, len(got))
	}

	zeroBuf, zeroRem, err := ReaderToBuffer(bytes.NewReader(exact), 0)
	if err != nil || zeroBuf != nil || zeroRem == nil {
		t.Fatalf("limit=0 should stream: err=%v buf=%v rem=%v", err, zeroBuf != nil, zeroRem != nil)
	}
}

func TestSOCKS5hSchemeHandledAsSOCKS5(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		read := func(n int) ([]byte, error) { b := make([]byte, n); _, err := io.ReadFull(c, b); return b, err }
		h, err := read(2)
		if err != nil {
			done <- err
			return
		}
		if _, err = read(int(h[1])); err != nil {
			done <- err
			return
		}
		_, _ = c.Write([]byte{5, 0})
		h, err = read(4)
		if err != nil {
			done <- err
			return
		}
		if h[3] == 3 {
			l, err := read(1)
			if err != nil {
				done <- err
				return
			}
			if _, err := read(int(l[0]) + 2); err != nil {
				done <- err
				return
			}
		} else if _, err := read(6); err != nil {
			done <- err
			return
		}
		_, _ = c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80})
		_, _ = c.Write([]byte("ok"))
		done <- nil
	}()
	u, _ := url.Parse("socks5h://" + ln.Addr().String())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := GetProxyConn(ctx, u, "example.invalid:80", false)
	if err != nil {
		t.Fatalf("socks5h failed: %v", err)
	}
	defer c.Close()
	b := make([]byte, 2)
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "ok" {
		t.Fatalf("payload=%q err=%v", b, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
