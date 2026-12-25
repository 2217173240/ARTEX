// Package intercept implements the user-configurable tool-call interception layer.
// Rules are loaded from the database, cached in memory, and evaluated in priority
// order (highest first) on every PreToolUse event. Three actions are supported:
//
//   - allow: immediately permits the call, skipping lower-priority rules.
//   - deny:  blocks the call and returns a message to the model.
//   - ask:   blocks the call, creates an intercept_pending record, writes an
//     activity to the active conversation, then waits for the user to approve or
//     deny via the /api/intercept/pending/{id}/decide endpoint.
//
// The timeout behaviour is configurable at runtime via SetTimeoutConfig.
package intercept

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/db"
)

// ctxKey is the unexported context key type to avoid collisions.
type ctxKey int

// ConvIDKey stores the active conversation ID in a context.Context so the
// interceptor can associate "ask" pending records with the right conversation.
const ConvIDKey ctxKey = 0

// WithConvID returns a child context carrying convID.
func WithConvID(ctx context.Context, convID int64) context.Context {
	return context.WithValue(ctx, ConvIDKey, convID)
}

// ConvIDFromContext extracts the conversation ID (0 if absent).
func ConvIDFromContext(ctx context.Context) int64 {
	v, _ := ctx.Value(ConvIDKey).(int64)
	return v
}

// taskCtxKey is a separate unexported key type for task context values.
type taskCtxKey int

const (
	taskInfoCtxKey taskCtxKey = 1
	taskEmitCtxKey taskCtxKey = 2
)

type taskCtxInfo struct{ taskID, agentName string }

// WithTaskContext injects task metadata and an emit function into ctx so that
// HandleAsk can tag pending records and write intercept_request activities to
// the task's exploration stream (making them appear inline in session transcripts).
func WithTaskContext(ctx context.Context, taskID, agentName string, emit func(db.Activity)) context.Context {
	ctx = context.WithValue(ctx, taskInfoCtxKey, taskCtxInfo{taskID, agentName})
	if emit != nil {
		ctx = context.WithValue(ctx, taskEmitCtxKey, emit)
	}
	return ctx
}

func taskInfoFromCtx(ctx context.Context) (taskID, agentName string) {
	if v, ok := ctx.Value(taskInfoCtxKey).(taskCtxInfo); ok {
		return v.taskID, v.agentName
	}
	return "", ""
}

// TaskIDFromContext identifies the originating task for bounded write tools.
// An empty ID is the platform conversation context rather than a task context.
func TaskIDFromContext(ctx context.Context) string {
	taskID, _ := taskInfoFromCtx(ctx)
	return taskID
}

func taskEmitFromCtx(ctx context.Context) func(db.Activity) {
	f, _ := ctx.Value(taskEmitCtxKey).(func(db.Activity))
	return f
}

// compiledRule is an InterceptRule with the regex and config digest pre-computed.
type compiledRule struct {
	db.InterceptRule
	re           *regexp.Regexp
	configDigest string
}

// pendingManager tracks in-flight "ask" requests via per-request channels.
type pendingManager struct {
	mu sync.Mutex
	ch map[int64]chan bool
}

func newPendingManager() *pendingManager { return &pendingManager{ch: map[int64]chan bool{}} }

func (p *pendingManager) add(id int64) chan bool {
	ch := make(chan bool, 1)
	p.mu.Lock()
	p.ch[id] = ch
	p.mu.Unlock()
	return ch
}

func (p *pendingManager) resolve(id int64, allowed bool) {
	p.mu.Lock()
	ch, ok := p.ch[id]
	delete(p.ch, id)
	p.mu.Unlock()
	if ok {
		ch <- allowed
	}
}

func (p *pendingManager) remove(id int64) {
	p.mu.Lock()
	delete(p.ch, id)
	p.mu.Unlock()
}

// Reviewer runs the LLM fallback judge for one tool call and returns its verdict
// as a Decision (Action ∈ allow|ask|deny; empty Action means the reply could not
// be parsed). It is injected by the server layer so the intercept package stays
// free of any llm dependency. profileID == 0 means "use the active/default profile".
type Reviewer func(ctx context.Context, profileID int64, prompt string, input ReviewInput) (Decision, error)

// Interceptor loads intercept rules from the database and evaluates them on
// tool calls. It is safe for concurrent use.
type Interceptor struct {
	db           *db.DB
	mu           sync.RWMutex
	cached       []compiledRule  // sorted by priority DESC; nil means not loaded yet
	enabledTools map[string]bool // nil means not loaded yet
	pending      *pendingManager
	reviewer     Reviewer // nil = LLM fallback judge not wired
}

// SetReviewer installs the LLM fallback judge callback. Passing nil disables it.
func (i *Interceptor) SetReviewer(r Reviewer) {
	i.mu.Lock()
	i.reviewer = r
	i.mu.Unlock()
}

// defaultEnabledTools is the hard-coded set of tools that enter the intercept
// rule system when no intercept_enabled_tools setting has been saved.
var defaultEnabledTools = []string{
	"Bash", "WebFetch", "web_search",
	"shell_open", "shell_send",
	"Monitor",
	"Write", "Edit", "MultiEdit",
}

// New creates an Interceptor backed by d. The rule cache is lazy-loaded on
// first use.
func New(d *db.DB) *Interceptor {
	return &Interceptor{db: d, pending: newPendingManager()}
}

// Invalidate clears the in-memory rule cache and the enabled-tools cache.
// The next call to Match or IsToolEnabled will reload from the database.
// Call this after any CRUD operation on rules or tool config.
func (i *Interceptor) Invalidate() {
	i.mu.Lock()
	i.cached = nil
	i.enabledTools = nil
	i.mu.Unlock()
}

func (i *Interceptor) loadLocked() error {
	rules, err := i.db.ListInterceptRules()
	if err != nil {
		return err
	}
	names, err := i.GetEnabledTools()
	if err != nil {
		return err
	}
	i.cacheLocked(rules, names)
	return nil
}

func (i *Interceptor) loadWithToolsLocked(names []string) error {
	rules, err := i.db.ListInterceptRules()
	if err != nil {
		return err
	}
	i.cacheLocked(rules, names)
	return nil
}

func (i *Interceptor) cacheLocked(rules []db.InterceptRule, names []string) {
	out := make([]compiledRule, 0, len(rules))
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		configJSON, _ := json.Marshal(r)
		cr := compiledRule{
			InterceptRule: r,
			configDigest:  digestInput(configJSON),
		}
		if r.MatchType == "regex" {
			re, err := regexp.Compile(r.Pattern)
			if err != nil {
				continue // skip rules with bad regex rather than crashing
			}
			cr.re = re
		}
		out = append(out, cr)
	}
	enabled := make(map[string]bool, len(names))
	for _, n := range names {
		enabled[n] = true
	}
	// Publish only a complete configuration. A valid empty rule list remains
	// non-nil so it is cached instead of being mistaken for an unloaded cache.
	i.cached = out
	i.enabledTools = enabled
}

func (i *Interceptor) rules() ([]compiledRule, error) {
	i.mu.RLock()
	if i.cached != nil {
		out := i.cached
		i.mu.RUnlock()
		return out, nil
	}
	i.mu.RUnlock()

	i.mu.Lock()
	defer i.mu.Unlock()
	if i.cached != nil {
		return i.cached, nil
	}
	if err := i.loadLocked(); err != nil {
		return nil, err
	}
	return i.cached, nil
}

// IsToolEnabled returns true if the named tool is in the intercept-enabled set
// (i.e. it should enter the rule-matching path). Uses the same double-check lock
// pattern as rules().
func (i *Interceptor) IsToolEnabled(name string) (bool, error) {
	i.mu.RLock()
	if i.enabledTools != nil {
		v := i.enabledTools[name]
		i.mu.RUnlock()
		return v, nil
	}
	i.mu.RUnlock()

	i.mu.Lock()
	defer i.mu.Unlock()
	if i.enabledTools == nil {
		names, err := i.GetEnabledTools()
		if err != nil {
			return false, err
		}
		enabled := false
		for _, n := range names {
			if n == name {
				enabled = true
				break
			}
		}
		if !enabled {
			// An explicitly disabled tool needs no rules. Keep both caches
			// unloaded until a complete tool/rule configuration is available.
			return false, nil
		}
		if err := i.loadWithToolsLocked(names); err != nil {
			return false, err
		}
	}
	return i.enabledTools[name], nil
}

// GetEnabledTools returns the ordered list of tool names that are currently
// configured to enter the intercept rule system. When the setting has never been
// saved the hard-coded default list is returned.
func (i *Interceptor) GetEnabledTools() ([]string, error) {
	val, ok, err := i.db.GetSetting("intercept_enabled_tools")
	if err != nil {
		return nil, fmt.Errorf("read intercept_enabled_tools: %w", err)
	}
	if !ok {
		out := make([]string, len(defaultEnabledTools))
		copy(out, defaultEnabledTools)
		return out, nil
	}
	var names []string
	if err := json.Unmarshal([]byte(val), &names); err != nil {
		return nil, fmt.Errorf("parse intercept_enabled_tools: %w", err)
	}
	if names == nil {
		return nil, errors.New("intercept_enabled_tools must be a JSON array of tool names")
	}
	return names, nil
}

// SetEnabledTools persists the list of tool names that should enter the intercept
// rule system, then invalidates the cache so the next call picks up the new list.
func (i *Interceptor) SetEnabledTools(tools []string) error {
	if tools == nil {
		tools = []string{}
	}
	b, err := json.Marshal(tools)
	if err != nil {
		return err
	}
	if err := i.db.SetSetting("intercept_enabled_tools", string(b)); err != nil {
		return err
	}
	i.Invalidate()
	return nil
}

// Action is the policy verdict produced by an intercept rule or model reviewer.
type Action string

const (
	ActionAllow Action = "allow"
	ActionAsk   Action = "ask"
	ActionDeny  Action = "deny"
)

// Valid reports whether a is one of the recognized intercept actions.
func (a Action) Valid() bool {
	return a == ActionAllow || a == ActionAsk || a == ActionDeny
}

// String returns the string form of a.
func (a Action) String() string { return string(a) }

// ParseAction converts a raw policy action string into a typed Action,
// returning ok=false for empty or unrecognized values.
func ParseAction(raw string) (Action, bool) {
	a := Action(raw)
	return a, a.Valid()
}

// Decision is the outcome of a successful rule match.
type Decision struct {
	ModelInput       json.RawMessage
	ModelInputDigest string
	ModelFallback    bool
	RuleName         string
	ConfigDigest     string
	ProfileID        int64
	Action           string // "allow" | "deny" | "ask" (use ParsedAction() for typed switch)
	Message          string
	RuleID           int64
	TimeoutEnabled   bool
	TimeoutSeconds   int
	TimeoutAction    string // "deny" | "allow"
}

// ParsedAction returns the typed Action and whether it is a recognized policy
// action (ActionAllow, ActionAsk, or ActionDeny). Callers must fail closed when
// ok is false.
func (d Decision) ParsedAction() (Action, bool) {
	return ParseAction(d.Action)
}

// --- LLM fallback judge ---

// Judge settings keys (stored in the settings KV table). See docs §3.
const (
	settingJudgeEnabled          = "llm_judge_enabled"
	settingJudgeProfileID        = "llm_judge_profile_id"
	settingJudgePrompt           = "llm_judge_prompt"
	settingJudgeTimeoutSecs      = "llm_judge_timeout_seconds"
	settingJudgeFailAction       = "llm_judge_fail_action"
	settingJudgeAskTimeoutSecs   = "llm_judge_ask_timeout_seconds"
	settingJudgeAskTimeoutAction = "llm_judge_ask_timeout_action"
)

// Judge default values.
const (
	defaultJudgeTimeoutSecs      = 15
	defaultJudgeFailAction       = "deny"
	defaultJudgeAskTimeoutSecs   = 300
	defaultJudgeAskTimeoutAction = "deny"
)

// JudgeConfig is the resolved LLM-fallback-judge configuration. Prompt is always
// non-empty (falls back to DefaultJudgePrompt).
type JudgeConfig struct {
	Enabled           bool   `json:"enabled"`
	ProfileID         int64  `json:"profile_id"` // 0 = follow active/default
	Prompt            string `json:"prompt"`
	TimeoutSeconds    int    `json:"timeout_seconds"`
	FailAction        string `json:"fail_action"` // allow|ask|deny
	AskTimeoutSeconds int    `json:"ask_timeout_seconds"`
	AskTimeoutAction  string `json:"ask_timeout_action"` // allow|deny
}

// judgeConfig reads the judge configuration from settings, applying defaults for
// missing/invalid values. Database errors are returned, never treated as a
// disabled judge or a model failure. Read fresh on each fallback judgement — the LLM call that
// follows dwarfs a few KV reads, and freshness avoids a cache-invalidation path.
func (i *Interceptor) judgeConfig() (JudgeConfig, error) {
	enabled, err := i.judgeEnabled()
	if err != nil {
		return JudgeConfig{}, err
	}
	return i.judgeConfigForEnabled(enabled)
}

func (i *Interceptor) judgeEnabled() (bool, error) {
	v, _, err := i.db.GetSetting(settingJudgeEnabled)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", settingJudgeEnabled, err)
	}
	return v == "true" || v == "1", nil
}

func (i *Interceptor) judgeConfigForEnabled(enabled bool) (JudgeConfig, error) {
	keys := []string{settingJudgeProfileID, settingJudgePrompt, settingJudgeTimeoutSecs, settingJudgeFailAction, settingJudgeAskTimeoutSecs, settingJudgeAskTimeoutAction}
	values, err := i.db.GetSettings(keys)
	if err != nil {
		return JudgeConfig{}, fmt.Errorf("read judge settings: %w", err)
	}
	c := JudgeConfig{
		Enabled:           enabled,
		ProfileID:         int64(settingInt(values[settingJudgeProfileID], 0)),
		TimeoutSeconds:    settingInt(values[settingJudgeTimeoutSecs], defaultJudgeTimeoutSecs),
		FailAction:        settingChoice(values[settingJudgeFailAction], defaultJudgeFailAction, "allow", "ask", "deny"),
		AskTimeoutSeconds: settingInt(values[settingJudgeAskTimeoutSecs], defaultJudgeAskTimeoutSecs),
		AskTimeoutAction:  settingChoice(values[settingJudgeAskTimeoutAction], defaultJudgeAskTimeoutAction, "allow", "deny"),
	}
	// Prompt: stored value if non-empty, else the built-in template.
	if v := values[settingJudgePrompt]; strings.TrimSpace(v) != "" {
		c.Prompt = v
	} else {
		c.Prompt = DefaultJudgePrompt
	}
	if c.TimeoutSeconds <= 0 {
		c.TimeoutSeconds = defaultJudgeTimeoutSecs
	}
	if c.AskTimeoutSeconds <= 0 {
		c.AskTimeoutSeconds = defaultJudgeAskTimeoutSecs
	}
	return c, nil
}

func settingInt(v string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return def
	}
	return n
}

func settingChoice(v, def string, allowed ...string) string {
	v = strings.TrimSpace(v)
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	return def
}

// GetJudgeConfig returns the resolved judge configuration for the API/UI. Prompt
// is the effective prompt (built-in template when unset), so the UI can prefill.
func (i *Interceptor) GetJudgeConfig() (JudgeConfig, error) { return i.judgeConfig() }

// SetJudgeConfig persists the judge configuration atomically in one transaction.
// An empty Prompt clears the override (the built-in template is used again).
func (i *Interceptor) SetJudgeConfig(c JudgeConfig) error {
	enabledStr := "false"
	if c.Enabled {
		enabledStr = "true"
	}
	// Store the prompt only when it differs from the built-in template, so version
	// updates to DefaultJudgePrompt flow through for users who never customized it.
	promptToStore := ""
	if strings.TrimSpace(c.Prompt) != "" && strings.TrimSpace(c.Prompt) != strings.TrimSpace(DefaultJudgePrompt) {
		promptToStore = c.Prompt
	}
	return i.db.SetSettings([]db.SettingKV{
		{Key: settingJudgeEnabled, Value: enabledStr},
		{Key: settingJudgeProfileID, Value: strconv.FormatInt(c.ProfileID, 10)},
		{Key: settingJudgePrompt, Value: promptToStore},
		{Key: settingJudgeTimeoutSecs, Value: strconv.Itoa(c.TimeoutSeconds)},
		{Key: settingJudgeFailAction, Value: c.FailAction},
		{Key: settingJudgeAskTimeoutSecs, Value: strconv.Itoa(c.AskTimeoutSeconds)},
		{Key: settingJudgeAskTimeoutAction, Value: c.AskTimeoutAction},
	})
}

// Judge runs the LLM fallback judge for a tool call that matched no rule. It
// returns (Decision, true, nil) when the judge produced a terminal verdict, or
// (Decision{}, false, nil) when the fallback is disabled or not wired (caller then
// keeps the current behavior: allow). On model error or an unparseable reply it
// falls back to the configured FailAction. Ask verdicts carry the human-approval
// timeout so the existing HandleAsk consumes them unchanged.
// Configuration storage errors are returned separately from model failures.
func (i *Interceptor) Judge(ctx context.Context, tool string, arguments json.RawMessage) (Decision, bool, error) {
	if i == nil || i.db == nil {
		return Decision{}, false, nil
	}
	enabled, err := i.judgeEnabled()
	if err != nil {
		return Decision{}, false, err
	}
	if !enabled {
		return Decision{}, false, nil
	}
	cfg, err := i.judgeConfigForEnabled(enabled)
	if err != nil {
		return Decision{}, false, err
	}
	i.mu.RLock()
	rv := i.reviewer
	i.mu.RUnlock()
	if rv == nil {
		rv = func(context.Context, int64, string, ReviewInput) (Decision, error) {
			return Decision{}, errors.New("模型审批器未配置")
		}
	}

	cctx := ctx
	if cfg.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		cctx, cancel = context.WithTimeout(ctx, time.Duration(cfg.TimeoutSeconds)*time.Second)
		defer cancel()
	}

	input, contextErr := BuildReviewInput(cctx, tool, arguments)
	cfg.Prompt = EffectiveJudgePrompt(cfg.Prompt)
	var out Decision
	var modelInput []byte
	if contextErr != nil {
		// Invalid current arguments cannot be reviewed faithfully, regardless of
		// the configured model-failure strategy. A human must resolve the input.
		out = Decision{Action: string(ActionAsk), ModelFallback: true, Message: "审查上下文不完整，需要人工确认：" + contextErr.Error()}
	} else {
		modelInput, _ = json.Marshal(input)
		out, err = rv(cctx, cfg.ProfileID, cfg.Prompt, input)
	}
	if err != nil {
		out = Decision{ProfileID: out.ProfileID, ModelFallback: true, Action: cfg.FailAction, Message: "模型审批失败,按失败策略处理: " + err.Error()}
	}
	if action, ok := out.ParsedAction(); !ok {
		out = Decision{ProfileID: out.ProfileID, ModelFallback: true, Action: cfg.FailAction, Message: "模型输出无法解析,按失败策略处理"}
	} else {
		out.Action = string(action)
	}
	// A model verdict never carries a rule; keep RuleID 0 (→ NULL) for history.
	out.RuleID = 0
	if len(modelInput) > 0 {
		out.ModelInput = modelInput
		out.ModelInputDigest = digestInput(modelInput)
	}
	if out.ProfileID != 0 {
		cfg.ProfileID = out.ProfileID
	}
	out.ProfileID = cfg.ProfileID
	configJSON, _ := json.Marshal(cfg)
	out.ConfigDigest = digestInput(configJSON)
	if out.Message == "" {
		out.Message = "[模型] " + judgeActionLabel(Action(out.Action))
	} else if !strings.HasPrefix(out.Message, "[模型]") {
		out.Message = "[模型] " + out.Message
	}
	if Action(out.Action) == ActionAsk {
		out.TimeoutEnabled = true
		out.TimeoutSeconds = cfg.AskTimeoutSeconds
		out.TimeoutAction = cfg.AskTimeoutAction
	}
	return out, true, nil
}

func judgeActionLabel(action Action) string {
	switch action {
	case ActionAllow:
		return "放行"
	case ActionDeny:
		return "拦截"
	case ActionAsk:
		return "转人工审批"
	default:
		return string(action)
	}
}

// Match evaluates the rule list (priority DESC) against a tool call.
// Returns (Decision, true, nil) for the first matching enabled rule, or
// (Decision{}, false, nil) if no rule matches. Read errors are returned separately.
func (i *Interceptor) Match(toolName string, input []byte) (Decision, bool, error) {
	rules, err := i.rules()
	if err != nil {
		return Decision{}, false, err
	}
	cache := matchInputCache{toolName: toolName, raw: input}
	for _, r := range rules {
		if ruleMatchesCached(r, &cache) {
			msg := r.Message
			if msg == "" {
				msg = defaultMessage(r.Action, r.Name)
			}
			digest := r.configDigest
			if digest == "" {
				configJSON, _ := json.Marshal(r.InterceptRule)
				digest = digestInput(configJSON)
			}
			return Decision{
				RuleName:       r.Name,
				ConfigDigest:   digest,
				Action:         r.Action,
				Message:        msg,
				RuleID:         r.ID,
				TimeoutEnabled: r.TimeoutEnabled,
				TimeoutSeconds: r.TimeoutSeconds,
				TimeoutAction:  r.TimeoutAction,
			}, true, nil
		}
	}
	return Decision{}, false, nil
}

func isWorkspaceFileEditTool(toolName string) bool {
	switch toolName {
	case "Write", "Edit", "MultiEdit":
		return true
	}
	return false
}

type jsonStringLeaf struct {
	raw       []byte // non-nil when pure ASCII without escapes (zero-copy slice of input)
	unescaped string // decoded string when escapes or non-ASCII bytes are present
}

type matchInputCache struct {
	toolName   string
	raw        []byte
	rawStr     string
	hasRawStr  bool
	jsonParsed bool
	jsonValid  bool
	jsonLeaves []jsonStringLeaf
}

func (c *matchInputCache) toolInputString() string {
	if !c.hasRawStr {
		c.rawStr = string(c.raw)
		c.hasRawStr = true
	}
	return c.rawStr
}

func (c *matchInputCache) decodedJSONStrings() ([]jsonStringLeaf, bool) {
	if !c.jsonParsed {
		c.jsonParsed = true
		if json.Valid(c.raw) {
			c.jsonValid = true
			c.jsonLeaves = extractJSONStringValues(c.raw)
		}
	}
	return c.jsonLeaves, c.jsonValid
}

// extractJSONStringValues scans already-validated JSON (guaranteed by json.Valid)
// and collects only string value leaves, excluding object keys. Pure-ASCII
// unescaped strings are referenced zero-copy; escaped or non-ASCII strings go
// through encoding/json.Unmarshal to preserve exact escape and UTF-8 handling.
func extractJSONStringValues(data []byte) []jsonStringLeaf {
	var leaves []jsonStringLeaf
	var stack [16]bool
	inObjStack := stack[:0]
	expectKey := false

	for i := 0; i < len(data); i++ {
		switch data[i] {
		case '{':
			inObjStack = append(inObjStack, true)
			expectKey = true
		case '[':
			inObjStack = append(inObjStack, false)
			expectKey = false
		case '}', ']':
			if len(inObjStack) > 0 {
				inObjStack = inObjStack[:len(inObjStack)-1]
			}
			expectKey = false
		case ',':
			expectKey = len(inObjStack) > 0 && inObjStack[len(inObjStack)-1]
		case ':':
			expectKey = false
		case '"':
			start := i + 1
			needsDecode := false
			j := start
			for j < len(data) {
				b := data[j]
				if b == '"' {
					break
				}
				if b == '\\' {
					needsDecode = true
					j += 2
					continue
				}
				if b >= 0x80 {
					needsDecode = true
				}
				j++
			}
			if !expectKey {
				if !needsDecode {
					leaves = append(leaves, jsonStringLeaf{raw: data[start:j]})
				} else {
					var s string
					if err := json.Unmarshal(data[i:j+1], &s); err == nil {
						leaves = append(leaves, jsonStringLeaf{unescaped: s})
					}
				}
			}
			i = j
		}
	}
	return leaves
}

func ruleMatches(r compiledRule, toolName string, input []byte) bool {
	cache := matchInputCache{toolName: toolName, raw: input}
	return ruleMatchesCached(r, &cache)
}

func ruleMatchesCached(r compiledRule, c *matchInputCache) bool {
	// Built-in [内置] tool_input patterns target destructive shell/DB/HTTP
	// actions and would falsely block reports or PoCs written with file-editing
	// tools; custom user rules and the LLM judge still apply to file edits.
	if strings.HasPrefix(r.Name, "[内置]") && r.MatchTarget == "tool_input" && isWorkspaceFileEditTool(c.toolName) {
		return false
	}
	switch r.MatchTarget {
	case "tool_name":
		if r.MatchType == "regex" {
			return r.re != nil && r.re.MatchString(c.toolName)
		}
		return strings.Contains(c.toolName, r.Pattern)
	case "tool_input":
		if r.MatchType != "regex" {
			return strings.Contains(c.toolInputString(), r.Pattern)
		}
		if r.re == nil {
			return false
		}
		if r.re.Match(c.raw) {
			return true
		}
		if r.Action != "deny" && r.Action != "ask" {
			return false
		}
		// Match decoded payload values independently; keys and field boundaries
		// are not executable payload text. Keep raw matching above for existing
		// rules that intentionally target JSON syntax. Only restrictive rules gain
		// decoded matching: an unrelated leaf must not broaden an automatic allow.
		// This is not a command sandbox.
		leaves, valid := c.decodedJSONStrings()
		if !valid {
			return false
		}
		for _, leaf := range leaves {
			if leaf.raw != nil {
				if r.re.Match(leaf.raw) {
					return true
				}
			} else if r.re.MatchString(leaf.unescaped) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func matchesJSONStrings(re *regexp.Regexp, value any) bool {
	switch v := value.(type) {
	case string:
		return re.MatchString(v)
	case []any:
		for _, child := range v {
			if matchesJSONStrings(re, child) {
				return true
			}
		}
	case map[string]any:
		for _, child := range v {
			if matchesJSONStrings(re, child) {
				return true
			}
		}
	}
	return false
}

func defaultMessage(action, name string) string {
	switch action {
	case "deny":
		return "拦截规则 [" + name + "] 禁止执行此工具"
	case "ask":
		return "拦截规则 [" + name + "] 要求用户审批，请等待"
	default:
		return ""
	}
}

// Log records an allow/deny rule or model decision into intercept_pending as an ALREADY-decided
// row (status = "allowed" | "denied"), for observability. Unlike HandleAsk it does NOT
// block and needs no user action — it makes explicit review decisions visible on the history
// page (GET /api/intercept/history) and the task's intercept list. Best-effort: a DB
// error is swallowed so logging never changes the tool call's outcome. The pending list
// (status='pending') is unaffected, so it still shows only asks awaiting a decision.
func (i *Interceptor) Log(ctx context.Context, convID int64, dec Decision, toolName string, input []byte, status string) {
	if i == nil || i.db == nil {
		return
	}
	taskID, agentName := taskInfoFromCtx(ctx)
	audit := auditFor(ctx, dec, input, status)
	id, err := i.db.CreateDecidedIntercept(dec.RuleID, convID, taskID, agentName, toolName, input, status, dec.Message, audit)
	if err == nil {
		i.bindResult(ctx, id, audit)
	}
}

// HandleAsk creates a pending approval record and blocks until the user decides
// (via /api/intercept/pending/{id}/decide) or the per-rule timeout elapses.
// Returns true if the user approved.
//
// convID == 0 means no active conversation (background pentest task). The
// pending record is still created (conversation_id = NULL) so the approvals
// page shows it and the sidebar badge lights up. The worker thread blocks just
// like in a chat session — the user must visit the approvals page to unblock it.
func (i *Interceptor) HandleAsk(ctx context.Context, convID int64, dec Decision, toolName string, input []byte) bool {
	ruleID := dec.RuleID
	taskID, agentName := taskInfoFromCtx(ctx)
	taskEmit := taskEmitFromCtx(ctx)

	audit := auditFor(ctx, dec, input, "pending")
	pendingID, err := i.db.CreateInterceptPending(ruleID, convID, taskID, agentName, toolName, input, dec.Message, audit)
	if err != nil {
		return false
	}

	i.bindResult(ctx, pendingID, audit)
	ch := i.pending.add(pendingID)
	defer i.pending.remove(pendingID)
	// Polling clients can decide after INSERT commits but before the channel is
	// registered. Re-read after registration so that decision cannot be lost;
	// later decisions will be delivered through ch.
	if saved, err := i.db.GetInterceptDetail(pendingID); err == nil && saved != nil && saved.Status != "pending" {
		if ctx.Err() != nil {
			return false
		}
		return saved.Status == "allowed" || (saved.Audit != nil && saved.Audit.EffectiveAction == "allow")
	}

	detail, _ := json.Marshal(map[string]any{
		"pending_id": pendingID,
		"tool":       toolName,
		"input":      json.RawMessage(input),
	})
	activity := db.Activity{
		Kind:    "intercept_request",
		Summary: fmt.Sprintf("工具 %s 请求审批 (#%d)", toolName, pendingID),
		Detail:  string(detail),
	}

	if convID != 0 {
		// Chat session: write inline card to the conversation stream.
		_, _ = i.db.AppendConvActivity(convID, activity)
	} else if taskEmit != nil {
		// Task worker: emit to the exploration activity stream so it appears
		// inline in the session transcript (the emit fn stamps NodeID + Worker).
		taskEmit(activity)
	}

	if !dec.TimeoutEnabled {
		// No timeout: wait indefinitely until user decides or worker stops.
		select {
		case allowed := <-ch:
			return allowed
		case <-ctx.Done():
			if resolved, err := i.db.ResolveIntercept(pendingID, "denied", "deny", "工作已取消"); err == nil && resolved {
				_ = i.db.CompleteIntercept(pendingID, audit.RunID, audit.ToolUseID, "not_executed", "执行前工作已取消", false)
			}
			return false
		}
	}

	const maxAskTimeoutSeconds = 86400
	secs := dec.TimeoutSeconds
	if secs <= 0 {
		secs = 60
	} else if secs > maxAskTimeoutSeconds {
		secs = maxAskTimeoutSeconds
	}
	timer := time.NewTimer(time.Duration(secs) * time.Second)
	defer timer.Stop()
	select {
	case allowed := <-ch:
		return allowed
	case <-timer.C:
		allowed := dec.TimeoutAction == "allow"
		action := "deny"
		if allowed {
			action = "allow"
		}
		var (
			resolved bool
			err      error
		)
		baseCtx := context.WithoutCancel(ctx)
		for attempt := 0; attempt < 3; attempt++ {
			attemptCtx, cancel := context.WithTimeout(baseCtx, 2*time.Second)
			resolved, err = i.db.ResolveInterceptContext(attemptCtx, pendingID, "timeout", action, "审批超时，按超时策略处理")
			cancel()
			if err == nil {
				break
			}
			if attempt < 2 {
				time.Sleep(time.Duration(attempt+1) * 15 * time.Millisecond)
			}
		}
		if err != nil {
			return false
		}
		if ctx.Err() != nil {
			return false
		}
		if !resolved {
			detail, err := i.db.GetInterceptDetail(pendingID)
			return err == nil && detail != nil && (detail.Status == "allowed" || (detail.Audit != nil && detail.Audit.EffectiveAction == "allow"))
		}
		return allowed
	case <-ctx.Done():
		if resolved, err := i.db.ResolveIntercept(pendingID, "denied", "deny", "工作已取消"); err == nil && resolved {
			_ = i.db.CompleteIntercept(pendingID, audit.RunID, audit.ToolUseID, "not_executed", "执行前工作已取消", false)
		}
		return false
	}
}

var ErrAlreadyDecided = errors.New("审批已处理或不存在，请刷新记录")

// Decide resolves a pending request. Called by the HTTP decide endpoint.
func (i *Interceptor) Decide(pendingID int64, allowed bool) error {
	status := "denied"
	if allowed {
		status = "allowed"
	}
	action, reason := "deny", "人工拒绝执行"
	if allowed {
		action, reason = "allow", "人工允许执行"
	}
	resolved, err := i.db.ResolveIntercept(pendingID, status, action, reason, "manual")
	if err != nil {
		return err
	}
	if !resolved {
		return ErrAlreadyDecided
	}
	i.pending.resolve(pendingID, allowed)
	return nil
}

// ExecuteExtraToolName matches the deferred-tool wrapper registered in norma/tool.
const ExecuteExtraToolName = "ExecuteExtraTool"

// UnwrapExtraTool extracts the inner deferred tool name and params JSON when
// toolName is ExecuteExtraTool. ok is false otherwise or when tool_name is empty.
func UnwrapExtraTool(toolName string, input []byte) (innerTool string, innerInput []byte, ok bool) {
	if toolName != ExecuteExtraToolName || len(input) == 0 {
		return "", nil, false
	}
	var args struct {
		ToolName string          `json:"tool_name"`
		Params   json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(input, &args); err != nil || strings.TrimSpace(args.ToolName) == "" {
		return "", nil, false
	}
	params := args.Params
	if len(bytes.TrimSpace(params)) == 0 {
		params = json.RawMessage("{}")
	}
	return args.ToolName, params, true
}

// SetTestConfig installs in-memory rules and enabled tool names for unit tests
// without requiring a database connection.
func (i *Interceptor) SetTestConfig(rules []db.InterceptRule, enabledTools []string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.cacheLocked(rules, enabledTools)
}
