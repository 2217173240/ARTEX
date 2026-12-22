package sidequestion

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

func TestSummarizeThinkingRetryRespectsCapAndCancel(t *testing.T) {
	t.Run("cap", func(t *testing.T) {
		calls := 0
		p := fakeProvider{complete: func(_ context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			calls++
			if calls == 12 {
				return llm.Message{}, "", llm.Usage{InputTokens: 1}, llm.NewHTTPError("anthropic", 400, []byte(`{"error":{"message":"thinking mode must be between_tools"}}`))
			}
			return assistant("summary"), "end_turn", llm.Usage{InputTokens: 1}, nil
		}}
		b := &contextBuilder{service: SideQuestionService{Provider: p}, window: 32000}
		if _, err := b.summarize(t.Context(), "", strings.Repeat("x", 1_500_000)); err == nil {
			t.Fatal("expected error at call cap")
		}
		if calls != 12 {
			t.Fatalf("thinking retry bypassed cap: calls=%d, want 12", calls)
		}
	})

	t.Run("cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		calls := 0
		p := fakeProvider{complete: func(_ context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			calls++
			cancel()
			return llm.Message{}, "", llm.Usage{InputTokens: 1}, llm.NewHTTPError("anthropic", 400, []byte(`{"error":{"message":"thinking mode must be between_tools"}}`))
		}}
		b := &contextBuilder{service: SideQuestionService{Provider: p}, window: 32000}
		if _, err := b.summarize(ctx, "", "some text"); err != context.Canceled {
			t.Fatalf("err=%v, want context.Canceled", err)
		}
		if calls != 1 {
			t.Fatalf("thinking retry ran after cancellation: calls=%d, want 1", calls)
		}
	})
}

func BenchmarkAnswerStream4000x8B(b *testing.B) {
	const chunks = 4000
	chunk := "abcdefgh"
	p := fakeProvider{stream: func(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
		return func(y func(llm.StreamEvent, error) bool) {
			for range chunks {
				if !y(llm.StreamEvent{Type: llm.SETextDelta, Text: chunk}, nil) {
					return
				}
			}
			y(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
		}
	}}
	svc := SideQuestionService{Provider: p}
	req := llm.CompletionRequest{Messages: []llm.Message{llm.UserText("q")}}
	update := func(Answer) {}
	b.ReportAllocs()
	for b.Loop() {
		out, err := svc.Answer(b.Context(), req, true, update)
		if err != nil || len(out.Text) != chunks*len(chunk) {
			b.Fatalf("len=%d err=%v", len(out.Text), err)
		}
	}
}

func BenchmarkEstimateInputTokensWithTools(b *testing.B) {
	tools := make([]llm.ToolSchema, 20)
	for i := range tools {
		tools[i] = llm.ToolSchema{
			Name:        "tool_example",
			Description: "A representative tool description with <html/> & special chars",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url":    map[string]any{"type": "string", "description": "target url"},
					"method": map[string]any{"type": "string", "description": "HTTP method"},
				},
			},
		}
	}
	req := llm.CompletionRequest{
		System:   []string{"system prompt"},
		Messages: []llm.Message{llm.UserText("hello world")},
		Tools:    tools,
	}
	b.ReportAllocs()
	for b.Loop() {
		if got := EstimateInputTokens(req); got <= 0 {
			b.Fatalf("got=%d", got)
		}
	}
}

func BenchmarkBuildRequestRepeatedBudgetCheck(b *testing.B) {
	tools := make([]llm.ToolSchema, 20)
	for i := range tools {
		tools[i] = llm.ToolSchema{
			Name:        "tool_example",
			Description: "A representative tool description with <html/> & special chars",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url":    map[string]any{"type": "string", "description": "target url"},
					"method": map[string]any{"type": "string", "description": "HTTP method"},
					"body":   map[string]any{"type": "string", "description": "request body"},
				},
			},
		}
	}
	snap := Snapshot{
		Model: Model{WindowTokens: 4000},
		Request: llm.CompletionRequest{
			MaxTokens: 256,
			System:    []string{"system prompt"},
			Messages:  []llm.Message{llm.UserText("base")},
			Tools:     tools,
		},
	}
	history := make([]Exchange, 20)
	for i := range history {
		history[i] = Exchange{Ordinal: int64(i + 1), Question: strings.Repeat("q", 500), Answer: strings.Repeat("a", 500), Status: "completed"}
	}
	// Ensure toolsTokenCost matches json.Marshal sizing byte-for-byte.
	_ = json.Valid
	b.ReportAllocs()
	for b.Loop() {
		if _, err := BuildRequest(snap, history, "next"); err != nil {
			b.Fatal(err)
		}
	}
}

func TestToolsTokenCostMatchesMarshal(t *testing.T) {
	tools := []llm.ToolSchema{
		{
			Name:        "html_tool",
			Description: "Handles <script>&\"quotes\"</script> and 中文",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"x": map[string]any{"type": "string"}},
			},
		},
		{Name: "empty"},
	}
	want := 0
	for _, tool := range tools {
		b, err := json.Marshal(tool)
		if err != nil {
			t.Fatal(err)
		}
		want += (len(b)+2)/3 + 8
	}
	if got := toolsTokenCost(tools); got != want {
		t.Fatalf("toolsTokenCost=%d, want %d", got, want)
	}
}
