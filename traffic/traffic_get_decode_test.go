package traffic

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
)

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func brotliBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	bw := brotli.NewWriter(&buf)
	if _, err := bw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := bw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func callTrafficGet(t *testing.T, tr *Traffic, id string) string {
	t.Helper()
	for _, tl := range tr.Tools() {
		if tl.Name() != "traffic_get" {
			continue
		}
		in, _ := json.Marshal(map[string]string{"id": id})
		res, err := tl.Call(context.Background(), in, nil)
		if err != nil {
			t.Fatalf("traffic_get error: %v", err)
		}
		if res.IsError {
			t.Fatalf("traffic_get returned tool error: %+v", res.Content)
		}
		var out strings.Builder
		for _, blk := range res.Content {
			out.WriteString(blk.Text)
		}
		return out.String()
	}
	t.Fatal("traffic_get tool not found")
	return ""
}

func TestTrafficGetDecodesCompressedTextResponses(t *testing.T) {
	t.Run("inline-gzip-json", func(t *testing.T) {
		tr, _ := openTraffic(t)
		plain := `{"status":"ok","secret":"decoded-inline-value"}`
		gz := gzipBytes(t, []byte(plain))

		f := newFlow("api.example.com", "GET", "/inline", nil, gz)
		f.Response.Header.Set("Content-Type", "application/json; charset=utf-8")
		f.Response.Header.Set("Content-Encoding", "gzip")
		tr.record(f)

		rows, err := tr.query("api.example.com", "", "", 0, 10)
		if err != nil || len(rows) != 1 {
			t.Fatalf("query failed: rows=%d err=%v", len(rows), err)
		}
		// Raw Get remains wire-accurate (gzip bytes preserved), while traffic_get decodes it.
		_, rawResp, err := tr.Get(rows[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(rawResp, "\n\n"+string(gz)) || strings.HasSuffix(rawResp, "\n\n"+plain) {
			t.Fatalf("raw Get should retain compressed wire bytes, got %q", rawResp)
		}
		got := callTrafficGet(t, tr, rows[0].ID)
		if !strings.Contains(got, plain) {
			t.Fatalf("traffic_get did not decode inline gzip JSON: %s", got)
		}
	})

	t.Run("spilled-blob-gzip-json", func(t *testing.T) {
		tr, _ := openTraffic(t)
		// Build high-entropy JSON so its gzipped payload exceeds maxInlineBody (256 KiB) and spills to _blobs.
		var sb strings.Builder
		sb.WriteString(`{"marker":"spilled-decoded-head","items":[`)
		for i := 0; i < 65000; i++ {
			if i > 0 {
				sb.WriteByte(',')
			}
			fmt.Fprintf(&sb, `"item-%06d-%08x-%08x"`, i, i*2654435761, (i+7)*2246822519)
		}
		sb.WriteString(`]}`)
		gz := gzipBytes(t, []byte(sb.String()))
		if len(gz) <= maxInlineBody {
			t.Fatalf("test setup expected compressed payload > %d, got %d", maxInlineBody, len(gz))
		}

		f := newFlow("api.example.com", "GET", "/spilled", nil, gz)
		f.Response.Header.Set("Content-Type", "application/json")
		f.Response.Header.Set("Content-Encoding", "gzip")
		tr.record(f)

		rows, err := tr.query("api.example.com", "", "", 0, 10)
		if err != nil || len(rows) != 1 {
			t.Fatalf("query failed: rows=%d err=%v", len(rows), err)
		}
		_, rawResp, err := tr.Get(rows[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rawResp, "@blob sha256:") {
			t.Fatalf("expected spilled blob pointer in rawResp, got %q", rawResp)
		}
		got := callTrafficGet(t, tr, rows[0].ID)
		if !strings.Contains(got, `"marker":"spilled-decoded-head"`) {
			t.Fatalf("traffic_get did not decode spilled gzip JSON blob: %s", got)
		}
	})

	t.Run("binary-gzip-skipped-without-blob-read", func(t *testing.T) {
		tr, _ := openTraffic(t)
		// Create a spilled payload > maxInlineBody with binary Content-Type and Content-Encoding: gzip.
		rawPayload := make([]byte, maxInlineBody+4096)
		for i := range rawPayload {
			rawPayload[i] = byte((i * 37) ^ (i >> 3))
		}
		gz := gzipBytes(t, rawPayload)
		if len(gz) <= maxInlineBody {
			// Ensure compressed form also exceeds maxInlineBody using pseudo-random bytes.
			var buf bytes.Buffer
			for i := 0; buf.Len() <= maxInlineBody; i++ {
				var x uint32 = uint32(i)*2654435761 + 1013904223
				buf.Write([]byte{byte(x), byte(x >> 8), byte(x >> 16), byte(x >> 24)})
			}
			gz = gzipBytes(t, buf.Bytes())
		}

		f := newFlow("cdn.example.com", "GET", "/archive.tar.gz", nil, gz)
		f.Response.Header.Set("Content-Type", "application/gzip")
		f.Response.Header.Set("Content-Encoding", "gzip")
		tr.record(f)

		rows, err := tr.query("cdn.example.com", "", "", 0, 10)
		if err != nil || len(rows) != 1 {
			t.Fatalf("query failed: rows=%d err=%v", len(rows), err)
		}
		_, rawResp, err := tr.Get(rows[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		beforeVerify := tr.blobVerifyCnt.Load()
		decoded := tr.decodedResponse(rawResp)
		if decoded != rawResp {
			t.Fatalf("binary gzip response should remain unchanged")
		}
		if tr.blobVerifyCnt.Load() != beforeVerify {
			t.Fatalf("binary gzip response must not read spilled blob (verifyCnt %d -> %d)", beforeVerify, tr.blobVerifyCnt.Load())
		}
	})

	t.Run("uncompressed-plain-response-unchanged", func(t *testing.T) {
		tr, _ := openTraffic(t)
		raw := "HTTP 200\nContent-Type: text/plain\n\nhello plain world"
		if got := tr.decodedResponse(raw); got != raw {
			t.Fatalf("plain response changed: got %q want %q", got, raw)
		}
	})

	t.Run("brotli-inline-response-decoded", func(t *testing.T) {
		tr, _ := openTraffic(t)
		plain := `{"ok":true,"encoding":"br"}`
		br := brotliBytes(t, []byte(plain))
		raw := "HTTP 200\r\nContent-Type: application/json\r\nContent-Encoding: br\r\n\r\n" + string(br)
		got := tr.decodedResponse(raw)
		want := "HTTP 200\r\nContent-Type: application/json\r\nContent-Encoding: br\r\n\r\n" + plain
		if got != want {
			t.Fatalf("brotli decodedResponse = %q, want %q", got, want)
		}
	})

	t.Run("corrupt-gzip-leaves-response-untouched", func(t *testing.T) {
		tr, _ := openTraffic(t)
		raw := "HTTP 200\nContent-Type: text/plain\nContent-Encoding: gzip\n\nnot-valid-gzip-data"
		if got := tr.decodedResponse(raw); got != raw {
			t.Fatalf("corrupt gzip should be untouched, got %q", got)
		}
	})
}
