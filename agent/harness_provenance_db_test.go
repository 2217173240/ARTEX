package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// PostgreSQL-backed behavior of the harness simplifications: direct activity
// provenance, unified worker_trace, finding-id resolution and the quantitative
// / evaluator gate on prove_goal. Skips like the rest of the DB suite when no
// database is configured.

func provenanceFixture(t *testing.T) (*db.DB, *db.ExplorationStore, int64, int64, int64) {
	t.Helper()
	d := testDB(t)
	t.Cleanup(func() { d.Close() })
	task, err := d.CreateTask("provenance fixture", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	es := d.Exploration(task.ExplorationID)
	intent, err := es.AddIntent(map[string]any{"summary": "fingerprint the site"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = es.AppendActivity(db.Activity{NodeID: &intent, Worker: "w", Kind: "tool_use", Tool: "Bash", ToolUseID: "tu-1", Detail: `{"command":"curl -sI http://target"}`}); err != nil {
		t.Fatal(err)
	}
	result, err := es.AppendActivity(db.Activity{NodeID: &intent, Worker: "w", Kind: "tool_result", Tool: "Bash", ToolUseID: "tu-1", Summary: "server: nginx/1.25", Detail: "HTTP/1.1 200 OK\nserver: nginx/1.25",
		Metadata: json.RawMessage(`{"execution_provenance":"runtime","result_disposition":"actual","output_scope":"saved_tool_result"}`)})
	if err != nil {
		t.Fatal(err)
	}
	return d, es, task.ID, intent, result
}

func TestRecordFactWithDirectActivityProvenance(t *testing.T) {
	_, es, taskID, intent, result := provenanceFixture(t)
	ts := NewToolSet(es, "worker")
	ts.SetTaskID(taskID)
	ts.SetOwnerNode(intent)

	got := evidenceCall(t, ts.recordFact(), map[string]any{
		"summary": "站点运行 nginx 1.25", "detail": "server: nginx/1.25", "evidence": "curl -sI → server: nginx/1.25",
		"confidence": "observed", "activity_ids": []int64{result},
	}, false)
	if !strings.HasPrefix(got, "fact recorded:") {
		t.Fatalf("record_fact with activity_ids: %s", got)
	}
	if w := ts.Writes(); w.Facts != 1 || w.Observations != 1 || w.Qualifications != 1 {
		t.Fatalf("one call must produce observation + audit + fact, got %+v", w)
	}

	// The tool_use row is not a tool result; ownership is enforced by the store.
	toolUse := result - 1
	evidenceCall(t, ts.recordFact(), map[string]any{"summary": "bad source", "activity_ids": []int64{toolUse}}, true)
	// Mixing the direct path with the legacy audit path is rejected.
	evidenceCall(t, ts.recordFact(), map[string]any{"summary": "mixed", "activity_ids": []int64{result}, "audit_id": 1}, true)

	// Another intent cannot cite this intent's tool result.
	other, err := es.AddIntent(map[string]any{"summary": "other"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	evidenceCall(t, ts.recordFact(), map[string]any{"summary": "foreign source", "intent_id": other, "activity_ids": []int64{result}}, true)
}

func TestReportFindingValidatesActivityProvenance(t *testing.T) {
	_, es, taskID, intent, result := provenanceFixture(t)
	ts := NewToolSet(es, "worker")
	ts.SetTaskID(taskID)
	ts.SetOwnerNode(intent)
	base := map[string]any{"vulnclass": "info", "name": "版本泄露", "severity": "low", "summary": "响应头泄露 nginx 版本", "intent_id": intent, "evidence": "curl -sI"}

	bad := map[string]any{}
	for k, v := range base {
		bad[k] = v
	}
	bad["activity_ids"] = []int64{result + 1000}
	evidenceCall(t, ts.addFinding(), bad, true)

	base["activity_ids"] = []int64{result}
	got := evidenceCall(t, ts.addFinding(), base, false)
	if !strings.HasPrefix(got, "finding recorded:") {
		t.Fatalf("report_finding: %s", got)
	}
	findings, err := es.ReportFindings(context.Background())
	if err != nil || len(findings) != 1 {
		t.Fatalf("findings=%v err=%v", findings, err)
	}
	var payload struct {
		Evidence struct {
			PoC string `json:"poc"`
		} `json:"evidence"`
	}
	_ = json.Unmarshal(findings[0].Payload, &payload)
	if !strings.Contains(payload.Evidence.PoC, fmt.Sprintf("#%d(Bash)", result)) {
		t.Fatalf("validated provenance not kept with the evidence: %s", findings[0].Payload)
	}
}

func TestReportFindingBlockedByEvaluatorRejection(t *testing.T) {
	_, es, taskID, intent, _ := provenanceFixture(t)
	ts := NewToolSet(es, "worker")
	ts.SetTaskID(taskID)
	ts.SetOwnerNode(intent)
	ts.SetEvaluatorGate(EvaluatorGate{Finding: &IsolatedEvaluator{Provider: &verdictProvider{reply: `{"verdict":"reject","reason":"仅版本匹配"}`}}})
	got := evidenceCall(t, ts.addFinding(), map[string]any{"vulnclass": "rce", "name": "疑似 RCE", "severity": "critical", "summary": "版本命中 CVE", "intent_id": intent}, true)
	if !strings.Contains(got, "独立复核未通过") {
		t.Fatalf("rejection reason not surfaced: %s", got)
	}
	if findings, _ := es.ReportFindings(context.Background()); len(findings) != 0 {
		t.Fatalf("rejected finding was recorded: %d", len(findings))
	}
}

func TestWorkerTraceUnifiedModes(t *testing.T) {
	_, es, taskID, intent, result := provenanceFixture(t)
	if _, err := es.AppendActivity(db.Activity{NodeID: &intent, Worker: "w", Kind: "result", Summary: "done: nginx", Detail: "识别出 nginx 1.25"}); err != nil {
		t.Fatal(err)
	}
	if err := es.SetIntentState(intent, "done"); err != nil {
		t.Fatal(err)
	}
	ts := NewToolSet(es, "planner")
	ts.SetTaskID(taskID)
	tool := ts.workerTrace()

	list := callReadJSON(t, tool, `{}`).(map[string]any)
	if works := list["works"].([]any); len(works) != 1 {
		t.Fatalf("list mode: %v", list)
	}
	out := callReadJSON(t, tool, fmt.Sprintf(`{"mode":"output","intent_id":%d}`, intent)).(map[string]any)
	if out["final_text"] != "识别出 nginx 1.25" {
		t.Fatalf("output mode: %v", out)
	}
	steps := callReadJSON(t, tool, fmt.Sprintf(`{"intent_id":%d}`, intent)).(map[string]any)
	if len(steps["steps"].([]any)) == 0 {
		t.Fatalf("steps mode: %v", steps)
	}
	detail := callReadJSON(t, tool, fmt.Sprintf(`{"intent_id":%d,"step_ids":[%d]}`, intent, result)).(map[string]any)
	if s := detail["steps"].([]any); len(s) != 1 || !strings.Contains(s[0].(map[string]any)["detail"].(string), "nginx/1.25") {
		t.Fatalf("detail mode: %v", detail)
	}
	search := callReadJSON(t, tool, `{"q":"nginx/1.25"}`).(map[string]any)
	if len(search["hits"].([]any)) == 0 {
		t.Fatalf("search mode: %v", search)
	}
}

func TestProveGoalQuantitativeAndEvaluatorGate(t *testing.T) {
	_, es, taskID, intent, _ := provenanceFixture(t)
	goal, err := es.AddGoal(map[string]any{"text": "至少确认 1 个漏洞"}, "goals")
	if err != nil {
		t.Fatal(err)
	}
	ts := NewToolSet(es, "worker")
	ts.SetTaskID(taskID)
	ts.SetOwnerNode(intent)
	fact := evidenceCall(t, ts.recordFact(), map[string]any{"summary": "站点运行 nginx", "intent_id": intent}, false)
	var factID int64
	fmt.Sscanf(fact, "fact recorded: %d", &factID)

	planner := NewToolSet(es, "planner")
	planner.SetTaskID(taskID)
	prove := func(extra map[string]any, wantErr bool) string {
		in := map[string]any{"goal_id": goal, "evidence_id": factID, "reason": "r"}
		for k, v := range extra {
			in[k] = v
		}
		return evidenceCall(t, planner.proveGoal(), in, wantErr)
	}
	// Declared requirement unmet by the measured count: rejected, goal stays open.
	if got := prove(map[string]any{"requirements": []map[string]any{{"metric": MetricFindingsTotal, "required": 1}}}, true); !strings.Contains(got, "量化条件未满足") {
		t.Fatalf("quantitative guard: %s", got)
	}
	if n, _ := es.GetNode(goal); n.State == "met" {
		t.Fatal("goal marked met despite unmet requirement")
	}
	// Evaluator rejection blocks even without declared requirements.
	planner.SetEvaluatorGate(EvaluatorGate{Goal: &IsolatedEvaluator{Provider: &verdictProvider{reply: `{"verdict":"reject","reason":"证据与目标无关"}`}}})
	prove(nil, true)
	// The judge may surface a quantitative condition; Go checks it.
	planner.SetEvaluatorGate(EvaluatorGate{Goal: &IsolatedEvaluator{Provider: &verdictProvider{reply: `{"verdict":"pass","reason":"ok","requirements":[{"metric":"findings_total","required":1}]}`}}})
	prove(nil, true)
	// Passing judge and satisfied requirement close the goal.
	planner.SetEvaluatorGate(EvaluatorGate{Goal: &IsolatedEvaluator{Provider: &verdictProvider{reply: `{"verdict":"pass","reason":"ok"}`}}})
	if got := prove(map[string]any{"requirements": []map[string]any{{"metric": MetricFactsTotal, "required": 1}}}, false); !strings.Contains(got, "marked met") {
		t.Fatalf("satisfied proof: %s", got)
	}
}

func TestGoalMetRejectsOpenCriticalIntentsAndUnmetRequirements(t *testing.T) {
	_, es, taskID, _, _ := provenanceFixture(t)
	critID, err := es.AddIntent(map[string]any{"summary": "verify critical RCE path"}, 9, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	planner := NewToolSet(es, "planner")
	planner.SetTaskID(taskID)

	// Open critical intent (priority >= 8) blocks premature goal_met.
	if got := evidenceCall(t, planner.goalMet(), map[string]any{"reason": "looks done"}, true); !strings.Contains(got, "关键意图") || planner.GoalMet {
		t.Fatalf("goal_met bypassed open critical intent %d: %s", critID, got)
	}
	if err := es.SetIntentState(critID, "done"); err != nil {
		t.Fatal(err)
	}
	// Declared quantitative requirement still blocks goal_met when unmet.
	if got := evidenceCall(t, planner.goalMet(), map[string]any{
		"reason":       "done",
		"requirements": []map[string]any{{"metric": MetricFindingsTotal, "required": 1}},
	}, true); !strings.Contains(got, "量化条件未满足") || planner.GoalMet {
		t.Fatalf("goal_met bypassed quantitative requirement: %s", got)
	}
}

func TestFindingRefResolverAgainstStore(t *testing.T) {
	_, es, taskID, intent, _ := provenanceFixture(t)
	ts := NewToolSet(es, "worker")
	ts.SetTaskID(taskID)
	ts.SetOwnerNode(intent)
	evidenceCall(t, ts.addFinding(), map[string]any{"vulnclass": "info", "name": "n", "severity": "low", "summary": "s", "intent_id": intent}, false)
	refs, err := explorationFindingRefs(context.Background(), es)
	if err != nil || len(refs) != 1 || refs[0].RecordID <= 0 || refs[0].NodeID <= 0 {
		t.Fatalf("refs=%+v err=%v", refs, err)
	}
	for _, id := range []int64{refs[0].RecordID, refs[0].NodeID} {
		got, ok, err := resolveFindingRef(refs, id)
		if err != nil || !ok || got != refs[0] {
			t.Fatalf("resolve %d → %+v ok=%v err=%v", id, got, ok, err)
		}
	}
}
