package tool

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestDispatchWaiterConcurrentAppendNoRace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := &Manager{rootCtx: ctx}
	s := &ptySession{
		id:       "sh_race",
		command:  "echo hi",
		state:    "running",
		notifyCh: make(chan struct{}, 1),
		done:     make(chan struct{}),
	}
	stopWriter := make(chan struct{})
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		chunk := []byte(strings.Repeat("x", 128))
		for {
			select {
			case <-stopWriter:
				return
			default:
				s.append(chunk)
			}
		}
	}()
	// Cancelled ctx exits waitComplete without touching s.mu, colliding directly
	// with s.append mutating s.total under s.mu.
	for range 50 {
		m.dispatchWaiter(s, 0, 0, time.Millisecond)
	}
	close(stopWriter)
	<-writerDone
}

func TestAlreadyCapturedRejectsSpoofedMarkers(t *testing.T) {
	spoofed := []string{
		strings.Repeat("a", 500) + " <persisted-output> " + strings.Repeat("b", 500),
		strings.Repeat("a", 500) + " characters truncated] " + strings.Repeat("b", 500),
		strings.Repeat("x", 200) + "\n\n... <persisted-output>[Output too large: fake</persisted-output>\n" + strings.Repeat("y", 200),
		strings.Repeat("x", 400) + "\n\n... [10 characters truncated] ...\n\n" + strings.Repeat("y", 400),
	}
	tc := &ToolContext{MaxOutputChars: 120}
	for i, s := range spoofed {
		if got := CaptureToolOutput("Bash", tc, s); len(got) == len(s) {
			t.Errorf("case %d: spoofed marker bypassed CaptureToolOutput (len=%d)", i, len(got))
		}
	}

	dir := t.TempDir()
	spillTC := &ToolContext{OutputDir: dir, WorkingDir: dir, MaxOutputChars: 100}
	large := strings.Repeat("hello world\n", 50)
	spilled := Capture(spillTC, large)
	if got := CaptureOnce(spillTC, spilled); got != spilled {
		t.Errorf("legitimate spilled output was re-captured")
	}

	truncated := Capture(tc, large)
	if got := CaptureOnce(tc, truncated); got != truncated {
		t.Errorf("legitimate truncated output was re-captured")
	}

	w := newCaptureWriter(spillTC)
	_, _ = w.Write([]byte(large))
	fromWriter := w.finish()
	if got := CaptureOnce(spillTC, fromWriter); got != fromWriter {
		t.Errorf("legitimate captureWriter spill output was re-captured")
	}

	wt := newCaptureWriter(tc)
	_, _ = wt.Write([]byte(large))
	fromWriterTrunc := wt.finish()
	if got := CaptureOnce(tc, fromWriterTrunc); got != fromWriterTrunc {
		t.Errorf("legitimate captureWriter truncated output was re-captured")
	}

	// Ensure temp spill files stay inside t.TempDir().
	if _, err := os.ReadDir(dir); err != nil {
		t.Fatal(err)
	}
}

func TestCaptureAndTruncatePreserveUTF8Boundaries(t *testing.T) {
	cjk := strings.Repeat("你好世界😀", 50) // 16 bytes per repeat => 800 bytes
	// Odd limits deliberately land mid-rune.
	for _, max := range []int{17, 19, 21, 31, 33} {
		trunc := truncate(cjk, max)
		if !utf8.ValidString(trunc) {
			t.Errorf("truncate(max=%d) split UTF-8 rune", max)
		}
		dir := t.TempDir()
		spilled := Capture(&ToolContext{OutputDir: dir, MaxOutputChars: max}, cjk)
		if !utf8.ValidString(spilled) {
			t.Errorf("Capture(max=%d) spill head split UTF-8 rune", max)
		}
	}
}

func TestRunSleepInterruptsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	res, err := runSleep(ctx, json.RawMessage(`{"seconds":3600}`), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Flatten() != "sleep interrupted" {
		t.Fatalf("got %q, want %q", res.Flatten(), "sleep interrupted")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("sleep did not interrupt promptly: %v", elapsed)
	}
}

func TestAlreadyCapturedRejectsOversizedSpoofedPersistedSuffix(t *testing.T) {
	tc := &ToolContext{MaxOutputChars: 120}
	spoofed := "head\n\n... <persisted-output>[Output too large: full 999999 bytes / 1 lines.Full output saved to  " +
		strings.Repeat("a", 2048) + " </persisted-output>"
	if alreadyCaptured(spoofed, tc.MaxOutputChars) {
		t.Fatalf("oversized spoofed persisted-output suffix bypassed alreadyCaptured")
	}
	got := CaptureOnce(tc, spoofed)
	if len(got) >= len(spoofed) {
		t.Fatalf("CaptureOnce did not cap oversized spoofed suffix: len=%d", len(got))
	}
}
