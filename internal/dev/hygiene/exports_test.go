package hygiene

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestExportedUse(t *testing.T) { rule(t, "K045") }

// TestExportedUseGuard reports the exported names of a product package that
// only the package itself uses, its own external tests included, counts a use
// from another package or that package's tests, and leaves the development
// tools out.
func TestExportedUseGuard(t *testing.T) {
	fset := token.NewFileSet()
	parse := func(name, source string) *ast.File {
		f, err := parser.ParseFile(fset, name, source, 0)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	lib := productPrefix + "lib"
	tool := productPrefix + "dev/tool"
	pkgs := []SourcePackage{
		{
			Path:       lib,
			Files:      []*ast.File{parse("lib.go", "package lib\nfunc Used() {}\nfunc Inside() { Unused() }\nfunc Unused() {}\nfunc ByTest() {}\nfunc ByXTest() {}\ntype T struct{ Field int }\nfunc (T) Method() {}\n")},
			XTestFiles: []*ast.File{parse("lib_x_test.go", "package lib_test\nimport \""+lib+"\"\nfunc f() { lib.ByXTest() }\n")},
		},
		{
			Path:      tool,
			Files:     []*ast.File{parse("tool.go", "package tool\nimport \""+lib+"\"\nfunc Run() { lib.Used(); var t lib.T; t.Method(); _ = t.Field }\n")},
			TestFiles: []*ast.File{parse("tool_test.go", "package tool\nimport \""+lib+"\"\nfunc g() { lib.ByTest() }\n")},
		},
	}
	unused, err := UnusedExports(fset, pkgs, fixedImporter{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"internal/lib.ByXTest", "internal/lib.Inside", "internal/lib.Unused"}; !reflect.DeepEqual(unused, want) {
		t.Fatalf("unused exports %q, want %q", unused, want)
	}
}

func TestReadAllowRequiresReason(t *testing.T) {
	path := filepath.Join(t.TempDir(), exportsAllowPath)
	if err := os.WriteFile(path, []byte("# comment\ninternal/lib.Kept | the release sets it\ninternal/lib.Bare\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readAllow(path); err == nil {
		t.Fatal("an exception without a reason was accepted")
	}
}
