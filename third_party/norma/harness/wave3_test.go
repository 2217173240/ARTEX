package harness

import (
	"fmt"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

func TestJSONValidRejectsNegativeDepth(t *testing.T) {
	invalid := []string{"}{", "][", "{} } {", `{"a":1}}{`, `}{"a":1}`}
	for _, s := range invalid {
		if jsonValid(s) {
			t.Errorf("jsonValid(%q) = true, want false", s)
		}
	}
	valid := []string{`{}`, `{"a":[1,2],"b":"}{"}`, `[{"k":"v"}]`}
	for _, s := range valid {
		if !jsonValid(s) {
			t.Errorf("jsonValid(%q) = false, want true", s)
		}
	}
}

func BenchmarkToolStreamBufferCloseLegacy(b *testing.B) {
	const numCalls = 40
	events := make([]llm.StreamEvent, 0, numCalls*3)
	for i := range numCalls {
		events = append(events,
			llm.StreamEvent{Type: llm.SEToolUseStart, ToolID: fmt.Sprintf("c%d", i), ToolName: "Bash"},
			llm.StreamEvent{Type: llm.SEToolInputJSON, Text: `{"cmd":"echo ok","timeout":30}`},
			llm.StreamEvent{Type: llm.SEToolUseStop},
		)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		buf := newToolStreamBuffer()
		for _, ev := range events {
			buf.add(ev)
		}
		_, _, _ = buf.finish(true)
	}
}
