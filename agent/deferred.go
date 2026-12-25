package agent

import (
	"encoding/json"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
)

// RenderDeferredBlock mirrors tool.RenderDeferredToolsBlock but annotates each
// name with its description ("name — desc") when the host provides one so the
// model can discover when a deferred custom/MCP tool applies.
func RenderDeferredBlock(names []string, descs map[string]string) string {
	if len(names) == 0 {
		return ""
	}
	if len(descs) == 0 {
		return actool.RenderDeferredToolsBlock(names)
	}
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	var b strings.Builder
	b.WriteString("<available-deferred-tools>\n")
	for _, n := range sorted {
		b.WriteString(n)
		if d := strings.TrimSpace(descs[n]); d != "" {
			d = strings.Join(strings.Fields(d), " ")
			if utf8.RuneCountInString(d) > 160 {
				d = string([]rune(d)[:160]) + "…"
			}
			b.WriteString(" — ")
			b.WriteString(d)
		}
		b.WriteByte('\n')
	}
	b.WriteString("</available-deferred-tools>\n")
	b.WriteString("IMPORTANT: The tools listed above are deferred — they are NOT in your tool list. ")
	b.WriteString("To use one you MUST first discover it via " + actool.SearchExtraToolsName +
		" (returns its schema), then invoke it via " + actool.ExecuteExtraToolName + ".\n")
	b.WriteString("Tool priority: use core tools for core tasks (e.g. bash/curl for HTTP); " +
		"only use " + actool.ExecuteExtraToolName + " for a deferred tool when the task truly needs it.")
	return b.String()
}

// deferredSystem builds an agent's system-prompt segments and cache boundary from
// its DeferredInfo. When globally-available MCP tools are present, their names + a
// "prefer core tools" instruction render into a <available-deferred-tools> block
// placed as the LAST static system-prompt segment, with DynamicBoundary set so the
// whole (session-fixed) system prompt — including the block — is cached (design doc
// §2.1 / C1). Skill-gated MCP names are NOT in this block; they surface when their
// skill loads. Even when no global block is added, a non-empty sysText gets
// boundary 1 so Anthropic prompt caching marks it with cache_control: ephemeral.
func deferredSystem(sysText string, def DeferredInfo) (system []string, boundary int) {
	sysText += def.FindingGuidance + def.CaseGuidance
	block := RenderDeferredBlock(def.GlobalNames, def.Descs)
	if block == "" {
		if sysText == "" {
			return []string{sysText}, 0
		}
		return []string{sysText}, 1
	}
	system = []string{sysText, block}
	boundary = len(system) // b >= len → whole system prompt cached (SDK guard)
	return system, boundary
}

// seedUnlockFromHistory replays successful Skill() invocations in the conversation so
// their skill-gated MCPs are re-unlocked on a resumed session (design doc C2). The
// main agent builds a fresh session each turn; its in-memory unlock set would
// otherwise reset, leaving the model able to see a skill-revealed tool name yet
// unable to call it. No-op when unlockSkill is nil (no deferred tools).
func seedUnlockFromHistory(msgs []llm.Message, unlockSkill func(string)) {
	if unlockSkill == nil {
		return
	}
	for i, m := range msgs {
		if m.Role != llm.RoleAssistant || i+1 == len(msgs) || msgs[i+1].Role != llm.RoleUser {
			continue
		}
		hasSkill := false
		for _, b := range m.Content {
			if b.Type == llm.BlockToolUse && b.Name == "Skill" && b.ID != "" {
				hasSkill = true
				break
			}
		}
		if !hasSkill {
			continue
		}
		uses := m.ToolUses()
		callCounts := make(map[string]int, len(uses))
		for _, b := range uses {
			callCounts[b.ID]++
		}
		success := make(map[string]bool, len(uses))
		for _, b := range msgs[i+1].Content {
			if b.Type == llm.BlockToolResult {
				_, duplicate := success[b.ToolUseID]
				success[b.ToolUseID] = !duplicate && !b.IsError
			}
		}
		for _, b := range uses {
			if b.Name != "Skill" || b.ID == "" || callCounts[b.ID] != 1 || !success[b.ID] {
				continue
			}
			var in struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(b.Input, &in) == nil && in.Name != "" {
				unlockSkill(in.Name)
			}
		}
	}
}
