package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/guard"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/internal/httpsecurity"
	"github.com/Autumn-27/artex/internal/processenv"
	"github.com/Autumn-27/artex/traffic"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

// 本文件实现自定义工具执行器(docs/自定义工具设计.md)。system=false 的 tools 行按
// kind 分派:command(渲染命令→复用 Bash 底层 run)、script(仅 Python;写临时文件、
// stdin=参数 JSON + env TOOL_*、用配置的解释器)、http(原生请求+可设代理)。这些工具
// 像流量/编排工具一样 seed 不需要(它们本就在 tools 表),经 hostTools 注入、按绑定过滤。

// ---------- 自定义工具 CRUD ----------

type customToolReq struct {
	Key         string          `json:"key"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
	Agents      []string        `json:"agents"`
	Enabled     bool            `json:"enabled"`
	Kind        string          `json:"kind"` // command | script | http
	Exec        json.RawMessage `json:"exec"`
	Deferred    bool            `json:"deferred"`
}

var reToolKey = reAgentKey // 同 agent key 规则:小写字母开头 + 小写字母/数字/下划线

func (s *Server) pgCreateCustomTool(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req customToolReq
	if err := decode(w, r, &req); err != nil {
		writeJSONDecodeErrMsg(w, err, err.Error())
		return
	}
	req.Key = strings.TrimSpace(req.Key)
	if !reToolKey.MatchString(req.Key) {
		writeErr(w, 400, "key 需小写字母开头，仅含小写字母/数字/下划线")
		return
	}
	if req.Kind != "command" && req.Kind != "script" && req.Kind != "http" && req.Kind != "shell" {
		writeErr(w, 400, "kind 需为 command / script / http / shell")
		return
	}
	if req.Kind == "http" && !hasSchemaProps(req.Schema) {
		writeErr(w, 400, "http 工具必须提供参数 JSON Schema(不能留空)")
		return
	}
	if req.Kind == "http" {
		if err := validateHTTPToolExec(req.Exec); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	if exist, _ := pg.GetTool(req.Key); exist != nil {
		writeErr(w, 409, "该 key 已存在(内置或自定义工具)")
		return
	}
	if err := pg.CreateCustomTool(&db.Tool{
		Key: req.Key, Description: req.Description, Schema: req.Schema, Agents: req.Agents,
		Enabled: req.Enabled, Kind: req.Kind, Exec: req.Exec, Deferred: req.Deferred,
	}); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"key": req.Key})
}

func (s *Server) pgUpdateCustomTool(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	key := r.PathValue("key")
	existing, err := pg.GetTool(key)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if existing == nil || existing.System {
		writeErr(w, 400, "只能编辑自定义工具")
		return
	}
	var req customToolReq
	if err := decode(w, r, &req); err != nil {
		writeJSONDecodeErrMsg(w, err, err.Error())
		return
	}
	if req.Kind != "command" && req.Kind != "script" && req.Kind != "http" && req.Kind != "shell" {
		writeErr(w, 400, "kind 需为 command / script / http / shell")
		return
	}
	if req.Kind == "http" && !hasSchemaProps(req.Schema) {
		writeErr(w, 400, "http 工具必须提供参数 JSON Schema(不能留空)")
		return
	}
	if req.Kind == "http" {
		if err := validateHTTPToolExec(req.Exec); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	if err := pg.UpdateCustomTool(&db.Tool{
		Key: key, Description: req.Description, Schema: req.Schema, Agents: req.Agents,
		Enabled: req.Enabled, Kind: req.Kind, Exec: req.Exec, Deferred: req.Deferred,
	}); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) pgDeleteCustomTool(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	key := r.PathValue("key")
	if err := pg.DeleteCustomTool(key); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": key})
}

// testToolReq is a dry-run request from the editor: run the given (possibly unsaved)
// exec spec with sample params, without persisting the tool. Same executor path as a
// real tool call — it runs arbitrary command/script/http on the server, which the
// custom-tool feature already allows, so no new capability is granted.
type testToolReq struct {
	Key    string          `json:"key"`
	Kind   string          `json:"kind"` // command | script | http
	Exec   json.RawMessage `json:"exec"`
	Params map[string]any  `json:"params"`
}

// pgTestCustomTool executes an exec spec once and returns its raw output + error
// flag, so the editor can debug a tool before saving it. Per-kind timeouts still
// apply from the exec spec (with defaults); the outer ceiling is a hard backstop.
func (s *Server) pgTestCustomTool(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req testToolReq
	r.Body = http.MaxBytesReader(w, r.Body, defaultMaxJSONBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		writeJSONDecodeErrMsg(w, err, "无效的请求体")
		return
	}
	params := req.Params
	if params == nil {
		params = map[string]any{}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	tc := &actool.ToolContext{WorkingDir: s.m.dir} // run in the project dir, like a real call
	if field, text := testToolRendered(req.Kind, req.Exec, params); field != "" {
		if msg, blocked := s.gateTestTool(ctx, req.Key, field, text); blocked {
			writeJSON(w, 200, map[string]any{"output": msg, "is_error": true})
			return
		}
	}
	var res actool.Result
	switch req.Kind {
	case "command":
		res, _ = s.runCommandTool(ctx, req.Exec, params, tc)
	case "script":
		res, _ = s.runScriptTool(ctx, "test", req.Exec, params, tc)
	case "http":
		res, _ = s.runHTTPTool(ctx, req.Exec, params, tc)
	case "shell":
		writeErr(w, 400, "shell 类型工具是 bash 环境声明，无可执行内容")
		return
	default:
		writeErr(w, 400, "未知工具类型: "+req.Kind)
		return
	}
	writeJSON(w, 200, map[string]any{"output": res.Flatten(), "is_error": res.IsError})
}

func testToolRendered(kind string, execRaw json.RawMessage, params map[string]any) (field, text string) {
	switch kind {
	case "command":
		var spec commandExec
		_ = json.Unmarshal(execRaw, &spec)
		return "command", renderCommandTemplate(spec.Command, params, shellQuoteArgv, shellQuote)
	case "script":
		var spec scriptExec
		_ = json.Unmarshal(execRaw, &spec)
		return "code", spec.Code
	case "http":
		var spec httpExec
		_ = json.Unmarshal(execRaw, &spec)
		return "url", renderTemplate(spec.URL, params, identity)
	}
	return "", ""
}

func (s *Server) gateTestTool(ctx context.Context, toolName, field, text string) (string, bool) {
	if s.m == nil || s.m.interceptor == nil {
		return "", false
	}
	if strings.TrimSpace(toolName) == "" {
		toolName = "test"
	}
	input, _ := json.Marshal(map[string]string{field: text})
	ic := s.m.interceptor
	ctx = intercept.WithCall(ctx, toolName, input)
	dec, matched, err := ic.Match(toolName, input)
	if err != nil {
		return guard.BlockMessage("拦截规则读取失败，平台阻止执行"), true
	}
	if !matched {
		return "", false
	}
	action, ok := dec.ParsedAction()
	if !ok {
		ic.Log(ctx, intercept.ConvIDFromContext(ctx), dec, toolName, input, "denied")
		return guard.BlockMessage(fmt.Sprintf("未知拦截动作 %q，平台安全管控阻止执行", dec.Action)), true
	}
	switch action {
	case intercept.ActionDeny:
		ic.Log(ctx, intercept.ConvIDFromContext(ctx), dec, toolName, input, "denied")
		return guard.BlockMessage(dec.Message), true
	case intercept.ActionAsk:
		if !ic.HandleAsk(ctx, intercept.ConvIDFromContext(ctx), dec, toolName, input) {
			return guard.BlockMessage("人工审批未通过（用户拒绝或审批超时）"), true
		}
	case intercept.ActionAllow:
		ic.Log(ctx, intercept.ConvIDFromContext(ctx), dec, toolName, input, "allowed")
	default:
		ic.Log(ctx, intercept.ConvIDFromContext(ctx), dec, toolName, input, "denied")
		return guard.BlockMessage(fmt.Sprintf("未知拦截动作 %q，平台安全管控阻止执行", action)), true
	}
	return "", false
}

// ---------- Python 解释器(检测 + 入库 + 覆盖) ----------

const settingPythonInterp = "python_interpreter"

// detectPython finds a python interpreter absolute path (python3 preferred).
func detectPython() string {
	for _, c := range []string{"python3", "python"} {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

// pythonInterpreter resolves the interpreter: user-set > stored auto-detect > live
// detect. "" only when truly none found.
func (s *Server) pythonInterpreter() string {
	if s != nil && s.m != nil && s.m.pg != nil {
		if v, ok, _ := s.m.pg.GetSetting(settingPythonInterp); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return detectPython()
}

// seedPythonInterpreter stores the auto-detected interpreter on startup if unset
// (never clobbers a user-set value).
func (s *Server) seedPythonInterpreter() {
	if v, ok, _ := s.m.pg.GetSetting(settingPythonInterp); ok && strings.TrimSpace(v) != "" {
		return
	}
	if p := detectPython(); p != "" {
		_ = s.m.pg.SetSetting(settingPythonInterp, p)
		log.Printf("[custom-tool] 自动检测到 python 解释器: %s", p)
	}
}

// ---------- exec 规格 ----------

type commandExec struct {
	Command   string `json:"command"`
	TimeoutMs int    `json:"timeout_ms"`
}
type scriptExec struct {
	Code      string `json:"code"`
	TimeoutMs int    `json:"timeout_ms"`
}
type httpExec struct {
	Method            string            `json:"method"`
	URL               string            `json:"url"`
	Headers           map[string]string `json:"headers"`
	Body              string            `json:"body"`
	TimeoutMs         int               `json:"timeout_ms"`
	Proxy             string            `json:"proxy"`
	UseRecordingProxy bool              `json:"use_recording_proxy"`
}

func timeoutOr(ms, def int) time.Duration {
	if ms <= 0 {
		return time.Duration(def) * time.Millisecond
	}
	return time.Duration(ms) * time.Millisecond
}

// ---------- 通用工具构造 ----------

// customTools builds CoreTools for every user-defined (system=false) tool row.
// shell-kind tools are environment hints only — they surface in the Bash tool
// description via ToolResolve and do NOT create callable tool entries here.
func (s *Server) customTools() ([]actool.CoreTool, error) {
	rows, err := s.m.pg.ListCustomTools()
	if err != nil {
		return nil, err
	}
	out := make([]actool.CoreTool, 0, len(rows))
	for _, t := range rows {
		if t.Kind == "shell" {
			continue // shell hints are handled by ToolResolve → Bash description
		}
		out = append(out, s.buildCustomTool(t))
	}
	return out, nil
}

// buildCustomTool turns one custom-tool row into a CoreTool. Empty schema → a thin
// {args:string} (薄壳工具), so command/http templates can use {args}.
func (s *Server) buildCustomTool(t *db.Tool) actool.CoreTool {
	schema := ensureSchema(t.Schema)
	key, kind, execRaw := t.Key, t.Kind, t.Exec
	run := func(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
		var params map[string]any
		if len(in) > 0 {
			dec := json.NewDecoder(bytes.NewReader(in))
			dec.UseNumber()
			_ = dec.Decode(&params)
		}
		if params == nil {
			params = map[string]any{}
		}
		switch kind {
		case "command":
			return s.runCommandTool(ctx, execRaw, params, tc)
		case "script":
			return s.runScriptTool(ctx, key, execRaw, params, tc)
		case "http":
			return s.runHTTPTool(ctx, execRaw, params, tc)
		default:
			return actool.Errorf("未知自定义工具类型: " + kind), nil
		}
	}
	return actool.Build(actool.Spec{
		Name: key, Description: t.Description, Schema: schema,
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: run,
	})
}

// hasSchemaProps reports whether raw is a JSON-Schema object with ≥1 property.
// http tools require an explicit schema (the auto {args} shell can't name the
// {param} placeholders in URL/headers/body), so an empty schema is rejected.
func hasSchemaProps(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return false
	}
	props, _ := m["properties"].(map[string]any)
	return len(props) > 0
}

// ensureSchema returns the tool's schema, or a thin {args:string} when none given.
func ensureSchema(raw json.RawMessage) map[string]any {
	var m map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &m)
	}
	props, _ := m["properties"].(map[string]any)
	if len(props) > 0 {
		return m
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"args": map[string]any{"type": "string", "description": "命令/参数(自由文本)"},
		},
	}
}

// ---------- command:渲染命令 → 复用 Bash 底层 run ----------

func (s *Server) runCommandTool(ctx context.Context, execRaw json.RawMessage, params map[string]any, tc *actool.ToolContext) (actool.Result, error) {
	var spec commandExec
	_ = json.Unmarshal(execRaw, &spec)
	if strings.TrimSpace(spec.Command) == "" {
		return actool.Errorf("command 为空"), nil
	}
	cmd := renderCommandTemplate(spec.Command, params, shellQuoteArgv, shellQuote)
	// 复用 Bash 也在用的底层 run(经 Bash CoreTool.Call):自动继承安全 floor/超时/
	// 代理 env/输出溢出。工具与 Bash 平级、共用底层,不经过 Bash 这个工具让模型调。
	bashIn := commandToolBashInput(cmd, spec.TimeoutMs)
	if spec.TimeoutMs > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeoutOr(spec.TimeoutMs, 120000))
		defer cancel()
	}
	childContext := actool.ToolContext{}
	if tc != nil {
		childContext = *tc
	}
	childContext.Env = processenv.ToolOverrides(childContext.Env)
	return actool.NewBash().Call(ctx, bashIn, &childContext)
}

// commandToolBashInput is the Bash input a command tool runs on the host. Bash
// applies its own 120s default when timeout_ms is absent, which would cut a
// longer tool timeout short.
func commandToolBashInput(cmd string, timeoutMs int) json.RawMessage {
	args := map[string]any{"command": cmd}
	if timeoutMs > 0 {
		args["timeout_ms"] = timeoutMs
	}
	in, _ := json.Marshal(args)
	return in
}

// ---------- script(仅 Python):临时文件 + stdin JSON + env ----------

func (s *Server) runScriptTool(ctx context.Context, key string, execRaw json.RawMessage, params map[string]any, tc *actool.ToolContext) (actool.Result, error) {
	var spec scriptExec
	_ = json.Unmarshal(execRaw, &spec)
	if strings.TrimSpace(spec.Code) == "" {
		return actool.Errorf("script code 为空"), nil
	}
	interp := s.pythonInterpreter()
	if interp == "" {
		return actool.Errorf("未配置且未检测到 python 解释器(在系统配置里设置)"), nil
	}
	workDir := ""
	if s != nil && s.m != nil {
		workDir = s.m.dir
	}
	var sessionEnv []string
	if tc != nil {
		if tc.WorkingDir != "" {
			workDir = tc.WorkingDir
		}
		sessionEnv = tc.Env
	}
	body, err := execPython(ctx, interp, key, spec.Code, params, workDir, sessionEnv, timeoutOr(spec.TimeoutMs, 120000))
	if err != nil {
		msg := err.Error()
		if strings.TrimSpace(body) != "" {
			msg = actool.Capture(tc, body) + "\n" + msg
		}
		return actool.Errorf(msg), nil
	}
	return actool.Text(actool.Capture(tc, body)), nil
}

var pythonSafePathFlagCache sync.Map

func pythonSupportsSafePathFlag(interp string) bool {
	if v, ok := pythonSafePathFlagCache.Load(interp); ok {
		return v.(bool)
	}
	ok := exec.Command(interp, "-P", "-c", "import sys; assert sys.version_info >= (3, 11)").Run() == nil
	pythonSafePathFlagCache.Store(interp, ok)
	return ok
}

// execPython writes the code to a temp .py under workDir/.tools, runs it via interp
// with the params JSON on stdin + scalar params mirrored to TOOL_<NAME> env, and
// returns combined stdout+stderr (with a timeout/exit note). Standalone + testable.
func execPython(ctx context.Context, interp, key, code string, params map[string]any, workDir string, sessionEnv []string, timeout time.Duration) (string, error) {
	toolsDir := filepath.Join(workDir, ".tools")
	if err := os.MkdirAll(toolsDir, 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(toolsDir, key+"-*.py")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.WriteString(code); err != nil {
		f.Close()
		return "", err
	}
	f.Close()

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := []string{tmp}
	if pythonSupportsSafePathFlag(interp) {
		args = []string{"-P", tmp}
	}
	c := exec.CommandContext(runCtx, interp, args...)
	configurePythonProcess(c)
	c.Dir = workDir
	c.Env = append(processenv.Inherited(os.Environ()), sessionEnv...) // 明确会话配置优先
	// PYTHONSAFEPATH=1 reinforces -P on Python 3.11+ so workspace/.tools files
	// cannot shadow stdlib imports even if sessionEnv tries to alter PYTHONPATH.
	c.Env = append(c.Env, "PYTHONSAFEPATH=1")
	for k, v := range params { // 标量参数镜像成 TOOL_<NAME>
		if sv, ok := scalarStr(v); ok {
			c.Env = append(c.Env, "TOOL_"+strings.ToUpper(k)+"="+sv)
		}
	}
	pj, _ := json.Marshal(params)
	c.Stdin = bytes.NewReader(pj) // 参数 JSON 走 stdin
	out, err := pythonCombinedOutput(runCtx, c)
	if err != nil {
		if runCtx.Err() == context.DeadlineExceeded {
			return string(out), errors.New("... [超时终止] ...")
		}
		if errors.Is(err, exec.ErrWaitDelay) {
			// Parent exited 0; a background descendant kept inherited pipes open past WaitDelay.
			return string(out), nil
		}
		return string(out), fmt.Errorf("[exit: %w]", err)
	}
	return string(out), nil
}

// ---------- http:原生请求 + 代理 ----------

func (s *Server) runHTTPTool(ctx context.Context, execRaw json.RawMessage, params map[string]any, tc *actool.ToolContext) (actool.Result, error) {
	var spec httpExec
	_ = json.Unmarshal(execRaw, &spec)
	method := strings.ToUpper(strings.TrimSpace(spec.Method))
	if method == "" {
		method = "GET"
	}
	rawURL := renderTemplate(spec.URL, params, identity)
	if strings.TrimSpace(rawURL) == "" {
		return actool.Errorf("http url 为空"), nil
	}
	if _, err := httpsecurity.ValidateSafeEndpointURL("customtool", rawURL); err != nil {
		return actool.Errorf("目标 URL 被安全策略拒绝: " + err.Error()), nil
	}
	// 带有存储请求头或正文的 HTTP 工具只能向配置时锁定的固定 Origin 发送数据，
	// 防止模板参数化的主机/端口或跨源重定向将密钥或固定正文转发给第三方。
	secretOrigin, originErr := httpToolSecretOrigin(spec, rawURL)
	if originErr != nil {
		return actool.Errorf(originErr.Error()), nil
	}
	var bodyReader io.Reader
	if spec.Body != "" {
		bodyReader = strings.NewReader(renderTemplate(spec.Body, params, identity))
	}
	runCtx, cancel := context.WithTimeout(ctx, timeoutOr(spec.TimeoutMs, 30000))
	defer cancel()
	req, err := http.NewRequestWithContext(runCtx, method, rawURL, bodyReader)
	if err != nil {
		return actool.Errorf(err.Error()), nil
	}
	for k, v := range spec.Headers {
		req.Header.Set(k, renderTemplate(v, params, identity))
	}
	checkRedirect := httpsecurity.SameOriginRedirect
	if secretOrigin != "" {
		checkRedirect = secretOriginRedirectCheck(secretOrigin, checkRedirect)
	}
	tr, err := s.httpProxyTransport(spec)
	if err != nil {
		return actool.Errorf("代理配置无效: " + err.Error()), nil
	}
	if tr == nil {
		tr = httpsecurity.NewSafeTransportWithPolicy(httpsecurity.TargetPolicy{
			Prefix:        "customtool",
			AllowLoopback: httpsecurity.IsExplicitLoopbackURL(rawURL),
		})
	}
	defer tr.CloseIdleConnections()
	client := httpsecurity.NewClientWithTransport(tr, timeoutOr(spec.TimeoutMs, 30000), checkRedirect)
	resp, err := client.Do(req)
	if err != nil {
		return actool.Errorf("请求失败: " + err.Error()), nil
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	out := map[string]any{"status": resp.StatusCode, "body": string(respBody)}
	b, _ := json.Marshal(out)
	return actool.Text(actool.Capture(tc, string(b))), nil
}

// httpToolHasSecrets reports whether an HTTP tool carries stored header values,
// body content, or URL userinfo credentials that must remain bound to a fixed origin.
func httpToolHasSecrets(spec httpExec) bool {
	for _, v := range spec.Headers {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	if strings.TrimSpace(spec.Body) != "" {
		return true
	}
	return urlCarriesUserinfo(spec.URL)
}

// urlCarriesUserinfo reports whether the authority of a tool url names a user,
// which is where a credential would sit: https://user:pass@host/. The authority
// is read as text because a url template may carry a {param} in the host, which
// url.Parse refuses, and such a template is allowed for a tool without stored
// secrets.
func urlCarriesUserinfo(raw string) bool {
	_, rest, ok := urlAuthoritySplit(strings.TrimSpace(raw))
	if !ok {
		return false
	}
	authority := rest
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority = rest[:end]
	}
	return strings.Contains(authority, "@")
}

// isURLScheme reports whether s is a url scheme: a letter followed by letters,
// digits, '+', '-' or '.'. A "://" that sits inside a path, query or fragment
// ("{base}/v1?next=https://...") belongs to that text, not to a scheme.
func isURLScheme(s string) bool {
	// A template may stand in for the scheme itself: "{scheme}://svc:pw@host" is a
	// url with an authority, and the credential in it has to be seen.
	if len(s) > 1 && s[0] == '{' && s[len(s)-1] == '}' {
		return true
	}
	if s == "" || !((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '+' || c == '-' || c == '.' {
			continue
		}
		return false
	}
	return true
}

// urlAuthoritySplit splits a url into the text before its authority and the
// authority with everything after it. A network-path reference ("//host/path")
// has no scheme and still carries an authority, which url.Parse also recognized.
func urlAuthoritySplit(s string) (head, rest string, ok bool) {
	// The leading "//" is checked first: a network-path url can carry a "://" of
	// its own inside its query ("//svc:pw@host/v1?next=https://other"), and
	// finding that one first would put the authority in the wrong place.
	if strings.HasPrefix(s, "//") {
		return "//", s[2:], true
	}
	if i := strings.Index(s, "://"); i >= 0 && isURLScheme(s[:i]) {
		return s[:i+3], s[i+3:], true
	}
	return "", "", false
}

const errCustomToolInvalidProxy = "http 工具的代理 URL 无效，请使用 http://、https:// 或 socks5:// 并包含主机名"

// validateHTTPToolExec refuses credentials embedded in URL userinfo, a
// secret-bearing HTTP tool whose url authority is parameterized, as well as any
// HTTP tool carrying an invalid proxy URL. Stored headers and body would
// otherwise follow the rendered host to any third party, and an invalid proxy
// URL would fail or misroute at execution time.
func validateHTTPToolExec(raw json.RawMessage) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var spec httpExec
	if json.Unmarshal(raw, &spec) != nil {
		return errors.New("无效的 HTTP 工具配置")
	}
	// A credential in the url is shown in clear, follows a parameterized host
	// to any third party, and makes https://api.example.com@evil.example look
	// like the host it is not. Put credentials in a header instead.
	if urlCarriesUserinfo(spec.URL) {
		return errors.New("HTTP 工具 URL 不能包含 user:pass@ 凭据，请改用请求头（header）配置并固定到同一 Origin")
	}
	if p := strings.TrimSpace(spec.Proxy); p != "" {
		if _, err := traffic.ValidateProxyURL(p); err != nil {
			// Do not quote the raw proxy URL, which may carry user:pass credentials.
			return errors.New(errCustomToolInvalidProxy)
		}
	}
	if !httpToolHasSecrets(spec) {
		return nil
	}
	if _, ok := fixedHTTPOrigin(spec.URL); !ok {
		return errors.New("带有请求头或请求体的 HTTP 工具必须使用固定 Origin：URL 协议、主机与端口不能包含模板参数")
	}
	return nil
}

// httpToolSecretOrigin returns the origin a secret-bearing HTTP tool must stay
// on, or "" when the tool carries no stored header or body.
func httpToolSecretOrigin(spec httpExec, rawURL string) (string, error) {
	if !httpToolHasSecrets(spec) {
		return "", nil
	}
	fixed, ok := fixedHTTPOrigin(spec.URL)
	if !ok {
		return "", errors.New("带有请求头或请求体的 HTTP 工具必须使用固定协议、主机与端口（不能包含参数）")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", errors.New("http url 无效")
	}
	rendered, err := canonicalOrigin(u)
	if err != nil || rendered != fixed {
		return "", fmt.Errorf("带有请求头或请求体的 HTTP 工具渲染后的 URL 必须保持在固定 Origin %s", fixed)
	}
	return fixed, nil
}

// fixedHTTPOrigin returns the canonical origin of a url template whose scheme,
// host and port are literal.
func fixedHTTPOrigin(template string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(template))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", false
	}
	if strings.ContainsAny(u.Scheme, "{}") || strings.ContainsAny(u.Host, "{}") ||
		(u.User != nil && strings.ContainsAny(u.User.String(), "{}")) {
		return "", false
	}
	origin, err := canonicalOrigin(u)
	if err != nil {
		return "", false
	}
	return origin, true
}

// canonicalOrigin normalizes scheme, host case and default port, so a redirect
// is same-origin only when it keeps all three.
func canonicalOrigin(u *url.URL) (string, error) {
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("不支持的协议 %q，仅支持 http 或 https", u.Scheme)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return "", errors.New("url 缺少主机名")
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		return scheme + "://" + net.JoinHostPort(host, port), nil
	}
	if strings.Contains(host, ":") {
		return scheme + "://[" + host + "]", nil
	}
	return scheme + "://" + host, nil
}

// secretOriginRedirectCheck refuses a redirect hop that leaves the origin the
// tool's stored headers and body were configured for.
func secretOriginRedirectCheck(origin string, check func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		next, err := canonicalOrigin(req.URL)
		if err != nil || next != origin {
			return errors.New("拒绝重定向到不同 Origin：带有请求头或请求体的 HTTP 工具不允许跨源跳转")
		}
		if check != nil {
			return check(req, via)
		}
		return nil
	}
}

// httpProxyTransport builds a Transport for the http tool's proxy config, or nil
// (direct) when no proxy is configured. use_recording_proxy routes through the
// recording proxy + trusts its CA. Returns an error on invalid proxy config so
// callers fail closed instead of falling back to direct dialing.
func (s *Server) httpProxyTransport(spec httpExec) (*http.Transport, error) {
	proxyStr := strings.TrimSpace(spec.Proxy)
	var caFile string
	if spec.UseRecordingProxy && s != nil && s.m != nil {
		if addr := strings.TrimSpace(s.m.ProxyAddr()); addr != "" {
			proxyStr = addr
			caFile = s.m.ProxyCACert()
		}
	}
	if proxyStr == "" {
		return nil, nil
	}
	if !strings.Contains(proxyStr, "://") {
		proxyStr = "http://" + proxyStr
	}
	pu, err := httpsecurity.ValidateProxyURL(proxyStr)
	if err != nil {
		return nil, err
	}
	if ip, err := netip.ParseAddr(strings.TrimSuffix(pu.URL().Hostname(), ".")); err == nil {
		if err := httpsecurity.CheckDialAddress("customtool", net.JoinHostPort(ip.String(), "80"), true); err != nil {
			return nil, err
		}
	}
	var tlsCfg *tls.Config
	if caFile != "" {
		if pem, err := os.ReadFile(caFile); err == nil {
			pool := x509.NewCertPool()
			if pool.AppendCertsFromPEM(pem) {
				tlsCfg = &tls.Config{RootCAs: pool}
			}
		}
	}
	tr := httpsecurity.NewSafeTransportWithPolicy(httpsecurity.TargetPolicy{
		Prefix:          "customtool",
		AllowLoopback:   httpsecurity.IsExplicitLoopbackURL(pu.String()),
		Proxy:           pu,
		TLSClientConfig: tlsCfg,
	})
	return tr, nil
}

// ---------- helpers ----------

func identity(s string) string { return s }

// shellQuote single-quotes a value for safe shell interpolation.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// shellQuoteArgv turns an argument array into shell words, quoting each item separately.
func shellQuoteArgv(v any) string {
	items, ok := v.([]any)
	if !ok {
		return shellQuote(valToStr(v))
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, shellQuote(valToStr(item)))
	}
	return strings.Join(parts, " ")
}

func renderTemplateValues(tmpl string, params map[string]any, quote func(string, any) string) string {
	var b strings.Builder
	b.Grow(len(tmpl))
	for i := 0; i < len(tmpl); {
		start := strings.IndexByte(tmpl[i:], '{')
		if start < 0 {
			b.WriteString(tmpl[i:])
			break
		}
		start += i
		b.WriteString(tmpl[i:start])
		end := strings.IndexByte(tmpl[start+1:], '}')
		if end < 0 {
			b.WriteString(tmpl[start:])
			break
		}
		end += start + 1
		name := tmpl[start+1 : end]
		if v, ok := params[name]; ok {
			b.WriteString(quote(name, v))
			i = end + 1
			continue
		}
		b.WriteByte('{')
		i = start + 1
	}
	return b.String()
}

// renderTemplate replaces each {name} in the original template. The inserted
// text is not scanned again, so a value that contains {other} stays literal.
func renderTemplate(tmpl string, params map[string]any, quote func(string) string) string {
	return renderTemplateValues(tmpl, params, func(_ string, v any) string { return quote(valToStr(v)) })
}

// renderCommandTemplate gives the reserved {argv} array one shell word per item.
func renderCommandTemplate(tmpl string, params map[string]any, quoteArgv func(any) string, quoteOther func(string) string) string {
	return renderTemplateValues(tmpl, params, func(name string, v any) string {
		if name == "argv" {
			return quoteArgv(v)
		}
		return quoteOther(valToStr(v))
	})
}

// valToStr renders a param value: scalars as-is, arrays/objects as compact JSON.
func valToStr(v any) string {
	if sv, ok := scalarStr(v); ok {
		return sv
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// scalarStr returns (string, true) for scalar values, ("", false) for arrays/objects.
func scalarStr(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return fmt.Sprintf("%t", x), true
	case json.Number:
		// Integers keep every digit; 80.0 and 1e3 still render as 80 and 1000.
		if strings.ContainsAny(x.String(), ".eE") {
			if f, err := x.Float64(); err == nil {
				return scalarStr(f)
			}
		}
		return x.String(), true
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprintf("%d", int64(x)), true
		}
		return fmt.Sprintf("%g", x), true
	case nil:
		return "", true
	default:
		return "", false
	}
}
