package db

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestAdvisoryLockRegistryUnique(t *testing.T) {
	t.Parallel()
	locks := map[string]int64{
		"schemaMigrationLockKey":     schemaMigrationLockKey,
		"TestSuiteAdvisoryLockKey":   TestSuiteAdvisoryLockKey,
		"companyScopeMutationLock":   companyScopeMutationLock,
		"findingEvidenceLockKey":     findingEvidenceLockKey,
		"findingRetesterSeedLockKey": findingRetesterSeedLockKey,
		"findingCaseTaskLockBase":    findingCaseTaskLockBase,
	}
	seen := make(map[int64]string, len(locks))
	for name, key := range locks {
		if prev, dup := seen[key]; dup {
			t.Fatalf("advisory lock key collision: %s and %s share %d", prev, name, key)
		}
		seen[key] = name
	}
	if findingCaseTaskLockKey(1) <= findingCaseTaskLockBase {
		t.Fatalf("findingCaseTaskLockKey(1) = %d, want > %d", findingCaseTaskLockKey(1), findingCaseTaskLockBase)
	}
}

var pgAdvisoryLiteralDigitRe = regexp.MustCompile(`pg_advisory_(?:xact_)?lock(?:_shared)?\s*\(\s*\d+`)

// TestAllAdvisoryLocksUseRegistry is a Level-2 AST guard ensuring every
// pg_advisory_* SQL call in db/ passes a named constant or helper function
// declared in db/locks.go rather than a raw numeric literal or ad-hoc offset.
func TestAllAdvisoryLocksUseRegistry(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	locksAST, err := parser.ParseFile(fset, "locks.go", nil, 0)
	if err != nil {
		t.Fatalf("parse locks.go: %v", err)
	}
	registeredConsts := map[string]bool{}
	registeredFuncs := map[string]bool{}
	for _, decl := range locksAST.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok != token.CONST {
				continue
			}
			for _, spec := range d.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok {
					for _, name := range vs.Names {
						registeredConsts[name.Name] = true
					}
				}
			}
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name != nil {
				registeredFuncs[d.Name.Name] = true
			}
		}
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("readdir db: %v", err)
	}
	checked := 0
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sqlIdx := -1
			var sqlText string
			for i, arg := range call.Args {
				lit, ok := arg.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				unquoted, uerr := strconv.Unquote(lit.Value)
				if uerr != nil {
					unquoted = lit.Value
				}
				if strings.Contains(unquoted, "pg_advisory_") {
					sqlIdx = i
					sqlText = unquoted
					break
				}
			}
			if sqlIdx < 0 {
				return true
			}
			checked++
			pos := fset.Position(call.Pos())
			if pgAdvisoryLiteralDigitRe.MatchString(sqlText) {
				t.Errorf("%s:%d embeds a raw numeric lock ID inside SQL (%q); pass a parameter from db/locks.go", name, pos.Line, sqlText)
				return true
			}
			if sqlIdx+1 >= len(call.Args) {
				t.Errorf("%s:%d calls pg_advisory_ without passing a registered lock key from db/locks.go", name, pos.Line)
				return true
			}
			keyArg := call.Args[sqlIdx+1]
			switch expr := keyArg.(type) {
			case *ast.Ident:
				if !registeredConsts[expr.Name] {
					t.Errorf("%s:%d uses unregistered advisory lock identifier %q; declare it in db/locks.go", name, pos.Line, expr.Name)
				}
			case *ast.CallExpr:
				id, ok := expr.Fun.(*ast.Ident)
				if !ok || !registeredFuncs[id.Name] {
					t.Errorf("%s:%d uses unregistered advisory lock call; declare helper in db/locks.go", name, pos.Line)
				}
			default:
				t.Errorf("%s:%d passes raw/inline advisory lock expression (%T); use a constant or helper from db/locks.go", name, pos.Line, keyArg)
			}
			return true
		})
	}
	if checked < 8 {
		t.Fatalf("expected to inspect >=8 pg_advisory_ call sites in db/, got %d", checked)
	}
}
