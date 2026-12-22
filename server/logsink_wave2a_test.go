package server

import (
	"context"
	"fmt"
	"io"
	"testing"
	"time"
)

func TestLogSinkStampDBIDsOrderAndEviction(t *testing.T) {
	s := &logSinkT{cap: 5, subs: map[chan LogLine]struct{}{}, out: io.Discard}
	for i := 1; i <= 6; i++ {
		s.add(LogLine{Text: fmt.Sprintf("line-%d", i)})
	}
	// Ring contains seq 2..6 (seq 1 evicted); batch arrives slightly out of order.
	batch := []dbWriteReq{{seq: 1}, {seq: 4}, {seq: 2}, {seq: 6}, {seq: 5}}
	ids := []int64{101, 104, 102, 106, 105}
	s.stampDBIDs(batch, ids)

	lines, _ := s.recent(0, 10)
	want := map[int64]int64{2: 102, 3: 0, 4: 104, 5: 105, 6: 106}
	for _, l := range lines {
		if l.DBID != want[l.Seq] {
			t.Fatalf("seq %d DBID = %d, want %d", l.Seq, l.DBID, want[l.Seq])
		}
	}
}

func TestLogSinkPersistLogsBatchPG(t *testing.T) {
	pg := openServerTestDB(t)
	tag := fmt.Sprintf("w2a-%d", time.Now().UnixNano())
	t.Cleanup(func() { _, _ = pg.Exec(`DELETE FROM server_logs WHERE tag=$1`, tag) })

	s := &logSinkT{cap: 16, subs: map[chan LogLine]struct{}{}, out: io.Discard}
	ch := make(chan dbWriteReq, 16)
	for i := 1; i <= 5; i++ {
		ll := LogLine{Level: "info", Tag: tag, Text: fmt.Sprintf("batch-%d", i)}
		s.add(ll)
		s.mu.Lock()
		seq := s.seq
		s.mu.Unlock()
		ch <- dbWriteReq{seq: seq, ll: ll}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.persistLogs(ctx, pg, ch)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		lines, _ := s.recent(0, 16)
		allStamped := len(lines) == 5
		for _, l := range lines {
			if l.DBID == 0 {
				allStamped = false
				break
			}
		}
		if allStamped {
			for i := 1; i < len(lines); i++ {
				if lines[i].DBID <= lines[i-1].DBID {
					t.Fatalf("non-increasing DBIDs: %+v", lines)
				}
			}
			cancel()
			<-done
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	t.Fatal("timed out waiting for batched log persistence to stamp DBIDs")
}
