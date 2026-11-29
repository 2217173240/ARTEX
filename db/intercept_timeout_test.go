package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type interceptTimeoutMockDB struct {
	queries []string
}

func (m *interceptTimeoutMockDB) open(t *testing.T) *DB {
	t.Helper()
	conn := sql.OpenDB(interceptTimeoutConnector{m: m})
	t.Cleanup(func() { _ = conn.Close() })
	return &DB{DB: conn}
}

type interceptTimeoutConnector struct{ m *interceptTimeoutMockDB }

func (c interceptTimeoutConnector) Connect(context.Context) (driver.Conn, error) {
	return interceptTimeoutConn{m: c.m}, nil
}
func (c interceptTimeoutConnector) Driver() driver.Driver { return interceptTimeoutDriver{} }

type interceptTimeoutDriver struct{}

func (interceptTimeoutDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("use connector")
}

type interceptTimeoutConn struct{ m *interceptTimeoutMockDB }

func (interceptTimeoutConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("no prepare")
}
func (interceptTimeoutConn) Close() error              { return nil }
func (interceptTimeoutConn) Begin() (driver.Tx, error) { return nil, errors.New("no tx") }

func (c interceptTimeoutConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.m.queries = append(c.m.queries, query)
	now := time.Now().UTC()
	switch {
	case strings.Contains(query, "COALESCE(ir.name,'') AS rule_name"):
		cols := []string{
			"id", "rule_id", "conversation_id", "task_id", "agent_name",
			"tool_name", "tool_input", "status", "reason", "decided_at", "created_at",
			"decision_source", "conv_title", "conv_agent_key", "rule_name",
			"timeout_enabled", "timeout_seconds",
		}
		row := []driver.Value{
			int64(7), nil, int64(2), "task-1", "worker",
			"Bash", []byte(`{"command":"rm -rf /tmp/x"}`), "pending", "[模型] confirm", nil, now,
			"model", "conv", "worker", "",
			true, int64(60),
		}
		if strings.Contains(query, ", ip.audit") {
			cols = append(cols, "audit")
			row = append(row, []byte(`{"initial_action":"ask","execution_status":"not_started"}`))
		}
		return &interceptTimeoutRows{columns: cols, values: [][]driver.Value{row}}, nil
	case strings.Contains(query, "FROM intercept_pending ip"):
		cols := []string{
			"id", "rule_id", "conversation_id", "task_id", "agent_name",
			"tool_name", "tool_input", "status", "reason", "decided_at", "created_at",
			"decision_source", "timeout_enabled", "timeout_seconds",
		}
		row := []driver.Value{
			int64(5), int64(11), int64(2), "task-1", "worker",
			"Bash", []byte(`{}`), "pending", "rule hit", nil, now,
			"rule", true, int64(45),
		}
		return &interceptTimeoutRows{columns: cols, values: [][]driver.Value{row}}, nil
	default:
		return &interceptTimeoutRows{columns: []string{"count"}, values: [][]driver.Value{{int64(1)}}}, nil
	}
}

type interceptTimeoutRows struct {
	columns []string
	values  [][]driver.Value
}

func (r *interceptTimeoutRows) Columns() []string { return r.columns }
func (r *interceptTimeoutRows) Close() error      { return nil }
func (r *interceptTimeoutRows) Next(dest []driver.Value) error {
	if len(r.values) == 0 {
		return io.EOF
	}
	copy(dest, r.values[0])
	r.values = r.values[1:]
	return nil
}

func TestInterceptTimeoutFieldsScannedAndSerialized(t *testing.T) {
	mock := &interceptTimeoutMockDB{}
	d := mock.open(t)

	pending, err := d.ListPendingIntercepts()
	if err != nil {
		t.Fatalf("ListPendingIntercepts: %v", err)
	}
	if len(pending) != 1 || !pending[0].TimeoutEnabled || pending[0].TimeoutSeconds != 45 {
		t.Fatalf("ListPendingIntercepts = %+v, want timeout_enabled=true timeout_seconds=45", pending)
	}
	one, err := d.GetInterceptPending(5)
	if err != nil || one == nil || !one.TimeoutEnabled || one.TimeoutSeconds != 45 {
		t.Fatalf("GetInterceptPending = %+v, err=%v", one, err)
	}
	all, err := d.ListAllIntercepts(10)
	if err != nil || len(all) != 1 || !all[0].TimeoutEnabled || all[0].TimeoutSeconds != 60 {
		t.Fatalf("ListAllIntercepts = %+v, err=%v", all, err)
	}
	detail, err := d.GetInterceptDetail(7)
	if err != nil || detail == nil || !detail.TimeoutEnabled || detail.TimeoutSeconds != 60 {
		t.Fatalf("GetInterceptDetail = %+v, err=%v", detail, err)
	}

	raw, err := json.Marshal(pending[0])
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["timeout_enabled"] != true || decoded["timeout_seconds"] != float64(45) {
		t.Fatalf("unexpected json fields: %s", raw)
	}

	for _, q := range mock.queries {
		if !strings.Contains(q, "LEFT JOIN intercept_rules ir ON ir.id = ip.rule_id") {
			t.Fatalf("query missing LEFT JOIN intercept_rules: %s", q)
		}
		if !strings.Contains(q, "llm_judge_ask_timeout_seconds") {
			t.Fatalf("query missing llm_judge_ask_timeout_seconds fallback: %s", q)
		}
	}
}
