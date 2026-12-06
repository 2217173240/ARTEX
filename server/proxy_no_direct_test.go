package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPToolProxyValidationRejectsInvalidURLAndPreservesSecrets(t *testing.T) {
	t.Parallel()

	badRaw := json.RawMessage(`{"method":"GET","url":"https://example.com/a","proxy":"http://alice:super-secret@proxy host:8080"}`)
	err := validateHTTPToolExec(badRaw)
	if err == nil {
		t.Fatal("expected validateHTTPToolExec to reject malformed proxy URL")
	}
	if !strings.Contains(err.Error(), errCustomToolInvalidProxy) {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(err.Error(), "super-secret") || strings.Contains(err.Error(), "alice") {
		t.Fatalf("error leaked proxy credentials: %v", err)
	}

	validCases := []string{
		`{"method":"GET","url":"https://example.com/a"}`,
		`{"method":"GET","url":"https://example.com/a","proxy":"http://127.0.0.1:8080"}`,
		`{"method":"GET","url":"https://example.com/a","proxy":"socks5://alice:pass@127.0.0.1:1080"}`,
	}
	for _, raw := range validCases {
		if err := validateHTTPToolExec(json.RawMessage(raw)); err != nil {
			t.Fatalf("validateHTTPToolExec(%s) unexpected error: %v", raw, err)
		}
	}
}

func TestProxySaveTestAndInterceptToggleEndpoints(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v) - skipping", err)
	}
	t.Cleanup(func() {
		empty := ""
		_ = m.SetWebSearch(false, defaultWebSearchBackend, nil, nil, &empty)
		_ = m.Close()
	})

	td := t.TempDir()
	s := New(context.Background(), m, td, td, td)
	h := s.Handler()
	token, err := signAdminJWTForTest(t, s)
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}

	doJSON := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Custom HTTP tool creation rejects invalid proxy without leaking credentials.
	rec := doJSON(http.MethodPost, "/api/tools/custom", `{
		"key":"r63_bad_proxy_http",
		"description":"bad proxy fixture",
		"kind":"http",
		"exec":{"method":"GET","url":"https://example.com/ok","proxy":"http://alice:super-secret@proxy host:8080"},
		"schema":{"type":"object","properties":{"q":{"type":"string"}}}
	}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /api/tools/custom status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "super-secret") {
		t.Fatalf("custom tool response leaked credentials: %s", rec.Body.String())
	}

	// 2. WebSearch SetWebSearch / PUT /api/settings / POST /api/settings/web-search/test reject invalid proxy without credential leaks.
	badProxy := "http://alice:top-secret@bad proxy:8080"
	if err := m.SetWebSearch(true, "ddgs", nil, nil, &badProxy); err == nil || !strings.Contains(err.Error(), errInvalidWebSearchProxy.Error()) {
		t.Fatalf("SetWebSearch = %v, want %v", err, errInvalidWebSearchProxy)
	}
	rec = doJSON(http.MethodPut, "/api/settings", `{"web_search_enabled":true,"web_search_proxy":"socks5://alice:top-secret@bad proxy:1080"}`)
	if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), "top-secret") {
		t.Fatalf("PUT /api/settings status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = doJSON(http.MethodPost, "/api/settings/web-search/test", `{"web_search_backend":"ddgs","web_search_proxy":"http://alice:top-secret@bad proxy:8080"}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "top-secret") {
		t.Fatalf("POST /api/settings/web-search/test status=%d body=%s", rec.Code, rec.Body.String())
	}
	var testResp struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &testResp); err != nil {
		t.Fatalf("unmarshal testWebSearch: %v", err)
	}
	if testResp.OK || !strings.Contains(testResp.Error, errInvalidWebSearchProxy.Error()) {
		t.Fatalf("testWebSearch = %+v, want ok=false with invalid proxy message", testResp)
	}

	// 3. Unparsable legacy proxy fails closed in WebSearchOpts instead of dropping to direct egress.
	m.mu.Lock()
	origOn, origBackend, origProxy := m.webSearchOn, m.webSearchBackend, m.webSearchProxy
	m.webSearchOn = true
	m.webSearchBackend = "ddgs"
	m.webSearchProxy = "://broken-legacy-proxy"
	m.mu.Unlock()
	opts := m.WebSearchOpts()
	m.mu.Lock()
	m.webSearchOn, m.webSearchBackend, m.webSearchProxy = origOn, origBackend, origProxy
	m.mu.Unlock()
	if opts.Enabled {
		t.Fatalf("expected WebSearchOpts.Enabled=false on unparsable proxy, got %+v", opts)
	}

	// 4. Toggling missing intercept rule returns 404 rather than 200 ok.
	rec = doJSON(http.MethodPost, "/api/tasks/999999/intercept-rules/888888/toggle", `{"enabled":true}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST toggle missing rule status=%d body=%s, want 404", rec.Code, rec.Body.String())
	}
}
