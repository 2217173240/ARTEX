package tool

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const defaultMaxOutput = 30000

func maxOut(tc *ToolContext) int {
	if tc != nil && tc.MaxOutputChars > 0 {
		return tc.MaxOutputChars
	}
	return defaultMaxOutput
}

var (
	persistedOutputSuffixRE = regexp.MustCompile(`\n\n\.\.\. <persisted-output>\[Output too large: full \d+ bytes / \d+ lines\.Full output saved to  [^\r\n]+ </persisted-output>$`)
	truncatedMarkerRE       = regexp.MustCompile(`\n\n\.\.\. \[\d+ characters truncated\] \.\.\.\n\n`)
)

func trimHeadUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func trimTailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return trimLeadingContinuation(s)
	}
	return trimLeadingContinuation(s[len(s)-maxBytes:])
}

func trimLeadingContinuation(s string) string {
	start := 0
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

var spillSeq atomic.Int64

// Capture bounds a tool's textual output for the model. When the output exceeds
// the limit (ToolContext.MaxOutputChars, default 30000) and the host configured
// an OutputDir, the FULL output is written to a file there and a tight head + a
// pointer to that file is returned — so the model can read slices on demand
// (grep/sed) instead of losing the overflow. Without an OutputDir it falls back
// to a head+tail truncation (the overflow is discarded). Tools that produce
// potentially large output should return Capture(tc, output) rather than the raw
// string.
func Capture(tc *ToolContext, s string) string {
	max := maxOut(tc)
	if len(s) <= max {
		return s
	}
	if tc != nil && tc.OutputDir != "" {
		if path, err := spillOutput(tc.OutputDir, s); err == nil {
			ref := path
			if tc.WorkingDir != "" {
				if rel, e := filepath.Rel(tc.WorkingDir, path); e == nil && !strings.HasPrefix(rel, "..") {
					ref = rel
				}
			}
			lines := strings.Count(s, "\n") + 1
			return trimHeadUTF8(s, max) + fmt.Sprintf(
				"\n\n... <persisted-output>[Output too large: full %d bytes / %d lines.Full output saved to  %s </persisted-output>",
				len(s), lines, ref)
		}
	}
	return truncate(s, max)
}

// alreadyCaptured reports whether s already carries a marker emitted by Capture
// or captureWriter within the caller's max budget, so untrusted output cannot
// bypass CaptureToolOutput by embedding bare marker substrings.
func alreadyCaptured(s string, max int) bool {
	if max <= 0 {
		return false
	}
	if strings.HasSuffix(s, " </persisted-output>") {
		const prefix = "\n\n... <persisted-output>[Output too large: full "
		const maxPersistedSuffixBytes = 512
		if idx := strings.LastIndex(s, prefix); idx >= 0 && idx <= max && len(s)-idx <= maxPersistedSuffixBytes && persistedOutputSuffixRE.MatchString(s[idx:]) {
			return true
		}
	}
	if len(s) <= max+96 && strings.Contains(s, "characters truncated] ...\n\n") {
		half := max / 2
		windowEnd := min(len(s), half+64)
		for _, loc := range truncatedMarkerRE.FindAllStringIndex(s[:windowEnd], -1) {
			if loc[0] <= half && len(s)-loc[1] <= half {
				return true
			}
		}
	}
	return false
}

// CaptureOnce is Capture with an idempotency guard: output a tool already ran
// through Capture (so it carries a spill pointer or truncation notice) is
// returned unchanged. This lets a single post-tool net cap every tool's output
// without re-truncating or re-spilling what built-in / MCP / custom tools
// already handled themselves. Output within the limit is a no-op either way,
// since Capture returns it unchanged.
func CaptureOnce(tc *ToolContext, s string) string {
	max := maxOut(tc)
	if len(s) <= max || alreadyCaptured(s, max) {
		return s
	}
	return Capture(tc, s)
}

// CaptureToolOutput 保留 Read 的整行分页结果和续读提示。
func CaptureToolOutput(name string, tc *ToolContext, s string) string {
	if name == "Read" {
		copyTC := ToolContext{}
		if tc != nil {
			copyTC = *tc
		}
		copyTC.MaxOutputChars = maxOut(tc) + readOutputBonus + maxLineLen + 384
		return CaptureOnce(&copyTC, s)
	}
	return CaptureOnce(tc, s)
}

func spillOutput(dir, s string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := fmt.Sprintf("output-%d-%d.txt", time.Now().Unix(), spillSeq.Add(1))
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	_, err = io.WriteString(f, s)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		_ = os.Remove(path)
		if err != nil {
			return "", err
		}
		return "", closeErr
	}
	return path, nil
}

// resolvePath joins a relative path against the working directory.
func resolvePath(tc *ToolContext, p string) string {
	if filepath.IsAbs(p) || tc == nil || tc.WorkingDir == "" {
		return p
	}
	return filepath.Join(tc.WorkingDir, p)
}

// truncate trims s to max characters, keeping head and tail.
func truncate(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	half := max / 2
	return trimHeadUTF8(s, half) + fmt.Sprintf("\n\n... [%d characters truncated] ...\n\n", len(s)-max) + trimTailUTF8(s, half)
}
