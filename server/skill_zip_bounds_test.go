package server

import (
	"archive/zip"
	"bytes"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type rawSkillZipEntry struct {
	name string
	size uint64
	body string
}

func buildRawSkillZip(t *testing.T, entries []rawSkillZipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Store}
		h.UncompressedSize64 = e.size
		h.CompressedSize64 = uint64(len(e.body))
		w, err := zw.CreateRaw(h)
		if err != nil {
			t.Fatalf("CreateRaw %q: %v", e.name, err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatalf("write %q: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func checkRawSkillZip(t *testing.T, raw []byte) error {
	t.Helper()
	zr, err := newSkillZipReader(raw)
	if err != nil {
		t.Fatalf("parse zip: %v", err)
	}
	return checkSkillZipMethods(skillZipEntries(zr))
}

func TestSkillZipBoundsRejectsOversizedDeclaredSizesAndCount(t *testing.T) {
	// Single entry declaring 4 GiB must fail pre-extraction.
	bomb := buildRawSkillZip(t, []rawSkillZipEntry{{name: "SKILL.md", size: 4 << 30, body: "x"}})
	if err := checkRawSkillZip(t, bomb); err == nil || !strings.Contains(err.Error(), "单文件上限") {
		t.Fatalf("oversized single entry error = %v, want single-file limit rejection", err)
	}

	// Cumulative declared size exceeding maxSkillTotalBytes across valid-sized entries.
	var totalEntries []rawSkillZipEntry
	const chunk = maxSkillFileBytes
	count := int(maxSkillTotalBytes/chunk) + 1
	for i := range count {
		totalEntries = append(totalEntries, rawSkillZipEntry{
			name: "chunk-" + strconv.Itoa(i) + ".md",
			size: chunk,
			body: "x",
		})
	}
	if err := checkRawSkillZip(t, buildRawSkillZip(t, totalEntries)); err == nil || !strings.Contains(err.Error(), "总大小") {
		t.Fatalf("oversized total error = %v, want total-size limit rejection", err)
	}

	// Entry count exceeding maxSkillEntries.
	many := make([]rawSkillZipEntry, maxSkillEntries+1)
	for i := range many {
		many[i] = rawSkillZipEntry{name: "f" + strconv.Itoa(i) + ".md", size: 1, body: "x"}
	}
	if err := checkRawSkillZip(t, buildRawSkillZip(t, many)); err == nil || !strings.Contains(err.Error(), "超过上限") {
		t.Fatalf("excess entries error = %v, want entry-count limit rejection", err)
	}
}

func TestSkillZipBoundsRejectsDuplicatesAndUnsafePaths(t *testing.T) {
	cases := []struct {
		name    string
		entries []rawSkillZipEntry
		wantSub string
	}{
		{
			name: "ascii case duplicate",
			entries: []rawSkillZipEntry{
				{name: "SKILL.md", size: 1, body: "a"},
				{name: "skill.md", size: 1, body: "b"},
			},
			wantSub: "重复路径",
		},
		{
			name: "unicode case-folded duplicate (sigma)",
			entries: []rawSkillZipEntry{
				{name: "Σ.md", size: 1, body: "a"},
				{name: "ς.md", size: 1, body: "b"},
			},
			wantSub: "重复路径",
		},
		{
			name: "windows trailing dot and space duplicate",
			entries: []rawSkillZipEntry{
				{name: "docs/notes.md", size: 1, body: "a"},
				{name: "docs/notes.md. ", size: 1, body: "b"},
			},
			wantSub: "重复路径",
		},
		{
			name: "windows directory segment trailing dot duplicate",
			entries: []rawSkillZipEntry{
				{name: "docs/notes.md", size: 1, body: "a"},
				{name: "docs./notes.md", size: 1, body: "b"},
			},
			wantSub: "重复路径",
		},
		{
			name:    "parent traversal",
			entries: []rawSkillZipEntry{{name: "../escape.md", size: 1, body: "a"}},
			wantSub: "非法路径",
		},
		{
			name:    "nested traversal",
			entries: []rawSkillZipEntry{{name: "a/../../b.md", size: 1, body: "a"}},
			wantSub: "非法路径",
		},
		{
			name:    "backslash traversal",
			entries: []rawSkillZipEntry{{name: `a\..\..\b.md`, size: 1, body: "a"}},
			wantSub: "非法路径",
		},
		{
			name:    "absolute path",
			entries: []rawSkillZipEntry{{name: "/abs/SKILL.md", size: 1, body: "a"}},
			wantSub: "非法路径",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkRawSkillZip(t, buildRawSkillZip(t, tc.entries))
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %v, want substring %q", err, tc.wantSub)
			}
		})
	}
}

func TestSkillZipBoundsAcceptsValidArchiveConcurrently(t *testing.T) {
	raw := buildRawSkillZip(t, []rawSkillZipEntry{
		{name: "SKILL.md", size: 4, body: "body"},
		{name: "docs/notes.md", size: 4, body: "note"},
		{name: "docs/Σ-guide.md", size: 4, body: "text"},
	})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 20 {
				if err := checkRawSkillZip(t, raw); err != nil {
					t.Errorf("valid archive rejected: %v", err)
					return
				}
			}
		})
	}
	wg.Wait()
}
