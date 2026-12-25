package server

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// GetSetting 对"键不存在"和"读取出错"的返回值只差一个 error：两种情况 value 都是
// 空串。密码相关的 handler 一旦把 error 当成"还没设置密码"，就会在数据库抖动期间
// 敞开初始化入口——authInit 会放行一个未认证请求去覆盖已有的管理员密码，
// authStatus 则会把前端直接送到 /setup 去照着做这件事。
//
// 这两个测试把 handler 的连接池关掉来制造读取失败，断言两处都 fail closed。
func TestAuthStatusFailsClosedWhenDataSourceUnavailable(t *testing.T) {
	m := newServerTestManager(t, t.TempDir())
	defer m.Close()
	// 关掉池子，让后续 GetSetting 返回 error 而不是 sql.ErrNoRows。
	if err := m.pg.Close(); err != nil {
		t.Fatal(err)
	}

	s := &Server{m: m}
	w := httptest.NewRecorder()
	s.authStatus(w, httptest.NewRequest("GET", "/api/auth/status", nil))

	if w.Code != 503 {
		t.Fatalf("status=%d want 503 (读失败被当成未初始化会把用户送去 /setup 覆盖密码); body=%s", w.Code, w.Body.String())
	}
	var payload struct {
		Initialized *bool `json:"initialized"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err == nil && payload.Initialized != nil {
		t.Fatalf("读失败时不应回答 initialized，得到 %v", *payload.Initialized)
	}
}

func TestAuthInitFailsClosedWhenDataSourceUnavailable(t *testing.T) {
	m := newServerTestManager(t, t.TempDir())
	defer m.Close()
	if err := m.pg.Close(); err != nil {
		t.Fatal(err)
	}

	s := &Server{m: m}
	w := httptest.NewRecorder()
	body := strings.NewReader(`{"password":"correct horse battery"}`)
	s.authInit(w, httptest.NewRequest("POST", "/api/auth/init", body))

	if w.Code != 503 {
		t.Fatalf("status=%d want 503 (读失败时放行会让未认证请求覆盖已有密码); body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "token") {
		t.Fatalf("读失败时不应签发 token: %s", w.Body.String())
	}
}

func TestValidatePassword(t *testing.T) {
	for _, tc := range []struct {
		name, pw string
		wantErr  bool
	}{
		{"空", "", true},
		{"七位", "1234567", true},
		{"八位", "12345678", false},
		{"八个汉字按字符数而非字节数计", "密码密码密码密码", false},
		{"三个汉字够 9 字节但只有 3 个字符", "密码强", true},
		{"72 字节", strings.Repeat("a", 72), false},
		{"73 字节超出 bcrypt 上限", strings.Repeat("a", 73), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := validatePassword(tc.pw); (got != "") != tc.wantErr {
				t.Fatalf("validatePassword(%q)=%q, wantErr=%v", tc.pw, got, tc.wantErr)
			}
		})
	}
}

func TestOriginValidationHardening(t *testing.T) {
	cases := []struct {
		name   string
		origin string
		host   string
		tls    bool
		want   bool
	}{
		{"same origin default http port", "http://example.com", "example.com:80", false, true},
		{"same origin default https port", "https://EXAMPLE.COM:443", "example.com", true, true},
		{"ipv6 default port", "http://[::1]", "[::1]:80", false, true},
		{"ipv6 explicit port", "http://[::1]:8787", "[::1]:8787", false, true},
		{"ipv6 dev port", "http://[::1]:3000", "[::1]:8787", false, true},
		{"port-only origin with empty host", "http://:80", "", false, false},
		{"port-only origin with port-only host", "http://:80", ":80", false, false},
		{"origin with path rejected", "http://example.com/evil", "example.com", false, false},
		{"origin with query rejected", "http://example.com?x=1", "example.com", false, false},
		{"origin with bare query rejected", "http://example.com?", "example.com", false, false},
		{"origin with fragment rejected", "http://example.com#frag", "example.com", false, false},
		{"origin with bare fragment rejected", "http://example.com#", "example.com", false, false},
		{"origin with userinfo rejected", "http://user@example.com", "example.com", false, false},
		{"dev origin with path rejected", "http://127.0.0.1:3000/path", "127.0.0.1:8787", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.Host = tc.host
			if tc.tls {
				r.TLS = &tls.ConnectionState{}
			}
			r.Header.Set("Origin", tc.origin)
			if got := allowedBrowserOrigin(r, tc.origin); got != tc.want {
				t.Errorf("allowedBrowserOrigin(%q, host=%q, tls=%v) = %v, want %v", tc.origin, tc.host, tc.tls, got, tc.want)
			}
		})
	}
}

func TestExtractTokenCaseInsensitiveBearer(t *testing.T) {
	cases := []struct {
		name   string
		header string
		cookie string
		want   string
	}{
		{"canonical Bearer", "Bearer tok123", "", "tok123"},
		{"lowercase bearer", "bearer tok123", "", "tok123"},
		{"uppercase BEARER", "BEARER tok123", "", "tok123"},
		{"mixed case with extra spaces", "  BeArEr   tok123  ", "", "tok123"},
		{"empty bearer does not fall back to cookie", "Bearer   ", "cookie-tok", ""},
		{"bare bearer does not fall back to cookie", "bearer", "cookie-tok", ""},
		{"invalid bearer overrides cookie", "bearer wrong", "cookie-tok", "wrong"},
		{"basic header falls back to cookie", "Basic dXNlcjpwYXNz", "cookie-tok", "cookie-tok"},
		{"basic header without cookie", "Basic tok123", "", ""},
		{"missing header falls back to cookie", "", "cookie-tok", "cookie-tok"},
		{"missing header and cookie", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/mcp", nil)
			if tc.header != "" {
				r.Header.Set("Authorization", tc.header)
			}
			if tc.cookie != "" {
				r.AddCookie(&http.Cookie{Name: "artex_token", Value: tc.cookie})
			}
			if got := extractToken(r); got != tc.want {
				t.Errorf("extractToken(%q) = %q, want %q", tc.header, got, tc.want)
			}
		})
	}

	// RFC 7235 case-insensitive Bearer with token also exempts non-cookie API mutations from CSRF origin checks,
	// while an empty Bearer header must not bypass CSRF.
	r := httptest.NewRequest(http.MethodPost, "http://localhost:8787/api/settings", nil)
	r.Header.Set("Origin", "https://attacker.test")
	r.Header.Set("Authorization", "bearer tok123")
	if !allowBrowserMutation(r) {
		t.Error("expected lowercase bearer token to be allowed for cross-origin API mutation")
	}
	r.Header.Set("Authorization", "bearer   ")
	if allowBrowserMutation(r) {
		t.Error("expected empty bearer header not to bypass CSRF origin check")
	}
}
