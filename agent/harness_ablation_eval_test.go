package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/compaction"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

// Harness ablation eval: paired, deterministic checks that the subtraction
// work holds — prompts stay inside budget and never contradict the registered
// tools, provider failures are classified from typed errors, sessions are
// fail-closed, the evaluator gate blocks unverified claims, and the noa /
// cold-graph toggles are true on/off switches.

// --- (a) prompt budget and contradiction checks ---

func TestAblationPlannerPromptBudget(t *testing.T) {
	const budget = 1800
	if n := utf8.RuneCountInString(plannerDefaultTmpl); n > budget {
		t.Fatalf("plannerDefaultTmpl is %d runes, budget %d", n, budget)
	}
	if !strings.Contains(plannerDefaultTmpl, "{{.Goal}}") {
		t.Fatal("planner prompt lost the goal template variable")
	}
	for _, stale := range []string{"做完即停", "发散是好事"} {
		if strings.Contains(workerDefaultTmpl, stale) {
			t.Fatalf("workerDefaultTmpl still contains contradictory phrase %q", stale)
		}
	}
	if !strings.Contains(workerDefaultTmpl, "执行只针对领到的这一条意图；思考不设限") {
		t.Fatal("workerDefaultTmpl missing coherent scope-bounded exploration directive")
	}
}

// systemText joins every system segment the session would send.
func systemText(opts agentcore.Options) string {
	return strings.Join(append(append([]string{}, opts.SystemPrompt...), opts.AppendSystemPrompt...), "\n")
}

// The worker strips Grep/Glob; with noa on, the resident prompt must not teach
// a Grep call the model cannot make. Paired with a toolset that has Grep.
func TestAblationNoaPromptOnlyTeachesRegisteredSearchTools(t *testing.T) {
	enabled := func() bool { return true }
	cases := []struct {
		name      string
		tools     []actool.CoreTool
		wantGrep  bool
		wantShell bool
	}{
		{"worker toolset without Grep", defaultToolsExcept("MultiEdit", "Glob", "Grep"), false, true},
		{"full default toolset", actool.DefaultTools(), true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := agentcore.Options{SystemPrompt: []string{"static", "dynamic"}, DynamicBoundary: 1, Tools: tc.tools}
			enableNoa(&opts, enabled, t.TempDir(), "ablation", 100000, nil)
			sys := systemText(opts)
			if !strings.Contains(sys, "noa context management") {
				t.Fatal("noa prompt not installed")
			}
			if got := strings.Contains(sys, "Grep("); got != tc.wantGrep {
				t.Fatalf("Grep( taught=%v, want %v:\n%s", got, tc.wantGrep, sys)
			}
			if got := strings.Contains(sys, "Bash(command="); got != tc.wantShell {
				t.Fatalf("Bash search fallback=%v, want %v:\n%s", got, tc.wantShell, sys)
			}
		})
	}
}

func TestAblationNoToolDescriptionDiscouragesItsOwnUse(t *testing.T) {
	for _, seed := range BuiltinToolSeeds() {
		raw, _ := json.Marshal(seed.Schema)
		text := seed.Desc + string(raw)
		for _, anti := range []string{"通常不推荐", "【通常不"} {
			if strings.Contains(text, anti) {
				t.Errorf("tool %s advertises itself as not recommended (%q)", seed.Key, anti)
			}
		}
	}
}

// fakeFindingTool records the input its handler receives.
func fakeFindingTool(name string, schema map[string]any, got *json.RawMessage) actool.CoreTool {
	return writeTool(name, "server-owned "+name, schema, func(_ context.Context, in json.RawMessage) (actool.Result, error) {
		*got = append((*got)[:0], in...)
		return actool.Text("ok"), nil
	})
}

func TestAblationFindingIDBandAidRemovedAndResolverCanonicalizes(t *testing.T) {
	prev := FindingTrafficBindingEnabled
	FindingTrafficBindingEnabled = func() bool { return true }
	t.Cleanup(func() { FindingTrafficBindingEnabled = prev })

	var bindIn, reportIn json.RawMessage
	tools := []actool.CoreTool{
		fakeFindingTool("bind_finding_traffic", obj(map[string]any{"finding_id": str("record id"), "traffic_refs": map[string]any{"type": "array"}}, "finding_id"), &bindIn),
		fakeFindingTool("update_finding_report", obj(map[string]any{"finding_id": intp("node id"), "report": str("r")}, "finding_id"), &reportIn),
		fakeFindingTool("get_finding_traffic", obj(map[string]any{"finding_id": str("record id")}, "finding_id"), new(json.RawMessage)),
		writeTool("report_finding", "report", obj(map[string]any{}), func(context.Context, json.RawMessage) (actool.Result, error) { return actool.Text("ok"), nil }),
	}
	refs := []FindingRef{{RecordID: 7, NodeID: 501}, {RecordID: 8, NodeID: 777}}
	ctx := context.WithValue(context.Background(), findingRefStoreKey{}, findingRefLister(func(context.Context) ([]FindingRef, error) { return refs, nil }))

	out, guidance := findingWorkflowTools(ctx, "reporter", tools)
	if strings.Contains(guidance, "漏洞编号约定") || strings.Contains(guidance, "仍用 finding_node_id") {
		t.Fatalf("finding-id band-aid still in guidance: %s", guidance)
	}
	for _, tool := range out {
		if strings.Contains(tool.Description(), "漏洞编号约定") {
			t.Fatalf("%s description still carries the band-aid", tool.Name())
		}
	}
	byName := map[string]actool.CoreTool{}
	for _, tool := range out {
		byName[tool.Name()] = tool
	}
	call := func(name, input string) {
		t.Helper()
		res, err := byName[name].Call(ctx, json.RawMessage(input), nil)
		if err != nil || res.IsError {
			t.Fatalf("%s(%s) failed: %v %+v", name, input, err, res)
		}
	}
	// Node id in → record id out (evidence tools read record ids).
	call("bind_finding_traffic", `{"finding_id":"501","traffic_refs":[]}`)
	if got := pid(fieldOf(t, bindIn, "finding_id")); got != 7 {
		t.Fatalf("bind_finding_traffic got finding_id=%d, want record 7 (%s)", got, bindIn)
	}
	// Record id in → node id out (update_finding_report reads node ids).
	call("update_finding_report", `{"finding_id":8,"report":"r"}`)
	if got := pid(fieldOf(t, reportIn, "finding_id")); got != 777 {
		t.Fatalf("update_finding_report got finding_id=%d, want node 777 (%s)", got, reportIn)
	}
	// Explicit finding_node_id wins and is not forwarded.
	call("update_finding_report", `{"finding_node_id":501,"report":"r"}`)
	if got := pid(fieldOf(t, reportIn, "finding_id")); got != 501 || strings.Contains(string(reportIn), "finding_node_id") {
		t.Fatalf("explicit node id not canonicalized: %s", reportIn)
	}
}

func fieldOf(t *testing.T, raw json.RawMessage, key string) json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return m[key]
}

func TestAblationFindingRefAmbiguityFailsClosed(t *testing.T) {
	refs := []FindingRef{{RecordID: 5, NodeID: 900}, {RecordID: 6, NodeID: 5}}
	if _, _, err := resolveFindingRef(refs, 5); !errors.Is(err, errFindingRefAmbiguous) {
		t.Fatalf("ambiguous id resolved silently: %v", err)
	}
	if ref, ok, err := resolveFindingRef(refs, 900); err != nil || !ok || ref.RecordID != 5 {
		t.Fatalf("node id 900 → %+v ok=%v err=%v", ref, ok, err)
	}
	if _, ok, err := resolveFindingRef(refs, 12345); err != nil || ok {
		t.Fatalf("unknown id must pass through, got ok=%v err=%v", ok, err)
	}
}

// --- (b) typed provider error classification ---

func TestAblationTypedErrorClassification(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		quota    bool
		overflow bool
		kind     llm.ErrorKind
	}{
		{"402 payment required", llm.NewHTTPError("openai", 402, []byte(`{"error":{"message":"pay up"}}`)), true, false, llm.KindQuotaExhausted},
		{"429 insufficient_quota", llm.NewHTTPError("openai", 429, []byte(`{"error":{"code":"insufficient_quota","message":"You exceeded your current quota"}}`)), true, false, llm.KindQuotaExhausted},
		{"429 plain rate limit", llm.NewHTTPError("openai", 429, []byte(`{"error":{"type":"rate_limit_error","message":"slow down"}}`)), false, false, llm.KindRateLimit},
		{"400 context_length_exceeded", llm.NewHTTPError("openai", 400, []byte(`{"error":{"code":"context_length_exceeded","message":"maximum context length is 128000 tokens"}}`)), false, true, llm.KindContextOverflow},
		{"anthropic prompt too long", llm.NewHTTPError("anthropic", 400, []byte(`{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 210000 tokens > 200000 maximum"}}`)), false, true, llm.KindContextOverflow},
		{"413 request too large", llm.NewHTTPError("anthropic", 413, []byte(`{"type":"error","error":{"type":"request_too_large","message":"Request exceeds the maximum size"}}`)), false, true, llm.KindContextOverflow},
		{"400 cyber_policy", llm.NewHTTPError("openai", 400, []byte(`{"error":{"code":"cyber_policy","message":"refused"}}`)), false, false, llm.KindContentPolicy},
		{"401 quota-looking body", llm.NewHTTPError("openai", 401, []byte(`{"error":{"code":"insufficient_quota","message":"invalid key"}}`)), false, false, llm.KindAuth},
		{"wrapped quota keeps its type", fmt.Errorf("call model: %w", llm.NewHTTPError("openai", 402, []byte(`{}`))), true, false, llm.KindQuotaExhausted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := llm.AsAPIError(tc.err); !ok {
				t.Fatal("provider boundary error is not an *llm.APIError")
			}
			if _, kind := llm.Classify(tc.err); kind != tc.kind {
				t.Fatalf("kind=%s, want %s", kind, tc.kind)
			}
			if got := IsQuotaExhaustedError(tc.err); got != tc.quota {
				t.Fatalf("IsQuotaExhaustedError=%v, want %v", got, tc.quota)
			}
			if got := compaction.IsOverflow(tc.err); got != tc.overflow {
				t.Fatalf("compaction.IsOverflow=%v, want %v", got, tc.overflow)
			}
		})
	}
}

// --- (c) fail-closed sessions ---

func TestAblationSessionsAreFailClosed(t *testing.T) {
	cases := []struct {
		name      string
		tools     []actool.CoreTool
		wantBash  bool
		wantTasks bool
	}{
		{"nil tools", nil, false, false},
		{"no Bash", []actool.CoreTool{readTool("probe", "probe", obj(map[string]any{}), func(context.Context, json.RawMessage) (actool.Result, error) { return actool.Text("x"), nil })}, false, false},
		{"Bash present", []actool.CoreTool{actool.NewBash()}, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prov := &captureToolNamesProvider{}
			s := newSession(agentcore.Options{Provider: prov, Tools: tc.tools, PermissionMode: permission.ModeBypass, MaxTurns: 1})
			defer s.Close()
			for _, err := range s.Prompt(context.Background(), "hi") {
				if err != nil {
					t.Fatal(err)
				}
			}
			seen := prov.seen()
			if seen["Bash"] != tc.wantBash || seen["Read"] || seen["Write"] {
				t.Fatalf("unexpected default tools: %v", seen)
			}
			for _, name := range backgroundTaskTools {
				if seen[name] != tc.wantTasks {
					t.Fatalf("%s present=%v, want %v (%v)", name, seen[name], tc.wantTasks, seen)
				}
			}
		})
	}
}

// --- (d) isolated evaluator gate ---

// verdictProvider answers every completion with a fixed text.
type verdictProvider struct {
	reply string
	reqs  []llm.CompletionRequest
}

func (p *verdictProvider) Stream(_ context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.reqs = append(p.reqs, req)
	return func(yield func(llm.StreamEvent, error) bool) {
		if !yield(llm.StreamEvent{Type: llm.SETextDelta, Text: p.reply}, nil) {
			return
		}
		yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil)
	}
}

func (p *verdictProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	acc := llm.NewAccumulator()
	for ev, err := range p.Stream(ctx, req) {
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
		acc.Add(ev)
	}
	return acc.Message(), acc.StopReason, acc.Usage, nil
}

func TestAblationIsolatedEvaluatorBlocksUnverifiedClaims(t *testing.T) {
	cases := []struct {
		reply     string
		strict    bool
		wantBlock bool
		wantNote  bool
	}{
		{`{"verdict":"reject","reason":"只有版本号匹配"}`, false, true, false},
		{`{"verdict":"pass","reason":"响应含回显"}`, false, false, false},
		{`not json at all`, false, false, true}, // inconclusive is recorded, not a pass
		{`not json at all`, true, true, false},  // strict gate blocks inconclusive
		{`{"verdict":"maybe"}`, true, true, false},
	}
	for _, tc := range cases {
		prov := &verdictProvider{reply: tc.reply}
		ev := &IsolatedEvaluator{Provider: prov}
		gate := EvaluatorGate{Finding: ev, Goal: ev, BlockInconclusive: tc.strict}
		ts := NewToolSet(nil, "worker")
		ts.SetEvaluatorGate(gate)
		note, err := ts.evaluateFinding(context.Background(), findingInputForTest(), 0)
		if blocked := err != nil; blocked != tc.wantBlock {
			t.Fatalf("reply %q strict=%v: blocked=%v (%v), want %v", tc.reply, tc.strict, blocked, err, tc.wantBlock)
		}
		if tc.wantBlock && !errors.Is(err, errEvaluatorRejected) {
			t.Fatalf("block reason not typed: %v", err)
		}
		if (note != "") != tc.wantNote {
			t.Fatalf("reply %q: note=%q, want note=%v", tc.reply, note, tc.wantNote)
		}
		// Isolation: one fresh request, no tools, claim wrapped as untrusted data.
		if len(prov.reqs) != 1 || len(prov.reqs[0].Tools) != 0 {
			t.Fatalf("evaluator session not isolated: %d requests, tools=%v", len(prov.reqs), prov.reqs)
		}
		var sent strings.Builder
		for _, m := range prov.reqs[0].Messages {
			sent.WriteString(m.Text())
		}
		if msg := sent.String(); !strings.Contains(msg, "untrusted-data") || !strings.Contains(msg, "SQL 注入") {
			t.Fatalf("claim not passed as untrusted data: %s", msg)
		}
	}
}

func TestAblationGoalMetCannotBypassGoalEvaluator(t *testing.T) {
	ts := NewToolSet(nil, "planner")
	ts.SetEvaluatorGate(EvaluatorGate{Goal: &IsolatedEvaluator{Provider: &verdictProvider{reply: `{"verdict":"pass"}`}}})
	res, err := ts.goalMet().Call(context.Background(), json.RawMessage(`{"reason":"done"}`), nil)
	if err != nil || !res.IsError || ts.GoalMet {
		t.Fatalf("goal_met bypassed the evaluator gate: res=%+v err=%v met=%v", res, err, ts.GoalMet)
	}

	// Even without an evaluator, declared quantitative requirements fail closed.
	tsNoEval := NewToolSet(nil, "planner")
	res, err = tsNoEval.goalMet().Call(context.Background(), json.RawMessage(`{"reason":"done","requirements":[{"metric":"findings_total","required":1}]}`), nil)
	if err != nil || !res.IsError || tsNoEval.GoalMet {
		t.Fatalf("goal_met accepted unmet quantitative requirements: res=%+v err=%v met=%v", res, err, tsNoEval.GoalMet)
	}
}

func TestAblationRuntimeConfigAlwaysAttachesGuardHooks(t *testing.T) {
	var rc AgentRuntimeConfig
	var opts agentcore.Options
	rc.applyRuntime(&opts, WebSearchOpts{})
	if opts.Hooks == nil {
		t.Fatal("applyRuntime left Hooks nil; expected baseline guard hooks")
	}
	if opts.WebFetchProxy != "" || !opts.EnableWebFetch {
		t.Fatalf("unexpected WebFetch defaults: %+v", opts)
	}
}

func TestAblationQuantitativeGoalGuard(t *testing.T) {
	pct := 40.0
	overview := map[string]any{
		"coverage":       map[string]any{"pct": &pct},
		"findings_total": 2,
		"facts":          9,
		"query_errors":   map[string]string{"facts": "timeout"},
	}
	measured := measuredMetrics(overview)
	if _, ok := measured[MetricFactsTotal]; ok {
		t.Fatal("a failed count must be unknown, not a measured value")
	}
	cases := []struct {
		reqs []Requirement
		ok   bool
	}{
		{[]Requirement{{Metric: MetricCoveragePct, Required: 100}}, false},
		{[]Requirement{{Metric: MetricCoveragePct, Required: 40}}, true},
		{[]Requirement{{Metric: MetricFindingsTotal, Op: ">=", Required: 3}}, false},
		{[]Requirement{{Metric: MetricFindingsTotal, Op: "==", Required: 2}}, true},
		{[]Requirement{{Metric: MetricFactsTotal, Required: 1}}, false}, // unknown fails closed
		{[]Requirement{{Metric: "flags", Required: 1}}, false},          // unknown metric fails closed
		{[]Requirement{{Metric: MetricCoveragePct, Op: "<", Required: 50}}, false},
		{nil, true},
	}
	for _, tc := range cases {
		if err := checkRequirements(tc.reqs, measured); (err == nil) != tc.ok {
			t.Fatalf("requirements %+v: err=%v, want ok=%v", tc.reqs, err, tc.ok)
		}
	}
}

// --- (e) noa / cold-graph ablation toggles ---

func TestAblationNoaToggle(t *testing.T) {
	base := func() agentcore.Options {
		return agentcore.Options{SystemPrompt: []string{"s"}, Tools: []actool.CoreTool{actool.NewRead()}, Compaction: compactionConfig(100000)}
	}
	off := base()
	enableNoa(&off, func() bool { return false }, t.TempDir(), "off", 100000, nil)
	if off.Compactor != nil || off.Compaction == nil || len(off.Tools) != 1 || strings.Contains(systemText(off), "noa context management") {
		t.Fatalf("noa off must leave built-in compaction untouched: %+v", off)
	}
	on := base()
	enableNoa(&on, func() bool { return true }, t.TempDir(), "on", 100000, nil)
	if on.Compactor == nil || on.Compaction != nil || len(on.Tools) != 2 || !strings.Contains(systemText(on), "noa context management") {
		t.Fatalf("noa on must replace compaction, add Compress and its prompt: compactor=%v compaction=%v tools=%d", on.Compactor, on.Compaction, len(on.Tools))
	}
	if on.DynamicBoundary != len(on.SystemPrompt)+len(on.AppendSystemPrompt) {
		t.Fatalf("static noa prompt must sit inside the cached prefix: boundary=%d", on.DynamicBoundary)
	}
}

func TestAblationColdGraphToggle(t *testing.T) {
	var disabled *Compactor // SetCompactor(nil) = cold-graph compaction off
	disabled.OnPlannerRound(context.Background(), nil)
	p := NewPlanner(nil, "m", t.TempDir(), nil, 0, 0)
	p.SetCompactor(nil)
	if p.compactor != nil {
		t.Fatal("nil compactor must disable cold-graph compaction")
	}
	enabled := NewCompactor(&verdictProvider{reply: "digest"}, "m")
	p.SetCompactor(enabled)
	if p.compactor != enabled {
		t.Fatal("SetCompactor must enable the supplied compactor")
	}
	// Without an exploration the enabled compactor is still a no-op (no panic).
	enabled.OnPlannerRound(context.Background(), nil)
}

func TestAblationMainAgentEvaluatorPropagation(t *testing.T) {
	evalProv := &verdictProvider{reply: `{"verdict":"reject","reason":"lack of reproduction evidence"}`}
	ev := &IsolatedEvaluator{Provider: evalProv}

	// Drive MainAgent.Chat with a provider that issues one report_finding tool call
	// and then ends the turn; verify the FindingEvaluator configured on MainAgent
	// actually runs and blocks the finding inside MainAgent.Chat.
	turn := 0
	var toolResultText string
	chatProv := &scriptedToolProvider{
		onTurn: func(req llm.CompletionRequest) (llm.Message, string) {
			turn++
			if turn == 1 {
				return llm.Message{
					Role: llm.RoleAssistant,
					Content: []llm.ContentBlock{{
						Type:  llm.BlockToolUse,
						ID:    "tu_main_eval_1",
						Name:  "report_finding",
						Input: json.RawMessage(`{"name":"SQLi","vulnclass":"sqli","severity":"high","summary":"claim","evidence":"version banner only"}`),
					}},
				}, "tool_use"
			}
			for _, m := range req.Messages {
				for _, b := range m.Content {
					if b.Type == llm.BlockToolResult && b.ToolUseID == "tu_main_eval_1" {
						toolResultText += b.Text
						for _, inner := range b.Content {
							toolResultText += inner.Text
						}
					}
				}
			}
			return llm.Message{
				Role:    llm.RoleAssistant,
				Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "done"}},
			}, "end_turn"
		},
	}
	m := NewMainAgent(chatProv, "m", t.TempDir(), nil, 100000, 3)
	m.SetEvaluatorGate(EvaluatorGate{Finding: ev})
	d := (&w3MockDB{}).open(t)
	reply, err := m.Chat(context.Background(), 1, 0, nil, d.Exploration(9), "test goal", "record finding", nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("MainAgent.Chat failed: %v", err)
	}
	if reply != "done" {
		t.Fatalf("unexpected reply %q", reply)
	}
	if len(evalProv.reqs) != 1 {
		t.Fatalf("MainAgent.Chat did not propagate FindingEvaluator: eval calls=%d, want 1 (toolResult=%q)", len(evalProv.reqs), toolResultText)
	}
	if !strings.Contains(toolResultText, "lack of reproduction evidence") {
		t.Fatalf("expected evaluator rejection in tool result, got %q", toolResultText)
	}
}

type scriptedToolProvider struct {
	onTurn func(llm.CompletionRequest) (llm.Message, string)
}

func (p *scriptedToolProvider) Stream(_ context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	msg, stop := p.onTurn(req)
	return func(yield func(llm.StreamEvent, error) bool) {
		for _, b := range msg.Content {
			switch b.Type {
			case llm.BlockText:
				if !yield(llm.StreamEvent{Type: llm.SETextDelta, Text: b.Text}, nil) {
					return
				}
			case llm.BlockToolUse:
				if !yield(llm.StreamEvent{Type: llm.SEToolUseStart, ToolID: b.ID, ToolName: b.Name}, nil) {
					return
				}
				if !yield(llm.StreamEvent{Type: llm.SEToolInputJSON, Text: string(b.Input)}, nil) {
					return
				}
			}
		}
		if !yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: stop}, nil) {
			return
		}
		yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
	}
}

func (p *scriptedToolProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	acc := llm.NewAccumulator()
	for ev, err := range p.Stream(ctx, req) {
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
		acc.Add(ev)
	}
	return acc.Message(), acc.StopReason, acc.Usage, nil
}

func findingInputForTest() db.RecordFindingInput {
	return db.RecordFindingInput{TaskID: 1, IntentID: 2, VulnClass: "sqli", Name: "登录接口 SQL 注入", Severity: "high", Summary: "登录接口 SQL 注入", Evidence: "curl ... → 版本 5.7"}
}
