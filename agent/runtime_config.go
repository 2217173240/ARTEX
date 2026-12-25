package agent

import (
	"bytes"

	"github.com/Autumn-27/artex/guard"
	"github.com/Autumn-27/norma/agentcore"
)

// AgentRuntimeConfig is the per-agent runtime wiring every built-in agent
// (Planner, Worker, MainAgent, ChatAgent) shares: egress proxy + MITM CA,
// web-search backend, the per-run resolvers for streaming / noa / output cap,
// the guard, and the optional evaluator gate. It is embedded in each agent, so
// the exported setters (SetProxy, SetWebSearch, SetNonStreaming, SetNoaEnabled,
// SetMaxTokens, SetGuard, SetEvaluatorGate) are promoted with the signatures
// the server already calls.
type AgentRuntimeConfig struct {
	proxyAddr       string        // recording/egress proxy for WebFetch + Bash (empty = direct)
	proxyCACert     string        // recording proxy's CA cert path (HTTPS verify); set only while recording
	proxyAuthSecret []byte        // optional per-process HMAC secret for per-worker proxy attribution
	webSearch       WebSearchOpts // web_search tool backend selection (off by default)
	nonStreamingFn func() bool   // resolver: use non-streaming (Complete) path? (nil = streaming)
	noaEnabledFn   func() bool   // resolver: use experimental noa compaction? (nil = off)
	maxTokensFn    func() int    // resolver: per-reply output cap (nil/0 = send no cap)
	guard          *guard.Guard  // intercept rules + audit; nil falls back to a baseline guard
	evaluator      EvaluatorGate // optional isolated judges for findings / goal proofs
}

// SetProxy configures the egress proxy that WebFetch and Bash route through,
// plus the CA cert WebFetch trusts to verify HTTPS through that MITM proxy.
func (rc *AgentRuntimeConfig) SetProxy(addr, caCert string) {
	rc.proxyAddr, rc.proxyCACert = addr, caCert
}

// SetProxyAuthSecret configures the ephemeral HMAC secret used to sign per-run
// worker proxy credentials (t<taskID>-i<intentID>:<hmac>) when traffic capture
// is active. Passing nil disables proxy attribution signing.
func (rc *AgentRuntimeConfig) SetProxyAuthSecret(secret []byte) {
	rc.proxyAuthSecret = bytes.Clone(secret)
}

// SetWebSearch selects the web_search backend (off by default).
func (rc *AgentRuntimeConfig) SetWebSearch(o WebSearchOpts) { rc.webSearch = o }

// SetNonStreaming wires a resolver deciding whether runs use the non-streaming
// model path. nil/unset = streaming. Read per run so a toggle takes effect
// without rebuilding the agent.
func (rc *AgentRuntimeConfig) SetNonStreaming(fn func() bool) { rc.nonStreamingFn = fn }

// SetNoaEnabled wires a resolver deciding whether runs use the experimental noa
// context-compression mechanism. nil/unset = off (built-in compaction).
func (rc *AgentRuntimeConfig) SetNoaEnabled(fn func() bool) { rc.noaEnabledFn = fn }

// SetMaxTokens wires a resolver for the per-reply output cap. nil/unset or 0 =
// send no cap and let the endpoint decide.
func (rc *AgentRuntimeConfig) SetMaxTokens(fn func() int) { rc.maxTokensFn = fn }

// SetGuard attaches the guard (with user-configured intercept rules).
func (rc *AgentRuntimeConfig) SetGuard(g *guard.Guard) { rc.guard = g }

// SetEvaluatorGate attaches the optional evaluator gate applied to the agent's
// report_finding / prove_goal tools.
func (rc *AgentRuntimeConfig) SetEvaluatorGate(g EvaluatorGate) { rc.evaluator = g }

func (rc *AgentRuntimeConfig) nonStreaming() bool {
	return rc.nonStreamingFn != nil && rc.nonStreamingFn()
}

func (rc *AgentRuntimeConfig) maxTokens() int {
	if rc.maxTokensFn == nil {
		return 0
	}
	return rc.maxTokensFn()
}

// guardOrBaseline returns the configured guard. Every session runs behind a
// guard: without a configured one, a baseline guard still audits each call.
func (rc *AgentRuntimeConfig) guardOrBaseline() *guard.Guard {
	if rc.guard != nil {
		return rc.guard
	}
	return guard.New()
}

// applyRuntime fills the shared session wiring into opts: WebFetch through the
// egress proxy (trusting its CA), web search, the Bash proxy environment,
// streaming mode, output cap and guard hooks. ws is passed explicitly because
// a caller may narrow it for one run (ChatAgent's per-call toggle).
func (rc *AgentRuntimeConfig) applyRuntime(opts *agentcore.Options, ws WebSearchOpts) {
	opts.EnableWebFetch = true
	opts.WebFetchProxy = rc.proxyAddr
	opts.WebFetchCACert = rc.proxyCACert
	opts.EnableWebSearch = ws.Enabled
	opts.WebSearchBackend = ws.Backend
	opts.BraveSearchAPIKey = ws.BraveKey
	opts.TavilySearchAPIKey = ws.TavilyKey
	opts.DeepSeekSearchBaseURL = ws.DeepSeekBaseURL
	opts.DeepSeekSearchAPIKey = ws.DeepSeekAPIKey
	opts.DeepSeekSearchModel = ws.DeepSeekModel
	opts.WebSearchProxy = ws.Proxy
	opts.BashEnv = proxyEnv(rc.proxyAddr, rc.proxyCACert)
	opts.NonStreaming = rc.nonStreaming()
	opts.MaxTokens = rc.maxTokens()
	opts.Hooks = rc.guardOrBaseline().Hooks()
}
