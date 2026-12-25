package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
)

func TestFindingCaseToolsTaskIsolation(t *testing.T) {
	s, ownerTID, ownerIDs := testCaseServer(t)
	pg := s.m.pg

	otherTask, err := pg.CreateTask("other task", "unrelated", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.Exec(`DELETE FROM findings WHERE task_id=$1`, otherTask.ID); _ = pg.DeleteTask(otherTask.ID) })
	otherFid, err := pg.AddFinding(otherTask.ID, 0, "SQLi", "search", "high", "other", "proof", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}

	childTask, err := pg.CreateTaskWithOptions("child task", "inherited", db.TaskCreateOptions{SourceTaskIDs: []int64{ownerTID}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.DeleteTask(childTask.ID) })

	// Populate manager task registry so ResolveTask finds all three tasks.
	for _, tid := range []int64{ownerTID, otherTask.ID, childTask.ID} {
		loaded, err := pg.GetTask(tid)
		if err != nil {
			t.Fatal(err)
		}
		if s.m.tasks == nil {
			s.m.tasks = map[string]*Task{}
		}
		s.m.tasks[fmt.Sprint(tid)] = &Task{ID: fmt.Sprint(tid), SourceTaskIDs: loaded.SourceTaskIDs}
	}

	ownerCtx := agent.WithRunInfo(context.Background(), agent.RunInfo{TaskID: ownerTID})
	otherCtx := agent.WithRunInfo(context.Background(), agent.RunInfo{TaskID: otherTask.ID})
	childCtx := agent.WithRunInfo(context.Background(), agent.RunInfo{TaskID: childTask.ID})

	// Create a finding case in ownerTID first.
	merged, err := s.performFindingCaseTool(ownerCtx, "merge_finding_records", findingCaseRequest{
		TaskID: json.RawMessage(fmt.Sprint(ownerTID)),
		IDs:    []json.RawMessage{json.RawMessage(fmt.Sprint(ownerIDs[0])), json.RawMessage(fmt.Sprint(ownerIDs[1]))},
		Title:  "owner case",
		Reason: "same root cause",
	})
	if err != nil {
		t.Fatalf("owner merge failed: %v", err)
	}
	cid := merged.(map[string]string)["case_id"]

	// Unrelated task must not read or search owner's findings or cases.
	if _, err := s.performFindingCaseTool(otherCtx, "get_finding_record", findingCaseRequest{FindingID: json.RawMessage(fmt.Sprint(ownerIDs[0]))}); err == nil {
		t.Fatal("other task read owner finding record")
	}
	if _, err := s.performFindingCaseTool(otherCtx, "search_finding_duplicates", findingCaseRequest{FindingID: json.RawMessage(fmt.Sprint(ownerIDs[0]))}); err == nil {
		t.Fatal("other task searched owner duplicates")
	}
	if _, err := s.performFindingCaseTool(otherCtx, "get_finding_case", findingCaseRequest{CaseID: json.RawMessage(cid)}); err == nil {
		t.Fatal("other task read owner case")
	}
	if _, err := s.performFindingCaseTool(otherCtx, "merge_finding_records", findingCaseRequest{
		TaskID: json.RawMessage(fmt.Sprint(ownerTID)),
		IDs:    []json.RawMessage{json.RawMessage(fmt.Sprint(ownerIDs[0])), json.RawMessage(fmt.Sprint(ownerIDs[2]))},
		Title:  "hijack",
		Reason: "cross task",
	}); err == nil {
		t.Fatal("other task merged owner findings")
	}
	if _, err := s.performFindingCaseTool(otherCtx, "suggest_finding_merge", findingCaseRequest{
		TaskID: json.RawMessage(fmt.Sprint(ownerTID)),
		IDs:    []json.RawMessage{json.RawMessage(fmt.Sprint(ownerIDs[0])), json.RawMessage(fmt.Sprint(ownerIDs[2]))},
		Title:  "hijack",
		Reason: "cross task",
	}); err == nil {
		t.Fatal("other task suggested merge on owner findings")
	}
	if _, err := s.performFindingCaseTool(otherCtx, "update_finding_case_report", findingCaseRequest{
		CaseID:         json.RawMessage(cid),
		Version:        1,
		Title:          "hijack",
		Report:         completeFindingReviewReport,
		Severity:       "high",
		SeverityReason: "hijack",
	}); err == nil {
		t.Fatal("other task updated owner case report")
	}

	// Child task inheriting ownerTID may read, but must not mutate owner's cases.
	if _, err := s.performFindingCaseTool(childCtx, "get_finding_record", findingCaseRequest{FindingID: json.RawMessage(fmt.Sprint(ownerIDs[0]))}); err != nil {
		t.Fatalf("child task should read inherited finding: %v", err)
	}
	if _, err := s.performFindingCaseTool(childCtx, "get_finding_case", findingCaseRequest{CaseID: json.RawMessage(cid)}); err != nil {
		t.Fatalf("child task should read inherited case: %v", err)
	}
	if _, err := s.performFindingCaseTool(childCtx, "update_finding_case_report", findingCaseRequest{
		CaseID:         json.RawMessage(cid),
		Version:        1,
		Title:          "inherited hijack",
		Report:         completeFindingReviewReport,
		Severity:       "high",
		SeverityReason: "inherited",
	}); err == nil {
		t.Fatal("child task mutated inherited case report")
	}

	// Verify RunInfo task isolation on findingMutationTools too.
	for _, tool := range s.findingMutationTools() {
		if tool.Name() == "update_finding_record" {
			res, err := tool.Call(ownerCtx, json.RawMessage(fmt.Sprintf(`{"task_id":%d,"finding_id":%d,"severity":"low"}`, otherTask.ID, otherFid)), nil)
			if err != nil || !res.IsError {
				t.Fatalf("ownerCtx mutated otherTask finding via update_finding_record: res=%+v err=%v", res, err)
			}
		}
	}
}

func TestRetestToolRejectsConclusiveVerdictWithoutNegativeControl(t *testing.T) {
	s, fid := newRetestServer(t)
	r, c, _, err := s.m.pg.CreateFindingRetest(t.Context(), fid, "")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.m.pg.StartFindingRetest(t.Context(), r.ID); err != nil || !ok {
		t.Fatalf("start=%t err=%v", ok, err)
	}
	ctx := intercept.WithConvID(t.Context(), c.ID)
	recTool := s.findingRetestTools()[1]
	for _, verdict := range []string{"fixed", "reproduced"} {
		res, err := recTool.Call(ctx, json.RawMessage(fmt.Sprintf(`{"verdict":%q,"summary":"checked","evidence":"proof"}`, verdict)), nil)
		if err != nil {
			t.Fatal(err)
		}
		if !res.IsError {
			t.Fatalf("%s without negative_control must be rejected, got %s", verdict, res.Flatten())
		}
	}
}

func TestCheckCaseReviewScopeRejectsPartialCaseReportUpdate(t *testing.T) {
	s, task, ids := testCaseServer(t)
	ctx := t.Context()
	cid, err := s.m.pg.MergeFindingCase(ctx, task, ids[:2], "shared defect", "same root cause", "human")
	if err != nil {
		t.Fatal(err)
	}
	conv, err := s.m.pg.CreateConversation("reporter", "partial-review", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.m.pg.Exec(`DELETE FROM conversations WHERE id=$1`, conv.ID)
	raw, _ := json.Marshal(ids[:1]) // Only 1 of 2 case members selected.
	if _, err := s.m.pg.Exec(`INSERT INTO finding_case_review_runs(conversation_id,task_id,finding_ids) VALUES($1,$2,$3)`, conv.ID, task, string(raw)); err != nil {
		t.Fatal(err)
	}
	reviewCtx := intercept.WithConvID(ctx, conv.ID)
	if err := s.checkCaseReviewScope(reviewCtx, "update_finding_case_report", findingCaseRequest{CaseID: json.RawMessage(fmt.Sprint(cid))}); err == nil {
		t.Fatal("partial selection was allowed to update unified case report")
	}

	// Selecting the full case must succeed.
	fullRaw, _ := json.Marshal(ids[:2])
	if _, err := s.m.pg.Exec(`UPDATE finding_case_review_runs SET finding_ids=$2 WHERE conversation_id=$1`, conv.ID, string(fullRaw)); err != nil {
		t.Fatal(err)
	}
	if err := s.checkCaseReviewScope(reviewCtx, "update_finding_case_report", findingCaseRequest{CaseID: json.RawMessage(fmt.Sprint(cid))}); err != nil {
		t.Fatalf("full selection unexpectedly rejected: %v", err)
	}
}

func TestReviewFindingCasesCanonicalizesActiveContextTaskAlias(t *testing.T) {
	s, taskID, ids := testCaseServer(t)
	cid, err := s.m.pg.MergeFindingCase(t.Context(), taskID, ids[:2], "active alias", "same root cause", "human")
	if err != nil {
		t.Fatal(err)
	}
	s.m.active = fmt.Sprint(taskID)
	s.m.tasks = map[string]*Task{fmt.Sprint(taskID): {ID: fmt.Sprint(taskID)}}
	req := httptest.NewRequest(http.MethodPost, "/api/exploration/finding-case-review?context_task=active", strings.NewReader(fmt.Sprintf(`{"case_id":%d}`, cid)))
	w := httptest.NewRecorder()
	s.reviewFindingCases(w, req)
	// Must pass context_task ownership check (not fail with 403 inherited read-only).
	if w.Code == http.StatusForbidden {
		t.Fatalf("context_task=active was falsely rejected as inherited read-only: %d %s", w.Code, w.Body.String())
	}
}
