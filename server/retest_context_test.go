package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
)

func TestTruncateForContext(t *testing.T) {
	if got := truncateForContext("hello", 10); got != "hello" {
		t.Fatalf("under cap = %q, want hello", got)
	}
	if got := truncateForContext("", 10); got != "" {
		t.Fatalf("empty = %q, want empty", got)
	}
	if got := truncateForContext("exactly-ten", len("exactly-ten")); got != "exactly-ten" {
		t.Fatalf("exact cap = %q", got)
	}
	got := truncateForContext(strings.Repeat("a", 100), 10)
	if !strings.HasPrefix(got, strings.Repeat("a", 10)) || !strings.Contains(got, "truncated") {
		t.Fatalf("ascii truncation = %q", got)
	}
	// Multi-byte UTF-8 boundary truncation must never split a rune.
	multibyte := strings.Repeat("é", 10)
	got = truncateForContext(multibyte, 5)
	if !utf8.ValidString(got) || !strings.HasPrefix(got, "éé") {
		t.Fatalf("multibyte truncation = %q (valid=%v)", got, utf8.ValidString(got))
	}
}

func TestRetestContextIncludesBoundProofTraffic(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	s.ctx = context.Background()
	seedServerEvidenceFlow(t, s, "original", []byte("response body"))
	task, err := s.m.pg.CreateTask("retest proof traffic", "verify bound proof traffic", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.m.pg.DeleteTask(task.ID) })

	f, err := s.evidenceStore().Record(context.Background(), db.RecordFindingInput{
		TaskID:        task.ID,
		ExplorationID: task.ExplorationID,
		VulnClass:     "sqli",
		Name:          "retest-proof",
		Severity:      "high",
		Summary:       "sql injection",
		Evidence:      "original proof",
		Worker:        "worker-1",
	}, []db.TrafficRef{{TrafficID: "original", Role: "proof", Note: "union payload"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.m.pg.DeleteFinding(f.FindingID) })

	_, conv, _, err := s.m.pg.CreateFindingRetest(t.Context(), f.FindingID, "replay")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.m.pg.Exec(`DELETE FROM conversations WHERE id=$1`, conv.ID)
	})

	res, err := s.findingRetestTools()[0].Call(intercept.WithConvID(t.Context(), conv.ID), json.RawMessage(`{}`), nil)
	if err != nil || res.IsError {
		t.Fatalf("get_finding_retest_context failed: res=%+v err=%v", res, err)
	}
	var payload struct {
		ProofTraffic []struct {
			Role   string `json:"role"`
			Method string `json:"method"`
			URL    string `json:"url"`
			Note   string `json:"note"`
		} `json:"proof_traffic"`
	}
	if len(res.Content) == 0 {
		t.Fatal("empty get_finding_retest_context result")
	}
	if err := json.Unmarshal([]byte(res.Content[0].Text), &payload); err != nil {
		t.Fatalf("unmarshal result: %v (%s)", err, res.Content[0].Text)
	}
	if len(payload.ProofTraffic) != 1 || payload.ProofTraffic[0].Role != "proof" || payload.ProofTraffic[0].Method == "" {
		t.Fatalf("unexpected proof_traffic: %+v", payload.ProofTraffic)
	}
}

func TestSanitizeLogValue(t *testing.T) {
	in := "evil\n[auth] forged line\r\t\x7fok"
	got := sanitizeLogValue(in)
	if strings.ContainsAny(got, "\n\r\t\x7f") {
		t.Fatalf("control chars survived sanitizeLogValue: %q", got)
	}
	if got != "evil [auth] forged line   ok" {
		t.Fatalf("sanitizeLogValue = %q", got)
	}
}
