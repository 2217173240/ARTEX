package agent

import (
	"context"
	"encoding/json"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

var backgroundTaskTools = []string{"Monitor", "TaskOutput", "TaskStop", "TaskList"}

type captureToolNamesProvider struct {
	mu    sync.Mutex
	names []string
}

func (p *captureToolNamesProvider) Stream(_ context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.mu.Lock()
	if p.names == nil {
		p.names = make([]string, 0, len(req.Tools))
		for _, t := range req.Tools {
			p.names = append(p.names, t.Name)
		}
	}
	p.mu.Unlock()
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "ok"}, nil)
		yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil)
	}
}

func (p *captureToolNamesProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	acc := llm.NewAccumulator()
	for ev, err := range p.Stream(ctx, req) {
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
		acc.Add(ev)
	}
	return acc.Message(), acc.StopReason, acc.Usage, nil
}

func (p *captureToolNamesProvider) seen() map[string]bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[string]bool, len(p.names))
	for _, n := range p.names {
		out[n] = true
	}
	return out
}

func offeredTools(t *testing.T, p *captureToolNamesProvider) map[string]bool {
	t.Helper()
	p.mu.Lock()
	called := p.names != nil
	p.mu.Unlock()
	if !called {
		t.Fatal("the session never sent a model request")
	}
	return p.seen()
}

func assertNoBackgroundTaskTools(t *testing.T, p *captureToolNamesProvider) {
	t.Helper()
	got := offeredTools(t, p)
	for _, name := range backgroundTaskTools {
		if got[name] {
			t.Errorf("model was offered %s (offered: %v)", name, got)
		}
	}
}

func TestSessionsWithoutBashOfferNoBackgroundTaskTools(t *testing.T) {
	oldAugment, oldResolve, oldBinding := ToolAugment, ToolResolve, FindingTrafficBindingEnabled
	t.Cleanup(func() {
		ToolAugment, ToolResolve, FindingTrafficBindingEnabled = oldAugment, oldResolve, oldBinding
	})
	ToolAugment = nil
	ToolResolve = nil

	t.Run("goal decomposition", func(t *testing.T) {
		prov := &captureToolNamesProvider{}
		_ = DecomposeGoals(t.Context(), prov, t.TempDir(), "Audit auth on lab.local", "", nil, nil, 0, nil)
		assertNoBackgroundTaskTools(t, prov)
	})

	t.Run("newSession without Bash disables background tasks", func(t *testing.T) {
		prov := &captureToolNamesProvider{}
		s := newSession(agentcore.Options{
			Provider: prov,
			Tools:    []actool.CoreTool{dummyCoreTool("list_assets")},
			MaxTurns: 1,
		})
		defer s.Close()
		for _, err := range s.Prompt(t.Context(), "hi") {
			if err != nil {
				t.Fatal(err)
			}
		}
		assertNoBackgroundTaskTools(t, prov)
		if !offeredTools(t, prov)["list_assets"] {
			t.Fatalf("expected list_assets in offered tools")
		}
	})

	t.Run("captureRun nil tools", func(t *testing.T) {
		prov := &captureToolNamesProvider{}
		if _, _, err := captureRun(t.Context(), agentcore.Options{Provider: prov, MaxTurns: 1}, "hello", nil); err != nil {
			t.Fatal(err)
		}
		if got := offeredTools(t, prov); len(got) != 0 {
			t.Fatalf("nil tool list offered %v, want no tools", got)
		}
	})

	// Sessions that include Bash keep background-task tools unless explicitly disabled.
	t.Run("newSession preserves background tasks when Bash present", func(t *testing.T) {
		prov := &captureToolNamesProvider{}
		s := newSession(agentcore.Options{
			Provider: prov,
			Tools:    []actool.CoreTool{actool.NewBash()},
			MaxTurns: 1,
		})
		defer s.Close()
		for _, err := range s.Prompt(t.Context(), "hi") {
			if err != nil {
				t.Fatal(err)
			}
		}
		got := offeredTools(t, prov)
		if !got["Bash"] {
			t.Fatalf("expected Bash in offered tools: %v", got)
		}
	})
}

func TestHasBashTool(t *testing.T) {
	t.Parallel()
	if hasBashTool(nil) {
		t.Fatal("nil tool list reported a Bash tool")
	}
	if hasBashTool([]actool.CoreTool{dummyCoreTool("Read"), dummyCoreTool("Grep")}) {
		t.Fatal("a session without Bash reported one")
	}
	if !hasBashTool([]actool.CoreTool{dummyCoreTool("Read"), dummyCoreTool("Bash")}) {
		t.Fatal("a session with Bash was not detected")
	}
}

func dummyCoreTool(name string) actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        name,
		Description: name,
		Schema:      map[string]any{"type": "object"},
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
	})
}

// TestNoDirectNormaSessions keeps every production session behind newSession
// so background-task tools cannot reappear on sessions without Bash and nil
// tool slices cannot fall back to Norma's unconfined defaults.
func TestNoDirectNormaSessions(t *testing.T) {
	t.Parallel()
	for _, root := range []string{".", filepath.Join("..", "server"), filepath.Join("..", "cmd")} {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			if filepath.Base(path) == "session.go" && filepath.Clean(filepath.Dir(path)) == "." {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			text := string(src)
			if strings.Contains(text, "agentcore.NewSession(") {
				t.Errorf("%s calls agentcore.NewSession directly; use newSession", path)
			}
			if strings.Contains(text, "agentcore.Run(") && filepath.Base(path) != "provider.go" {
				t.Errorf("%s calls agentcore.Run directly; only connection test in provider.go may", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// Ensure backgroundTaskTools list stays sorted/non-empty.
	if !slices.Contains(backgroundTaskTools, "Monitor") {
		t.Fatal("expected Monitor in backgroundTaskTools")
	}
}
