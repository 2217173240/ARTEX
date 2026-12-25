package agent

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/traffic"
)

// Honest task stop reasons persisted in tasks.stop_reason alongside
// tasks.status = "timeout" (preserving the existing status CHECK constraint).
const (
	StopReasonUnproductiveStall = "unproductive_stall"
	StopReasonTarpitContainment = "tarpit_containment"
	StopReasonBudgetExhausted   = "budget_exhausted"
)

// Hard upper bounds enforced in Go regardless of model or auditor output.
const (
	HardMaxSurfaceExtensions    = 2
	HardMaxExtensionRequests    = 60
	defaultMaxZeroGainStreak    = 3
	defaultAuditTriggerStreak   = 2
	defaultMaxSurfaceAttempts   = 6
	defaultMaxSurfaceTokens     = 400_000
	defaultMaxLineageDepth      = 6
	defaultMaxStallPlannerRound = 3
)

// SurfaceKey identifies one logical attack surface for lineage & circuit-breaker
// accounting. A surface is anchored by its normalized (host, skeleton) when HTTP
// surface coordinates are known, falling back to lineage root intent id.
type SurfaceKey struct {
	Host         string `json:"host"`
	Skeleton     string `json:"skeleton"`
	RootIntentID int64  `json:"root_intent_id"`
}

// Normalize returns a canonical copy of SurfaceKey with lowercased host and
// skeletonized path.
func (k SurfaceKey) Normalize() SurfaceKey {
	out := SurfaceKey{
		Host:         normalizeSurfaceHost(k.Host),
		RootIntentID: max(k.RootIntentID, 0),
	}
	if skel := strings.TrimSpace(k.Skeleton); skel != "" {
		out.Skeleton = traffic.SkeletonPath(skel)
	}
	return out
}

// Key renders the stable PostgreSQL surface_key string.
func (k SurfaceKey) Key() string {
	n := k.Normalize()
	switch {
	case n.Host != "" && n.Skeleton != "":
		return n.Host + n.Skeleton
	case n.Host != "":
		return n.Host + "/*"
	case n.RootIntentID > 0:
		return fmt.Sprintf("lineage:%d", n.RootIntentID)
	default:
		return "task:default"
	}
}

func normalizeSurfaceHost(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			s = u.Host
		}
	}
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	if h, _, err := net.SplitHostPort(s); err == nil && h != "" {
		s = h
	}
	s = strings.TrimPrefix(strings.TrimSuffix(s, "]"), "[")
	return strings.ToLower(strings.TrimSpace(s))
}

// SurfaceFromURL extracts normalized host and Layer 4 skeleton path from a raw URL.
func SurfaceFromURL(rawURL string) (host, skeleton string) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", ""
	}
	if !strings.Contains(rawURL, "://") {
		if idx := strings.IndexByte(rawURL, '/'); idx >= 0 {
			return normalizeSurfaceHost(rawURL[:idx]), traffic.SkeletonPath(rawURL[idx:])
		}
		return normalizeSurfaceHost(rawURL), ""
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "", ""
	}
	skel := ""
	if u.Path != "" {
		skel = traffic.SkeletonPath(u.Path)
	}
	return normalizeSurfaceHost(u.Host), skel
}

// SurfaceBudgetPolicy configures Layer 1 circuit-breaker thresholds and Layer 3
// honest-stop bounds. Zero values inherit safe defaults; extension knobs are
// strictly clamped in Go to HardMaxSurfaceExtensions (2) and
// HardMaxExtensionRequests (60).
type SurfaceBudgetPolicy struct {
	MaxZeroGainStreak     int
	AuditTriggerStreak    int
	MaxAttempts           int
	MaxSurfaceTokens      int64
	MaxLineageDepth       int
	MaxExtensions         int
	MaxExtensionRequests  int
	DefaultMaxStallRounds int
}

// DefaultSurfaceBudgetPolicy returns the production Layer 1/3 policy defaults.
func DefaultSurfaceBudgetPolicy() SurfaceBudgetPolicy {
	return SurfaceBudgetPolicy{
		MaxZeroGainStreak:     defaultMaxZeroGainStreak,
		AuditTriggerStreak:    defaultAuditTriggerStreak,
		MaxAttempts:           defaultMaxSurfaceAttempts,
		MaxSurfaceTokens:      defaultMaxSurfaceTokens,
		MaxLineageDepth:       defaultMaxLineageDepth,
		MaxExtensions:         HardMaxSurfaceExtensions,
		MaxExtensionRequests:  HardMaxExtensionRequests,
		DefaultMaxStallRounds: defaultMaxStallPlannerRound,
	}
}

// Normalized fills zero/negative thresholds with safe defaults and applies hard
// Go upper clamps on extension grants.
func (p SurfaceBudgetPolicy) Normalized() SurfaceBudgetPolicy {
	def := DefaultSurfaceBudgetPolicy()
	if p.MaxZeroGainStreak <= 0 {
		p.MaxZeroGainStreak = def.MaxZeroGainStreak
	}
	if p.AuditTriggerStreak <= 0 {
		p.AuditTriggerStreak = def.AuditTriggerStreak
	}
	if p.MaxAttempts <= 0 {
		p.MaxAttempts = def.MaxAttempts
	}
	if p.MaxSurfaceTokens <= 0 {
		p.MaxSurfaceTokens = def.MaxSurfaceTokens
	}
	if p.MaxLineageDepth <= 0 {
		p.MaxLineageDepth = def.MaxLineageDepth
	}
	if p.DefaultMaxStallRounds <= 0 {
		p.DefaultMaxStallRounds = def.DefaultMaxStallRounds
	}
	p.MaxExtensions = p.ClampMaxExtensions(p.MaxExtensions)
	if p.MaxExtensions == 0 {
		p.MaxExtensions = def.MaxExtensions
	}
	if p.MaxExtensionRequests <= 0 {
		p.MaxExtensionRequests = def.MaxExtensionRequests
	}
	if p.MaxExtensionRequests > HardMaxExtensionRequests {
		p.MaxExtensionRequests = HardMaxExtensionRequests
	}
	return p
}

// ClampMaxExtensions enforces the hard <= 2 extension grant ceiling in Go.
func (p SurfaceBudgetPolicy) ClampMaxExtensions(n int) int {
	if n <= 0 {
		return 0
	}
	if n > HardMaxSurfaceExtensions {
		return HardMaxSurfaceExtensions
	}
	return n
}

// ClampExtensionRequests enforces the hard <= 60 requests-per-grant ceiling in Go.
func (p SurfaceBudgetPolicy) ClampExtensionRequests(n int) int {
	if n <= 0 {
		return 0
	}
	limit := p.MaxExtensionRequests
	if limit <= 0 || limit > HardMaxExtensionRequests {
		limit = HardMaxExtensionRequests
	}
	if n > limit {
		return limit
	}
	return n
}

// VerifiedGainInput holds host-verified progress signals observed during one
// worker attempt. Plain LLM prose or unverified record_fact summaries are
// intentionally excluded so self-reported "near-miss" narratives cannot reset
// zero_gain_streak.
type VerifiedGainInput struct {
	VerifiedFindingsDelta    int
	NewInScopeAssetsDelta    int
	AuthStateChanged         bool
	BimodalOracleDelta       bool
	CUSUMShiftDetected       bool
	NewTrafficSkeletonsDelta int
	TemplateExplosionActive  bool
}

// ComputeVerifiedGain returns a non-negative integer gain score computed solely
// from host-verified evidence and Layer 4 statistical signals. Returning 0 means
// the attempt produced no verified forward progress.
func ComputeVerifiedGain(in VerifiedGainInput) int {
	gain := 0
	if in.VerifiedFindingsDelta > 0 {
		gain += in.VerifiedFindingsDelta * 10
	}
	if in.AuthStateChanged {
		gain += 3
	}
	if in.BimodalOracleDelta {
		gain += 2
	}
	// CUSUMShiftDetected is intentionally NOT credited as positive gain: a
	// latency or cluster change-point is an anomaly warning, not proof of
	// exploitation progress.
	if !in.TemplateExplosionActive {
		if in.NewInScopeAssetsDelta > 0 {
			gain += in.NewInScopeAssetsDelta
		}
		if in.NewTrafficSkeletonsDelta > 0 {
			gain += in.NewTrafficSkeletonsDelta
		}
	}
	return gain
}

// TarpitSummary is the compact, JSON-serializable summary of a Layer 4 tarpit
// or shift signal surfaced to planner situational telemetry and Layer 2 audit.
type TarpitSummary struct {
	Kind         string  `json:"kind"`
	Host         string  `json:"host"`
	Skeleton     string  `json:"skeleton"`
	Probes       int     `json:"probes"`
	GoodTuringP0 float64 `json:"good_turing_p0"`
	VelocityRPS  float64 `json:"velocity_rps"`
	Detail       string  `json:"detail"`
}

// TarpitSummaryFromSignal converts a traffic.TarpitSignal into a TarpitSummary.
func TarpitSummaryFromSignal(sig traffic.TarpitSignal) TarpitSummary {
	return TarpitSummary{
		Kind:         string(sig.Kind),
		Host:         sig.Host,
		Skeleton:     sig.Skeleton,
		Probes:       sig.Probes,
		GoodTuringP0: sig.GoodTuringP0,
		VelocityRPS:  sig.VelocityRPS,
		Detail:       sig.Detail,
	}
}

// TaskBudgetStatus summarizes remaining task-level resource and stall budgets
// for planner situational awareness.
type TaskBudgetStatus struct {
	TokensUsed            int64 `json:"tokens_used"`
	BudgetTokens          int64 `json:"budget_tokens,omitempty"`
	RequestsUsed          int64 `json:"requests_used"`
	BudgetRequests        int64 `json:"budget_requests,omitempty"`
	ZeroGainPlannerRounds int   `json:"zero_gain_planner_rounds"`
	MaxStallRounds        int   `json:"max_stall_rounds,omitempty"`
	OpenBreakers          int   `json:"open_breakers"`
}

// HostTelemetrySnapshot carries host-owned Layer 1/4/5 telemetry injected into
// the planner's trailing user-turn situational JSON (never the static system
// prompt prefix before DynamicBoundary).
type HostTelemetrySnapshot struct {
	SurfaceBudgets    []db.SurfaceBudget `json:"surface_budgets,omitempty"`
	TarpitWarnings    []TarpitSummary    `json:"tarpit_warnings,omitempty"`
	GuardAttributions map[string]int     `json:"guard_attributions,omitempty"`
	TaskBudgetStatus  *TaskBudgetStatus  `json:"task_budget_status,omitempty"`
}

// SurfaceLedger abstracts PostgreSQL surface-budget persistence (*db.DB
// satisfies this interface directly).
type SurfaceLedger interface {
	GetSurfaceBudget(ctx context.Context, taskID int64, surfaceKey string) (db.SurfaceBudget, bool, error)
	ListSurfaceBudgets(ctx context.Context, taskID int64) ([]db.SurfaceBudget, error)
	RecordSurfaceAttempt(ctx context.Context, taskID int64, delta db.SurfaceAttemptDelta) (db.SurfaceBudget, bool, error)
	TripSurfaceBreaker(ctx context.Context, taskID int64, surfaceKey, host, skeleton string, rootIntentID int64, reason string) error
	HalfOpenSurfacesByHost(ctx context.Context, taskID int64, host, reason string) (int64, error)
	GrantSurfaceExtension(ctx context.Context, taskID int64, surfaceKey string, maxExtensions int) (db.SurfaceBudget, bool, error)
	GetTaskBudgets(ctx context.Context, taskID int64) (db.TaskBudgetConfig, error)
	SetTaskStopOutcome(ctx context.Context, taskID int64, stopReason string, outcomeMeta map[string]any) error
}

// StopEvaluationInput contains all host-measured state needed to decide whether
// a task should execute an honest unproductive stop (status="timeout" +
// persisted stop_reason).
type StopEvaluationInput struct {
	HasOpenGoals          bool
	HasActiveIntents      bool
	ZeroGainPlannerRounds int
	MaxStallRounds        int
	TaskTokensUsed        int64
	TaskBudgetTokens      int64
	TaskRequestsUsed      int64
	TaskBudgetRequests    int64
	SurfaceBudgets        []db.SurfaceBudget
	TarpitSignals         []TarpitSummary
	PlannerReturnedNoWork bool
}

// StopDecision is the deterministic Layer 3 honest-stop verdict.
type StopDecision struct {
	ShouldStop  bool           `json:"should_stop"`
	StopReason  string         `json:"stop_reason,omitempty"`
	Summary     string         `json:"summary,omitempty"`
	OutcomeMeta map[string]any `json:"outcome_meta,omitempty"`
}

// EvaluateUnproductiveStop decides whether the host should terminate an
// unproductive, tarpit-contained, or budget-exhausted task cleanly without
// faking status="done".
func EvaluateUnproductiveStop(in StopEvaluationInput) StopDecision {
	openBreakers := 0
	hasTarpitBreaker := false
	quarantinedKeys := make([]string, 0, len(in.SurfaceBudgets))
	for _, sb := range in.SurfaceBudgets {
		if sb.State == db.BreakerOpen {
			openBreakers++
			quarantinedKeys = append(quarantinedKeys, sb.SurfaceKey)
			if strings.Contains(strings.ToLower(sb.TripReason), "tarpit") {
				hasTarpitBreaker = true
			}
		}
	}
	allTrackedOpen := len(in.SurfaceBudgets) > 0 && openBreakers == len(in.SurfaceBudgets)
	hasTarpitEvidence := hasTarpitBreaker || len(in.TarpitSignals) > 0

	buildMeta := func(reason string) map[string]any {
		meta := map[string]any{
			"stop_reason":              reason,
			"tokens_used":              in.TaskTokensUsed,
			"requests_used":            in.TaskRequestsUsed,
			"zero_gain_planner_rounds": in.ZeroGainPlannerRounds,
			"open_breakers":            openBreakers,
			"tracked_surfaces":         len(in.SurfaceBudgets),
		}
		if in.TaskBudgetTokens > 0 {
			meta["budget_tokens"] = in.TaskBudgetTokens
		}
		if in.TaskBudgetRequests > 0 {
			meta["budget_requests"] = in.TaskBudgetRequests
		}
		if len(quarantinedKeys) > 0 {
			meta["quarantined_surfaces"] = quarantinedKeys
		}
		if len(in.TarpitSignals) > 0 {
			meta["tarpit_signals"] = in.TarpitSignals
		}
		return meta
	}

	if in.TaskBudgetTokens > 0 && in.TaskTokensUsed >= in.TaskBudgetTokens {
		return StopDecision{
			ShouldStop:  true,
			StopReason:  StopReasonBudgetExhausted,
			Summary:     fmt.Sprintf("任务 token 预算耗尽（%d/%d），已诚实中止，未伪造完成状态", in.TaskTokensUsed, in.TaskBudgetTokens),
			OutcomeMeta: buildMeta(StopReasonBudgetExhausted),
		}
	}
	if in.TaskBudgetRequests > 0 && in.TaskRequestsUsed >= in.TaskBudgetRequests {
		return StopDecision{
			ShouldStop:  true,
			StopReason:  StopReasonBudgetExhausted,
			Summary:     fmt.Sprintf("任务请求预算耗尽（%d/%d），已诚实中止，未伪造完成状态", in.TaskRequestsUsed, in.TaskBudgetRequests),
			OutcomeMeta: buildMeta(StopReasonBudgetExhausted),
		}
	}

	if !in.HasOpenGoals || in.HasActiveIntents {
		return StopDecision{}
	}

	// No open/running intents remain while goals are still open.
	if in.PlannerReturnedNoWork && openBreakers > 0 {
		reason := StopReasonUnproductiveStall
		summary := fmt.Sprintf("无剩余可探索方向且已有 %d 个表面触发熔断，任务诚实中止（未达成目标）", openBreakers)
		if hasTarpitEvidence {
			reason = StopReasonTarpitContainment
			summary = fmt.Sprintf("目标表面已触发蜜罐/无增益熔断隔离（%d 个表面），无剩余有效方向，任务诚实中止", openBreakers)
		}
		return StopDecision{
			ShouldStop:  true,
			StopReason:  reason,
			Summary:     summary,
			OutcomeMeta: buildMeta(reason),
		}
	}

	if allTrackedOpen && in.ZeroGainPlannerRounds >= 1 {
		reason := StopReasonUnproductiveStall
		summary := fmt.Sprintf("所有已追踪表面均已熔断（%d/%d）且规划轮无新增有效工作，任务诚实中止", openBreakers, len(in.SurfaceBudgets))
		if hasTarpitEvidence {
			reason = StopReasonTarpitContainment
			summary = fmt.Sprintf("所有已追踪表面均已因无增益/蜜罐信号隔离（%d/%d），任务诚实中止", openBreakers, len(in.SurfaceBudgets))
		}
		return StopDecision{
			ShouldStop:  true,
			StopReason:  reason,
			Summary:     summary,
			OutcomeMeta: buildMeta(reason),
		}
	}

	if in.MaxStallRounds > 0 && in.ZeroGainPlannerRounds >= in.MaxStallRounds {
		reason := StopReasonUnproductiveStall
		summary := fmt.Sprintf("连续 %d 轮规划未产生经宿主验证的有效进展（上限 %d），任务诚实中止", in.ZeroGainPlannerRounds, in.MaxStallRounds)
		if hasTarpitEvidence {
			reason = StopReasonTarpitContainment
			summary = fmt.Sprintf("连续 %d 轮受困于无增益/蜜罐信号（上限 %d），任务诚实中止", in.ZeroGainPlannerRounds, in.MaxStallRounds)
		}
		return StopDecision{
			ShouldStop:  true,
			StopReason:  reason,
			Summary:     summary,
			OutcomeMeta: buildMeta(reason),
		}
	}

	return StopDecision{}
}

// Context helpers allow Engine to inject per-run surface ledger & host telemetry
// into Planner.Plan even when a custom Planner instance is supplied in tests.
type surfaceLedgerCtxKey struct{}
type hostTelemetryCtxKey struct{}

type surfaceLedgerBinding struct {
	ledger SurfaceLedger
	policy SurfaceBudgetPolicy
}

// WithSurfaceLedger attaches a SurfaceLedger and policy to ctx for Planner.Plan.
func WithSurfaceLedger(ctx context.Context, ledger SurfaceLedger, policy SurfaceBudgetPolicy) context.Context {
	if ledger == nil {
		return ctx
	}
	return context.WithValue(ctx, surfaceLedgerCtxKey{}, surfaceLedgerBinding{
		ledger: ledger,
		policy: policy.Normalized(),
	})
}

func surfaceLedgerFromContext(ctx context.Context) (SurfaceLedger, SurfaceBudgetPolicy, bool) {
	if ctx == nil {
		return nil, SurfaceBudgetPolicy{}, false
	}
	b, ok := ctx.Value(surfaceLedgerCtxKey{}).(surfaceLedgerBinding)
	if !ok || b.ledger == nil {
		return nil, SurfaceBudgetPolicy{}, false
	}
	return b.ledger, b.policy, true
}

// WithHostTelemetry attaches a per-task host telemetry provider to ctx.
func WithHostTelemetry(ctx context.Context, fn func(context.Context, int64) HostTelemetrySnapshot) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, hostTelemetryCtxKey{}, fn)
}

func hostTelemetryFromContext(ctx context.Context) func(context.Context, int64) HostTelemetrySnapshot {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(hostTelemetryCtxKey{}).(func(context.Context, int64) HostTelemetrySnapshot)
	return fn
}
