package hygiene

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"
)

func TestFileSize(t *testing.T) { rule(t, "K031") }
func TestFileSizeGuard(t *testing.T) {
	long := "package engine\n" + strings.Repeat("\n", maxFileLines)
	guard(t, "K031", "internal/engine/engine.go", long)
	if got := Check(t.TempDir(), "internal/engine/engine.go", []byte(long[:len(long)-1])); len(got["K031"]) != 0 {
		t.Fatal("K031 rejected a file of exactly the limit", got["K031"])
	}
	if got := Check(t.TempDir(), "internal/engine/engine_test.go", []byte(long)); len(got["K031"]) != 0 {
		t.Fatal("K031 applied the implementation limit to a test file", got["K031"])
	}
	longTest := "package engine\n" + strings.Repeat("\n", maxTestFileLines)
	guard(t, "K031", "internal/engine/engine_test.go", longTest)
	if got := Check(t.TempDir(), "internal/engine/engine_test.go", []byte(longTest[:len(longTest)-1])); len(got["K031"]) != 0 {
		t.Fatal("K031 rejected a test file of exactly the limit", got["K031"])
	}
}

func TestDriverMethods(t *testing.T) { rule(t, "K032") }

// fixedImporter returns the packages of a test fixture by path.
type fixedImporter map[string]*types.Package

// Import returns the fixture package for path.
func (f fixedImporter) Import(path string) (*types.Package, error) { return f[path], nil }

func TestDriverMethodsGuard(t *testing.T) {
	fset := token.NewFileSet()
	parse := func(name, source string) *ast.File {
		f, err := parser.ParseFile(fset, name, source, 0)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	contract := parse("driver.go", "package driver\ntype Driver interface{ Launch() error; Resize() error }\ntype Stopper interface{ Stop() }\n")
	driverPkg, err := (&types.Config{}).Check(driverPackage, fset, []*ast.File{contract}, nil)
	if err != nil {
		t.Fatal(err)
	}
	engine := parse("engine.go", "package engine\nimport \"time\"\nimport \""+driverPackage+"\"\nfunc run(d driver.Driver, s driver.Stopper, t *time.Timer) { _ = d.Launch(); _ = s; t.Stop() }\n")
	timePkg := types.NewPackage("time", "time")
	timer := types.NewTypeName(token.NoPos, timePkg, "Timer", nil)
	named := types.NewNamed(timer, types.NewStruct(nil, nil), nil)
	named.AddMethod(types.NewFunc(token.NoPos, timePkg, "Stop", types.NewSignatureType(types.NewVar(token.NoPos, timePkg, "", types.NewPointer(named)), nil, nil, nil, nil, false)))
	timePkg.Scope().Insert(timer)
	timePkg.MarkComplete()
	missing, err := UncalledMethods(fset, []*ast.File{engine}, fixedImporter{driverPackage: driverPkg, "time": timePkg})
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 2 || !strings.HasPrefix(missing[0], "Driver.Resize ") || !strings.HasPrefix(missing[1], "Stopper.Stop ") {
		t.Fatal("uncalled driver methods accepted:", missing)
	}
}

func TestPlatformTerms(t *testing.T) { rule(t, "K033") }
func TestPlatformTermsGuard(t *testing.T) {
	guard(t, "K033", "internal/engine/launch.go", "package engine\nconst request = \"WM_DELETE_WINDOW\"")
	guard(t, "K033", "internal/spec/vocabulary.go", "package spec\nvar meaning = \"the X11 client is closed\"")
	guard(t, "K033", "internal/engine/wait.go", "package engine\nvar note = \"Xwayland under labwc\"")
	for _, term := range []string{"sway", "wlroots", "xdg_toplevel.close", "wl_pointer"} {
		guard(t, "K033", "internal/engine/launch.go", "package engine\nvar note = \"under "+term+"\"")
	}
	guard(t, "K033", "internal/diag/diag.go", "package diag\nvar fix = \"sudo apt install labwc xwayland\"")
	for path, source := range map[string]string{
		"internal/driver/linux/linux_linux.go":    "package linux\nconst closeRequest = \"WM_DELETE_WINDOW\"",
		"internal/driver/wayland/window_linux.go": "package wayland\nconst closeRequest = \"xdg_toplevel.close\"",
		"internal/diag/diag_test.go":              "package diag\nvar want = \"labwc\"",
	} {
		if got := Check(t.TempDir(), path, []byte(source)); len(got["K033"]) != 0 {
			t.Fatal("K033 rejected", path, got["K033"])
		}
	}
}
