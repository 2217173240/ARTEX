package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/traffic"
)

func TestGetTrafficStripsGlobalProxyCredentials(t *testing.T) {
	tr, err := traffic.Open(t.TempDir(), ":0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })

	get := func(m *Manager) string {
		t.Helper()
		w := httptest.NewRecorder()
		(&Server{m: m}).getTraffic(w, httptest.NewRequest(http.MethodGet, "/api/traffic", nil))
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "gp-secret") {
			t.Fatalf("GET /api/traffic: HTTP %d or proxy password leaked: %s", w.Code, w.Body.String())
		}
		var body struct {
			Proxy string `json:"proxy"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Proxy
	}

	const gp = "http://user:gp-secret@lab-proxy:8080"
	if got := get(&Manager{traffic: tr, globalProxy: gp}); got != "http://lab-proxy:8080" {
		t.Fatalf("capture off: proxy = %q, want http://lab-proxy:8080", got)
	}
	if got := get(&Manager{traffic: tr}); got != "" {
		t.Fatalf("capture off, no global proxy: proxy = %q, want empty", got)
	}
	for _, invalid := range []string{
		"http://lab-proxy:8080/?token=gp-secret",
		"proxy:gp-secret@lab-proxy",
	} {
		if got := get(&Manager{traffic: tr, globalProxy: invalid}); got != "" {
			t.Fatal("traffic status displayed an invalid stored proxy")
		}
	}
	if got := get(&Manager{traffic: tr, globalProxy: gp, trafficOn: true}); got != tr.ProxyAddr() {
		t.Fatalf("capture on: proxy = %q, want recording proxy %q", got, tr.ProxyAddr())
	}
}
