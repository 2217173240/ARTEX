package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// BreakerState represents the circuit-breaker state for a surface budget row.
type BreakerState string

const (
	BreakerClosed   BreakerState = "closed"
	BreakerOpen     BreakerState = "open"
	BreakerHalfOpen BreakerState = "half_open"
)

// SurfaceBudget mirrors a row in surface_budgets.
type SurfaceBudget struct {
	TaskID            int64        `json:"task_id"`
	SurfaceKey        string       `json:"surface_key"`
	Host              string       `json:"host"`
	Skeleton          string       `json:"skeleton"`
	RootIntentID      int64        `json:"root_intent_id"`
	Attempts          int          `json:"attempts"`
	ExhaustedStreak   int          `json:"exhausted_streak"`
	Requests          int          `json:"requests"`
	Tokens            int64        `json:"tokens"`
	ZeroGainStreak    int          `json:"zero_gain_streak"`
	ExtensionsGranted int          `json:"extensions_granted"`
	State             BreakerState `json:"state"`
	TripReason        string       `json:"trip_reason"`
	UpdatedAt         time.Time    `json:"updated_at"`
}

// SurfaceAttemptDelta records one completed attempt against a surface budget and
// optional thresholds for automatic breaker tripping. Thresholds <= 0 are ignored.
type SurfaceAttemptDelta struct {
	SurfaceKey        string
	Host              string
	Skeleton          string
	RootIntentID      int64
	TokensDelta       int64
	RequestsDelta     int
	Exhausted         bool
	VerifiedGain      int
	VerifiedFindings  int
	MaxZeroGainStreak int
	MaxAttempts       int
	MaxSurfaceTokens  int64
}

// TaskBudgetConfig holds task-level budget caps (0 means unlimited/disabled).
type TaskBudgetConfig struct {
	BudgetTokens   int64 `json:"budget_tokens"`
	BudgetRequests int64 `json:"budget_requests"`
	MaxStallRounds int   `json:"max_stall_rounds"`
}

// TaskStopOutcome holds honest terminal/stop metadata persisted alongside tasks.status.
type TaskStopOutcome struct {
	StopReason  string          `json:"stop_reason"`
	OutcomeMeta json.RawMessage `json:"outcome_meta"`
}

const surfaceBudgetCols = `task_id, surface_key, host, skeleton, root_intent_id,
	attempts, exhausted_streak, requests, tokens, zero_gain_streak,
	extensions_granted, state, trip_reason, updated_at`

func scanSurfaceBudget(sc interface{ Scan(...any) error }) (SurfaceBudget, error) {
	var sb SurfaceBudget
	var state string
	err := sc.Scan(
		&sb.TaskID, &sb.SurfaceKey, &sb.Host, &sb.Skeleton, &sb.RootIntentID,
		&sb.Attempts, &sb.ExhaustedStreak, &sb.Requests, &sb.Tokens, &sb.ZeroGainStreak,
		&sb.ExtensionsGranted, &state, &sb.TripReason, &sb.UpdatedAt,
	)
	if err != nil {
		return SurfaceBudget{}, err
	}
	sb.State = BreakerState(state)
	return sb, nil
}

// LineageRoot walks derived_from and yields edges backwards (dst_id -> src_id)
// within this exploration using a cycle-safe recursive CTE capped at depth 64,
// returning the farthest ancestor intent node (by minimum distance from nodeID,
// tie-broken by lowest id) and its depth. Returns (0, 0, nil) when nodeID does
// not exist in this exploration or has no ancestor intent.
func (es *ExplorationStore) LineageRoot(ctx context.Context, nodeID int64) (rootIntentID int64, depth int, err error) {
	if nodeID <= 0 {
		return 0, 0, nil
	}
	err = es.db.QueryRowContext(ctx, `
WITH RECURSIVE anc(id, depth) AS (
	SELECT n.id, 0
	FROM exploration_nodes n
	WHERE n.exploration_id=$1 AND n.id=$2
  UNION
	SELECT e.src_id, anc.depth + 1
	FROM exploration_edges e
	JOIN anc ON e.dst_id = anc.id
	WHERE e.exploration_id=$1
	  AND e.rel IN ($3, $4)
	  AND anc.depth < 64
),
nearest AS (
	SELECT id, MIN(depth) AS depth
	FROM anc
	GROUP BY id
)
SELECT n.id, nr.depth
FROM nearest nr
JOIN exploration_nodes n ON n.exploration_id=$1 AND n.id=nr.id
WHERE n.kind=$5
ORDER BY nr.depth DESC, n.id ASC
LIMIT 1`, es.expID, nodeID, RelDerivedFrom, RelYields, KindIntent).Scan(&rootIntentID, &depth)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	return rootIntentID, depth, nil
}

// LineageStats walks derived_from and yields edges backwards (dst_id -> src_id)
// within this exploration using a cycle-safe recursive CTE capped at depth 64,
// returning the farthest ancestor intent id, the count of distinct intent hops
// on the ancestor chain, and whether any verified finding node exists on that
// chain.
func (es *ExplorationStore) LineageStats(ctx context.Context, nodeID int64) (rootIntentID int64, intentHops int, hasFinding bool, err error) {
	if nodeID <= 0 {
		return 0, 0, false, nil
	}
	err = es.db.QueryRowContext(ctx, `
WITH RECURSIVE anc(id, depth) AS (
	SELECT n.id, 0
	FROM exploration_nodes n
	WHERE n.exploration_id=$1 AND n.id=$2
  UNION
	SELECT e.src_id, anc.depth + 1
	FROM exploration_edges e
	JOIN anc ON e.dst_id = anc.id
	WHERE e.exploration_id=$1
	  AND e.rel IN ($3, $4)
	  AND anc.depth < 64
),
nearest AS (
	SELECT id, MIN(depth) AS depth
	FROM anc
	GROUP BY id
),
anc_nodes AS (
	SELECT n.id, n.kind, nr.depth
	FROM nearest nr
	JOIN exploration_nodes n ON n.exploration_id=$1 AND n.id=nr.id
)
SELECT
	COALESCE((SELECT id FROM anc_nodes WHERE kind=$5 ORDER BY depth DESC, id ASC LIMIT 1), 0),
	COALESCE((SELECT COUNT(*) FROM anc_nodes WHERE kind=$5), 0),
	EXISTS(SELECT 1 FROM anc_nodes WHERE kind=$6)`,
		es.expID, nodeID, RelDerivedFrom, RelYields, KindIntent, KindFinding,
	).Scan(&rootIntentID, &intentHops, &hasFinding)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false, nil
	}
	if err != nil {
		return 0, 0, false, err
	}
	return rootIntentID, intentHops, hasFinding, nil
}

// GetSurfaceBudget fetches a single surface budget row for a task.
func (d *DB) GetSurfaceBudget(ctx context.Context, taskID int64, surfaceKey string) (SurfaceBudget, bool, error) {
	if surfaceKey == "" {
		return SurfaceBudget{}, false, errors.New("surface key is required")
	}
	sb, err := scanSurfaceBudget(d.QueryRowContext(ctx,
		`SELECT `+surfaceBudgetCols+` FROM surface_budgets WHERE task_id=$1 AND surface_key=$2`,
		taskID, surfaceKey))
	if errors.Is(err, sql.ErrNoRows) {
		return SurfaceBudget{}, false, nil
	}
	if err != nil {
		return SurfaceBudget{}, false, err
	}
	return sb, true, nil
}

// ListSurfaceBudgets returns all surface budget rows for a task, newest updated first.
func (d *DB) ListSurfaceBudgets(ctx context.Context, taskID int64) ([]SurfaceBudget, error) {
	return queryListContext(ctx, d, func(rows *sql.Rows) (SurfaceBudget, error) {
		return scanSurfaceBudget(rows)
	}, `SELECT `+surfaceBudgetCols+` FROM surface_budgets WHERE task_id=$1 ORDER BY updated_at DESC, surface_key ASC`, taskID)
}

// RecordSurfaceAttempt atomically records an attempt against (taskID, delta.SurfaceKey).
// When delta.VerifiedGain > 0, zero_gain_streak and exhausted_streak reset to 0, and
// a half_open breaker closes automatically (an open breaker remains open until
// half-opened by new host signal or granted an extension). When delta.VerifiedGain == 0,
// zero_gain_streak (and exhausted_streak when delta.Exhausted) increments and the
// breaker automatically trips open if any positive threshold is reached.
// trippedNow reports whether this call transitioned the breaker into open.
func (d *DB) RecordSurfaceAttempt(ctx context.Context, taskID int64, delta SurfaceAttemptDelta) (SurfaceBudget, bool, error) {
	if strings.TrimSpace(delta.SurfaceKey) == "" {
		return SurfaceBudget{}, false, errors.New("surface key is required")
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return SurfaceBudget{}, false, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
INSERT INTO surface_budgets (task_id, surface_key, host, skeleton, root_intent_id)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (task_id, surface_key) DO NOTHING`,
		taskID, delta.SurfaceKey, delta.Host, delta.Skeleton, max(delta.RootIntentID, 0),
	); err != nil {
		return SurfaceBudget{}, false, err
	}

	cur, err := scanSurfaceBudget(tx.QueryRowContext(ctx,
		`SELECT `+surfaceBudgetCols+` FROM surface_budgets WHERE task_id=$1 AND surface_key=$2 FOR UPDATE`,
		taskID, delta.SurfaceKey))
	if err != nil {
		return SurfaceBudget{}, false, err
	}

	if delta.Host != "" {
		cur.Host = delta.Host
	}
	if delta.Skeleton != "" {
		cur.Skeleton = delta.Skeleton
	}
	if cur.RootIntentID == 0 && delta.RootIntentID > 0 {
		cur.RootIntentID = delta.RootIntentID
	}

	cur.Attempts++
	cur.Requests += max(delta.RequestsDelta, 0)
	cur.Tokens += max(delta.TokensDelta, 0)

	prevState := cur.State
	var tripReason string
	if delta.VerifiedGain > 0 {
		cur.ZeroGainStreak = 0
		cur.ExhaustedStreak = 0
		if cur.State == BreakerHalfOpen {
			cur.State = BreakerClosed
			cur.TripReason = ""
		}
	} else {
		cur.ZeroGainStreak++
		if delta.Exhausted {
			cur.ExhaustedStreak++
		}
		if delta.MaxZeroGainStreak > 0 && cur.ZeroGainStreak >= delta.MaxZeroGainStreak {
			tripReason = fmt.Sprintf("zero_gain_streak:%d/%d", cur.ZeroGainStreak, delta.MaxZeroGainStreak)
		}
	}
	// Hard attempt and token ceilings apply outside the VerifiedGain == 0 branch
	// so target-induced soft signals cannot bypass per-surface caps indefinitely.
	// Only a verified finding waives the hard ceiling on that attempt.
	if tripReason == "" && delta.VerifiedFindings <= 0 {
		maxAttempts := delta.MaxAttempts
		if maxAttempts > 0 && cur.ExtensionsGranted > 0 {
			maxAttempts += cur.ExtensionsGranted
		}
		switch {
		case maxAttempts > 0 && cur.Attempts >= maxAttempts:
			tripReason = fmt.Sprintf("max_attempts:%d/%d", cur.Attempts, maxAttempts)
		case delta.MaxSurfaceTokens > 0 && cur.Tokens >= delta.MaxSurfaceTokens:
			tripReason = fmt.Sprintf("max_surface_tokens:%d/%d", cur.Tokens, delta.MaxSurfaceTokens)
		}
	}
	if tripReason != "" {
		cur.State = BreakerOpen
		if prevState != BreakerOpen || cur.TripReason == "" {
			cur.TripReason = tripReason
		}
	}
	trippedNow := prevState != BreakerOpen && cur.State == BreakerOpen

	if err := tx.QueryRowContext(ctx, `
UPDATE surface_budgets
SET host=$3, skeleton=$4, root_intent_id=$5,
    attempts=$6, exhausted_streak=$7, requests=$8, tokens=$9,
    zero_gain_streak=$10, state=$11, trip_reason=$12, updated_at=now()
WHERE task_id=$1 AND surface_key=$2
RETURNING updated_at`,
		taskID, delta.SurfaceKey, cur.Host, cur.Skeleton, cur.RootIntentID,
		cur.Attempts, cur.ExhaustedStreak, cur.Requests, cur.Tokens,
		cur.ZeroGainStreak, string(cur.State), cur.TripReason,
	).Scan(&cur.UpdatedAt); err != nil {
		return SurfaceBudget{}, false, err
	}

	if err := tx.Commit(); err != nil {
		return SurfaceBudget{}, false, err
	}
	return cur, trippedNow, nil
}

// TripSurfaceBreaker forces a surface budget row into the open state, creating
// it if it does not yet exist.
func (d *DB) TripSurfaceBreaker(ctx context.Context, taskID int64, surfaceKey, host, skeleton string, rootIntentID int64, reason string) error {
	if strings.TrimSpace(surfaceKey) == "" {
		return errors.New("surface key is required")
	}
	_, err := d.ExecContext(ctx, `
INSERT INTO surface_budgets (task_id, surface_key, host, skeleton, root_intent_id, state, trip_reason, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, now())
ON CONFLICT (task_id, surface_key) DO UPDATE SET
	host = CASE WHEN EXCLUDED.host <> '' THEN EXCLUDED.host ELSE surface_budgets.host END,
	skeleton = CASE WHEN EXCLUDED.skeleton <> '' THEN EXCLUDED.skeleton ELSE surface_budgets.skeleton END,
	root_intent_id = CASE WHEN surface_budgets.root_intent_id = 0 AND EXCLUDED.root_intent_id > 0
		THEN EXCLUDED.root_intent_id ELSE surface_budgets.root_intent_id END,
	state = EXCLUDED.state,
	trip_reason = EXCLUDED.trip_reason,
	updated_at = now()`,
		taskID, surfaceKey, host, skeleton, max(rootIntentID, 0), string(BreakerOpen), reason)
	return err
}

// HalfOpenSurfacesByHost transitions all open breakers for (taskID, host) into
// half_open upon a material new host signal. Returns the number of rows changed.
func (d *DB) HalfOpenSurfacesByHost(ctx context.Context, taskID int64, host, reason string) (int64, error) {
	if strings.TrimSpace(host) == "" {
		return 0, nil
	}
	res, err := d.ExecContext(ctx, `
UPDATE surface_budgets
SET state=$3,
    trip_reason=CASE WHEN $4 <> '' THEN $4 ELSE trip_reason END,
    updated_at=now()
WHERE task_id=$1 AND LOWER(host)=LOWER($2) AND state=$5`,
		taskID, host, string(BreakerHalfOpen), reason, string(BreakerOpen))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// GrantSurfaceExtension atomically grants one extension only while
// extensions_granted < maxExtensions, closing the breaker and resetting the
// zero-gain and exhausted streaks. The cap is enforced directly in SQL so no
// caller or model loop can bypass it.
func (d *DB) GrantSurfaceExtension(ctx context.Context, taskID int64, surfaceKey string, maxExtensions int) (SurfaceBudget, bool, error) {
	if strings.TrimSpace(surfaceKey) == "" {
		return SurfaceBudget{}, false, errors.New("surface key is required")
	}
	if maxExtensions <= 0 {
		sb, _, err := d.GetSurfaceBudget(ctx, taskID, surfaceKey)
		return sb, false, err
	}
	sb, err := scanSurfaceBudget(d.QueryRowContext(ctx, `
UPDATE surface_budgets
SET state=$4,
    zero_gain_streak=0,
    exhausted_streak=0,
    extensions_granted=extensions_granted+1,
    trip_reason='',
    updated_at=now()
WHERE task_id=$1 AND surface_key=$2 AND extensions_granted<$3
RETURNING `+surfaceBudgetCols,
		taskID, surfaceKey, maxExtensions, string(BreakerClosed)))
	if errors.Is(err, sql.ErrNoRows) {
		cur, _, getErr := d.GetSurfaceBudget(ctx, taskID, surfaceKey)
		return cur, false, getErr
	}
	if err != nil {
		return SurfaceBudget{}, false, err
	}
	return sb, true, nil
}

// SetTaskStopOutcome records the honest stop reason and outcome metadata on a
// task without altering tasks.status or its CHECK constraint.
func (d *DB) SetTaskStopOutcome(ctx context.Context, taskID int64, stopReason string, outcomeMeta map[string]any) error {
	var raw []byte
	if len(outcomeMeta) == 0 {
		raw = []byte(`{}`)
	} else {
		var err error
		raw, err = json.Marshal(outcomeMeta)
		if err != nil {
			return err
		}
		raw = jsonbClean(raw)
	}
	res, err := d.ExecContext(ctx,
		`UPDATE tasks SET stop_reason=$2, outcome_meta=$3::jsonb WHERE id=$1`,
		taskID, utf8Clean(stopReason), string(raw))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// GetTaskStopOutcome reads a task's stop_reason and outcome_meta JSON object.
func (d *DB) GetTaskStopOutcome(ctx context.Context, taskID int64) (TaskStopOutcome, error) {
	var out TaskStopOutcome
	var meta []byte
	if err := d.QueryRowContext(ctx,
		`SELECT stop_reason, outcome_meta FROM tasks WHERE id=$1`,
		taskID).Scan(&out.StopReason, &meta); err != nil {
		return TaskStopOutcome{}, err
	}
	out.OutcomeMeta = json.RawMessage(meta)
	return out, nil
}

// GetTaskBudgets reads a task's persisted budget limits.
func (d *DB) GetTaskBudgets(ctx context.Context, taskID int64) (TaskBudgetConfig, error) {
	var cfg TaskBudgetConfig
	if err := d.QueryRowContext(ctx,
		`SELECT budget_tokens, budget_requests, max_stall_rounds FROM tasks WHERE id=$1`,
		taskID).Scan(&cfg.BudgetTokens, &cfg.BudgetRequests, &cfg.MaxStallRounds); err != nil {
		return TaskBudgetConfig{}, err
	}
	return cfg, nil
}

// SetTaskBudgets updates a task's persisted budget limits (0 disables a cap).
func (d *DB) SetTaskBudgets(ctx context.Context, taskID int64, cfg TaskBudgetConfig) error {
	if cfg.BudgetTokens < 0 || cfg.BudgetRequests < 0 || cfg.MaxStallRounds < 0 {
		return errors.New("task budget values must be non-negative")
	}
	res, err := d.ExecContext(ctx,
		`UPDATE tasks SET budget_tokens=$2, budget_requests=$3, max_stall_rounds=$4 WHERE id=$1`,
		taskID, cfg.BudgetTokens, cfg.BudgetRequests, cfg.MaxStallRounds)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
