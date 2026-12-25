package compaction

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

func TestEstimateTokensForAPIMatchesMessagesForAPI(t *testing.T) {
	cases := []struct {
		name string
		msgs []llm.Message
	}{
		{"empty", nil},
		{"boundary_and_orphans", []llm.Message{
			llm.UserText(strings.Repeat("before boundary ", 50)),
			llm.BoundaryMessage(llm.BoundaryMeta{Trigger: "auto", PreTokens: 1200}),
			{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText("orphan-res", "should be dropped", false)}},
			{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
				{Type: llm.BlockText, Text: "hello"},
				{Type: llm.BlockThinking, Thinking: "some thought"},
				{Type: llm.BlockToolUse, ID: "dangling", Name: "Bash", Input: []byte(`{"command":"ignored"}`)},
				{Type: llm.BlockToolUse, ID: "paired", Name: "Read", Input: []byte(`{"file_path":"a.go"}`)},
			}},
			{Role: llm.RoleUser, Content: []llm.ContentBlock{
				{Type: llm.BlockToolResult, ToolUseID: "paired", Content: []llm.ContentBlock{
					{Type: llm.BlockText, Text: strings.Repeat("content ", 12)},
					{Type: llm.BlockImage},
				}},
			}},
		}},
		{"no_boundary_multiple_pairs", func() []llm.Message {
			out := make([]llm.Message, 0, 20)
			for i := 0; i < 10; i++ {
				id := fmt.Sprintf("id-%d", i)
				out = append(out, llm.Message{
					Role: llm.RoleAssistant,
					Content: []llm.ContentBlock{
						{Type: llm.BlockToolUse, ID: id, Name: "Bash", Input: []byte(`{"command":"ls"}`)},
					},
				})
				out = append(out, llm.Message{
					Role: llm.RoleUser,
					Content: []llm.ContentBlock{
						llm.ToolResultText(id, "result text", false),
					},
				})
			}
			return out
		}()},
	}
	c := New(Config{ContextWindow: 200000, MaxOutputTokens: 8000}, nil)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := EstimateTokens(llm.MessagesForAPI(tc.msgs)) * 4 / 3
			got := c.count(tc.msgs, 0)
			if got != want {
				t.Fatalf("count()=%d, want %d", got, want)
			}
		})
	}
}
