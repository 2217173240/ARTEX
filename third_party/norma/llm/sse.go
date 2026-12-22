package llm

import (
	"bufio"
	"bytes"
	"io"
)

var (
	sseEventPrefix = []byte("event:")
	sseDataPrefix  = []byte("data:")
)

// sseScanner reads Server-Sent Events from a response body, yielding the
// (event, data) pair of each message. Anthropic uses named events; OpenAI uses
// bare data lines. Both are handled.
type sseScanner struct {
	r           *bufio.Reader
	buf         []byte
	lineScratch []byte
}

func newSSEScanner(body io.Reader) *sseScanner {
	return &sseScanner{r: bufio.NewReaderSize(body, 64*1024)}
}

// next returns the next event's (type, data). event is "" for bare-data streams.
// Returns io.EOF at end of stream.
func (s *sseScanner) next() (event, data string, err error) {
	buf := s.buf[:0]
	for {
		line, rerr := s.r.ReadSlice('\n')
		if rerr == bufio.ErrBufferFull {
			s.lineScratch = append(s.lineScratch[:0], line...)
			for rerr == bufio.ErrBufferFull {
				line, rerr = s.r.ReadSlice('\n')
				s.lineScratch = append(s.lineScratch, line...)
			}
			line = s.lineScratch
		}
		if rerr != nil {
			s.buf = buf
			if rerr == io.EOF && (len(buf) > 0 || event != "") {
				for len(buf) > 0 && buf[len(buf)-1] == '\n' {
					buf = buf[:len(buf)-1]
				}
				return event, string(buf), nil
			}
			return "", "", rerr
		}
		for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
			line = line[:len(line)-1]
		}
		if len(line) == 0 {
			if len(buf) > 0 || event != "" {
				s.buf = buf
				for len(buf) > 0 && buf[len(buf)-1] == '\n' {
					buf = buf[:len(buf)-1]
				}
				return event, string(buf), nil
			}
			continue
		}
		switch {
		case bytes.HasPrefix(line, sseEventPrefix):
			event = string(bytes.TrimSpace(line[len(sseEventPrefix):]))
		case bytes.HasPrefix(line, sseDataPrefix):
			d := line[len(sseDataPrefix):]
			if len(d) > 0 && d[0] == ' ' {
				d = d[1:]
			}
			buf = append(buf, d...)
			buf = append(buf, '\n')
		default:
			// comment / unknown field — ignore
		}
	}
}
