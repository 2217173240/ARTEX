// Package enrich is the engine-side (non-AI) asset auto-completion layer described
// in docs/资产模型与自动关联设计.md §5: an async worker pool that resolves domains
// (dnsx) and probes web assets (HTTP, through the recording proxy) and writes the
// results back into the asset graph — creating IP/port nodes, resolves/exposes
// edges, and filling attrs.dns / attrs.http. DNS is ungated; HTTP probing is gated
// by RoE (§5.2).
package enrich

import (
	"bufio"
	"html"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/httpsecurity"

	"github.com/miekg/dns"
	"github.com/projectdiscovery/dnsx/libs/dnsx"
	"golang.org/x/net/html/charset"
)

type jobKind int

const (
	jobDNS  jobKind = iota // resolve a domain
	jobHTTP                // probe a web asset (site)
)

type job struct {
	kind jobKind
	id   int64  // asset id (domain for DNS, site for HTTP)
	arg  string // host (DNS) or url (HTTP)
}

type coolEntry struct {
	key string
	ts  time.Time
}

// Engine owns the resolver, the proxy-routed HTTP client, and the worker pool.
// The resolver and workers are initialized lazily on the first enqueue call.
type Engine struct {
	as      *db.AssetStore
	resolv  *dnsx.DNSX
	proxyFn func() string
	workers int

	jobs      chan job
	coolMu    sync.Mutex
	cool      map[string]time.Time // bounded dedup/cooldown: "kind:id" -> last run
	coolOrder []coolEntry          // FIFO eviction queue (stale entries skipped on pop)
	coolHead  int
	mu        sync.Mutex
	started   bool
	isClosed  bool
	startOnce sync.Once
	wg        sync.WaitGroup
	closed    chan struct{}
}

const (
	cooldown           = 5 * time.Minute
	httpTimeout        = 12 * time.Second
	queueSize          = 1024
	maxCooldownEntries = 4096
	maxProbeBody       = 1 << 20 // bytes of a response body the HTTP probe reads
)

// New builds the engine without starting workers or initializing dnsx until
// the first job is enqueued. proxy() returns the recording-proxy address to
// route HTTP probes through (so they land in the traffic store), evaluated per
// request so the runtime traffic-capture toggle takes effect live; "" = direct.
// Returns a usable engine even if the resolver later fails to init (DNS becomes
// a no-op).
func New(as *db.AssetStore, proxy func() string, workers int) *Engine {
	if workers <= 0 {
		workers = 4
	}
	return &Engine{
		as:      as,
		proxyFn: proxy,
		workers: workers,
		jobs:    make(chan job, queueSize),
		cool:    make(map[string]time.Time),
		closed:  make(chan struct{}),
	}
}

// The validated route supplies both the proxy and its loopback policy for this request.
func buildClient(target string, proxy httpsecurity.ProxyURL) *http.Client {
	peer := target
	if !proxy.IsZero() {
		peer = proxy.String()
	}
	return httpsecurity.NewSafeClient(httpsecurity.TargetPolicy{
		Prefix:              "enrich",
		AllowLoopback:       httpsecurity.IsExplicitLoopbackURL(peer),
		Proxy:               proxy,
		InsecureSkipVerify:  true,
		DisableKeepAlives:   true,
		DialTimeout:         httpTimeout,
		TLSHandshakeTimeout: httpTimeout,
	}, httpTimeout, func(*http.Request, []*http.Request) error {
		// cap redirects; keep them within scope by re-checking at probe time
		return http.ErrUseLastResponse
	})
}

// ResolveDomain enqueues a DNS resolution for a domain asset (ungated). host is the
// FQDN. No-op for an empty engine.
func resolveDNSResolvers(raw, resolvConfPath string) (resolvers []string, disabled bool) {
	v := strings.TrimSpace(raw)
	switch strings.ToLower(v) {
	case "off", "none", "disabled":
		return nil, true
	case "", "auto":
		return readResolvConf(resolvConfPath), false
	}
	seen := map[string]struct{}{}
	for _, part := range strings.Split(v, ",") {
		entry := normalizeResolverAddr(part)
		if entry == "" {
			continue
		}
		if _, ok := seen[entry]; ok {
			continue
		}
		seen[entry] = struct{}{}
		resolvers = append(resolvers, entry)
	}
	return resolvers, false
}

func readResolvConf(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	seen := map[string]struct{}{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "nameserver" {
			continue
		}
		entry := normalizeResolverAddr(fields[1])
		if entry == "" {
			continue
		}
		if _, ok := seen[entry]; ok {
			continue
		}
		seen[entry] = struct{}{}
		out = append(out, entry)
	}
	return out
}

func normalizeResolverAddr(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if addr, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")); err == nil {
		return net.JoinHostPort(addr.Unmap().WithZone("").String(), "53")
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return net.JoinHostPort(ap.Addr().Unmap().WithZone("").String(), strconv.Itoa(int(ap.Port())))
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil || strings.TrimSpace(host) == "" || strings.TrimSpace(port) == "" {
		return ""
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return ""
	}
	return net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(p))
}

func (e *Engine) ResolveDomain(id int64, host string) { e.enqueue(job{jobDNS, id, host}) }

// ProbeSite enqueues an HTTP probe for a web-asset (site). rawURL is the site URL.
func (e *Engine) ProbeSite(id int64, rawURL string) { e.enqueue(job{jobHTTP, id, rawURL}) }

func (e *Engine) ensureStarted() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.isClosed {
		return false
	}
	e.startOnce.Do(func() {
		resolvers, explicitOff := resolveDNSResolvers(os.Getenv("ARTEX_DNS_RESOLVERS"), "/etc/resolv.conf")
		if explicitOff {
			log.Printf("[enrich] ARTEX_DNS_RESOLVERS 已显式关闭，DNS 解析停用")
		} else if len(resolvers) == 0 {
			log.Printf("[enrich] 未解析到可用 DNS 解析器（ARTEX_DNS_RESOLVERS / /etc/resolv.conf），DNS 解析停用")
		} else {
			resolv, err := dnsx.New(dnsx.Options{
				BaseResolvers: resolvers,
				MaxRetries:    3,
				QuestionTypes: []uint16{dns.TypeA, dns.TypeAAAA, dns.TypeCNAME},
				Timeout:       4 * time.Second,
			})
			if err != nil {
				log.Printf("[enrich] dnsx 初始化失败，DNS 解析停用：%v", err)
				resolv = nil
			}
			e.resolv = resolv
		}
		e.started = true
		for i := 0; i < e.workers; i++ {
			e.wg.Add(1)
			go e.worker()
		}
	})
	return true
}

func (e *Engine) enqueue(j job) {
	if e == nil || id0(j.id) || j.arg == "" {
		return
	}
	if !e.ensureStarted() {
		return
	}
	select {
	case e.jobs <- j:
	default: // queue full → drop (best-effort enrichment)
		log.Printf("[enrich] 队列已满，丢弃任务 kind=%d id=%d", j.kind, j.id)
	}
}

func id0(id int64) bool { return id <= 0 }

// Close stops the workers (idempotent).
func (e *Engine) Close() {
	if e == nil {
		return
	}
	e.mu.Lock()
	if !e.isClosed {
		e.isClosed = true
		close(e.closed)
	}
	e.mu.Unlock()
	e.wg.Wait()
}

func (e *Engine) worker() {
	defer e.wg.Done()
	for {
		select {
		case <-e.closed:
			return
		case j := <-e.jobs:
			if e.onCooldown(j) {
				continue
			}
			switch j.kind {
			case jobDNS:
				e.doDNS(j.id, j.arg)
			case jobHTTP:
				e.doHTTP(j.id, j.arg)
			}
		}
	}
}

// onCooldown returns true (skip) if this (kind,id) ran within the cooldown window.
// The map is bounded to maxCooldownEntries with O(1) amortized FIFO eviction.
func (e *Engine) onCooldown(j job) bool {
	key := strconv.Itoa(int(j.kind)) + ":" + itoa(j.id)
	now := time.Now()
	e.coolMu.Lock()
	defer e.coolMu.Unlock()
	if e.cool == nil {
		e.cool = make(map[string]time.Time)
	}
	if t, ok := e.cool[key]; ok && now.Sub(t) < cooldown {
		return true
	}
	if len(e.cool) >= maxCooldownEntries {
		e.evictCooldownLocked(now)
	}
	e.cool[key] = now
	e.coolOrder = append(e.coolOrder, coolEntry{key: key, ts: now})
	if e.coolHead > maxCooldownEntries && e.coolHead*2 >= len(e.coolOrder) {
		e.compactCooldownQueueLocked()
	}
	return false
}

func (e *Engine) evictCooldownLocked(now time.Time) {
	// Pop expired/oldest live entries from the FIFO queue in O(1) amortized time.
	for e.coolHead < len(e.coolOrder) && len(e.cool) >= maxCooldownEntries {
		entry := e.coolOrder[e.coolHead]
		e.coolOrder[e.coolHead] = coolEntry{}
		e.coolHead++
		cur, ok := e.cool[entry.key]
		if !ok || !cur.Equal(entry.ts) {
			continue // stale entry from an expired refresh or external deletion
		}
		delete(e.cool, entry.key)
	}
	if len(e.cool) < maxCooldownEntries {
		return
	}
	// Fallback only if entries were injected into e.cool without going through onCooldown.
	for k, ts := range e.cool {
		if now.Sub(ts) >= cooldown {
			delete(e.cool, k)
		}
	}
	for len(e.cool) >= maxCooldownEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, ts := range e.cool {
			if oldestKey == "" || ts.Before(oldestTime) {
				oldestKey = k
				oldestTime = ts
			}
		}
		if oldestKey == "" {
			break
		}
		delete(e.cool, oldestKey)
	}
}

func (e *Engine) compactCooldownQueueLocked() {
	remaining := copy(e.coolOrder, e.coolOrder[e.coolHead:])
	clear(e.coolOrder[remaining:])
	e.coolOrder = e.coolOrder[:remaining]
	e.coolHead = 0
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// ---- DNS ----

func (e *Engine) doDNS(id int64, host string) {
	if e.resolv == nil {
		return
	}
	data, err := e.resolv.QueryMultiple(host)
	if err != nil || data == nil || e.as == nil {
		return
	}
	ips := uniq(append(append([]string{}, data.A...), data.AAAA...))
	// Upsert resolved IPs into the asset store.
	for _, ip := range ips {
		_, _ = e.as.UpsertIP(db.UpsertIPReq{
			IP:           ip,
			BoundDomains: []string{host},
		})
	}
	// Record A records as subdomains if host looks like a subdomain.
	for _, a := range data.A {
		_, _ = e.as.UpsertSubdomain(db.UpsertSubdomainReq{
			Domain:      host,
			RecordType:  "A",
			RecordValue: []string{a},
		})
	}
	for _, aaaa := range data.AAAA {
		_, _ = e.as.UpsertSubdomain(db.UpsertSubdomainReq{
			Domain:      host,
			RecordType:  "AAAA",
			RecordValue: []string{aaaa},
		})
	}
	for _, cname := range data.CNAME {
		_, _ = e.as.UpsertSubdomain(db.UpsertSubdomainReq{
			Domain:      host,
			RecordType:  "CNAME",
			RecordValue: []string{cname},
		})
	}
}

// ---- HTTP probe ----

var reTitle = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

func (e *Engine) doHTTP(id int64, rawURL string) {
	u, err := httpsecurity.ValidateSafeEndpointURL("enrich", rawURL)
	if err != nil {
		return
	}
	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", "artex-enrich/1.0")
	var proxy httpsecurity.ProxyURL
	if e.proxyFn != nil {
		proxy, err = httpsecurity.ValidateOptionalProxyURL(e.proxyFn())
		if err != nil {
			return
		}
	}
	cli := buildClient(u.String(), proxy)
	defer cli.CloseIdleConnections()
	resp, err := cli.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	statusCode, contentLength, title := probeHTTPResponse(resp)
	if e.as == nil {
		return
	}
	_, _ = e.as.UpsertHTTPService(db.UpsertHTTPServiceReq{
		URL:           rawURL,
		StatusCode:    &statusCode,
		ContentLength: contentLength,
		PageTitle:     title,
	})
}

func probeHTTPResponse(resp *http.Response) (int, *int64, string) {
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxProbeBody))
	statusCode := resp.StatusCode
	contentLength := probedLength(resp.ContentLength, len(body), readErr)
	title := extractTitle(declaredToUTF8(body, resp.Header.Get("Content-Type")))
	return statusCode, contentLength, title
}

// probedLength returns the size of a probed body: the declared length when there
// is one, else the bytes read when they are the whole body. A body cut by the
// read cap or by an error has no known size, so it returns nil.
func probedLength(declared int64, read int, readErr error) *int64 {
	if declared >= 0 {
		return &declared
	}
	if readErr != nil || read >= maxProbeBody {
		return nil
	}
	n := int64(read)
	return &n
}

// declaredToUTF8 decodes a page the way a browser does: from its byte order
// mark, its Content-Type header or its <meta> tag, else as Windows-1252 when the
// title is not UTF-8.
func declaredToUTF8(body []byte, contentType string) []byte {
	enc, name, certain := charset.DetermineEncoding(body, contentType)
	if name == "utf-8" || name == "replacement" {
		return body
	}
	// windows-1252 is also the default for a page that declares nothing.
	if name == "windows-1252" && !certain && utf8.Valid(reTitle.Find(body)) {
		return body
	}
	out, err := enc.NewDecoder().Bytes(body)
	if err != nil {
		return body
	}
	return out
}

func extractTitle(body []byte) string {
	m := reTitle.FindSubmatch(body)
	if m == nil {
		return ""
	}
	// Replace invalid UTF-8 sequences and strip NUL bytes so PostgreSQL never
	// drops the whole asset upsert on legacy-encoded or malformed titles.
	title := strings.ToValidUTF8(html.UnescapeString(string(m[1])), "\uFFFD")
	return strings.TrimSpace(strings.ReplaceAll(title, "\x00", ""))
}

func uniq(in []string) []string {
	seen := map[string]struct{}{}
	out := in[:0]
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
