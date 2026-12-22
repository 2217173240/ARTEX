package server

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every non-creation server function that persists or deletes an MCP server record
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

// Auxiliary LLM callers (judge, summarizer, sidequestion) must inherit the profile's
// thinking mode rather than hardcoding Thinking: "disabled", which triggers HTTP 400
// on models that forbid disabling thinking.
func TestNoHardcodedDisabledThinkingInCompletions(t *testing.T) {
	t.Parallel()
	dirs := []string{
		".",
		filepath.Join("..", "agent"),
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

// Every sql.Rows iteration loop (for r.Next() with r.Scan) across all root-module
// backend Go packages (including evidence, db, server, traffic, agent, report,
// etc.) must check r.Err() so mid-stream scan/driver truncation cannot silently
// look like EOF.
func TestSQLRowsCheckedForErr(t *testing.T) {
	t.Parallel()
	rootDir := ".."
	rootEntries, err := os.ReadDir(rootDir)
	if err != nil {
		t.Fatalf("readdir repo root: %v", err)
	}
	skipDirs := map[string]bool{
		".git": true, ".github": true, "docs": true, "packaging": true,
		"screenshots": true, "scripts": true, "skills": true,
		"third_party": true, "web": true,
	}
	var dirs []string
	for _, e := range rootEntries {
		if !e.IsDir() || skipDirs[e.Name()] || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if e.Name() == "server" {
			dirs = append(dirs, ".")
		} else {
			dirs = append(dirs, filepath.Join(rootDir, e.Name()))
		}
	}
	fset := token.NewFileSet()
	checkedDirs := 0
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir %s: %v", dir, err)
		}
		hasGo := false
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			hasGo = true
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
		if hasGo {
			checkedDirs++
		}
	}
	if checkedDirs < 6 {
		t.Fatalf("expected dynamic Go package discovery to scan >=6 packages, scanned %d", checkedDirs)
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

// Every JSON request-body decoder in server/ must bound r.Body with http.MaxBytesReader
// (directly or via the bounded decode(w, r, v) helper), preventing unbounded
// memory allocation on malformed or oversized payloads.
func TestServerJSONDecodeBoundsBody(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("readdir server: %v", err)
	}
	foundDecodeHelper := false
	isBodyExpr := func(expr ast.Expr) bool {
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Body" {
			return false
		}
		if id, ok := sel.X.(*ast.Ident); ok && id.Name == "r" {
			return true
		}
		if inner, ok := sel.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "r" {
			return true
		}
		return false
	}
	isMaxBytesCall := func(call *ast.CallExpr) bool {
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "MaxBytesReader" {
			return false
		}
		id, ok := sel.X.(*ast.Ident)
		return ok && id.Name == "http"
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		fileHasNewAuthBodyMaxBytes := false
		if name == "auth_body.go" {
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil || fn.Name.Name != "newAuthBody" {
					continue
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if call, ok := n.(*ast.CallExpr); ok && isMaxBytesCall(call) {
						fileHasNewAuthBodyMaxBytes = true
					}
					return true
				})
			}
			if !fileHasNewAuthBodyMaxBytes {
				t.Errorf("auth_body.go: newAuthBody must bound r.Body with http.MaxBytesReader")
			}
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if fn.Recv == nil && fn.Name.Name == "decode" {
				foundDecodeHelper = true
				hasMax := false
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if call, ok := n.(*ast.CallExpr); ok && isMaxBytesCall(call) {
						hasMax = true
					}
					return true
				})
				if !hasMax {
					t.Errorf("%s: decode helper must bound r.Body with http.MaxBytesReader", name)
				}
				continue
			}
			var hasMaxBytes bool
			if name == "auth_body.go" && fn.Recv != nil && fn.Name.Name == "decode" && fileHasNewAuthBodyMaxBytes {
				hasMaxBytes = true
			}
			var unboundedLines []int
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if isMaxBytesCall(call) {
					hasMaxBytes = true
					return true
				}
				if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "newAuthBody" {
					hasMaxBytes = true
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "json" && sel.Sel.Name == "NewDecoder" && len(call.Args) == 1 {
					arg := call.Args[0]
					if isBodyExpr(arg) {
						unboundedLines = append(unboundedLines, fset.Position(call.Pos()).Line)
					} else if innerCall, ok := arg.(*ast.CallExpr); ok {
						if innerSel, ok := innerCall.Fun.(*ast.SelectorExpr); ok {
							if innerID, ok := innerSel.X.(*ast.Ident); ok && innerID.Name == "io" && innerSel.Sel.Name == "LimitReader" {
								unboundedLines = append(unboundedLines, fset.Position(call.Pos()).Line)
							}
						}
					}
				}
				return true
			})
			if len(unboundedLines) > 0 && !hasMaxBytes {
				for _, line := range unboundedLines {
					t.Errorf("%s:%d calls json.NewDecoder on r.Body without http.MaxBytesReader", name, line)
				}
			}
		}
	}
	if !foundDecodeHelper {
		t.Fatal("decode helper not found in server package")
	}
}

func TestDecodeBoundsOversizedJSONBody(t *testing.T) {
	t.Parallel()
	oversized := strings.NewReader(`{"name":"` + strings.Repeat("a", defaultMaxJSONBodyBytes+1024) + `"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/test", oversized)
	rec := httptest.NewRecorder()
	var dst struct {
		Name string `json:"name"`
	}
	err := decode(rec, req, &dst)
	var maxErr *http.MaxBytesError
	if !errors.As(err, &maxErr) {
		t.Fatalf("expected *http.MaxBytesError for oversized JSON body, got %v", err)
	}
	if maxErr.Limit != defaultMaxJSONBodyBytes {
		t.Fatalf("MaxBytesError.Limit = %d, want %d", maxErr.Limit, defaultMaxJSONBodyBytes)
	}
}

// Every production caller in server/ that constructs an LLM provider via
// NewProvider or NewProviderWithRequestLimiter must pass a config produced by
// guardModelConfig so runtime completions and profile validation inherit dial-time
// SSRF controls.
func TestLLMRuntimePathsUseSafeTransport(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("readdir server: %v", err)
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
			var buildsProvider, guardsConfig bool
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
				case "NewProvider", "NewProviderWithRequestLimiter":
					buildsProvider = true
				case "guardModelConfig":
					guardsConfig = true
				}
				return true
			})
			if buildsProvider {
				checked++
				if !guardsConfig {
					t.Errorf("%s:%s builds an LLM provider without guardModelConfig", name, fn.Name.Name)
				}
			}
		}
	}
	if checked < 3 {
		t.Fatalf("expected >=3 server functions building LLM providers, checked %d", checked)
	}
}

// db/asset_dsl.go must
// decode UTF-8 runes rather than casting single bytes into unicode.IsSpace,
// which corrupts multi-byte CJK/UTF-8 tokens whose trailing byte equals 0x85/0xA0.
func TestAssetDSLUsesUTF8RuneDecoding(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	path := filepath.Join("..", "db", "asset_dsl.go")
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	usesDecodeRune := false
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		if pkg.Name == "utf8" && sel.Sel.Name == "DecodeRuneInString" {
			usesDecodeRune = true
		}
		if pkg.Name == "unicode" && sel.Sel.Name == "IsSpace" && len(call.Args) == 1 {
			if conv, ok := call.Args[0].(*ast.CallExpr); ok {
				if id, ok := conv.Fun.(*ast.Ident); ok && id.Name == "rune" {
					pos := fset.Position(call.Pos())
					t.Errorf("%s:%d calls unicode.IsSpace(rune(...)) on a raw byte; decode runes with utf8.DecodeRuneInString", pos.Filename, pos.Line)
				}
			}
		}
		return true
	})
	if !usesDecodeRune {
		t.Fatalf("expected %s to use utf8.DecodeRuneInString", path)
	}
}

// Custom HTTP tools
// and WebSearch settings/probe paths must validate explicit proxy URLs upfront
// via traffic.ValidateProxyURL rather than allowing broken URLs to fail late or
// silently fall back to direct egress.
func TestProxySaveAndTestPathsValidateURL(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("readdir server: %v", err)
	}
	required := map[string]bool{
		"validateHTTPToolExec": false,
		"SetWebSearch":         false,
		"testWebSearch":        false,
	}
	for _, ent := range entries {
		name := ent.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if _, tracked := required[fn.Name.Name]; !tracked {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := sel.X.(*ast.Ident)
				if ok && pkg.Name == "traffic" && sel.Sel.Name == "ValidateProxyURL" {
					required[fn.Name.Name] = true
				}
				return true
			})
		}
	}
	for fnName, ok := range required {
		if !ok {
			t.Errorf("server function %s must validate proxy URLs via traffic.ValidateProxyURL", fnName)
		}
	}
}

// execPython runs inside
// an agent-writable workspace and must enforce PYTHONSAFEPATH=1 plus -P safe-path
// probing so workspace/.tools modules cannot shadow Python stdlib imports.
func TestExecPythonSetsSafePath(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "customtool.go", nil, 0)
	if err != nil {
		t.Fatalf("parse customtool.go: %v", err)
	}
	foundFn := false
	hasSafeEnv := false
	hasFlagProbe := false
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "execPython" || fn.Body == nil {
			continue
		}
		foundFn = true
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && lit.Value == `"PYTHONSAFEPATH=1"` {
				hasSafeEnv = true
			}
			if call, ok := n.(*ast.CallExpr); ok {
				if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "pythonSupportsSafePathFlag" {
					hasFlagProbe = true
				}
			}
			return true
		})
	}
	if !foundFn {
		t.Fatal("execPython not found in server/customtool.go")
	}
	if !hasSafeEnv || !hasFlagProbe {
		t.Fatalf("execPython must enforce PYTHONSAFEPATH=1 (got %v) and pythonSupportsSafePathFlag (got %v)", hasSafeEnv, hasFlagProbe)
	}
}

// On Windows, pythonCombinedOutput must resolve the script from the last
// argument (preserving leading flags like -P) and must not unconditionally
// overwrite sys.path[0] when Python safe_path is active.
func TestWindowsPythonBootstrapPreservesSafePath(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("customtool_process_windows.go")
	if err != nil {
		t.Fatalf("read customtool_process_windows.go: %v", err)
	}
	src := string(raw)
	if strings.Contains(src, "c.Args[1])") {
		t.Errorf("customtool_process_windows.go must read script path from c.Args[len(c.Args)-1], not c.Args[1]")
	}
	if !strings.Contains(src, "c.Args[len(c.Args)-1]") {
		t.Errorf("customtool_process_windows.go must extract script path from c.Args[len(c.Args)-1]")
	}
	if !strings.Contains(src, "safe_path") {
		t.Errorf("customtool_process_windows.go pythonJobBootstrap must guard sys.path[0] assignment on safe_path")
	}
}

// db/assets.go IP upserts must canonicalize req.IP via canonicalAssetIP before
// writing text/cidr columns, and db/task_scope.go AddAgentScope must store
// ipnet.String() instead of unnormalized CIDR input with host bits or v4-mapped IPv6.
func TestAssetAndScopeStoreCanonicalNetworks(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	assetsFile, err := parser.ParseFile(fset, filepath.Join("..", "db", "assets.go"), nil, 0)
	if err != nil {
		t.Fatalf("parse db/assets.go: %v", err)
	}
	wantUpserts := map[string]bool{
		"UpsertIP":           false,
		"UpsertHTTPService":  false,
		"UpsertOtherService": false,
		"UpsertEndpoint":     false,
	}
	for _, decl := range assetsFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if _, tracked := wantUpserts[fn.Name.Name]; !tracked {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "canonicalAssetIP" {
				wantUpserts[fn.Name.Name] = true
			}
			return true
		})
	}
	for fnName, ok := range wantUpserts {
		if !ok {
			t.Errorf("db/assets.go:%s must canonicalize req.IP via canonicalAssetIP", fnName)
		}
	}

	scopeFile, err := parser.ParseFile(fset, filepath.Join("..", "db", "task_scope.go"), nil, 0)
	if err != nil {
		t.Fatalf("parse db/task_scope.go: %v", err)
	}
	foundScope := false
	usesCanonicalNet := false
	for _, decl := range scopeFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "AddAgentScope" || fn.Body == nil {
			continue
		}
		foundScope = true
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
				return true
			}
			lhs, ok := as.Lhs[0].(*ast.SelectorExpr)
			if !ok || lhs.Sel.Name != "Net" {
				return true
			}
			call, ok := as.Rhs[0].(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "String" {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "ipnet" {
					usesCanonicalNet = true
				}
			}
			return true
		})
	}
	if !foundScope || !usesCanonicalNet {
		t.Fatalf("db/task_scope.go:AddAgentScope must store ts.Net = ipnet.String() (found=%v canonical=%v)", foundScope, usesCanonicalNet)
	}
}

// Item and title renderers in notify/ must go through withSeverity / withSeverityEscaped
// (or explicit empty check in htmlItem) so empty severities drop separators and
// free-text severities are escaped in Markdown channels.
func TestNotifyRenderersUseWithSeverityHelper(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	for _, rel := range []string{"markdown.go", "feishu.go", "telegram.go"} {
		path := filepath.Join("..", "notify", rel)
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if fn.Name.Name == "markdownBatchIntro" {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "SeverityLabel" {
					pos := fset.Position(call.Pos())
					t.Errorf("%s:%d (%s) calls SeverityLabel directly; use withSeverity / withSeverityEscaped", path, pos.Line, fn.Name.Name)
				}
				return true
			})
		}
	}
}

// traffic_get must clip via clipRaw rather than raw clip so spilled @blob sha256
// pointers survive preview truncation.
func TestTrafficGetPreservesSpilledBlobPointer(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	path := filepath.Join("..", "traffic", "traffic.go")
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	clipRawCalls := 0
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Tools" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			id, ok := call.Fun.(*ast.Ident)
			if !ok {
				return true
			}
			switch id.Name {
			case "clip":
				pos := fset.Position(call.Pos())
				t.Errorf("%s:%d calls raw clip() inside Tools(); use clipRaw() to preserve @blob pointers", path, pos.Line)
			case "clipRaw":
				clipRawCalls++
			}
			return true
		})
	}
	if clipRawCalls < 2 {
		t.Fatalf("expected traffic_get in %s to call clipRaw() for both request and response, got %d", path, clipRawCalls)
	}
}

// chatUpload must pass the resolved canonical t.ID (never the raw "active" alias)
// to beginTaskOperation / decInflight so delete barriers and inflight counters align.
func TestChatUploadUsesResolvedTaskID(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "chatupload.go", nil, 0)
	if err != nil {
		t.Fatalf("parse chatupload.go: %v", err)
	}
	found := false
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "chatUpload" || fn.Body == nil {
			continue
		}
		found = true
		var resolvedVar string
		hasResolve := false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			assign, ok := n.(*ast.AssignStmt)
			if ok && len(assign.Lhs) == 1 && len(assign.Rhs) == 1 {
				if call, ok := assign.Rhs[0].(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "ResolveTask" {
						if id, ok := assign.Lhs[0].(*ast.Ident); ok {
							resolvedVar = id.Name
							hasResolve = true
						}
					}
				}
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "beginTaskOperation" && sel.Sel.Name != "decInflight") {
				return true
			}
			if len(call.Args) != 1 {
				t.Errorf("chatupload.go:%d %s unexpected arg count", fset.Position(call.Pos()).Line, sel.Sel.Name)
				return true
			}
			argSel, ok := call.Args[0].(*ast.SelectorExpr)
			if !ok || argSel.Sel.Name != "ID" {
				t.Errorf("chatupload.go:%d %s must pass <resolved>.ID, not raw query alias", fset.Position(call.Pos()).Line, sel.Sel.Name)
				return true
			}
			if id, ok := argSel.X.(*ast.Ident); ok && resolvedVar != "" && id.Name != resolvedVar {
				t.Errorf("chatupload.go:%d %s passes %s.ID instead of %s.ID", fset.Position(call.Pos()).Line, sel.Sel.Name, id.Name, resolvedVar)
			}
			return true
		})
		if !hasResolve {
			t.Fatal("chatUpload must bind ResolveTask result to check canonical ID")
		}
	}
	if !found {
		t.Fatal("chatUpload not found in chatupload.go")
	}
}

// All scheduler trigger paths must dispatch via fireEvent so
// TouchTriggerFire updates last_fire for event triggers as well as intervals.
func TestSchedulerCallsStartTriggeredRunOnlyViaFireEvent(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "scheduler.go", nil, 0)
	if err != nil {
		t.Fatalf("parse scheduler.go: %v", err)
	}
	foundFireEvent := false
	hasTouch := false
	hasDispatch := false
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if fn.Name.Name == "fireEvent" {
			foundFireEvent = true
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					switch sel.Sel.Name {
					case "TouchTriggerFire":
						hasTouch = true
					case "StartTriggeredRun":
						hasDispatch = true
					}
				}
				return true
			})
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "StartTriggeredRun" {
				t.Errorf("scheduler.go:%d (%s) calls StartTriggeredRun directly; route through fireEvent so TouchTriggerFire runs", fset.Position(call.Pos()).Line, fn.Name.Name)
			}
			return true
		})
	}
	if !foundFireEvent || !hasTouch || !hasDispatch {
		t.Fatalf("fireEvent invariant incomplete: found=%v touch=%v dispatch=%v", foundFireEvent, hasTouch, hasDispatch)
	}
}

// download() must check
// ctx.Err() after io.Copy before checking a.Size completeness so a clean EOF
// delivered concurrently with cancellation surfaces ctx.Err().
func TestSelfupdateDownloadChecksContextAfterCopy(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	path := filepath.Join("..", "selfupdate", "stage.go")
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "download" || fn.Body == nil {
			continue
		}
		var copyLine, ctxAfterCopyLine, incompleteLine int
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "io" && sel.Sel.Name == "Copy" {
						copyLine = fset.Position(call.Pos()).Line
					}
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "ctx" && sel.Sel.Name == "Err" {
						line := fset.Position(call.Pos()).Line
						if copyLine > 0 && line > copyLine && ctxAfterCopyLine == 0 {
							ctxAfterCopyLine = line
						}
					}
				}
			}
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && strings.Contains(lit.Value, "下载不完整") {
				incompleteLine = fset.Position(lit.Pos()).Line
			}
			return true
		})
		if copyLine == 0 || ctxAfterCopyLine == 0 || incompleteLine == 0 || ctxAfterCopyLine >= incompleteLine {
			t.Fatalf("selfupdate/stage.go download must check ctx.Err() after io.Copy (%d) and before incomplete check (%d), got %d", copyLine, incompleteLine, ctxAfterCopyLine)
		}
		return
	}
	t.Fatal("download not found in selfupdate/stage.go")
}

// ownedBackendDirs returns the production Go backend package directories
// guarded by package-wide Level-2 AST invariants.
func ownedBackendDirs() []string {
	return []string{
		filepath.Join("..", "internal", "httpsecurity"),
		filepath.Join("..", "internal", "processenv"),
		filepath.Join("..", "db"),
		".",
		filepath.Join("..", "enrich"),
		filepath.Join("..", "notify"),
		filepath.Join("..", "selfupdate"),
		filepath.Join("..", "traffic"),
		filepath.Join("..", "guard"),
		filepath.Join("..", "intercept"),
		filepath.Join("..", "report"),
		filepath.Join("..", "mcphttp"),
		filepath.Join("..", "evidence"),
		filepath.Join("..", "config"),
		filepath.Join("..", "cmd", "artex"),
	}
}

func walkProdGoFiles(t *testing.T, dirs []string, fn func(fset *token.FileSet, path string, file *ast.File)) int {
	t.Helper()
	fset := token.NewFileSet()
	count := 0
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".") && path != "." {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			count++
			fn(fset, path, file)
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	return count
}

// TestNoRawSQLOutsideStorage is a Level-2 package-wide AST guard forbidding raw
// database/sql handle calls (.Query/.QueryRow/.Exec/.Begin/.Prepare and *Context
// variants) and pg_advisory_* literals inside server/ and agent/ production
// files. All SQL and advisory locks must live inside db/ behind typed store
// methods and db/locks.go.
func TestNoRawSQLOutsideStorage(t *testing.T) {
	t.Parallel()
	sqlMethods := map[string]bool{
		"Query":           true,
		"QueryContext":    true,
		"QueryRow":        true,
		"QueryRowContext": true,
		"Exec":            true,
		"ExecContext":     true,
		"Begin":           true,
		"BeginTx":         true,
		"Prepare":         true,
		"PrepareContext":  true,
	}
	files := walkProdGoFiles(t, []string{".", filepath.Join("..", "agent")}, func(fset *token.FileSet, path string, file *ast.File) {
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				sel, ok := node.Fun.(*ast.SelectorExpr)
				if !ok || !sqlMethods[sel.Sel.Name] {
					return true
				}
				// Ignore net/url.URL.Query() (zero-arg URL query parser).
				if sel.Sel.Name == "Query" && len(node.Args) == 0 {
					if xSel, ok := sel.X.(*ast.SelectorExpr); ok && xSel.Sel.Name == "URL" {
						return true
					}
				}
				pos := fset.Position(node.Pos())
				t.Errorf("%s:%d calls raw SQL method .%s() outside db/; move query into db/", path, pos.Line, sel.Sel.Name)
			case *ast.BasicLit:
				if node.Kind == token.STRING && strings.Contains(node.Value, "pg_advisory_") {
					pos := fset.Position(node.Pos())
					t.Errorf("%s:%d embeds pg_advisory_ literal outside db/; register advisory locks in db/locks.go", path, pos.Line)
				}
			}
			return true
		})
	})
	if files < 25 {
		t.Fatalf("expected to inspect >=25 production files across server/ and agent/, got %d", files)
	}
}

// TestAllOutboundHTTPUsesSafeTransport is a Level-2 package-wide AST guard
// across owned backend packages forbidding direct &http.Client{} /
// &http.Transport{} composite literals and direct http.DefaultClient /
// http.DefaultTransport / http.Get / http.Post / http.Head usage outside
// internal/httpsecurity/ssrf.go.
func TestAllOutboundHTTPUsesSafeTransport(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		filepath.Clean(filepath.Join("..", "internal", "httpsecurity", "ssrf.go")): true,
	}
	forbiddenTopLevel := map[string]bool{
		"DefaultClient":    true,
		"DefaultTransport": true,
		"Get":              true,
		"Post":             true,
		"PostForm":         true,
		"Head":             true,
	}
	files := walkProdGoFiles(t, ownedBackendDirs(), func(fset *token.FileSet, path string, file *ast.File) {
		if allowed[filepath.Clean(path)] {
			return
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CompositeLit:
				sel, ok := node.Type.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := sel.X.(*ast.Ident)
				if ok && pkg.Name == "http" && (sel.Sel.Name == "Client" || sel.Sel.Name == "Transport") {
					pos := fset.Position(node.Pos())
					t.Errorf("%s:%d constructs raw http.%s{}; route through internal/httpsecurity.NewSafeTransportWithPolicy / NewSafeClient", path, pos.Line, sel.Sel.Name)
				}
			case *ast.SelectorExpr:
				pkg, ok := node.X.(*ast.Ident)
				if ok && pkg.Name == "http" && forbiddenTopLevel[node.Sel.Name] {
					pos := fset.Position(node.Pos())
					t.Errorf("%s:%d references http.%s directly; route through internal/httpsecurity", path, pos.Line, node.Sel.Name)
				}
			}
			return true
		})
	})
	if files < 50 {
		t.Fatalf("expected to inspect >=50 owned backend Go files, got %d", files)
	}
}

// TestAllHTTPBodyReadsBounded strengthens request/response body bounding across
// server/, selfupdate/, notify/, and enrich/:
//  1. Every json.NewDecoder(r.Body) or io.ReadAll(r.Body) inside server/ must be
//     dominated by http.MaxBytesReader in the same sequential block/enclosing
//     branch (or wrapped directly in http.MaxBytesReader), checking nested
//     closures and per-branch control flow so one bounded branch cannot mask an
//     unbounded sibling branch.
//  2. Every json.NewDecoder(resp.Body) or io.ReadAll(resp.Body) across server/,
//     selfupdate/, notify/, and enrich/ must wrap resp.Body in io.LimitReader.
func TestAllHTTPBodyReadsBounded(t *testing.T) {
	t.Parallel()
	isReqBody := func(expr ast.Expr) bool {
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Body" {
			return false
		}
		if id, ok := sel.X.(*ast.Ident); ok && id.Name == "r" {
			return true
		}
		if inner, ok := sel.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "r" {
			return true
		}
		return false
	}
	isRespBody := func(expr ast.Expr) bool {
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Body" {
			return false
		}
		id, ok := sel.X.(*ast.Ident)
		return ok && id.Name == "resp"
	}
	isMaxBytesCall := func(expr ast.Expr) bool {
		call, ok := expr.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "MaxBytesReader" {
			return false
		}
		id, ok := sel.X.(*ast.Ident)
		return ok && id.Name == "http"
	}
	stmtBoundsReqBody := func(stmt ast.Stmt) bool {
		// Detect `r.Body = http.MaxBytesReader(...)` or `newAuthBody(w, r)`.
		assign, ok := stmt.(*ast.AssignStmt)
		if !ok {
			return false
		}
		for _, rhs := range assign.Rhs {
			if isMaxBytesCall(rhs) {
				return true
			}
			if call, ok := rhs.(*ast.CallExpr); ok {
				if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "newAuthBody" {
					return true
				}
			}
		}
		return false
	}

	var checkBlock func(fset *token.FileSet, path string, stmts []ast.Stmt, bounded bool)
	var checkExpr func(fset *token.FileSet, path string, expr ast.Expr, bounded bool)
	checkExpr = func(fset *token.FileSet, path string, expr ast.Expr, bounded bool) {
		if expr == nil {
			return
		}
		ast.Inspect(expr, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.FuncLit:
				// Nested closure inherits domination from enclosing point where it is defined.
				if node.Body != nil {
					checkBlock(fset, path, node.Body.List, bounded)
				}
				return false
			case *ast.CallExpr:
				sel, ok := node.Fun.(*ast.SelectorExpr)
				if !ok || len(node.Args) != 1 {
					return true
				}
				pkg, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				isDecoder := pkg.Name == "json" && sel.Sel.Name == "NewDecoder"
				isReadAll := pkg.Name == "io" && sel.Sel.Name == "ReadAll"
				if !isDecoder && !isReadAll {
					return true
				}
				arg := node.Args[0]
				if isReqBody(arg) && !bounded {
					pos := fset.Position(node.Pos())
					t.Errorf("%s:%d calls %s.%s(r.Body) without a dominating http.MaxBytesReader on this control-flow path", path, pos.Line, pkg.Name, sel.Sel.Name)
				}
				if isRespBody(arg) {
					pos := fset.Position(node.Pos())
					t.Errorf("%s:%d calls %s.%s(resp.Body) without io.LimitReader", path, pos.Line, pkg.Name, sel.Sel.Name)
				}
			}
			return true
		})
	}
	checkStmt := func(fset *token.FileSet, path string, s ast.Stmt, bounded bool) bool {
		switch st := s.(type) {
		case *ast.AssignStmt:
			for _, rhs := range st.Rhs {
				checkExpr(fset, path, rhs, bounded)
			}
			if stmtBoundsReqBody(st) {
				return true
			}
		case *ast.ExprStmt:
			checkExpr(fset, path, st.X, bounded)
		case *ast.ReturnStmt:
			for _, res := range st.Results {
				checkExpr(fset, path, res, bounded)
			}
		case *ast.GoStmt:
			checkExpr(fset, path, st.Call, bounded)
		case *ast.DeferStmt:
			checkExpr(fset, path, st.Call, bounded)
		case *ast.IfStmt:
			if st.Init != nil {
				if stmtBoundsReqBody(st.Init) {
					bounded = true
				} else {
					checkExpr(fset, path, nil, bounded)
				}
			}
			if initAssign, ok := st.Init.(*ast.AssignStmt); ok {
				for _, rhs := range initAssign.Rhs {
					checkExpr(fset, path, rhs, bounded)
				}
			}
			checkExpr(fset, path, st.Cond, bounded)
			if st.Body != nil {
				checkBlock(fset, path, st.Body.List, bounded)
			}
			if st.Else != nil {
				switch el := st.Else.(type) {
				case *ast.BlockStmt:
					checkBlock(fset, path, el.List, bounded)
				case *ast.IfStmt:
					checkBlock(fset, path, []ast.Stmt{el}, bounded)
				}
			}
		case *ast.BlockStmt:
			checkBlock(fset, path, st.List, bounded)
		case *ast.SwitchStmt:
			checkExpr(fset, path, st.Tag, bounded)
			if st.Body != nil {
				for _, cc := range st.Body.List {
					if clause, ok := cc.(*ast.CaseClause); ok {
						checkBlock(fset, path, clause.Body, bounded)
					}
				}
			}
		case *ast.TypeSwitchStmt:
			if st.Body != nil {
				for _, cc := range st.Body.List {
					if clause, ok := cc.(*ast.CaseClause); ok {
						checkBlock(fset, path, clause.Body, bounded)
					}
				}
			}
		case *ast.SelectStmt:
			if st.Body != nil {
				for _, cc := range st.Body.List {
					if clause, ok := cc.(*ast.CommClause); ok {
						checkBlock(fset, path, clause.Body, bounded)
					}
				}
			}
		case *ast.ForStmt:
			checkExpr(fset, path, st.Cond, bounded)
			if st.Body != nil {
				checkBlock(fset, path, st.Body.List, bounded)
			}
		case *ast.RangeStmt:
			checkExpr(fset, path, st.X, bounded)
			if st.Body != nil {
				checkBlock(fset, path, st.Body.List, bounded)
			}
		}
		return bounded
	}
	checkBlock = func(fset *token.FileSet, path string, stmts []ast.Stmt, bounded bool) {
		cur := bounded
		for _, s := range stmts {
			cur = checkStmt(fset, path, s, cur)
		}
	}

	dirs := []string{
		".",
		filepath.Join("..", "selfupdate"),
		filepath.Join("..", "notify"),
		filepath.Join("..", "enrich"),
		filepath.Join("..", "mcphttp"),
	}
	files := walkProdGoFiles(t, dirs, func(fset *token.FileSet, path string, file *ast.File) {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			// authBody.decode relies on newAuthBody having wrapped r.Body upfront.
			preBounded := filepath.Base(path) == "auth_body.go" && fn.Recv != nil && fn.Name.Name == "decode"
			checkBlock(fset, path, fn.Body.List, preBounded)
		}
	})
	if files < 15 {
		t.Fatalf("expected to inspect >=15 HTTP handler/client files, got %d", files)
	}
}

// TestNoInFunctionRegexpMustCompile is a Level-2 package-wide AST guard banning
// regexp.MustCompile inside FuncDecl or FuncLit bodies across all owned backend
// production packages. Compile constant regexes at package level instead.
func TestNoInFunctionRegexpMustCompile(t *testing.T) {
	t.Parallel()
	files := walkProdGoFiles(t, ownedBackendDirs(), func(fset *token.FileSet, path string, file *ast.File) {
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
			ast.Inspect(body, func(inner ast.Node) bool {
				call, ok := inner.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "MustCompile" {
					return true
				}
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "regexp" {
					pos := fset.Position(call.Pos())
					t.Errorf("%s:%d calls regexp.MustCompile inside a function; hoist to a package-level var", path, pos.Line)
				}
				return true
			})
			return false
		})
	})
	if files < 50 {
		t.Fatalf("expected to inspect >=50 owned backend Go files, got %d", files)
	}
}

// TestNoBareServerCtxReads is a Level-2 package-wide AST guard in server/
// banning direct s.ctx reads outside lifecycleCtx(), New(), and Close() so
// nil-ctx Server literals in tests or partially initialized instances never panic.
func TestNoBareServerCtxReads(t *testing.T) {
	t.Parallel()
	allowedFuncs := map[string]bool{
		"New":          true,
		"Close":        true,
		"lifecycleCtx": true,
	}
	foundHelper := false
	files := walkProdGoFiles(t, []string{"."}, func(fset *token.FileSet, path string, file *ast.File) {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if fn.Name.Name == "lifecycleCtx" {
				foundHelper = true
			}
			if allowedFuncs[fn.Name.Name] {
				continue
			}
			// Determine the *Server receiver variable name (if this is a Server method).
			recvName := "s"
			if fn.Recv != nil && len(fn.Recv.List) > 0 && len(fn.Recv.List[0].Names) > 0 {
				if star, ok := fn.Recv.List[0].Type.(*ast.StarExpr); ok {
					if id, ok := star.X.(*ast.Ident); ok && id.Name == "Server" {
						recvName = fn.Recv.List[0].Names[0].Name
					} else {
						continue
					}
				} else {
					continue
				}
			} else {
				continue
			}
			// Track LHS targets of `s.ctx = ...` inside initSideQuestions so only
			// the write target is allowed while reads must go through lifecycleCtx().
			allowedWriteLHS := map[*ast.SelectorExpr]bool{}
			if fn.Name.Name == "initSideQuestions" {
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if as, ok := n.(*ast.AssignStmt); ok {
						for _, lhs := range as.Lhs {
							if sel, ok := lhs.(*ast.SelectorExpr); ok {
								if id, ok := sel.X.(*ast.Ident); ok && id.Name == recvName && sel.Sel.Name == "ctx" {
									allowedWriteLHS[sel] = true
								}
							}
						}
					}
					return true
				})
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "ctx" {
					return true
				}
				id, ok := sel.X.(*ast.Ident)
				if !ok || id.Name != recvName {
					return true
				}
				if allowedWriteLHS[sel] {
					return true
				}
				pos := fset.Position(sel.Pos())
				t.Errorf("%s:%d (%s) reads bare %s.ctx; use %s.lifecycleCtx()", path, pos.Line, fn.Name.Name, recvName, recvName)
				return true
			})
		}
	})
	if !foundHelper {
		t.Fatal("lifecycleCtx helper not found on *Server")
	}
	if files < 10 {
		t.Fatalf("expected to inspect >=10 server production files, got %d", files)
	}
}

// TestAllResolveTaskCallersUseCanonicalID generalizes TestChatUploadUsesResolvedTaskID
// across all production files in server/: any function that resolves a task alias
// via ResolveTask(rawIdent) must pass the resolved task's canonical .ID (never the
// raw alias variable) to task-keyed engine/manager lifecycle operations.
func TestAllResolveTaskCallersUseCanonicalID(t *testing.T) {
	t.Parallel()
	taskKeyedOps := map[string]bool{
		"beginTaskOperation": true,
		"decInflight":        true,
		"IsDeleting":         true,
		"IsPaused":           true,
		"Pause":              true,
		"Resume":             true,
		"Stop":               true,
		"SetActive":          true,
		"beginTaskDelete":    true,
		"abortTaskDelete":    true,
		"cancelTaskChat":     true,
		"waitTaskQuiescent":  true,
	}
	resolvedCallers := 0
	walkProdGoFiles(t, []string{"."}, func(fset *token.FileSet, path string, file *ast.File) {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			// Collect raw identifier arguments passed to ResolveTask(arg).
			rawAliases := map[string]bool{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 1 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "ResolveTask" {
					return true
				}
				resolvedCallers++
				if id, ok := call.Args[0].(*ast.Ident); ok {
					rawAliases[id.Name] = true
				}
				return true
			})
			if len(rawAliases) == 0 {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || !taskKeyedOps[sel.Sel.Name] {
					return true
				}
				for _, arg := range call.Args {
					if id, ok := arg.(*ast.Ident); ok && rawAliases[id.Name] {
						pos := fset.Position(call.Pos())
						t.Errorf("%s:%d (%s) passes raw alias %q to %s after ResolveTask; pass <resolved>.ID instead", path, pos.Line, fn.Name.Name, id.Name, sel.Sel.Name)
					}
				}
				return true
			})
		}
	})
	if resolvedCallers < 10 {
		t.Fatalf("expected to inspect >=10 ResolveTask call sites in server/, got %d", resolvedCallers)
	}
}

// TestStreamActivityFlushesBeforeDBReplay enforces that streamActivity flushes
// an initial SSE frame before any DB query or replay call so clients never sit
// in "reconnecting" while backlog queries execute.
func TestStreamActivityFlushesBeforeDBReplay(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "server.go", nil, 0)
	if err != nil {
		t.Fatalf("parse server.go: %v", err)
	}
	var found bool
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "streamActivity" || fn.Body == nil {
			continue
		}
		found = true
		var firstFlushPos, firstReplayPos token.Pos
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if sel.Sel.Name == "Flush" && !firstFlushPos.IsValid() {
				firstFlushPos = call.Pos()
			}
			if (sel.Sel.Name == "ReplayActivity" || sel.Sel.Name == "ListActivity") && !firstReplayPos.IsValid() {
				firstReplayPos = call.Pos()
			}
			return true
		})
		if !firstFlushPos.IsValid() {
			t.Fatal("streamActivity never calls flusher.Flush()")
		}
		if firstReplayPos.IsValid() && firstFlushPos > firstReplayPos {
			t.Fatalf("streamActivity flushes at %s after DB replay at %s", fset.Position(firstFlushPos), fset.Position(firstReplayPos))
		}
	}
	if !found {
		t.Fatal("streamActivity not found in server.go")
	}
}

// TestAllMCPSaveHandlersValidateHTTPURL enforces that every operator/agent MCP
// create/update entrypoint in server/ validates HTTP/SSE URLs up front via
// validateMCPConfig / mcphttp.ParseMCPURL so credentials pasted into the URL
// field are rejected before saving without echoing the raw value.
func TestAllMCPSaveHandlersValidateHTTPURL(t *testing.T) {
	t.Parallel()
	allowedInternalSync := map[string]bool{
		"syncBrowserMCPProxy": true,
	}
	checked := 0
	walkProdGoFiles(t, []string{"."}, func(fset *token.FileSet, path string, file *ast.File) {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if fn.Name.Name == "validateMCPConfig" {
				continue
			}
			var savesMCP, validates bool
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch fun := call.Fun.(type) {
				case *ast.Ident:
					if fun.Name == "validateMCPConfig" {
						validates = true
					}
				case *ast.SelectorExpr:
					if fun.Sel.Name == "SaveMCP" || fun.Sel.Name == "SaveMCPContext" {
						savesMCP = true
					}
					if fun.Sel.Name == "ParseMCPURL" {
						validates = true
					}
				}
				return true
			})
			if !savesMCP {
				continue
			}
			checked++
			if allowedInternalSync[fn.Name.Name] {
				continue
			}
			if !validates {
				t.Errorf("%s:%s saves MCP config without calling validateMCPConfig / mcphttp.ParseMCPURL", path, fn.Name.Name)
			}
		}
	})
	if checked < 3 {
		t.Fatalf("expected >=3 SaveMCP callers in server/, got %d", checked)
	}
}

// TestNoJSONMarshalUnderMutexLock enforces L-005 in hot pub/sub files so JSON
// serialization never extends mu.Lock() critical sections on log/activity fanout.
func TestNoJSONMarshalUnderMutexLock(t *testing.T) {
	t.Parallel()
	lockExprKey := func(expr ast.Expr) string {
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "Lock" && sel.Sel.Name != "Unlock") {
			return ""
		}
		var b strings.Builder
		var write func(ast.Expr)
		write = func(e ast.Expr) {
			switch v := e.(type) {
			case *ast.Ident:
				b.WriteString(v.Name)
			case *ast.SelectorExpr:
				write(v.X)
				b.WriteByte('.')
				b.WriteString(v.Sel.Name)
			}
		}
		write(sel.X)
		return b.String()
	}
	isJSONMarshal := func(call *ast.CallExpr) bool {
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		pkg, ok := sel.X.(*ast.Ident)
		return ok && pkg.Name == "json" && (sel.Sel.Name == "Marshal" || sel.Sel.Name == "MarshalIndent" || sel.Sel.Name == "NewEncoder")
	}
	var walkStmts func(fset *token.FileSet, path string, stmts []ast.Stmt, held map[string]bool)
	walkStmts = func(fset *token.FileSet, path string, stmts []ast.Stmt, held map[string]bool) {
		for _, stmt := range stmts {
			switch st := stmt.(type) {
			case *ast.ExprStmt:
				if call, ok := st.X.(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
						if key := lockExprKey(sel); key != "" {
							if sel.Sel.Name == "Lock" {
								held[key] = true
								continue
							}
							if sel.Sel.Name == "Unlock" {
								delete(held, key)
								continue
							}
						}
					}
				}
				if len(held) > 0 {
					ast.Inspect(st, func(n ast.Node) bool {
						if call, ok := n.(*ast.CallExpr); ok && isJSONMarshal(call) {
							pos := fset.Position(call.Pos())
							t.Errorf("%s:%d calls json marshaling while holding mutex lock", path, pos.Line)
						}
						return true
					})
				}
			case *ast.DeferStmt:
				// defer mu.Unlock() keeps the lock held until function return.
				continue
			case *ast.IfStmt:
				if len(held) > 0 && st.Cond != nil {
					ast.Inspect(st.Cond, func(n ast.Node) bool {
						if call, ok := n.(*ast.CallExpr); ok && isJSONMarshal(call) {
							pos := fset.Position(call.Pos())
							t.Errorf("%s:%d calls json marshaling while holding mutex lock", path, pos.Line)
						}
						return true
					})
				}
				if st.Body != nil {
					sub := make(map[string]bool, len(held))
					for k, v := range held {
						sub[k] = v
					}
					walkStmts(fset, path, st.Body.List, sub)
				}
				if st.Else != nil {
					sub := make(map[string]bool, len(held))
					for k, v := range held {
						sub[k] = v
					}
					if blk, ok := st.Else.(*ast.BlockStmt); ok {
						walkStmts(fset, path, blk.List, sub)
					} else {
						walkStmts(fset, path, []ast.Stmt{st.Else}, sub)
					}
				}
			case *ast.ForStmt:
				if st.Body != nil {
					walkStmts(fset, path, st.Body.List, held)
				}
			case *ast.BlockStmt:
				walkStmts(fset, path, st.List, held)
			default:
				if len(held) > 0 {
					ast.Inspect(st, func(n ast.Node) bool {
						if _, isLit := n.(*ast.FuncLit); isLit {
							return false
						}
						if call, ok := n.(*ast.CallExpr); ok && isJSONMarshal(call) {
							pos := fset.Position(call.Pos())
							t.Errorf("%s:%d calls json marshaling while holding mutex lock", path, pos.Line)
						}
						return true
					})
				}
			}
		}
	}
	checked := 0
	for _, name := range []string{"logsink.go", "broadcast.go"} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		checked++
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
				walkStmts(fset, name, fn.Body.List, map[string]bool{})
			}
		}
	}
	if checked != 2 {
		t.Fatalf("expected 2 pub/sub files checked, got %d", checked)
	}
}

// TestCanonicalInterceptAndSeedURLInvariants enforces L-010: exact_ip/cidr save
// validation canonicalizes stored values, and Server.seed routes URL assembly
// through formatTargetURL (using net.JoinHostPort for IPv6 hosts).
func TestCanonicalInterceptAndSeedURLInvariants(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	interceptFile, err := parser.ParseFile(fset, "asset_intercept.go", nil, 0)
	if err != nil {
		t.Fatalf("parse asset_intercept.go: %v", err)
	}
	var sawIP, sawCIDR bool
	for _, decl := range interceptFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "validateAssetInterceptRuleReq" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			cc, ok := n.(*ast.CaseClause)
			if !ok || len(cc.List) != 1 {
				return true
			}
			lit, ok := cc.List[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			switch lit.Value {
			case `"exact_ip"`:
				hasCanon, hasAssign := false, false
				for _, st := range cc.Body {
					ast.Inspect(st, func(x ast.Node) bool {
						if sel, ok := x.(*ast.SelectorExpr); ok && sel.Sel.Name == "CanonicalInterceptIP" {
							hasCanon = true
						}
						if as, ok := x.(*ast.AssignStmt); ok && len(as.Lhs) == 1 {
							if sel, ok := as.Lhs[0].(*ast.SelectorExpr); ok && sel.Sel.Name == "Pattern" {
								hasAssign = true
							}
						}
						return true
					})
				}
				sawIP = hasCanon && hasAssign
			case `"cidr"`:
				hasParse, hasMasked, hasAssign := false, false, false
				for _, st := range cc.Body {
					ast.Inspect(st, func(x ast.Node) bool {
						if sel, ok := x.(*ast.SelectorExpr); ok {
							if sel.Sel.Name == "ParsePrefix" {
								hasParse = true
							}
							if sel.Sel.Name == "Masked" {
								hasMasked = true
							}
						}
						if as, ok := x.(*ast.AssignStmt); ok && len(as.Lhs) == 1 {
							if sel, ok := as.Lhs[0].(*ast.SelectorExpr); ok && sel.Sel.Name == "Pattern" {
								hasAssign = true
							}
						}
						return true
					})
				}
				sawCIDR = hasParse && hasMasked && hasAssign
			}
			return true
		})
	}
	if !sawIP || !sawCIDR {
		t.Fatalf("validateAssetInterceptRuleReq must canonicalize exact_ip (%v) and cidr (%v)", sawIP, sawCIDR)
	}

	serverFile, err := parser.ParseFile(fset, "server.go", nil, 0)
	if err != nil {
		t.Fatalf("parse server.go: %v", err)
	}
	var seedUsesHelper, helperUsesJoin bool
	for _, decl := range serverFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if fn.Name.Name == "seed" {
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "formatTargetURL" {
						seedUsesHelper = true
					}
				}
				return true
			})
		}
		if fn.Name.Name == "formatTargetURL" {
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "JoinHostPort" {
					helperUsesJoin = true
				}
				return true
			})
		}
	}
	if !seedUsesHelper || !helperUsesJoin {
		t.Fatalf("Server.seed must call formatTargetURL (%v) using net.JoinHostPort (%v)", seedUsesHelper, helperUsesJoin)
	}
}
