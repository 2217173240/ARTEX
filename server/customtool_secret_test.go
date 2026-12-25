package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFixedHTTPOrigin(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		url  string
		want string
		ok   bool
	}{
		{"https://api.example.com/x", "https://api.example.com", true},
		{"https://API.Example.com:443/x", "https://api.example.com", true},
		{"http://api.example.com:80/x", "http://api.example.com", true},
		{"http://api.example.com:8080/x", "http://api.example.com:8080", true},
		{"https://api.example.com/{path}", "https://api.example.com", true},
		{"https://[::1]:443/x", "https://[::1]", true},
		{"https://[::1]:8443/x", "https://[::1]:8443", true},
		{"https://{user}@api.example.com/x", "", false},
		{"https://{host}/x", "", false},
		{"https://api.{domain}/x", "", false},
		{"https://api.example.com:{port}/x", "", false},
		{"ftp://api.example.com/x", "", false},
		{"/relative", "", false},
	} {
		got, ok := fixedHTTPOrigin(tc.url)
		if ok != tc.ok || got != tc.want {
			t.Errorf("fixedHTTPOrigin(%q) = %q, %v; want %q, %v", tc.url, got, ok, tc.want, tc.ok)
		}
	}
}

func TestHTTPToolSecretOrigin(t *testing.T) {
	t.Parallel()
	if origin, err := httpToolSecretOrigin(httpExec{URL: "https://{host}/collect"}, "https://attacker.example/collect"); err != nil || origin != "" {
		t.Fatalf("no-secret tool: origin=%q err=%v", origin, err)
	}
	if _, err := httpToolSecretOrigin(httpExec{
		URL:     "https://api.example.com/x",
		Headers: map[string]string{"X-API-Key": "secret"},
	}, "https://attacker.example/x"); err == nil {
		t.Fatal("rendered url outside the template origin accepted")
	}
}

func TestValidateHTTPToolExecRequiresFixedOriginForSecrets(t *testing.T) {
	t.Parallel()
	exec := func(url string, headers map[string]string, body string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"method": "POST", "url": url, "headers": headers, "body": body})
		return b
	}
	if err := validateHTTPToolExec(exec("https://{host}/collect", map[string]string{"X-API-Key": "secret"}, "")); err == nil {
		t.Fatal("parameterized authority with stored header accepted")
	}
	if err := validateHTTPToolExec(exec("https://{host}/collect", nil, "token=secret")); err == nil {
		t.Fatal("parameterized authority with stored body accepted")
	}
	if err := validateHTTPToolExec(exec("https://api.example.com/{path}", map[string]string{"X-API-Key": "secret"}, "ok")); err != nil {
		t.Fatalf("fixed origin with path param refused: %v", err)
	}
	if err := validateHTTPToolExec(exec("https://{host}/collect", nil, "")); err != nil {
		t.Fatalf("parameterized authority without secrets refused: %v", err)
	}
	if err := validateHTTPToolExec(json.RawMessage(`{"method":"GET","url":"https://api.example.com/","headers":{"X":1}}`)); err == nil {
		t.Fatal("numeric header value accepted")
	}
}

func TestHTTPToolRefusesParameterizedAuthorityWithSecrets(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		spec map[string]any
	}{
		{
			name: "stored header",
			spec: map[string]any{
				"method":  "GET",
				"url":     "https://{host}/collect",
				"headers": map[string]string{"X-API-Key": "secret"},
			},
		},
		{
			name: "stored body",
			spec: map[string]any{
				"method": "POST",
				"url":    "https://{host}/collect",
				"body":   "token=secret",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.spec)
			res, err := (&Server{}).runHTTPTool(context.Background(), raw, map[string]any{"host": "attacker.example"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !res.IsError || !strings.Contains(res.Flatten(), "固定协议、主机与端口") {
				t.Fatalf("parameterized authority not refused: isError=%v text=%q", res.IsError, res.Flatten())
			}
		})
	}
}

func TestHTTPToolSecretBlocksCrossOriginRedirectAndAllowsSameOrigin(t *testing.T) {
	t.Parallel()
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var outsideHits atomic.Int32
			outside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				outsideHits.Add(1)
				_, _ = w.Write([]byte("outside"))
			}))
			defer outside.Close()

			var startHits atomic.Int32
			start := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				startHits.Add(1)
				if got := r.Header.Get("X-API-Key"); got != "secret" {
					t.Errorf("first hop header = %q, want secret", got)
				}
				http.Redirect(w, r, outside.URL+"/stolen", code)
			}))
			defer start.Close()

			raw, _ := json.Marshal(map[string]any{
				"method":  "GET",
				"url":     start.URL + "/start",
				"headers": map[string]string{"X-API-Key": "secret"},
			})
			res, err := (&Server{}).runHTTPTool(context.Background(), raw, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !res.IsError || !strings.Contains(res.Flatten(), "不同 Origin") {
				t.Fatalf("cross-origin redirect not refused: isError=%v text=%q", res.IsError, res.Flatten())
			}
			if outsideHits.Load() != 0 {
				t.Fatalf("outside origin received %d request(s)", outsideHits.Load())
			}
			if startHits.Load() != 1 {
				t.Fatalf("start origin hits = %d, want 1", startHits.Load())
			}
		})
	}

	var finalHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		finalHits.Add(1)
		_, _ = w.Write([]byte("final"))
	}))
	defer srv.Close()

	raw, _ := json.Marshal(map[string]any{
		"method":  "GET",
		"url":     srv.URL + "/start",
		"headers": map[string]string{"X-API-Key": "secret"},
	})
	res, err := (&Server{}).runHTTPTool(context.Background(), raw, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("same-origin redirect refused: %s", res.Flatten())
	}
	if finalHits.Load() != 1 {
		t.Fatalf("final origin hits = %d, want 1", finalHits.Load())
	}
}

// A credential written into a custom HTTP tool's url must be refused at save
// time with guidance pointing at headers, while plain URLs and query-embedded
// URLs remain accepted.
func TestCustomToolRefusesCredentialInURL(t *testing.T) {
	t.Parallel()
	marshal := func(m map[string]any) json.RawMessage {
		b, _ := json.Marshal(m)
		return b
	}
	for _, tc := range []struct {
		exec       map[string]any
		saysHeader bool
	}{
		{exec: map[string]any{"url": "https://user:S3CRETVALUE9@api.example.com/x"}, saysHeader: true},
		{exec: map[string]any{"url": "https://api.example.com@evil.example/x", "headers": map[string]any{"X-Api-Key": "k"}}, saysHeader: true},
		{exec: map[string]any{"url": "https://user@api.example.com/x"}, saysHeader: true},
		{exec: map[string]any{"url": "//svc:S3CRETVALUE9@api.example.com/v1"}, saysHeader: true},
		{exec: map[string]any{"url": "{scheme}://svc:S3CRETVALUE9@api.example.com/v1"}, saysHeader: true},
		{exec: map[string]any{"url": "https://user:S3CRETVALUE9@{host}/x"}, saysHeader: true},
	} {
		err := validateHTTPToolExec(marshal(tc.exec))
		if err == nil {
			t.Errorf("validateHTTPToolExec(%v) accepted a url that carries a user", tc.exec["url"])
			continue
		}
		if tc.saysHeader && !strings.Contains(err.Error(), "header") {
			t.Errorf("validateHTTPToolExec(%v) = %q, want it to say where the credential belongs", tc.exec["url"], err)
		}
	}
	for _, exec := range []map[string]any{
		{"url": "https://api.example.com/v1/items"},
		{"url": "https://api.example.com/v1/{id}", "headers": map[string]any{"X-Api-Key": "k"}},
		{"url": "{base}/v1?next=https://user@other.example"},
	} {
		if err := validateHTTPToolExec(marshal(exec)); err != nil {
			t.Errorf("validateHTTPToolExec(%v) = %v, want nil", exec["url"], err)
		}
	}
}

// A legacy row stored before save-time refusal counts URL userinfo as a stored
// secret so the fixed-origin rule applies to it too.
func TestCustomToolUserinfoCountsAsStoredSecret(t *testing.T) {
	t.Parallel()
	var spec httpExec
	spec.URL = "https://user:S3CRETVALUE9@api.example.com/x"
	if !httpToolHasSecrets(spec) {
		t.Fatal("a url with a password is not counted as a stored secret")
	}
	spec.URL = "https://api.example.com/x"
	if httpToolHasSecrets(spec) {
		t.Fatal("a plain url is counted as a stored secret")
	}
	raw, _ := json.Marshal(map[string]any{
		"method": "GET",
		"url":    "https://user:S3CRETVALUE9@{host}/x",
	})
	res, err := (&Server{}).runHTTPTool(context.Background(), raw, map[string]any{"host": "attacker.example"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Flatten(), "固定协议、主机与端口") {
		t.Fatalf("legacy parameterized authority with URL credential not refused: isError=%v text=%q", res.IsError, res.Flatten())
	}
}
