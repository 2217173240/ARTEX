package agent

import (
	"github.com/Autumn-27/artex/guard"
	"github.com/Autumn-27/norma/agentcore"
)

// newSession builds every Norma session ARTEX runs.
//
// agentcore.NewSession is fail-closed: a nil tool list is an empty toolset (the
// SDK's unconfined file/shell defaults require an explicit UseDefaultTools),
// and the background-task tools (Monitor, TaskOutput, TaskStop, TaskList) are
// only added when the toolset contains Bash. ARTEX never opts into defaults,
// so orchestration sessions without Bash cannot gain a shell through Monitor.
// Every session also runs behind a non-nil guard hook registry at minimum.
// Keeping one construction point lets tests assert that no caller bypasses it.
func newSession(opts agentcore.Options) *agentcore.Session {
	opts.UseDefaultTools = false
	if opts.Hooks == nil {
		opts.Hooks = guard.New().Hooks()
	}
	return agentcore.NewSession(opts)
}
