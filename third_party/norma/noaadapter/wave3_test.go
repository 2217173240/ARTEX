package noaadapter

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/compaction"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/noa"
)

func TestOverflowWindowFromAPIErrorNoFallthrough(t *testing.T) {
	inner := &llm.APIError{
		Provider:   "openai",
		StatusCode: 400,
		Message:    "request rejected",
		Body:       `{"error":{"message":"request rejected"}}`,
		Kind:       llm.KindContextOverflow,
	}
	wrapped := fmt.Errorf("outer context (maximum context length is 99999): %w", inner)
	if got := overflowWindowFromError(wrapped); got != 0 {
		t.Fatalf("overflowWindowFromError fell through to wrapper text: got %d, want 0", got)
	}
}

func TestSessionViewSentTokensMatchesCompactionEstimate(t *testing.T) {
	// noaadapter.projectBlock drops standalone BlockImage, so verify both
	// Session.View's sent-token path and compaction.EstimateTokens agree and
	// that compaction.EstimateTokens accounts for BlockImage (2000 tokens).
	sess := simSession(t, 200000)
	msgs := []llm.Message{userText(strings.Repeat("a", 800))}
	out := sess.View(msgs)
	if got, want := sess.sentTokens(), compaction.EstimateTokens(out); got != want {
		t.Fatalf("sentTokens()=%d, want compaction.EstimateTokens(out)=%d", got, want)
	}
	imgMsgs := []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{llm.ImageBlock("image/png", "iVBORw0KGgo=")},
	}}
	if got := compaction.EstimateTokens(imgMsgs); got != 2000 {
		t.Fatalf("compaction.EstimateTokens(image)=%d, want 2000", got)
	}
}

func BenchmarkSessionView200Turns(b *testing.B) {
	sess, err := newSession(Options{
		ArchiveBaseDir:    b.TempDir(),
		SessionID:         "bench",
		ModelContextLimit: 200000,
	})
	if err != nil {
		b.Fatal(err)
	}
	msgs := make([]llm.Message, 0, 400)
	payload := strings.Repeat("status=200 path=/api/v1/items\n", 10)
	for i := range 200 {
		id := fmt.Sprintf("call_%d", i)
		msgs = append(msgs,
			llm.Message{
				Role: llm.RoleAssistant,
				Content: []llm.ContentBlock{
					llm.TextBlock("checking next endpoint"),
					{Type: llm.BlockToolUse, ID: id, Name: "Bash", Input: []byte(`{"cmd":"curl -i"}`)},
				},
			},
			llm.Message{
				Role: llm.RoleUser,
				Content: []llm.ContentBlock{
					llm.ToolResultText(id, payload, false),
				},
			},
		)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		out := sess.View(msgs)
		if len(out) == 0 {
			b.Fatal("empty view")
		}
	}
}

func BenchmarkStripRefTag30KB(b *testing.B) {
	s := strings.Repeat("line of untrusted tool output here\n", 900)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if len(StripRefTag(s)) != len(s) {
			b.Fatal("modified")
		}
	}
}

func BenchmarkDeriveMessageID30KB(b *testing.B) {
	s := strings.Repeat("line of untrusted tool output here\n", 900)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if len(DeriveMessageID(noa.RoleTool, noa.CTToolResult, s, "call_1", "Bash")) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkDropEmpty(b *testing.B) {
	msgs := make([]llm.Message, 200)
	for i := range msgs {
		if i%2 == 0 {
			msgs[i] = llm.Message{
				Role: llm.RoleAssistant,
				Content: []llm.ContentBlock{
					{Type: llm.BlockToolUse, ID: "c", Name: "Bash", Input: []byte(`{}`)},
				},
			}
		} else {
			msgs[i] = llm.UserText("result body")
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if len(dropEmpty(msgs)) != len(msgs) {
			b.Fatal("unexpected length")
		}
	}
}
