package server

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/testpg"
	"github.com/Autumn-27/artex/mcphttp"
)

func openTestConnector(t *testing.T, connector driver.Connector) *db.DB {
	t.Helper()
	pg := &db.DB{DB: sql.OpenDB(connector)}
	t.Cleanup(func() {
		if err := pg.Close(); err != nil {
			t.Error(err)
		}
	})
	return pg
}

func newAuthMemoryServer(t *testing.T) (*Server, *authFixtureStore) {
	t.Helper()
	store := &authFixtureStore{values: map[string]string{}}
	pg := openTestConnector(t, authFixtureConnector{store})
	key := []byte("test-only-auth-base-key-32-characters")
	return &Server{m: &Manager{pg: pg}, jwtKey: key, setupToken: deriveSetupToken(key)}, store
}

func setupTestMCP(t *testing.T, pg *db.DB, row *db.MCPServer) *db.MCPServer {
	t.Helper()
	row.Name = fmt.Sprintf("setup-%d", time.Now().UnixNano())
	if _, err := pg.SaveMCP(row); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := pg.DeleteMCP(row.ID); err != nil {
			t.Error(err)
		}
	})
	approved, err := pg.SetMCPApproval(row.ID, row.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	return approved
}

type mcpTestFixture struct {
	transport    string
	toolNames    []string
	call         func(string, map[string]any) (string, error)
	validHeaders func(http.Header) bool
}

func (fixture mcpTestFixture) serve(t *testing.T) *httptest.Server {
	t.Helper()
	messages := make(chan []byte)
	sse := fixture.transport == "sse"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fixture.validHeaders != nil && !fixture.validHeaders(r.Header) {
			t.Error("unexpected MCP request headers")
			http.Error(w, "invalid headers", http.StatusBadRequest)
			return
		}
		if sse && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "event: endpoint\ndata: /messages\n\n")
			w.(http.Flusher).Flush()
			for {
				select {
				case <-r.Context().Done():
					return
				case response := <-messages:
					fmt.Fprintf(w, "event: message\ndata: %s\n\n", response)
					w.(http.Flusher).Flush()
				}
			}
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var request struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Name      string
				Arguments map[string]any
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			http.Error(w, "invalid JSON-RPC request", http.StatusBadRequest)
			return
		}
		if request.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch request.Method {
		case "initialize":
			version := mcphttp.ProtocolVersion
			if sse {
				version = mcphttp.LegacySSEProtocolVersion
			}
			result = map[string]any{"protocolVersion": version, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "fixture", "version": "1"}}
		case "tools/list":
			tools := make([]map[string]any, 0, len(fixture.toolNames))
			for _, name := range fixture.toolNames {
				tools = append(tools, map[string]any{"name": name, "description": "fixture", "inputSchema": map[string]string{"type": "object"}})
			}
			result = map[string]any{"tools": tools}
		case "tools/call":
			if fixture.call == nil {
				t.Error("unexpected tools/call")
				http.Error(w, "no tool configured", http.StatusBadRequest)
				return
			}
			value, err := fixture.call(request.Params.Name, request.Params.Arguments)
			if err != nil {
				value = err.Error()
			}
			result = map[string]any{"content": []map[string]string{{"type": "text", "text": value}}, "isError": err != nil}
		default:
			t.Errorf("unexpected MCP method %q", request.Method)
			http.Error(w, "unknown method", http.StatusBadRequest)
			return
		}
		response, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
		if err != nil {
			t.Error(err)
			return
		}
		if sse {
			select {
			case messages <- response:
				w.WriteHeader(http.StatusAccepted)
			case <-r.Context().Done():
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(response)
	}))
	t.Cleanup(server.Close)
	return server
}

func openServerTestDB(t *testing.T) *db.DB {
	t.Helper()
	return openServerDBAt(t, testpg.RequireDSN(t))
}

func openIsolatedServerTestDB(t *testing.T, prefix string) *db.DB {
	t.Helper()
	return openServerDBAt(t, testpg.CreateTempDB(t, prefix))
}

func openServerDBAt(t *testing.T, dsn string) *db.DB {
	t.Helper()
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatalf("open server test database: %v", err)
	}
	t.Cleanup(func() {
		if err := pg.Close(); err != nil {
			t.Error(err)
		}
	})
	return pg
}

// NewManager resolves its database from the environment.
func newServerTestManager(t *testing.T, dir string) *Manager {
	t.Helper()
	useServerTestDSN(t)
	m, err := NewManager(dir, "")
	if err != nil {
		t.Fatalf("open server test manager: %v", err)
	}
	return m
}

func useServerTestDSN(t *testing.T) {
	t.Helper()
	t.Setenv(testpg.EnvDSN, testpg.RequireDSN(t))
}

func waitForCondition(t *testing.T, timeout time.Duration, description string, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", description)
		}
	}
}
