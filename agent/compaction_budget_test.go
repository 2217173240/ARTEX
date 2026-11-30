package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
)

func nodeWithSummary(id int64, summary string) *db.Node {
	payload, _ := json.Marshal(map[string]any{"summary": summary})
	return &db.Node{ID: id, Kind: db.KindFact, Payload: payload}
}

func TestSplitBlockByBudget_SplitsOversizedBlock(t *testing.T) {
	// With nodeSummary capped at 2000 runes (~6KB UTF-8 or 2KB ASCII), build
	// 400 members * 2064 chars ≈ 825k chars (> 600k budget) so it must split.
	nodeByID := map[int64]*db.Node{}
	members := make([]int64, 0, 400)
	for i := int64(1); i <= 400; i++ {
		nodeByID[i] = nodeWithSummary(i, strings.Repeat("x", maxNodeSummaryChars))
		members = append(members, i)
	}
	b := block{Members: members, Anchors: []int64{99}}
	chunks := splitBlockByBudget(b, nodeByID)
	if len(chunks) < 2 {
		t.Fatalf("oversized block should split into multiple chunks, got %d", len(chunks))
	}
	seen := map[int64]bool{}
	for _, ch := range chunks {
		size := 0
		for _, m := range ch.Members {
			seen[m] = true
			size += len(nodeSummary(nodeByID[m])) + 64
		}
		if size > maxCompactionInputChars {
			t.Fatalf("chunk exceeded budget: %d > %d", size, maxCompactionInputChars)
		}
	}
	if len(seen) != len(members) {
		t.Fatalf("split lost members: got %d, want %d", len(seen), len(members))
	}
}

func TestSplitBlockByBudget_KeepsSmallBlockIntact(t *testing.T) {
	nodeByID := map[int64]*db.Node{
		1: nodeWithSummary(1, "小结论"),
		2: nodeWithSummary(2, "另一条"),
	}
	b := block{Members: []int64{1, 2}, Anchors: []int64{7}}
	chunks := splitBlockByBudget(b, nodeByID)
	if len(chunks) != 1 || len(chunks[0].Members) != 2 || len(chunks[0].Anchors) != 1 {
		t.Fatalf("small block altered: %+v", chunks)
	}
}

func TestNodeSummary_TruncatesUTF8Safely(t *testing.T) {
	long := strings.Repeat("中", maxNodeSummaryChars+50)
	got := nodeSummary(nodeWithSummary(1, long))
	if !utf8.ValidString(got) {
		t.Fatalf("truncated summary is not valid UTF-8")
	}
	if utf8.RuneCountInString(got) > maxNodeSummaryChars+10 {
		t.Fatalf("summary not truncated: runes=%d", utf8.RuneCountInString(got))
	}
	if !strings.HasSuffix(got, "…（已截断）") {
		t.Fatalf("expected truncation suffix, got %q", got[len(got)-20:])
	}
}

func TestCompactor_FailedBlockCooldown(t *testing.T) {
	c := NewCompactor(nil, "")
	b := block{Members: []int64{1, 2, 3}}
	if c.blockInCooldown(b) {
		t.Fatal("fresh block must not be in cooldown")
	}
	c.markBlockFailed(b)
	if !c.blockInCooldown(b) {
		t.Fatal("marked block must be in cooldown")
	}
	c.failedBlocks[blockKey(b)] = time.Now().Add(-failedBlockCooldown - time.Second)
	if c.blockInCooldown(b) {
		t.Fatal("expired cooldown should clear")
	}
	c.markBlockFailed(b)
	c.clearBlockFailed(b)
	if c.blockInCooldown(b) {
		t.Fatal("cleared block must not be in cooldown")
	}
}
