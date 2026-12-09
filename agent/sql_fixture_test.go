package agent

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/db"
)

const (
	globalRulesQuery = "SELECT id, enabled, kind, pattern, note, builtin, created_at, updated_at FROM asset_intercept_rules ORDER BY builtin DESC, id DESC"
	taskRulesQuery   = "SELECT id, enabled, action, kind, pattern, note, created_at, updated_at FROM task_intercept_rules WHERE task_id=$1 ORDER BY action, id"
	nodeQuery        = "SELECT id, kind, payload, priority, state, COALESCE(origin,''), COALESCE(owner,''), COALESCE(blocked_reason,''), COALESCE(delete_reason,''), created_at FROM exploration_nodes WHERE id=$1 AND exploration_id=$2"
	constraintsQuery = "SELECT id, kind, text, COALESCE(origin,''), created_at FROM task_constraints WHERE exploration_id=$1 ORDER BY (kind='deny'), id"
	scopeInsert      = "INSERT INTO task_scope(task_id, kind, company_id, domain, net, value, source, reason) VALUES ($1,$2,$3,$4,$5::cidr,$6,$7,NULLIF($8,'')) ON CONFLICT DO NOTHING"
)

type sqlStep struct {
	query string
	args  []driver.Value
	rows  fixtureRows
	err   error
	exec  bool
}

type fixtureRows struct {
	columns []string
	values  [][]driver.Value
}

func (r *fixtureRows) Columns() []string { return r.columns }
func (r *fixtureRows) Close() error      { return nil }
func (r *fixtureRows) Next(dest []driver.Value) error {
	if len(r.values) == 0 {
		return io.EOF
	}
	copy(dest, r.values[0])
	r.values = r.values[1:]
	return nil
}

type fixtureConn struct {
	t     *testing.T
	mu    sync.Mutex
	steps []sqlStep
}
type fixtureConnector struct{ conn *fixtureConn }

func (c fixtureConnector) Driver() driver.Driver                        { return c }
func (c fixtureConnector) Connect(context.Context) (driver.Conn, error) { return c.conn, nil }
func (c fixtureConnector) Open(string) (driver.Conn, error)             { return c.conn, nil }
func (c *fixtureConn) Close() error                                     { return nil }
func (c *fixtureConn) unexpected(format string, args ...any) error {
	c.t.Helper()
	err := fmt.Errorf(format, args...)
	c.t.Error(err)
	return err
}
func (c *fixtureConn) Begin() (driver.Tx, error) { return nil, c.unexpected("unexpected transaction") }
func (c *fixtureConn) Prepare(q string) (driver.Stmt, error) {
	return nil, c.unexpected("unexpected prepare %q", q)
}

func strictDB(t *testing.T, steps ...sqlStep) *db.DB {
	t.Helper()
	c := &fixtureConn{t: t, steps: steps}
	pool := sql.OpenDB(fixtureConnector{c})
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if len(c.steps) > 0 {
			t.Errorf("missing SQL %q (%d steps left)", c.steps[0].query, len(c.steps))
		}
	})
	return &db.DB{DB: pool}
}

func (c *fixtureConn) take(q string, args []driver.NamedValue, exec bool) (sqlStep, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	q = strings.Join(strings.Fields(q), " ")
	var values []driver.Value
	for _, arg := range args {
		values = append(values, arg.Value)
	}
	if len(c.steps) == 0 {
		return sqlStep{}, c.unexpected("unexpected SQL %q args=%v", q, values)
	}
	next := c.steps[0]
	if q != next.query || exec != next.exec || !reflect.DeepEqual(values, next.args) {
		return sqlStep{}, c.unexpected("received SQL %q args=%v exec=%t, expected %q args=%v exec=%t", q, values, exec, next.query, next.args, next.exec)
	}
	c.steps = c.steps[1:]
	return next, next.err
}
func (c *fixtureConn) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	step, err := c.take(q, args, false)
	if err != nil {
		return nil, err
	}
	return &step.rows, nil
}
func (c *fixtureConn) ExecContext(_ context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	_, err := c.take(q, args, true)
	if err != nil {
		return nil, err
	}
	return driver.RowsAffected(1), nil
}
