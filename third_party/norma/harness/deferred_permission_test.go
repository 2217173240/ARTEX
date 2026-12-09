package harness

import (
	"encoding/json"
	"testing"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	"github.com/Autumn-27/norma/tool"
)

func TestDeferredTodoPermission(t *testing.T) {
	for _, tc := range []struct {
		name              string
		wrapped, unlocked bool
		disallowed        []string
		outsideDeferred   bool
		wantAllowed       bool
	}{
		{name: "hidden tool direct"},
		{name: "locked wrapper", wrapped: true},
		{name: "denied target", wrapped: true, unlocked: true, disallowed: []string{"TodoWrite"}},
		{name: "denied wrapper", wrapped: true, unlocked: true, disallowed: []string{tool.ExecuteExtraToolName}},
		{name: "unlocked name outside deferred list", wrapped: true, unlocked: true, outsideDeferred: true},
		{name: "authorized", wrapped: true, unlocked: true, wantAllowed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			todos := tool.NewTodoStore()
			reg := tool.NewRegistry(todos.Tool())
			unlock := tool.NewUnlockSet()
			if tc.unlocked {
				unlock.Add("TodoWrite")
			}
			reg.Add(tool.NewExecuteExtraTool(reg, unlock))
			l := loop{in: QueryInput{Tools: reg, DeferredTools: []string{"TodoWrite"}, Disallowed: tc.disallowed, PermissionMode: permission.ModeBypass}}
			if tc.outsideDeferred {
				l.in.DeferredTools = []string{"other"}
			}
			call := llm.ContentBlock{Name: "TodoWrite", Input: json.RawMessage(`{"todos":[{"content":"fixture","status":"pending"}]}`)}
			if tc.wrapped {
				input, err := json.Marshal(map[string]any{"tool_name": call.Name, "params": call.Input})
				if err != nil {
					t.Fatal(err)
				}
				call.Name, call.Input = tool.ExecuteExtraToolName, input
			}
			result, _ := l.execOne(t.Context(), call, nil)
			if result.IsError == tc.wantAllowed || (len(todos.List()) == 1) != tc.wantAllowed {
				t.Fatalf("tool error=%v, stored todos=%d, allowed=%v", result.IsError, len(todos.List()), tc.wantAllowed)
			}
		})
	}
}
