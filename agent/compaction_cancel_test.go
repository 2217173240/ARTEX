package agent

import (
	"context"
	"errors"
	"iter"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

type spyCompactionProvider struct {
	calls  int
	onCall func(call int, ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error)
}

func (p *spyCompactionProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("compaction must use Complete"))
	}
}

func (p *spyCompactionProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.calls++
	if p.onCall != nil {
		return p.onCall(p.calls, ctx, req)
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("body")}}, "end_turn", llm.Usage{}, nil
}

// Once the background compaction deadline expires, the remaining blocks must
// not be folded: each would only log "context deadline exceeded" and count as
// an LLM call in llm_usage.
func TestFoldBlocksStopsWhenContextExpires(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	blocks := []block{{Members: []int64{1, 2}}, {Members: []int64{3, 4}}, {Members: []int64{5, 6}}, {Members: []int64{7, 8}}}
	folded := 0
	n := foldBlocks(ctx, blocks, func(b block) {
		folded++
		if folded == 2 {
			cancel() // simulate the deadline expiring mid-fold
		}
	})
	if n != 2 || folded != 2 {
		t.Fatalf("foldBlocks folded %d blocks (visited %d), want 2", n, folded)
	}
}

func TestFoldBlocksFoldsEverythingWithoutDeadline(t *testing.T) {
	blocks := []block{{Members: []int64{1, 2}}, {Members: []int64{3, 4}}}
	folded := 0
	if n := foldBlocks(context.Background(), blocks, func(block) { folded++ }); n != 2 || folded != 2 {
		t.Fatalf("foldBlocks = %d (visited %d), want 2", n, folded)
	}
}

func TestFoldBlocksEmpty(t *testing.T) {
	if n := foldBlocks(context.Background(), nil, func(block) { t.Fatal("must not fold") }); n != 0 {
		t.Fatalf("foldBlocks = %d, want 0", n)
	}
}

// A compress call on an already-expired context fails without touching the
// provider, so no llm_usage row is recorded for a call that never ran.
func TestCompressReturnsContextErrorBeforeCallingProvider(t *testing.T) {
	prov := &spyCompactionProvider{}
	c := &Compactor{prov: prov}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.compress(ctx, newColdGraph(nil, nil), block{Members: []int64{1, 2}}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v, want context.Canceled", err)
	}
	if prov.calls != 0 {
		t.Fatalf("provider was called %d time(s) despite the expired context", prov.calls)
	}
}

// If ctx expires during the first Complete call (even if the provider returns a
// truncated body), compress must not issue a second retry call.
func TestCompressSkipsRetryWhenContextExpiresDuringCall(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	prov := &spyCompactionProvider{
		onCall: func(call int, _ context.Context, _ llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
			cancel()
			return llm.Message{Role: llm.RoleAssistant}, "length", llm.Usage{}, nil
		},
	}
	c := &Compactor{prov: prov}
	if _, err := c.compress(ctx, newColdGraph(nil, nil), block{Members: []int64{1, 2}}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v, want context.Canceled", err)
	}
	if prov.calls != 1 {
		t.Fatalf("provider was called %d time(s), want 1 (retry must be skipped after cancel)", prov.calls)
	}
}
