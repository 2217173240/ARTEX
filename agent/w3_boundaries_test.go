package agent

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/guard"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/norma/llm"
	actool "github.com/Autumn-27/norma/tool"
)

type captureSystemProvider struct {
	onReq func(turn int, req llm.CompletionRequest) []llm.StreamEvent
	turn  int
}

func (p *captureSystemProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.turn++
	turn := p.turn
	return func(yield func(llm.StreamEvent, error) bool) {
		for _, ev := range p.onReq(turn, req) {
			if !yield(ev, nil) {
				return
			}
		}
	}
}

func (p *captureSystemProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	acc := llm.NewAccumulator()
	for ev, err := range p.Stream(ctx, req) {
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
		acc.Add(ev)
	}
	return acc.Message(), acc.StopReason, acc.Usage, nil
}

func TestPlannerAndMainAgentInvokeGuardAndInjectBlocks(t *testing.T) {
	oldAugment, oldResolve := ToolAugment, ToolResolve
	t.Cleanup(func() { ToolAugment, ToolResolve = oldAugment, oldResolve })
	ToolAugment = nil
	ToolResolve = nil

	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTask("guard integration fixture", "local", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.DeleteTask(task.ID); err != nil {
			t.Error(err)
		}
	})
	ts := d.Exploration(task.ExplorationID)
	if _, err := ts.AddConstraint("deny", "禁止目录爆破", "human"); err != nil {
		t.Fatal(err)
	}
	as := d.Assets()
	if _, err := as.CreateTaskInterceptRule(task.ID, "allow", "exact_domain", "app.example.test", "fixture", true); err != nil {
		t.Fatal(err)
	}
	global, err := d.CreateAssetInterceptRule("exact_domain", "blocked.example.test", "fixture", true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.DeleteAssetInterceptRule(global.ID); err != nil {
			t.Error(err)
		}
	})
	rule, err := d.CreateInterceptRule("guard integration probe", "tool_input", "string", "forbidden-probe", "deny", "fixture denial", 100, true, false, 0, "deny")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.DeleteInterceptRule(rule.ID); err != nil {
			t.Error(err)
		}
	})
	taskKey := fmt.Sprint(task.ID)
	t.Cleanup(func() {
		if _, err := d.Exec("DELETE FROM intercept_pending WHERE task_id=$1", taskKey); err != nil {
			t.Error(err)
		}
	})
	ic := intercept.New(d)
	priorTools, err := ic.GetEnabledTools()
	if err != nil {
		t.Fatal(err)
	}
	priorConfig, err := ic.GetJudgeConfig()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := ic.SetEnabledTools(priorTools); err != nil {
			t.Error(err)
		}
		if err := ic.SetJudgeConfig(priorConfig); err != nil {
			t.Error(err)
		}
	})
	if err := ic.SetEnabledTools([]string{"Bash"}); err != nil {
		t.Fatal(err)
	}
	if err := ic.SetJudgeConfig(intercept.JudgeConfig{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	g := guard.NewWithInterceptor(ic)

	t.Run("planner", func(t *testing.T) {
		var seenSystem string
		prov := &captureSystemProvider{
			onReq: func(turn int, req llm.CompletionRequest) []llm.StreamEvent {
				if turn == 1 {
					seenSystem = strings.Join(req.System, "\n\n")
					return []llm.StreamEvent{
						{Type: llm.SEToolUseStart, ToolID: "call-p1", ToolName: "Bash"},
						{Type: llm.SEToolInputJSON, Text: `{"command":"forbidden-probe"}`},
						{Type: llm.SEMessageDelta, StopReason: "tool_use"},
					}
				}
				return []llm.StreamEvent{
					{Type: llm.SETextDelta, Text: "done"},
					{Type: llm.SEMessageDelta, StopReason: "end_turn"},
				}
			},
		}
		pl := NewPlanner(prov, "test-model", t.TempDir(), nil, 0, 3)
		pl.SetGuard(g)
		if _, _, err := pl.Plan(t.Context(), task.ID, as, ts, "goal", nil, nil); err != nil {
			t.Fatalf("Plan error: %v", err)
		}
		if !strings.Contains(seenSystem, "app.example.test") || !strings.Contains(seenSystem, "blocked.example.test") {
			t.Fatalf("planner system prompt missing asset gate block:\n%s", seenSystem)
		}
		if !strings.Contains(seenSystem, "禁止目录爆破") {
			t.Fatalf("planner system prompt missing constraint block:\n%s", seenSystem)
		}
	})

	t.Run("mainagent", func(t *testing.T) {
		var seenSystem string
		prov := &captureSystemProvider{
			onReq: func(turn int, req llm.CompletionRequest) []llm.StreamEvent {
				if turn == 1 {
					seenSystem = strings.Join(req.System, "\n\n")
					return []llm.StreamEvent{
						{Type: llm.SEToolUseStart, ToolID: "call-m1", ToolName: "Bash"},
						{Type: llm.SEToolInputJSON, Text: `{"command":"forbidden-probe"}`},
						{Type: llm.SEMessageDelta, StopReason: "tool_use"},
					}
				}
				return []llm.StreamEvent{
					{Type: llm.SETextDelta, Text: "done"},
					{Type: llm.SEMessageDelta, StopReason: "end_turn"},
				}
			},
		}
		ma := NewMainAgent(prov, "test-model", t.TempDir(), nil, 0, 3)
		ma.SetGuard(g)
		if _, err := ma.Chat(t.Context(), task.ID, 0, as, ts, "goal", "hi", nil, nil, nil, nil, nil); err != nil {
			t.Fatalf("MainAgent.Chat error: %v", err)
		}
		if !strings.Contains(seenSystem, "app.example.test") || !strings.Contains(seenSystem, "blocked.example.test") {
			t.Fatalf("mainagent system prompt missing asset gate block:\n%s", seenSystem)
		}
		if !strings.Contains(seenSystem, "禁止目录爆破") {
			t.Fatalf("mainagent system prompt missing constraint block:\n%s", seenSystem)
		}
	})

	var blockedCount int
	for _, entry := range g.Audit() {
		if entry.Tool == "Bash" && entry.Action == "block" {
			blockedCount++
		}
	}
	if blockedCount < 2 {
		t.Fatalf("expected Planner and MainAgent Bash calls to be blocked by guard hooks, audit=%+v", g.Audit())
	}
	rows, err := d.ListTaskIntercepts(taskKey)
	if err != nil {
		t.Fatal(err)
	}
	denials := map[string]int{}
	for _, row := range rows {
		if row.RuleID != nil && *row.RuleID == rule.ID && row.Status == "denied" && row.ToolName == "Bash" && row.TaskID != nil && *row.TaskID == taskKey {
			denials[row.AgentName]++
		}
	}
	if denials["planner"] != 1 || denials["mainagent"] != 1 {
		t.Fatalf("persisted denials=%v, rows=%+v", denials, rows)
	}
}

func TestDecomposeGoalsWithProviderToolResolve(t *testing.T) {
	oldResolve := ToolResolve
	t.Cleanup(func() { ToolResolve = oldResolve })

	t.Run("catalog_failure_fails_closed_before_model", func(t *testing.T) {
		catalogErr := errors.New("catalog db offline")
		ToolResolve = func(_ context.Context, agentKey string, tools []actool.CoreTool) ([]actool.CoreTool, error) {
			if agentKey != "goals" {
				t.Fatalf("agentKey = %q, want goals", agentKey)
			}
			return nil, catalogErr
		}
		modelCalled := false
		prov := &captureSystemProvider{
			onReq: func(_ int, _ llm.CompletionRequest) []llm.StreamEvent {
				modelCalled = true
				return nil
			},
		}
		got := DecomposeGoalsWithProvider(t.Context(), prov, t.TempDir(), "test goal", "", nil, nil, 1, false, 0, nil)
		if modelCalled || got != nil {
			t.Fatalf("catalog failure must fail closed without calling provider: modelCalled=%v got=%v", modelCalled, got)
		}
	})

	t.Run("uses_goals_binding_and_preserves_add_task_scope", func(t *testing.T) {
		var sawAgentKey string
		var seenToolNames []string
		ToolResolve = func(_ context.Context, agentKey string, tools []actool.CoreTool) ([]actool.CoreTool, error) {
			sawAgentKey = agentKey
			var out []actool.CoreTool
			for _, tool := range tools {
				seenToolNames = append(seenToolNames, tool.Name())
				// Simulate default DB: drop set_constraints (unbound), keep set_goals and enabled add_task_scope.
				if tool.Name() == "set_goals" {
					out = append(out, DecorateTool(tool, "db-overridden-set-goals", nil))
				} else if tool.Name() == "add_task_scope" {
					out = append(out, tool)
				}
			}
			return out, nil
		}

		d := strictDB(t)
		var advertisedTools []string
		var seenSystem string
		var seenBoundary int
		prov := &captureSystemProvider{
			onReq: func(_ int, req llm.CompletionRequest) []llm.StreamEvent {
				seenBoundary = req.DynamicBoundary
				seenSystem = strings.Join(req.System, "\n\n")
				for _, td := range req.Tools {
					advertisedTools = append(advertisedTools, td.Name)
				}
				return []llm.StreamEvent{
					{Type: llm.SETextDelta, Text: "done"},
					{Type: llm.SEMessageDelta, StopReason: "end_turn"},
				}
			},
		}

		DecomposeGoalsWithProvider(t.Context(), prov, t.TempDir(), "test https://app.example.test", "", d.Assets(), nil, 7, false, 0, nil)
		if seenBoundary < 1 {
			t.Fatalf("DecomposeGoalsWithProvider DynamicBoundary = %d, want >= 1", seenBoundary)
		}
		if sawAgentKey != "goals" {
			t.Fatalf("ToolResolve agentKey = %q, want goals", sawAgentKey)
		}
		if len(seenToolNames) != 3 || seenToolNames[0] != "set_goals" || seenToolNames[1] != "set_constraints" || seenToolNames[2] != "add_task_scope" {
			t.Fatalf("unexpected tools passed to ToolResolve(goals): %v", seenToolNames)
		}
		if len(advertisedTools) != 2 || advertisedTools[0] != "set_goals" || advertisedTools[1] != "add_task_scope" {
			t.Fatalf("advertised tools = %v, want [set_goals add_task_scope]", advertisedTools)
		}
		if !strings.Contains(seenSystem, "add_task_scope") {
			t.Fatalf("system prompt missing goalsScopeTail")
		}
	})

	t.Run("replaces_injected_domain_add_task_scope_with_task_scoped_tool", func(t *testing.T) {
		d := strictDB(t, sqlStep{query: scopeInsert, exec: true, args: []driver.Value{int64(7), "subdomain", nil, "app.example.test", nil, nil, "agent", "explicit goal target"}})
		// Simulate server/assembly.go injecting a task-less domainReg add_task_scope (taskID == 0)
		// with an operator-customized description when add_task_scope is explicitly bound to goals.
		domainTS := NewToolSet(nil, "")
		domainTS.SetAssetStore(d.Assets(), d.Companies())
		ToolResolve = func(_ context.Context, agentKey string, tools []actool.CoreTool) ([]actool.CoreTool, error) {
			if agentKey != "goals" {
				t.Fatalf("agentKey = %q, want goals", agentKey)
			}
			var out []actool.CoreTool
			for _, tool := range tools {
				if tool.Name() == "set_goals" {
					out = append(out, tool)
				}
			}
			out = append(out, DecorateTool(domainTS.addTaskScope(), "custom-scope-desc", nil))
			return out, nil
		}

		var toolResultText string
		var seenDesc string
		prov := &captureSystemProvider{
			onReq: func(turn int, req llm.CompletionRequest) []llm.StreamEvent {
				if turn == 1 {
					for _, td := range req.Tools {
						if td.Name == "add_task_scope" {
							seenDesc = td.Description
						}
					}
					return []llm.StreamEvent{
						{Type: llm.SEToolUseStart, ToolID: "call-scope-1", ToolName: "add_task_scope"},
						{Type: llm.SEToolInputJSON, Text: `{"kind":"subdomain","value":"app.example.test","reason":"explicit goal target"}`},
						{Type: llm.SEMessageDelta, StopReason: "tool_use"},
					}
				}
				// Capture the tool_result returned to the model on turn 2.
				for _, m := range req.Messages {
					for _, b := range m.Content {
						if b.Type == llm.BlockToolResult && b.ToolUseID == "call-scope-1" && len(b.Content) > 0 {
							toolResultText = b.Content[0].Text
						}
					}
				}
				return []llm.StreamEvent{
					{Type: llm.SETextDelta, Text: "done"},
					{Type: llm.SEMessageDelta, StopReason: "end_turn"},
				}
			},
		}

		DecomposeGoalsWithProvider(t.Context(), prov, t.TempDir(), "test https://app.example.test", "", d.Assets(), nil, 7, false, 0, nil)
		if seenDesc != "custom-scope-desc" {
			t.Fatalf("add_task_scope description = %q, want custom-scope-desc", seenDesc)
		}
		var result struct {
			Added  []struct{ Kind, Domain string }
			Errors map[string]string
		}
		if err := json.Unmarshal([]byte(toolResultText), &result); err != nil || len(result.Errors) != 0 || len(result.Added) != 1 || result.Added[0].Kind != "subdomain" || result.Added[0].Domain != "app.example.test" {
			t.Fatalf("scope result = %q, decode error=%v", toolResultText, err)
		}
	})

	t.Run("respects_global_disable_on_add_task_scope", func(t *testing.T) {
		ToolResolve = func(_ context.Context, agentKey string, tools []actool.CoreTool) ([]actool.CoreTool, error) {
			if agentKey != "goals" {
				t.Fatalf("agentKey = %q, want goals", agentKey)
			}
			var out []actool.CoreTool
			for _, tool := range tools {
				if tool.Name() != "add_task_scope" {
					out = append(out, tool)
				}
			}
			return out, nil
		}

		d := strictDB(t)
		var advertisedTools []string
		var seenSystem string
		var seenBoundary int
		prov := &captureSystemProvider{
			onReq: func(_ int, req llm.CompletionRequest) []llm.StreamEvent {
				seenBoundary = req.DynamicBoundary
				seenSystem = strings.Join(req.System, "\n\n")
				for _, td := range req.Tools {
					advertisedTools = append(advertisedTools, td.Name)
				}
				return []llm.StreamEvent{
					{Type: llm.SETextDelta, Text: "done"},
					{Type: llm.SEMessageDelta, StopReason: "end_turn"},
				}
			},
		}

		DecomposeGoalsWithProvider(t.Context(), prov, t.TempDir(), "test https://app.example.test", "", d.Assets(), nil, 7, false, 0, nil)
		if seenBoundary < 1 {
			t.Fatalf("DecomposeGoalsWithProvider DynamicBoundary = %d, want >= 1", seenBoundary)
		}
		for _, name := range advertisedTools {
			if name == "add_task_scope" {
				t.Fatalf("globally disabled add_task_scope was advertised: %v", advertisedTools)
			}
		}
		if strings.Contains(seenSystem, "add_task_scope") {
			t.Fatalf("goalsScopeTail appended despite disabled add_task_scope:\n%s", seenSystem)
		}
	})
}

func TestInsertAssetsFailsClosedOnAssetGateDBError(t *testing.T) {
	injected := errors.New("fixture read failure")
	for _, tc := range []struct {
		name  string
		task  int64
		steps []sqlStep
	}{
		{"global_rules_error", 0, []sqlStep{{query: globalRulesQuery, err: injected}}},
		{"task_rules_error", 12, []sqlStep{{query: globalRulesQuery}, {query: taskRulesQuery, args: []driver.Value{int64(12)}, err: injected}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := strictDB(t, tc.steps...)
			ts := NewToolSet(nil, "worker-1")
			ts.SetAssetStore(d.Assets(), d.Companies())
			ts.SetTaskID(tc.task)
			res, err := ts.insertAssets().Call(t.Context(), json.RawMessage(`{"assets":[{"type":"root_domain","domain":"example.com"}]}`), nil)
			if err != nil || !res.IsError || !strings.Contains(res.Flatten(), injected.Error()) {
				t.Fatalf("gate response=%+v error=%v", res, err)
			}
		})
	}
}

func globalRuleStep(rules ...db.AssetInterceptRule) sqlStep {
	rows := fixtureRows{columns: strings.Fields("id enabled kind pattern note builtin created_at updated_at")}
	for _, r := range rules {
		rows.values = append(rows.values, []driver.Value{r.ID, r.Enabled, r.Kind, r.Pattern, r.Note, r.Builtin, time.Time{}, time.Time{}})
	}
	return sqlStep{query: globalRulesQuery, rows: rows}
}

func TestAssetGateBlockFormattingAndBounds(t *testing.T) {
	if got := assetGateBlock(nil, 1); got != "" {
		t.Fatalf("nil AssetStore should return empty string, got %q", got)
	}

	disabledOnly := strictDB(t, globalRuleStep(db.AssetInterceptRule{ID: 1, Kind: "exact_domain", Pattern: "disabled.example"}))
	if got := assetGateBlock(disabledOnly.Assets(), 0); got != "" {
		t.Fatalf("disabled-only rules should return empty string, got %q", got)
	}

	var manyGlobals []db.AssetInterceptRule
	for i := 1; i <= 25; i++ {
		manyGlobals = append(manyGlobals, db.AssetInterceptRule{
			ID:      int64(i),
			Enabled: true,
			Kind:    "exact_domain",
			Pattern: "blocked-" + string(rune('a'+i-1)) + ".example",
			Builtin: i <= 20,
		})
	}
	taskRows := fixtureRows{columns: strings.Fields("id enabled action kind pattern note created_at updated_at"), values: [][]driver.Value{
		{int64(100), true, "allow", "exact_domain", "target.example", "白名单", time.Time{}, time.Time{}},
		{int64(101), true, "block", "cidr", "10.0.0.0/8", "内网禁扫", time.Time{}, time.Time{}},
		{int64(102), false, "block", "exact_ip", "192.0.2.99", "", time.Time{}, time.Time{}},
	}}
	d := strictDB(t, sqlStep{query: taskRulesQuery, args: []driver.Value{int64(5)}, rows: taskRows}, globalRuleStep(manyGlobals...))
	block := assetGateBlock(d.Assets(), 5)
	_, rules, hasAllow := strings.Cut(block, "允许范围")
	allow, deny, hasDeny := strings.Cut(rules, "禁止范围")
	if !hasAllow || !hasDeny {
		t.Fatalf("missing rule sections: %s", block)
	}
	for _, tc := range []struct {
		section string
		fields  []string
	}{
		{allow, []string{"exact_domain", "target.example", "白名单"}},
		{deny, []string{"cidr", "10.0.0.0/8", "内网禁扫"}},
	} {
		for _, field := range tc.fields {
			if !strings.Contains(tc.section, field) {
				t.Fatalf("missing %q in rule section: %s", field, tc.section)
			}
		}
	}
	if strings.Count(block, "blocked-") != 18 || !strings.Contains(block, " 7 ") {
		t.Fatalf("expected 18 global rules and 7 omitted rules: %s", block)
	}
	if strings.Contains(block, "192.0.2.99") {
		t.Fatalf("disabled rule leaked into assetGateBlock:\n%s", block)
	}

	// Verify Worker places assetGateBlock in the static cached prefix before DynamicBoundary.
	intent := &db.Node{ID: 77, Kind: db.KindIntent, Payload: json.RawMessage(`{"summary":"probe target"}`)}
	staticSys := workerStaticSystem("", "", "work") + block
	sys, boundary := buildWorkerSystemPrompt(staticSys, "", DeferredInfo{}, "work/tasks/5/i77", intent, "")
	prefix := strings.Join(sys[:boundary], "\n\n")
	if !strings.Contains(prefix, "target.example") || !strings.Contains(prefix, "10.0.0.0/8") {
		t.Fatalf("worker static prefix before DynamicBoundary missing assetGateBlock:\n%s", prefix)
	}
}
