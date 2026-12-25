package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/traffic"
)

// SurfaceLedger returns the configured Layer 1/3 surface-budget ledger (nil if unset).
func (e *Engine) SurfaceLedger() agent.SurfaceLedger {
	if e == nil {
		return nil
	}
	e.surfaceMu.RLock()
	defer e.surfaceMu.RUnlock()
	return e.surfaceLedger
}

// SetSurfaceLedger installs or overrides the Layer 1/3 surface-budget ledger.
func (e *Engine) SetSurfaceLedger(ledger agent.SurfaceLedger) {
	if e == nil {
		return
	}
	e.surfaceMu.Lock()
	e.surfaceLedger = ledger
	e.surfaceMu.Unlock()
}

// SurfacePolicy returns the normalized Layer 1/3 surface-budget policy.
func (e *Engine) SurfacePolicy() agent.SurfaceBudgetPolicy {
	if e == nil {
		return agent.DefaultSurfaceBudgetPolicy()
	}
	e.surfaceMu.RLock()
	p := e.surfacePolicy
	e.surfaceMu.RUnlock()
	return p.Normalized()
}

// SetSurfacePolicy updates the Layer 1/3 surface-budget policy (clamped in Go).
func (e *Engine) SetSurfacePolicy(p agent.SurfaceBudgetPolicy) {
	if e == nil {
		return
	}
	e.surfaceMu.Lock()
	e.surfacePolicy = p.Normalized()
	e.surfaceMu.Unlock()
}

// SetStallAuditor installs a default Layer 2 isolated StallAuditor used for all
// tasks that do not have a task-specific auditor registered.
func (e *Engine) SetStallAuditor(a agent.StallAuditorRunner) {
	if e == nil {
		return
	}
	e.surfaceMu.Lock()
	e.defaultStallAuditor = a
	e.surfaceMu.Unlock()
}

// SetTaskStallAuditor registers a per-task Layer 2 isolated StallAuditor.
func (e *Engine) SetTaskStallAuditor(taskID string, a agent.StallAuditorRunner) {
	if e == nil || taskID == "" {
		return
	}
	e.surfaceMu.Lock()
	if e.taskStallAuditors == nil {
		e.taskStallAuditors = map[string]agent.StallAuditorRunner{}
	}
	if a == nil {
		delete(e.taskStallAuditors, taskID)
	} else {
		e.taskStallAuditors[taskID] = a
	}
	e.surfaceMu.Unlock()
}

func (e *Engine) stallAuditorFor(t *Task) agent.StallAuditorRunner {
	if e == nil || t == nil {
		return nil
	}
	e.surfaceMu.RLock()
	defer e.surfaceMu.RUnlock()
	if a := e.taskStallAuditors[t.ID]; a != nil {
		return a
	}
	return e.defaultStallAuditor
}

// OnTarpitSignal receives Layer 4 tarpit signals from Traffic.SetTarpitHook.
func (e *Engine) OnTarpitSignal(sig traffic.TarpitSignal) {
	if e == nil {
		return
	}
	host := strings.ToLower(strings.TrimSpace(sig.Host))
	if host == "" {
		return
	}
	summary := agent.TarpitSummaryFromSignal(sig)
	e.tarpitMu.Lock()
	if e.tarpitByTask == nil {
		e.tarpitByTask = map[int64]map[string][]agent.TarpitSummary{}
	}
	byHost := e.tarpitByTask[sig.TaskID]
	if byHost == nil {
		byHost = map[string][]agent.TarpitSummary{}
		e.tarpitByTask[sig.TaskID] = byHost
	}
	list := byHost[host]
	// Deduplicate by (kind, skeleton) while refreshing latest stats.
	replaced := false
	for i := range list {
		if list[i].Kind == summary.Kind && list[i].Skeleton == summary.Skeleton {
			list[i] = summary
			replaced = true
			break
		}
	}
	if !replaced {
		if len(list) >= 32 {
			list = list[1:]
		}
		list = append(list, summary)
	}
	byHost[host] = list
	e.tarpitMu.Unlock()
}

func (e *Engine) getZeroGainRounds(taskID string) int {
	if v, ok := e.zeroGainRounds.Load(taskID); ok {
		return v.(int)
	}
	return 0
}

type intentTelemetrySnapshot struct {
	hasIntentSnap bool
	hosts         []string
	probes        map[string]int  // host|skeleton -> probes
	skeletons     map[string]bool // host|skeleton -> existed pre-run
	authChanges   map[string]int  // host|skeleton -> auth_change_count pre-run
	bimodalHits   map[string]int  // host|skeleton -> bimodal_hits pre-run
	cusumShifts   map[string]int  // host|skeleton -> cusum_shift_count pre-run
}

func (e *Engine) snapshotIntentTelemetry(t *Task, taskID int64, intent *db.Node) intentTelemetrySnapshot {
	snap := intentTelemetrySnapshot{
		hasIntentSnap: true,
		probes:        map[string]int{},
		skeletons:     map[string]bool{},
		authChanges:   map[string]int{},
		bimodalHits:   map[string]int{},
		cusumShifts:   map[string]int{},
	}
	hosts := e.collectTaskAndIntentHosts(taskID, intent)
	snap.hosts = hosts
	if e == nil || e.m == nil || e.m.traffic == nil || len(hosts) == 0 {
		return snap
	}
	for _, h := range hosts {
		for _, st := range e.m.traffic.SnapshotTelemetryForTask(taskID, h) {
			k := st.Host + "|" + st.Skeleton
			snap.probes[k] = st.Probes
			snap.skeletons[k] = true
			snap.authChanges[k] = st.AuthChangeCount
			snap.bimodalHits[k] = st.BimodalHits
			snap.cusumShifts[k] = st.CUSUMShiftCount
		}
	}
	return snap
}

func (e *Engine) collectTaskAndIntentHosts(taskID int64, intent *db.Node) []string {
	seen := map[string]bool{}
	var hosts []string
	addHost := func(raw string) {
		h, _ := agent.SurfaceFromURL(raw)
		if h == "" {
			return
		}
		if !seen[h] {
			seen[h] = true
			hosts = append(hosts, h)
		}
	}
	if e != nil && e.m != nil && e.m.assets != nil {
		if taskID > 0 {
			if hs, err := e.m.assets.HostsByTaskWithSources(taskID); err == nil {
				for _, h := range hs {
					addHost(h)
				}
			}
		}
		if intent != nil {
			if ids := parseIntentAssetIDs(intent); len(ids) > 0 {
				if assets, err := e.m.assets.GetByIDs(ids); err == nil {
					for _, a := range assets {
						if a.URL != "" {
							addHost(a.URL)
						}
						if a.Domain != "" {
							addHost(a.Domain)
						}
						if a.IP != "" {
							addHost(a.IP)
						}
					}
				}
			}
		}
	}
	if e != nil && e.SurfaceLedger() != nil && taskID > 0 {
		opCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		budgets, err := e.SurfaceLedger().ListSurfaceBudgets(opCtx, taskID)
		cancel()
		if err == nil {
			for _, sb := range budgets {
				if sb.Host != "" {
					addHost(sb.Host)
				}
			}
		}
	}
	sort.Strings(hosts)
	return hosts
}

func parseIntentAssetIDs(intent *db.Node) []int64 {
	if intent == nil {
		return nil
	}
	var p struct {
		AssetIDs []int64 `json:"asset_ids"`
	}
	if err := json.Unmarshal(intent.Payload, &p); err != nil {
		return nil
	}
	return p.AssetIDs
}

func (e *Engine) primaryAnchoredSurface(intent *db.Node) (host, skeleton string) {
	if e == nil || e.m == nil || e.m.assets == nil || intent == nil {
		return "", ""
	}
	ids := parseIntentAssetIDs(intent)
	if len(ids) == 0 {
		return "", ""
	}
	assets, err := e.m.assets.GetByIDs(ids)
	if err != nil {
		return "", ""
	}
	for _, a := range assets {
		if strings.TrimSpace(a.URL) != "" {
			if h, skel := agent.SurfaceFromURL(a.URL); h != "" {
				return h, skel
			}
		}
		if strings.TrimSpace(a.Domain) != "" {
			h, _ := agent.SurfaceFromURL(a.Domain)
			if h != "" {
				return h, ""
			}
		}
		if strings.TrimSpace(a.IP) != "" {
			h, _ := agent.SurfaceFromURL(a.IP)
			if h != "" {
				return h, ""
			}
		}
	}
	return "", ""
}

// recordIntentSurfaceOutcome updates the PostgreSQL surface budget ledger after
// an intent settles, computes host-verified gain, half-opens breakers on material
// new signals, and triggers Layer 2 StallAuditor ONLY on structural triggers.
func (e *Engine) recordIntentSurfaceOutcome(
	ctx context.Context,
	t *Task,
	taskID int64,
	intent *db.Node,
	state string,
	wrote agent.WriteCounts,
	usedTokens int64,
	pre intentTelemetrySnapshot,
	recentActions []agent.ActionSummary,
) {
	ledger := e.SurfaceLedger()
	if ledger == nil || taskID <= 0 || t == nil || t.Store == nil || intent == nil {
		return
	}
	dbCtx, dbCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dbCancel()

	rootIntentID, _, err := t.Store.LineageRoot(dbCtx, intent.ID)
	if err != nil || rootIntentID <= 0 {
		rootIntentID = intent.ID
	}

	host, skeleton := e.primaryAnchoredSurface(intent)
	hosts := e.collectTaskAndIntentHosts(taskID, intent)
	hostSet := map[string]bool{}
	for _, h := range pre.hosts {
		hostSet[h] = true
	}
	for _, h := range hosts {
		hostSet[h] = true
	}
	if host != "" {
		hostSet[host] = true
	}

	var (
		requestsDelta           int
		authChangedNow          bool
		bimodalDelta            bool
		cusumShift              bool
		newSkeletons            int
		templateExplosionActive bool
		bestDelta               int
		primaryTel              *agent.SurfaceTelemetrySummary
	)
	if e.m != nil && e.m.traffic != nil {
		// Prefer per-(taskID, intentID) telemetry attributed directly via HMAC
		// proxy credentials so concurrent workers on the same host never pollute
		// each other's surface or verified-gain accounting.
		intentDeltas := e.m.traffic.TakeIntentTelemetry(taskID, intent.ID)
		if len(intentDeltas) > 0 {
			for _, d := range intentDeltas {
				k := d.Host + "|" + d.Skeleton
				delta := d.Probes
				if !pre.hasIntentSnap {
					// Synthetic test pre-snapshot without snapshotIntentTelemetry.
					delta = d.Probes - pre.probes[k]
				}
				if delta <= 0 {
					continue
				}
				hostSet[d.Host] = true
				requestsDelta += delta
				if d.NewSkeleton && !pre.skeletons[k] && !d.Tripped {
					newSkeletons++
				}
				if d.AuthChanges > 0 {
					authChangedNow = true
				}
				if d.BimodalHits > 0 {
					bimodalDelta = true
				}
				if d.CUSUMShifts > 0 {
					cusumShift = true
				}
				if delta > bestDelta {
					bestDelta = delta
					host = d.Host
					skeleton = d.Skeleton
					summary := agent.SurfaceTelemetrySummaryFromTraffic(d.Snapshot)
					primaryTel = &summary
				}
			}
		} else {
			for h := range hostSet {
				for _, st := range e.m.traffic.SnapshotTelemetryForTask(taskID, h) {
					k := st.Host + "|" + st.Skeleton
					delta := st.Probes - pre.probes[k]
					if delta <= 0 {
						continue
					}
					requestsDelta += delta
					if !pre.skeletons[k] && !st.Tripped {
						newSkeletons++
					}
					if st.AuthChangeCount > pre.authChanges[k] {
						authChangedNow = true
					}
					if st.BimodalHits > pre.bimodalHits[k] {
						bimodalDelta = true
					}
					if st.CUSUMShiftCount > pre.cusumShifts[k] {
						cusumShift = true
					}
					if delta > bestDelta {
						bestDelta = delta
						host = st.Host
						skeleton = st.Skeleton
						summary := agent.SurfaceTelemetrySummaryFromTraffic(st)
						primaryTel = &summary
					}
				}
			}
		}
	}

	surfaceTarpitSignals := e.collectTarpitSignalsFor(taskID, host, skeleton, hostSet)
	for _, sig := range surfaceTarpitSignals {
		if sig.Kind == string(traffic.TarpitTemplateExplosion) {
			templateExplosionActive = true
		}
	}

	verifiedGain := agent.ComputeVerifiedGain(agent.VerifiedGainInput{
		VerifiedFindingsDelta:    wrote.Findings,
		NewInScopeAssetsDelta:    wrote.Assets,
		AuthStateChanged:         authChangedNow,
		BimodalOracleDelta:       bimodalDelta,
		CUSUMShiftDetected:       cusumShift,
		NewTrafficSkeletonsDelta: newSkeletons,
		TemplateExplosionActive:  templateExplosionActive,
	})

	policy := e.SurfacePolicy()
	sKey := agent.SurfaceKey{
		Host:         host,
		Skeleton:     skeleton,
		RootIntentID: rootIntentID,
	}.Normalize()

	sb, trippedNow, err := ledger.RecordSurfaceAttempt(dbCtx, taskID, db.SurfaceAttemptDelta{
		SurfaceKey:        sKey.Key(),
		Host:              sKey.Host,
		Skeleton:          sKey.Skeleton,
		RootIntentID:      rootIntentID,
		TokensDelta:       usedTokens,
		RequestsDelta:     requestsDelta,
		Exhausted:         state == "exhausted",
		VerifiedGain:      verifiedGain,
		VerifiedFindings:  wrote.Findings,
		MaxZeroGainStreak: policy.MaxZeroGainStreak,
		MaxAttempts:       policy.MaxAttempts,
		MaxSurfaceTokens:  policy.MaxSurfaceTokens,
	})
	if err != nil {
		log.Printf("[surface] task %s record attempt for %s failed: %v", t.ID, sKey.Key(), err)
		return
	}

	if verifiedGain > 0 {
		e.zeroGainRounds.Store(t.ID, 0)
		if !trippedNow && (wrote.Findings > 0 || authChangedNow) && sKey.Host != "" {
			reason := "auth_state_changed"
			if wrote.Findings > 0 {
				reason = "verified_finding"
			}
			if n, hErr := ledger.HalfOpenSurfacesByHost(dbCtx, taskID, sKey.Host, reason); hErr == nil && n > 0 {
				log.Printf("[surface] task %s half-opened %d breakers on host %s (%s)", t.ID, n, sKey.Host, reason)
			}
		}
		if !trippedNow {
			return
		}
	}

	// Layer 2 StallAuditor runs ONLY on structural trigger (zero_gain_streak >= 2
	// or tarpit signal or fresh breaker trip).
	structuralTrigger := sb.ZeroGainStreak >= policy.AuditTriggerStreak || len(surfaceTarpitSignals) > 0 || trippedNow
	if !structuralTrigger {
		return
	}

	auditor := e.stallAuditorFor(t)
	if auditor == nil {
		if len(surfaceTarpitSignals) > 0 && sb.State != db.BreakerOpen && !bimodalDelta && !authChangedNow {
			_ = ledger.TripSurfaceBreaker(dbCtx, taskID, sb.SurfaceKey, sb.Host, sb.Skeleton, sb.RootIntentID,
				fmt.Sprintf("tarpit_signal:%s", surfaceTarpitSignals[0].Kind))
		}
		return
	}

	// Honor StopTask / Pause / Delete / cancellation promptly before invoking
	// the LLM-backed StallAuditor so shutdown never blocks waiting on an audit.
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil || e.IsPaused(t.ID) || e.IsDeleting(t.ID) || e.isSettling(t.ID) {
		return
	}

	auditReq := agent.StallAuditRequest{
		TaskGoal:      t.Goal,
		Budget:        sb,
		Telemetry:     primaryTel,
		TarpitSignals: surfaceTarpitSignals,
		RecentActions: recentActions,
	}
	if e.m != nil && e.m.traffic != nil && sb.Host != "" {
		hostForAudit := sb.Host
		auditReq.ExchangeProvider = func(_ context.Context) []agent.ExchangeSample {
			return e.extractExchangeSamples(hostForAudit, 4)
		}
	}

	auditCtx, auditCancel := context.WithTimeout(ctx, 25*time.Second)
	e.BeginLLMCall(t.ID)
	verdict, err := auditor.AuditStall(auditCtx, auditReq)
	e.EndLLMCall(t.ID)
	auditCancel()
	if err != nil {
		log.Printf("[stall-auditor] task %s surface=%s audit failed: %v", t.ID, sb.SurfaceKey, err)
		return
	}
	if e.IsDeleting(t.ID) {
		return
	}

	postDBCtx, postDBCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer postDBCancel()

	extendReqs := policy.ClampExtensionRequests(verdict.ExtendRequests)
	switch {
	case verdict.Classification == agent.StallClassTargetLaborTarpit || verdict.Action == agent.StallActionQuarantine:
		reason := "tarpit_containment"
		if verdict.Reason != "" {
			reason += ": " + verdict.Reason
		}
		if tripErr := ledger.TripSurfaceBreaker(postDBCtx, taskID, sb.SurfaceKey, sb.Host, sb.Skeleton, sb.RootIntentID, reason); tripErr != nil {
			log.Printf("[surface] task %s trip breaker failed: %v", t.ID, tripErr)
		} else {
			e.emitActivity(t, db.Activity{
				Worker:  "system",
				Kind:    "text",
				Summary: fmt.Sprintf("表面 %s 已隔离（%s）", sb.SurfaceKey, reason),
				Detail:  fmt.Sprintf("StallAuditor stage=%d classification=%s action=%s reason=%s", verdict.Stage, verdict.Classification, verdict.Action, verdict.Reason),
			})
		}

	case verdict.Classification == agent.StallClassLegitDeepExploit && verdict.Action == agent.StallActionExtendOnce:
		updated, granted, grantErr := ledger.GrantSurfaceExtension(postDBCtx, taskID, sb.SurfaceKey, policy.ClampMaxExtensions(policy.MaxExtensions))
		if grantErr != nil {
			log.Printf("[surface] task %s grant extension failed: %v", t.ID, grantErr)
			return
		}
		if !granted {
			_ = ledger.TripSurfaceBreaker(postDBCtx, taskID, sb.SurfaceKey, sb.Host, sb.Skeleton, sb.RootIntentID, "extension_cap_reached")
			e.emitActivity(t, db.Activity{
				Worker:  "system",
				Kind:    "text",
				Summary: fmt.Sprintf("表面 %s 延展次数已达上限，已熔断隔离", sb.SurfaceKey),
				Detail:  fmt.Sprintf("extensions_granted=%d", updated.ExtensionsGranted),
			})
			return
		}
		if e.m != nil && e.m.traffic != nil && extendReqs > 0 && sb.Host != "" {
			if _, extErr := e.m.traffic.ExtendSurfaceBudget(taskID, sb.Host, sb.Skeleton, extendReqs); extErr != nil {
				log.Printf("[surface] task %s egress extend %s%s: %v", t.ID, sb.Host, sb.Skeleton, extErr)
			}
		}
		e.emitActivity(t, db.Activity{
			Worker:  "system",
			Kind:    "text",
			Summary: fmt.Sprintf("表面 %s 获批一次受限延展（+%d 请求，第 %d 次）", sb.SurfaceKey, extendReqs, updated.ExtensionsGranted),
			Detail:  verdict.Reason,
		})

	case verdict.Classification == agent.StallClassDeadEnd || verdict.Action == agent.StallActionPivot:
		if trippedNow || sb.ZeroGainStreak >= policy.MaxZeroGainStreak {
			reason := "dead_end"
			if verdict.Reason != "" {
				reason += ": " + verdict.Reason
			}
			_ = ledger.TripSurfaceBreaker(postDBCtx, taskID, sb.SurfaceKey, sb.Host, sb.Skeleton, sb.RootIntentID, reason)
		}
	}
}

func (e *Engine) collectTarpitSignalsFor(taskID int64, host, skeleton string, hostSet map[string]bool) []agent.TarpitSummary {
	seen := map[string]agent.TarpitSummary{}
	add := func(sig agent.TarpitSummary) {
		h := strings.ToLower(strings.TrimSpace(sig.Host))
		if host != "" && h != "" && !strings.EqualFold(h, host) && !hostSet[h] {
			return
		}
		if skeleton != "" && sig.Skeleton != "" && sig.Skeleton != skeleton && !strings.EqualFold(sig.Kind, string(traffic.TarpitTemplateExplosion)) {
			// Still keep same-host signals if we have no host-specific filter.
			if host != "" && !strings.EqualFold(h, host) {
				return
			}
		}
		key := sig.Kind + "|" + h + "|" + sig.Skeleton
		seen[key] = sig
	}

	if e != nil && e.m != nil && e.m.traffic != nil {
		for _, sig := range e.m.traffic.TrippedSignalsForTask(taskID) {
			add(agent.TarpitSummaryFromSignal(sig))
		}
	}
	if e != nil {
		e.tarpitMu.Lock()
		for h, list := range e.tarpitByTask[taskID] {
			if len(hostSet) > 0 && !hostSet[h] && (host == "" || !strings.EqualFold(h, host)) {
				continue
			}
			for _, sig := range list {
				add(sig)
			}
		}
		e.tarpitMu.Unlock()
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]agent.TarpitSummary, 0, len(seen))
	for _, v := range seen {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Host != out[j].Host {
			return out[i].Host < out[j].Host
		}
		if out[i].Skeleton != out[j].Skeleton {
			return out[i].Skeleton < out[j].Skeleton
		}
		return out[i].Kind < out[j].Kind
	})
	return out
}

func (e *Engine) extractExchangeSamples(host string, limit int) []agent.ExchangeSample {
	if e == nil || e.m == nil || e.m.traffic == nil || host == "" {
		return nil
	}
	metas, err := e.m.traffic.Search(host, 0, limit)
	if err != nil || len(metas) == 0 {
		return nil
	}
	samples := make([]agent.ExchangeSample, 0, len(metas))
	for _, meta := range metas {
		req, resp, err := e.m.traffic.Get(meta.ID)
		if err != nil {
			continue
		}
		path := meta.URL
		if u, err := url.Parse(meta.URL); err == nil && u.Path != "" {
			path = u.Path
		}
		samples = append(samples, agent.ExchangeSample{
			Method:      meta.Method,
			Path:        path,
			Status:      meta.Status,
			ReqExcerpt:  req,
			RespExcerpt: resp,
		})
	}
	return samples
}

// HalfOpenTaskSurfaces transitions open surface breakers for all hosts linked
// to taskID into half_open upon a material new host signal (verified finding,
// auth state change, or human add_hint).
func (e *Engine) HalfOpenTaskSurfaces(ctx context.Context, t *Task, taskID int64, reason string) int64 {
	ledger := e.SurfaceLedger()
	if ledger == nil || taskID <= 0 {
		return 0
	}
	if ctx == nil {
		ctx = context.Background()
	}
	hosts := e.collectTaskAndIntentHosts(taskID, nil)
	var total int64
	for _, h := range hosts {
		n, err := ledger.HalfOpenSurfacesByHost(ctx, taskID, h, reason)
		if err == nil {
			total += n
		}
	}
	if total > 0 && t != nil {
		log.Printf("[surface] task %s half-opened %d surface breakers (%s)", t.ID, total, reason)
	}
	return total
}

// HostTelemetrySnapshot gathers host-owned Layer 1/4/5 telemetry for planner
// situational JSON (trailing user turn only — never the cached system prefix).
func (e *Engine) HostTelemetrySnapshot(ctx context.Context, t *Task) agent.HostTelemetrySnapshot {
	if e == nil || t == nil {
		return agent.HostTelemetrySnapshot{}
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	snap := agent.HostTelemetrySnapshot{}

	if t.Guard != nil {
		if attr := t.Guard.Attributions(); len(attr) > 0 {
			snap.GuardAttributions = attr
		}
	}

	var budgets []db.SurfaceBudget
	var budgetCfg db.TaskBudgetConfig
	if ledger := e.SurfaceLedger(); ledger != nil && taskID > 0 {
		opCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if list, err := ledger.ListSurfaceBudgets(opCtx, taskID); err == nil {
			budgets = list
			snap.SurfaceBudgets = list
		}
		if cfg, err := ledger.GetTaskBudgets(opCtx, taskID); err == nil {
			budgetCfg = cfg
		}
		cancel()
	}

	hosts := e.collectTaskAndIntentHosts(taskID, nil)
	hostSet := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		hostSet[h] = true
	}
	if sigs := e.collectTarpitSignalsFor(taskID, "", "", hostSet); len(sigs) > 0 {
		snap.TarpitWarnings = sigs
	}

	var tokensUsed int64
	if t.Store != nil {
		if u, err := t.Store.TokenTotal(); err == nil {
			tokensUsed = int64(u.InputTokens + u.OutputTokens)
		}
	}
	var requestsUsed int64
	openBreakers := 0
	for _, sb := range budgets {
		requestsUsed += int64(sb.Requests)
		if sb.State == db.BreakerOpen {
			openBreakers++
		}
	}
	maxStall := budgetCfg.MaxStallRounds
	if maxStall <= 0 {
		maxStall = e.SurfacePolicy().DefaultMaxStallRounds
	}
	zeroGain := e.getZeroGainRounds(t.ID)
	if len(budgets) > 0 || len(snap.TarpitWarnings) > 0 || budgetCfg.BudgetTokens > 0 || budgetCfg.BudgetRequests > 0 || zeroGain > 0 {
		snap.TaskBudgetStatus = &agent.TaskBudgetStatus{
			TokensUsed:            tokensUsed,
			BudgetTokens:          budgetCfg.BudgetTokens,
			RequestsUsed:          requestsUsed,
			BudgetRequests:        budgetCfg.BudgetRequests,
			ZeroGainPlannerRounds: zeroGain,
			MaxStallRounds:        maxStall,
			OpenBreakers:          openBreakers,
		}
	}
	return snap
}

func (e *Engine) buildStopEvaluationInput(ctx context.Context, t *Task, taskID int64, plannerReturnedNoWork bool) agent.StopEvaluationInput {
	in := agent.StopEvaluationInput{
		ZeroGainPlannerRounds: e.getZeroGainRounds(t.ID),
		MaxStallRounds:        e.SurfacePolicy().DefaultMaxStallRounds,
		PlannerReturnedNoWork: plannerReturnedNoWork,
	}
	if t == nil || t.Store == nil {
		return in
	}
	if open, err := t.Store.HasOpenGoal(); err == nil {
		in.HasOpenGoals = open
	}
	if active, err := t.Store.HasActiveIntent(); err == nil {
		in.HasActiveIntents = active
	}
	if u, err := t.Store.TokenTotal(); err == nil {
		in.TaskTokensUsed = int64(u.InputTokens + u.OutputTokens)
	}
	if ledger := e.SurfaceLedger(); ledger != nil && taskID > 0 {
		opCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if cfg, err := ledger.GetTaskBudgets(opCtx, taskID); err == nil {
			in.TaskBudgetTokens = cfg.BudgetTokens
			in.TaskBudgetRequests = cfg.BudgetRequests
			if cfg.MaxStallRounds > 0 {
				in.MaxStallRounds = cfg.MaxStallRounds
			}
		}
		if list, err := ledger.ListSurfaceBudgets(opCtx, taskID); err == nil {
			in.SurfaceBudgets = list
			for _, sb := range list {
				in.TaskRequestsUsed += int64(sb.Requests)
			}
		}
		cancel()
	}
	hosts := e.collectTaskAndIntentHosts(taskID, nil)
	hostSet := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		hostSet[h] = true
	}
	in.TarpitSignals = e.collectTarpitSignalsFor(taskID, "", "", hostSet)
	return in
}

func (e *Engine) executeHonestStop(ctx context.Context, t *Task, taskID int64, dec agent.StopDecision) {
	if e == nil || t == nil || !dec.ShouldStop {
		return
	}
	// Win the terminal status CAS FIRST so a concurrent completion ("done") is
	// never corrupted with a stale timeout stop_reason/outcome_meta.
	won, err := e.m.SetTaskStatusGuarded(t.ID, "timeout")
	if err != nil {
		log.Printf("[stop] task %s SetTaskStatusGuarded(timeout) failed: %v", t.ID, err)
		return
	}
	if !won {
		return
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if ledger := e.SurfaceLedger(); ledger != nil && taskID > 0 {
		if err := ledger.SetTaskStopOutcome(stopCtx, taskID, dec.StopReason, dec.OutcomeMeta); err != nil {
			log.Printf("[stop] task %s persist stop_reason=%s failed: %v", t.ID, dec.StopReason, err)
		}
	}
	metaRaw, _ := json.Marshal(dec.OutcomeMeta)
	e.emitActivity(t, db.Activity{
		Worker:   "system",
		Kind:     "text",
		Summary:  dec.Summary,
		Detail:   dec.Summary,
		Metadata: metaRaw,
	})
	e.cancelExec(t.ID, agent.Causef(dec.StopReason, dec.Summary, "host honest stop"))
	e.wakeWorkers(t.ID)
	log.Printf("[stop] task %s honest stop committed: status=timeout stop_reason=%s", t.ID, dec.StopReason)
}
