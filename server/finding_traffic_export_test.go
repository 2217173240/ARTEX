package server

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

func readZipEntries(t *testing.T, raw []byte) map[string][]byte {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string][]byte{}
	for _, entry := range archive.File {
		if _, dup := entries[entry.Name]; dup {
			t.Fatalf("duplicate archive path %q", entry.Name)
		}
		r, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		entries[entry.Name] = data
	}
	return entries
}

// One finding ID or filename can appear multiple times in an export (for
// example, a consolidated case composite and its original member with different
// content, or a pre-existing "-2" filename colliding with a suffixed copy).
// Every distinct entry must get a unique path so extractors never silently drop
// earlier files.
func TestFindingTrafficExportZipKeepsEveryEntryDistinct(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	composite := &db.DBFinding{ID: 5, Severity: "high", Name: "case", Report: "composite report body"}
	original := &db.DBFinding{ID: 5, Severity: "high", Name: "case", Report: "original report body"}
	third := &db.DBFinding{ID: 5, Severity: "high", Name: "case", Report: "third distinct body"}

	var buf bytes.Buffer
	if err := writeFindingsEvidenceZip(&buf, []*db.DBFinding{composite, original, third}, t.TempDir(), now); err != nil {
		t.Fatal(err)
	}
	entries := readZipEntries(t, buf.Bytes())
	if len(entries) != 3 {
		t.Fatalf("got %d archive entries (%v), want 3 distinct reports", len(entries), entries)
	}
	var joined strings.Builder
	for _, raw := range entries {
		joined.Write(raw)
	}
	for _, want := range []string{"composite report body", "original report body", "third distinct body"} {
		if !strings.Contains(joined.String(), want) {
			t.Errorf("archive lost report content %q", want)
		}
	}
}

// Identical entries repeated across findings are written once rather than
// emitting duplicate ZIP headers with the same path.
func TestFindingTrafficExportZipWritesIdenticalEntryOnce(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	a := &db.DBFinding{ID: 5, Severity: "high", Name: "case", Report: "same report"}
	b := &db.DBFinding{ID: 5, Severity: "high", Name: "case", Report: "same report"}

	var buf bytes.Buffer
	if err := writeFindingsEvidenceZip(&buf, []*db.DBFinding{a, b}, t.TempDir(), now); err != nil {
		t.Fatal(err)
	}
	entries := readZipEntries(t, buf.Bytes())
	if len(entries) != 1 {
		t.Fatalf("got %d archive entries, want 1 deduplicated entry", len(entries))
	}
}

// zipEntryIndex must skip an already-occupied "-2" path when resolving a
// collision on the base name.
func TestFindingTrafficExportZipEntryIndexSkipsPreoccupiedSuffix(t *testing.T) {
	idx := newZipEntryIndex()
	p1, w1 := idx.plan("high_case__5.md", contentSum([]byte("one")))
	p2, w2 := idx.plan("high_case__5-2.md", contentSum([]byte("preoccupied")))
	p3, w3 := idx.plan("high_case__5.md", contentSum([]byte("two")))
	p4, w4 := idx.plan("high_case__5.md", contentSum([]byte("two")))
	if p1 != "high_case__5.md" || !w1 {
		t.Fatalf("first = (%q, %v)", p1, w1)
	}
	if p2 != "high_case__5-2.md" || !w2 {
		t.Fatalf("second = (%q, %v)", p2, w2)
	}
	if p3 != "high_case__5-3.md" || !w3 {
		t.Fatalf("third = (%q, %v), want preoccupied -2 skipped to -3", p3, w3)
	}
	if p4 != "high_case__5-3.md" || w4 {
		t.Fatalf("fourth = (%q, %v), want dedup against -3", p4, w4)
	}
}
