package compaction

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

func BenchmarkEstimateTokens(b *testing.B) {
	msgs := make([]llm.Message, 0, 102)
	for i := 0; i < 40; i++ {
		msgs = append(msgs, llm.UserText(strings.Repeat("old ", 20)))
	}
	msgs = append(msgs, llm.BoundaryMessage(llm.BoundaryMeta{Trigger: "auto", PreTokens: 5000}))
	for i := 0; i < 30; i++ {
		id := fmt.Sprintf("tu-%d", i)
		msgs = append(msgs, llm.Message{
			Role: llm.RoleAssistant,
			Content: []llm.ContentBlock{
				{Type: llm.BlockText, Text: "running check"},
				{Type: llm.BlockToolUse, ID: id, Name: "Bash", Input: []byte(`{"command":"curl -s https://example.com"}`)},
			},
		})
		msgs = append(msgs, llm.Message{
			Role: llm.RoleUser,
			Content: []llm.ContentBlock{
				llm.ToolResultText(id, strings.Repeat("response body ", 15), false),
			},
		})
	}
	c := New(Config{ContextWindow: 200000, MaxOutputTokens: 8000}, nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if got := c.count(msgs, 0); got <= 0 {
			b.Fatalf("unexpected token count %d", got)
		}
	}
}
