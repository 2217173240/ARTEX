package harness

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	"github.com/Autumn-27/norma/tool"
)

// textModel ends every turn with plain text and a fixed output-token count.
func textModel(turns *int) func(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
		return func(y func(llm.StreamEvent, error) bool) {
			*turns++
			for _, e := range []llm.StreamEvent{
				{Type: llm.SETextDelta, Text: "done"},
				{Type: llm.SEMessageDelta, StopReason: "end_turn", Usage: llm.Usage{OutputTokens: 10}},
				{Type: llm.SEMessageStop},
			} {
				if !y(e, nil) {
					return
				}
			}
		}
	}
}

func runQuery(t *testing.T, in QueryInput, model func(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error]) *Terminal {
	t.Helper()
	var term *Terminal
	for ev, err := range Query(t.Context(), in, QueryDeps{CallModel: model}) {
		if err != nil {
			t.Fatal(err)
		}
		if ev.Terminal != nil {
			term = ev.Terminal
		}
	}
	if term == nil {
		t.Fatal("no terminal event")
	}
	return term
}

func countBudgetNudges(msgs []llm.Message) int {
	n := 0
	for _, m := range msgs {
		if m.Role == llm.RoleUser && strings.Contains(m.Text(), "of your token budget") {
			n++
		}
	}
	return n
}

// TokenBudget alone must not keep a finished agent talking.
func TestTokenBudgetAloneInjectsNoNudge(t *testing.T) {
	turns := 0
	term := runQuery(t, QueryInput{Tools: tool.NewRegistry(), PermissionMode: permission.ModeBypass, TokenBudget: 10000}, textModel(&turns))
	if turns != 1 || term.Reason != ReasonCompleted || countBudgetNudges(term.Messages) != 0 {
		t.Fatalf("turns=%d reason=%s nudges=%d, want 1 completed turn and no nudge", turns, term.Reason, countBudgetNudges(term.Messages))
	}
}

// ablation-staged: explicit budget nudges retain the legacy continuation behavior.
func TestTokenBudgetNudgesOptIn(t *testing.T) {
	turns := 0
	term := runQuery(t, QueryInput{Tools: tool.NewRegistry(), PermissionMode: permission.ModeBypass, TokenBudget: 10000, TokenBudgetNudges: true}, textModel(&turns))
	if turns < 2 || countBudgetNudges(term.Messages) == 0 || term.Reason != ReasonCompleted {
		t.Fatalf("turns=%d reason=%s nudges=%d, want budget continuation", turns, term.Reason, countBudgetNudges(term.Messages))
	}
}

// todoModel calls the probe tool for toolTurns turns, then ends with text, and
// records whether any request carried a todo reminder.
func todoModel(toolTurns int, sawReminder *bool) func(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	turn := 0
	return func(_ context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
		return func(y func(llm.StreamEvent, error) bool) {
			turn++
			for _, m := range req.Messages {
				if llm.IsTodoReminder(m) {
					*sawReminder = true
				}
			}
			events := []llm.StreamEvent{{Type: llm.SETextDelta, Text: "done"}, {Type: llm.SEMessageDelta, StopReason: "end_turn"}, {Type: llm.SEMessageStop}}
			if turn <= toolTurns {
				events = []llm.StreamEvent{
					{Type: llm.SEToolUseStart, ToolID: "t" + string(rune('a'+turn)), ToolName: "probe"},
					{Type: llm.SEToolInputJSON, Text: "{}"},
					{Type: llm.SEMessageDelta, StopReason: "tool_use"},
					{Type: llm.SEMessageStop},
				}
			}
			for _, e := range events {
				if !y(e, nil) {
					return
				}
			}
		}
	}
}

func seededTodos(t *testing.T) *tool.TodoStore {
	t.Helper()
	store := tool.NewTodoStore()
	in, _ := json.Marshal(map[string]any{"todos": []map[string]string{{"content": "ship it", "status": "in_progress"}}})
	if _, err := store.Tool().Call(t.Context(), in, &tool.ToolContext{}); err != nil {
		t.Fatal(err)
	}
	if len(store.List()) != 1 {
		t.Fatal("todo store not seeded")
	}
	return store
}

func probeTool() tool.CoreTool {
	return tool.Build(tool.Spec{Name: "probe", Schema: map[string]any{"type": "object"}, Run: func(context.Context, json.RawMessage, *tool.ToolContext) (tool.Result, error) {
		return tool.Text("ok"), nil
	}})
}

// A non-nil Todos store alone must not inject the periodic todo reminder.
func TestTodosAloneInjectNoReminder(t *testing.T) {
	saw := false
	term := runQuery(t, QueryInput{
		Tools: tool.NewRegistry(probeTool()), PermissionMode: permission.ModeBypass,
		Todos: seededTodos(t), TodoReminderTurnsSinceWrite: 1, TodoReminderTurnsBetweenReminder: 1,
	}, todoModel(4, &saw))
	if saw {
		t.Fatal("todo reminder injected without TodoReminders")
	}
	for _, m := range term.Messages {
		if llm.IsTodoReminder(m) {
			t.Fatal("todo reminder recorded without TodoReminders")
		}
	}
}

// ablation-staged: periodic todo reminders remain available to callers that opt in.
func TestTodoRemindersOptIn(t *testing.T) {
	saw := false
	runQuery(t, QueryInput{
		Tools: tool.NewRegistry(probeTool()), PermissionMode: permission.ModeBypass,
		Todos: seededTodos(t), TodoReminders: true, TodoReminderTurnsSinceWrite: 1, TodoReminderTurnsBetweenReminder: 1,
	}, todoModel(4, &saw))
	if !saw {
		t.Fatal("TodoReminders set but no todo reminder reached the model")
	}
}
