package enrich

import (
	"testing"
	"time"
)

func TestCooldownFIFOEvictionAndRefresh(t *testing.T) {
	e := New(nil, nil, 1)
	defer e.Close()

	// Fill to capacity.
	for i := int64(1); i <= maxCooldownEntries; i++ {
		if e.onCooldown(job{kind: jobHTTP, id: i}) {
			t.Fatalf("first insert %d unexpectedly skipped", i)
		}
	}
	// Duplicate within window is skipped.
	if !e.onCooldown(job{kind: jobHTTP, id: 1}) {
		t.Fatal("expected id 1 to be on cooldown")
	}

	// Expire id 1 and refresh it so its queue entry becomes stale and moves to tail.
	e.coolMu.Lock()
	e.cool["1:1"] = time.Now().Add(-cooldown - time.Second)
	e.coolMu.Unlock()
	if e.onCooldown(job{kind: jobHTTP, id: 1}) {
		t.Fatal("expired id 1 should have been allowed")
	}

	// Adding one more new ID must evict id 2 (oldest live), NOT refreshed id 1.
	if e.onCooldown(job{kind: jobHTTP, id: maxCooldownEntries + 1}) {
		t.Fatal("new id unexpectedly skipped")
	}
	e.coolMu.Lock()
	_, has1 := e.cool["1:1"]
	_, has2 := e.cool["1:2"]
	size := len(e.cool)
	e.coolMu.Unlock()
	if !has1 {
		t.Fatal("refreshed id 1 was prematurely evicted")
	}
	if has2 {
		t.Fatal("oldest live id 2 should have been evicted")
	}
	if size != maxCooldownEntries {
		t.Fatalf("cooldown size = %d, want %d", size, maxCooldownEntries)
	}

	// Repeated refresh triggers queue compaction cleanly.
	for round := 0; round < 3; round++ {
		e.coolMu.Lock()
		for k := range e.cool {
			e.cool[k] = time.Now().Add(-cooldown - time.Second)
		}
		e.coolMu.Unlock()
		for i := int64(1); i <= maxCooldownEntries; i++ {
			if e.onCooldown(job{kind: jobHTTP, id: i}) {
				t.Fatalf("round %d id %d unexpectedly skipped after expiry", round, i)
			}
		}
	}
	e.coolMu.Lock()
	qLen := len(e.coolOrder) - e.coolHead
	e.coolMu.Unlock()
	if qLen > maxCooldownEntries*3 {
		t.Fatalf("cooldown queue not compacted: liveLen=%d", qLen)
	}
}
