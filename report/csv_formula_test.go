package report

import (
	"bytes"
	"encoding/csv"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

func TestFindingsCSVFormulaNeutralization(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 30, 0, 0, time.UTC)
	findings := []*db.DBFinding{
		{
			ID:              1,
			Name:            "=1+1",
			VulnClass:       "+2+2",
			Severity:        "=high",
			Status:          "+confirmed",
			TaskDescription: "-3+3",
			Summary:         "@SUM(1,2)",
			CreatedAt:       now,
		},
		{
			ID:              2,
			Name:            " =1+1",
			VulnClass:       "\t=1+1",
			Severity:        "low",
			Status:          "pending",
			TaskDescription: "scan task",
			Summary:         "\r=1+1",
			CreatedAt:       now.Add(-1 * time.Minute),
		},
		{
			ID:              3,
			Name:            "SQL Injection",
			VulnClass:       "Injection",
			Severity:        "critical",
			Status:          "confirmed",
			TaskDescription: "主站渗透测试",
			Summary:         "  benign summary  ",
			CreatedAt:       now.Add(-2 * time.Minute),
		},
		{
			ID:              4,
			Name:            "",
			VulnClass:       "\r+cmd",
			Severity:        "",
			Status:          "",
			TaskDescription: "\t@calc",
			Summary:         "  - item",
			CreatedAt:       now.Add(-3 * time.Minute),
		},
	}

	raw := FindingsCSV(findings)
	bom := []byte{0xEF, 0xBB, 0xBF}
	if !bytes.HasPrefix(raw, bom) {
		t.Fatal("expected UTF-8 BOM prefix")
	}

	var streamed bytes.Buffer
	if err := WriteFindingsCSV(&streamed, findings); err != nil {
		t.Fatalf("WriteFindingsCSV: %v", err)
	}
	if !bytes.Equal(streamed.Bytes(), raw) {
		t.Fatal("WriteFindingsCSV output diverged from FindingsCSV")
	}

	records, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(raw, bom))).ReadAll()
	if err != nil {
		t.Fatalf("csv parse error: %v", err)
	}
	if len(records) != 5 {
		t.Fatalf("expected 5 CSV rows (header + 4 findings), got %d", len(records))
	}

	// Sorted by db.SeverityRank desc, then CreatedAt desc:
	// ID 3 (critical) -> ID 2 (low) -> ID 1 (unknown "=high", newer) -> ID 4 (empty, older).
	wantRows := []struct {
		id, name, vulnClass, sev, status, task, summary string
	}{
		{"3", "SQL Injection", "Injection", "critical", "confirmed", "主站渗透测试", "benign summary"},
		{"2", "' =1+1", "'\t=1+1", "low", "pending", "scan task", "'=1+1"},
		{"1", "'=1+1", "'+2+2", "'=high", "'+confirmed", "'-3+3", "'@SUM(1,2)"},
		{"4", "'\r+cmd", "'\r+cmd", "info", "pending", "'\t@calc", "'- item"},
	}

	for i, want := range wantRows {
		row := records[i+1]
		if row[0] != want.id || row[1] != want.name || row[2] != want.vulnClass ||
			row[3] != want.sev || row[4] != want.status || row[5] != want.task || row[7] != want.summary {
			t.Errorf("row %d = %q, want [id=%q name=%q class=%q sev=%q status=%q task=%q summary=%q]",
				i+1, row, want.id, want.name, want.vulnClass, want.sev, want.status, want.task, want.summary)
		}
	}
}
