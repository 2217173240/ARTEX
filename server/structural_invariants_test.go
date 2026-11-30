package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAllMCPMutationsEvictPool encodes the invariant caught in Wave 1/Carbon review:
// every non-creation server function that persists or deletes an MCP server record
// must evict any pooled client via defaultMCPPool.evict so changed/disabled configs
// do not leave stale stdio subprocesses or HTTP sessions open.
func TestAllMCPMutationsEvictPool(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("readdir server: %v", err)
	}
	// Creation-only handlers cannot have an existing pooled client to evict.
	allowedCreateOnly := map[string]bool{
		"toolCreateMCP": true,
	}
	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			var mutatesMCP, evictsPool bool
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch sel.Sel.Name {
				case "SaveMCPContext", "SaveMCP", "DeleteMCPContext", "DeleteMCP":
					mutatesMCP = true
				case "evict":
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "defaultMCPPool" {
						evictsPool = true
					}
				}
				return true
			})
			if !mutatesMCP {
				continue
			}
			checked++
			if allowedCreateOnly[fn.Name.Name] {
				continue
			}
			if !evictsPool {
				t.Errorf("%s:%s mutates MCP config without calling defaultMCPPool.evict", name, fn.Name.Name)
			}
		}
	}
	if checked == 0 {
		t.Fatal("expected to inspect at least one MCP mutation caller")
	}
}

// TestNoHardcodedDisabledThinkingInCompletions encodes the invariant from Wave 0/Wave 1:
// auxiliary LLM callers (judge, summarizer, sidequestion) must inherit the profile's
// thinking mode rather than hardcoding Thinking: "disabled", which triggers HTTP 400
// on models that forbid disabling thinking.
func TestNoHardcodedDisabledThinkingInCompletions(t *testing.T) {
	t.Parallel()
	dirs := []string{
		".",
		filepath.Join("..", "sidequestion"),
		filepath.Join("..", "third_party", "norma", "compaction"),
	}
	fset := token.NewFileSet()
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir %s: %v", dir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			path := filepath.Join(dir, name)
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			ast.Inspect(file, func(n ast.Node) bool {
				kv, ok := n.(*ast.KeyValueExpr)
				if !ok {
					return true
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok || key.Name != "Thinking" {
					return true
				}
				lit, ok := kv.Value.(*ast.BasicLit)
				if ok && lit.Kind == token.STRING && lit.Value == `"disabled"` {
					pos := fset.Position(kv.Pos())
					t.Errorf("%s:%d hardcodes Thinking: \"disabled\" on CompletionRequest; inherit profile thinking mode instead", path, pos.Line)
				}
				return true
			})
		}
	}
}
