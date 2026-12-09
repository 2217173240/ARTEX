package noaadapter

import (
	"slices"
	"testing"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/noa"
	"github.com/Autumn-27/norma/tool"
)

func TestEnableArchivePromptMatchesAvailableTools(t *testing.T) {
	for _, tc := range []struct {
		name     string
		tools    []tool.CoreTool
		want     []string
		defaults bool
	}{
		{"read_bash", []tool.CoreTool{tool.NewRead(), tool.NewBash()}, []string{"Read", "Bash"}, false},
		{"read_grep", []tool.CoreTool{tool.NewRead(), tool.NewGrep()}, []string{"Read", "Grep"}, false},
		{"no_readers", []tool.CoreTool{}, []string{}, false},
		{"defaults", nil, toolNames(tool.DefaultTools()), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := agentcore.Options{Tools: tc.tools, UseDefaultTools: tc.defaults}
			sess, err := EnableWithSession(&opts, Options{ArchiveBaseDir: t.TempDir(), SessionID: "tools"})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(sess.toolNames, tc.want) || sess.toolNames == nil {
				t.Fatalf("captured tools = %#v, want %#v", sess.toolNames, tc.want)
			}
			if got := toolNames(opts.Tools); !slices.Equal(got, append(slices.Clone(tc.want), noa.CompressToolName)) {
				t.Fatalf("registered tools = %v", got)
			}
			wantPrompt := noa.BuildSystemPrompt(noa.Sections{Tools: tc.want})
			if !slices.Contains(opts.AppendSystemPrompt, wantPrompt) {
				t.Fatalf("archive prompt does not match registered tools %v", tc.want)
			}
		})
	}
}
