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

// TestSQLRowsCheckedForErr encodes the Round 59/61 structural gate: every
// sql.Rows iteration loop (for r.Next() with r.Scan) across all root-module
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

// TestServerJSONDecodeBoundsBody encodes the Round 61 structural gate: every
// JSON request-body decoder in server/ must bound r.Body with http.MaxBytesReader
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

// TestLLMRuntimePathsUseSafeTransport encodes the Round 62 structural gate:
// every production caller in server/ that constructs an LLM provider via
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

// TestAssetDSLUsesUTF8RuneDecoding encodes Round 63 lesson: db/asset_dsl.go must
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

// TestProxySaveAndTestPathsValidateURL encodes Round 63 lesson: custom HTTP tools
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

// TestExecPythonSetsSafePath encodes the Round 64 lesson: execPython runs inside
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

// TestWindowsPythonBootstrapPreservesSafePath encodes the Round 64 cross-platform
// lesson: Windows pythonCombinedOutput must resolve the script from the last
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

// TestAssetAndScopeStoreCanonicalNetworks encodes Round 65 lessons (#1130/#1126):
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

// TestNotifyRenderersUseWithSeverityHelper encodes Round 65 lesson (#1113):
// item/title renderers in notify/ must go through withSeverity / withSeverityEscaped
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

// TestTrafficGetPreservesSpilledBlobPointer encodes Round 65 lesson (#1124):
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

// TestChatUploadUsesResolvedTaskID encodes Round 66 lesson (gabrielbaez#6):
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

// TestSchedulerCallsStartTriggeredRunOnlyViaFireEvent encodes Round 66 lesson
// (RuoJi6#250): all scheduler trigger paths must dispatch via fireEvent so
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

// TestSelfupdateDownloadChecksContextAfterCopy encodes Round 66 Route 1 lesson
// (PR #97 macos-15-intel TestStageCancellationCleanup race): download() must check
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
