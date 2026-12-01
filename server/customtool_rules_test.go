package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
)

func TestCustomToolTestEndpointAppliesRules(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("explicit isolated ARTEX_PG_DSN required")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	marker := "panel-test-marker-r59"
	rule, err := d.CreateInterceptRule("test-endpoint deny", "tool_input", "string", marker, "deny",
		"the test endpoint is forbidden", 50, true, true, 60, "deny")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteInterceptRule(rule.ID) })

	ic := intercept.New(d)
	s := &Server{m: &Manager{pg: d, dir: t.TempDir(), interceptor: ic}}

	callTest := func(payload string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, "/api/tools/custom/test", bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.pgTestCustomTool(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	for _, tc := range []struct{ name, kind, exec string }{
		{"command", "command", `{"command":"echo ` + marker + `"}`},
		{"script", "script", `{"code":"print('` + marker + `')"}`},
		{"http", "http", `{"url":"http://127.0.0.1:1/` + marker + `"}`},
	} {
		code, out := callTest(`{"kind":"` + tc.kind + `","exec":` + tc.exec + `}`)
		if code != 200 || out["is_error"] != true || !strings.Contains(strings.ToLower(strings.TrimSpace(out["output"].(string))), "the test endpoint is forbidden") {
			t.Fatalf("%s: code=%d out=%v, want rule refusal", tc.name, code, out)
		}
	}

	var status, source, reason string
	if err := d.QueryRow(`SELECT status, decision_source, reason FROM intercept_pending WHERE tool_name='test' AND tool_input->>'command' = $1 ORDER BY id DESC LIMIT 1`, "echo "+marker).Scan(&status, &source, &reason); err != nil {
		t.Fatalf("denied test call left no audit row: %v", err)
	}
	if status != "denied" || source != "rule" || reason != "the test endpoint is forbidden" {
		t.Fatalf("audit row = %q/%q/%q, want denied/rule/the test endpoint is forbidden", status, source, reason)
	}

	code, out := callTest(`{"kind":"command","exec":{"command":"echo allowed-marker-r59"}}`)
	if code != 200 || out["is_error"] != false || !strings.Contains(out["output"].(string), "allowed-marker-r59") {
		t.Fatalf("allowed call failed: code=%d out=%v", code, out)
	}
}
