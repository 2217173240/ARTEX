package llm

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncatePreservesUTF8Boundary(t *testing.T) {
	cjk := strings.Repeat("中文测试😀", 20)
	for _, max := range []int{1, 2, 4, 5, 7, 13, 14} {
		got := truncate(cjk, max)
		if !utf8.ValidString(got) {
			t.Errorf("truncate(max=%d) = %q is invalid UTF-8", max, got)
		}
		if !strings.HasSuffix(got, "…") {
			t.Errorf("truncate(max=%d) missing ellipsis: %q", max, got)
		}
	}
}

func makePlainHistory(turns int) []Message {
	msgs := make([]Message, 0, turns*2)
	for i := range turns {
		id := fmt.Sprintf("call_%d", i)
		msgs = append(msgs,
			Message{
				Role: RoleAssistant,
				Content: []ContentBlock{
					TextBlock("checking endpoint"),
					{Type: BlockToolUse, ID: id, Name: "Bash", Input: []byte(`{"command":"curl -s https://example.com"}`)},
				},
			},
			Message{
				Role: RoleUser,
				Content: []ContentBlock{
					ToolResultText(id, "HTTP/1.1 200 OK\nContent-Type: text/plain\nhello", false),
				},
			},
		)
	}
	return msgs
}

func BenchmarkOAMessagesMarshalPlainText(b *testing.B) {
	p := &openaiProvider{cfg: Config{Model: "gpt-test"}}
	req := CompletionRequest{System: []string{"system prompt"}, Messages: makePlainHistory(200), MaxTokens: 1024}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		raw, err := p.buildBody(req, true)
		if err != nil || len(raw) == 0 {
			b.Fatal(err)
		}
	}
}

func BenchmarkORInputMarshalPlainText(b *testing.B) {
	p := &openaiResponsesProvider{cfg: Config{Model: "gpt-test"}}
	req := CompletionRequest{System: []string{"system prompt"}, Messages: makePlainHistory(200), MaxTokens: 1024}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		raw, err := p.buildBody(req, true)
		if err != nil || len(raw) == 0 {
			b.Fatal(err)
		}
	}
}

func BenchmarkFilterThinkingBlocksClean(b *testing.B) {
	msgs := makePlainHistory(200)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		out := filterThinkingBlocks(msgs, false)
		if len(out) != len(msgs) {
			b.Fatal(len(out))
		}
	}
}

func BenchmarkPairToolBlocksClean(b *testing.B) {
	msgs := makePlainHistory(200)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		out := PairToolBlocks(msgs)
		if len(out) != len(msgs) {
			b.Fatal(len(out))
		}
	}
}

func BenchmarkSanitizeOpenAIMessagesClean(b *testing.B) {
	msgs := toOpenAIMessages("system prompt", makePlainHistory(200))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		out := sanitizeOpenAIMessages(msgs, false)
		if len(out) != len(msgs) {
			b.Fatal(len(out))
		}
	}
}

func BenchmarkAccumulatorIndexedChunks(b *testing.B) {
	const numTools = 20
	const chunksPerTool = 10
	events := make([]StreamEvent, 0, numTools*(chunksPerTool+1))
	idxs := make([]int, numTools)
	for i := range numTools {
		idxs[i] = i
		events = append(events, StreamEvent{Type: SEToolUseStart, ToolID: fmt.Sprintf("id%d", i), ToolName: "Bash", ToolIndex: &idxs[i]})
		events = append(events, StreamEvent{Type: SETextDelta, Text: "x"})
	}
	for range chunksPerTool {
		for i := range numTools {
			events = append(events, StreamEvent{Type: SEToolInputJSON, Text: `"a":1,`, ToolIndex: &idxs[i]})
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		acc := NewAccumulator()
		for _, ev := range events {
			acc.Add(ev)
		}
		if len(acc.blocks) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkMessageText(b *testing.B) {
	m := Message{
		Role: RoleAssistant,
		Content: []ContentBlock{
			TextBlock("alpha "),
			TextBlock("beta "),
			TextBlock("gamma "),
			TextBlock("delta "),
			TextBlock("epsilon "),
			TextBlock("zeta "),
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if len(m.Text()) == 0 {
			b.Fatal("empty")
		}
	}
}
