package agent

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

func TestConstraintBlockEmpty(t *testing.T) {
	if got := constraintBlock(nil); got != "" {
		t.Fatalf("nil store: %q", got)
	}
	d := testDB(t)
	defer d.Close()
	task, err := d.CreateTask("Constraint fixture", "Check authorized endpoint", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	ts := d.Exploration(task.ExplorationID)
	if got := constraintBlock(ts); got != "" {
		t.Fatalf("empty constraints: %q", got)
	}
	if _, err = ts.AddConstraint("allow", " \t ", "human"); err != nil {
		t.Fatal(err)
	}
	if got := constraintBlock(ts); got != "" {
		t.Fatalf("blank constraint: %q", got)
	}
}

func TestConstraintBlockReachesPlannerAndWorker(t *testing.T) {
	oldAugment, oldResolve := ToolAugment, ToolResolve
	t.Cleanup(func() { ToolAugment, ToolResolve = oldAugment, oldResolve })
	ToolAugment = nil
	ToolResolve = nil

	for _, role := range []string{"planner", "worker"} {
		for _, inject := range []bool{true, false} {
			name := role + "/disabled"
			if inject {
				name = role + "/enabled"
			}
			t.Run(name, func(t *testing.T) {
				d := testDB(t)
				defer d.Close()
				goal := "Check HTTP status of https://api.example.test/health."
				task, err := d.CreateTask("Constraint injection fixture", goal, nil, 0, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer d.DeleteTask(task.ID)
				ts := d.Exploration(task.ExplorationID)
				rules := []db.Constraint{
					{Kind: "allow", Text: "Public proxies may be used."},
					{Kind: "deny", Text: "Do not issue DELETE requests."},
					{Kind: "allow", Text: "Authorized target scope: https://api.example.test on port 443."},
				}
				for _, r := range rules {
					if _, err = ts.AddConstraint(r.Kind, r.Text, "human"); err != nil {
						t.Fatal(err)
					}
				}
				block := constraintBlock(ts)
				for _, semantic := range []string{
					"限制约束绑定真实目标与真实操作",
					"别名/CNAME",
					"平台授权拒绝不是靶标防御",
					"并非完整靶标白名单",
					"均为硬边界",
				} {
					if !strings.Contains(block, semantic) {
						t.Fatalf("missing constraint semantic %q in:\n%s", semantic, block)
					}
				}

				requests := 0
				provider := &captureSystemProvider{
					onReq: func(_ int, req llm.CompletionRequest) []llm.StreamEvent {
						requests++
						system := strings.Join(req.System, "\n\n")
						for _, r := range rules {
							if strings.Contains(system, r.Text) != inject {
								t.Fatalf("%s constraint inject=%v rule=%q", role, inject, r.Text)
							}
						}
						if inject && !strings.Contains(system, block) {
							t.Fatalf("%s missing full constraint block", role)
						}
						return []llm.StreamEvent{
							{Type: llm.SEMessageStart},
							{Type: llm.SETextDelta, Text: "done"},
							{Type: llm.SEMessageStop, StopReason: "end_turn"},
						}
					},
				}

				if role == "planner" {
					planner := NewPlanner(provider, "fixture", t.TempDir(), nil, 100000, 2)
					planner.SetNonStreaming(func() bool { return true })
					planner.SetConstraintInject(func() bool { return inject })
					_, _, _ = planner.Plan(t.Context(), task.ID, nil, ts, goal, nil, nil)
				} else {
					id, e := ts.AddIntent(map[string]any{"summary": goal}, 0, nil, "fixture")
					if e != nil {
						t.Fatal(e)
					}
					intent, e := ts.GetNode(id)
					if e != nil {
						t.Fatal(e)
					}
					worker := NewWorker(provider, "fixture", t.TempDir(), nil, 100000, 2)
					worker.SetNonStreaming(func() bool { return true })
					worker.SetConstraintInject(func() bool { return inject })
					if _, _, err = worker.Execute(t.Context(), "fixture-worker", task.ID, nil, ts, intent, nil, nil, nil, nil); err != nil {
						t.Fatal(err)
					}
				}
				if requests == 0 {
					t.Fatal("expected at least one LLM request")
				}
			})
		}
	}
}
