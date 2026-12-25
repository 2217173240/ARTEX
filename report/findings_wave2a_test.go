package report

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
)

var refUnsafeFilenameChars = regexp.MustCompile(`[^\p{L}\p{M}\p{N}._-]+`)
var refCSVNumber = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

func refFindingFilename(f *db.DBFinding) string {
	sev := nz(f.Severity, "info")
	title := findingTitle(f)
	name := fmt.Sprintf("%s_%s", sev, title)
	suffix := fmt.Sprintf("__%d", f.ID)
	if f.ExportCaseID > 0 {
		name = fmt.Sprintf("case_%d_%s", f.ExportCaseID, name)
		suffix = ""
	}
	name = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, name)
	name = refUnsafeFilenameChars.ReplaceAllString(name, "_")
	name = strings.TrimLeft(name, "._")
	if f.ExportCaseID > 0 {
		name = strings.TrimRight(name, "._")
	}
	if name == "" {
		name = fmt.Sprintf("finding_%d", f.ID)
	}
	name = path.Base(name)
	if budget := 120 - len(suffix); len(name) > budget {
		end := budget
		for !utf8.RuneStart(name[end]) {
			end--
		}
		name = name[:end]
	}
	return name + suffix + ".md"
}

func refCSVCell(s string) string {
	trimmed := strings.TrimLeftFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	})
	first, _ := utf8.DecodeRuneInString(trimmed)
	if trimmed != "" && strings.ContainsRune("=+-@＝＋－＠", first) && !refCSVNumber.MatchString(trimmed) {
		return "'" + s
	}
	if len(s) > 0 && (s[0] == '\t' || s[0] == '\r' || s[0] == '\n' || s[0] == 0) {
		return "'" + s
	}
	return s
}

func TestWave2ACSVCellParity(t *testing.T) {
	inputs := []string{
		"", " ", "\t", "\r", "\n", "\x00", "\x7f", "\u0085", "\u00a0", "\u2003", "\u200b", "\u202e",
		"=1+1", " =1+1", "\u200b=1", "\x00=1", "\u00a0@cmd",
		"+", "-", ".", "+.", "-.", "+0", "-0", "1.", ".5", "+1.2e-3", "-.5E+10", "1.2e", "1.2e+", "+1.2 ", "+1+1", "-2+3", "1.2.3",
		"＝1", "＋1", "－1", "＠1", " \u202e＋123", "\u200b－42",
		"hello", "普通中文", "123", "0", "  ordinary", "a=b", "a+b",
	}
	for _, s := range inputs {
		if got, want := csvCell(s), refCSVCell(s); got != want {
			t.Errorf("csvCell(%q) = %q, want %q", s, got, want)
		}
	}
}

func TestWave2AFindingFilenameParity(t *testing.T) {
	cases := []db.DBFinding{
		{ID: 1, Severity: "high/", Name: "sql"},
		{ID: 2, Severity: "high_", Name: "sql"},
		{ID: 3, Severity: "high/\u202e", Name: "\u202e/sql"},
		{ID: 4, Severity: "///", Name: "///"},
		{ID: 5, ExportCaseID: 9, Severity: "high/", Name: "/title."},
		{ID: 6, Severity: "info", Name: "a\x00\u202e\x00b"},
		{ID: 7, Severity: "critical", Name: "Gu\u0308venlik ثَغْرَة"},
		{ID: 8, ExportCaseID: 12, Severity: strings.Repeat("é", 40), Name: strings.Repeat("中", 40)},
		{ID: 9, Severity: "..", Name: "..."},
		{ID: 10, Severity: "high", Name: string([]byte{0xff, 0xfe, 'x'})},
	}
	for i := range cases {
		if got, want := FindingFilename(&cases[i]), refFindingFilename(&cases[i]); got != want {
			t.Errorf("case %d FindingFilename = %q, want %q", i, got, want)
		}
	}
}
