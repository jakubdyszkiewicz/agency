package testenv_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"agency/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }

// exempt lists packages (module-root-relative, slash-separated) that
// legitimately do not call testenv.Run from a TestMain.
var exempt = map[string]string{
	"integration": "drives a real Compose stack with Agency, Paseo's mock provider and the real CLI on purpose",
	"e2e":         "drives real OpenCode agents against Agency on purpose and needs the agent's environment",
	"scripts":     "builds a sandboxed mise environment from an explicit env list and never inherits os.Environ",
}

// packagesWithoutTestenv returns the directories under root (slash-separated,
// relative to root) whose _test.go files include no TestMain calling
// testenv.Run. Nested modules and hidden or node_modules directories are
// skipped.
func packagesWithoutTestenv(t *testing.T, root string) []string {
	t.Helper()
	hasTests := map[string]bool{}
	hasGuard := map[string]bool{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root {
				if strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata" {
					return filepath.SkipDir
				}
				if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
					return filepath.SkipDir // separate module
				}
			}
			return nil
		}
		if !strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, filepath.Dir(path))
		rel = filepath.ToSlash(rel)
		hasTests[rel] = true
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		if callsTestenvRun(f) {
			hasGuard[rel] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var bad []string
	for dir := range hasTests {
		if !hasGuard[dir] {
			bad = append(bad, dir)
		}
	}
	sort.Strings(bad)
	return bad
}

func callsTestenvRun(f *ast.File) bool {
	alias := "testenv"
	for _, imp := range f.Imports {
		if strings.Trim(imp.Path.Value, `"`) == "agency/internal/testenv" && imp.Name != nil {
			alias = imp.Name.Name
		}
	}
	found := false
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "TestMain" {
			continue
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Run" {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == alias {
					found = true
				}
			}
			return true
		})
	}
	return found
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above " + dir)
		}
		dir = parent
	}
}

func TestEveryTestPackageUsesTestenv(t *testing.T) {
	for _, dir := range packagesWithoutTestenv(t, moduleRoot(t)) {
		if _, ok := exempt[dir]; ok {
			continue
		}
		t.Errorf("package %s has tests but no TestMain calling testenv.Run: add a main_test.go containing\n"+
			"\tfunc TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }\n"+
			"(import \"agency/internal/testenv\"), or exempt the package with a reason in internal/testenv/guard_test.go", dir)
	}
	for dir := range exempt {
		if _, err := os.Stat(filepath.Join(moduleRoot(t), filepath.FromSlash(dir))); err != nil {
			t.Errorf("exempt package %s no longer exists: remove it from the exemption list", dir)
		}
	}
}

func TestGuardDetection(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const ok = "package a\nimport (\"os\";\"testing\";\"agency/internal/testenv\")\nfunc TestMain(m *testing.M){os.Exit(testenv.Run(m))}\n"
	write("good/a_test.go", "package a\n")
	write("good/main_test.go", ok)
	write("missing/a_test.go", "package a\n")
	write("plainmain/a_test.go", "package a\nimport (\"os\";\"testing\")\nfunc TestMain(m *testing.M){os.Exit(m.Run())}\n")
	write("sub/nested/go.mod", "module x\n")
	write("sub/nested/a_test.go", "package a\n")
	write("node_modules/x/a_test.go", "package a\n")
	write("notests/a.go", "package a\n")
	got := strings.Join(packagesWithoutTestenv(t, root), ",")
	if got != "missing,plainmain" {
		t.Fatalf("offenders = %q, want missing,plainmain", got)
	}
}
