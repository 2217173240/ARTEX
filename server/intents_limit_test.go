package server

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

type intentsFixtureConn struct {
	mu          sync.Mutex
	seenLimits  []int64
}

type intentsFixtureConnector struct{ conn *intentsFixtureConn }

func (c intentsFixtureConnector) Connect(context.Context) (driver.Conn, error) { return c.conn, nil }
func (c intentsFixtureConnector) Driver() driver.Driver                        { return intentsFixtureDriver{} }

type intentsFixtureDriver struct{}

func (intentsFixtureDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("use intents fixture connector")
}

func (*intentsFixtureConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unsupported")
}
func (*intentsFixtureConn) Close() error              { return nil }
func (*intentsFixtureConn) Begin() (driver.Tx, error) { return nil, errors.New("unsupported") }

func (c *intentsFixtureConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "FROM exploration_nodes") {
		if len(args) > 0 {
			if lim, ok := args[len(args)-1].Value.(int64); ok {
				c.mu.Lock()
				c.seenLimits = append(c.seenLimits, lim)
				c.mu.Unlock()
			}
		}
		return &intentsNodeRows{
			rows: [][]driver.Value{{
				int64(42), "intent", []byte(`{"summary":"Probe the form"}`),
				int64(5), "open", "planner", "", "", "", time.Unix(1700000000, 0),
			}},
		}, nil
	}
	// DirectSourceStores query returns empty rows (no parent tasks).
	return &emptyFixtureRows{}, nil
}

type intentsNodeRows struct {
	rows [][]driver.Value
	idx  int
}

func (*intentsNodeRows) Columns() []string {
	return []string{"id", "kind", "payload", "priority", "state", "origin", "owner", "blocked_reason", "delete_reason", "created_at"}
}
func (*intentsNodeRows) Close() error { return nil }
func (r *intentsNodeRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

type emptyFixtureRows struct{}

func (*emptyFixtureRows) Columns() []string         { return []string{"id"} }
func (*emptyFixtureRows) Close() error              { return nil }
func (*emptyFixtureRows) Next([]driver.Value) error { return io.EOF }

// Non-positive limit values (0 or negative) must default to 300 rather than
// slicing in[:limit] out of bounds or dropping results.
func TestIntentsClampsNonPositiveLimit(t *testing.T) {
	conn := &intentsFixtureConn{}
	sqlDB := sql.OpenDB(intentsFixtureConnector{conn: conn})
	t.Cleanup(func() { _ = sqlDB.Close() })
	pg := &db.DB{DB: sqlDB}
	task := &Task{
		ID:    "7",
		ExpID: 11,
		Store: pg.Exploration(11),
	}
	s := &Server{
		m: &Manager{
			pg:     pg,
			tasks:  map[string]*Task{"7": task},
			active: "7",
		},
	}

	for _, limit := range []string{"-1", "0"} {
		t.Run("paged_limit_"+limit, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/exploration/intents?task=7&page=1&limit="+limit, nil)
			rec := httptest.NewRecorder()
			s.intents(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			var body struct {
				Items   []map[string]any `json:"items"`
				HasMore bool             `json:"has_more"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if len(body.Items) != 1 || body.HasMore {
				t.Fatalf("limit=%s: got %d items has_more=%v, want 1 item and has_more=false", limit, len(body.Items), body.HasMore)
			}
		})

		t.Run("unpaged_limit_"+limit, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/exploration/intents?task=7&limit="+limit, nil)
			rec := httptest.NewRecorder()
			s.intents(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			var items []map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if len(items) != 1 {
				t.Fatalf("limit=%s: got %d items, want 1", limit, len(items))
			}
		})
	}

	conn.mu.Lock()
	defer conn.mu.Unlock()
	for _, lim := range conn.seenLimits {
		if lim <= 0 {
			t.Errorf("non-positive LIMIT %d reached SQL query", lim)
		}
	}
}
