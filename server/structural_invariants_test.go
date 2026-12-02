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

// TestSQLRowsCheckedForErr encodes the Round 59 structural gate: every
// sql.Rows iteration loop (for r.Next() with r.Scan) across backend packages
// must check r.Err() so mid-stream scan/driver truncation cannot silently look
// like EOF.
func TestSQLRowsCheckedForErr(t *testing.T) {
	t.Parallel()
	dirs := []string{".", filepath.Join("..", "db"), filepath.Join("..", "traffic"), filepath.Join("..", "agent"), filepath.Join("..", "report")}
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
				var body *ast.BlockStmt
				switch fn := n.(type) {
				case *ast.FuncDecl:
					body = fn.Body
				case *ast.FuncLit:
					body = fn.Body
				default:
					return true
				}
				if body == nil {
					return true
				}
				rowsVars := map[string]int{}
				hasMethod := func(recv, method string) bool {
					found := false
					ast.Inspect(body, func(inner ast.Node) bool {
						if found {
							return false
						}
						call, ok := inner.(*ast.CallExpr)
						if !ok {
							return true
						}
						sel, ok := call.Fun.(*ast.SelectorExpr)
						if !ok || sel.Sel.Name != method {
							return true
						}
						id, ok := sel.X.(*ast.Ident)
						if ok && id.Name == recv {
							found = true
							return false
						}
						return true
					})
					return found
				}
				ast.Inspect(body, func(inner ast.Node) bool {
					fs, ok := inner.(*ast.ForStmt)
					if !ok || fs.Cond == nil {
						return true
					}
					call, ok := fs.Cond.(*ast.CallExpr)
					if !ok || len(call.Args) != 0 {
						return true
					}
					sel, ok := call.Fun.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "Next" {
						return true
					}
					id, ok := sel.X.(*ast.Ident)
					if ok {
						rowsVars[id.Name] = fset.Position(fs.Pos()).Line
					}
					return true
				})
				for v, line := range rowsVars {
					if hasMethod(v, "Scan") && !hasMethod(v, "Err") {
						t.Errorf("%s:%d iterates %s.Next() with Scan but enclosing function never checks %s.Err()", path, line, v, v)
					}
				}
				return true
			})
		}
	}
}

// TestRemoteMCPLogErrorsQuoted ensures logMCPFailure formats hostile remote
// error strings with %q to prevent CWE-117 log forging via CR/LF bytes.
func TestRemoteMCPLogErrorsQuoted(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("readdir server: %v", err)
	}
	foundFn := false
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
			if !ok || fn.Name.Name != "logMCPFailure" || fn.Body == nil {
				continue
			}
			foundFn = true
			quoted := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				for _, arg := range call.Args {
					lit, ok := arg.(*ast.BasicLit)
					if ok && lit.Kind == token.STRING && strings.Contains(lit.Value, "%q") {
						quoted = true
					}
				}
				return true
			})
			if !quoted {
				t.Errorf("%s: logMCPFailure must quote remote MCP errors with %%q", name)
			}
		}
	}
	if !foundFn {
		t.Fatal("logMCPFailure definition not found in server package")
	}
}

// TestNotifySSRFDelegatesToHTTPSecurity encodes the Round 60 structural gate:
// notify's dial guard and literal-IP validation must delegate to shared
// internal/httpsecurity.CheckDialAddress instead of drifting with a duplicate
// IP allow/block implementation that omits Azure/Alibaba/NAT64 checks or
// bypasses metadata protection when ARTEX_NOTIFY_ALLOW_LOCAL=1 is set.
func TestNotifySSRFDelegatesToHTTPSecurity(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("..", "notify")
	fset := token.NewFileSet()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir notify: %v", err)
	}
	var dialChecks int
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
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "CheckDialAddress" {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "httpsecurity" {
				dialChecks++
			}
			return true
		})
	}
	if dialChecks < 2 {
		t.Fatalf("expected notify dial guard and URL validator to delegate to httpsecurity.CheckDialAddress (>=2 sites), found %d", dialChecks)
	}
}

// TestJWTVerifyEnforcesValidMethods ensures every jwt.Parse / jwt.ParseWithClaims
// call in the server package explicitly restricts signing methods via
// jwt.WithValidMethods so algorithm confusion or HS384/HS512 downgrade is impossible.
func TestJWTVerifyEnforcesValidMethods(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("readdir server: %v", err)
	}
	parsedSites := 0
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
			var hasJWTParse, hasValidMethods bool
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok || id.Name != "jwt" {
					return true
				}
				if sel.Sel.Name == "Parse" || sel.Sel.Name == "ParseWithClaims" {
					hasJWTParse = true
				}
				if sel.Sel.Name == "WithValidMethods" {
					hasValidMethods = true
				}
				return true
			})
			if hasJWTParse {
				parsedSites++
				if !hasValidMethods {
					t.Errorf("%s:%s parses JWT without jwt.WithValidMethods", name, fn.Name.Name)
				}
			}
		}
	}
	if parsedSites == 0 {
		t.Fatal("expected to inspect at least one jwt.Parse/ParseWithClaims caller")
	}
}
