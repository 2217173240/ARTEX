package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/selfupdate"
)

func TestReleaseCacheUnlocksMutexDuringFetchAndDeduplicates(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	cache := &releaseCache{
		fetch: func(ctx context.Context, _ *http.Client) (*selfupdate.Release, error) {
			if calls.Add(1) == 1 {
				close(started)
			}
			select {
			case <-release:
				return &selfupdate.Release{TagName: "v1.2.3"}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}

	var wg sync.WaitGroup
	wg.Add(2)
	var rel1, rel2 *selfupdate.Release
	var err1, err2 error

	go func() {
		defer wg.Done()
		rel1, err1 = cache.get(context.Background(), nil, true)
	}()

	<-started

	// Verify c.mu is NOT held during the in-flight HTTP fetch.
	if !cache.mu.TryLock() {
		t.Fatal("releaseCache.mu remained locked while fetch I/O was in progress")
	}
	cache.mu.Unlock()

	// A second concurrent caller shares the in-flight fetch.
	go func() {
		defer wg.Done()
		rel2, err2 = cache.get(context.Background(), nil, false)
	}()

	// A canceled waiter returns immediately without waiting for the slow fetch.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cache.get(cancelCtx, nil, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waiter err = %v, want context.Canceled", err)
	}

	close(release)
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("fetch called %d times, want 1 deduplicated flight", calls.Load())
	}
	if err1 != nil || err2 != nil || rel1 == nil || rel2 == nil || rel1.TagName != "v1.2.3" || rel2.TagName != "v1.2.3" {
		t.Fatalf("shared flight results mismatch: (%v, %v) / (%v, %v)", rel1, err1, rel2, err2)
	}
}

func TestReleaseCacheLeaderCancelDoesNotFailWaiter(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		var calls atomic.Int32
		cache := &releaseCache{
			fetch: func(ctx context.Context, _ *http.Client) (*selfupdate.Release, error) {
				if calls.Add(1) == 1 {
					close(started)
				}
				select {
				case <-release:
					return &selfupdate.Release{TagName: "v2.0.0"}, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			},
		}

		leaderCtx, cancelLeader := context.WithCancel(context.Background())
		leaderDone := make(chan error, 1)
		go func() {
			_, err := cache.get(leaderCtx, nil, true)
			leaderDone <- err
		}()

		<-started

		waiterRes := make(chan struct {
			rel *selfupdate.Release
			err error
		}, 1)
		go func() {
			rel, err := cache.get(context.Background(), nil, false)
			waiterRes <- struct {
				rel *selfupdate.Release
				err error
			}{rel, err}
		}()

		// Both callers have joined the blocked fetch.
		synctest.Wait()
		cancelLeader()

		if err := <-leaderDone; !errors.Is(err, context.Canceled) {
			t.Fatalf("leader err = %v, want context.Canceled", err)
		}

		close(release)
		got := <-waiterRes
		if got.err != nil || got.rel == nil || got.rel.TagName != "v2.0.0" {
			t.Fatalf("follower failed after leader canceled: rel=%v err=%v", got.rel, got.err)
		}
		if calls.Load() != 1 {
			t.Fatalf("fetch called %d times, want 1", calls.Load())
		}
	})
}

func TestDecodeJSONWithLimitReturns413OnOversizedBody(t *testing.T) {
	t.Parallel()
	const limit = 64
	oversized := `{"note":"` + strings.Repeat("x", limit+32) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/test", strings.NewReader(oversized))
	rec := httptest.NewRecorder()
	var dst struct {
		Note string `json:"note"`
	}
	if decodeJSONWithLimit(rec, req, limit, &dst) {
		t.Fatal("expected decodeJSONWithLimit to reject oversized payload")
	}
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 Request Entity Too Large (body=%s)", rec.Code, rec.Body.String())
	}

	// Malformed JSON still returns 400.
	badReq := httptest.NewRequest(http.MethodPost, "/api/test", strings.NewReader(`{invalid`))
	badRec := httptest.NewRecorder()
	if decodeJSONWithLimit(badRec, badReq, limit, &dst) {
		t.Fatal("expected decodeJSONWithLimit to reject malformed JSON")
	}
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("malformed JSON status = %d, want 400", badRec.Code)
	}
}

func TestServerLifecycleCtxNilSafe(t *testing.T) {
	t.Parallel()
	var nilSrv *Server
	if nilSrv.lifecycleCtx() == nil {
		t.Fatal("(*Server)(nil).lifecycleCtx() returned nil")
	}
	zeroSrv := &Server{}
	if zeroSrv.lifecycleCtx() == nil {
		t.Fatal("(&Server{}).lifecycleCtx() returned nil")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	srv := &Server{ctx: ctx}
	if srv.lifecycleCtx() != ctx {
		t.Fatal("srv.lifecycleCtx() did not return configured ctx")
	}
}

func TestOptionalToolSchemaMergeFieldsCoverNewHarnessProperties(t *testing.T) {
	t.Parallel()
	seeds := map[string]map[string]any{}
	for _, s := range agent.BuiltinToolSeeds() {
		props, _ := s.Schema["properties"].(map[string]any)
		seeds[s.Key] = props
	}
	want := map[string][]string{
		"record_fact":    {"observation_ids", "conclusion_kind", "context_key", "audit_id", "activity_ids"},
		"report_finding": {"activity_ids"},
		"prove_goal":     {"requirements"},
		"goal_met":       {"requirements"},
	}
	for toolKey, fields := range want {
		gotFields := optionalToolSchemaMergeFields[toolKey]
		gotSet := make(map[string]bool, len(gotFields))
		for _, f := range gotFields {
			gotSet[f] = true
		}
		seedProps, ok := seeds[toolKey]
		if !ok {
			t.Fatalf("BuiltinToolSeeds missing %q", toolKey)
		}
		for _, f := range fields {
			if !gotSet[f] {
				t.Errorf("optionalToolSchemaMergeFields[%q] missing %q (upgraded DBs would strip it)", toolKey, f)
			}
			if _, ok := seedProps[f]; !ok {
				t.Errorf("BuiltinToolSeeds[%q].properties missing %q", toolKey, f)
			}
		}
	}
}
