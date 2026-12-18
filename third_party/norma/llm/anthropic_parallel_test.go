package llm

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAnthropicParallelToolFramesKeepOwnArguments(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		`data: {"type":"content_block_stop","index":0}`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_stop","index":1}`,
		`data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"call_1","name":"probe","input":{}}}`,
		`data: {"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"call_2","name":"probe","input":{}}}`,
		`data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"target\":\"one\"}"}}`,
		`data: {"type":"content_block_stop","index":2}`,
		`data: {"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"{\"target\":\"two\"}"}}`,
		`data: {"type":"content_block_stop","index":3}`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"input_tokens":10,"output_tokens":5}}`,
		`data: {"type":"message_stop"}`,
	}, "\n")

	var usage anthropicUsage
	acc := NewAccumulator()
	for _, line := range strings.Split(stream, "\n") {
		pl := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		ev, ok, err := parseAnthropicFrame(pl, &usage)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			continue
		}
		if ev.Type == SEToolUseStart && ev.ToolIndex == nil {
			t.Fatalf("SEToolUseStart for %s omitted ToolIndex", ev.ToolID)
		}
		acc.Add(ev)
	}

	got := acc.Message().ToolUses()
	if len(got) != 2 {
		t.Fatalf("tool_use blocks = %d, want 2", len(got))
	}
	want := map[string]string{"call_1": "one", "call_2": "two"}
	for _, b := range got {
		var args map[string]string
		if err := json.Unmarshal(b.Input, &args); err != nil {
			t.Fatalf("%s invalid JSON %q: %v", b.ID, b.Input, err)
		}
		if args["target"] != want[b.ID] {
			t.Fatalf("%s input = %s, want target=%q", b.ID, b.Input, want[b.ID])
		}
	}
}
