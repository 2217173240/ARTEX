package server

import (
	"context"
	"errors"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/db"
)

// Bound each log DB operation independently so slow/hung queries cannot stall startup or shutdown.
const logDatabaseTimeout = 5 * time.Second

// LogLine is one captured backend log entry exposed by the /api/logs endpoints.
type LogLine struct {
	Seq   int64  `json:"seq"`
	DBID  int64  `json:"db_id,omitempty"` // server_logs.id; 0 for pre-persistence entries
	TS    string `json:"ts"`
	Level string `json:"level"` // info | warn | error
	Tag   string `json:"tag"`   // the leading [tag] (pg / planner / activity / …), if any
	Text  string `json:"text"`
}

// dbWriteReq carries a log line to the async DB writer.
type dbWriteReq struct {
	seq int64
	ll  LogLine
}

type encodedLogLine struct {
	seq  int64
	data []byte
}

// logSinkT tees the standard logger into an in-memory ring buffer and fans new
// lines out to SSE subscribers, so the UI can show a live backend log stream.
// It still passes everything through to stderr (the terminal keeps working).
type logSinkT struct {
	mu      sync.Mutex
	ring    []LogLine
	cap     int
	seq     int64
	subs    map[chan LogLine]struct{}
	encSubs map[chan encodedLogLine]struct{}
	out     io.Writer // passthrough (stderr)

	dbOnce sync.Once
	dbCh   chan dbWriteReq // buffered async channel; nil until SetDB is called
}

var logSink = &logSinkT{cap: 3000, subs: map[chan LogLine]struct{}{}, encSubs: map[chan encodedLogLine]struct{}{}, out: os.Stderr}

// StartLogCapture redirects the standard log package through the in-memory sink
// (still writing to stderr). Call once at startup, as early as possible.
func StartLogCapture() { log.SetOutput(logSink) }

// SetDB wires a postgres DB into the sink once (idempotent). It:
//  1. Restores the last 100 log rows from DB into the ring so the /logs page
//     shows history immediately after restart.
//  2. Starts an async goroutine that persists every subsequent log line to DB.
func (s *logSinkT) SetDB(ctx context.Context, pg *db.DB) {
	if pg == nil || ctx.Err() != nil {
		return
	}
	s.dbOnce.Do(func() {
		ch := make(chan dbWriteReq, 2000)
		s.mu.Lock()
		s.dbCh = ch
		s.mu.Unlock()

		// Restore last 100 rows from DB → prepend to ring as history context.
		readCtx, cancel := context.WithTimeout(ctx, logDatabaseTimeout)
		logs, err := pg.RecentLogsContext(readCtx, 100)
		cancel()
		if err != nil && ctx.Err() == nil {
			fmt.Fprintf(s.out, "[logsink] db restore: %s\n", logFailureReason(err))
		} else if len(logs) > 0 {
			s.mu.Lock()
			restored := make([]LogLine, 0, len(logs))
			for _, l := range logs {
				s.seq++
				restored = append(restored, LogLine{
					Seq:   s.seq,
					DBID:  l.ID,
					TS:    l.CreatedAt.Format(time.RFC3339),
					Level: l.Level,
					Tag:   l.Tag,
					Text:  l.Text,
				})
			}
			// Prepend history before any in-memory startup logs already in ring.
			s.ring = append(restored, s.ring...)
			if len(s.ring) > s.cap {
				s.ring = s.ring[len(s.ring)-s.cap:]
			}
			s.mu.Unlock()
		}

		// Async writer: picks from channel and inserts into server_logs.
		// Uses s.out directly to report errors and avoids recursive log calls.
		go s.persistLogs(ctx, pg, ch)
	})
}

func logFailureReason(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "failed"
}

const maxLogBatchSize = 128

func (s *logSinkT) persistLogs(ctx context.Context, pg *db.DB, ch <-chan dbWriteReq) {
	defer func() {
		s.mu.Lock()
		s.dbCh = nil
		s.mu.Unlock()
	}()
	batch := make([]dbWriteReq, 0, maxLogBatchSize)
	entries := make([]db.LogEntry, 0, maxLogBatchSize)
	for ctx.Err() == nil {
		var first dbWriteReq
		var ok bool
		select {
		case first, ok = <-ch:
			if !ok {
				return
			}
		case <-ctx.Done():
			return
		}
		batch = append(batch[:0], first)
	drain:
		for len(batch) < maxLogBatchSize {
			select {
			case req, ok := <-ch:
				if !ok {
					break drain
				}
				batch = append(batch, req)
			default:
				break drain
			}
		}
		entries = entries[:0]
		for _, req := range batch {
			entries = append(entries, db.LogEntry{Level: req.ll.Level, Tag: req.ll.Tag, Text: req.ll.Text})
		}
		writeCtx, cancel := context.WithTimeout(ctx, logDatabaseTimeout)
		ids, err := pg.InsertLogsBatchContext(writeCtx, entries)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if len(batch) == 1 {
				fmt.Fprintf(s.out, "[logsink] db write: %s seq=%d\n", logFailureReason(err), batch[0].seq)
			} else {
				fmt.Fprintf(s.out, "[logsink] db write: %s seq=%d..%d\n", logFailureReason(err), batch[0].seq, batch[len(batch)-1].seq)
			}
			continue
		}
		s.stampDBIDs(batch, ids)
	}
}

func (s *logSinkT) stampDBID(seq, id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.ring) - 1; i >= 0; i-- {
		if s.ring[i].Seq == seq {
			s.ring[i].DBID = id
			break
		}
	}
}

func (s *logSinkT) stampDBIDs(batch []dbWriteReq, ids []int64) {
	if len(batch) == 0 || len(batch) != len(ids) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := len(s.ring) - 1
	var prevSeq int64
	hasPrev := false
	for b := len(batch) - 1; b >= 0; b-- {
		seq := batch[b].seq
		// Concurrent writers enqueue after unlocking s.mu, so batches can
		// arrive slightly out of order; rewind to the tail when seq rises.
		if hasPrev && seq > prevSeq {
			idx = len(s.ring) - 1
		}
		hasPrev = true
		prevSeq = seq
		for idx >= 0 && s.ring[idx].Seq > seq {
			idx--
		}
		if idx >= 0 && s.ring[idx].Seq == seq {
			s.ring[idx].DBID = ids[b]
			idx--
		}
	}
}

// Write implements io.Writer for the log package: one call per log.Printf line.
func (s *logSinkT) Write(p []byte) (int, error) {
	_, _ = s.out.Write(p) // keep the terminal output
	line := strings.TrimRight(string(p), "\n")
	if strings.TrimSpace(line) != "" {
		s.add(parseLog(line))
	}
	return len(p), nil
}

func (s *logSinkT) add(l LogLine) {
	s.mu.Lock()
	s.seq++
	l.Seq = s.seq
	s.ring = append(s.ring, l)
	if len(s.ring) > s.cap {
		s.ring = s.ring[len(s.ring)-s.cap:]
	}
	ch := s.dbCh
	// 发布与移除订阅共用锁；满缓冲区继续丢弃，发送不会等待消费者。
	for sub := range s.subs {
		select {
		case sub <- l:
		default:
		}
	}
	if len(s.encSubs) > 0 {
		data, _ := json.Marshal(l)
		enc := encodedLogLine{seq: l.Seq, data: data}
		for sub := range s.encSubs {
			select {
			case sub <- enc:
			default:
			}
		}
	}
	s.mu.Unlock()

	// Async DB write (non-blocking; drops if channel is full under extreme load).
	if ch != nil {
		select {
		case ch <- dbWriteReq{seq: l.Seq, ll: l}:
		default:
		}
	}
}

// recent returns ring lines with Seq > since (capped to limit), and the latest seq.
func (s *logSinkT) recent(since int64, limit int) (lines []LogLine, cursor int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cursor = s.seq
	if limit <= 0 || limit > s.cap {
		limit = s.cap
	}
	for _, l := range s.ring {
		if l.Seq > since {
			lines = append(lines, l)
		}
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines, cursor
}

func (s *logSinkT) subscribe() (<-chan LogLine, func()) {
	ch := make(chan LogLine, 256)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.subs, ch)
			s.mu.Unlock()
			close(ch)
		})
	}
}

func (s *logSinkT) subscribeEncoded() (<-chan encodedLogLine, func()) {
	ch := make(chan encodedLogLine, 256)
	s.mu.Lock()
	if s.encSubs == nil {
		s.encSubs = map[chan encodedLogLine]struct{}{}
	}
	s.encSubs[ch] = struct{}{}
	s.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.encSubs, ch)
			s.mu.Unlock()
			close(ch)
		})
	}
}

// parseLog pulls a level + [tag] out of a standard-logger line; the timestamp is
// the capture time (RFC3339).
func parseLog(line string) LogLine {
	msg := line
	// strip the "2006/01/02 15:04:05" LstdFlags prefix if present
	if len(msg) >= 20 && msg[4] == '/' && msg[7] == '/' && msg[10] == ' ' {
		msg = strings.TrimSpace(msg[19:])
	}
	tag := ""
	if strings.HasPrefix(msg, "[") {
		if i := strings.IndexByte(msg, ']'); i > 1 {
			tag = msg[1:i]
		}
	}
	return LogLine{TS: time.Now().Format(time.RFC3339), Level: levelOf(msg), Tag: tag, Text: msg}
}

func levelOf(msg string) string {
	low := strings.ToLower(msg)
	for _, k := range []string{"fatal", "panic", "error", "err:", "失败", "丢弃", "拒绝", "✕", "不可达"} {
		if strings.Contains(low, k) {
			return "error"
		}
	}
	for _, k := range []string{"warn", "disabled", "禁用", "skip", "stopped", "⚠", "重试"} {
		if strings.Contains(low, k) {
			return "warn"
		}
	}
	return "info"
}
