package agentcore

import (
	"sort"
	"testing"

	"github.com/Autumn-27/norma/tool"
)

func registryNames(s *Session) []string {
	var names []string
	for _, t := range s.registry.List() {
		names = append(names, t.Name())
	}
	sort.Strings(names)
	return names
}

func hasName(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

var backgroundToolNames = []string{"TaskOutput", "TaskStop", "TaskList", "Monitor"}

func newTestSession(t *testing.T, opts Options) *Session {
	t.Helper()
	t.Setenv("AGENT_CORE_DISABLE_BACKGROUND_TASKS", "")
	s := NewSession(opts)
	t.Cleanup(func() { s.Close() })
	return s
}

// nil Tools is fail-closed: no base tools, no background-task manager.
func TestNewSessionNilToolsIsEmpty(t *testing.T) {
	s := newTestSession(t, Options{})
	if names := registryNames(s); len(names) != 0 {
		t.Fatalf("nil Tools registered %v, want no tools", names)
	}
	if s.tasks != nil {
		t.Fatal("background task manager created without Bash")
	}
}

// Feature options still contribute their own tools on top of an empty base.
func TestNewSessionNilToolsKeepsFeatureTools(t *testing.T) {
	s := newTestSession(t, Options{Todos: tool.NewTodoStore()})
	if names := registryNames(s); len(names) != 1 || names[0] != "TodoWrite" {
		t.Fatalf("tools = %v, want only TodoWrite", names)
	}
}

// UseDefaultTools restores the default toolset, and because it includes Bash,
// the background-task tools and manager.
func TestNewSessionUseDefaultTools(t *testing.T) {
	s := newTestSession(t, Options{UseDefaultTools: true})
	names := registryNames(s)
	for _, d := range tool.DefaultTools() {
		if !hasName(names, d.Name()) {
			t.Fatalf("default tool %s missing from %v", d.Name(), names)
		}
	}
	for _, bg := range backgroundToolNames {
		if !hasName(names, bg) {
			t.Fatalf("background tool %s missing from %v", bg, names)
		}
	}
	if s.tasks == nil {
		t.Fatal("background task manager missing with Bash present")
	}
}

// UseDefaultTools only fills a nil Tools; an explicit list is authoritative.
func TestNewSessionExplicitToolsIgnoreUseDefaultTools(t *testing.T) {
	s := newTestSession(t, Options{Tools: []tool.CoreTool{tool.NewRead()}, UseDefaultTools: true})
	if names := registryNames(s); len(names) != 1 || names[0] != "Read" {
		t.Fatalf("tools = %v, want only Read", names)
	}
	if s.tasks != nil {
		t.Fatal("background task manager created without Bash")
	}
}

func TestNewSessionBackgroundTasksRequireBashAndEnablement(t *testing.T) {
	withBash := newTestSession(t, Options{Tools: []tool.CoreTool{tool.NewBash()}})
	if names := registryNames(withBash); !hasName(names, "TaskOutput") || withBash.tasks == nil {
		t.Fatalf("Bash session tools = %v, want background tools and manager", names)
	}

	disabled := newTestSession(t, Options{Tools: []tool.CoreTool{tool.NewBash()}, DisableBackgroundTasks: true})
	for _, bg := range backgroundToolNames {
		if hasName(registryNames(disabled), bg) {
			t.Fatalf("background tool %s present with DisableBackgroundTasks", bg)
		}
	}
	if disabled.tasks != nil {
		t.Fatal("background task manager created with DisableBackgroundTasks")
	}

	t.Setenv("AGENT_CORE_DISABLE_BACKGROUND_TASKS", "1")
	envOff := NewSession(Options{Tools: []tool.CoreTool{tool.NewBash()}})
	defer envOff.Close()
	if envOff.tasks != nil || hasName(registryNames(envOff), "TaskOutput") {
		t.Fatal("background tasks present with AGENT_CORE_DISABLE_BACKGROUND_TASKS=1")
	}
}

func TestNewSessionRestrictedBashHasNoAutomaticBackgroundTools(t *testing.T) {
	for _, tc := range []struct {
		name       string
		disallowed []string
		deferred   []string
	}{
		{name: "denied", disallowed: []string{"Bash"}},
		{name: "deny all", disallowed: []string{"*"}},
		{name: "deferred", deferred: []string{"Bash"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestSession(t, Options{Tools: []tool.CoreTool{tool.NewBash()}, DisallowedTools: tc.disallowed, DeferredTools: tc.deferred})
			if s.tasks != nil || hasName(registryNames(s), "Monitor") {
				t.Fatal("session created a background shell for a restricted Bash grant")
			}
		})
	}
}

// NewSession must not append into the caller's Tools backing array.
func TestNewSessionDoesNotAliasCallerTools(t *testing.T) {
	base := make([]tool.CoreTool, 1, 8)
	base[0] = tool.NewBash()
	newTestSession(t, Options{Tools: base, Todos: tool.NewTodoStore()})
	if extra := base[:cap(base)][1]; extra != nil {
		t.Fatalf("NewSession wrote %s into the caller's Tools backing array", extra.Name())
	}
}
