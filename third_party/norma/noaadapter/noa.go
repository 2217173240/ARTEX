package noaadapter

import (
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/noa"
	"github.com/Autumn-27/norma/tool"
)

// Enable wires noa into a set of agentcore Options.
//
// This is the ONLY entry point, and it is all-or-nothing by design. It attaches
// three things at once:
//
//  1. opts.Compactor          — takes over the view (and disables the built-in
//     Compaction, which a session cannot run alongside it)
//  2. opts.Tools += Compress  — the compression tool
//  3. opts.AppendSystemPrompt — the three resident prompt sections, rendered
//     against the tool names in opts.Tools at Enable time so the archive
//     guidance never teaches a tool the session does not have
//
// A nil opts.Tools with opts.UseDefaultTools is resolved to tool.DefaultTools()
// here (before Compress is appended), so the default toolset survives Enable.
//
// They must live or die together. Wiring them separately makes three ways to
// get it half-right, and each failure is quiet:
//
//   - no Compactor: the model compresses, the panel says it worked, and the
//     view never changes — the compression went nowhere.
//   - no tool: the prompt teaches a tool that does not exist.
//   - no prompt: the model has the tool but not the rules, and writes summaries
//     that drop paths, decisions and error strings. Nothing reports an error;
//     it surfaces hours later as a model that has forgotten what it did.
//
// Not calling Enable is the off switch: nothing is attached, and the built-in
// compaction keeps working exactly as before.
func Enable(opts *agentcore.Options, o Options) error {
	if o.ModelContextLimit == 0 && o.Config == nil {
		o.ModelContextLimit = defaultContextLimit
	}
	if o.OnWarn == nil {
		o.OnWarn = opts.OnWarn
	}
	sess, err := newSession(o)
	if err != nil {
		return err
	}

	if opts.Tools == nil && opts.UseDefaultTools {
		opts.Tools = tool.DefaultTools()
	}
	names := registeredToolNames(opts.Tools)
	sess.toolNames = names

	opts.Compactor = &Compactor{sess: sess}
	opts.Tools = append(opts.Tools, newCompressTool(sess))
	noaPrompt := noa.BuildSystemPrompt(noa.Sections{Tools: names})
	if opts.DynamicBoundary > 0 && opts.DynamicBoundary < len(opts.SystemPrompt) {
		// SystemPrompt already splits static prefix [:b] from dynamic tail [b:].
		// Insert noa's static section at the boundary so it joins the cached
		// prefix without pulling dynamic segments inside DynamicBoundary.
		b := opts.DynamicBoundary
		var sys []string
		sys = append(sys, opts.SystemPrompt[:b]...)
		sys = append(sys, noaPrompt)
		sys = append(sys, opts.SystemPrompt[b:]...)
		opts.SystemPrompt = sys
		opts.DynamicBoundary = b + 1
	} else {
		opts.AppendSystemPrompt = append(opts.AppendSystemPrompt, noaPrompt)
		// The prompt section is fully static, so it belongs in the cacheable prefix.
		// Left past the boundary it would be re-billed every single request.
		opts.DynamicBoundary = len(opts.SystemPrompt) + len(opts.AppendSystemPrompt)
	}
	return nil
}

// registeredToolNames lists tool names; it is never nil, so the prompt
// builders treat an empty toolset as known-empty rather than legacy.
func registeredToolNames(tools []tool.CoreTool) []string {
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		if t != nil {
			names = append(names, t.Name())
		}
	}
	return names
}

// defaultContextLimit is used when the host names no window. It is deliberately
// conservative: guessing high would delay every pressure threshold past the
// point where they could still help.
const defaultContextLimit = 200000

// EnableWithSession is Enable, also returning the session so a host can inspect
// state or archives. The session is owned by the returned wiring; callers must
// not construct a second one over the same directory.
func EnableWithSession(opts *agentcore.Options, o Options) (*Session, error) {
	if err := Enable(opts, o); err != nil {
		return nil, err
	}
	c, ok := opts.Compactor.(*Compactor)
	if !ok {
		return nil, ErrNoArchiveDir
	}
	return c.sess, nil
}

var _ tool.CoreTool = newCompressTool(&Session{cfg: noa.DefaultConfig(1)})
