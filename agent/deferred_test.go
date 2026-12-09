package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
)

func TestDeferredSystem_NoGlobal(t *testing.T) {
	// No global MCP names, non-empty prompt → boundary 1 enables Anthropic caching.
	sys, boundary := deferredSystem("SYS", DeferredInfo{})
	if len(sys) != 1 || sys[0] != "SYS" || boundary != 1 {
		t.Fatalf("expected [SYS],1 — got %v,%d", sys, boundary)
	}

	// Empty prompt with no guidance or deferred tools → boundary 0.
	emptySys, emptyBoundary := deferredSystem("", DeferredInfo{})
	if len(emptySys) != 1 || emptySys[0] != "" || emptyBoundary != 0 {
		t.Fatalf("expected [\"\"],0 — got %v,%d", emptySys, emptyBoundary)
	}
}

func TestDeferredSystem_WithGlobal(t *testing.T) {
	def := DeferredInfo{
		Deferred:    []string{"mcp__browser__navigate", "mcp__browser__click"},
		GlobalNames: []string{"mcp__browser__navigate", "mcp__browser__click"},
		Descs: map[string]string{
			"mcp__browser__navigate": "Navigate browser to URL\nwith extra line",
		},
	}
	sys, boundary := deferredSystem("SYS", def)
	if len(sys) != 2 || sys[0] != "SYS" {
		t.Fatalf("expected [SYS, block], got %v", sys)
	}
	if !strings.Contains(sys[1], "<available-deferred-tools>") ||
		!strings.Contains(sys[1], "mcp__browser__navigate — Navigate browser to URL with extra line") {
		t.Fatalf("block missing rendered description:\n%s", sys[1])
	}
	if boundary != len(sys) {
		t.Fatalf("boundary=%d want %d (whole prompt cached)", boundary, len(sys))
	}
}

func TestDeferredSystem_GatedNotInBlock(t *testing.T) {
	// A skill-gated server's tools are deferred but NOT in the global block.
	def := DeferredInfo{
		Deferred:    []string{"mcp__browser__navigate", "mcp__secret__do"},
		GlobalNames: []string{"mcp__browser__navigate"}, // secret gated → excluded
	}
	sys, _ := deferredSystem("SYS", def)
	if strings.Contains(sys[1], "mcp__secret__do") {
		t.Fatalf("gated tool must not appear in global block:\n%s", sys[1])
	}
	if !strings.Contains(sys[1], "mcp__browser__navigate") {
		t.Fatal("global tool should appear in block")
	}
}

func TestSeedUnlockFromHistory(t *testing.T) {
	skillCall := func(id, name string) llm.ContentBlock {
		return llm.ContentBlock{Type: llm.BlockToolUse, ID: id, Name: "Skill", Input: json.RawMessage(`{"name":"` + name + `"}`)}
	}
	msgs := []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{skillCall("1", "browsing")}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText("1", "loaded", false)}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.BlockToolUse, Name: "Bash", Input: json.RawMessage(`{}`)}, // ignored
			skillCall("2", "recon"), skillCall("3", "denied"), skillCall("4", "unfinished"),
		}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{
			llm.ToolResultText("3", "denied", true), llm.ToolResultText("2", "loaded", false),
		}},
		llm.UserText("next turn"),
		{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText("4", "unrelated", false)}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{skillCall("2", "reused-without-result")}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{skillCall("5", "duplicate-id-a"), skillCall("5", "duplicate-id-b")}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText("5", "loaded", false)}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{skillCall("6", "conflicting-results")}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText("6", "denied", true), llm.ToolResultText("6", "loaded", false)}},
	}
	var got []string
	seedUnlockFromHistory(msgs, func(name string) { got = append(got, name) })
	if strings.Join(got, ",") != "browsing,recon" {
		t.Fatalf("unlocked=%v want [browsing recon]", got)
	}
	seedUnlockFromHistory(msgs, nil) // nil → no-op, no panic
}

// TestUnlockGatingFlow mirrors what OnInvoke / seedUnlockFromHistory do: a gated
// tool starts locked and becomes callable only after its skill unlocks it.
func TestUnlockGatingFlow(t *testing.T) {
	serverTools := map[string][]string{"secret": {"mcp__secret__do"}}
	unlock := actool.NewUnlockSet("mcp__browser__navigate") // global only
	unlockSkill := func(name string) {
		if name == "unlock-secret" {
			unlock.Add(serverTools["secret"]...)
		}
	}
	if unlock.Has("mcp__secret__do") {
		t.Fatal("gated tool should start locked")
	}
	unlockSkill("unlock-secret")
	if !unlock.Has("mcp__secret__do") {
		t.Fatal("gated tool should be unlocked after skill load")
	}
}
