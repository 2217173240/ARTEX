package agent

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

var goalAddedRe = regexp.MustCompile(`goal added: (\d+)`)

func goalIDsOf(t *testing.T, body string) []int64 {
	t.Helper()
	if m := goalAddedRe.FindStringSubmatch(body); m != nil {
		v, _ := strconv.ParseInt(m[1], 10, 64)
		return []int64{v}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("unexpected set_goals result %q: %v", body, err)
	}
	list, _ := m["ids"].([]any)
	out := make([]int64, 0, len(list))
	for _, v := range list {
		if f, ok := v.(float64); ok {
			out = append(out, int64(f))
		}
	}
	return out
}

func TestSetGoalsIsIdempotent(t *testing.T) {
	_, es, ts, _ := factToolFixture(t)
	tool := ts.setGoals()

	call := func(in string) []int64 {
		t.Helper()
		res, err := tool.Call(context.Background(), json.RawMessage(in), nil)
		if err != nil {
			t.Fatalf("set_goals: %v", err)
		}
		return goalIDsOf(t, res.Flatten())
	}

	first := call(`{"text":"document the exposed services with evidence"}`)
	second := call(`{"text":"  Document the   exposed services WITH evidence "}`)
	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("expected one id per call, got %v and %v", first, second)
	}
	if first[0] != second[0] {
		t.Fatalf("retry created a new goal: %d then %d", first[0], second[0])
	}

	batch := call(`{"goals":[{"text":"verify the TLS configuration"},{"text":"Verify the TLS configuration"}]}`)
	if len(batch) != 2 || batch[0] == 0 || batch[0] != batch[1] {
		t.Fatalf("duplicate inside a batch was not collapsed: %v", batch)
	}

	goals, err := es.ListByKind(db.KindGoal, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(goals) != 2 {
		t.Fatalf("expected 2 goals, got %d", len(goals))
	}
}

func TestSetGoalsRejectsOperatorObjectiveVerbatim(t *testing.T) {
	_, es, ts, _ := factToolFixture(t)
	const objective = "Take control of market.example.net control plane and reach billing"
	const desc = "complete takeover"
	ts.operatorGoal = objective
	ts.operatorDesc = desc
	tool := ts.setGoals()

	call := func(in string) string {
		t.Helper()
		res, err := tool.Call(context.Background(), json.RawMessage(in), nil)
		if err != nil {
			t.Fatalf("set_goals: %v", err)
		}
		return res.Flatten()
	}

	out := call(`{"text":"` + objective + `"}`)
	if !strings.Contains(out, "copied back") {
		t.Fatalf("verbatim objective was accepted as a goal: %s", out)
	}
	out = call(`{"text":"  take CONTROL of market.example.net   control plane and reach billing "}`)
	if !strings.Contains(out, "copied back") {
		t.Fatalf("objective with different spacing/case was accepted: %s", out)
	}

	goals, err := es.ListByKind(db.KindGoal, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(goals) != 0 {
		t.Fatalf("rejected goals were stored anyway: %d", len(goals))
	}

	out = call(`{"text":"document which admin endpoints answer without a session, with request and response evidence"}`)
	if strings.Contains(out, "copied back") {
		t.Fatalf("a real goal was rejected: %s", out)
	}
	goals, err = es.ListByKind(db.KindGoal, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(goals) != 1 {
		t.Fatalf("expected one stored goal, got %d", len(goals))
	}
}
