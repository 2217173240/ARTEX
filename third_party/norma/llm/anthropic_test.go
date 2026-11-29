package llm

import (
	"strings"
	"testing"
)

func TestAnthropicConfigThinkingDisabledStripsReplayedThinking(t *testing.T) {
	stub := sse(`data: {"type":"message_stop"}`, ``)
	req := CompletionRequest{
		// req.Thinking intentionally unset: inherits Config.ThinkingType.
		Messages: []Message{
			UserText("hi"),
			{Role: RoleAssistant, Content: []ContentBlock{
				{Type: BlockThinking, Thinking: "SECRET_THOUGHT", Signature: "sig"},
				TextBlock("visible answer"),
			}},
		},
	}

	raw, m := captureReq(t, Config{Format: FormatAnthropic, ThinkingType: "disabled"}, req, stub)
	if thinkingType(m) != "disabled" {
		t.Fatalf("thinking.type = %q, want disabled", thinkingType(m))
	}
	if strings.Contains(raw, "SECRET_THOUGHT") {
		t.Fatal("replayed thinking block must be stripped when Config.ThinkingType is disabled")
	}
	if !strings.Contains(raw, "visible answer") {
		t.Fatal("sibling text block should survive")
	}

	rawEnabled, mEnabled := captureReq(t, Config{Format: FormatAnthropic, ThinkingType: "enabled"}, req, stub)
	if thinkingType(mEnabled) != "enabled" {
		t.Fatalf("thinking.type = %q, want enabled", thinkingType(mEnabled))
	}
	if !strings.Contains(rawEnabled, "SECRET_THOUGHT") {
		t.Fatal("replayed thinking block should survive when Config.ThinkingType is enabled")
	}
}
