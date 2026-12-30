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
	pkgs := []sourcePackage{
		{
			path:       lib,
			files:      []*ast.File{parse("lib.go", "package lib\nfunc Used() {}\nfunc Inside() { Unused() }\nfunc Unused() {}\nfunc ByTest() {}\nfunc ByXTest() {}\ntype T struct{ Field int }\nfunc (T) Method() {}\n")},
			xTestFiles: []*ast.File{parse("lib_x_test.go", "package lib_test\nimport \""+lib+"\"\nfunc f() { lib.ByXTest() }\n")},
		},
		{
			path:      tool,
			files:     []*ast.File{parse("tool.go", "package tool\nimport \""+lib+"\"\nfunc Run() { lib.Used(); var t lib.T; t.Method(); _ = t.Field }\n")},
			testFiles: []*ast.File{parse("tool_test.go", "package tool\nimport \""+lib+"\"\nfunc g() { lib.ByTest() }\n")},
		},
	}
	unused, err := unusedExports(fset, pkgs, fixedImporter{})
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

// TestDecodeListedSkipsGoMessages decodes go list output that the go command
// prefixed with the modules it downloaded, as it does with an empty module
// cache: process.Run hands back stdout and stderr together.
func TestDecodeListedSkipsGoMessages(t *testing.T) {
	out := "go: downloading golang.org/x/sys v0.51.0\n{\n\t\"ImportPath\": \"a\",\n\t\"Export\": \"/a.x\"\n}\ngo: downloading golang.org/x/text v0.45.0\n{\n\t\"ImportPath\": \"b\"\n}\n"
	got, err := decodeListed([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ImportPath != "a" || got[0].Export != "/a.x" || got[1].ImportPath != "b" {
		t.Fatalf("decoded %+v", got)
	}
	if _, err := decodeListed([]byte("{\n\t\"ImportPath\": \"a\"\nnot json\n")); err == nil {
		t.Fatal("broken JSON accepted")
	}
}

// TestListEnvironmentDropsOverlay runs go list for K045 without the -overlay
// a mutation tester puts in GOFLAGS: go list names the files of the overlay,
// which K045 then cannot read from disk. The other flags stay.
func TestListEnvironmentDropsOverlay(t *testing.T) {
	env := listEnvironment([]string{"HOME=/h", "GOFLAGS=-mod=mod -overlay=/tmp/o.json --overlay=/tmp/p.json -tags=x", "GOOS=linux"}, "windows")
	want := map[string]bool{"HOME=/h": true, "GOFLAGS=-mod=mod -tags=x": true, "GOOS=windows": true, "CGO_ENABLED=0": true}
	if len(env) != len(want) {
		t.Fatalf("environment %q", env)
	}
	for _, entry := range env {
		if !want[entry] {
			t.Fatalf("environment %q has %q", env, entry)
		}
	}
}
