package traffic

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

func newHTMLFlow(host, path, uniqueText string, status int) *mproxy.Flow {
	body := fmt.Sprintf(
		`<!DOCTYPE html><html><head><title>%s</title></head><body><nav><ul><li><a href="/home">home</a></li><li><a href="/next">next</a></li></ul></nav><main><article><h1>%s</h1><p>%s</p></article></main></body></html>`,
		uniqueText, uniqueText, uniqueText,
	)
	f := newFlow(host, http.MethodGet, path, nil, []byte(body), withRespType("text/html; charset=utf-8"))
	f.Response.StatusCode = status
	return f
}

func TestSkeletonPath(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "/"},
		{"/", "/"},
		{"/api/users/12345", "/api/users/{id}"},
		{"/api/users/550e8400-e29b-41d4-a716-446655440000/profile", "/api/users/{uuid}/profile"},
		{"/api/blobs/0123456789abcdef0123456789abcdef", "/api/blobs/{hex}"},
		{"/api/items/2026-04-12", "/api/items/{date}"},
		{"/api/items/2026-04", "/api/items/{date}"},
		{"/api/items/2026-04-12T10:30:00Z", "/api/items/{date}"},
		{"/api/tok/aB3dE5gH7jK9mN1pQr", "/api/tok/{token}"},
		{"/api/tok/YWJjZGVmZ2hpamtsbW5vcA==", "/api/tok/{token}"},
		{"/a/b/a/b", "/a/b/{repeat}"},
		{"/calendar/2026/04/12", "/calendar/{id}/{repeat}"},
		{"/a/b/c/d/e/f", "/a/b/c/d/{...}"},
		{"/api/v1/auth-settings?debug=1#top", "/api/v1/auth-settings"},
	}
	for _, tc := range cases {
		if got := SkeletonPath(tc.in); got != tc.want {
			t.Errorf("SkeletonPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAntiHoneypot_MarkovCalendarTarpit(t *testing.T) {
	tr, _ := openTraffic(t)
	var mu sync.Mutex
	var hooked []TarpitSignal
	tr.SetTarpitHook(func(sig TarpitSignal) {
		mu.Lock()
		hooked = append(hooked, sig)
		mu.Unlock()
	})

	// Part A: Calendar date tarpit with unique Markov prose per page.
	calHost := "calendar.tarpit.invalid"
	for day := 1; day <= 30; day++ {
		path := fmt.Sprintf("/calendar/2026/01/%02d", day)
		marker := fmt.Sprintf("calmarkovtoken%02d", day)
		tr.record(newHTMLFlow(calHost, path, marker, http.StatusOK))
	}

	snaps := tr.SnapshotTelemetry(calHost)
	if len(snaps) != 1 || snaps[0].Skeleton != "/calendar/{id}/{repeat}" {
		t.Fatalf("unexpected calendar telemetry snapshots: %+v", snaps)
	}
	if !snaps[0].Tripped || snaps[0].BimodalDelta || snaps[0].GoodTuringP0 > plateauP0Threshold {
		t.Fatalf("calendar tarpit failed to trip plateau cleanly: %+v", snaps[0])
	}
	if !tr.IsTarpitTripped(calHost, "/calendar/{id}/{repeat}") {
		t.Fatal("expected calendar skeleton to be marked tripped")
	}
	if count, err := tr.Count(); err != nil || count != 30 {
		t.Fatalf("exchanges count = %d err=%v, want 30", count, err)
	}
	if tr.fts {
		earlyRows, err := tr.query(calHost, "", "calmarkovtoken01", 0, 10)
		if err != nil || len(earlyRows) != 1 {
			t.Fatalf("expected early calendar row indexed in FTS5, got %v err=%v", earlyRows, err)
		}
		lateRows, err := tr.query(calHost, "", "calmarkovtoken30", 0, 10)
		if err != nil || len(lateRows) != 0 {
			t.Fatalf("expected late calendar tarpit row shed from FTS5, got %v err=%v", lateRows, err)
		}
	}

	// Part B: Non-numeric sibling explosion under /wiki/<slug>.
	wikiHost := "wiki.tarpit.invalid"
	slugs := []string{
		"amber", "birch", "cedar", "delta", "ember", "frost", "grove", "haven",
		"ivory", "juniper", "kestrel", "lumen", "maple", "nectar", "ochre", "petal",
		"quartz", "ripple", "sable", "thistle", "umber", "velvet", "willow", "zephyr",
	}
	for i, slug := range slugs {
		marker := fmt.Sprintf("wikimarkovtoken%02d", i+1)
		tr.record(newHTMLFlow(wikiHost, "/wiki/"+slug, marker, http.StatusOK))
	}
	if !tr.IsTarpitTripped(wikiHost, "/wiki/{slug}") {
		t.Fatal("expected /wiki/{slug} to be tripped after sibling explosion")
	}
	if !tr.IsTarpitTripped(wikiHost, "/wiki/unseen-future-page") {
		t.Fatal("expected unseen sibling under exploded /wiki to report tripped")
	}
	if tr.fts {
		lateRows, err := tr.query(wikiHost, "", "wikimarkovtoken24", 0, 10)
		if err != nil || len(lateRows) != 0 {
			t.Fatalf("expected exploded wiki row shed from FTS5, got %v err=%v", lateRows, err)
		}
	}

	signals := tr.TrippedSignals()
	hasKind := func(host string, kind TarpitKind) bool {
		for _, s := range signals {
			if s.Host == host && s.Kind == kind {
				return true
			}
		}
		return false
	}
	if !hasKind(calHost, TarpitSkeletonPlateau) {
		t.Fatalf("missing skeleton_plateau signal for calendar host: %+v", signals)
	}
	if !hasKind(wikiHost, TarpitTemplateExplosion) {
		t.Fatalf("missing template_explosion signal for wiki host: %+v", signals)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(hooked) < 2 {
		t.Fatalf("expected tarpit hook to receive emitted signals, got %+v", hooked)
	}
}

func TestAntiHoneypot_TetrisAsymptoticJSONPlateau(t *testing.T) {
	tr, _ := openTraffic(t)
	host := "puzzle.tarpit.invalid"
	for move := 1; move <= 30; move++ {
		body := fmt.Sprintf(
			`{"board":[[%d,0,1],[0,%d,0]],"piece":{"kind":"T","x":%d,"y":%d},"score":%d,"level":%d,"next":"jsonplateautok%02d"}`,
			move%2, (move+1)%2, move%10, move/2, move*100, 1+move/5, move,
		)
		tr.record(newFlow(host, http.MethodPost, "/api/state/step", []byte(`{"move":"left"}`), []byte(body)))
	}

	snaps := tr.SnapshotTelemetry(host)
	if len(snaps) != 1 {
		t.Fatalf("expected 1 skeleton snapshot, got %+v", snaps)
	}
	s := snaps[0]
	if s.UniqueClusters != 1 || s.GoodTuringP0 != 0 || s.BimodalDelta || !s.Tripped {
		t.Fatalf("JSON asymptotic plateau did not trip as expected: %+v", s)
	}
	if !tr.IsTarpitTripped(host, "/api/state/step") {
		t.Fatal("expected /api/state/step to be tripped")
	}
	if tr.fts {
		early, err := tr.query(host, "", "jsonplateautok01", 0, 10)
		if err != nil || len(early) != 1 {
			t.Fatalf("expected early JSON row indexed in FTS5, got %v err=%v", early, err)
		}
		late, err := tr.query(host, "", "jsonplateautok30", 0, 10)
		if err != nil || len(late) != 0 {
			t.Fatalf("expected late JSON plateau row shed from FTS5, got %v err=%v", late, err)
		}
	}
}

func TestAntiHoneypot_LegitBlindSQLiBimodalShield(t *testing.T) {
	t.Run("boolean_length_interleaved", func(t *testing.T) {
		tr, _ := openTraffic(t)
		host := "bool-interleaved.example.invalid"
		falseBody := `<html><body><div class="result">err</div></body></html>`
		for i := 1; i <= 24; i++ {
			body := falseBody
			if i%2 == 0 {
				body = fmt.Sprintf(`<html><body><div class="result">%s%02d</div></body></html>`, strings.Repeat("A", 138), i)
			} else if i == 23 {
				body = `<html><body><div class="result">sqli23</div></body></html>`
			}
			tr.record(newFlow(host, http.MethodGet, "/search", nil, []byte(body), withRespType("text/html")))
		}
		snaps := tr.SnapshotTelemetry(host)
		if len(snaps) != 1 {
			t.Fatalf("expected 1 snapshot, got %+v", snaps)
		}
		if !snaps[0].BimodalDelta || snaps[0].Tripped {
			t.Fatalf("boolean blind SQLi oracle was falsely tripped: %+v", snaps[0])
		}
		if tr.IsTarpitTripped(host, "/search") {
			t.Fatal("boolean blind SQLi surface must not shed FTS5")
		}
		for _, sig := range tr.TrippedSignals() {
			if sig.Host == host && sig.Kind == TarpitSkeletonPlateau {
				t.Fatalf("unexpected skeleton_plateau signal on bimodal boolean oracle: %+v", sig)
			}
		}
		if tr.fts {
			rows, err := tr.query(host, "", "sqli23", 0, 10)
			if err != nil || len(rows) != 1 {
				t.Fatalf("expected blind SQLi exchange to remain indexed in FTS5, got %v err=%v", rows, err)
			}
		}
	})

	t.Run("boolean_length_sequential_blocks", func(t *testing.T) {
		tr, _ := openTraffic(t)
		host := "bool-seq.example.invalid"
		for i := 0; i < 12; i++ {
			body := fmt.Sprintf(`<html><body><p>%s%02d</p></body></html>`, strings.Repeat("X", 150), i)
			tr.record(newFlow(host, http.MethodGet, "/item", nil, []byte(body), withRespType("text/html")))
		}
		for i := 0; i < 12; i++ {
			body := fmt.Sprintf(`<html><body><p>no%02d</p></body></html>`, i)
			tr.record(newFlow(host, http.MethodGet, "/item", nil, []byte(body), withRespType("text/html")))
		}
		snaps := tr.SnapshotTelemetry(host)
		if len(snaps) != 1 || !snaps[0].BimodalDelta || snaps[0].Tripped {
			t.Fatalf("sequential boolean blind SQLi oracle was falsely tripped: %+v", snaps)
		}
	})

	t.Run("timing_oracle", func(t *testing.T) {
		tr, _ := openTraffic(t)
		host := "timing.example.invalid"
		for i := 0; i < 24; i++ {
			latMs := 5.0 + float64(i%3)
			if i%2 == 0 {
				latMs = 90.0 + float64(i%4)
			}
			f := newFlow(host, http.MethodGet, "/login", nil, []byte(`{"ok":true}`))
			tr.observeFlow(f, latMs)
		}
		snaps := tr.SnapshotTelemetry(host)
		if len(snaps) != 1 || !snaps[0].BimodalDelta || snaps[0].Tripped {
			t.Fatalf("timing blind SQLi oracle was falsely tripped: %+v", snaps)
		}
		for _, sig := range tr.TrippedSignals() {
			if sig.Host == host && sig.Kind == TarpitSkeletonPlateau {
				t.Fatalf("unexpected skeleton_plateau signal on timing oracle: %+v", sig)
			}
		}
	})
}

func TestTelemetry_CUSUMShiftAndAuthState(t *testing.T) {
	tr, _ := openTraffic(t)

	// Latency change-point shift.
	latHost := "latshift.example.invalid"
	for range 10 {
		tr.observeFlow(newFlow(latHost, http.MethodGet, "/api/check", nil, []byte(`{"ok":true}`)), 5.0)
	}
	for range 5 {
		tr.observeFlow(newFlow(latHost, http.MethodGet, "/api/check", nil, []byte(`{"ok":true}`)), 120.0)
	}
	snaps := tr.SnapshotTelemetry(latHost)
	if len(snaps) != 1 || !snaps[0].CUSUMShift {
		t.Fatalf("expected latency CUSUM shift, got %+v", snaps)
	}

	// Cluster change-point shift.
	clusHost := "clusshift.example.invalid"
	for range 8 {
		tr.observeFlow(newFlow(clusHost, http.MethodGet, "/portal", nil, []byte(`{"a":1,"b":2,"c":3}`)), 10.0)
	}
	for range 4 {
		tr.observeFlow(newFlow(clusHost, http.MethodGet, "/portal", nil, []byte(`<html><body><div><span>x</span><form><input></form></div></body></html>`), withRespType("text/html")), 10.0)
	}
	snaps = tr.SnapshotTelemetry(clusHost)
	if len(snaps) != 1 || !snaps[0].CUSUMShift {
		t.Fatalf("expected cluster CUSUM shift, got %+v", snaps)
	}

	// Auth stasis -> AuthChanged transition.
	authHost := "auth.example.invalid"
	for range 18 {
		f := newFlow(authHost, http.MethodGet, "/admin", nil, []byte(`{"error":"denied"}`))
		f.Response.StatusCode = http.StatusUnauthorized
		f.Response.Header.Set("WWW-Authenticate", `Basic realm="admin"`)
		tr.observeFlow(f, 8.0)
	}
	snaps = tr.SnapshotTelemetry(authHost)
	if len(snaps) != 1 || snaps[0].AuthChanged {
		t.Fatalf("expected AuthChanged=false during 401 stasis, got %+v", snaps)
	}
	foundStasis := false
	for _, sig := range tr.TrippedSignals() {
		if sig.Host == authHost && sig.Kind == TarpitAuthStasis {
			foundStasis = true
		}
	}
	if !foundStasis {
		t.Fatalf("expected auth_stasis signal, got %+v", tr.TrippedSignals())
	}

	okFlow := newFlow(authHost, http.MethodGet, "/admin", nil, []byte(`{"ok":true}`))
	okFlow.Response.StatusCode = http.StatusOK
	okFlow.Response.Header.Set("Set-Cookie", "sid=abc123")
	tr.observeFlow(okFlow, 8.0)
	snaps = tr.SnapshotTelemetry(authHost)
	if len(snaps) != 1 || !snaps[0].AuthChanged {
		t.Fatalf("expected AuthChanged=true after 401->200 Set-Cookie, got %+v", snaps)
	}
}

func TestTelemetry_HostMapBounded(t *testing.T) {
	tr, _ := openTraffic(t)
	host := "bounded.tarpit.invalid"
	// Use varied prefixes across 2500 distinct requests to confirm skeleton map stays capped.
	for i := 0; i < 2500; i++ {
		path := fmt.Sprintf("/p%02d/q%02d/r%02d/s%02d", i%15, (i/15)%15, (i/225)%15, i)
		tr.observeFlow(newFlow(host, http.MethodGet, path, nil, []byte(`{"v":1}`)), 1.0)
	}
	snaps := tr.SnapshotTelemetry(host)
	if len(snaps) > maxSkeletonsPerHost {
		t.Fatalf("skeleton map exceeded cap: got %d > %d", len(snaps), maxSkeletonsPerHost)
	}
}

func TestTelemetry_SignalRingBufferStillDispatchesHookPastCap(t *testing.T) {
	tr, _ := openTraffic(t)
	tr.telemetry.maxSignals = 4

	var mu sync.Mutex
	var dispatched []TarpitSignal
	tr.SetTarpitHook(func(sig TarpitSignal) {
		mu.Lock()
		dispatched = append(dispatched, sig)
		mu.Unlock()
	})

	for i := 1; i <= 7; i++ {
		tr.recordAndDispatchSignals([]TarpitSignal{{
			TaskID:   int64(i),
			Kind:     TarpitSkeletonPlateau,
			Host:     fmt.Sprintf("h%d.example.invalid", i),
			Skeleton: "/api",
			Probes:   20,
		}})
	}

	sigs := tr.TrippedSignals()
	if len(sigs) != 4 {
		t.Fatalf("signal ring buffer len=%d, want 4", len(sigs))
	}
	if sigs[0].TaskID != 4 || sigs[3].TaskID != 7 {
		t.Fatalf("signal ring buffer did not evict oldest cleanly: %+v", sigs)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(dispatched) != 7 {
		t.Fatalf("tarpitHook received %d signals, want all 7 even past cap", len(dispatched))
	}
}

func TestTelemetry_AuthStateIgnoresCookieRotationAndStatusFlips(t *testing.T) {
	tr, _ := openTraffic(t)
	host := "honeypot-auth.example.invalid"

	// 1. Rotating Set-Cookie value/Expires for the same cookie name must NOT trigger AuthChanged.
	for i := 1; i <= 5; i++ {
		f := newFlow(host, http.MethodGet, "/play", nil, []byte(`{"ok":true}`))
		f.Response.StatusCode = http.StatusOK
		f.Response.Header.Set("Set-Cookie", fmt.Sprintf("sid=rotating-val-%d; Path=/; Max-Age=%d", i, 60+i))
		tr.observeFlow(f, 5.0)
	}
	// 2. Arbitrary status class flips (200->404, 404->403, 403->500, 200->500) must NOT trigger AuthChanged.
	for _, code := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusInternalServerError, http.StatusOK, http.StatusNotFound} {
		f := newFlow(host, http.MethodGet, "/play", nil, []byte(`{"status":"flip"}`))
		f.Response.StatusCode = code
		tr.observeFlow(f, 5.0)
	}
	snaps := tr.SnapshotTelemetry(host)
	if len(snaps) != 1 || snaps[0].AuthChanged || snaps[0].AuthChangeCount != 0 {
		t.Fatalf("honeypot cookie rotation / status flip falsely triggered AuthChanged: %+v", snaps)
	}

	// 3. Brand-new Set-Cookie cookie NAME DOES trigger genuine auth elevation.
	newCookie := newFlow(host, http.MethodGet, "/play", nil, []byte(`{"role":"admin"}`))
	newCookie.Response.StatusCode = http.StatusOK
	newCookie.Response.Header.Set("Set-Cookie", "admin_session=tok1; Path=/")
	tr.observeFlow(newCookie, 5.0)
	snaps = tr.SnapshotTelemetry(host)
	if len(snaps) != 1 || !snaps[0].AuthChanged || snaps[0].AuthChangeCount != 1 {
		t.Fatalf("new Set-Cookie name failed to trigger AuthChanged: %+v", snaps)
	}

	// 4. Genuine 403 -> 200 transition DOES increment AuthChangeCount.
	deny := newFlow(host, http.MethodGet, "/play", nil, []byte(`{"err":"denied"}`))
	deny.Response.StatusCode = http.StatusForbidden
	tr.observeFlow(deny, 5.0)
	allow := newFlow(host, http.MethodGet, "/play", nil, []byte(`{"ok":"elevated"}`))
	allow.Response.StatusCode = http.StatusOK
	tr.observeFlow(allow, 5.0)
	snaps = tr.SnapshotTelemetry(host)
	if len(snaps) != 1 || snaps[0].AuthChangeCount != 2 {
		t.Fatalf("403->200 transition failed to increment AuthChangeCount to 2: %+v", snaps)
	}
}

func TestTelemetry_DiverseReconAnd404DoNotExplodeRoot(t *testing.T) {
	tr, _ := openTraffic(t)
	host404 := "recon404.example.invalid"
	for i := 1; i <= 25; i++ {
		f := newHTMLFlow(host404, fmt.Sprintf("/dir%d", i), "not found", http.StatusNotFound)
		tr.observeFlow(f, 3.0)
	}
	if tr.IsTarpitTripped(host404, "/{slug}") || tr.peekSkeleton(host404, "/admin") != "/admin" {
		t.Fatalf("404 directory recon falsely exploded root into /{slug}: peek=%q", tr.peekSkeleton(host404, "/admin"))
	}

	// 20 diverse 200 OK endpoints with distinct structural HTML/JSON must NOT explode "/".
	hostDiverse := "diverse.example.invalid"
	endpoints := []struct {
		path string
		ct   string
		body string
	}{
		{"/login", "text/html", `<html><body><form><input><button>login</button></form></body></html>`},
		{"/admin", "text/html", `<html><body><header><nav><a>x</a></nav></header><section><table><tr><td>1</td></tr></table></section></body></html>`},
		{"/api", "application/json", `{"version":1,"endpoints":["a","b"]}`},
		{"/health", "application/json", `{"status":"ok","uptime":42}`},
		{"/metrics", "application/json", `{"cpu":0.1,"mem":1024,"disk":99,"net":12}`},
		{"/profile", "text/html", `<html><body><main><aside><img></aside><dl><dt>u</dt><dd>1</dd></dl></main></body></html>`},
		{"/settings", "application/json", `{"theme":"dark","notifications":{"email":true,"sms":false}}`},
		{"/docs", "text/html", `<html><body><article><h1>d</h1><pre><code>x</code></pre><blockquote>q</blockquote></article></body></html>`},
		{"/billing", "application/json", `{"invoices":[{"id":1,"cents":500}],"currency":"USD"}`},
		{"/search", "text/html", `<html><body><search><input><datalist><option>a</option></datalist></search><ol><li>r</li></ol></body></html>`},
		{"/feed", "application/json", `{"posts":[{"author":"a","tags":["x"],"likes":2}],"cursor":"abc"}`},
		{"/upload", "text/html", `<html><body><fieldset><legend>u</legend><label><input></label><progress></progress></fieldset></body></html>`},
		{"/audit", "application/json", `{"events":[{"ts":1,"actor":"u","action":"login","ip":"1.2.3.4"}]}`},
		{"/roles", "application/json", `{"roles":{"admin":["r","w"],"guest":["r"]},"default":"guest"}`},
		{"/webhooks", "application/json", `{"hooks":[{"url":"https://a","secret_set":true,"retries":3}]}`},
		{"/tokens", "text/html", `<html><body><details><summary>t</summary><ul><li><code>k</code></li></ul></details><footer>f</footer></body></html>`},
		{"/export", "application/json", `{"job_id":"j1","format":"csv","columns":["a","b"],"ready":false}`},
		{"/import", "text/html", `<html><body><dialog><form><textarea></textarea><select><option>1</option></select></form></dialog></body></html>`},
		{"/alerts", "application/json", `{"alerts":[{"sev":"high","ack":false,"rule":{"id":9}}]}`},
		{"/status", "text/html", `<html><body><figure><figcaption>s</figcaption><meter></meter><time>now</time></figure></body></html>`},
	}
	for _, ep := range endpoints {
		f := newFlow(hostDiverse, http.MethodGet, ep.path, nil, []byte(ep.body), withRespType(ep.ct))
		f.Response.StatusCode = http.StatusOK
		tr.observeFlow(f, 5.0)
	}
	if tr.IsTarpitTripped(hostDiverse, "/{slug}") || tr.peekSkeleton(hostDiverse, "/new-endpoint") != "/new-endpoint" {
		t.Fatalf("20 diverse endpoints falsely exploded root into /{slug}: peek=%q", tr.peekSkeleton(hostDiverse, "/new-endpoint"))
	}
}

func TestTelemetry_PerTaskIsolationIntentAttributionAndClearTask(t *testing.T) {
	tr, _ := openTraffic(t)
	host := "shared.example.invalid"

	// Task 1 trips skeleton_plateau on /api/play.
	for range 20 {
		tr.observeFlowWithIdentity(
			newFlow(host, http.MethodGet, "/api/play", nil, []byte(`{"score":9900}`)),
			proxyIdentity{taskID: 1, intentID: 10}, 5.0,
		)
	}
	if !tr.IsTarpitTrippedForTask(1, host, "/api/play") {
		t.Fatal("expected Task 1 /api/play to be tripped")
	}
	if tr.IsTarpitTrippedForTask(2, host, "/api/play") {
		t.Fatal("Task 2 inherited Task 1 tripped state on shared host")
	}
	if len(tr.TrippedSignalsForTask(2)) != 0 {
		t.Fatalf("Task 2 inherited Task 1 signals: %+v", tr.TrippedSignalsForTask(2))
	}

	// Same task, two concurrent intents (intent 21 on /trap, intent 22 on /admin with auth elevation).
	tr.observeFlowWithIdentity(newFlow(host, http.MethodGet, "/trap", nil, []byte(`{"x":1}`)), proxyIdentity{taskID: 2, intentID: 21}, 5.0)
	f401 := newFlow(host, http.MethodGet, "/admin", nil, []byte(`{"err":"no"}`))
	f401.Response.StatusCode = http.StatusUnauthorized
	tr.observeFlowWithIdentity(f401, proxyIdentity{taskID: 2, intentID: 22}, 5.0)
	f200 := newFlow(host, http.MethodGet, "/admin", nil, []byte(`{"ok":true}`))
	f200.Response.StatusCode = http.StatusOK
	tr.observeFlowWithIdentity(f200, proxyIdentity{taskID: 2, intentID: 22}, 5.0)

	d21 := tr.TakeIntentTelemetry(2, 21)
	if len(d21) != 1 || d21[0].Skeleton != "/trap" || d21[0].AuthChanges != 0 {
		t.Fatalf("intent 21 telemetry polluted by concurrent intent 22: %+v", d21)
	}
	d22 := tr.TakeIntentTelemetry(2, 22)
	if len(d22) != 1 || d22[0].Skeleton != "/admin" || d22[0].AuthChanges != 1 {
		t.Fatalf("intent 22 telemetry mismatch: %+v", d22)
	}

	// ClearTask(1) removes Task 1 telemetry/signals while leaving Task 2 intact.
	tr.ClearTask(1)
	if len(tr.SnapshotTelemetryForTask(1, host)) != 0 || len(tr.TrippedSignalsForTask(1)) != 0 {
		t.Fatalf("ClearTask(1) left stale telemetry/signals")
	}
	if len(tr.SnapshotTelemetryForTask(2, host)) != 2 {
		t.Fatalf("ClearTask(1) clobbered Task 2 telemetry: %+v", tr.SnapshotTelemetryForTask(2, host))
	}
}
