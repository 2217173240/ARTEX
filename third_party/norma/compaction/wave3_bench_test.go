package compaction

import (
	"fmt"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

func BenchmarkMicroCompactClean(b *testing.B) {
	c := New(Config{ContextWindow: 200000}, nil)
	msgs := make([]llm.Message, 0, 40)
	for i := range 20 {
		id := fmt.Sprintf("c_%d", i)
		msgs = append(msgs,
			llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: id, Name: "Bash", Input: []byte(`{"cmd":"ls"}`)}}},
			llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText(id, microClearedMessage, false)}},
		)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		out, changed := c.microCompact(msgs)
		if changed || len(out) != len(msgs) {
			b.Fatalf("changed=%v len=%d", changed, len(out))
		}
	}
}
