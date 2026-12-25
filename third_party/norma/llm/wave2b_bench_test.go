package llm

import "testing"

func BenchmarkStripThoughtSignatures(b *testing.B) {
	msgs := make([]Message, 80)
	for i := range msgs {
		if i%2 == 0 {
			msgs[i] = Message{
				Role: RoleAssistant,
				Content: []ContentBlock{
					{Type: BlockText, Text: "inspecting target"},
					{Type: BlockToolUse, ID: "tu", Name: "Bash", Input: []byte(`{"cmd":"ls"}`)},
				},
			}
		} else {
			msgs[i] = Message{
				Role: RoleUser,
				Content: []ContentBlock{
					{Type: BlockToolResult, ToolUseID: "tu", Content: []ContentBlock{{Type: BlockText, Text: "ok"}}},
				},
			}
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		total := 0
		for _, m := range msgs {
			total += len(stripThoughtSignatures(m.Content))
		}
		if total != 120 {
			b.Fatalf("unexpected total=%d", total)
		}
	}
}
