package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/sidequestion"
	"github.com/Autumn-27/norma/llm"
)

func TestLogSinkSetDBMonotonicOrder(t *testing.T) {
	pg := openServerTestDB(t)
	tag := fmt.Sprintf("w3-mono-%d", time.Now().UnixNano())
	t.Cleanup(func() { _, _ = pg.Exec(`DELETE FROM server_logs WHERE tag=$1`, tag) })
	if _, err := pg.InsertLogsBatchContext(context.Background(), []db.LogEntry{
		{Level: "info", Tag: tag, Text: "hist-1"},
		{Level: "info", Tag: tag, Text: "hist-2"},
	}); err != nil {
		t.Fatal(err)
	}

	s := &logSinkT{cap: 16, subs: map[chan LogLine]struct{}{}, encSubs: map[chan *encodedLogLine]struct{}{}, out: io.Discard}
	s.add(LogLine{Tag: tag, Text: "startup-1"})
	s.add(LogLine{Tag: tag, Text: "startup-2"})
	_, preCursor := s.recent(0, 16)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.SetDB(ctx, pg)

	lines, cursor := s.recent(0, 100)
	if len(lines) < 4 {
		t.Fatalf("expected restored history + startup lines, got %d", len(lines))
	}
	for i := 1; i < len(lines); i++ {
		if lines[i].Seq <= lines[i-1].Seq {
			t.Fatalf("non-monotonic ring seq at %d: prev=%+v cur=%+v", i, lines[i-1], lines[i])
		}
	}
	if cursor != lines[len(lines)-1].Seq {
		t.Fatalf("cursor=%d want last seq=%d", cursor, lines[len(lines)-1].Seq)
	}
	// Historical DB rows must not appear strictly after preCursor.
	for _, l := range lines {
		if l.DBID > 0 && l.Tag == tag && l.Seq > preCursor {
			t.Fatalf("historical row got seq=%d > preCursor=%d: %+v", l.Seq, preCursor, l)
		}
	}
}

func TestValidateAssetInterceptRuleCanonicalizesIPAndCIDR(t *testing.T) {
	ipReq := assetInterceptRuleReq{Kind: "exact_ip", Pattern: "::FFFF:10.0.0.1"}
	if err := validateAssetInterceptRuleReq(&ipReq); err != nil {
		t.Fatalf("exact_ip validate: %v", err)
	}
	if ipReq.Pattern != "10.0.0.1" {
		t.Fatalf("exact_ip pattern = %q, want 10.0.0.1", ipReq.Pattern)
	}
	cidrReq := assetInterceptRuleReq{Kind: "cidr", Pattern: "192.168.1.5/24"}
	if err := validateAssetInterceptRuleReq(&cidrReq); err != nil {
		t.Fatalf("cidr validate: %v", err)
	}
	if cidrReq.Pattern != "192.168.1.0/24" {
		t.Fatalf("cidr pattern = %q, want 192.168.1.0/24", cidrReq.Pattern)
	}
}

func TestIsQuotaExhaustedErrorUsesStructuredAPIError(t *testing.T) {
	err := &llm.APIError{
		StatusCode: 429,
		Type:       "insufficient_quota",
		Code:       "billing_hard_limit_reached",
		Message:    "limit reached",
	}
	if !isQuotaExhaustedError(err) {
		t.Fatalf("expected structured quota APIError to return true: %v", err)
	}
	if isQuotaExhaustedError(errors.New("429 too many requests")) {
		t.Fatal("generic 429 must not rotate providers")
	}
}

func TestNextPlannerRoundConcurrent(t *testing.T) {
	e := NewEngine(nil)
	const workers = 16
	const perWorker = 50
	var wg sync.WaitGroup
	seen := make([]int, workers*perWorker)
	var mu sync.Mutex
	idx := 0
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				n := e.nextPlannerRound("1")
				mu.Lock()
				seen[idx] = n
				idx++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	uniq := make(map[int]bool, len(seen))
	for _, n := range seen {
		if uniq[n] {
			t.Fatalf("duplicate planner round %d under concurrency", n)
		}
		uniq[n] = true
	}
	if len(uniq) != workers*perWorker {
		t.Fatalf("got %d unique rounds, want %d", len(uniq), workers*perWorker)
	}
}

type countingFlushRecorder struct {
	mu      sync.Mutex
	hdr     http.Header
	code    int
	buf     bytes.Buffer
	flushes int
}

func (c *countingFlushRecorder) Header() http.Header {
	if c.hdr == nil {
		c.hdr = make(http.Header)
	}
	return c.hdr
}

func (c *countingFlushRecorder) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *countingFlushRecorder) WriteHeader(code int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.code = code
}

func (c *countingFlushRecorder) Flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flushes++
}

func TestFormatTargetURLIPv6(t *testing.T) {
	cases := []struct {
		scheme string
		host   string
		port   int
		want   string
	}{
		{"https", "2001:db8::1", 443, "https://[2001:db8::1]"},
		{"http", "2001:db8::1", 80, "http://[2001:db8::1]"},
		{"https", "2001:db8::1", 8443, "https://[2001:db8::1]:8443"},
		{"http", "[2001:db8::1]", 8080, "http://[2001:db8::1]:8080"},
		{"https", "example.com", 443, "https://example.com"},
		{"http", "192.0.2.10", 8080, "http://192.0.2.10:8080"},
	}
	for _, tc := range cases {
		if got := formatTargetURL(tc.scheme, tc.host, tc.port); got != tc.want {
			t.Fatalf("formatTargetURL(%q,%q,%d) = %q, want %q", tc.scheme, tc.host, tc.port, got, tc.want)
		}
	}
}

func authedSSERequest(t *testing.T, s *Server, target string, ctx context.Context) *http.Request {
	t.Helper()
	const hash = "w3-sse-hash"
	if err := s.m.pg.SetSetting(authPassKey, hash); err != nil {
		t.Fatal(err)
	}
	token, err := s.signAdminJWT(hash)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, target, nil).WithContext(ctx)
	req.AddCookie(&http.Cookie{Name: "artex_token", Value: token})
	return req
}

func TestStreamLogsBatchesReplayFlush(t *testing.T) {
	orig := logSink
	testSink := &logSinkT{cap: 128, subs: map[chan LogLine]struct{}{}, encSubs: map[chan *encodedLogLine]struct{}{}, out: io.Discard}
	logSink = testSink
	t.Cleanup(func() { logSink = orig })

	for i := 0; i < 25; i++ {
		testSink.add(LogLine{Text: fmt.Sprintf("replay-%d", i)})
	}
	s := streamAuthFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	s.ctx = ctx
	rec := &countingFlushRecorder{}
	req := authedSSERequest(t, s, "/api/logs/stream?since=0", ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.streamLogs(rec, req)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rec.mu.Lock()
		fl := rec.flushes
		rec.mu.Unlock()
		if fl >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	rec.mu.Lock()
	fl := rec.flushes
	body := rec.buf.String()
	rec.mu.Unlock()
	if fl != 1 {
		t.Fatalf("streamLogs replay flushed %d times for 25 lines, want 1", fl)
	}
	if got := strings.Count(body, "data: "); got != 25 {
		t.Fatalf("streamLogs replay emitted %d lines, want 25", got)
	}
}

func TestStreamActivityBatchesReplayFlush(t *testing.T) {
	s := streamAuthFixture(t)
	task, err := s.m.CreateTask("SSE batch", "batch flush", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 25; i++ {
		if _, err := task.Store.AppendActivity(db.Activity{Worker: "worker", Kind: "tool_result", Summary: fmt.Sprintf("step-%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.ctx = ctx
	rec := &countingFlushRecorder{}
	req := authedSSERequest(t, s, "/api/activity/stream?task="+task.ID+"&since=0", ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.streamActivity(rec, req)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rec.mu.Lock()
		fl := rec.flushes
		bodyLen := strings.Count(rec.buf.String(), "data: ")
		rec.mu.Unlock()
		if fl >= 2 && bodyLen == 25 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	rec.mu.Lock()
	fl := rec.flushes
	body := rec.buf.String()
	rec.mu.Unlock()
	if fl != 2 {
		t.Fatalf("streamActivity replay flushed %d times for 25 rows, want 2 (: ok + 1 batch)", fl)
	}
	if got := strings.Count(body, "data: "); got != 25 {
		t.Fatalf("streamActivity replay emitted %d rows, want 25", got)
	}
}

func TestSideEventsNotifyWakesImmediately(t *testing.T) {
	s := streamAuthFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	s.ctx = ctx
	s.initSideQuestions()
	t.Cleanup(func() {
		cancel()
		<-s.side.done
	})
	c, err := s.m.pg.CreateConversation("mainagent", "side notify", nil)
	if err != nil {
		t.Fatal(err)
	}
	snap := sidequestion.Snapshot{Parent: sidequestion.Parent{ConversationID: c.ID}, RunID: 1, Version: 1, CapturedAt: time.Now().UTC()}
	if err := s.m.pg.SaveSideSnapshot(t.Context(), snap); err != nil {
		t.Fatal(err)
	}
	e, _, err := s.m.pg.StartSideRequest(t.Context(), snap, "notify-1", "question")
	if err != nil {
		t.Fatal(err)
	}
	rec := &countingFlushRecorder{}
	req := authedSSERequest(t, s, "/api/side-questions/"+e.ID+"/events", ctx)
	req.SetPathValue("requestID", e.ID)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.sideEvents(rec, req)
	}()
	// Wait for the initial snapshot flush.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		rec.mu.Lock()
		n := rec.flushes
		rec.mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	start := time.Now()
	e.Sequence = 1
	e.Answer = "instant update"
	e.Status = "completed"
	if _, err := s.m.pg.UpdateSideRequest(t.Context(), *e); err != nil {
		t.Fatal(err)
	}
	s.notifySideRequest(e.ID)
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("sideEvents did not wake promptly on notifySideRequest (fell back to 5s timer)")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("sideEvents took %v to wake after notify, want <500ms", elapsed)
	}
	rec.mu.Lock()
	body := rec.buf.String()
	rec.mu.Unlock()
	if !strings.Contains(body, "instant update") {
		t.Fatalf("sideEvents missed notified snapshot: %s", body)
	}
}

func TestBroadcasterAndLogSinkEncodedStrictFIFO(t *testing.T) {
	b := NewBroadcaster()
	rawCh, rawUnsub := b.Subscribe("t1")
	defer rawUnsub()
	encCh, encUnsub := b.SubscribeEncoded("t1")
	defer encUnsub()

	const n = 64
	for i := int64(1); i <= n; i++ {
		b.Publish("t1", db.Activity{ID: i, Worker: "w", Kind: "text", Summary: fmt.Sprintf("a-%d", i)})
	}
	for i := int64(1); i <= n; i++ {
		raw := <-rawCh
		enc := <-encCh
		if raw.ID != i || enc.id != i {
			t.Fatalf("out-of-order broadcast at %d: raw=%d enc=%d", i, raw.ID, enc.id)
		}
		if len(enc.bytes()) == 0 {
			t.Fatalf("empty marshaled activity bytes at %d", i)
		}
	}

	sink := &logSinkT{cap: 128, subs: map[chan LogLine]struct{}{}, encSubs: map[chan *encodedLogLine]struct{}{}, out: io.Discard}
	lch, lunsub := sink.subscribeEncoded()
	defer lunsub()
	for i := 1; i <= n; i++ {
		sink.add(LogLine{Tag: "fifo", Text: fmt.Sprintf("log-%d", i)})
	}
	var prev int64
	for i := 1; i <= n; i++ {
		got := <-lch
		if got.seq <= prev {
			t.Fatalf("non-monotonic logSink encSubs seq at %d: prev=%d got=%d", i, prev, got.seq)
		}
		prev = got.seq
		if !strings.Contains(string(got.bytes()), fmt.Sprintf(`"seq":%d`, got.seq)) {
			t.Fatalf("marshaled log missing seq=%d: %s", got.seq, got.bytes())
		}
	}
}
