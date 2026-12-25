package server

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// settingsFixtureStore is an in-memory transactional SQL fixture for the
// settings table so putSettings atomicity, validation, and rollback behavior
// can be verified deterministically without PostgreSQL.
type settingsFixtureStore struct {
	mu      sync.Mutex
	values  map[string]string
	failKey string
}

type settingsFixtureConnector struct{ store *settingsFixtureStore }

func (c settingsFixtureConnector) Connect(context.Context) (driver.Conn, error) {
	return &settingsFixtureConn{store: c.store}, nil
}
func (c settingsFixtureConnector) Driver() driver.Driver { return settingsFixtureDriver{} }

type settingsFixtureDriver struct{}

func (settingsFixtureDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("use settings fixture connector")
}

type settingsFixtureConn struct {
	store   *settingsFixtureStore
	pending map[string]string
	inTx    bool
}

func (*settingsFixtureConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unsupported fixture prepare")
}
func (*settingsFixtureConn) Close() error { return nil }
func (c *settingsFixtureConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}
func (c *settingsFixtureConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	c.store.mu.Lock()
	c.pending = maps.Clone(c.store.values)
	if c.pending == nil {
		c.pending = map[string]string{}
	}
	c.store.mu.Unlock()
	c.inTx = true
	return &settingsFixtureTx{conn: c}, nil
}

type settingsFixtureTx struct{ conn *settingsFixtureConn }

func (tx *settingsFixtureTx) Commit() error {
	tx.conn.store.mu.Lock()
	tx.conn.store.values = tx.conn.pending
	tx.conn.store.mu.Unlock()
	tx.conn.pending = nil
	tx.conn.inTx = false
	return nil
}

func (tx *settingsFixtureTx) Rollback() error {
	tx.conn.pending = nil
	tx.conn.inTx = false
	return nil
}

func (c *settingsFixtureConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if !strings.HasPrefix(query, "SELECT value FROM settings") {
		return nil, errors.New("unsupported settings fixture query")
	}
	key := args[0].Value.(string)
	c.store.mu.Lock()
	val, ok := c.store.values[key]
	c.store.mu.Unlock()
	return &authFixtureRows{value: val, present: ok}, nil
}

func (c *settingsFixtureConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if !strings.Contains(query, "INSERT INTO settings") {
		return nil, errors.New("unsupported settings fixture exec")
	}
	key := args[0].Value.(string)
	val := args[1].Value.(string)
	c.store.mu.Lock()
	failKey := c.store.failKey
	c.store.mu.Unlock()
	if failKey != "" && key == failKey {
		return nil, errors.New("injected settings store failure on " + key)
	}
	if c.inTx {
		c.pending[key] = val
		return driver.RowsAffected(1), nil
	}
	c.store.mu.Lock()
	if c.store.values == nil {
		c.store.values = map[string]string{}
	}
	c.store.values[key] = val
	c.store.mu.Unlock()
	return driver.RowsAffected(1), nil
}

func (s *settingsFixtureStore) snapshot() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.values == nil {
		return map[string]string{}
	}
	return maps.Clone(s.values)
}

func newSettingsUnitServer(t *testing.T, initial map[string]string) (*Server, *settingsFixtureStore) {
	t.Helper()
	store := &settingsFixtureStore{values: maps.Clone(initial)}
	if store.values == nil {
		store.values = map[string]string{}
	}
	sqlDB := sql.OpenDB(settingsFixtureConnector{store: store})
	t.Cleanup(func() { _ = sqlDB.Close() })
	return &Server{m: &Manager{pg: &db.DB{DB: sqlDB}}}, store
}

func TestPutSettingsRejectsBeforeWrite(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"valid booleans with bad notify base url", `{"llm_record":true,"traffic_capture":true,"notify_public_base_url":"ftp://bad"}`},
		{"valid booleans with bad notify digest mins low", `{"llm_record":true,"notify_digest_interval_min":0}`},
		{"valid booleans with bad notify digest mins high", `{"llm_record":true,"notify_digest_interval_min":1441}`},
		{"valid notify with zero workers", `{"notify_enabled":false,"workers":0}`},
		{"valid notify with negative workers", `{"notify_enabled":false,"workers":-2}`},
		{"valid workers with bad global proxy scheme", `{"workers":4,"global_proxy":"ftp://proxy.example"}`},
		{"valid workers with global proxy missing scheme", `{"workers":4,"global_proxy":"proxy.example:8080"}`},
		{"valid global proxy with bad web search proxy", `{"workers":4,"global_proxy":"http://proxy.example:8080","web_search_proxy":"ftp://search.example:8080"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, store := newSettingsUnitServer(t, nil)
			rec := httptest.NewRecorder()
			s.putSettings(rec, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(tc.body)))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			if got := store.snapshot(); len(got) != 0 {
				t.Errorf("rejected request wrote settings to DB: %v", got)
			}
			if s.m.LLMRecordEnabled() || s.m.TrafficEnabled() || s.m.GlobalProxy() != "" {
				t.Error("rejected request mutated in-memory manager state")
			}
		})
	}
}

func TestPutSettingsRejectsUnstorableTextAndOversizedBody(t *testing.T) {
	for _, tc := range []struct {
		name  string
		field string
		value string
	}{
		{"web search backend NUL", "web_search_backend", `tavily\u0000`},
		{"brave key NUL", "brave_search_api_key", `key\u0000`},
		{"tavily key NUL", "tavily_search_api_key", `key\u0000`},
		{"web search proxy NUL", "web_search_proxy", `http://proxy.example:8080\u0000`},
		{"global proxy NUL", "global_proxy", `http://proxy.example:8080\u0000`},
		{"python interpreter NUL", "python_interpreter", `/usr/bin/python3\u0000`},
		{"notify base URL NUL", "notify_public_base_url", `https://artex.example/\u0000`},
		{"invalid UTF-8", "python_interpreter", "/usr/bin/python3\xff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, store := newSettingsUnitServer(t, nil)
			body := `{"workers":4,"llm_record":true,"` + tc.field + `":"` + tc.value + `"}`
			rec := httptest.NewRecorder()
			s.putSettings(rec, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body)))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			if got := store.snapshot(); len(got) != 0 {
				t.Errorf("rejected request wrote settings: %v", got)
			}
			if s.m.LLMRecordEnabled() {
				t.Error("rejected request mutated in-memory llmRecOn")
			}
		})
	}

	t.Run("oversized body returns 413", func(t *testing.T) {
		s, store := newSettingsUnitServer(t, nil)
		oversized := `{"python_interpreter":"` + strings.Repeat("a", defaultMaxJSONBodyBytes+1024) + `"}`
		rec := httptest.NewRecorder()
		s.putSettings(rec, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(oversized)))
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413: %s", rec.Code, rec.Body.String())
		}
		if got := store.snapshot(); len(got) != 0 {
			t.Errorf("oversized request wrote settings: %v", got)
		}
	})
}

func TestPutSettingsStoreFailureRollsBackEverything(t *testing.T) {
	const body = `{
		"workers":8,
		"task_concurrency_enabled":true,
		"task_concurrency_limit":2,
		"python_interpreter":"/opt/python3",
		"llm_record":true,
		"llm_pool_enabled":true,
		"llm_pool_bind_fallback":true,
		"agent_traffic_binding":true,
		"traffic_capture":true,
		"global_proxy":"http://proxy.example:8080",
		"web_search_enabled":true,
		"web_search_backend":"tavily",
		"web_search_proxy":"http://search.example:8080",
		"notify_enabled":false,
		"notify_public_base_url":"https://artex.example",
		"notify_digest_interval_min":15
	}`
	initial := map[string]string{
		settingWorkers: "2",
	}
	for _, failKey := range []string{
		settingWorkers,
		settingLLMRecord,
		settingTrafficCapture,
		settingGlobalProxy,
		settingWebSearchProxy,
		settingNotifyPublicBaseURL,
	} {
		t.Run("fail_"+failKey, func(t *testing.T) {
			s, store := newSettingsUnitServer(t, initial)
			store.failKey = failKey
			rec := httptest.NewRecorder()
			s.putSettings(rec, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body)))
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
			}
			if got := store.snapshot(); !maps.Equal(got, initial) {
				t.Errorf("failed transaction changed store from %v to %v", initial, got)
			}
			if s.m.LLMRecordEnabled() || s.m.TrafficEnabled() || s.m.GlobalProxy() != "" {
				t.Error("failed transaction mutated in-memory settings")
			}
			if on, backend, _, _, proxy := s.m.WebSearch(); on || backend != defaultWebSearchBackend || proxy != "" {
				t.Errorf("failed transaction mutated web search: on=%v backend=%q proxy=%q", on, backend, proxy)
			}
		})
	}
}

func TestPutSettingsKeepsConcurrencyLimitWhileOff(t *testing.T) {
	s, store := newSettingsUnitServer(t, nil)
	for _, body := range []string{
		`{"task_concurrency_limit":7}`,
		`{"task_concurrency_enabled":false}`,
		`{"task_concurrency_enabled":true}`,
	} {
		rec := httptest.NewRecorder()
		s.putSettings(rec, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT %s: status = %d body = %s", body, rec.Code, rec.Body.String())
		}
		if got := store.snapshot()[settingConcurrencyLimit]; got != "7" {
			t.Fatalf("stored limit after %s = %q, want 7", body, got)
		}
	}
	if on, limit := s.m.ConcurrencyLimit(); !on || limit != 7 {
		t.Errorf("ConcurrencyLimit() = (%v, %d), want (true, 7)", on, limit)
	}
}

var _ io.Closer = (*settingsFixtureConn)(nil)
