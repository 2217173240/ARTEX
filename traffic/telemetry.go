package traffic

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"math/bits"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

// TarpitKind classifies structural/statistical tarpit or anomaly signals.
type TarpitKind string

const (
	TarpitTemplateExplosion TarpitKind = "template_explosion"
	TarpitSkeletonPlateau   TarpitKind = "skeleton_plateau"
	TarpitHighVelRepeat     TarpitKind = "high_vel_repeat"
	TarpitAuthStasis        TarpitKind = "auth_stasis"
	TarpitCUSUMShift        TarpitKind = "cusum_shift"
)

// SurfaceTelemetry is an immutable snapshot of per-(task, host, skeleton) metrics.
type SurfaceTelemetry struct {
	TaskID          int64     `json:"task_id,omitempty"`
	Host            string    `json:"host"`
	Skeleton        string    `json:"skeleton"`
	Probes          int       `json:"probes"`
	WindowProbes    int       `json:"window_probes"`
	UniqueClusters  int       `json:"unique_clusters"`
	SingletonCount  int       `json:"singleton_count"`
	GoodTuringP0    float64   `json:"good_turing_p0"`
	BimodalDelta    bool      `json:"bimodal_delta"`
	BimodalHits     int       `json:"bimodal_hits"`
	CUSUMShift      bool      `json:"cusum_shift"`
	CUSUMShiftCount int       `json:"cusum_shift_count"`
	AuthChanged     bool      `json:"auth_changed"`
	AuthChangeCount int       `json:"auth_change_count"`
	VelocityRPS     float64   `json:"velocity_rps"`
	Tripped         bool      `json:"tripped"`
	LastSimHash     uint64    `json:"last_simhash"`
	LastSeen        time.Time `json:"last_seen"`
}

// IntentSurfaceDelta reports telemetry observed specifically for requests
// attributed to one (taskID, intentID) pair so concurrent workers on the same
// host never pollute each other's verified-gain accounting.
type IntentSurfaceDelta struct {
	Host        string
	Skeleton    string
	Probes      int
	NewSkeleton bool
	AuthChanges int
	BimodalHits int
	CUSUMShifts int
	Tripped     bool
	Snapshot    SurfaceTelemetry
}

// TarpitSignal reports a newly detected tarpit or shift condition.
type TarpitSignal struct {
	TaskID       int64      `json:"task_id,omitempty"`
	Kind         TarpitKind `json:"kind"`
	Host         string     `json:"host"`
	Skeleton     string     `json:"skeleton"`
	Probes       int        `json:"probes"`
	GoodTuringP0 float64    `json:"good_turing_p0"`
	VelocityRPS  float64    `json:"velocity_rps"`
	Detail       string     `json:"detail"`
	At           time.Time  `json:"at"`
}

const (
	telemetryShardCount      = 64
	maxHostsPerShard         = 1024
	maxSkeletonsPerHost      = 2048
	maxParentPrefixesPerHost = 512
	siblingExplosionLimit    = 16
	maxTrackedSiblings       = 64
	maxCookieNamesPerSurface = 64
	maxTrackedIntents        = 4096
	maxRecordedSignals       = 4096
	telemetryWindowSize      = 64
	maxClustersPerSurface    = 128
	simhashBodyLimit         = 16 * 1024
	simhashHammingThreshold  = 3
	maxSkeletonDepth         = 4
	overflowSkeleton         = "/{overflow}"

	plateauMinSamples    = 16
	plateauP0Threshold   = 0.15
	highVelRPSThreshold  = 10.0
	bimodalMinCluster    = 4
	bimodalMinLenGap     = 20.0
	bimodalMinLatencyGap = 40.0
	cusumMinBaseline     = 5
	cusumClusterShiftRun = 3
)

var (
	skelNumericRe  = regexp.MustCompile(`^\d+$`)
	skelISODateRe  = regexp.MustCompile(`^\d{4}-(?:0[1-9]|1[0-2])(?:-(?:0[1-9]|[12]\d|3[01])(?:[T _].*)?)?$`)
	skelUUIDRe     = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	skelHexRe      = regexp.MustCompile(`^[0-9a-fA-F]{16,}$`)
	skelLongTokRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{24,}$`)
	skelB64CharsRe = regexp.MustCompile(`^[A-Za-z0-9_=-]{16,}$`)
)

// SkeletonPath collapses high-cardinality structural segments, detects Heritrix
// repeating path patterns (e.g. a/b/a/b), and caps path depth at 4. It is
// telemetry-only and does not alter db.TemplatePath.
func SkeletonPath(rawPath string) string {
	segs := normalizedSkeletonSegments(rawPath)
	if len(segs) == 0 {
		return "/"
	}
	return "/" + strings.Join(segs, "/")
}

func normalizedSkeletonSegments(rawPath string) []string {
	if i := strings.IndexAny(rawPath, "?#"); i >= 0 {
		rawPath = rawPath[:i]
	}
	if rawPath == "" || rawPath == "/" {
		return nil
	}
	parts := strings.Split(rawPath, "/")
	segs := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		segs = append(segs, normalizeSegment(p))
	}
	if len(segs) == 0 {
		return nil
	}
	segs = collapseHeritrixRepeat(segs)
	if len(segs) > maxSkeletonDepth {
		segs = append(segs[:maxSkeletonDepth], "{...}")
	}
	return segs
}

func normalizeSegment(seg string) string {
	if isPlaceholderSegment(seg) {
		return seg
	}
	switch {
	case skelISODateRe.MatchString(seg):
		return "{date}"
	case skelNumericRe.MatchString(seg):
		return "{id}"
	case skelUUIDRe.MatchString(seg):
		return "{uuid}"
	case skelHexRe.MatchString(seg):
		return "{hex}"
	case skelLongTokRe.MatchString(seg), looksBase64Like(seg):
		return "{token}"
	default:
		return seg
	}
}

func isPlaceholderSegment(seg string) bool {
	return len(seg) >= 3 && seg[0] == '{' && seg[len(seg)-1] == '}'
}

func looksBase64Like(seg string) bool {
	if !skelB64CharsRe.MatchString(seg) {
		return false
	}
	if strings.HasSuffix(seg, "=") {
		return true
	}
	var hasLower, hasUpper, hasDigit bool
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		switch {
		case c >= 'a' && c <= 'z':
			hasLower = true
		case c >= 'A' && c <= 'Z':
			hasUpper = true
		case c >= '0' && c <= '9':
			hasDigit = true
		}
	}
	return hasLower && hasUpper && hasDigit
}

// collapseHeritrixRepeat collapses contiguous repeating sub-slices (e.g. a/b/a/b
// or {id}/{id}/{id}) into prefix/{repeat}.
func collapseHeritrixRepeat(segs []string) []string {
	n := len(segs)
	for period := 1; period <= n/2; period++ {
		for start := 0; start+2*period <= n; start++ {
			match := true
			for k := 0; k < period; k++ {
				if segs[start+k] != segs[start+period+k] {
					match = false
					break
				}
			}
			if match {
				out := make([]string, 0, start+period+1)
				out = append(out, segs[:start+period]...)
				out = append(out, "{repeat}")
				return out
			}
		}
	}
	return segs
}

type signalKey struct {
	taskID   int64
	kind     TarpitKind
	host     string
	skeleton string
}

type taskHostKey struct {
	taskID int64
	host   string
}

type intentKey struct {
	taskID   int64
	intentID int64
}

type intentSurfaceKey struct {
	host     string
	skeleton string
}

type intentTracker struct {
	lastSeen time.Time
	surfaces map[intentSurfaceKey]*IntentSurfaceDelta
}

type telemetryStore struct {
	shards [telemetryShardCount]telemetryShard
	hook   atomic.Pointer[func(TarpitSignal)]

	signalsMu  sync.Mutex
	signals    []TarpitSignal
	signalSeen map[signalKey]struct{}
	maxSignals int

	intentMu sync.Mutex
	intents  map[intentKey]*intentTracker
}

type telemetryShard struct {
	mu    sync.Mutex
	hosts map[taskHostKey]*hostTelemetry
}

type hostTelemetry struct {
	lastSeen time.Time
	surfaces map[string]*surfaceState
	siblings map[string]*siblingTracker
}

type siblingTracker struct {
	seen     map[string]uint64
	exploded bool
}

type simCluster struct {
	id   uint32
	hash uint64
}

type telemetrySample struct {
	at         time.Time
	clusterID  uint32
	respLen    int
	respTimeMs float64
}

type surfaceState struct {
	taskID   int64
	host     string
	skeleton string
	probes   int
	lastSeen time.Time
	lastHash uint64

	ring       [telemetryWindowSize]telemetrySample
	ringPos    int
	ringCount  int
	clusters   []simCluster
	nextClust  uint32
	uniqueClus int
	singletons int
	p0         float64
	velocity   float64

	bimodal         bool
	bimodalHits     int
	cusumShift      bool
	cusumShiftCount int
	tripped         bool

	latSamples int
	latMean    float64
	latPos     float64
	latNeg     float64

	baseCluster    uint32
	baseClusterRun int
	altClusterRun  int

	sawAuthChallenge bool
	hasCookieInit    bool
	seenCookieNames  map[string]struct{}
	lastStatus       int
	authChanged      bool
	authChangeCount  int

	emitted map[TarpitKind]struct{}
}

func normalizeTelemetryHost(raw string) string {
	return strings.ToLower(strings.TrimSpace(hostOnly(raw)))
}

func (ts *telemetryStore) shardFor(taskID int64, host string) *telemetryShard {
	var h uint64 = 14695981039346656037
	var tid = uint64(taskID)
	for i := 0; i < 8; i++ {
		h ^= uint64(byte(tid >> (8 * i)))
		h *= 1099511628211
	}
	for i := 0; i < len(host); i++ {
		h ^= uint64(host[i])
		h *= 1099511628211
	}
	return &ts.shards[h%telemetryShardCount]
}

// SetTarpitHook installs a callback invoked whenever a new TarpitSignal fires.
// The callback runs outside shard locks and may safely inspect Traffic telemetry.
func (t *Traffic) SetTarpitHook(fn func(TarpitSignal)) {
	if t == nil {
		return
	}
	if fn == nil {
		t.telemetry.hook.Store(nil)
		return
	}
	t.telemetry.hook.Store(&fn)
}

func (t *Traffic) clearTaskTelemetry(taskID int64) {
	if t == nil {
		return
	}
	for i := range t.telemetry.shards {
		sh := &t.telemetry.shards[i]
		sh.mu.Lock()
		for k := range sh.hosts {
			if k.taskID == taskID {
				delete(sh.hosts, k)
			}
		}
		sh.mu.Unlock()
	}

	t.telemetry.intentMu.Lock()
	for k := range t.telemetry.intents {
		if k.taskID == taskID {
			delete(t.telemetry.intents, k)
		}
	}
	t.telemetry.intentMu.Unlock()

	t.telemetry.signalsMu.Lock()
	if len(t.telemetry.signals) > 0 {
		kept := t.telemetry.signals[:0]
		for _, sig := range t.telemetry.signals {
			if sig.TaskID == taskID {
				delete(t.telemetry.signalSeen, signalKey{taskID: sig.TaskID, kind: sig.Kind, host: sig.Host, skeleton: sig.Skeleton})
				continue
			}
			kept = append(kept, sig)
		}
		// Zero trailing references so GC can reclaim strings.
		for i := len(kept); i < len(t.telemetry.signals); i++ {
			t.telemetry.signals[i] = TarpitSignal{}
		}
		t.telemetry.signals = kept
	}
	t.telemetry.signalsMu.Unlock()
}

// SnapshotTelemetryForTask returns a deterministic snapshot of all surfaces
// tracked for (taskID, host).
func (t *Traffic) SnapshotTelemetryForTask(taskID int64, host string) []SurfaceTelemetry {
	if t == nil {
		return nil
	}
	h := normalizeTelemetryHost(host)
	if h == "" {
		return nil
	}
	sh := t.telemetry.shardFor(taskID, h)
	sh.mu.Lock()
	ht := sh.hosts[taskHostKey{taskID: taskID, host: h}]
	if ht == nil || len(ht.surfaces) == 0 {
		sh.mu.Unlock()
		return nil
	}
	out := make([]SurfaceTelemetry, 0, len(ht.surfaces))
	for _, s := range ht.surfaces {
		out = append(out, s.snapshot())
	}
	sh.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Skeleton < out[j].Skeleton })
	return out
}

// SnapshotTelemetry returns a deterministic snapshot of all surfaces tracked for
// host across tasks (preferring unattributed taskID=0 entries when queried by
// legacy/unit-test callers, or all tasks matching host).
func (t *Traffic) SnapshotTelemetry(host string) []SurfaceTelemetry {
	if t == nil {
		return nil
	}
	h := normalizeTelemetryHost(host)
	if h == "" {
		return nil
	}
	var out []SurfaceTelemetry
	for i := range t.telemetry.shards {
		sh := &t.telemetry.shards[i]
		sh.mu.Lock()
		for k, ht := range sh.hosts {
			if k.host != h || ht == nil {
				continue
			}
			for _, s := range ht.surfaces {
				out = append(out, s.snapshot())
			}
		}
		sh.mu.Unlock()
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TaskID != out[j].TaskID {
			return out[i].TaskID < out[j].TaskID
		}
		return out[i].Skeleton < out[j].Skeleton
	})
	return out
}

// TakeIntentTelemetry atomically retrieves and clears the per-surface telemetry
// deltas observed for (taskID, intentID).
func (t *Traffic) TakeIntentTelemetry(taskID, intentID int64) []IntentSurfaceDelta {
	if t == nil || taskID <= 0 || intentID <= 0 {
		return nil
	}
	k := intentKey{taskID: taskID, intentID: intentID}
	t.telemetry.intentMu.Lock()
	tr := t.telemetry.intents[k]
	delete(t.telemetry.intents, k)
	t.telemetry.intentMu.Unlock()
	if tr == nil || len(tr.surfaces) == 0 {
		return nil
	}
	out := make([]IntentSurfaceDelta, 0, len(tr.surfaces))
	for _, d := range tr.surfaces {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Host != out[j].Host {
			return out[i].Host < out[j].Host
		}
		return out[i].Skeleton < out[j].Skeleton
	})
	return out
}

// TrippedSignalsForTask returns a copy of distinct tarpit/anomaly signals
// emitted for taskID.
func (t *Traffic) TrippedSignalsForTask(taskID int64) []TarpitSignal {
	if t == nil {
		return nil
	}
	t.telemetry.signalsMu.Lock()
	defer t.telemetry.signalsMu.Unlock()
	var out []TarpitSignal
	for _, sig := range t.telemetry.signals {
		if sig.TaskID == taskID {
			out = append(out, sig)
		}
	}
	return out
}

// TrippedSignals returns a copy of all distinct tarpit/anomaly signals emitted so far.
func (t *Traffic) TrippedSignals() []TarpitSignal {
	if t == nil {
		return nil
	}
	t.telemetry.signalsMu.Lock()
	defer t.telemetry.signalsMu.Unlock()
	if len(t.telemetry.signals) == 0 {
		return nil
	}
	out := make([]TarpitSignal, len(t.telemetry.signals))
	copy(out, t.telemetry.signals)
	return out
}

// IsTarpitTrippedForTask reports whether (taskID, host, skeleton) (or raw path
// resolving to an exploded skeleton on that task+host) has tripped tarpit shedding.
func (t *Traffic) IsTarpitTrippedForTask(taskID int64, host, skeleton string) bool {
	if t == nil {
		return false
	}
	h := normalizeTelemetryHost(host)
	if h == "" {
		return false
	}
	sh := t.telemetry.shardFor(taskID, h)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	ht := sh.hosts[taskHostKey{taskID: taskID, host: h}]
	if ht == nil {
		return false
	}
	if s := ht.surfaces[skeleton]; s != nil && s.tripped {
		return true
	}
	resolved := ht.peekSkeleton(skeleton)
	if s := ht.surfaces[resolved]; s != nil && s.tripped {
		return true
	}
	return false
}

// IsTarpitTripped reports whether the unattributed (taskID=0) surface for host
// and skeleton has tripped tarpit shedding.
func (t *Traffic) IsTarpitTripped(host, skeleton string) bool {
	return t.IsTarpitTrippedForTask(0, host, skeleton)
}

func (t *Traffic) peekSkeletonForTask(taskID int64, host, rawPath string) string {
	if t == nil {
		return SkeletonPath(rawPath)
	}
	h := normalizeTelemetryHost(host)
	if h == "" {
		return SkeletonPath(rawPath)
	}
	sh := t.telemetry.shardFor(taskID, h)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	ht := sh.hosts[taskHostKey{taskID: taskID, host: h}]
	if ht == nil {
		return SkeletonPath(rawPath)
	}
	return ht.peekSkeleton(rawPath)
}

func (t *Traffic) peekSkeleton(host, rawPath string) string {
	return t.peekSkeletonForTask(0, host, rawPath)
}

func (ht *hostTelemetry) peekSkeleton(rawPath string) string {
	segs := normalizedSkeletonSegments(rawPath)
	if len(segs) == 0 {
		return "/"
	}
	limit := min(len(segs), maxSkeletonDepth)
	for i := 0; i < limit; i++ {
		if isPlaceholderSegment(segs[i]) {
			continue
		}
		parent := parentPrefix(segs[:i])
		if tr := ht.siblings[parent]; tr != nil && tr.exploded {
			segs[i] = "{slug}"
		}
	}
	return "/" + strings.Join(segs, "/")
}

func (ht *hostTelemetry) resolveAndTrackSkeleton(rawPath string, status int, simhash uint64) (skeleton string, explodedNow bool) {
	segs := normalizedSkeletonSegments(rawPath)
	if len(segs) == 0 {
		return "/", false
	}
	// Do not count 404/405/410 directory-recon misses toward sibling explosion.
	ignoreForExplosion := status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusGone
	limit := min(len(segs), maxSkeletonDepth)
	for i := 0; i < limit; i++ {
		seg := segs[i]
		if isPlaceholderSegment(seg) {
			continue
		}
		parent := parentPrefix(segs[:i])
		if ht.siblings == nil {
			ht.siblings = make(map[string]*siblingTracker)
		}
		tr := ht.siblings[parent]
		if tr == nil {
			if ignoreForExplosion || len(ht.siblings) >= maxParentPrefixesPerHost {
				continue
			}
			tr = &siblingTracker{seen: make(map[string]uint64, siblingExplosionLimit+1)}
			ht.siblings[parent] = tr
		}
		if tr.exploded {
			segs[i] = "{slug}"
			continue
		}
		if ignoreForExplosion {
			continue
		}
		if _, exists := tr.seen[seg]; !exists {
			if len(tr.seen) < maxTrackedSiblings {
				tr.seen[seg] = simhash
			}
			if len(tr.seen) > siblingExplosionLimit && hasTemplateCluster(tr.seen, simhash) {
				tr.exploded = true
				clear(tr.seen)
				tr.seen = nil
				segs[i] = "{slug}"
				explodedNow = true
			}
		}
	}
	return "/" + strings.Join(segs, "/"), explodedNow
}

// hasTemplateCluster reports whether more than siblingExplosionLimit distinct
// siblings under one parent share structurally similar responses (SimHash
// Hamming distance <= simhashHammingThreshold) and form a strict majority of
// tracked siblings. This distinguishes Markov/calendar tarpits (200 OK repeated
// templates) from normal diverse directory recon.
func hasTemplateCluster(seen map[string]uint64, probeHash uint64) bool {
	similar := 0
	for _, h := range seen {
		if bits.OnesCount64(h^probeHash) <= simhashHammingThreshold {
			similar++
		}
	}
	return similar > siblingExplosionLimit && similar*2 > len(seen)
}

func parentPrefix(segs []string) string {
	if len(segs) == 0 {
		return "/"
	}
	return "/" + strings.Join(segs, "/")
}

func (t *Traffic) observeFlow(f *mproxy.Flow, respTimeMs float64) string {
	return t.observeFlowWithIdentity(f, proxyIdentity{}, respTimeMs)
}

func (t *Traffic) observeFlowWithIdentity(f *mproxy.Flow, id proxyIdentity, respTimeMs float64) string {
	if t == nil || f == nil || f.Request == nil || f.Response == nil || f.Request.URL == nil {
		return "/"
	}
	host := normalizeTelemetryHost(f.Request.URL.Hostname())
	if host == "" {
		return SkeletonPath(f.Request.URL.EscapedPath())
	}
	now := time.Now()
	ct := f.Response.Header.Get("Content-Type")
	simhash := structuralSimHash(ct, f.Response.Body, f.Response.Header)
	respLen := len(f.Response.Body)
	status := f.Response.StatusCode
	setCookies := f.Response.Header.Values("Set-Cookie")
	hasWWWAuth := f.Response.Header.Get("WWW-Authenticate") != ""

	sh := t.telemetry.shardFor(id.taskID, host)
	thKey := taskHostKey{taskID: id.taskID, host: host}
	var (
		pending      []TarpitSignal
		created      bool
		authElevated bool
		bimodalHit   bool
		cusumHit     bool
		snap         SurfaceTelemetry
	)

	sh.mu.Lock()
	if sh.hosts == nil {
		sh.hosts = make(map[taskHostKey]*hostTelemetry)
	}
	ht := sh.hosts[thKey]
	if ht == nil {
		if len(sh.hosts) >= maxHostsPerShard {
			evictOldestHostLocked(sh)
		}
		ht = &hostTelemetry{lastSeen: now, surfaces: make(map[string]*surfaceState)}
		sh.hosts[thKey] = ht
	} else {
		ht.lastSeen = now
	}
	skeleton, explodedNow := ht.resolveAndTrackSkeleton(f.Request.URL.EscapedPath(), status, simhash)
	s := ht.surfaces[skeleton]
	if s == nil {
		if len(ht.surfaces) >= maxSkeletonsPerHost-1 {
			skeleton = overflowSkeleton
			s = ht.surfaces[skeleton]
		}
		if s == nil {
			created = true
			s = &surfaceState{
				taskID:   id.taskID,
				host:     host,
				skeleton: skeleton,
			}
			ht.surfaces[skeleton] = s
		}
	}
	pending, authElevated, bimodalHit, cusumHit = s.recordSample(now, simhash, respLen, respTimeMs, status, setCookies, hasWWWAuth, explodedNow)
	if id.taskID > 0 && id.intentID > 0 {
		snap = s.snapshot()
	}
	sh.mu.Unlock()

	if id.taskID > 0 && id.intentID > 0 {
		t.recordIntentSurfaceDelta(id, host, skeleton, created, authElevated, bimodalHit, cusumHit, snap, now)
	}

	if len(pending) > 0 {
		t.recordAndDispatchSignals(pending)
	}
	return skeleton
}

func evictOldestHostLocked(sh *telemetryShard) {
	var oldestKey taskHostKey
	var oldestTime time.Time
	first := true
	for k, ht := range sh.hosts {
		if first || ht.lastSeen.Before(oldestTime) {
			oldestKey = k
			oldestTime = ht.lastSeen
			first = false
		}
	}
	if !first {
		delete(sh.hosts, oldestKey)
	}
}

func (t *Traffic) recordIntentSurfaceDelta(
	id proxyIdentity,
	host, skeleton string,
	created, authElevated, bimodalHit, cusumHit bool,
	snap SurfaceTelemetry,
	now time.Time,
) {
	ik := intentKey{taskID: id.taskID, intentID: id.intentID}
	sk := intentSurfaceKey{host: host, skeleton: skeleton}

	t.telemetry.intentMu.Lock()
	defer t.telemetry.intentMu.Unlock()
	if t.telemetry.intents == nil {
		t.telemetry.intents = make(map[intentKey]*intentTracker)
	}
	tr := t.telemetry.intents[ik]
	if tr == nil {
		if len(t.telemetry.intents) >= maxTrackedIntents {
			var oldestKey intentKey
			var oldestTime time.Time
			first := true
			for k, v := range t.telemetry.intents {
				if first || v.lastSeen.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.lastSeen
					first = false
				}
			}
			if !first {
				delete(t.telemetry.intents, oldestKey)
			}
		}
		tr = &intentTracker{
			lastSeen: now,
			surfaces: make(map[intentSurfaceKey]*IntentSurfaceDelta),
		}
		t.telemetry.intents[ik] = tr
	} else {
		tr.lastSeen = now
	}
	d := tr.surfaces[sk]
	if d == nil {
		if len(tr.surfaces) >= 64 {
			return
		}
		d = &IntentSurfaceDelta{Host: host, Skeleton: skeleton}
		tr.surfaces[sk] = d
	}
	d.Probes++
	if created {
		d.NewSkeleton = true
	}
	if authElevated {
		d.AuthChanges++
	}
	if bimodalHit {
		d.BimodalHits++
	}
	if cusumHit {
		d.CUSUMShifts++
	}
	d.Tripped = snap.Tripped
	d.Snapshot = snap
}

func (s *surfaceState) recordSample(
	now time.Time,
	simhash uint64,
	respLen int,
	respTimeMs float64,
	status int,
	setCookies []string,
	hasWWWAuth bool,
	explodedNow bool,
) (signals []TarpitSignal, authElevated, bimodalHit, cusumHit bool) {
	var prevSample telemetrySample
	hasPrev := s.ringCount > 0
	if hasPrev {
		prevIdx := (s.ringPos - 1 + telemetryWindowSize) % telemetryWindowSize
		prevSample = s.ring[prevIdx]
	}
	wasBimodal := s.bimodal

	s.probes++
	s.lastSeen = now
	s.lastHash = simhash

	clusterID := s.assignCluster(simhash)
	s.ring[s.ringPos] = telemetrySample{
		at:         now,
		clusterID:  clusterID,
		respLen:    respLen,
		respTimeMs: respTimeMs,
	}
	s.ringPos = (s.ringPos + 1) % telemetryWindowSize
	if s.ringCount < telemetryWindowSize {
		s.ringCount++
	}

	authElevated = s.updateAuthState(status, setCookies, hasWWWAuth)
	s.recomputeWindowStats()
	if s.bimodal {
		if !wasBimodal || (hasPrev && (math.Abs(float64(respLen-prevSample.respLen)) >= bimodalMinLenGap ||
			math.Abs(respTimeMs-prevSample.respTimeMs) >= bimodalMinLatencyGap)) {
			s.bimodalHits++
			bimodalHit = true
		}
	}
	latShift := s.updateLatencyCUSUM(respTimeMs)
	clusShift := s.updateClusterShift(clusterID)

	if explodedNow {
		s.tripped = true
		if sig, ok := s.emitOnce(TarpitTemplateExplosion, now, fmt.Sprintf("distinct similar siblings exceeded %d under parent prefix", siblingExplosionLimit)); ok {
			signals = append(signals, sig)
		}
	}
	if s.ringCount >= plateauMinSamples && s.p0 <= plateauP0Threshold && !s.bimodal {
		s.tripped = true
		if sig, ok := s.emitOnce(TarpitSkeletonPlateau, now, fmt.Sprintf("good_turing_p0=%.3f over %d probes without bimodal delta", s.p0, s.ringCount)); ok {
			signals = append(signals, sig)
		}
		if s.velocity >= highVelRPSThreshold {
			if sig, ok := s.emitOnce(TarpitHighVelRepeat, now, fmt.Sprintf("velocity=%.1f req/s with good_turing_p0=%.3f", s.velocity, s.p0)); ok {
				signals = append(signals, sig)
			}
		}
	}
	if s.probes >= plateauMinSamples && s.sawAuthChallenge && !s.authChanged {
		if sig, ok := s.emitOnce(TarpitAuthStasis, now, "repeated auth challenge with no auth state transition"); ok {
			signals = append(signals, sig)
		}
	}
	if latShift || clusShift {
		s.cusumShift = true
		s.cusumShiftCount++
		cusumHit = true
		detail := "cluster distribution shifted mid-session"
		if latShift {
			detail = "response latency CUSUM threshold exceeded"
		}
		if sig, ok := s.emitOnce(TarpitCUSUMShift, now, detail); ok {
			signals = append(signals, sig)
		}
	}
	return signals, authElevated, bimodalHit, cusumHit
}

func (s *surfaceState) assignCluster(hash uint64) uint32 {
	for i := range s.clusters {
		if bits.OnesCount64(s.clusters[i].hash^hash) <= simhashHammingThreshold {
			return s.clusters[i].id
		}
	}
	s.nextClust++
	id := s.nextClust
	if len(s.clusters) < maxClustersPerSurface {
		s.clusters = append(s.clusters, simCluster{id: id, hash: hash})
	} else {
		// Replace oldest slot when cluster table is saturated to remain bounded.
		copy(s.clusters, s.clusters[1:])
		s.clusters[len(s.clusters)-1] = simCluster{id: id, hash: hash}
	}
	return id
}

// updateAuthState detects genuine auth elevation ONLY:
//  1. Status transition from 401/403 to 2xx on this surface.
//  2. Arrival of a new Set-Cookie cookie NAME not previously seen on this
//     surface (never raw cookie value/Expires rotation, and never arbitrary
//     status-class flips like 200->404 or 200->500).
func (s *surfaceState) updateAuthState(status int, setCookies []string, hasWWWAuth bool) bool {
	statusClass := status / 100
	if status == http.StatusUnauthorized || status == http.StatusForbidden || hasWWWAuth {
		s.sawAuthChallenge = true
	}

	elevated := false
	if !s.hasCookieInit {
		s.hasCookieInit = true
		for _, raw := range setCookies {
			if name := extractCookieName(raw); name != "" {
				if s.seenCookieNames == nil {
					s.seenCookieNames = make(map[string]struct{})
				}
				if len(s.seenCookieNames) < maxCookieNamesPerSurface {
					s.seenCookieNames[name] = struct{}{}
				}
			}
		}
	} else {
		for _, raw := range setCookies {
			name := extractCookieName(raw)
			if name == "" {
				continue
			}
			if s.seenCookieNames == nil {
				s.seenCookieNames = make(map[string]struct{})
			}
			if _, seen := s.seenCookieNames[name]; !seen {
				if len(s.seenCookieNames) < maxCookieNamesPerSurface {
					s.seenCookieNames[name] = struct{}{}
					elevated = true
				}
			}
		}
	}
	if (s.lastStatus == http.StatusUnauthorized || s.lastStatus == http.StatusForbidden) && statusClass == 2 {
		elevated = true
	}
	if elevated {
		s.authChanged = true
		s.authChangeCount++
	}
	if status != 0 {
		s.lastStatus = status
	}
	return elevated
}

func extractCookieName(setCookieHeader string) string {
	first, _, _ := strings.Cut(setCookieHeader, ";")
	name, _, ok := strings.Cut(first, "=")
	if !ok {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(name))
}

func (s *surfaceState) recomputeWindowStats() {
	n := s.ringCount
	if n == 0 {
		return
	}
	counts := make(map[uint32]int, n)
	lengths := make([]float64, n)
	latencies := make([]float64, n)
	var oldest, newest time.Time
	start := 0
	if n == telemetryWindowSize {
		start = s.ringPos
	}
	for i := 0; i < n; i++ {
		sample := s.ring[(start+i)%telemetryWindowSize]
		counts[sample.clusterID]++
		lengths[i] = float64(sample.respLen)
		latencies[i] = sample.respTimeMs
		if i == 0 {
			oldest = sample.at
		}
		if i == n-1 {
			newest = sample.at
		}
	}
	singletons := 0
	for _, c := range counts {
		if c == 1 {
			singletons++
		}
	}
	s.uniqueClus = len(counts)
	s.singletons = singletons
	s.p0 = float64(singletons) / float64(n)
	if n >= 2 {
		elapsed := newest.Sub(oldest).Seconds()
		if elapsed < 0.001 {
			elapsed = 0.001
		}
		s.velocity = float64(n-1) / elapsed
	} else {
		s.velocity = 0
	}
	s.bimodal = isBimodal(lengths, bimodalMinLenGap) || isBimodal(latencies, bimodalMinLatencyGap)
}

func isBimodal(values []float64, minGap float64) bool {
	n := len(values)
	if n < 2*bimodalMinCluster {
		return false
	}
	sorted := make([]float64, n)
	copy(sorted, values)
	sort.Float64s(sorted)
	for split := bimodalMinCluster; split <= n-bimodalMinCluster; split++ {
		gap := sorted[split] - sorted[split-1]
		if gap < minGap {
			continue
		}
		stdL := stddev(sorted[:split])
		stdR := stddev(sorted[split:])
		if gap >= 2.0*(stdL+stdR) {
			return true
		}
	}
	return false
}

func stddev(xs []float64) float64 {
	if len(xs) <= 1 {
		return 0
	}
	var sum float64
	for _, x := range xs {
		sum += x
	}
	mean := sum / float64(len(xs))
	var sq float64
	for _, x := range xs {
		d := x - mean
		sq += d * d
	}
	return math.Sqrt(sq / float64(len(xs)))
}

func (s *surfaceState) updateLatencyCUSUM(latMs float64) bool {
	if latMs <= 0 {
		return false
	}
	s.latSamples++
	if s.latSamples <= cusumMinBaseline {
		s.latMean += (latMs - s.latMean) / float64(s.latSamples)
		return false
	}
	delta := max(10.0, 0.25*s.latMean)
	threshold := max(80.0, 4.0*s.latMean)
	s.latPos = max(0.0, s.latPos+(latMs-s.latMean-delta))
	s.latNeg = max(0.0, s.latNeg+(s.latMean-latMs-delta))
	if s.latPos > threshold || s.latNeg > threshold {
		s.latPos = 0
		s.latNeg = 0
		s.latMean = latMs
		return true
	}
	// Slowly adapt baseline mean when in-control.
	s.latMean = 0.9*s.latMean + 0.1*latMs
	return false
}

func (s *surfaceState) updateClusterShift(clusterID uint32) bool {
	if s.baseCluster == 0 {
		s.baseCluster = clusterID
		s.baseClusterRun = 1
		s.altClusterRun = 0
		return false
	}
	if clusterID == s.baseCluster {
		s.baseClusterRun++
		s.altClusterRun = 0
		return false
	}
	if s.baseClusterRun >= cusumMinBaseline {
		s.altClusterRun++
		if s.altClusterRun >= cusumClusterShiftRun {
			s.baseCluster = clusterID
			s.baseClusterRun = s.altClusterRun
			s.altClusterRun = 0
			return true
		}
		return false
	}
	s.baseCluster = clusterID
	s.baseClusterRun = 1
	s.altClusterRun = 0
	return false
}

func (s *surfaceState) emitOnce(kind TarpitKind, now time.Time, detail string) (TarpitSignal, bool) {
	if s.emitted == nil {
		s.emitted = make(map[TarpitKind]struct{})
	}
	if _, exists := s.emitted[kind]; exists {
		return TarpitSignal{}, false
	}
	s.emitted[kind] = struct{}{}
	return TarpitSignal{
		TaskID:       s.taskID,
		Kind:         kind,
		Host:         s.host,
		Skeleton:     s.skeleton,
		Probes:       s.probes,
		GoodTuringP0: s.p0,
		VelocityRPS:  s.velocity,
		Detail:       detail,
		At:           now,
	}, true
}

func (s *surfaceState) snapshot() SurfaceTelemetry {
	return SurfaceTelemetry{
		TaskID:          s.taskID,
		Host:            s.host,
		Skeleton:        s.skeleton,
		Probes:          s.probes,
		WindowProbes:    s.ringCount,
		UniqueClusters:  s.uniqueClus,
		SingletonCount:  s.singletons,
		GoodTuringP0:    s.p0,
		BimodalDelta:    s.bimodal,
		BimodalHits:     s.bimodalHits,
		CUSUMShift:      s.cusumShift,
		CUSUMShiftCount: s.cusumShiftCount,
		AuthChanged:     s.authChanged,
		AuthChangeCount: s.authChangeCount,
		VelocityRPS:     s.velocity,
		Tripped:         s.tripped,
		LastSimHash:     s.lastHash,
		LastSeen:        s.lastSeen,
	}
}

func (t *Traffic) recordAndDispatchSignals(pending []TarpitSignal) {
	toDispatch := make([]TarpitSignal, 0, len(pending))
	t.telemetry.signalsMu.Lock()
	if t.telemetry.signalSeen == nil {
		t.telemetry.signalSeen = make(map[signalKey]struct{})
	}
	capLimit := t.telemetry.maxSignals
	if capLimit <= 0 {
		capLimit = maxRecordedSignals
	}
	for _, sig := range pending {
		key := signalKey{taskID: sig.TaskID, kind: sig.Kind, host: sig.Host, skeleton: sig.Skeleton}
		if _, dup := t.telemetry.signalSeen[key]; dup {
			continue
		}
		if len(t.telemetry.signals) >= capLimit {
			oldest := t.telemetry.signals[0]
			delete(t.telemetry.signalSeen, signalKey{
				taskID:   oldest.TaskID,
				kind:     oldest.Kind,
				host:     oldest.Host,
				skeleton: oldest.Skeleton,
			})
			copy(t.telemetry.signals, t.telemetry.signals[1:])
			t.telemetry.signals[len(t.telemetry.signals)-1] = sig
		} else {
			t.telemetry.signals = append(t.telemetry.signals, sig)
		}
		t.telemetry.signalSeen[key] = struct{}{}
		toDispatch = append(toDispatch, sig)
	}
	t.telemetry.signalsMu.Unlock()

	if len(toDispatch) == 0 {
		return
	}
	if hookPtr := t.telemetry.hook.Load(); hookPtr != nil && *hookPtr != nil {
		hook := *hookPtr
		for _, sig := range toDispatch {
			hook(sig)
		}
	}
}

// structuralSimHash computes a 64-bit Charikar SimHash over ONLY structural
// tokens from the first <= 16KB of the response body (JSON key hierarchy without
// leaf values, HTML tag open/close names, or sorted response header names when
// empty/binary/plain). Zero natural-language word tokens are emitted.
func structuralSimHash(contentType string, body []byte, header http.Header) uint64 {
	var acc [64]int
	tokenCount := 0
	add := func(tok string) {
		h := fnv1a64(tok)
		for i := 0; i < 64; i++ {
			if (h>>uint(i))&1 == 1 {
				acc[i]++
			} else {
				acc[i]--
			}
		}
		tokenCount++
	}

	head := clipBytes(body, simhashBodyLimit)
	ctLower := strings.ToLower(contentType)
	if len(head) > 0 && !isBinaryBody(contentType, head) {
		trimmed := bytes.TrimLeftFunc(head, unicode.IsSpace)
		switch {
		case strings.Contains(ctLower, "json") || (len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[')):
			emitJSONStructure(head, add)
		case strings.Contains(ctLower, "html") || strings.Contains(ctLower, "xml") || looksLikeHTML(trimmed):
			emitHTMLStructure(head, add)
		}
	}
	if tokenCount == 0 {
		emitHeaderStructure(header, add)
	}
	if tokenCount == 0 {
		return 0
	}
	var out uint64
	for i := 0; i < 64; i++ {
		if acc[i] > 0 {
			out |= 1 << uint(i)
		}
	}
	return out
}

func fnv1a64(s string) uint64 {
	h := fnv.New64a()
	_, _ = io.WriteString(h, s)
	return h.Sum64()
}

type jsonFrame struct {
	isObject  bool
	expectKey bool
}

func emitJSONStructure(head []byte, add func(string)) {
	dec := json.NewDecoder(bytes.NewReader(head))
	dec.UseNumber()
	stack := make([]jsonFrame, 0, 16)
	const maxDepth = 32
	for {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		depth := len(stack)
		switch v := tok.(type) {
		case json.Delim:
			switch v {
			case '{':
				if depth < maxDepth {
					add(fmt.Sprintf("obj:%d", depth))
					stack = append(stack, jsonFrame{isObject: true, expectKey: true})
				}
			case '[':
				if depth < maxDepth {
					add(fmt.Sprintf("arr:%d", depth))
					stack = append(stack, jsonFrame{isObject: false})
				}
			case '}', ']':
				if depth > 0 {
					stack = stack[:depth-1]
					if len(stack) > 0 && stack[len(stack)-1].isObject {
						stack[len(stack)-1].expectKey = true
					}
				}
			}
		case string:
			if depth > 0 && stack[depth-1].isObject && stack[depth-1].expectKey {
				add(fmt.Sprintf("k:%d:%s", depth, v))
				stack[depth-1].expectKey = false
			} else if depth > 0 && stack[depth-1].isObject {
				stack[depth-1].expectKey = true
			}
		default:
			if depth > 0 && stack[depth-1].isObject {
				stack[depth-1].expectKey = true
			}
		}
	}
}

func looksLikeHTML(trimmed []byte) bool {
	if len(trimmed) < 2 || trimmed[0] != '<' {
		return false
	}
	c := trimmed[1]
	return c == '!' || c == '/' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func emitHTMLStructure(head []byte, add func(string)) {
	prevTag := ""
	i := 0
	for i < len(head) {
		lt := bytes.IndexByte(head[i:], '<')
		if lt < 0 {
			return
		}
		pos := i + lt
		if pos+1 >= len(head) {
			return
		}
		// Skip comments and declarations without reading text inside them.
		if bytes.HasPrefix(head[pos:], []byte("<!--")) {
			end := bytes.Index(head[pos+4:], []byte("-->"))
			if end < 0 {
				return
			}
			i = pos + 4 + end + 3
			continue
		}
		if head[pos+1] == '!' || head[pos+1] == '?' {
			gt := bytes.IndexByte(head[pos+2:], '>')
			if gt < 0 {
				return
			}
			i = pos + 2 + gt + 1
			continue
		}
		closing := false
		nameStart := pos + 1
		if head[nameStart] == '/' {
			closing = true
			nameStart++
		}
		nameEnd := nameStart
		for nameEnd < len(head) && isTagNameChar(head[nameEnd]) {
			nameEnd++
		}
		if nameEnd == nameStart {
			i = pos + 1
			continue
		}
		tag := strings.ToLower(string(head[nameStart:nameEnd]))
		gt := bytes.IndexByte(head[nameEnd:], '>')
		if gt < 0 {
			return
		}
		if closing {
			add("c:" + tag)
		} else {
			add("o:" + tag)
			if prevTag != "" {
				add("e:" + prevTag + ">" + tag)
			}
			prevTag = tag
		}
		next := nameEnd + gt + 1
		// Skip raw script/style interiors so JS/CSS never inject phantom tags.
		if !closing && (tag == "script" || tag == "style") {
			closeMarker := []byte("</" + tag)
			lowerTail := bytes.ToLower(head[next:])
			idx := bytes.Index(lowerTail, closeMarker)
			if idx < 0 {
				return
			}
			i = next + idx
			continue
		}
		i = next
	}
}

func isTagNameChar(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '-' || b == '_' || b == ':'
}

func emitHeaderStructure(header http.Header, add func(string)) {
	if len(header) == 0 {
		return
	}
	names := make([]string, 0, len(header))
	seen := make(map[string]struct{}, len(header))
	for k := range header {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" {
			continue
		}
		if _, dup := seen[lk]; dup {
			continue
		}
		seen[lk] = struct{}{}
		names = append(names, lk)
	}
	sort.Strings(names)
	for _, name := range names {
		add("h:" + name)
	}
}
