package noa

import (
	"fmt"
	"strings"
	"testing"
)

const overlapLongSummary = "This is a sufficiently detailed summary of the compressed conversation span that exceeds the minimum summary length."

type overlapMemArchiver struct {
	written map[string][]byte
}

func newOverlapMemArchiver() *overlapMemArchiver {
	return &overlapMemArchiver{written: map[string][]byte{}}
}

func (a *overlapMemArchiver) Write(_ Tier, blockID, _, _ string, content []byte) (string, string, error) {
	path := "/archive/" + blockID + ".md"
	a.written[path] = append([]byte(nil), content...)
	return path, blockID + ".md", nil
}

func (a *overlapMemArchiver) Remove(path string) error {
	delete(a.written, path)
	return nil
}

func (a *overlapMemArchiver) count() int { return len(a.written) }

func overlapMsg(id string, role Role, ct ContentType, text string) CoreMessage {
	return CoreMessage{ID: id, Role: role, ContentType: ct, Text: text}
}

func overlapCall(id, callID, toolName string) CoreMessage {
	return CoreMessage{ID: id, Role: RoleAssistant, ContentType: CTToolCall, ToolCallID: callID, ToolName: toolName, Text: `{"path":"a.go"}`}
}

func overlapResult(id, callID, toolName string) CoreMessage {
	return CoreMessage{ID: id, Role: RoleTool, ContentType: CTToolResult, ToolCallID: callID, ToolName: toolName, Text: strings.Repeat("r", 6000)}
}

func overlapThink(id string) CoreMessage {
	return CoreMessage{ID: id, Role: RoleAssistant, ContentType: CTReasoning, Text: strings.Repeat("t", 6000)}
}

// overlapFixture creates one leading prompt message (m00001), n compressible
// messages of length chars (m00002..m0000(n+1)), plus 5 short trailing
// messages that fill DefaultConfig's soft protected tail.
func overlapFixture(t *testing.T, n, chars int) []CoreMessage {
	t.Helper()
	msgs := make([]CoreMessage, 0, n+6)
	msgs = append(msgs, overlapMsg("init", RoleUser, CTText, strings.Repeat("u", chars)))
	for i := 1; i <= n; i++ {
		role := RoleAssistant
		if i%2 == 1 {
			role = RoleUser
		}
		msgs = append(msgs, overlapMsg(fmt.Sprintf("msg-%d", i), role, CTText, strings.Repeat("m", chars)))
	}
	for i := range 5 {
		role := RoleAssistant
		if i == 4 {
			role = RoleUser
		}
		msgs = append(msgs, overlapMsg(fmt.Sprintf("tail-%d", i), role, CTText, strings.Repeat("z", 4500)))
	}
	return msgs
}

func TestApplyCompressionOverlapAfterPairAdjustment(t *testing.T) {
	for _, tc := range []struct {
		name        string
		left, right CoreMessage
	}{
		{"tool pair", overlapCall("call", "read1", "Read"), overlapResult("result", "read1", "Read")},
		{"reasoning", overlapThink("thought"), overlapMsg("answer", RoleAssistant, CTText, strings.Repeat("a", 6000))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Adjacent requests expand to cover the same exchange. Keep the
			// earlier span and leave the unrelated third range untouched.
			msgs := overlapFixture(t, 6, 6000)
			msgs[2], msgs[3] = tc.left, tc.right
			msgs[4].Role = RoleUser // end the assistant burst
			cfg := DefaultConfig(200000)
			view := ProcessTurn(ProcessTurnInput{Messages: msgs, State: CreateInitialState("sess", "/archive"), Config: cfg})
			arch := newOverlapMemArchiver()
			res := ApplyCompression(ApplyInput{
				Ranges: []CompressRange{
					{StartRef: "m00002", EndRef: "m00003", Summary: overlapLongSummary},
					{StartRef: "m00004", EndRef: "m00005", Summary: overlapLongSummary},
					{StartRef: "m00006", EndRef: "m00007", Summary: overlapLongSummary},
				},
				Messages: view.Messages, State: view.State, Config: cfg, CallID: "c", Archiver: arch,
			})
			if len(res.Errors) != 0 {
				t.Fatal(res.Errors)
			}
			if len(res.BlocksCreated) != 2 || arch.count() != 2 {
				t.Fatalf("created %d blocks and %d archives, want 2 of each", len(res.BlocksCreated), arch.count())
			}
			first, last := res.BlocksCreated[0], res.BlocksCreated[1]
			if first.StartRef != "m00002" || first.EndRef != "m00004" || last.StartRef != "m00006" || last.EndRef != "m00007" {
				t.Fatalf("unexpected spans: %s..%s, %s..%s", first.StartRef, first.EndRef, last.StartRef, last.EndRef)
			}
			if !strings.Contains(strings.Join(res.Warnings, "\n"), "overlaps an earlier range") {
				t.Fatalf("missing overlap warning: %v", res.Warnings)
			}
			covered := CoveredMessageIDs(res.State)
			if !covered[tc.left.ID] || !covered[tc.right.ID] || covered[msgs[4].ID] {
				t.Fatalf("expected the complete pair and no extra user message, got %v", covered)
			}
		})
	}
}

func TestPairOverlapDoesNotInflateSizeGate(t *testing.T) {
	msgs := overlapFixture(t, 4, 6000)
	msgs[1] = overlapCall("call", "lookup", "Read")
	msgs[1].Text = "{}"
	msgs[2] = overlapResult("result", "lookup", "Read")
	msgs[2].Text = strings.Repeat("x", 6000)
	cfg := DefaultConfig(200000)
	view := ProcessTurn(ProcessTurnInput{Messages: msgs, State: CreateInitialState("sess", "/archive"), Config: cfg})
	arch := newOverlapMemArchiver()
	// The earlier request is too small on its own. Neither automatic
	// widening nor the skipped request should count the large result.
	res := ApplyCompression(ApplyInput{
		Ranges: []CompressRange{
			{StartRef: "m00003", EndRef: "m00003", Summary: overlapLongSummary},
			{StartRef: "m00002", EndRef: "m00002", Summary: overlapLongSummary},
		},
		Messages: view.Messages, State: view.State, Config: cfg, CallID: "c", Archiver: arch,
	})
	if len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "too small") || arch.count() != 0 || len(res.State.Blocks) != 0 {
		t.Fatalf("expected atomic size rejection, got %v and %d archives", res.Errors, arch.count())
	}
}
