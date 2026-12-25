package traffic

import (
	"bytes"
	"container/list"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultSurfaceBurst   = 30
	defaultSurfaceRate    = 5.0
	defaultSurfaceHardCap = 60
	hardMaxExtensions     = 2
	hardMaxExtensionDelta = 60
	maxGuardBuckets       = 16384

	controlHeader        = "X-ARTEX-Control"
	controlBudgetExceed  = "budget-exceeded"
	controlScopeBlocked  = "scope-blocked"
)

// ErrExtensionLimitReached indicates a surface has exhausted its maximum
// allowed budget extensions.
var ErrExtensionLimitReached = errors.New("surface budget extension limit reached")

// EgressPolicy configures Layer 5 per-surface budgets, token-bucket rate
// limits, per-task caps, HMAC worker attribution, and scope enforcement.
type EgressPolicy struct {
	Burst             int
	RatePerSec        float64
	SurfaceHardCap    int
	TaskHardCap       int
	MaxExtensions     int
	MaxExtensionDelta int
	AuthSecret        []byte
	ScopeChecker      func(taskID int64, host string) error
}

type proxyIdentity struct {
	taskID   int64
	intentID int64
}

type egressBucketKey struct {
	taskID   int64
	host     string
	skeleton string
}

type egressBucket struct {
	key            egressBucketKey
	tokens         float64
	lastRefill     time.Time
	lastSeen       time.Time
	requests       int
	hardCap        int
	extensionsUsed int
	lruElem        *list.Element
}

// EgressGuard enforces per-worker proxy attribution, scope checks, per-surface
// rate limits/hard caps, and per-task total egress caps.
type EgressGuard struct {
	policy     EgressPolicy
	now        func() time.Time
	maxBuckets int

	mu         sync.Mutex
	buckets    map[egressBucketKey]*egressBucket
	lru        *list.List // front = most recently used, back = eviction candidate
	taskCounts map[int64]int
}

// NewEgressGuard constructs an EgressGuard with safe defaults and hard upper
// clamps on extension counts (<= 2) and extension deltas (<= 60).
func NewEgressGuard(policy EgressPolicy) *EgressGuard {
	p := policy
	if p.Burst <= 0 {
		p.Burst = defaultSurfaceBurst
	}
	if p.RatePerSec <= 0 {
		p.RatePerSec = defaultSurfaceRate
	}
	if p.SurfaceHardCap <= 0 {
		p.SurfaceHardCap = defaultSurfaceHardCap
	}
	if p.MaxExtensions <= 0 || p.MaxExtensions > hardMaxExtensions {
		p.MaxExtensions = hardMaxExtensions
	}
	if p.MaxExtensionDelta <= 0 || p.MaxExtensionDelta > hardMaxExtensionDelta {
		p.MaxExtensionDelta = hardMaxExtensionDelta
	}
	p.AuthSecret = bytes.Clone(policy.AuthSecret)
	return &EgressGuard{
		policy:     p,
		now:        time.Now,
		maxBuckets: maxGuardBuckets,
		buckets:    make(map[egressBucketKey]*egressBucket),
		lru:        list.New(),
		taskCounts: make(map[int64]int),
	}
}

// ClearTask removes all per-surface buckets and per-task request counters for
// taskID so completed/deleted tasks never accumulate unbounded memory.
func (g *EgressGuard) ClearTask(taskID int64) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for k, b := range g.buckets {
		if k.taskID == taskID {
			if b.lruElem != nil && g.lru != nil {
				g.lru.Remove(b.lruElem)
				b.lruElem = nil
			}
			delete(g.buckets, k)
		}
	}
	delete(g.taskCounts, taskID)
}

// ClearTask releases all per-task Layer 4 telemetry and Layer 5 EgressGuard
// state for taskID.
func (t *Traffic) ClearTask(taskID int64) {
	if t == nil {
		return
	}
	if g := t.EgressGuard(); g != nil {
		g.ClearTask(taskID)
	}
	t.clearTaskTelemetry(taskID)
}

func (g *EgressGuard) evictIfFullLocked() {
	capLimit := g.maxBuckets
	if capLimit <= 0 {
		capLimit = maxGuardBuckets
	}
	for len(g.buckets) >= capLimit {
		if g.lru != nil {
			if back := g.lru.Back(); back != nil {
				victim := back.Value.(*egressBucket)
				g.lru.Remove(back)
				victim.lruElem = nil
				delete(g.buckets, victim.key)
				continue
			}
		}
		// Fallback if lru list was uninitialized.
		var oldestKey egressBucketKey
		var oldestTime time.Time
		first := true
		for k, b := range g.buckets {
			if first || b.lastSeen.Before(oldestTime) {
				oldestKey = k
				oldestTime = b.lastSeen
				first = false
			}
		}
		if first {
			break
		}
		delete(g.buckets, oldestKey)
	}
}

func (g *EgressGuard) touchLocked(b *egressBucket, now time.Time) {
	b.lastSeen = now
	if g.lru == nil {
		g.lru = list.New()
	}
	if b.lruElem == nil {
		b.lruElem = g.lru.PushFront(b)
	} else {
		g.lru.MoveToFront(b.lruElem)
	}
}

// SetEgressGuard installs or clears (nil) the Layer 5 EgressGuard on Traffic.
func (t *Traffic) SetEgressGuard(g *EgressGuard) {
	if t == nil {
		return
	}
	t.egressGuard.Store(g)
}

// EgressGuard returns the currently installed EgressGuard, or nil if disabled.
func (t *Traffic) EgressGuard() *EgressGuard {
	if t == nil {
		return nil
	}
	return t.egressGuard.Load()
}

// ExtendSurfaceBudget extends the hard request cap for (taskID, host, skeleton)
// on the installed EgressGuard, clamped to max 2 extensions and <= 60 per grant.
func (t *Traffic) ExtendSurfaceBudget(taskID int64, host, skeleton string, delta int) (int, error) {
	g := t.EgressGuard()
	if g == nil {
		return 0, errors.New("egress guard not configured")
	}
	return g.ExtendSurfaceBudget(taskID, host, skeleton, delta)
}

// ExtendSurfaceBudget extends the hard request cap for (taskID, host, skeleton).
// Grants are strictly clamped in Go to max 2 extensions and <= 60 requests each.
func (g *EgressGuard) ExtendSurfaceBudget(taskID int64, host, skeleton string, delta int) (int, error) {
	if g == nil {
		return 0, errors.New("egress guard not configured")
	}
	if delta <= 0 {
		return 0, errors.New("extension delta must be positive")
	}
	granted := min(delta, g.policy.MaxExtensionDelta)
	h := normalizeTelemetryHost(host)
	skel := normalizeGuardSkeleton(skeleton)
	key := egressBucketKey{taskID: taskID, host: h, skeleton: skel}
	now := g.now()

	g.mu.Lock()
	defer g.mu.Unlock()
	b := g.buckets[key]
	if b == nil {
		g.evictIfFullLocked()
		b = &egressBucket{
			key:        key,
			tokens:     float64(g.policy.Burst),
			lastRefill: now,
			hardCap:    g.policy.SurfaceHardCap,
		}
		g.buckets[key] = b
	}
	g.touchLocked(b, now)
	if b.extensionsUsed >= g.policy.MaxExtensions {
		return 0, ErrExtensionLimitReached
	}
	b.extensionsUsed++
	b.hardCap += granted
	return granted, nil
}

// check evaluates scope, per-task cap, per-surface hard cap, and token bucket.
// On denial it returns the X-ARTEX-Control reason and a concise message.
func (g *EgressGuard) check(id proxyIdentity, host, skeleton string) (allowed bool, controlReason, message string) {
	h := normalizeTelemetryHost(host)
	skel := normalizeGuardSkeleton(skeleton)

	// Scope check runs outside g.mu so callbacks never deadlock or stall peers.
	if g.policy.ScopeChecker != nil {
		if err := g.policy.ScopeChecker(id.taskID, h); err != nil {
			return false, controlScopeBlocked, fmt.Sprintf("ARTEX containment: host %s blocked by scope policy", h)
		}
	}

	key := egressBucketKey{taskID: id.taskID, host: h, skeleton: skel}
	now := g.now()

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.policy.TaskHardCap > 0 && g.taskCounts[id.taskID] >= g.policy.TaskHardCap {
		return false, controlBudgetExceed, fmt.Sprintf("ARTEX containment: task %d egress cap reached", id.taskID)
	}
	b := g.buckets[key]
	if b == nil {
		g.evictIfFullLocked()
		b = &egressBucket{
			key:        key,
			tokens:     float64(g.policy.Burst),
			lastRefill: now,
			hardCap:    g.policy.SurfaceHardCap,
		}
		g.buckets[key] = b
	} else {
		if elapsed := now.Sub(b.lastRefill).Seconds(); elapsed > 0 {
			b.tokens += elapsed * g.policy.RatePerSec
			if b.tokens > float64(g.policy.Burst) {
				b.tokens = float64(g.policy.Burst)
			}
		}
		b.lastRefill = now
	}
	g.touchLocked(b, now)
	if b.requests >= b.hardCap {
		return false, controlBudgetExceed, fmt.Sprintf("ARTEX containment: surface budget exceeded for %s%s", h, skel)
	}
	if b.tokens < 1.0 {
		return false, controlBudgetExceed, fmt.Sprintf("ARTEX containment: surface rate limit exceeded for %s%s", h, skel)
	}
	b.tokens -= 1.0
	b.requests++
	g.taskCounts[id.taskID]++
	return true, "", ""
}

func normalizeGuardSkeleton(skeleton string) string {
	skeleton = strings.TrimSpace(skeleton)
	if skeleton == "" {
		return "/"
	}
	return SkeletonPath(skeleton)
}

// FormatProxyAuthURL embeds per-worker HMAC proxy credentials
// (t<taskID>-i<intentID>:<hexhmac>) into proxyAddr while preserving scheme,
// host, port, and path.
func FormatProxyAuthURL(proxyAddr string, taskID, intentID int64, secret []byte) string {
	raw := strings.TrimSpace(proxyAddr)
	if raw == "" || len(secret) == 0 {
		return proxyAddr
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return proxyAddr
	}
	user := fmt.Sprintf("t%d-i%d", taskID, intentID)
	macHex := computeProxyHMAC(user, secret)
	u.User = url.UserPassword(user, macHex)
	return u.String()
}

// ParseProxyAuth validates a Basic Proxy-Authorization header signed with secret
// using constant-time hmac.Equal and extracts taskID and intentID.
func ParseProxyAuth(header string, secret []byte) (taskID, intentID int64, ok bool) {
	if len(secret) == 0 {
		return 0, 0, false
	}
	scheme, encoded, found := strings.Cut(strings.TrimSpace(header), " ")
	if !found || !strings.EqualFold(scheme, "Basic") {
		return 0, 0, false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return 0, 0, false
	}
	user, macHex, found := strings.Cut(string(decoded), ":")
	if !found || user == "" || macHex == "" {
		return 0, 0, false
	}
	gotMAC, err := hex.DecodeString(macHex)
	if err != nil {
		return 0, 0, false
	}
	expectedMAC := computeProxyHMACBytes(user, secret)
	if !hmac.Equal(gotMAC, expectedMAC) {
		return 0, 0, false
	}
	taskID, intentID, ok = parseProxyUser(user)
	return taskID, intentID, ok
}

func computeProxyHMAC(user string, secret []byte) string {
	return hex.EncodeToString(computeProxyHMACBytes(user, secret))
}

func computeProxyHMACBytes(user string, secret []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(user))
	return mac.Sum(nil)
}

func parseProxyUser(user string) (taskID, intentID int64, ok bool) {
	if !strings.HasPrefix(user, "t") {
		return 0, 0, false
	}
	taskPart, intentPart, found := strings.Cut(user[1:], "-i")
	if !found || taskPart == "" || intentPart == "" {
		return 0, 0, false
	}
	tid, err := strconv.ParseInt(taskPart, 10, 64)
	if err != nil || tid < 0 {
		return 0, 0, false
	}
	iid, err := strconv.ParseInt(intentPart, 10, 64)
	if err != nil || iid < 0 {
		return 0, 0, false
	}
	return tid, iid, true
}

func stripProxyAuth(h http.Header) {
	if h == nil {
		return
	}
	h.Del("Proxy-Authorization")
	for k := range h {
		if strings.EqualFold(k, "Proxy-Authorization") {
			delete(h, k)
		}
	}
}

func getProxyAuthHeader(h http.Header) string {
	if h == nil {
		return ""
	}
	if v := h.Get("Proxy-Authorization"); v != "" {
		return v
	}
	for k, vals := range h {
		if strings.EqualFold(k, "Proxy-Authorization") && len(vals) > 0 {
			return vals[0]
		}
	}
	return ""
}
