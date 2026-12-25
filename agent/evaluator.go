package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	acperm "github.com/Autumn-27/norma/permission"
)

// Isolated evaluator gate.
//
// A model that both produces a claim and judges it tends to grade its own work
// generously. The gate lets an independent judge — by default a fresh,
// tool-less model session that sees only the claim and its evidence, like the
// retester's isolated conversation — review a finding before it is recorded
// and a goal proof before it closes the task. Quantitative conditions are
// checked in Go against measured values, never by the judge's arithmetic.
//
// The gate is optional: a ToolSet without one behaves exactly as before.

// Verdict is the judge's structured decision.
type Verdict string

const (
	VerdictPass         Verdict = "pass"
	VerdictReject       Verdict = "reject"
	VerdictInconclusive Verdict = "inconclusive"
)

// Requirement is one quantitative acceptance condition of a goal, e.g.
// {metric: "coverage_pct", op: ">=", required: 100}. The judge (or the planner)
// declares it; Go compares it with the measured value.
type Requirement struct {
	Metric   string  `json:"metric"`
	Op       string  `json:"op,omitempty"` // ">=" (default) or "=="
	Required float64 `json:"required"`
}

// Evaluation is a judge's answer.
type Evaluation struct {
	Verdict      Verdict       `json:"verdict"`
	Reason       string        `json:"reason"`
	Requirements []Requirement `json:"requirements,omitempty"`
}

// FindingClaim is what the judge sees of a finding about to be recorded.
type FindingClaim struct {
	TaskID       int64  `json:"task_id"`
	IntentID     int64  `json:"intent_id"`
	VulnClass    string `json:"vulnclass"`
	Name         string `json:"name"`
	Severity     string `json:"severity"`
	Summary      string `json:"summary"`
	Evidence     string `json:"evidence"`
	TrafficRefs  int    `json:"traffic_refs"`
	ReportedFrom string `json:"reported_by"`
}

// GoalClaim is what the judge sees of a goal proof about to close a goal.
type GoalClaim struct {
	TaskID     int64              `json:"task_id"`
	GoalID     int64              `json:"goal_id"`
	Goal       string             `json:"goal"`
	EvidenceID int64              `json:"evidence_id"`
	Evidence   string             `json:"evidence"`
	Reason     string             `json:"reason"`
	Metrics    map[string]float64 `json:"measured_metrics"`
}

// FindingEvaluator reviews a finding before it is recorded.
type FindingEvaluator interface {
	EvaluateFinding(ctx context.Context, claim FindingClaim) (Evaluation, error)
}

// GoalEvaluator reviews a goal proof before the goal is marked met.
type GoalEvaluator interface {
	EvaluateGoal(ctx context.Context, claim GoalClaim) (Evaluation, error)
}

// EvaluatorGate wires the optional judges into a ToolSet. A reject always
// blocks; BlockInconclusive also blocks when the judge cannot decide (or
// fails). Otherwise inconclusive results are recorded next to the claim.
type EvaluatorGate struct {
	Finding           FindingEvaluator
	Goal              GoalEvaluator
	BlockInconclusive bool
}

// SetEvaluatorGate attaches the optional evaluator gate.
func (t *ToolSet) SetEvaluatorGate(g EvaluatorGate) { t.evaluator = g }

// errEvaluatorRejected marks a claim the gate refused.
var errEvaluatorRejected = errors.New("独立复核未通过")

// gateDecision applies the gate policy. It returns an annotation to keep with
// the claim (empty on a clean pass) or an error when the claim must not land.
func (g EvaluatorGate) gateDecision(ev Evaluation, err error) (string, error) {
	if err != nil {
		ev = Evaluation{Verdict: VerdictInconclusive, Reason: "复核不可用：" + err.Error()}
	}
	switch ev.Verdict {
	case VerdictPass:
		return "", nil
	case VerdictReject:
		return "", fmt.Errorf("%w：%s", errEvaluatorRejected, strings.TrimSpace(ev.Reason))
	default:
		if g.BlockInconclusive {
			return "", fmt.Errorf("%w（无法确认）：%s", errEvaluatorRejected, strings.TrimSpace(ev.Reason))
		}
		return "独立复核：无法确认（" + strings.TrimSpace(ev.Reason) + "）", nil
	}
}

// evaluateFinding runs the finding judge, if any, on a finding about to be
// recorded.
func (t *ToolSet) evaluateFinding(ctx context.Context, in db.RecordFindingInput, trafficRefs int) (string, error) {
	if t.evaluator.Finding == nil {
		return "", nil
	}
	ev, err := t.evaluator.Finding.EvaluateFinding(ctx, FindingClaim{
		TaskID: in.TaskID, IntentID: in.IntentID, VulnClass: in.VulnClass, Name: in.Name,
		Severity: in.Severity, Summary: in.Summary, Evidence: in.Evidence,
		TrafficRefs: trafficRefs, ReportedFrom: in.Worker,
	})
	return t.evaluator.gateDecision(ev, err)
}

// Measured metrics available to quantitative goal checks, read from the same
// snapshot the planner sees.
const (
	MetricCoveragePct   = "coverage_pct"
	MetricFindingsTotal = "findings_total"
	MetricFactsTotal    = "facts_total"
)

// measuredMetrics extracts the numeric goal metrics from a graph overview.
// Missing or non-numeric values are absent (unknown), never zero.
func measuredMetrics(overview map[string]any) map[string]float64 {
	out := map[string]float64{}
	failed, _ := overview["query_errors"].(map[string]string)
	if cov, ok := overview["coverage"].(map[string]any); ok {
		if v, ok := asFloat(cov["pct"]); ok {
			out[MetricCoveragePct] = v
		}
	}
	for metric, field := range map[string]string{MetricFindingsTotal: "findings_total", MetricFactsTotal: "facts"} {
		if _, bad := failed[field]; bad {
			continue // a failed count is unknown, not zero
		}
		if v, ok := asFloat(overview[field]); ok {
			out[metric] = v
		}
	}
	return out
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case *float64:
		if n == nil {
			return 0, false
		}
		return *n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// checkRequirements is the deterministic quantitative guard: every declared
// requirement must name a known, measured metric whose value satisfies it.
// Unknown metrics or unmeasured values fail closed.
func checkRequirements(reqs []Requirement, measured map[string]float64) error {
	var unmet []string
	for _, r := range reqs {
		metric := strings.TrimSpace(r.Metric)
		got, ok := measured[metric]
		if !ok {
			unmet = append(unmet, fmt.Sprintf("%s 实测值未知", metric))
			continue
		}
		switch strings.TrimSpace(r.Op) {
		case "", ">=":
			if got < r.Required {
				unmet = append(unmet, fmt.Sprintf("%s=%g 未达到 %g", metric, got, r.Required))
			}
		case "==":
			if got != r.Required {
				unmet = append(unmet, fmt.Sprintf("%s=%g 不等于 %g", metric, got, r.Required))
			}
		default:
			unmet = append(unmet, fmt.Sprintf("%s 使用了不支持的比较 %q（仅 >= 或 ==）", metric, r.Op))
		}
	}
	if len(unmet) > 0 {
		return fmt.Errorf("量化条件未满足：%s", strings.Join(unmet, "；"))
	}
	return nil
}

// guardGoalProof runs the quantitative guard and the goal judge before a goal
// is marked met. It returns an annotation for the tool result, or an error
// that blocks the proof.
func (t *ToolSet) guardGoalProof(ctx context.Context, goalID, evidenceID int64, reason string, declared []Requirement) (string, error) {
	if len(declared) == 0 && t.evaluator.Goal == nil {
		return "", nil
	}
	measured := measuredMetrics(t.graphOverviewData())
	if err := checkRequirements(declared, measured); err != nil {
		return "", err
	}
	if t.evaluator.Goal == nil {
		return "", nil
	}
	claim := GoalClaim{TaskID: t.taskID, GoalID: goalID, EvidenceID: evidenceID, Reason: reason, Metrics: measured}
	if n, err := t.ts.GetNode(goalID); err == nil && n != nil {
		claim.Goal = string(n.Payload)
	}
	if n, err := t.ts.GetNodeWithSources(evidenceID); err == nil && n != nil {
		claim.Evidence = string(n.Payload)
	}
	ev, err := t.evaluator.Goal.EvaluateGoal(ctx, claim)
	if err == nil && ev.Verdict != VerdictReject {
		// The judge may surface quantitative conditions implied by the goal
		// text; Go, not the judge, decides whether they hold.
		if qerr := checkRequirements(ev.Requirements, measured); qerr != nil {
			return "", qerr
		}
	}
	return t.evaluator.gateDecision(ev, err)
}

// IsolatedEvaluator is the default judge: every evaluation is a fresh model
// session with no shared history and no tools, fed only the claim (wrapped as
// untrusted data). It returns inconclusive when the reply is not a valid
// structured verdict.
type IsolatedEvaluator struct {
	Provider             llm.Provider
	NonStreaming         bool
	MaxTokens            int
	NonStreamingResolver func() bool
	MaxTokensResolver    func() int
}

const evaluatorFindingSystem = `你是授权渗透测试系统的独立复核者。你没有参与发现过程，只根据给你的漏洞声明及其证据判断：证据是否表明该漏洞在本次测试中被真实触发并可复现。
- pass：证据包含实际请求/命令与响应/输出，且直接支持漏洞结论。
- reject：证据只是版本/指纹匹配、推测、外部资料，或与结论矛盾。
- inconclusive：证据不足以判断。
只输出一个 JSON 对象：{"verdict":"pass|reject|inconclusive","reason":"一句话依据"}`

const evaluatorGoalSystem = `你是授权渗透测试系统的独立复核者。你没有参与测试，只判断给定证据是否真正满足给定目标。
- pass：证据直接满足目标的全部要求。
- reject：证据不满足目标，或只满足其中一部分。
- inconclusive：信息不足以判断。
若目标含量化条件，把它们写进 requirements，metric 只能取 coverage_pct / findings_total / facts_total，系统会用 measured_metrics 实测值核对（你不必自己比较）。
只输出一个 JSON 对象：{"verdict":"pass|reject|inconclusive","reason":"一句话依据","requirements":[{"metric":"...","op":">=","required":0}]}`

// EvaluateFinding implements FindingEvaluator.
func (e *IsolatedEvaluator) EvaluateFinding(ctx context.Context, c FindingClaim) (Evaluation, error) {
	return e.run(ctx, evaluatorFindingSystem, "finding_claim", c)
}

// EvaluateGoal implements GoalEvaluator.
func (e *IsolatedEvaluator) EvaluateGoal(ctx context.Context, c GoalClaim) (Evaluation, error) {
	return e.run(ctx, evaluatorGoalSystem, "goal_claim", c)
}

func (e *IsolatedEvaluator) run(ctx context.Context, system, source string, claim any) (Evaluation, error) {
	reply, err := e.runRaw(ctx, system, source, claim)
	if err != nil {
		return Evaluation{}, err
	}
	return parseEvaluation(reply), nil
}

// runRaw runs one isolated, tool-less model evaluation session with untrusted-data
// framing and returns the raw assistant text. Shared by finding/goal evaluators and
// the Layer 2 StallAuditor so every independent judge uses the exact same isolation
// boundary.
func (e *IsolatedEvaluator) runRaw(ctx context.Context, system, source string, payload any) (string, error) {
	if e == nil || e.Provider == nil {
		return "", errors.New("evaluator provider not configured")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	nonStreaming := e.NonStreaming
	if e.NonStreamingResolver != nil {
		nonStreaming = e.NonStreamingResolver()
	}
	maxTokens := e.MaxTokens
	if e.MaxTokensResolver != nil {
		maxTokens = e.MaxTokensResolver()
	}
	// A fresh session per evaluation: no shared history, no tools.
	reply, _, err := captureRun(ctx, agentcore.Options{
		Provider:       e.Provider,
		SystemPrompt:   []string{system + untrustedDataRule},
		PermissionMode: acperm.ModeBypass, // no tools: nothing to permit
		MaxTurns:       1,
		NonStreaming:   nonStreaming,
		MaxTokens:      maxTokens,
	}, WrapUntrustedData(source, string(raw)), nil)
	if err != nil {
		return "", err
	}
	return reply, nil
}

// parseEvaluation reads the judge's JSON object. Anything that is not a valid
// verdict is inconclusive — never an implicit pass.
func parseEvaluation(reply string) Evaluation {
	start, end := strings.Index(reply, "{"), strings.LastIndex(reply, "}")
	if start < 0 || end <= start {
		return Evaluation{Verdict: VerdictInconclusive, Reason: "复核者未返回结构化结论"}
	}
	var ev Evaluation
	if err := json.Unmarshal([]byte(reply[start:end+1]), &ev); err != nil {
		return Evaluation{Verdict: VerdictInconclusive, Reason: "复核者结论无法解析"}
	}
	switch ev.Verdict {
	case VerdictPass, VerdictReject, VerdictInconclusive:
	default:
		return Evaluation{Verdict: VerdictInconclusive, Reason: fmt.Sprintf("复核者给出未知结论 %q", ev.Verdict)}
	}
	return ev
}
