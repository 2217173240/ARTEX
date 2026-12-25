package harness

import (
	"context"
	"encoding/json"
	"iter"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	"github.com/Autumn-27/norma/tool"
)

// newProbeTool builds a read-only probe tool that records the "id" of the
// input it actually received.
func newProbeTool(t *testing.T, got *string) tool.CoreTool {
	t.Helper()
	return tool.Build(tool.Spec{
		Name: "probe",
		Schema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"id": map[string]any{"type": "string"}},
		},
		ReadOnly:   func(json.RawMessage) bool { return true },
		Concurrent: func(json.RawMessage) bool { return true },
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(_ context.Context, in json.RawMessage, _ *tool.ToolContext) (tool.Result, error) {
			var v struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(in, &v)
			*got = v.ID
			return tool.Text("ok"), nil
		},
	})
}

// TestStreamTextDeltaInsideToolArgs reproduces a production failure: an
// OpenAI-compatible gateway streams a trailing content delta ("\n\n") or
// thinking delta between the argument fragments of a legacy tool call. Those
// deltas must not finalize the in-flight tool — doing so dispatches it with a
// truncated (invalid) input, which the "{}" fallback turns into a no-input run
// while the recorded history keeps the real arguments.
func TestStreamTextDeltaInsideToolArgs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		event llm.StreamEvent
	}{
		{"text_delta", llm.StreamEvent{Type: llm.SETextDelta, Text: "\n\n"}},
		{"thinking_delta", llm.StreamEvent{Type: llm.SEThinkingDelta, Text: "still thinking"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			probe := newProbeTool(t, &got)

			var turn int32
			callModel := func(_ context.Context, _ llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
				n := atomic.AddInt32(&turn, 1)
				return func(yield func(llm.StreamEvent, error) bool) {
					if n > 1 {
						yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "done"}, nil)
						yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil)
						yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
						return
					}
					yield(llm.StreamEvent{Type: llm.SEToolUseStart, ToolID: "a", ToolName: "probe"}, nil)
					yield(llm.StreamEvent{Type: llm.SEToolInputJSON, Text: `{"id":"par`}, nil)
					yield(tc.event, nil)
					yield(llm.StreamEvent{Type: llm.SEToolInputJSON, Text: `tial"}`}, nil)
					yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "tool_use"}, nil)
					yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
				}
			}

			in := QueryInput{
				Messages:       []llm.Message{llm.UserText("go")},
				Tools:          tool.NewRegistry(probe),
				PermissionMode: permission.ModeBypass,
			}

			var term *Terminal
			for ev, err := range Query(context.Background(), in, QueryDeps{CallModel: callModel}) {
				if err != nil {
					t.Fatalf("event err: %v", err)
				}
				if ev.Kind == KindResult {
					term = ev.Terminal
				}
			}
			if term == nil || term.Reason != ReasonCompleted {
				t.Fatalf("terminal=%+v", term)
			}
			if got != "partial" {
				t.Fatalf("tool ran with id=%q, want %q (input truncated by mid-stream %s)", got, "partial", tc.name)
			}
			var asst *llm.Message
			for i := range term.Messages {
				if term.Messages[i].Role == llm.RoleAssistant {
					asst = &term.Messages[i]
					break
				}
			}
			if asst == nil {
				t.Fatalf("no assistant message: %+v", term.Messages)
			}
			for _, b := range asst.Content {
				if b.Type == llm.BlockToolUse && b.ID == "a" {
					if string(b.Input) != `{"id":"partial"}` {
						t.Fatalf("recorded input=%s, want the complete arguments", b.Input)
					}
				}
			}
		})
	}
}

// TestStreamParallelToolCallsWithTextBetween covers the parallel-call variant
// of the same failure: a stray text delta lands between two parallel tool
// calls, and the last call's final argument frame trails it. Both calls must
// run with their complete inputs.
func TestStreamParallelToolCallsWithTextBetween(t *testing.T) {
	ran := map[string]string{}
	var mu sync.Mutex
	probe := tool.Build(tool.Spec{
		Name: "probe",
		Schema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"id": map[string]any{"type": "string"}},
		},
		ReadOnly:   func(json.RawMessage) bool { return true },
		Concurrent: func(json.RawMessage) bool { return true },
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(_ context.Context, in json.RawMessage, _ *tool.ToolContext) (tool.Result, error) {
			var v struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(in, &v)
			mu.Lock()
			ran[v.ID] = "ran"
			mu.Unlock()
			return tool.Text("ok"), nil
		},
	})

	var turn int32
	callModel := func(_ context.Context, _ llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
		n := atomic.AddInt32(&turn, 1)
		return func(yield func(llm.StreamEvent, error) bool) {
			if n > 1 {
				yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "done"}, nil)
				yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil)
				yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
				return
			}
			yield(llm.StreamEvent{Type: llm.SEToolUseStart, ToolID: "a", ToolName: "probe"}, nil)
			yield(llm.StreamEvent{Type: llm.SEToolInputJSON, Text: `{"id":"first"}`}, nil)
			yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "\n"}, nil)
			yield(llm.StreamEvent{Type: llm.SEToolUseStart, ToolID: "b", ToolName: "probe"}, nil)
			yield(llm.StreamEvent{Type: llm.SEToolInputJSON, Text: `{"id":"sec`}, nil)
			yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "\n\n"}, nil)
			yield(llm.StreamEvent{Type: llm.SEToolInputJSON, Text: `ond"}`}, nil)
			yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "tool_use"}, nil)
			yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
		}
	}

	in := QueryInput{
		Messages:       []llm.Message{llm.UserText("go")},
		Tools:          tool.NewRegistry(probe),
		PermissionMode: permission.ModeBypass,
	}

	var term *Terminal
	for ev, err := range Query(context.Background(), in, QueryDeps{CallModel: callModel}) {
		if err != nil {
			t.Fatalf("event err: %v", err)
		}
		if ev.Kind == KindResult {
			term = ev.Terminal
		}
	}
	if term == nil || term.Reason != ReasonCompleted {
		t.Fatalf("terminal=%+v", term)
	}
	if len(ran) != 2 || ran["first"] == "" || ran["second"] == "" {
		t.Fatalf("tools ran=%v, want both calls with complete inputs", ran)
	}
}
