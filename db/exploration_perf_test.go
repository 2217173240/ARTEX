package db

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"
)

func TestLatestWorkerOutputPriorityAndNoTruncation(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	expID, err := d.CreateExploration("worker output", "latest output priority")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	es := d.Exploration(expID)

	intentID, err := es.AddIntent(map[string]any{"summary": "test intent"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}

	// No activity yet.
	if _, _, _, found, err := es.LatestWorkerOutput(ctx, intentID); err != nil || found {
		t.Fatalf("empty output: found=%v err=%v", found, err)
	}

	// Falls back to latest text when no result exists.
	if _, err := es.AppendActivity(Activity{NodeID: &intentID, Worker: "w1", Kind: "text", Summary: "t1", Detail: "text-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := es.AppendActivity(Activity{NodeID: &intentID, Worker: "w1", Kind: "text", Summary: "t2", Detail: "text-2"}); err != nil {
		t.Fatal(err)
	}
	summary, detail, isErr, found, err := es.LatestWorkerOutput(ctx, intentID)
	if err != nil || !found || isErr || summary != "t2" || detail != "text-2" {
		t.Fatalf("text fallback: got (%q, %q, isErr=%v, found=%v, err=%v)", summary, detail, isErr, found, err)
	}

	// Result takes priority over even newer text rows, and works beyond 1000 rows.
	if _, err := es.AppendActivity(Activity{NodeID: &intentID, Worker: "w1", Kind: "result", Summary: "r1", Detail: "result-1"}); err != nil {
		t.Fatal(err)
	}
	for i := range 1005 {
		if _, err := es.AppendActivity(Activity{NodeID: &intentID, Worker: "w1", Kind: "tool_use", Tool: "Bash", Summary: fmt.Sprintf("step-%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := es.AppendActivity(Activity{NodeID: &intentID, Worker: "w1", Kind: "text", Summary: "t3", Detail: "text-3"}); err != nil {
		t.Fatal(err)
	}
	summary, detail, isErr, found, err = es.LatestWorkerOutput(ctx, intentID)
	if err != nil || !found || isErr || summary != "r1" || detail != "result-1" {
		t.Fatalf("result priority over newer text: got (%q, %q, isErr=%v, found=%v, err=%v)", summary, detail, isErr, found, err)
	}

	// Newer result supersedes older result and preserves is_error=true.
	if _, err := es.AppendActivity(Activity{NodeID: &intentID, Worker: "w1", Kind: "result", IsError: true, Summary: "r2", Detail: "result-2"}); err != nil {
		t.Fatal(err)
	}
	summary, detail, isErr, found, err = es.LatestWorkerOutput(ctx, intentID)
	if err != nil || !found || !isErr || summary != "r2" || detail != "result-2" {
		t.Fatalf("latest result with is_error=true: got (%q, %q, isErr=%v, found=%v, err=%v)", summary, detail, isErr, found, err)
	}
}

func TestDigestMembersBatch(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	expID, err := d.CreateExploration("digest batch", "batch lookup")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	es := d.Exploration(expID)

	if got, err := es.DigestMembersBatchContext(ctx, nil); err != nil || len(got) != 0 {
		t.Fatalf("empty batch: got=%+v err=%v", got, err)
	}

	var members []int64
	for i := range 4 {
		id, err := es.AddNode(KindFact, map[string]any{"summary": fmt.Sprintf("m-%d", i)}, 0, "confirmed", "worker", nil)
		if err != nil {
			t.Fatal(err)
		}
		members = append(members, id)
	}
	d1, err := es.AddDigest(map[string]any{"body": "d1"}, []int64{members[2], members[0]})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := es.AddDigest(map[string]any{"body": "d2"}, []int64{members[3], members[1]})
	if err != nil {
		t.Fatal(err)
	}
	dEmpty, err := es.AddDigest(map[string]any{"body": "empty"}, nil)
	if err != nil {
		t.Fatal(err)
	}

	batch, err := es.DigestMembersBatchContext(ctx, []int64{d1, d2, dEmpty})
	if err != nil {
		t.Fatal(err)
	}
	want1 := []int64{members[0], members[2]}
	want2 := []int64{members[1], members[3]}
	if !reflect.DeepEqual(batch[d1], want1) {
		t.Fatalf("digest %d members=%v, want %v", d1, batch[d1], want1)
	}
	if !reflect.DeepEqual(batch[d2], want2) {
		t.Fatalf("digest %d members=%v, want %v", d2, batch[d2], want2)
	}
	if len(batch[dEmpty]) != 0 {
		t.Fatalf("empty digest members=%v, want empty", batch[dEmpty])
	}
}

func TestClaimNextIntentPriorityAndConcurrentSkipLocked(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	expID, err := d.CreateExploration("claim next", "priority and concurrency")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	es := d.Exploration(expID)

	if n, err := es.ClaimNextIntent(ctx, "w0"); err != nil || n != nil {
		t.Fatalf("empty frontier: n=%+v err=%v", n, err)
	}

	// Sequential priority and FIFO tie-break check matches Frontier.
	low, err := es.AddIntent(map[string]any{"summary": "low"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	hiFirst, err := es.AddIntent(map[string]any{"summary": "hi-1"}, 10, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	hiSecond, err := es.AddIntent(map[string]any{"summary": "hi-2"}, 10, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		id     int64
		worker string
	}{
		{hiFirst, "w1"},
		{hiSecond, "w2"},
		{low, "w3"},
	} {
		got, err := es.ClaimNextIntent(ctx, want.worker)
		if err != nil || got == nil {
			t.Fatalf("claim %s: got=%+v err=%v", want.worker, got, err)
		}
		if got.ID != want.id || got.State != "running" || got.Owner != want.worker || got.RunGeneration != 1 {
			t.Fatalf("claim %s: got=%+v want id=%d owner=%s gen=1", want.worker, got, want.id, want.worker)
		}
	}
	if n, err := es.ClaimNextIntent(ctx, "w4"); err != nil || n != nil {
		t.Fatalf("drained frontier: n=%+v err=%v", n, err)
	}

	// Concurrent SKIP LOCKED race: 24 goroutines claim 20 open intents with zero duplicates.
	const totalIntents = 20
	const workers = 24
	expected := make(map[int64]bool, totalIntents)
	for i := range totalIntents {
		id, err := es.AddIntent(map[string]any{"summary": fmt.Sprintf("race-%d", i)}, i%5, nil, "planner")
		if err != nil {
			t.Fatal(err)
		}
		expected[id] = true
	}

	claimed := make(chan *Node, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			n, err := es.ClaimNextIntent(ctx, fmt.Sprintf("race-worker-%d", idx))
			if err != nil {
				errs <- err
				return
			}
			if n != nil {
				claimed <- n
			}
		}(i)
	}
	wg.Wait()
	close(claimed)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	seen := make(map[int64]string, totalIntents)
	for n := range claimed {
		if !expected[n.ID] {
			t.Fatalf("unexpected claimed intent id %d", n.ID)
		}
		if prev, dup := seen[n.ID]; dup {
			t.Fatalf("intent %d double-claimed by %s and %s", n.ID, prev, n.Owner)
		}
		if n.RunGeneration != 1 || n.State != "running" {
			t.Fatalf("claimed node bad state: %+v", n)
		}
		seen[n.ID] = n.Owner
	}
	if len(seen) != totalIntents {
		t.Fatalf("claimed %d unique intents, want %d", len(seen), totalIntents)
	}
}
