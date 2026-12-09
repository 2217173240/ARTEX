package noa

import (
	"strings"
	"testing"
)

func TestBuildSystemPromptLegacyDefaultUnchanged(t *testing.T) {
	got := BuildSystemPrompt(Sections{})
	want := strings.Join([]string{SystemPromptHeader, sectionNoaTags, sectionSummariesInContext, sectionArchive}, "\n\n")
	if got != want {
		t.Fatal("BuildSystemPrompt(Sections{}) changed the legacy prompt")
	}
	if HowToCompressRulesFor(nil) != HowToCompressRules {
		t.Fatal("HowToCompressRulesFor(nil) changed the legacy rules")
	}
}

func TestArchiveGuidanceNamesOnlyRegisteredTools(t *testing.T) {
	cases := []struct {
		name    string
		tools   []string
		want    []string
		wantNot []string
	}{
		{"read+grep", []string{"Read", "Grep", "Bash"}, []string{`Grep(pattern="refresh token"`, "with the Read tool"}, []string{"Bash(command="}},
		{"read+bash", []string{"Read", "Bash"}, []string{`Bash(command="grep -rn 'refresh token' <archive root>")`, "with the Read tool"}, []string{"Grep("}},
		{"bash only", []string{"Bash"}, []string{`Bash(command="grep -rn 'refresh token' <archive root>")`, `Bash(command="cat <path>")`}, []string{"Grep(", "Read tool"}},
		{"read only", []string{"Read"}, []string{"with the Read tool"}, []string{"Grep(", "Bash(", "grepping"}},
		{"grep only", []string{"Grep"}, []string{"no tool available in this session can open"}, []string{"Grep(", "Bash(", "Read tool"}},
		{"empty", []string{}, []string{"no tool available in this session can open", "this session cannot open it"}, []string{"Grep(", "Bash(", "Read tool", "read the\n  archive file"}},
	}
	for _, tc := range cases {
		prompt := BuildSystemPrompt(Sections{Tools: tc.tools})
		archive := prompt[strings.Index(prompt, "THE ARCHIVE"):]
		for _, w := range tc.want {
			if !strings.Contains(prompt, w) {
				t.Errorf("%s: prompt missing %q", tc.name, w)
			}
		}
		for _, w := range tc.wantNot {
			// The NOA TAGS example legitimately shows src="Read" as tag
			// metadata; tool teaching lives in the later sections.
			if strings.Contains(prompt[strings.Index(prompt, "COMPRESSION SUMMARIES"):], w) {
				t.Errorf("%s: prompt teaches %q, which is not registered", tc.name, w)
			}
		}
		if !strings.Contains(archive, "<noa-archive") {
			t.Errorf("%s: archive section lost its tag example", tc.name)
		}
	}
}

func TestCompressRulesNameOnlyRegisteredTools(t *testing.T) {
	for _, tc := range []struct {
		tools   []string
		want    string
		wantNot []string
	}{
		{[]string{"Read", "Grep"}, "read that path with the Read tool, or\ngrep the archive directory with Grep.", nil},
		{[]string{"Read"}, "read that path with the Read tool. Never ask", []string{"Read tool, or", "with Grep", "with Bash"}},
		{[]string{"Bash"}, "print that path with Bash (cat), or\ngrep the archive directory with Bash (grep -rn).", []string{"Read tool"}},
		{[]string{}, "THE ARCHIVE IS NOT READABLE IN THIS SESSION", []string{"Read tool", "MORE aggressive"}},
	} {
		got := HowToCompressRulesFor(tc.tools)
		if got == HowToCompressRules {
			t.Errorf("tools %v: rules unchanged; the replacement target drifted", tc.tools)
		}
		if !strings.Contains(got, tc.want) {
			t.Errorf("tools %v: rules missing %q", tc.tools, tc.want)
		}
		for _, w := range tc.wantNot {
			if strings.Contains(got, w) {
				t.Errorf("tools %v: rules contain %q", tc.tools, w)
			}
		}
	}
}

func TestRenderNudgeTextUsesRegisteredTools(t *testing.T) {
	_, text := RenderNudgeText(NudgeDecision{}, NudgeSections{Tools: []string{}})
	if !strings.Contains(text, "THE ARCHIVE IS NOT READABLE IN THIS SESSION") || strings.Contains(text, "Read tool") {
		t.Fatal("nudge with no readers still teaches the Read tool")
	}
	_, legacy := RenderNudgeText(NudgeDecision{}, NudgeSections{})
	if !strings.Contains(legacy, addendumAccessDefault) {
		t.Fatal("nudge with nil Tools lost the legacy archive guidance")
	}
}
