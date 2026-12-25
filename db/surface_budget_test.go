package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSurfaceBudgetSchemaIdempotentAndStatusCheckUnchanged(t *testing.T) {
	d, dsn := openIsolatedTestDB(t, "surface_budget_schema")

	// Simulate an older tasks table by dropping the new columns, then reopen to
	// prove ALTER TABLE ... ADD COLUMN IF NOT EXISTS restores them idempotently.
	for _, col := range []string{"stop_reason", "outcome_meta", "budget_tokens", "budget_requests", "max_stall_rounds"} {
		if _, err := d.Exec(`ALTER TABLE tasks DROP COLUMN IF EXISTS ` + col); err != nil {
			t.Fatalf("drop column %s: %v", col, err)
		}
	}
	reopened, err := Open(dsn)
	if err != nil {
		t.Fatalf("reopen after dropping new columns: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	// Second reopen verifies full idempotency with table, index, trigger, and columns already present.
	reopened2, err := Open(dsn)
	if err != nil {
		t.Fatalf("second reopen: %v", err)
	}
	defer func() { _ = reopened2.Close() }()

	task, err := reopened2.CreateTask("status check", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened2.Exec(`UPDATE tasks SET status='invalid_status' WHERE id=$1`, task.ID); err == nil {
		t.Fatal("expected tasks.status CHECK constraint to reject invalid_status")
	}
	var constraintDef string
	if err := reopened2.QueryRow(`
SELECT pg_get_constraintdef(oid)
FROM pg_constraint
WHERE conrelid='tasks'::regclass AND contype='c' AND conname='tasks_status_check'`).Scan(&constraintDef); err != nil {
		t.Fatalf("inspect tasks_status_check: %v", err)
	}
	for _, allowed := range []string{"created", "running", "paused", "done", "failed", "timeout"} {
		if !containsToken(constraintDef, allowed) {
			t.Fatalf("tasks_status_check missing %q: %s", allowed, constraintDef)
		}
	}
}

func containsToken(def, status string) bool {
	want := "'" + status + "'"
	for i := 0; i+len(want) <= len(def); i++ {
		if def[i:i+len(want)] == want {
			return true
		}
	}
	return false
}

func TestLineageRootChainsCyclesAndDepthCap(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	expID, err := d.CreateExploration("lineage test", "verify root cte")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	es := d.Exploration(expID)

	origin, err := es.AddNode(KindFact, map[string]any{"summary": "origin"}, 0, StateOrigin, "system", nil)
	if err != nil {
		t.Fatal(err)
	}
	i1, err := es.AddIntent(map[string]any{"summary": "root intent"}, 10, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if err := es.Link(origin, RelDerivedFrom, i1); err != nil {
		t.Fatal(err)
	}
	f1, err := es.AddNode(KindFact, map[string]any{"summary": "fact 1"}, 0, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := es.Link(i1, RelYields, f1); err != nil {
		t.Fatal(err)
	}
	i2, err := es.AddIntent(map[string]any{"summary": "child intent"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if err := es.Link(f1, RelDerivedFrom, i2); err != nil {
		t.Fatal(err)
	}
	finding, err := es.AddNode(KindFinding, map[string]any{"summary": "finding"}, 0, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := es.Link(i2, RelYields, finding); err != nil {
		t.Fatal(err)
	}

	// Nonexistent, origin fact (no intent ancestor), standalone root intent, fact, finding.
	if root, depth, err := es.LineageRoot(ctx, 999999999); err != nil || root != 0 || depth != 0 {
		t.Fatalf("missing node: got (%d, %d, %v), want (0, 0, nil)", root, depth, err)
	}
	if root, depth, err := es.LineageRoot(ctx, origin); err != nil || root != 0 || depth != 0 {
		t.Fatalf("origin fact: got (%d, %d, %v), want (0, 0, nil)", root, depth, err)
	}
	if root, depth, err := es.LineageRoot(ctx, i1); err != nil || root != i1 || depth != 0 {
		t.Fatalf("root intent: got (%d, %d, %v), want (%d, 0, nil)", root, depth, err, i1)
	}
	if root, depth, err := es.LineageRoot(ctx, f1); err != nil || root != i1 || depth != 1 {
		t.Fatalf("fact f1: got (%d, %d, %v), want (%d, 1, nil)", root, depth, err, i1)
	}
	if root, depth, err := es.LineageRoot(ctx, i2); err != nil || root != i1 || depth != 2 {
		t.Fatalf("child intent i2: got (%d, %d, %v), want (%d, 2, nil)", root, depth, err, i1)
	}
	if root, depth, err := es.LineageRoot(ctx, finding); err != nil || root != i1 || depth != 3 {
		t.Fatalf("finding: got (%d, %d, %v), want (%d, 3, nil)", root, depth, err, i1)
	}

	// Cross-exploration isolation.
	otherExp, err := d.CreateExploration("other exp", "isolation")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM explorations WHERE id=$1`, otherExp)
	if root, depth, err := d.Exploration(otherExp).LineageRoot(ctx, finding); err != nil || root != 0 || depth != 0 {
		t.Fatalf("cross-exploration lookup leaked: got (%d, %d, %v)", root, depth, err)
	}

	// Cycle: ca -> cf -> cb -> cf2 -> ca. Nearest-depth CTE must terminate cleanly
	// and report real shortest distance (3) rather than spinning to 64.
	ca, err := es.AddIntent(map[string]any{"summary": "cycle a"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	cf, err := es.AddNode(KindFact, map[string]any{"summary": "cycle fact 1"}, 0, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	cb, err := es.AddIntent(map[string]any{"summary": "cycle b"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	cf2, err := es.AddNode(KindFact, map[string]any{"summary": "cycle fact 2"}, 0, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range [][3]any{{ca, RelYields, cf}, {cf, RelDerivedFrom, cb}, {cb, RelYields, cf2}, {cf2, RelDerivedFrom, ca}} {
		if err := es.Link(e[0].(int64), e[1].(string), e[2].(int64)); err != nil {
			t.Fatal(err)
		}
	}
	if root, depth, err := es.LineageRoot(ctx, cf2); err != nil || root != ca || depth != 3 {
		t.Fatalf("cycle lookup: got (%d, %d, %v), want (%d, 3, nil)", root, depth, err, ca)
	}

	// Chain exceeding max depth 64: stops cleanly at depth 64.
	chain := make([]int64, 70)
	for i := range chain {
		id, err := es.AddIntent(map[string]any{"summary": fmt.Sprintf("chain-%d", i)}, 1, nil, "planner")
		if err != nil {
			t.Fatal(err)
		}
		chain[i] = id
		if i > 0 {
			if err := es.Link(chain[i-1], RelDerivedFrom, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	root, depth, err := es.LineageRoot(ctx, chain[69])
	if err != nil {
		t.Fatalf("deep chain err: %v", err)
	}
	if root != chain[5] || depth != 64 {
		t.Fatalf("deep chain: got (root=%d, depth=%d), want (root=%d, depth=64)", root, depth, chain[5])
	}
}

func TestSurfaceBudgetBreakerLifecycleAndConcurrency(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	task, err := d.CreateTask("surface budget", "breaker test", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.DeleteTask(task.ID) }()

	// Missing row returns found=false.
	if _, found, err := d.GetSurfaceBudget(ctx, task.ID, "missing"); err != nil || found {
		t.Fatalf("missing surface: found=%v err=%v", found, err)
	}

	// Two zero-gain attempts trip breaker on MaxZeroGainStreak=2; third stays open with trippedNow=false.
	sb, tripped, err := d.RecordSurfaceAttempt(ctx, task.ID, SurfaceAttemptDelta{
		SurfaceKey: "api.example.com|GET:/users/:id", Host: "api.example.com", Skeleton: "GET:/users/:id",
		RootIntentID: 11, TokensDelta: 100, RequestsDelta: 3, Exhausted: true, MaxZeroGainStreak: 2,
	})
	if err != nil || tripped || sb.State != BreakerClosed || sb.ZeroGainStreak != 1 || sb.ExhaustedStreak != 1 || sb.Attempts != 1 || sb.Tokens != 100 || sb.Requests != 3 {
		t.Fatalf("attempt 1: sb=%+v tripped=%v err=%v", sb, tripped, err)
	}

	sb, tripped, err = d.RecordSurfaceAttempt(ctx, task.ID, SurfaceAttemptDelta{
		SurfaceKey: "api.example.com|GET:/users/:id", Host: "api.example.com", Skeleton: "GET:/users/:id",
		RootIntentID: 99, TokensDelta: 50, RequestsDelta: 2, Exhausted: false, MaxZeroGainStreak: 2,
	})
	if err != nil || !tripped || sb.State != BreakerOpen || sb.ZeroGainStreak != 2 || sb.ExhaustedStreak != 1 || sb.RootIntentID != 11 {
		t.Fatalf("attempt 2: sb=%+v tripped=%v err=%v", sb, tripped, err)
	}

	sb, tripped, err = d.RecordSurfaceAttempt(ctx, task.ID, SurfaceAttemptDelta{
		SurfaceKey: "api.example.com|GET:/users/:id", TokensDelta: 25, RequestsDelta: 1, MaxZeroGainStreak: 2,
	})
	if err != nil || tripped || sb.State != BreakerOpen || sb.Attempts != 3 || sb.Tokens != 175 {
		t.Fatalf("attempt 3 (already open): sb=%+v tripped=%v err=%v", sb, tripped, err)
	}

	// Verified gain while open resets streaks but keeps breaker open until half-opened or extended.
	sb, tripped, err = d.RecordSurfaceAttempt(ctx, task.ID, SurfaceAttemptDelta{
		SurfaceKey: "api.example.com|GET:/users/:id", VerifiedGain: 1,
	})
	if err != nil || tripped || sb.State != BreakerOpen || sb.ZeroGainStreak != 0 || sb.ExhaustedStreak != 0 {
		t.Fatalf("gain while open: sb=%+v tripped=%v err=%v", sb, tripped, err)
	}

	// Trip a second surface on another host and test host-scoped HalfOpenSurfacesByHost.
	if err := d.TripSurfaceBreaker(ctx, task.ID, "other.example.com|POST:/login", "other.example.com", "POST:/login", 22, "manual"); err != nil {
		t.Fatal(err)
	}
	if n, err := d.HalfOpenSurfacesByHost(ctx, task.ID, "", "ignored"); err != nil || n != 0 {
		t.Fatalf("empty host half-open: n=%d err=%v", n, err)
	}
	n, err := d.HalfOpenSurfacesByHost(ctx, task.ID, "API.EXAMPLE.COM", "new_auth_header")
	if err != nil || n != 1 {
		t.Fatalf("half-open api.example.com: n=%d err=%v", n, err)
	}
	other, found, err := d.GetSurfaceBudget(ctx, task.ID, "other.example.com|POST:/login")
	if err != nil || !found || other.State != BreakerOpen {
		t.Fatalf("other host unexpectedly changed: found=%v sb=%+v err=%v", found, other, err)
	}

	// Verified gain on half_open closes breaker automatically and clears trip_reason.
	sb, tripped, err = d.RecordSurfaceAttempt(ctx, task.ID, SurfaceAttemptDelta{
		SurfaceKey: "api.example.com|GET:/users/:id", VerifiedGain: 2,
	})
	if err != nil || tripped || sb.State != BreakerClosed || sb.TripReason != "" {
		t.Fatalf("gain on half_open: sb=%+v tripped=%v err=%v", sb, tripped, err)
	}

	// Thresholds for MaxAttempts and MaxSurfaceTokens.
	sb, tripped, err = d.RecordSurfaceAttempt(ctx, task.ID, SurfaceAttemptDelta{
		SurfaceKey: "att-cap", Host: "api.example.com", MaxAttempts: 1,
	})
	if err != nil || !tripped || sb.State != BreakerOpen {
		t.Fatalf("MaxAttempts trip: sb=%+v tripped=%v err=%v", sb, tripped, err)
	}
	sb, tripped, err = d.RecordSurfaceAttempt(ctx, task.ID, SurfaceAttemptDelta{
		SurfaceKey: "tok-cap", Host: "api.example.com", TokensDelta: 500, MaxSurfaceTokens: 500,
	})
	if err != nil || !tripped || sb.State != BreakerOpen {
		t.Fatalf("MaxSurfaceTokens trip: sb=%+v tripped=%v err=%v", sb, tripped, err)
	}

	// List returns all rows deterministically.
	list, err := d.ListSurfaceBudgets(ctx, task.ID)
	if err != nil || len(list) != 4 {
		t.Fatalf("ListSurfaceBudgets: len=%d err=%v", len(list), err)
	}

	// Concurrent RecordSurfaceAttempt: strictly one goroutine sees trippedNow=true.
	const concKey = "race-trip"
	var tripCount atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, tr, err := d.RecordSurfaceAttempt(ctx, task.ID, SurfaceAttemptDelta{
				SurfaceKey: concKey, Host: "race.example.com", TokensDelta: 10, RequestsDelta: 1, MaxAttempts: 5,
			})
			if err != nil {
				errs <- err
				return
			}
			if tr {
				tripCount.Add(1)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if tripCount.Load() != 1 {
		t.Fatalf("concurrent trippedNow count = %d, want 1", tripCount.Load())
	}
	raceRow, found, err := d.GetSurfaceBudget(ctx, task.ID, concKey)
	if err != nil || !found || raceRow.Attempts != 12 || raceRow.Tokens != 120 || raceRow.Requests != 12 || raceRow.State != BreakerOpen {
		t.Fatalf("race row mismatch: found=%v sb=%+v err=%v", found, raceRow, err)
	}
}

func TestGrantSurfaceExtensionHardCapUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	task, err := d.CreateTask("extension cap", "hard cap", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.DeleteTask(task.ID) }()

	const key = "api.example.com|POST:/checkout"
	if _, _, err := d.RecordSurfaceAttempt(ctx, task.ID, SurfaceAttemptDelta{
		SurfaceKey: key, Host: "api.example.com", Exhausted: true, MaxZeroGainStreak: 1,
	}); err != nil {
		t.Fatal(err)
	}

	// Non-positive cap never grants.
	if sb, granted, err := d.GrantSurfaceExtension(ctx, task.ID, key, 0); err != nil || granted || sb.ExtensionsGranted != 0 || sb.State != BreakerOpen {
		t.Fatalf("zero maxExtensions: sb=%+v granted=%v err=%v", sb, granted, err)
	}

	// 12 concurrent callers against maxExtensions=2: strictly 2 succeed.
	var grantedCount atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := d.GrantSurfaceExtension(ctx, task.ID, key, 2)
			if err != nil {
				errs <- err
				return
			}
			if ok {
				grantedCount.Add(1)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if grantedCount.Load() != 2 {
		t.Fatalf("grantedCount = %d, want 2", grantedCount.Load())
	}
	sb, found, err := d.GetSurfaceBudget(ctx, task.ID, key)
	if err != nil || !found || sb.ExtensionsGranted != 2 || sb.State != BreakerClosed || sb.ZeroGainStreak != 0 || sb.ExhaustedStreak != 0 || sb.TripReason != "" {
		t.Fatalf("post-extension state: found=%v sb=%+v err=%v", found, sb, err)
	}

	// Missing key returns granted=false without error.
	if sb, granted, err := d.GrantSurfaceExtension(ctx, task.ID, "nonexistent", 2); err != nil || granted || sb.SurfaceKey != "" {
		t.Fatalf("missing key extension: sb=%+v granted=%v err=%v", sb, granted, err)
	}
}

func TestTaskStopOutcomeAndBudgets(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	task, err := d.CreateTask("outcome and budget", "verify metadata", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.DeleteTask(task.ID) }()

	// Defaults.
	out, err := d.GetTaskStopOutcome(ctx, task.ID)
	if err != nil || out.StopReason != "" || string(out.OutcomeMeta) != "{}" {
		t.Fatalf("default stop outcome: %+v err=%v", out, err)
	}
	cfg, err := d.GetTaskBudgets(ctx, task.ID)
	if err != nil || cfg != (TaskBudgetConfig{}) {
		t.Fatalf("default budgets: %+v err=%v", cfg, err)
	}

	// Persist and read back (including NUL/control hygiene in jsonb).
	if err := d.SetTaskStopOutcome(ctx, task.ID, "budget_exhausted", map[string]any{
		"open_surfaces": 3,
		"detail":        "stopped\x00cleanly",
	}); err != nil {
		t.Fatal(err)
	}
	out, err = d.GetTaskStopOutcome(ctx, task.ID)
	if err != nil || out.StopReason != "budget_exhausted" {
		t.Fatalf("updated stop outcome: %+v err=%v", out, err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(out.OutcomeMeta, &decoded); err != nil {
		t.Fatalf("decode outcome_meta: %v", err)
	}
	if decoded["open_surfaces"] != float64(3) || decoded["detail"] != "stoppedcleanly" {
		t.Fatalf("unexpected outcome_meta: %+v", decoded)
	}

	wantCfg := TaskBudgetConfig{BudgetTokens: 250000, BudgetRequests: 1200, MaxStallRounds: 4}
	if err := d.SetTaskBudgets(ctx, task.ID, wantCfg); err != nil {
		t.Fatal(err)
	}
	if got, err := d.GetTaskBudgets(ctx, task.ID); err != nil || got != wantCfg {
		t.Fatalf("budgets: got=%+v want=%+v err=%v", got, wantCfg, err)
	}

	// Validation & missing-task errors.
	if err := d.SetTaskBudgets(ctx, task.ID, TaskBudgetConfig{BudgetTokens: -1}); err == nil {
		t.Fatal("expected error for negative budget_tokens")
	}
	if err := d.SetTaskStopOutcome(ctx, 999999999, "none", nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing task stop outcome err=%v, want sql.ErrNoRows", err)
	}
	if err := d.SetTaskBudgets(ctx, 999999999, wantCfg); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing task budgets err=%v, want sql.ErrNoRows", err)
	}
}

func TestRecordSurfaceAttempt_HardCeilingsEnforcedDespiteSoftGain(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	task, err := d.CreateTask("hard ceiling test", "enforce caps", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.DeleteTask(task.ID) }()

	// Soft VerifiedGain (>0) with VerifiedFindings==0 MUST still trip MaxAttempts.
	const key = "trap.example.invalid/api/play"
	for i := 1; i <= 3; i++ {
		sb, tripped, err := d.RecordSurfaceAttempt(ctx, task.ID, SurfaceAttemptDelta{
			SurfaceKey:        key,
			Host:              "trap.example.invalid",
			Skeleton:          "/api/play",
			VerifiedGain:      2,
			VerifiedFindings:  0,
			MaxZeroGainStreak: 3,
			MaxAttempts:       3,
			MaxSurfaceTokens:  10_000,
		})
		if err != nil {
			t.Fatalf("attempt %d: %v", i, err)
		}
		if i < 3 && (tripped || sb.State != BreakerClosed) {
			t.Fatalf("attempt %d unexpectedly tripped: sb=%+v tripped=%v", i, sb, tripped)
		}
		if i == 3 && (!tripped || sb.State != BreakerOpen) {
			t.Fatalf("attempt 3 with soft gain failed to trip MaxAttempts ceiling: sb=%+v tripped=%v", sb, tripped)
		}
	}

	// Soft VerifiedGain (>0) with VerifiedFindings==0 MUST still trip MaxSurfaceTokens.
	sb, tripped, err := d.RecordSurfaceAttempt(ctx, task.ID, SurfaceAttemptDelta{
		SurfaceKey:       "tok-soft-gain",
		Host:             "trap.example.invalid",
		Skeleton:         "/tok",
		TokensDelta:      1000,
		VerifiedGain:     2,
		VerifiedFindings: 0,
		MaxSurfaceTokens: 500,
	})
	if err != nil || !tripped || sb.State != BreakerOpen {
		t.Fatalf("MaxSurfaceTokens with soft gain did not trip: sb=%+v tripped=%v err=%v", sb, tripped, err)
	}

	// VerifiedFindings > 0 waives hard ceiling on that attempt.
	sb, tripped, err = d.RecordSurfaceAttempt(ctx, task.ID, SurfaceAttemptDelta{
		SurfaceKey:       "hard-finding-waiver",
		Host:             "legit.example.invalid",
		Skeleton:         "/sqli",
		TokensDelta:      5000,
		VerifiedGain:     10,
		VerifiedFindings: 1,
		MaxAttempts:      1,
		MaxSurfaceTokens: 500,
	})
	if err != nil || tripped || sb.State != BreakerClosed {
		t.Fatalf("VerifiedFindings > 0 should waive hard ceiling: sb=%+v tripped=%v err=%v", sb, tripped, err)
	}
}

func TestLineageStats_IntentHopsAndFindingFlag(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)
	expID, err := d.CreateExploration("lineage stats", "intent hops")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	es := d.Exploration(expID)

	i1, _ := es.AddIntent(map[string]any{"summary": "i1"}, 5, nil, "planner")
	f1, _ := es.AddNode(KindFact, map[string]any{"summary": "f1"}, 0, "confirmed", "worker", nil)
	_ = es.Link(i1, RelYields, f1)
	i2, _ := es.AddIntent(map[string]any{"summary": "i2"}, 5, nil, "planner")
	_ = es.Link(f1, RelDerivedFrom, i2)
	f2, _ := es.AddNode(KindFact, map[string]any{"summary": "f2"}, 0, "confirmed", "worker", nil)
	_ = es.Link(i2, RelYields, f2)

	root, hops, hasFinding, err := es.LineageStats(ctx, f2)
	if err != nil || root != i1 || hops != 2 || hasFinding {
		t.Fatalf("fact-only chain: got (root=%d, hops=%d, hasFinding=%v, err=%v), want (%d, 2, false, nil)", root, hops, hasFinding, err, i1)
	}

	finding, _ := es.AddNode(KindFinding, map[string]any{"summary": "confirmed sqli"}, 0, "confirmed", "worker", nil)
	_ = es.Link(i2, RelYields, finding)
	i3, _ := es.AddIntent(map[string]any{"summary": "i3"}, 5, nil, "planner")
	_ = es.Link(finding, RelDerivedFrom, i3)
	root, hops, hasFinding, err = es.LineageStats(ctx, i3)
	if err != nil || root != i1 || hops != 3 || !hasFinding {
		t.Fatalf("finding chain: got (root=%d, hops=%d, hasFinding=%v, err=%v), want (%d, 3, true, nil)", root, hops, hasFinding, err, i1)
	}
}
