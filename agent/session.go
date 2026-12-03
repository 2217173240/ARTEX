package agent

import (
	"github.com/Autumn-27/norma/agentcore"
	actool "github.com/Autumn-27/norma/tool"
)

// newSession builds every Norma session ARTEX runs.
//
// Norma's background-task tools (Monitor, TaskOutput, TaskStop, TaskList) start
// commands in the panel process, so any session without a Bash tool (e.g. Auto,
// mainagent, goals, or restricted orchestration agents) must disable them so an
// orchestration model cannot gain a shell through Monitor. Sessions with Bash
// keep the task manager for background commands and pause termination.
//
// A nil tool list causes Norma to install its own unconfined file and shell
// tools, so nil is normalized to an empty slice.
func newSession(opts agentcore.Options) *agentcore.Session {
	if opts.Tools == nil {
		opts.Tools = []actool.CoreTool{}
	}
	if !hasBashTool(opts.Tools) {
		opts.DisableBackgroundTasks = true
	}
	return agentcore.NewSession(opts)
}

func hasBashTool(tools []actool.CoreTool) bool {
	for _, tool := range tools {
		if tool.Name() == "Bash" {
			return true
		}
	}
	return false
}
