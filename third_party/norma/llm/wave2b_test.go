package llm

import (
	"context"
	"errors"
	"io"
	"testing"
)

func TestAnthropicStreamTruncatedEOFYieldsUnexpectedEOF(t *testing.T) {
	body := sse(
		`data: {"type":"message_start","message":{"usage":{"input_tokens":5}}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":"Bash"}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"command\":\"ls\"}"}}`,
	)
	srv, _ := captureWire(t, "/v1/messages", wireSSE(body))
	p, _ := NewProvider(Config{Format: FormatAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	var gotErr error
	for _, err := range p.Stream(context.Background(), CompletionRequest{Messages: []Message{UserText("go")}}) {
		if err != nil {
			gotErr = err
		}
	}
	if !errors.Is(gotErr, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated Anthropic SSE err=%v, want io.ErrUnexpectedEOF", gotErr)
	}
}

func TestAnthropicStreamEmptyEOFYieldsUnexpectedEOF(t *testing.T) {
	srv, _ := captureWire(t, "/v1/messages", wireSSE(""))
	p, _ := NewProvider(Config{Format: FormatAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	var gotErr error
	for _, err := range p.Stream(context.Background(), CompletionRequest{Messages: []Message{UserText("go")}}) {
		if err != nil {
			gotErr = err
		}
	}
	if !errors.Is(gotErr, io.ErrUnexpectedEOF) {
		t.Fatalf("empty Anthropic SSE err=%v, want io.ErrUnexpectedEOF", gotErr)
	}
}

func TestOpenAIResponsesStreamTruncatedEOFYieldsUnexpectedEOF(t *testing.T) {
	body := sse(
		event("response.created", `{"type":"response.created"}`),
		event("response.output_item.added", `{"type":"response.output_item.added","item":{"type":"function_call","call_id":"c1","name":"Bash"}}`),
		event("response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","delta":"{\"command\":\"ls\"}"}`),
	)
	srv, _ := captureWire(t, "/responses", wireSSE(body))
	p, _ := NewProvider(Config{Format: FormatOpenAIResponses, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	var gotErr error
	for _, err := range p.Stream(context.Background(), CompletionRequest{Messages: []Message{UserText("go")}}) {
		if err != nil {
			gotErr = err
		}
	}
	if !errors.Is(gotErr, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated OpenAI Responses SSE err=%v, want io.ErrUnexpectedEOF", gotErr)
	}
}

func TestOpenAIResponsesStreamIncompleteSucceeds(t *testing.T) {
	body := sse(
		event("response.output_text.delta", `{"type":"response.output_text.delta","delta":"partial"}`),
		event("response.incomplete", `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`),
	)
	srv, _ := captureWire(t, "/responses", wireSSE(body))
	p, _ := NewProvider(Config{Format: FormatOpenAIResponses, BaseURL: srv.URL, APIKey: "k", Model: "m"})
	for _, err := range p.Stream(context.Background(), CompletionRequest{Messages: []Message{UserText("go")}}) {
		if err != nil {
			t.Fatalf("response.incomplete returned unexpected error: %v", err)
		}
	}
}

func TestStripThoughtSignaturesCopyOnWrite(t *testing.T) {
	clean := []ContentBlock{
		{Type: BlockText, Text: "hello"},
		{Type: BlockToolResult, ToolUseID: "t1", Content: []ContentBlock{{Type: BlockText, Text: "ok"}}},
	}
	gotClean := stripThoughtSignatures(clean)
	if &gotClean[0] != &clean[0] {
		t.Fatal("clean slice without thought signatures was unnecessarily cloned")
	}

	dirty := []ContentBlock{
		{Type: BlockText, Text: "hello"},
		{Type: BlockToolResult, ToolUseID: "t1", Content: []ContentBlock{{Type: BlockToolUse, ID: "inner", Name: "Bash", ThoughtSignature: "sig-inner"}}},
	}
	gotDirty := stripThoughtSignatures(dirty)
	if dirty[1].Content[0].ThoughtSignature != "sig-inner" {
		t.Fatal("input slice was mutated")
	}
	if gotDirty[1].Content[0].ThoughtSignature != "" {
		t.Fatal("nested thought signature was not stripped")
	}
}
