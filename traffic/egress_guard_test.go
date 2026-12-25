package traffic

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

func TestFormatAndParseProxyAuth(t *testing.T) {
	secret := []byte("unit-test-proxy-secret")
	raw := FormatProxyAuthURL("http://127.0.0.1:18080/base", 42, 7, secret)
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", raw, err)
	}
	if u.Scheme != "http" || u.Host != "127.0.0.1:18080" || u.Path != "/base" {
		t.Fatalf("URL parts not preserved: %+v", u)
	}
	pass, hasPass := u.User.Password()
	if !hasPass || u.User.Username() != "t42-i7" {
		t.Fatalf("unexpected userinfo: %v", u.User)
	}
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+pass))
	tid, iid, ok := ParseProxyAuth(basic, secret)
	if !ok || tid != 42 || iid != 7 {
		t.Fatalf("ParseProxyAuth = (%d, %d, %v), want (42, 7, true)", tid, iid, ok)
	}

	// Tampered signature, wrong secret, malformed user, and missing scheme must fail.
	tampered := "Basic " + base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":00"+pass[2:]))
	if _, _, ok := ParseProxyAuth(tampered, secret); ok {
		t.Fatal("accepted tampered HMAC")
	}
	if _, _, ok := ParseProxyAuth(basic, []byte("other-secret")); ok {
		t.Fatal("accepted wrong secret")
	}
	if _, _, ok := ParseProxyAuth(basic, nil); ok {
		t.Fatal("accepted empty secret")
	}
	if _, _, ok := ParseProxyAuth("Bearer "+encodedStub("t42-i7:"+pass), secret); ok {
		t.Fatal("accepted non-Basic auth scheme")
	}
	badUser := "t-1-i7"
	badHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte(badUser+":"+computeProxyHMAC(badUser, secret)))
	if _, _, ok := ParseProxyAuth(badHeader, secret); ok {
		t.Fatal("accepted negative taskID")
	}
}

func encodedStub(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

func TestEgressGuard_StripsProxyAuthBeforeUpstreamAndEnforcesCaps(t *testing.T) {
	var upstreamHits atomic.Int64
	var seenMu sync.Mutex
	var seenProxyAuth []string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		seenMu.Lock()
		seenProxyAuth = append(seenProxyAuth, r.Header.Get("Proxy-Authorization"))
		seenMu.Unlock()
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	upURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}

	tr, _ := startLoopbackTraffic(t)
	secret := []byte("layer5-hmac-secret")
	guard := NewEgressGuard(EgressPolicy{
		Burst:             3,
		RatePerSec:        100,
		SurfaceHardCap:    3,
		TaskHardCap:       5,
		MaxExtensions:     99,  // must clamp to 2
		MaxExtensionDelta: 999, // must clamp to 60
		AuthSecret:        secret,
		ScopeChecker: func(taskID int64, host string) error {
			if host == "blocked.example.invalid" {
				return errors.New("out of scope")
			}
			return nil
		},
	})
	tr.SetEgressGuard(guard)

	proxyAuthURL, err := url.Parse(FormatProxyAuthURL(tr.ProxyAddr(), 10, 20, secret))
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyAuthURL)}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}

	// First 3 requests succeed and upstream must never observe Proxy-Authorization.
	for i := range 3 {
		resp, err := client.Get(upstream.URL + "/probe")
		if err != nil {
			t.Fatalf("req %d: %v", i, err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("req %d status=%d, want 200", i, resp.StatusCode)
		}
	}
	seenMu.Lock()
	for i, val := range seenProxyAuth {
		if val != "" {
			seenMu.Unlock()
			t.Fatalf("upstream saw leaked Proxy-Authorization on req %d: %q", i, val)
		}
	}
	seenMu.Unlock()
	if upstreamHits.Load() != 3 {
		t.Fatalf("upstreamHits=%d, want 3", upstreamHits.Load())
	}

	// 4th request hits surface hard cap and is short-circuited before upstream.
	resp, err := client.Get(upstream.URL + "/probe")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get(controlHeader) != controlBudgetExceed {
		t.Fatalf("capped req got status=%d control=%q, want 429 %q", resp.StatusCode, resp.Header.Get(controlHeader), controlBudgetExceed)
	}
	if upstreamHits.Load() != 3 {
		t.Fatalf("short-circuited request leaked upstream: hits=%d", upstreamHits.Load())
	}

	// ExtendSurfaceBudget clamps delta to <= 60 and count to <= 2.
	granted, err := tr.ExtendSurfaceBudget(10, upURL.Hostname(), "/probe", 200)
	if err != nil || granted != 60 {
		t.Fatalf("1st extend = (%d, %v), want (60, nil)", granted, err)
	}
	granted, err = tr.ExtendSurfaceBudget(10, upURL.Hostname(), "/probe", 1)
	if err != nil || granted != 1 {
		t.Fatalf("2nd extend = (%d, %v), want (1, nil)", granted, err)
	}
	if _, err := tr.ExtendSurfaceBudget(10, upURL.Hostname(), "/probe", 1); !errors.Is(err, ErrExtensionLimitReached) {
		t.Fatalf("3rd extend err=%v, want ErrExtensionLimitReached", err)
	}

	// Per-task hard cap (5): 2 more requests on /other succeed, 3rd returns 429.
	for i := range 2 {
		r, err := client.Get(upstream.URL + "/other")
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("other req %d status=%d, want 200", i, r.StatusCode)
		}
	}
	r, err := client.Get(upstream.URL + "/other")
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Body.Close()
	if r.StatusCode != http.StatusTooManyRequests || r.Header.Get(controlHeader) != controlBudgetExceed {
		t.Fatalf("task-capped req got status=%d control=%q", r.StatusCode, r.Header.Get(controlHeader))
	}

	// Out-of-scope host is blocked with 429 + X-ARTEX-Control: scope-blocked.
	sr, err := client.Get("http://blocked.example.invalid/secret")
	if err != nil {
		t.Fatal(err)
	}
	_ = sr.Body.Close()
	if sr.StatusCode != http.StatusTooManyRequests || sr.Header.Get(controlHeader) != controlScopeBlocked {
		t.Fatalf("scope-blocked req got status=%d control=%q, want 429 %q", sr.StatusCode, sr.Header.Get(controlHeader), controlScopeBlocked)
	}

	// Verify CONNECT strips Proxy-Authorization and binds TLS flow identity.
	s := &sink{t: tr}
	cc := &mproxy.ConnContext{ClientConn: &mproxy.ClientConn{Tls: false}}
	authVal := "Basic " + base64.StdEncoding.EncodeToString([]byte("t99-i88:"+computeProxyHMAC("t99-i88", secret)))
	connectURL, _ := url.Parse("https://example.invalid:443")
	connectFlow := &mproxy.Flow{
		Request: &mproxy.Request{
			Method: http.MethodConnect,
			URL:    connectURL,
			Header: http.Header{"Proxy-Authorization": []string{authVal}},
		},
		ConnContext: cc,
	}
	s.Requestheaders(connectFlow)
	if got := connectFlow.Request.Header.Get("Proxy-Authorization"); got != "" {
		t.Fatalf("CONNECT failed to strip Proxy-Authorization: %q", got)
	}
	stored, ok := tr.connIdentity.Load(cc.ClientConn)
	if !ok || stored.(proxyIdentity) != (proxyIdentity{taskID: 99, intentID: 88}) {
		t.Fatalf("CONNECT failed to bind proxyIdentity: got (%v, %v)", stored, ok)
	}
}

func TestEgressGuard_UnconfiguredStillStripsProxyAuth(t *testing.T) {
	tr, _ := openTraffic(t)
	s := &sink{t: tr}
	u, _ := url.Parse("http://example.invalid/hello")
	f := &mproxy.Flow{
		Request: &mproxy.Request{
			Method: http.MethodGet,
			URL:    u,
			Header: http.Header{
				"Proxy-Authorization": []string{"Basic dGVzdDp0ZXN0"},
				"proxy-authorization": []string{"Basic bG93ZXI6bG93ZXI="},
			},
		},
	}
	s.Requestheaders(f)
	if f.Response != nil {
		t.Fatalf("unconfigured guard unexpectedly short-circuited: %+v", f.Response)
	}
	if len(f.Request.Header) != 0 {
		t.Fatalf("Proxy-Authorization headers not fully stripped: %v", f.Request.Header)
	}
}

func TestAsyncRecordFlushPreservesReadYourWritesAndDeleteHost(t *testing.T) {
	tr, _ := startLoopbackTraffic(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "async-body-%s", r.URL.Path)
	}))
	defer upstream.Close()
	upURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}

	proxyURL, err := url.Parse(tr.ProxyAddr())
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
	}
	defer client.CloseIdleConnections()

	const total = 20
	for i := range total {
		resp, err := client.Get(fmt.Sprintf("%s/item/%d", upstream.URL, i))
		if err != nil {
			t.Fatalf("GET %d: %v", i, err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
	}

	// Read-your-writes barrier through Search, Hosts, Get, Count.
	rows, err := tr.Search(upURL.Hostname(), 0, 100)
	if err != nil || len(rows) != total {
		t.Fatalf("Search got %d rows err=%v, want %d", len(rows), err, total)
	}
	hosts, err := tr.Hosts()
	if err != nil || len(hosts) != 1 || hosts[0].Count != total {
		t.Fatalf("Hosts = %+v err=%v", hosts, err)
	}
	reqText, respText, err := tr.Get(rows[0].ID)
	if err != nil || reqText == "" || respText == "" {
		t.Fatalf("Get(%s) failed: req=%q resp=%q err=%v", rows[0].ID, reqText, respText, err)
	}

	// Queue direct async writes and immediately DeleteHost: barrier must flush
	// pending writes before deleting so zero stale rows survive.
	const host = "flush-delete.example.invalid"
	s := &sink{t: tr}
	for i := range 25 {
		s.Response(newFlow(host, http.MethodGet, fmt.Sprintf("/r/%d", i), nil, []byte("queued")))
	}
	deleted, err := tr.DeleteHost(host)
	if err != nil || deleted != 25 {
		t.Fatalf("DeleteHost deleted=%d err=%v, want 25", deleted, err)
	}
	after, err := tr.Search(host, 0, 100)
	if err != nil || len(after) != 0 {
		t.Fatalf("expected 0 rows after DeleteHost, got %d err=%v", len(after), err)
	}

	// Enqueue right before Close to verify shutdown drains without racing DB close.
	const drainHost = "drain-close.example.invalid"
	for i := range 10 {
		s.Response(newFlow(drainHost, http.MethodGet, fmt.Sprintf("/d/%d", i), nil, []byte("drain")))
	}
	if err := tr.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
}

func TestEgressGuard_LRUEvictionClearTaskCrossIntentAndConnectScope(t *testing.T) {
	secret := []byte("lru-cross-intent-secret")
	g := NewEgressGuard(EgressPolicy{
		Burst:          10,
		RatePerSec:     100,
		SurfaceHardCap: 2,
		TaskHardCap:    100,
		AuthSecret:     secret,
		ScopeChecker: func(taskID int64, host string) error {
			if taskID == 5 && host == "forbidden.example.invalid" {
				return errors.New("out of scope")
			}
			return nil
		},
	})
	g.maxBuckets = 3

	// 1. Keyed by (taskID, host, skeleton): intent #1 and intent #2 share the SAME bucket,
	// so spawning a fresh intent without parent_ids CANNOT bypass the hard cap, and
	// ExtendSurfaceBudget(taskID, host, skeleton, delta) extends the live bucket for intent #2.
	for i := range 2 {
		if ok, _, msg := g.check(proxyIdentity{taskID: 1, intentID: 101}, "trap.example.invalid", "/play"); !ok {
			t.Fatalf("intent 101 req %d denied: %s", i, msg)
		}
	}
	if ok, reason, _ := g.check(proxyIdentity{taskID: 1, intentID: 102}, "trap.example.invalid", "/play"); ok || reason != controlBudgetExceed {
		t.Fatalf("fresh intent 102 bypassed surface hard cap: ok=%v reason=%q", ok, reason)
	}
	if granted, err := g.ExtendSurfaceBudget(1, "trap.example.invalid", "/play", 2); err != nil || granted != 2 {
		t.Fatalf("ExtendSurfaceBudget = (%d, %v), want (2, nil)", granted, err)
	}
	if ok, _, msg := g.check(proxyIdentity{taskID: 1, intentID: 102}, "trap.example.invalid", "/play"); !ok {
		t.Fatalf("intent 102 denied after ExtendSurfaceBudget: %s", msg)
	}

	// 2. LRU eviction: inserting more than maxBuckets (3) distinct buckets NEVER returns
	// permanent 429 "egress bucket table full".
	for i := range 10 {
		host := fmt.Sprintf("host-%d.example.invalid", i)
		if ok, _, msg := g.check(proxyIdentity{taskID: int64(10 + i), intentID: 1}, host, "/a"); !ok {
			t.Fatalf("bucket %d failed after capacity reached: %s", i, msg)
		}
	}
	g.mu.Lock()
	bucketLen := len(g.buckets)
	g.mu.Unlock()
	if bucketLen > g.maxBuckets {
		t.Fatalf("buckets len=%d exceeded maxBuckets=%d", bucketLen, g.maxBuckets)
	}

	// 3. ClearTask evicts all buckets & taskCounts for that task only.
	if ok, _, msg := g.check(proxyIdentity{taskID: 77, intentID: 1}, "keep.example.invalid", "/x"); !ok {
		t.Fatalf("task 77 setup: %s", msg)
	}
	if ok, _, msg := g.check(proxyIdentity{taskID: 88, intentID: 1}, "clear.example.invalid", "/y"); !ok {
		t.Fatalf("task 88 setup: %s", msg)
	}
	g.ClearTask(88)
	g.mu.Lock()
	_, has88Count := g.taskCounts[88]
	_, has77Count := g.taskCounts[77]
	_, has88Bucket := g.buckets[egressBucketKey{taskID: 88, host: "clear.example.invalid", skeleton: "/y"}]
	_, has77Bucket := g.buckets[egressBucketKey{taskID: 77, host: "keep.example.invalid", skeleton: "/x"}]
	g.mu.Unlock()
	if has88Count || has88Bucket {
		t.Fatalf("ClearTask(88) left stale state: count=%v bucket=%v", has88Count, has88Bucket)
	}
	if !has77Count || !has77Bucket {
		t.Fatalf("ClearTask(88) clobbered task 77: count=%v bucket=%v", has77Count, has77Bucket)
	}

	// 4. Inner TLS request with stray/invalid Proxy-Authorization keeps verified CONNECT connIdentity,
	// and CONNECT itself enforces ScopeChecker for taskID > 0 (blocking passthrough hosts too).
	tr, _ := openTraffic(t)
	tr.SetEgressGuard(g)
	s := &sink{t: tr}

	cc := &mproxy.ConnContext{ClientConn: &mproxy.ClientConn{Tls: false}}
	validAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("t5-i9:"+computeProxyHMAC("t5-i9", secret)))
	blockedConnectURL, _ := url.Parse("https://forbidden.example.invalid:443")
	blockedConnect := &mproxy.Flow{
		Request: &mproxy.Request{
			Method: http.MethodConnect,
			URL:    blockedConnectURL,
			Header: http.Header{"Proxy-Authorization": []string{validAuth}},
		},
		ConnContext: cc,
	}
	s.Requestheaders(blockedConnect)
	if blockedConnect.Response == nil || blockedConnect.Response.StatusCode != http.StatusTooManyRequests ||
		blockedConnect.Response.Header.Get(controlHeader) != controlScopeBlocked {
		t.Fatalf("CONNECT failed to enforce ScopeChecker: resp=%+v", blockedConnect.Response)
	}

	// Verified CONNECT followed by inner TLS request with invalid Proxy-Authorization must keep t5-i9.
	ccTLS := &mproxy.ConnContext{ClientConn: &mproxy.ClientConn{Tls: false}}
	okConnectURL, _ := url.Parse("https://allowed.example.invalid:443")
	s.Requestheaders(&mproxy.Flow{
		Request: &mproxy.Request{
			Method: http.MethodConnect,
			URL:    okConnectURL,
			Header: http.Header{"Proxy-Authorization": []string{validAuth}},
		},
		ConnContext: ccTLS,
	})
	ccTLS.ClientConn.Tls = true
	innerURL, _ := url.Parse("https://forbidden.example.invalid/inner")
	innerFlow := &mproxy.Flow{
		Request: &mproxy.Request{
			Method: http.MethodGet,
			URL:    innerURL,
			Header: http.Header{"Proxy-Authorization": []string{"Basic invalid-token"}},
		},
		ConnContext: ccTLS,
	}
	s.Requestheaders(innerFlow)
	// Because taskID=5 was preserved from CONNECT despite invalid inner header, ScopeChecker blocks forbidden host!
	if innerFlow.Response == nil || innerFlow.Response.Header.Get(controlHeader) != controlScopeBlocked {
		t.Fatalf("inner TLS request with invalid Proxy-Authorization lost CONNECT identity: resp=%+v", innerFlow.Response)
	}
}
