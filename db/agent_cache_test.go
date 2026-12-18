package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"sync/atomic"
	"testing"
)

type agentStubDriver struct {
	queries *atomic.Int64
	maxTurn *atomic.Int64
}

func (d *agentStubDriver) Open(string) (driver.Conn, error) {
	return &agentStubConn{queries: d.queries, maxTurn: d.maxTurn}, nil
}

type agentStubConn struct {
	queries *atomic.Int64
	maxTurn *atomic.Int64
}

func (c *agentStubConn) Prepare(string) (driver.Stmt, error) { return nil, nil }
func (c *agentStubConn) Close() error                        { return nil }
func (c *agentStubConn) Begin() (driver.Tx, error)           { return &agentStubTx{}, nil }
func (c *agentStubConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return &agentStubTx{}, nil
}

func (c *agentStubConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if strings.Contains(query, "UPDATE agents SET max_turns=") && len(args) > 0 {
		if v, ok := args[0].Value.(int64); ok {
			c.maxTurn.Store(v)
		}
	}
	return driver.RowsAffected(1), nil
}

func (c *agentStubConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "FROM agents WHERE key=") {
		c.queries.Add(1)
		return &agentStubRows{vals: []driver.Value{
			int64(1), "worker", "Worker", "desc", "worker", true, true, c.maxTurn.Load(), int64(1200), false, true, "", int64(0), "", int64(0), "serial", "all", int64(5), nil,
		}}, nil
	}
	if strings.Contains(query, "SELECT id FROM agents WHERE key=") {
		return &agentStubRows{vals: []driver.Value{int64(1)}}, nil
	}
	return &agentStubRows{}, nil
}

type agentStubTx struct{}

func (agentStubTx) Commit() error   { return nil }
func (agentStubTx) Rollback() error { return nil }

type agentStubRows struct {
	vals []driver.Value
	done bool
}

func (r *agentStubRows) Columns() []string {
	if len(r.vals) == 1 {
		return []string{"id"}
	}
	return []string{"id", "key", "name", "description", "role", "builtin", "enabled", "max_turns", "run_seconds", "web_search", "interactive_shell", "wrapup_prompt", "wrapup_max_turns", "task_timeout_wrapup_prompt", "task_timeout_wrapup_max_turns", "trigger_run_mode", "trigger_merge_mode", "trigger_max_parallel", "llm_profile_id"}
}
func (r *agentStubRows) Close() error { return nil }
func (r *agentStubRows) Next(dest []driver.Value) error {
	if r.done || len(r.vals) == 0 {
		return io.EOF
	}
	r.done = true
	copy(dest, r.vals)
	return nil
}

type agentConnector struct{ drv driver.Driver }

func (c agentConnector) Connect(context.Context) (driver.Conn, error) { return c.drv.Open("") }
func (c agentConnector) Driver() driver.Driver                        { return c.drv }

func TestGetAgentByKeyCachesAndInvalidatesOnWrite(t *testing.T) {
	var queries atomic.Int64
	var maxTurn atomic.Int64
	maxTurn.Store(10)
	sqlDB := sql.OpenDB(agentConnector{drv: &agentStubDriver{queries: &queries, maxTurn: &maxTurn}})
	t.Cleanup(func() { _ = sqlDB.Close() })
	d := &DB{DB: sqlDB}

	for range 5 {
		a, err := d.GetAgentByKey("worker")
		if err != nil || a == nil || a.MaxTurns != 10 {
			t.Fatalf("GetAgentByKey = %+v, err=%v", a, err)
		}
	}
	if got := queries.Load(); got != 1 {
		t.Fatalf("repeated GetAgentByKey ran %d SQL queries, want 1", got)
	}

	// Mutating the returned struct must not corrupt the cached copy.
	a, _ := d.GetAgentByKey("worker")
	a.MaxTurns = 999
	a2, _ := d.GetAgentByKey("worker")
	if a2.MaxTurns != 10 {
		t.Fatalf("caller mutation leaked into cache: MaxTurns=%d", a2.MaxTurns)
	}

	if err := d.SetAgentMaxTurns("worker", 25); err != nil {
		t.Fatal(err)
	}
	a3, err := d.GetAgentByKey("worker")
	if err != nil || a3 == nil || a3.MaxTurns != 25 {
		t.Fatalf("after SetAgentMaxTurns: got %+v err=%v", a3, err)
	}
	if got := queries.Load(); got != 2 {
		t.Fatalf("expected cache miss after SetAgentMaxTurns (2 queries total), got %d", got)
	}
}
