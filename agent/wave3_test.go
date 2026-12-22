package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

func TestCompactorEvictsExpiredMaps(t *testing.T) {
	c := NewCompactor(nil, "")
	expiredBlock := block{Members: []int64{10, 11}}
	freshBlock := block{Members: []int64{12, 13}}
	c.failedBlocks[blockKey(expiredBlock)] = time.Now().Add(-failedBlockCooldown - time.Second)
	c.markBlockFailed(freshBlock)
	if _, ok := c.failedBlocks[blockKey(expiredBlock)]; ok {
		t.Fatalf("expired failedBlocks entry was not evicted on write")
	}

	c.lastRun[1] = time.Now().Add(-c.cooldown - time.Second)
	c.running[2] = true
	c.finish(2)
	if _, ok := c.running[2]; ok {
		t.Fatalf("finished running entry was retained instead of deleted")
	}
	if _, ok := c.lastRun[1]; ok {
		t.Fatalf("expired lastRun entry was not evicted on finish")
	}
}

func TestOpenAIContentCompatSSEEOFParityWithNorma(t *testing.T) {
	// Norma's sseScanner (sse.go:43-48) discards an unterminated final line
	// (no '\n') while flushing previously '\n'-terminated data lines buffered
	// without a trailing blank line separator.
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "terminated_without_blank_line_flushed",
			body: "data: {\"choices\":[{\"delta\":{\"content\":\"tail\"}}]}\n",
			want: "data: {\"choices\":[{\"delta\":{\"content\":\"tail\"}}]}\n",
		},
		{
			name: "array_terminated_without_blank_line_flushed",
			body: "data: {\"choices\":[{\"delta\":{\"content\":[{\"type\":\"text\",\"text\":\"tail\"}]}}]}\n",
			want: `"content":"tail"`,
		},
		{
			name: "unterminated_no_newline_discarded",
			body: "data: {\"choices\":[{\"delta\":{\"content\":\"cut\"}}]}",
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			req, err := http.NewRequest(http.MethodPost, srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Accept", "text/event-stream")
			tr := openAIContentCompatTransport{base: srv.Client().Transport}
			resp, err := tr.RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			got, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("unterminated line emitted: %q", got)
				}
				return
			}
			if !strings.Contains(string(got), tc.want) {
				t.Fatalf("EOF flush mismatch: got %q, want substring %q", got, tc.want)
			}
		})
	}
}

func TestQuotaAwareTransportStructuredBilling429(t *testing.T) {
	transport := quotaAwareTransport{base: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Status:     http.StatusText(http.StatusTooManyRequests),
			Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"billing_cycle_exhausted","message":"contact support"}}`)),
			Header:     make(http.Header),
		}, nil
	})}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://example.invalid", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("status=%d, want 402 for structured billing_* code", resp.StatusCode)
	}
}

func BenchmarkOpenAISSEPlainFrame(b *testing.B) {
	lines := [][]byte{[]byte("data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello world\"},\"finish_reason\":null}]}\n")}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		out := transformOpenAISSEDataLines(lines)
		if len(out) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkCompactionBuildInput(b *testing.B) {
	nodeByID := make(map[int64]*db.Node, 80)
	members := make([]int64, 0, 80)
	cgNodes := make([]cgNode, 0, 80)
	for i := int64(1); i <= 80; i++ {
		payload, _ := json.Marshal(map[string]any{
			"summary":    "enumerated endpoint /api/v1/resource and checked auth",
			"confidence": "medium",
		})
		nodeByID[i] = &db.Node{ID: i, Kind: db.KindFact, State: "confirmed", Payload: payload}
		members = append(members, i)
		cgNodes = append(cgNodes, cgNode{ID: i, Kind: db.KindFact, State: "confirmed"})
	}
	g := newColdGraph(cgNodes, nil)
	blk := block{Members: members}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = splitBlockByBudget(blk, nodeByID)
		s := buildCompressionInput(g, blk, nodeByID)
		if len(s) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkRequestBodySnapshot(b *testing.B) {
	payload := bytes.Repeat([]byte(`{"role":"user","content":"hello world"}`), 2000)
	req, err := http.NewRequest(http.MethodPost, "https://example.invalid", bytes.NewReader(payload))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if len(requestBodySnapshot(req)) != len(payload) {
			b.Fatal("length mismatch")
		}
	}
}

type chunkReader struct {
	data []byte
	pos  int
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if c.pos >= len(c.data) {
		c.pos = 0
	}
	n := copy(p, c.data[c.pos:])
	c.pos += n
	return n, nil
}
func (c *chunkReader) Close() error { return nil }

func BenchmarkIdleTimeoutRead(b *testing.B) {
	rc := &idleTimeoutReadCloser{
		body:        &chunkReader{data: bytes.Repeat([]byte("a"), 256)},
		parentCtx:   context.Background(),
		cancelReq:   func() {},
		idleTimeout: time.Minute,
	}
	buf := make([]byte, 64)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		n, err := rc.Read(buf)
		if err != nil || n == 0 {
			b.Fatal(err)
		}
	}
}

func BenchmarkSeedUnlockFromHistory(b *testing.B) {
	msgs := make([]llm.Message, 0, 200)
	for i := range 100 {
		id := fmt.Sprintf("c_%d", i)
		msgs = append(msgs,
			llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: id, Name: "Bash", Input: []byte(`{"cmd":"ls"}`)}}},
			llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText(id, "ok", false)}},
		)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		seedUnlockFromHistory(msgs, func(string) {})
	}
}

type blockingReadCloser struct {
	started chan struct{}
	unblock chan struct{}
	err     error
}

func (b *blockingReadCloser) Read([]byte) (int, error) {
	close(b.started)
	<-b.unblock
	return 0, b.err
}

func (b *blockingReadCloser) Close() error {
	select {
	case <-b.unblock:
	default:
		close(b.unblock)
	}
	return nil
}

func TestIdleTimeoutReadCloserConcurrentCloseNotReportedAsIdleTimeout(t *testing.T) {
	closeErr := errors.New("body closed by caller")
	body := &blockingReadCloser{
		started: make(chan struct{}),
		unblock: make(chan struct{}),
		err:     closeErr,
	}
	rc := &idleTimeoutReadCloser{
		body:        body,
		parentCtx:   context.Background(),
		cancelReq:   func() {},
		idleTimeout: time.Minute,
	}
	errCh := make(chan error, 1)
	go func() {
		_, err := rc.Read(make([]byte, 8))
		errCh <- err
	}()
	<-body.started
	if err := rc.Close(); err != nil {
		t.Fatal(err)
	}
	got := <-errCh
	if errors.Is(got, ErrLLMStreamIdleTimeout) {
		t.Fatalf("concurrent Close() was misattributed as ErrLLMStreamIdleTimeout: %v", got)
	}
	if !errors.Is(got, closeErr) {
		t.Fatalf("got %v, want %v", got, closeErr)
	}
}
