package intercept

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

type askTestState struct {
	mu                sync.Mutex
	settings          map[string]string
	txBegins          int
	txCommits         int
	txRollbacks       int
	execs             []string
	resolveCalls      int
	completeCalls     int
	resolveErrsLeft   int
	resolveResult     bool
	postRegisterAllow bool
	batchSettingReads int
	singleSettingRead int
}

func (s *askTestState) open(t *testing.T) *db.DB {
	t.Helper()
	d := sql.OpenDB(askTestConnector{s})
	t.Cleanup(func() { _ = d.Close() })
	return &db.DB{DB: d}
}

type askTestConnector struct{ s *askTestState }

func (c askTestConnector) Connect(context.Context) (driver.Conn, error) {
	return &askTestConn{s: c.s}, nil
}
func (c askTestConnector) Driver() driver.Driver { return askTestDriver{} }

type askTestDriver struct{}

func (askTestDriver) Open(string) (driver.Conn, error) { return nil, errors.New("use connector") }

type askTestConn struct {
	s    *askTestState
	inTx bool
}

func (c *askTestConn) Prepare(string) (driver.Stmt, error)      { return nil, errors.New("no prepare") }
func (c *askTestConn) Close() error                               { return nil }
func (c *askTestConn) CheckNamedValue(*driver.NamedValue) error   { return nil }
func (c *askTestConn) Begin() (driver.Tx, error) {
	c.s.mu.Lock()
	c.s.txBegins++
	c.s.mu.Unlock()
	c.inTx = true
	return &askTestTx{c: c}, nil
}

type askTestTx struct{ c *askTestConn }

func (tx *askTestTx) Commit() error {
	tx.c.s.mu.Lock()
	tx.c.s.txCommits++
	tx.c.s.mu.Unlock()
	tx.c.inTx = false
	return nil
}
func (tx *askTestTx) Rollback() error {
	tx.c.s.mu.Lock()
	tx.c.s.txRollbacks++
	tx.c.s.mu.Unlock()
	tx.c.inTx = false
	return nil
}

func (c *askTestConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	c.s.execs = append(c.s.execs, query)
	switch {
	case strings.Contains(query, "INSERT INTO settings"):
		if c.s.settings == nil {
			c.s.settings = map[string]string{}
		}
		c.s.settings[args[0].Value.(string)] = args[1].Value.(string)
		return driver.RowsAffected(1), nil
	case strings.Contains(query, "UPDATE intercept_pending SET status="):
		c.s.resolveCalls++
		if c.s.resolveErrsLeft > 0 {
			c.s.resolveErrsLeft--
			return nil, errors.New("transient db blip")
		}
		if c.s.resolveResult {
			return driver.RowsAffected(1), nil
		}
		return driver.RowsAffected(0), nil
	case strings.Contains(query, "UPDATE intercept_pending SET audit=audit"):
		c.s.completeCalls++
		return driver.RowsAffected(1), nil
	default:
		return nil, errors.New("unexpected exec: " + query)
	}
}

func (c *askTestConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	switch {
	case strings.Contains(query, "INSERT INTO intercept_pending"):
		return &configTestRows{columns: []string{"id"}, values: [][]driver.Value{{int64(42)}}}, nil
	case strings.Contains(query, "FROM intercept_pending"):
		status := "pending"
		if c.s.postRegisterAllow {
			status = "allowed"
		}
		cols := []string{"id", "rule_id", "conversation_id", "task_id", "agent_name", "tool_name", "tool_input", "status", "reason", "decided_at", "created_at", "decision_source", "conv_title", "conv_agent_key", "rule_name", "timeout_enabled", "timeout_seconds", "audit"}
		return &configTestRows{
			columns: cols,
			values: [][]driver.Value{{
				int64(42), nil, nil, nil, "", "Bash", []byte(`{}`), status, "", nil, time.Now(), "", "", "", "", true, int64(60), []byte(`{"effective_action":"allow","execution_status":"awaiting_result"}`),
			}},
		}, nil
	case strings.Contains(query, "FROM settings") && strings.Contains(query, "ANY"):
		c.s.batchSettingReads++
		rows := &configTestRows{columns: []string{"key", "value"}}
		keys, _ := args[0].Value.([]string)
		for _, k := range keys {
			if v, ok := c.s.settings[k]; ok {
				rows.values = append(rows.values, []driver.Value{k, v})
			}
		}
		return rows, nil
	case strings.Contains(query, "FROM settings"):
		c.s.singleSettingRead++
		rows := &configTestRows{columns: []string{"value"}}
		if v, ok := c.s.settings[args[0].Value.(string)]; ok {
			rows.values = [][]driver.Value{{v}}
		}
		return rows, nil
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}

func TestHandleAskClampsHugeTimeoutSeconds(t *testing.T) {
	st := &askTestState{resolveResult: true}
	ic := New(st.open(t))
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	dec := Decision{
		Action:         "ask",
		TimeoutEnabled: true,
		TimeoutSeconds: int(math.MaxInt64/int64(time.Second) + 100), // overflows int64 if unclamped!
		TimeoutAction:  "allow",
	}
	allowed := ic.HandleAsk(ctx, 0, dec, "Bash", []byte(`{"command":"rm -rf /"}`))
	if allowed {
		t.Fatal("huge TimeoutSeconds overflowed and immediately auto-allowed!")
	}
}

func TestHandleAskCancelledPostRegisterNeverAllows(t *testing.T) {
	st := &askTestState{postRegisterAllow: true, resolveResult: false}
	ic := New(st.open(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dec := Decision{Action: "ask", TimeoutEnabled: false}
	if ic.HandleAsk(ctx, 0, dec, "Bash", []byte(`{}`)) {
		t.Fatal("cancelled context allowed execution after post-register GetInterceptDetail")
	}
}

func TestHandleAskCancelDoesNotCompleteWhenDecideWon(t *testing.T) {
	st := &askTestState{resolveResult: false}
	ic := New(st.open(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dec := Decision{Action: "ask", TimeoutEnabled: true, TimeoutSeconds: 60, TimeoutAction: "deny"}
	if ic.HandleAsk(ctx, 0, dec, "Bash", []byte(`{}`)) {
		t.Fatal("cancelled HandleAsk returned allow")
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.completeCalls != 0 {
		t.Fatalf("CompleteIntercept called %d times even though ResolveIntercept did not win", st.completeCalls)
	}
}

func TestHandleAskRetriesTransientTimeoutResolveError(t *testing.T) {
	st := &askTestState{resolveErrsLeft: 2, resolveResult: true}
	ic := New(st.open(t))
	dec := Decision{Action: "ask", TimeoutEnabled: true, TimeoutSeconds: 1, TimeoutAction: "deny"}
	if ic.HandleAsk(context.Background(), 0, dec, "Bash", []byte(`{}`)) {
		t.Fatal("timeout deny returned allow")
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.resolveCalls != 3 {
		t.Fatalf("expected 3 ResolveIntercept attempts (2 transient failures + 1 success), got %d", st.resolveCalls)
	}
}

func TestJudgeConfigAtomicTransactionAndSnapshotRead(t *testing.T) {
	st := &askTestState{settings: map[string]string{}}
	ic := New(st.open(t))
	if err := ic.SetJudgeConfig(JudgeConfig{
		Enabled:           true,
		ProfileID:         7,
		Prompt:            "custom prompt",
		TimeoutSeconds:    20,
		FailAction:        "deny",
		AskTimeoutSeconds: 45,
		AskTimeoutAction:  "deny",
	}); err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	begins, commits := st.txBegins, st.txCommits
	st.mu.Unlock()
	if begins != 1 || commits != 1 {
		t.Fatalf("SetJudgeConfig did not use a single transaction: begins=%d commits=%d", begins, commits)
	}
	cfg, err := ic.GetJudgeConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Enabled || cfg.ProfileID != 7 || cfg.Prompt != "custom prompt" || cfg.TimeoutSeconds != 20 || cfg.AskTimeoutSeconds != 45 {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
	st.mu.Lock()
	batchReads := st.batchSettingReads
	st.mu.Unlock()
	if batchReads != 1 {
		t.Fatalf("expected 1 batched snapshot read in judgeConfigForEnabled, got %d", batchReads)
	}
	_ = io.EOF
}
