package server

import (
	"context"
	"iter"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

type captureReqProvider struct {
	got    llm.CompletionRequest
	events []llm.StreamEvent
}

func (p *captureReqProvider) Stream(_ context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.got = req
	return func(yield func(llm.StreamEvent, error) bool) {
		for _, ev := range p.events {
			if !yield(ev, nil) {
				return
			}
		}
	}
}

func (p *captureReqProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return accumulateStreamForTest(ctx, p.Stream, req)
}

func TestStreamCollectTextLeavesThinkingUnset(t *testing.T) {
	t.Parallel()
	prov := &captureReqProvider{
		events: []llm.StreamEvent{
			{Type: llm.SEThinkingDelta, Text: "reasoning"},
			{Type: llm.SETextDelta, Text: `{"action":"allow"}`},
		},
	}

	got, err := streamCollectText(context.Background(), prov, "judge system", "review input")
	if err != nil {
		t.Fatalf("streamCollectText error = %v", err)
	}
	if got != `{"action":"allow"}` {
		t.Fatalf("got text = %q, want JSON verdict only", got)
	}
	if prov.got.Thinking != "" {
		t.Fatalf("CompletionRequest.Thinking = %q, want empty (unset)", prov.got.Thinking)
	}
	if prov.got.MaxTokens != 4096 {
		t.Fatalf("CompletionRequest.MaxTokens = %d, want 4096", prov.got.MaxTokens)
	}
	if prov.got.Temperature != nil {
		t.Fatalf("CompletionRequest.Temperature = %v, want nil", prov.got.Temperature)
	}
}

func TestValidateInterceptRuleReqBoundsTimeoutSeconds(t *testing.T) {
	t.Parallel()
	base := interceptRuleReq{
		Name:        "ask rule",
		MatchTarget: "tool_name",
		MatchType:   "string",
		Pattern:     "Bash",
		Action:      "ask",
	}
	for _, tc := range []struct {
		name    string
		enabled bool
		secs    int
		wantErr bool
	}{
		{"disabled zero", false, 0, false},
		{"enabled lower bound", true, 1, false},
		{"enabled upper bound", true, 86400, false},
		{"enabled zero rejected", true, 0, true},
		{"enabled negative rejected", true, -5, true},
		{"enabled over max rejected", true, 86401, true},
		{"enabled int64 overflow rejected", true, 9223372037, true},
		{"disabled negative rejected", false, -1, true},
		{"disabled int64 overflow rejected", false, 9223372037, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := base
			req.TimeoutEnabled = tc.enabled
			req.TimeoutSeconds = tc.secs
			err := validateInterceptRuleReq(req)
			if tc.wantErr && err == nil {
				t.Fatalf("validateInterceptRuleReq(enabled=%v, secs=%d) = nil, want error", tc.enabled, tc.secs)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("validateInterceptRuleReq(enabled=%v, secs=%d) unexpected error: %v", tc.enabled, tc.secs, err)
			}
		})
	}
}
