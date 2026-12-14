package db

import "testing"

// TestFindingScannersMatchColumns verifies every finding query's Scan target
// list matches findingSelectCols and companion columns against live PostgreSQL.
func TestFindingScannersMatchColumns(t *testing.T) {
	d := openTestDB(t)

	id, err := d.AddFinding(0, 0, "scan-contract", "Scanner Column Parity", SeverityHigh, "summary", "evidence", "worker", nil)
	if err != nil {
		t.Fatalf("seed finding: %v", err)
	}
	t.Cleanup(func() { _, _ = d.DeleteFinding(id) })

	f, err := d.GetFinding(id)
	if err != nil || f == nil {
		t.Fatalf("GetFinding(%d) = (%v, %v)", id, f, err)
	}

	page, total, err := d.ListFindingsPage(FindingFilter{VulnClass: "scan-contract"}, 1, 5)
	if err != nil || total < 1 || len(page) == 0 {
		t.Fatalf("ListFindingsPage = (%d rows, total=%d, %v)", len(page), total, err)
	}

	exported, err := d.ListFindingsForExport(FindingFilter{}, []int64{id})
	if err != nil || len(exported) != 1 {
		t.Fatalf("ListFindingsForExport = (%d rows, %v)", len(exported), err)
	}

	listed, err := d.ListFindings(10)
	if err != nil || len(listed) == 0 {
		t.Fatalf("ListFindings = (%d rows, %v)", len(listed), err)
	}
}
