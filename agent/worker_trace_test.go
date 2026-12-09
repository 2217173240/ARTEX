package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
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

// The unified tool replaces the four overlapping trace tools in every
// built-in toolset; the legacy tools stay constructible for server delegation.
func TestWorkerTraceReplacesLegacyToolsInToolsets(t *testing.T) {
	ts := NewToolSet(nil, "")
	legacy := map[string]bool{"get_worker_output": true, "get_worker_trace": true, "search_all_worker_traces": true, "list_worker_traces": true}
	for name, tools := range map[string][]string{"planner": names(ts.PlannerTools()), "worker": names(ts.WorkerTools()), "mainagent": names(ts.MainAgentTools())} {
		has := false
		for _, n := range tools {
			if legacy[n] {
				t.Errorf("%s still exposes legacy %s", name, n)
			}
			has = has || n == "worker_trace"
		}
		if !has {
			t.Errorf("%s lacks worker_trace", name)
		}
	}
	for _, tool := range []interface{ Name() string }{ts.GetWorkerTraceTool(), ts.ListWorkerTracesTool(), ts.SearchWorkerTracesTool()} {
		if !legacy[tool.Name()] {
			t.Errorf("exported legacy accessor returned %s", tool.Name())
		}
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
