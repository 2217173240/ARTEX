package server

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"testing"
)

func TestMCPFailureLogQuotesCRLF(t *testing.T) {
	var buf bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(prevOut); log.SetFlags(prevFlags) })

	for _, stage := range []string{"acquire", "启动自动发现"} {
		buf.Reset()
		logMCPFailure("remote", stage, errors.New("mcp http 500: bad\r\n[auth] forged line\rx\ny"))
		line := strings.TrimSuffix(buf.String(), "\n")
		if strings.ContainsAny(line, "\r\n") {
			t.Fatalf("%s: log line contains raw CR/LF: %q", stage, buf.String())
		}
		if !strings.Contains(line, `\r\n[auth] forged line`) || !strings.HasPrefix(line, "[mcp] remote "+stage+" failed: ") {
			t.Fatalf("%s: unexpected log line %q", stage, line)
		}
	}
}
