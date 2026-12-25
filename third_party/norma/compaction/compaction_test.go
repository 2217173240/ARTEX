package compaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

func makeToolExchange(idx int, toolName, resultText string) []llm.Message {
	id := fmt.Sprintf("call_%d", idx)
	return []llm.Message{
		{
			Role: llm.RoleAssistant,
			Content: []llm.ContentBlock{{
				Type:  llm.BlockToolUse,
				ID:    id,
				Name:  toolName,
				Input: json.RawMessage(`{}`),
			}},
		},
		{
			Role: llm.RoleUser,
			Content: []llm.ContentBlock{{
				Type:      llm.BlockToolResult,
				ToolUseID: id,
				Content:   []llm.ContentBlock{llm.TextBlock(resultText)},
			}},
		},
	}
}

func toolResultText(m llm.Message) string {
	if len(m.Content) == 0 || len(m.Content[0].Content) == 0 {
		return ""
	}
	return m.Content[0].Content[0].Text
}

func TestMicroCompactExtraToolsAndPrefixes(t *testing.T) {
	payload := strings.Repeat("x", 400)
	var msgs []llm.Message
	tools := []string{
		"traffic_detail",
		"mcp__demo__scan",
		"add_intent", // non-compactable: must never be cleared
		"traffic_detail",
		"mcp__demo__fetch",
		"Read",
		"traffic_list",
		"mcp__other__info",
	}
	for i, name := range tools {
		msgs = append(msgs, makeToolExchange(i, name, fmt.Sprintf("%s-%d-%s", name, i, payload))...)
	}

	c := New(Config{
		ContextWindow:         1000,
		MaxOutputTokens:       100,
		ExtraCompactableTools: []string{"traffic_detail", "traffic_list"},
		CompactablePrefixes:   []string{"mcp__"},
	}, nil)

	out := c.Pre(context.Background(), msgs, 0)

	// Compactable tool order: 0(traffic_detail), 1(mcp__demo__scan), 3(traffic_detail),
	// 4(mcp__demo__fetch), 5(Read), 6(traffic_list), 7(mcp__other__info) -> 7 total.
	// microKeepRecent = 5, so 0 and 1 must be cleared; 3,4,5,6,7 kept; 2 (non-compactable) kept.
	for i := range tools {
		resMsg := out[i*2+1]
		got := toolResultText(resMsg)
		switch i {
		case 0, 1:
			if got != microClearedMessage {
				t.Fatalf("tool %d (%s) = %q, want cleared", i, tools[i], got)
			}
		default:
			if got == microClearedMessage {
				t.Fatalf("tool %d (%s) was unexpectedly cleared", i, tools[i])
			}
		}
	}

	// Default config (empty ExtraCompactableTools/CompactablePrefixes) must leave
	// host-specific tools and mcp__ calls untouched.
	plain := New(Config{ContextWindow: 1000, MaxOutputTokens: 100}, nil)
	plainOut := plain.Pre(context.Background(), msgs, 0)
	for i := range tools {
		if got := toolResultText(plainOut[i*2+1]); got == microClearedMessage {
			t.Fatalf("default config unexpectedly cleared tool %d (%s)", i, tools[i])
		}
	}
}

func makeExtraToolExchange(idx int, inputJSON, resultText string) []llm.Message {
	id := fmt.Sprintf("extra_%d", idx)
	return []llm.Message{
		{
			Role: llm.RoleAssistant,
			Content: []llm.ContentBlock{{
				Type:  llm.BlockToolUse,
				ID:    id,
				Name:  "ExecuteExtraTool",
				Input: json.RawMessage(inputJSON),
			}},
		},
		{
			Role: llm.RoleUser,
			Content: []llm.ContentBlock{{
				Type:      llm.BlockToolResult,
				ToolUseID: id,
				Content:   []llm.ContentBlock{llm.TextBlock(resultText)},
			}},
		},
	}
}

func TestMicroCompactExecuteExtraToolDeferredCalls(t *testing.T) {
	payload := strings.Repeat("z", 400)
	inputs := []string{
		`{"tool_name":"mcp__demo__scan","params":{}}`,
		`{"name":"mcp__demo__fetch"}`,
		`{"tool_name":"add_intent","params":{}}`, // non-compactable: must stay untouched
		`{"tool_name":"mcp__demo__a"}`,
		`{"tool_name":"mcp__demo__b"}`,
		`{"tool_name":"mcp__demo__c"}`,
		`{"tool_name":"mcp__demo__d"}`,
		`{"tool_name":"mcp__demo__e"}`,
	}
	var msgs []llm.Message
	for i, in := range inputs {
		msgs = append(msgs, makeExtraToolExchange(i, in, fmt.Sprintf("res-%d-%s", i, payload))...)
	}

	c := New(Config{
		ContextWindow:       1000,
		MaxOutputTokens:     100,
		CompactablePrefixes: []string{"mcp__"},
	}, nil)

	out := c.Pre(context.Background(), msgs, 0)

	// 7 compactable ExecuteExtraTool calls (0,1,3,4,5,6,7); microKeepRecent=5 clears 0 and 1,
	// keeps 2 (non-compactable add_intent) and 3..7.
	for i := range inputs {
		got := toolResultText(out[i*2+1])
		switch i {
		case 0, 1:
			if got != microClearedMessage {
				t.Fatalf("extra tool %d (%s) = %q, want cleared", i, inputs[i], got)
			}
		default:
			if got == microClearedMessage {
				t.Fatalf("extra tool %d (%s) was unexpectedly cleared", i, inputs[i])
			}
		}
	}
}

func TestMicroCompactIgnoresPreBoundaryResults(t *testing.T) {
	payload := strings.Repeat("a", 800)
	var msgs []llm.Message
	// Put more than microKeepRecent compactable exchanges behind a boundary.
	for i := range microKeepRecent + 3 {
		msgs = append(msgs, makeToolExchange(i, "Read", payload)...)
	}
	msgs = append(msgs, llm.BoundaryMessage(llm.BoundaryMeta{Trigger: "auto", PreTokens: 50000}))
	// Post-boundary content is tiny locally (e.g. non-ASCII/dense text undercounted
	// by chars/4), while lastInputTokens accurately reports that we are over threshold.
	msgs = append(msgs, llm.UserText("hi"))
	msgs = append(msgs, llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("ok")}})

	sumCalls := 0
	c := New(Config{ContextWindow: 100000, MaxOutputTokens: 8000, KeepRecent: 1}, func(context.Context, []llm.Message) (string, error) {
		sumCalls++
		return "Summary:\npost-boundary digest", nil
	})
	// lastInputTokens is over autoThreshold (79000), local estimate is ~1 token.
	out := c.Pre(context.Background(), msgs, 85000)
	if sumCalls != 1 {
		t.Fatalf("autoCompact calls = %d, want 1 (pre-boundary microCompact must not discard lastInputTokens)", sumCalls)
	}
	if got := toolResultText(out[1]); got == microClearedMessage {
		t.Fatal("pre-boundary tool result was modified by microCompact")
	}
}

func TestCompactorTrippedRecoversOnReactiveAndCooldown(t *testing.T) {
	var msgs []llm.Message
	for i := range 10 {
		msgs = append(msgs, llm.UserText(fmt.Sprintf("msg-%d %s", i, strings.Repeat("x", 100))))
	}
	shouldFail := true
	calls := 0
	c := New(Config{ContextWindow: 100000, MaxOutputTokens: 8000, KeepRecent: 2}, func(context.Context, []llm.Message) (string, error) {
		calls++
		if shouldFail {
			return "", errors.New("transient summarizer outage")
		}
		return "Summary:\nrecovered", nil
	})
	for range maxAutoCompactFails {
		_ = c.Pre(context.Background(), msgs, 90000)
	}
	if !c.tripped {
		t.Fatal("expected compactor to trip after maxAutoCompactFails consecutive errors")
	}
	callsBeforeOpen := calls
	_ = c.Pre(context.Background(), msgs, 90000)
	if calls != callsBeforeOpen {
		t.Fatal("expected tripped compactor to skip immediate Pre retry")
	}

	// Summarizer recovers: Reactive prompt-too-long must retry and reset tripped.
	shouldFail = false
	out, shrank := c.Reactive(context.Background(), msgs)
	if !shrank || boundaryCount(out) != 1 || c.tripped {
		t.Fatalf("expected Reactive to recover after outage: shrank=%v boundaries=%d tripped=%v", shrank, boundaryCount(out), c.tripped)
	}

	// Trip again and verify Pre recovers after the cooldown turns elapse.
	shouldFail = true
	for range maxAutoCompactFails {
		_ = c.Pre(context.Background(), msgs, 90000)
	}
	if !c.tripped {
		t.Fatal("expected second trip")
	}
	shouldFail = false
	recovered := false
	for range 20 {
		out := c.Pre(context.Background(), msgs, 90000)
		if boundaryCount(out) > 0 && !c.tripped {
			recovered = true
			break
		}
	}
	if !recovered {
		t.Fatal("tripped compactor never recovered across subsequent Pre calls")
	}
}

func TestAutoThresholdNeverUnderflowsSmallWindow(t *testing.T) {
	for _, cfg := range []Config{
		{ContextWindow: 32000, MaxOutputTokens: 20000},
		{ContextWindow: 4000, MaxOutputTokens: 20000},
		{ContextWindow: 1000, MaxOutputTokens: 1000},
	} {
		c := New(cfg, nil)
		if got := c.autoThreshold(); got <= 0 {
			t.Fatalf("Config=%+v: autoThreshold() = %d, want > 0", cfg, got)
		}
	}
}
