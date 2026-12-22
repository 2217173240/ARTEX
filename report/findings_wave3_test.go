package report

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

func TestMarkdownInlineBreakoutAndMetadataNewlines(t *testing.T) {
	f := &db.DBFinding{
		ID:              1,
		Name:            "vuln\n# forged heading\r\nnext",
		VulnClass:       "sqli\n- forged bullet",
		Severity:        "high\r\n# bad",
		Status:          "confirmed\n- bad",
		TaskDescription: "task\n# bad",
		CreatedAt:       time.Unix(0, 0),
		TrafficBindings: []db.FindingTrafficBinding{
			{
				ID:   10,
				Role: "poc\n# forged",
				Note: "line1\r# forged-cr\nline3",
				Snapshot: db.TrafficEvidenceSnapshot{
					Method: "GET`\n# forged-method",
					URL:    "https://example.com/`\r\n# forged-url",
					Status: 200,
				},
			},
		},
	}
	for name, md := range map[string]string{
		"findings": FindingsMarkdown([]*db.DBFinding{f}, time.Unix(0, 0)),
		"single":   SingleFindingMarkdown(f, time.Unix(0, 0)),
	} {
		t.Run(name, func(t *testing.T) {
			for _, line := range strings.Split(md, "\n") {
				if strings.HasPrefix(line, "# forged") || strings.HasPrefix(line, "- forged") {
					t.Fatalf("markdown breakout in %s:\n%s", name, md)
				}
				if strings.Contains(line, "# forged-method") || strings.Contains(line, "# forged-url") {
					if !strings.Contains(line, "`GET%60") || strings.Contains(line, "\n") {
						t.Fatalf("inline-code breakout in %s: %q", name, line)
					}
				}
				if strings.Contains(line, "# forged-cr") && !strings.HasPrefix(line, "   ") {
					t.Fatalf("Note CR broke list indentation in %s: %q", name, line)
				}
			}
			if strings.Contains(md, "\r") {
				t.Fatalf("raw CR left in %s:\n%q", name, md)
			}
		})
	}

	payload, err := json.Marshal(map[string]string{"name": "n\n# forged", "severity": "high\r# bad"})
	if err != nil {
		t.Fatal(err)
	}
	graphMD := Markdown(Input{
		Title:       "t\n# forged-title",
		Goal:        "g\n# forged-goal",
		GeneratedAt: time.Unix(0, 0),
		Findings:    []*db.Node{{ID: 1, Payload: payload}},
	})
	for _, line := range strings.Split(graphMD, "\n") {
		if strings.HasPrefix(strings.TrimLeft(line, " "), "# forged") {
			t.Fatalf("markdown breakout in graph report:\n%s", graphMD)
		}
	}
}

func TestFindingFilenameTrimsSeparatorAfterTruncation(t *testing.T) {
	// "case_12_high_" is 13 bytes; 106 'a's + "_" lands right on byte 120.
	f := &db.DBFinding{
		ID:           99,
		ExportCaseID: 12,
		Severity:     "high",
		Name:         strings.Repeat("a", 106) + "_" + "trailing",
	}
	got := FindingFilename(f)
	if strings.HasSuffix(got, "_.md") || strings.HasSuffix(got, "..md") {
		t.Fatalf("FindingFilename left trailing separator after truncation: %q", got)
	}
}

func TestWriteHelpersMatchStringAndByteWrappers(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	fs := []*db.DBFinding{
		{
			ID: 1, Name: "SQLi", VulnClass: "sqli", Severity: "high", Status: "confirmed",
			TaskDescription: "demo", Summary: "sum", Evidence: "ev", Report: "rep", CreatedAt: now,
			TrafficBindings: []db.FindingTrafficBinding{
				{ID: 7, Role: "poc", Note: "note", Snapshot: db.TrafficEvidenceSnapshot{Method: "GET", URL: "https://example.com/", Status: 200}},
			},
		},
	}
	var mdBuf strings.Builder
	if err := WriteFindingsMarkdown(&mdBuf, fs, now); err != nil {
		t.Fatal(err)
	}
	if mdBuf.String() != FindingsMarkdown(fs, now) {
		t.Fatal("WriteFindingsMarkdown diverged from FindingsMarkdown")
	}
	var singleBuf strings.Builder
	if err := WriteSingleFindingMarkdown(&singleBuf, fs[0], now); err != nil {
		t.Fatal(err)
	}
	if singleBuf.String() != SingleFindingMarkdown(fs[0], now) {
		t.Fatal("WriteSingleFindingMarkdown diverged from SingleFindingMarkdown")
	}
	var csvBuf strings.Builder
	if err := WriteFindingsCSV(&csvBuf, fs); err != nil {
		t.Fatal(err)
	}
	if csvBuf.String() != string(FindingsCSV(fs)) {
		t.Fatal("WriteFindingsCSV diverged from FindingsCSV")
	}
}
