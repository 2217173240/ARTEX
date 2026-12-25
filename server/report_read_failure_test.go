package server

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

type failingReportStats struct {
	countsErr error
}

func (f failingReportStats) CountsByType() (map[string]int, error) {
	return nil, f.countsErr
}

func (f failingReportStats) CountsByTypeForTask(int64) (map[string]int, error) {
	return nil, f.countsErr
}

type emptyReportConnector struct{}

func (emptyReportConnector) Connect(context.Context) (driver.Conn, error) { return emptyReportConn{}, nil }
func (emptyReportConnector) Driver() driver.Driver                        { return emptyReportDriver{} }

type emptyReportDriver struct{}

func (emptyReportDriver) Open(string) (driver.Conn, error) { return nil, errors.New("use connector") }

type emptyReportConn struct{}

func (emptyReportConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unsupported") }
func (emptyReportConn) Close() error                        { return nil }
func (emptyReportConn) Begin() (driver.Tx, error)           { return nil, errors.New("unsupported") }
func (emptyReportConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return &emptyFixtureRows{}, nil
}

// A failed asset-statistics read must fail loudly on /api/report (HTTP 500)
// and in rule-mode fallbackChat rather than silently reporting zero assets.
func TestReportAndFallbackChatFailLoudlyOnStatsError(t *testing.T) {
	sqlDB := sql.OpenDB(emptyReportConnector{})
	t.Cleanup(func() { _ = sqlDB.Close() })
	pg := &db.DB{DB: sqlDB}
	task := &Task{
		ID:          "9",
		ExpID:       19,
		Description: "report stats test",
		Goal:        "goal",
		Store:       pg.Exploration(19),
	}
	s := &Server{
		m: &Manager{
			pg:     pg,
			tasks:  map[string]*Task{"9": task},
			active: "9",
		},
		reportStats: failingReportStats{countsErr: errors.New("asset stats unavailable")},
	}

	t.Run("getReport returns 500", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/report?task=9", nil)
		rec := httptest.NewRecorder()
		s.getReport(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("fallbackChat reports unavailable instead of zero assets", func(t *testing.T) {
		msg := s.fallbackChat(context.Background(), task, "status")
		if strings.Contains(msg, "资产 0") || !strings.Contains(msg, "暂时无法读取") {
			t.Fatalf("fallbackChat on stats failure = %q, want unavailable message", msg)
		}
	})
}
