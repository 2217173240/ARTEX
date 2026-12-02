package server

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestGetReportExcludesTriagedFindingsPG(t *testing.T) {
	s, _, request := trafficEvidenceServer(t)
	pg := s.m.pg

	task, err := s.m.CreateTask("report triage filter", "verify report excludes triaged findings", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	taskID, _ := strconv.ParseInt(task.ID, 10, 64)
	t.Cleanup(func() { _, _ = s.m.DeleteTask(task.ID, DeleteTaskOptions{}) })

	keptNodeID, err := task.Store.AddNode(db.KindFinding, map[string]any{
		"name": "kept-sqli", "severity": "high", "summary": "valid issue",
	}, 0, "confirmed", "worker-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	fpNodeID, err := task.Store.AddNode(db.KindFinding, map[string]any{
		"name": "triaged-fp-xss", "severity": "high", "summary": "false alarm",
	}, 0, "confirmed", "worker-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pg.AddFinding(taskID, keptNodeID, "sqli", "kept-sqli", "high", "valid issue", "", "worker-1", nil); err != nil {
		t.Fatal(err)
	}
	fpFindingID, err := pg.AddFinding(taskID, fpNodeID, "xss", "triaged-fp-xss", "high", "false alarm", "", "worker-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pg.SetFindingStatus(fpFindingID, db.FindingFalsePositive); err != nil {
		t.Fatal(err)
	}

	w := request(http.MethodGet, "/api/report?task="+task.ID, "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/report status=%d body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "kept-sqli") {
		t.Errorf("report missing non-triaged finding:\n%s", body)
	}
	if strings.Contains(body, "triaged-fp-xss") {
		t.Errorf("report leaked false_positive finding:\n%s", body)
	}
	if !strings.Contains(body, "确认发现：**1** 个") || !strings.Contains(body, "研判已排除（误报/重复/忽略）：1 个") {
		t.Errorf("report summary counts wrong:\n%s", body)
	}
}
