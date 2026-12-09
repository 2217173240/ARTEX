package noaadapter

import (
	"strings"
	"testing"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/noa"
	"github.com/Autumn-27/norma/tool"
)

func enabledPrompt(t *testing.T, opts agentcore.Options) (string, *Session) {
	t.Helper()
	sess, err := EnableWithSession(&opts, Options{ArchiveBaseDir: t.TempDir(), SessionID: "tools"})
	if err != nil {
		t.Fatalf("Enable: %v", err)
	}
	all := append(append([]string(nil), opts.SystemPrompt...), opts.AppendSystemPrompt...)
	for _, p := range all {
		if strings.Contains(p, noa.SystemPromptHeader) {
			return p, sess
		}
	}
	t.Fatal("noa prompt not attached")
	return "", nil
}

// The resident prompt must not teach Grep when the session has no Grep tool.
func TestEnableArchivePromptOmitsUnregisteredGrep(t *testing.T) {
	prompt, sess := enabledPrompt(t, agentcore.Options{Tools: []tool.CoreTool{tool.NewRead(), tool.NewBash()}})
	if strings.Contains(prompt, "Grep(") {
		t.Fatal("prompt teaches Grep( without a registered Grep tool")
	}
	if !strings.Contains(prompt, `Bash(command="grep -rn 'refresh token' <archive root>")`) || !strings.Contains(prompt, "with the Read tool") {
		t.Fatalf("prompt lacks Bash grep / Read guidance:\n%s", prompt)
	}
	if got := strings.Join(sess.toolNames, ","); got != "Read,Bash" {
		t.Fatalf("session tool names = %q, want Read,Bash (captured before Compress)", got)
	}
}

func TestEnableArchivePromptWithGrep(t *testing.T) {
	prompt, _ := enabledPrompt(t, agentcore.Options{Tools: []tool.CoreTool{tool.NewRead(), tool.NewGrep()}})
	if !strings.Contains(prompt, `Grep(pattern="refresh token", path="<archive root>")`) {
		t.Fatal("prompt lacks the Grep example although Grep is registered")
	}
}

// With neither Read nor Bash the prompt says the archives are unreadable and
// names no tool.
func TestEnableArchivePromptWithoutReaders(t *testing.T) {
	prompt, _ := enabledPrompt(t, agentcore.Options{Tools: []tool.CoreTool{}})
	archive := prompt[strings.Index(prompt, "COMPRESSION SUMMARIES"):]
	for _, name := range []string{"Grep(", "Bash(", "Read tool"} {
		if strings.Contains(archive, name) {
			t.Fatalf("unreadable-archive prompt names %q", name)
		}
	}
	if !strings.Contains(archive, "no tool available in this session can open") {
		t.Fatal("prompt does not say the archives are unreadable in this session")
	}
}

// UseDefaultTools with nil Tools resolves to the default toolset before
// Compress is appended, so the defaults survive Enable and the prompt sees them.
func TestEnableResolvesUseDefaultTools(t *testing.T) {
	opts := agentcore.Options{UseDefaultTools: true}
	if err := Enable(&opts, Options{ArchiveBaseDir: t.TempDir(), SessionID: "defaults"}); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	names := toolNames(opts.Tools)
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, "Read") || !strings.Contains(joined, "Grep") || !strings.Contains(joined, noa.CompressToolName) {
		t.Fatalf("tools after Enable = %v, want defaults plus Compress", names)
	}
	prompt := strings.Join(opts.AppendSystemPrompt, "\n")
	if !strings.Contains(prompt, `Grep(pattern="refresh token"`) {
		t.Fatal("default toolset includes Grep but the prompt omits it")
	}
}
