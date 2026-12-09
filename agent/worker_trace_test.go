package agent

import (
	"database/sql/driver"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/harness"
)

func TestWorkerTraceModeInference(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`{}`, "list"},
		{`{"q":"token"}`, "search"},
		{`{"intent_id":5}`, "steps"},
		{`{"intent_id":"5","q":"token"}`, "steps"},
		{`{"intent_id":5,"step_ids":[1,2]}`, "detail"},
		{`{"mode":"output","intent_id":5}`, "output"},
		{`{"mode":"list","intent_id":5}`, "list"},
	}
	for _, tc := range cases {
		var a workerTraceArgs
		if err := json.Unmarshal([]byte(tc.in), &a); err != nil {
			t.Fatal(err)
		}
		if got := a.resolveMode(); got != tc.want {
			t.Fatalf("%s → %s, want %s", tc.in, got, tc.want)
		}
	}
}

// Built-in toolsets preserve the exact trace tool names referenced by the
// untouched pentest prompts, while all trace tools share the unified read model.
func TestWorkerTracePreservesPromptToolSurface(t *testing.T) {
	ts := NewToolSet(nil, "")
	if got := ts.workerTrace().Name(); got != "worker_trace" {
		t.Fatalf("workerTrace tool name = %q, want worker_trace", got)
	}
	legacy := map[string]bool{"get_worker_output": true, "get_worker_trace": true, "search_all_worker_traces": true, "list_worker_traces": true}
	for name, tools := range map[string][]string{"planner": names(ts.PlannerTools()), "worker": names(ts.WorkerTools()), "mainagent": names(ts.MainAgentTools())} {
		found := 0
		for _, n := range tools {
			if legacy[n] {
				found++
			}
		}
		if found == 0 {
			t.Errorf("%s missing expected trace tools", name)
		}
	}
	for _, tool := range []interface{ Name() string }{ts.GetWorkerTraceTool(), ts.ListWorkerTracesTool(), ts.SearchWorkerTracesTool()} {
		if !legacy[tool.Name()] {
			t.Errorf("exported legacy accessor returned %s", tool.Name())
		}
	}
	// Runtime hints/triggers must never reference unregistered worker_trace.
	if got := truncOutput(strings.Repeat("x", 40), 10); strings.Contains(got, "worker_trace") || !strings.Contains(got, "get_worker_output") {
		t.Errorf("truncOutput referenced wrong trace tool: %q", got)
	}
	if got := renderTriggers(strictDB(t, sqlStep{query: nodeQuery, args: []driver.Value{int64(1), int64(9)}}).Exploration(9), []TriggerEvent{{Kind: "finding", IntentID: 1, Detail: "demo"}}); strings.Contains(got, "worker_trace") || !strings.Contains(got, "get_worker_output") {
		t.Errorf("renderTriggers referenced wrong trace tool: %q", got)
	}
	if got := reasonHint[harness.ReasonModelError]; strings.Contains(strings.ReplaceAll(got, "get_worker_trace", ""), "worker_trace") || !strings.Contains(got, "get_worker_trace") {
		t.Errorf("reasonHint[ReasonModelError] referenced wrong trace tool: %q", got)
	}
}

func names[T interface{ Name() string }](tools []T) []string {
	out := make([]string, len(tools))
	for i, tool := range tools {
		out[i] = tool.Name()
	}
	return out
}

func TestValidateFindingActivities(t *testing.T) {
	intent := int64(10)
	other := int64(11)
	acts := []db.Activity{
		{ID: 1, NodeID: &intent, Kind: "tool_result", Tool: "Bash"},
		{ID: 2, NodeID: &intent, Kind: "text"},
		{ID: 3, NodeID: &other, Kind: "tool_result", Tool: "Bash"},
		{ID: 4, NodeID: &intent, Kind: "tool_result", Tool: "HTTP", Inherited: true},
	}
	line, err := validateFindingActivities(acts, []int64{1}, intent)
	if err != nil || !strings.Contains(line, "#1(Bash)") {
		t.Fatalf("valid provenance rejected: %q %v", line, err)
	}
	for _, id := range []int64{2, 3, 4, 99} {
		if _, err := validateFindingActivities(acts, []int64{id}, intent); err == nil {
			t.Fatalf("activity %d must be rejected", id)
		}
	}
}
