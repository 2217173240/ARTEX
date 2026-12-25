package agent

// cold-digest §4/§5/§7: the Compactor ties the pure algorithms (coldgraph.go)
// to the store (db/digest.go) and the LLM. It runs in two modes:
//
//	maintain — cheap, synchronous, once per planner round: bump round_no,
//	           recompute hot/cold, stamp/clear cold_since_round (§2.3). This is
//	           the bookkeeping the planner does anyway; it never calls the LLM.
//	minor/major — background, off the planner hot path (§7): group cold nodes
//	           and compress each ≥2 block into a digest via the LLM. minor folds
//	           only the not-yet-covered cold set (tiered append); major re-derives
//	           the whole grouping from source and merges fragments (§5.1/§5.2),
//	           reusing bodies whose signature is unchanged (§5.3).
//
// Concurrency: one compaction per task at a time (mutex), ≥cooldown between runs,
// and a commit-time liveness recheck drops any member that revived while the body
// was being generated so a digest never covers a hot node.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
)

// Compactor performs background cold-node compaction for many explorations.
type Compactor struct {
	prov      llm.Provider
	model     string
	params    coldParams
	n, m      int           // minor / major thresholds (§7 N=20, M=8)
	cooldown  time.Duration // min gap between compactions per task (§7 60s)
	maxDur    time.Duration // hard cap on one background compaction
	admitTask func() (release func(), admitted bool)

	mu           sync.Mutex
	running      map[int64]bool
	lastRun      map[int64]time.Time
	failedBlocks map[string]time.Time // failed block key -> cooldown start
}

// SetTaskAdmission registers each whole background fold with its task owner.
// Admission runs before the goroutine starts; release runs after all provider
// cleanup and digest writes. The owner can reject shutdown/deletion and share a
// single-flight gate across replacement Compactor instances. Configure before
// calling OnPlannerRound. Admitted calls must return a non-nil release function.
// A nil hook leaves standalone compactors unmanaged.
func (c *Compactor) SetTaskAdmission(admit func() (release func(), admitted bool)) {
	c.admitTask = admit
}

// NewCompactor builds a compactor. prov/model are used for the §4 body LLM call
// (same model the agent runs on, per §4). A nil Compactor is a safe no-op.
func NewCompactor(prov llm.Provider, model string) *Compactor {
	return &Compactor{
		prov:         prov,
		model:        model,
		params:       defaultColdParams(),
		n:            20,
		m:            8,
		cooldown:     60 * time.Second,
		maxDur:       5 * time.Minute,
		running:      map[int64]bool{},
		lastRun:      map[int64]time.Time{},
		failedBlocks: map[string]time.Time{},
	}
}

// OnPlannerRound is the single entry the planner calls each wake-up. It bumps the
// round, maintains the cold stamps synchronously, then (if a threshold is hit and
// no compaction is running / cooling down) launches a background compaction that
// outlives this planner round.
func (c *Compactor) OnPlannerRound(ctx context.Context, ts *db.ExplorationStore) {
	_ = c.OnPlannerRoundWithHotSet(ctx, ts)
}

// OnPlannerRoundWithHotSet performs the same round maintenance as OnPlannerRound
// and returns the hot-node set computed during maintain() so the planner can
// reuse it in graphOverviewData without loading the full graph a second time.
func (c *Compactor) OnPlannerRoundWithHotSet(ctx context.Context, ts *db.ExplorationStore) map[int64]bool {
	if c == nil || c.prov == nil || ts == nil || ctx.Err() != nil {
		return nil
	}
	round, uncompressed, activeDigests, hot, snap, err := c.maintainSnapshot(ts)
	if err != nil {
		log.Printf("[compaction] maintain exp=%d: %v", ts.ID(), err)
		return nil
	}
	needMinor := uncompressed >= c.n
	needMajor := activeDigests >= c.m
	if !needMinor && !needMajor {
		return hot
	}
	if !c.tryStart(ts.ID()) {
		return hot // already running, or within cooldown —派生态最终一致，下轮再压
	}
	release := func() {}
	if c.admitTask != nil {
		var admitted bool
		release, admitted = c.admitTask()
		if !admitted {
			c.mu.Lock()
			delete(c.running, ts.ID())
			c.mu.Unlock()
			return hot
		}
	}
	go func() {
		defer release()
		defer c.finish(ts.ID())
		bg, cancel := context.WithTimeout(ctx, c.maxDur)
		defer cancel()
		// 压缩是裸 provider 调用（compress 里直接 prov.Complete），不经过 agentcore
		// 的会话循环，所以 ctx 上没有 session id；按 session-id 头做提示缓存/粘性
		// 路由的网关（opencode zen 缺 x-opencode-session 直接 400）就收不到该头。
		// 这里补一个按探索稳定的 id：同一探索的所有压缩请求共享它，既能带上头，
		// 也让 llmrec 能把这次调用的 token 归因回该探索（此前记不到）。
		bg = transcript.WithSessionID(bg, fmt.Sprintf("exp%d-compactor", ts.ID()))
		if needMajor {
			c.majorWithSnapshot(bg, ts, snap)
		} else {
			c.minorWithSnapshot(bg, ts, snap)
		}
	}()
	_ = round
	return hot
}

type coldGraphSnapshot struct {
	g        *coldGraph
	nodeByID map[int64]*db.Node
}

// maintain bumps round_no, recomputes hot/cold over the whole graph, and applies
// the cold_since_round stamp/clear ops (§2.3). Returns the new round plus the
// counts that drive the trigger: how many eligible-cold nodes are not yet covered
// (minor) and how many active digests exist (major).
func (c *Compactor) maintain(ts *db.ExplorationStore) (round int64, uncompressed, activeDigests int, err error) {
	round, uncompressed, activeDigests, _, _, err = c.maintainSnapshot(ts)
	return
}

// maintainWithHotSet performs maintain and also returns the computed hot-node
// set so OnPlannerRoundWithHotSet can reuse it in graphOverviewData without
// loading the full graph twice.
func (c *Compactor) maintainWithHotSet(ts *db.ExplorationStore) (round int64, uncompressed, activeDigests int, hot map[int64]bool, err error) {
	round, uncompressed, activeDigests, hot, _, err = c.maintainSnapshot(ts)
	return
}

func (c *Compactor) maintainSnapshot(ts *db.ExplorationStore) (round int64, uncompressed, activeDigests int, hot map[int64]bool, snap *coldGraphSnapshot, err error) {
	round, err = ts.BumpRound()
	if err != nil {
		return
	}
	g, nodeByID, err := loadColdGraph(ts)
	if err != nil {
		return
	}
	snap = &coldGraphSnapshot{g: g, nodeByID: nodeByID}
	stamps, err := ts.ColdStamps()
	if err != nil {
		return
	}
	hot = g.hotSet()
	structCold := g.structuralCold(hot)
	ops := computeStampOps(structCold, stamps, round)
	if err = ts.ApplyStampOps(toDBStampOps(ops)); err != nil {
		return
	}
	applyStampsInPlace(stamps, ops)
	elig := g.eligibleCold(structCold, stamps, round, c.params)
	covered, err := ts.CoveredMembers()
	if err != nil {
		return
	}
	for id := range elig {
		if _, ok := covered[id]; !ok {
			uncompressed++
		}
	}
	ad, err := ts.ActiveDigests()
	if err != nil {
		return
	}
	activeDigests = len(ad)
	return
}

// minor folds the not-yet-covered eligible-cold set into new digest segments
// (tiered append, §5). Existing digests are untouched.
func (c *Compactor) minor(ctx context.Context, ts *db.ExplorationStore) {
	c.minorWithSnapshot(ctx, ts, nil)
}

func (c *Compactor) minorWithSnapshot(ctx context.Context, ts *db.ExplorationStore, snap *coldGraphSnapshot) {
	if ctx.Err() != nil {
		return
	}
	round, err := ts.RoundNo()
	if err != nil {
		return
	}
	var (
		g        *coldGraph
		nodeByID map[int64]*db.Node
	)
	if snap != nil {
		g, nodeByID = snap.g, snap.nodeByID
	} else {
		g, nodeByID, err = loadColdGraph(ts)
		if err != nil {
			return
		}
	}
	stamps, err := ts.ColdStamps()
	if err != nil {
		return
	}
	cvers, err := ts.ContentVersions()
	if err != nil {
		return
	}
	covered, err := ts.CoveredMembers()
	if err != nil {
		return
	}
	hot := g.hotSet()
	elig := g.eligibleCold(g.structuralCold(hot), stamps, round, c.params)
	uncompressed := map[int64]bool{}
	for id := range elig {
		if _, ok := covered[id]; !ok {
			uncompressed[id] = true
		}
	}
	blocks := g.group(uncompressed, c.params)
	if len(blocks) == 0 {
		return // this batch has no ≥2 connected/shared-parent block — nothing to fold (§7)
	}
	folded := foldBlocks(ctx, blocks, func(b block) {
		c.foldBlock(ctx, ts, g, b, nodeByID, cvers, c.generationFor(b, nil))
	})
	if folded < len(blocks) || ctx.Err() != nil {
		return // deadline expired mid-run; the next round retries after cooldown
	}
	// A minor may have pushed the segment count over M → merge in the same run.
	if ad, e := ts.ActiveDigests(); e == nil && len(ad) >= c.m {
		c.majorWithSnapshot(ctx, ts, &coldGraphSnapshot{g: g, nodeByID: nodeByID})
	}
}

// major re-derives the whole grouping from source over ALL eligible-cold nodes
// (§5.1 回源重压), then reconciles against the active digests by signature:
// unchanged blocks keep their digest (no LLM), stale digests are superseded, and
// new/changed blocks are compressed afresh. This is where tiered fragments of one
// direction merge and where "later became connected" blocks unify (§5.2).
func (c *Compactor) major(ctx context.Context, ts *db.ExplorationStore) {
	c.majorWithSnapshot(ctx, ts, nil)
}

func (c *Compactor) majorWithSnapshot(ctx context.Context, ts *db.ExplorationStore, snap *coldGraphSnapshot) {
	if ctx.Err() != nil {
		return
	}
	round, err := ts.RoundNo()
	if err != nil {
		return
	}
	var (
		g        *coldGraph
		nodeByID map[int64]*db.Node
	)
	if snap != nil {
		g, nodeByID = snap.g, snap.nodeByID
	} else {
		g, nodeByID, err = loadColdGraph(ts)
		if err != nil {
			return
		}
	}
	stamps, err := ts.ColdStamps()
	if err != nil {
		return
	}
	cvers, err := ts.ContentVersions()
	if err != nil {
		return
	}
	active, err := ts.ActiveDigests()
	if err != nil {
		return
	}
	hot := g.hotSet()
	elig := g.eligibleCold(g.structuralCold(hot), stamps, round, c.params)
	blocks := g.group(elig, c.params)

	bySig := make(map[string]*db.Node, len(active))
	activeSigs := make([]string, len(active))
	for i, d := range active {
		sig, _ := digestSigGen(d)
		activeSigs[i] = sig
		bySig[sig] = d
	}
	desired := map[string]bool{}
	var toCreate []block
	for _, b := range blocks {
		sig := blockSignature(b, cvers)
		desired[sig] = true
		if _, ok := bySig[sig]; ok {
			continue // unchanged → reuse the existing digest, skip LLM (§5.3)
		}
		toCreate = append(toCreate, splitBlockByBudget(b, nodeByID)...)
	}
	// Build every replacement before changing active coverage. A cancelled or
	// failed compression leaves the previous bodies and covers available.
	var stale []int64
	for i, d := range active {
		if !desired[activeSigs[i]] {
			stale = append(stale, d.ID)
		}
	}
	replacements := make([]db.DigestReplacement, 0, len(toCreate))
	var fresh *coldGraph
	aborted := false
	folded := foldBlocks(ctx, toCreate, func(b block) {
		if aborted {
			return
		}
		if c.blockInCooldown(b) {
			aborted = true
			return
		}
		replacement, nextFresh, err := c.prepareBlock(ctx, ts, g, b, nodeByID, cvers, c.generationFor(b, active))
		if err != nil {
			if ctx.Err() == nil {
				c.markBlockFailed(b)
			}
			aborted = true
			return
		}
		if replacement == nil {
			aborted = true
			return
		}
		fresh = nextFresh
		c.clearBlockFailed(b)
		replacements = append(replacements, *replacement)
	})
	if aborted || folded < len(toCreate) || ctx.Err() != nil {
		return
	}
	// Earlier blocks may revive while a later provider call is running. Reuse
	// the final prepareBlock snapshot instead of reloading the full graph.
	if len(replacements) > 0 && fresh != nil {
		freshHot := fresh.hotSet()
		for _, replacement := range replacements {
			for _, id := range replacement.MemberIDs {
				if freshHot[id] {
					return
				}
			}
		}
	}
	if err := ts.ReplaceDigests(ctx, stale, replacements); err != nil {
		log.Printf("[compaction] replace digests exp=%d: %v", ts.ID(), err)
	}
}

// foldBlocks runs fold over blocks and stops as soon as ctx is done. Without
// the check every remaining block still issues a call that fails immediately
// with "context deadline exceeded": one log line per block, an llm_usage row
// for a call that never ran, and a compaction round that is wasted anyway.
// Returns the number of blocks folded.
func foldBlocks(ctx context.Context, blocks []block, fold func(block)) int {
	for i, b := range blocks {
		if ctx.Err() != nil {
			return i
		}
		fold(b)
	}
	return len(blocks)
}

// foldBlock compresses one block and writes its digest — with a commit-time
// liveness recheck (§ concurrency): between grouping and write the graph may have
// changed, so any member that has since gone hot (revived) is dropped from the
// covers set. If the block dissolves below K it is skipped.
func (c *Compactor) foldBlock(ctx context.Context, ts *db.ExplorationStore, g *coldGraph, b block, nodeByID map[int64]*db.Node, cvers map[int64]int, generation int) {
	chunks := splitBlockByBudget(b, nodeByID)
	if len(chunks) > 1 {
		log.Printf("[compaction] 块过大，按输入预算切分为 %d 块（成员 %d）", len(chunks), len(b.Members))
	}
	for _, ch := range chunks {
		if ctx.Err() != nil {
			return
		}
		if c.blockInCooldown(ch) {
			continue
		}
		replacement, _, err := c.prepareBlock(ctx, ts, g, ch, nodeByID, cvers, generation)
		if err != nil {
			if ctx.Err() == nil {
				c.markBlockFailed(ch)
			}
			continue
		}
		if replacement == nil {
			continue
		}
		c.clearBlockFailed(ch)
		if _, err := ts.AddDigest(replacement.Payload, replacement.MemberIDs); err != nil {
			log.Printf("[compaction] add digest exp=%d: %v", ts.ID(), err)
		}
	}
}

const (
	// maxCompactionInputChars bounds a single compaction request (~200k tokens).
	maxCompactionInputChars = 600_000
	// maxNodeSummaryChars bounds each member summary at a UTF-8 rune boundary.
	maxNodeSummaryChars = 2000
	// failedBlockCooldown prevents retrying an oversized/failing block every minute.
	failedBlockCooldown = 30 * time.Minute
)

func splitBlockByBudget(b block, nodeByID map[int64]*db.Node) []block {
	if len(b.Members) == 0 {
		return []block{b}
	}
	nodeSize := func(id int64) int {
		s := nodeSummary(nodeByID[id])
		return len(s) + 64
	}
	total := 0
	for _, m := range b.Members {
		total += nodeSize(m)
	}
	if total <= maxCompactionInputChars {
		return []block{b}
	}
	var out []block
	cur := make([]int64, 0, len(b.Members))
	curSize := 0
	for _, m := range b.Members {
		s := nodeSize(m)
		if len(cur) > 0 && curSize+s > maxCompactionInputChars {
			out = append(out, block{Members: cur, Anchors: b.Anchors})
			cur = make([]int64, 0, len(b.Members))
			curSize = 0
		}
		cur = append(cur, m)
		curSize += s
	}
	if len(cur) > 0 {
		out = append(out, block{Members: cur, Anchors: b.Anchors})
	}
	return out
}

func blockKey(b block) string {
	if len(b.Members) == 0 {
		return ""
	}
	ids := b.Members
	if !slices.IsSorted(ids) {
		ids = slices.Clone(b.Members)
		slices.Sort(ids)
	}
	h := sha256.New()
	var buf [32]byte
	for i, id := range ids {
		if i > 0 {
			_, _ = h.Write([]byte{','})
		}
		_, _ = h.Write(strconv.AppendInt(buf[:0], id, 10))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (c *Compactor) blockInCooldown(b block) bool {
	key := blockKey(b)
	if key == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failedBlocks == nil {
		return false
	}
	t, ok := c.failedBlocks[key]
	if !ok {
		return false
	}
	if time.Since(t) > failedBlockCooldown {
		delete(c.failedBlocks, key)
		return false
	}
	return true
}

func (c *Compactor) evictExpiredLocked(now time.Time) {
	for k, t := range c.failedBlocks {
		if now.Sub(t) > failedBlockCooldown {
			delete(c.failedBlocks, k)
		}
	}
	for id, t := range c.lastRun {
		if !c.running[id] && now.Sub(t) >= c.cooldown {
			delete(c.lastRun, id)
		}
	}
}

func (c *Compactor) markBlockFailed(b block) {
	key := blockKey(b)
	if key == "" {
		return
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failedBlocks == nil {
		c.failedBlocks = map[string]time.Time{}
	}
	c.evictExpiredLocked(now)
	c.failedBlocks[key] = now
}

func (c *Compactor) clearBlockFailed(b block) {
	key := blockKey(b)
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.failedBlocks, key)
}

// prepareBlock produces a replacement without publishing it and returns the
// post-compression cold graph snapshot so callers can reuse it.
func (c *Compactor) prepareBlock(ctx context.Context, ts *db.ExplorationStore, g *coldGraph, b block, nodeByID map[int64]*db.Node, cvers map[int64]int, generation int) (*db.DigestReplacement, *coldGraph, error) {
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	body, err := c.compress(ctx, g, b, nodeByID)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("[compaction] compress exp=%d block=%v: %v", ts.ID(), b.Members, err)
		}
		return nil, nil, err
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	// Re-read fresh state and drop any member that revived while we compressed.
	fresh, _, err := loadColdGraph(ts)
	if err != nil {
		return nil, nil, err
	}
	freshHot := fresh.hotSet()
	members := make([]int64, 0, len(b.Members))
	for _, mID := range b.Members {
		if !freshHot[mID] {
			members = append(members, mID)
		}
	}
	if len(members) < c.params.K {
		return nil, fresh, nil // A major keeps old coverage until every replacement is ready.
	}
	final := block{Members: members, Anchors: b.Anchors}
	payload := digestPayload(body, final, nodeByID, generation, blockSignature(final, cvers))
	if ctx.Err() != nil {
		return nil, fresh, ctx.Err()
	}
	return &db.DigestReplacement{Payload: payload, MemberIDs: members}, fresh, nil
}

// generationFor computes a digest's重摘代次 (§1): 1 for a fresh fold; for a major
// merge, max(generation) over the active digests that overlap this block's
// members, +1.
func (c *Compactor) generationFor(b block, active []*db.Node) int {
	if len(active) == 0 {
		return 1
	}
	memberSet := make(map[int64]bool, len(b.Members))
	for _, m := range b.Members {
		memberSet[m] = true
	}
	best := 0
	for _, d := range active {
		_, gen := digestSigGen(d)
		for _, m := range digestMemberIDs(d) {
			if memberSet[m] {
				if gen > best {
					best = gen
				}
				break
			}
		}
	}
	return best + 1
}

// tryStart acquires the per-task compaction lock, honoring the cooldown.
func (c *Compactor) tryStart(expID int64) bool {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictExpiredLocked(now)
	if c.running[expID] {
		return false
	}
	if t, ok := c.lastRun[expID]; ok && now.Sub(t) < c.cooldown {
		return false
	}
	c.running[expID] = true
	return true
}

func (c *Compactor) finish(expID int64) {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.running, expID)
	c.lastRun[expID] = now
	c.evictExpiredLocked(now)
}

// --- helpers: db ↔ coldgraph ---

// loadColdGraph reads the exploration's nodes + edges and builds the cold-graph
// view plus an id→node index (for summaries/payload during compression).
func loadColdGraph(ts *db.ExplorationStore) (*coldGraph, map[int64]*db.Node, error) {
	// Compaction must see the WHOLE graph, not the default row caps — pass a very
	// high limit so the LIMIT clause is effectively unbounded for real task sizes.
	const allRows = 1 << 30
	nodes, err := ts.Nodes(allRows)
	if err != nil {
		return nil, nil, err
	}
	edges, err := ts.Edges(allRows)
	if err != nil {
		return nil, nil, err
	}
	cgNodes := make([]cgNode, 0, len(nodes))
	byID := make(map[int64]*db.Node, len(nodes))
	for _, n := range nodes {
		cgNodes = append(cgNodes, cgNode{ID: n.ID, Kind: n.Kind, State: n.State})
		byID[n.ID] = n
	}
	cgEdges := make([]cgEdge, 0, len(edges))
	for _, e := range edges {
		cgEdges = append(cgEdges, cgEdge{From: e.From, Rel: e.Rel, To: e.To})
	}
	return newColdGraph(cgNodes, cgEdges), byID, nil
}

func toDBStampOps(ops []stampOp) []db.StampOp {
	out := make([]db.StampOp, len(ops))
	for i, o := range ops {
		out[i] = db.StampOp{ID: o.ID, Set: o.Set, Round: o.Round}
	}
	return out
}

// applyStampsInPlace folds the just-applied ops into the in-memory stamp map so
// eligibility can be computed immediately without a re-read.
func applyStampsInPlace(stamps map[int64]*int64, ops []stampOp) {
	for _, o := range ops {
		if o.Set {
			r := o.Round
			stamps[o.ID] = &r
		} else {
			stamps[o.ID] = nil
		}
	}
}

// --- helpers: digest payload ---

// digestPayload builds the digest node payload (cold-digest §1): the body, the
// member ids split by kind (restore cache; source of truth is the covers edges),
// the anchor ids, the generation, and the change-detection signature.
func digestPayload(body string, b block, nodeByID map[int64]*db.Node, generation int, signature string) map[string]any {
	var facts, intents, observations, gates []int64
	for _, m := range b.Members {
		n := nodeByID[m]
		switch {
		case n != nil && n.Kind == db.KindIntent:
			intents = append(intents, m)
		case n != nil && n.Kind == db.KindObservation:
			observations = append(observations, m)
		case n != nil && n.Kind == db.KindValidityGate:
			gates = append(gates, m)
		default:
			facts = append(facts, m)
		}
	}
	return map[string]any{
		"body":       body,
		"member_ids": map[string]any{"facts": facts, "intents": intents, "observations": observations, "validity_gates": gates},
		"anchor_ids": b.Anchors,
		"generation": generation,
		"signature":  signature,
	}
}

func digestSigGen(n *db.Node) (string, int) {
	var p struct {
		Signature  string `json:"signature"`
		Generation int    `json:"generation"`
	}
	_ = json.Unmarshal(n.Payload, &p)
	return p.Signature, p.Generation
}

func digestMemberIDs(n *db.Node) []int64 {
	var p struct {
		MemberIDs struct {
			Facts        []int64 `json:"facts"`
			Intents      []int64 `json:"intents"`
			Observations []int64 `json:"observations"`
			Gates        []int64 `json:"validity_gates"`
		} `json:"member_ids"`
	}
	_ = json.Unmarshal(n.Payload, &p)
	ids := append(append([]int64{}, p.MemberIDs.Facts...), p.MemberIDs.Intents...)
	ids = append(ids, p.MemberIDs.Observations...)
	return append(ids, p.MemberIDs.Gates...)
}

// --- helpers: compression input + LLM (§4) ---

type nodeCompactPayload struct {
	Summary    string `json:"summary"`
	Text       string `json:"text"`
	Confidence string `json:"confidence"`
}

func parseNodeCompactPayload(n *db.Node) nodeCompactPayload {
	if n == nil || len(n.Payload) == 0 {
		return nodeCompactPayload{}
	}
	var p nodeCompactPayload
	if json.Unmarshal(n.Payload, &p) != nil {
		return nodeCompactPayload{}
	}
	return p
}

func truncateNodeSummary(s string) string {
	if utf8.RuneCountInString(s) > maxNodeSummaryChars {
		// Walk rune boundaries directly instead of materializing []rune(s).
		end := 0
		for n := 0; n < maxNodeSummaryChars && end < len(s); n++ {
			_, size := utf8.DecodeRuneInString(s[end:])
			end += size
		}
		return s[:end] + "…（已截断）"
	}
	return s
}

func nodeSummary(n *db.Node) string {
	return truncateNodeSummary(nodeSummaryRaw(n))
}

func nodeSummaryRaw(n *db.Node) string {
	p := parseNodeCompactPayload(n)
	if p.Summary != "" {
		return p.Summary
	}
	return p.Text
}

func nodeConfidence(n *db.Node) string {
	return parseNodeCompactPayload(n).Confidence
}

// buildCompressionInput renders the connected sub-graph for the §4 prompt:
// member nodes (summary + id + kind + state + confidence), the internal blood
// edges among members, and — for a §3.1 shared-parent group — the anchor parents
// as context ("共同父 #p"), which are NOT members.
func buildCompressionInput(g *coldGraph, b block, nodeByID map[int64]*db.Node) string {
	memberSet := make(map[int64]bool, len(b.Members))
	for _, m := range b.Members {
		memberSet[m] = true
	}
	var sb strings.Builder
	sb.WriteString("【成员节点（要压缩的）】：\n")
	for _, m := range b.Members {
		n := nodeByID[m]
		kind := "fact"
		if n != nil {
			kind = n.Kind
		}
		state := ""
		if n != nil {
			state = n.State
		}
		p := parseNodeCompactPayload(n)
		raw := p.Summary
		if raw == "" {
			raw = p.Text
		}
		line := fmt.Sprintf("- #%d [%s/%s] %s", m, kind, state, truncateNodeSummary(raw))
		if p.Confidence != "" {
			line += fmt.Sprintf(" (confidence=%s)", p.Confidence)
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	// internal edges among members
	var edgeLines []string
	for _, m := range b.Members {
		for _, to := range g.children[m] {
			if memberSet[to] {
				edgeLines = append(edgeLines, fmt.Sprintf("- #%d 产出/派生→ #%d", m, to))
			}
		}
	}
	if len(edgeLines) > 0 {
		sb.WriteString("\n【成员之间的血缘边（父→子）】：\n")
		sort.Strings(edgeLines)
		sb.WriteString(strings.Join(edgeLines, "\n"))
		sb.WriteByte('\n')
	}
	if len(b.Anchors) > 0 {
		sb.WriteString("\n【共同父 / 上下文锚（不是成员，只用于理解这些结果从哪个意图探出）】：\n")
		for _, a := range b.Anchors {
			n := nodeByID[a]
			state := ""
			if n != nil {
				state = n.State
			}
			fmt.Fprintf(&sb, "- #%d [%s] %s\n", a, state, nodeSummary(n))
		}
	}
	return sb.String()
}

// isThinkingBetweenToolsError 识别 Anthropic 返回的 400 错误：模型拒绝
// thinking.type="disabled"，要求改用 "between_tools"（如 Claude Sonnet 5.5）。
func isThinkingBetweenToolsError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if ae, ok := llm.AsAPIError(err); ok {
		msg = ae.Message + " " + ae.Body // the provider's own message, not wrapper text
	}
	msg = strings.ToLower(msg)
	return strings.Contains(msg, "between_tools") && strings.Contains(msg, "thinking")
}

// compactionMaxTokens 是单块冷压缩输出预算。摘要本身通常只有几百 token，但推理型模型
// （如经 OpenAI 兼容网关调用的推理模型）会把内部思维链计数进同一 MaxTokens 上限；
// 原 1500 在大连通块上易被思维链耗尽，触发 finish="length" 与空可见正文。提高到 16384
// 为非推理模型保持零开销（到 end_turn 即停），同时在截断/空正文时支持一次加倍预算重试。
const compactionMaxTokens = 16384

// compress runs the §4 body LLM call on one block. Uses the same model the agent
// runs on without forcing thinking.type="disabled" (models such as Claude Sonnet
// 5.5 reject {"type":"disabled"} with HTTP 400; inheriting the profile's working
// thinking setting avoids sending an unsupported parameter).
func (c *Compactor) compress(ctx context.Context, g *coldGraph, b block, nodeByID map[int64]*db.Node) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	req := llm.CompletionRequest{
		System:    []string{compressionSystemPrompt},
		Messages:  []llm.Message{llm.UserText(buildCompressionInput(g, b, nodeByID))},
		MaxTokens: compactionMaxTokens,
	}
	msg, stopReason, _, err := c.prov.Complete(ctx, req)
	if err != nil && ctx.Err() == nil && isThinkingBetweenToolsError(err) {
		req.Thinking = "between_tools"
		msg, stopReason, _, err = c.prov.Complete(ctx, req)
	}
	if err != nil {
		return "", err
	}
	body, bodyErr := compressionResultBody(msg, stopReason)
	if bodyErr == nil {
		return body, nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	retryReq := req
	retryReq.MaxTokens = compactionMaxTokens * 2
	retryReq.Messages = append(append([]llm.Message(nil), req.Messages...),
		llm.UserText("Output the plain-text digest directly in your response body."),
	)
	msg, stopReason, _, err = c.prov.Complete(ctx, retryReq)
	if err != nil {
		return "", err
	}
	return compressionResultBody(msg, stopReason)
}

// compressionResultBody 拒绝已知截断或空白的摘要正文。
func compressionResultBody(msg llm.Message, stopReason string) (string, error) {
	if stopReason == "max_tokens" || stopReason == "length" {
		return "", fmt.Errorf("incomplete compaction body from model")
	}
	body := strings.TrimSpace(msg.Text())
	if body == "" {
		return "", fmt.Errorf("empty body from model")
	}
	return body, nil
}

// compressionSystemPrompt is the §4 body prompt.
const compressionSystemPrompt = `你在压缩一组【彼此关联】的探索节点，产出一段综合结论(body)，供规划者快速掌握"这一片已经探明了什么"。

输入是一个连通子图：
- 节点：每条是一个意图或事实的 summary（一句话），带 id、类型(intent/fact)、state、confidence(若有)。
- 关系：节点之间的血缘边（A 派生自 B / A 产出 B），说明它们如何串联。
- 若节点间没有直接血缘边、但同属一个上游意图（会另给出该上游意图作为"共同父 #p"），则按"这个意图（#p）探到了什么"来综合它们——共同父只是上下文锚、不是要压缩的成员。

据此写一段 body：
1. 综合、不罗列：顺着关系把因果串起来（哪个事实催生哪个意图、哪条意图产出了哪个结论），讲成"这一片探索得出了什么"，不要把每条 summary 抄一遍。
2. 保留区分度：彼此不同的结论分别说清，别揉成一句笼统的话。
3. 保留证据强度：带 confidence 的结论标出 observed / inferred；inferred 的否定/存疑结论要点明它只是推断、可复核，别写成定论。
4. 带上 id：每条结论后标注来源节点 id（如"…（#12,#28）"），让规划者能按 id 还原原节点。
5. 正向陈述、只写输入里有的：不脑补、不引入输入中没有的判断。
6. 长度随内容自适应：结论少就短，多且互不相同就写够——但整体显著短于所有输入 summary 的总和。

只输出 body 正文本身。`
