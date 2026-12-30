package hygiene

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strconv"
	"strings"
	"testing"
)

func TestFileSize(t *testing.T) { rule(t, "K031") }
func TestFileSizeGuard(t *testing.T) {
	long := "package engine\n" + strings.Repeat("\n", maxFileLines)
	guard(t, "K031", "internal/engine/engine.go", long)
	if got := check(t.TempDir(), "internal/engine/engine.go", []byte(long[:len(long)-1])); len(got["K031"]) != 0 {
		t.Fatal("K031 rejected a file of exactly the limit", got["K031"])
	}
	if got := check(t.TempDir(), "internal/engine/engine_test.go", []byte(long)); len(got["K031"]) != 0 {
		t.Fatal("K031 applied the implementation limit to a test file", got["K031"])
	}
	longTest := "package engine\n" + strings.Repeat("\n", maxTestFileLines)
	guard(t, "K031", "internal/engine/engine_test.go", longTest)
	if got := check(t.TempDir(), "internal/engine/engine_test.go", []byte(longTest[:len(longTest)-1])); len(got["K031"]) != 0 {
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
	contract := parse("driver.go", "package driver\ntype Driver interface{ Launch() error; Resize() error }\ntype Stopper interface{ Stop() }\ntype Ended interface{ comparable; Ended() }\n")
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
	missing, err := uncalledMethods(fset, []*ast.File{engine}, fixedImporter{driverPackage: driverPkg, "time": timePkg})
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
	for _, term := range []string{"sway", "wlroots", "xdg_toplevel.close", "wl_pointer", "WM_CLOSE", "an HWND", "SendInput", "PrintWindow", "BlockInput", "TerminateJobObject", "Win32"} {
		guard(t, "K033", "internal/engine/launch.go", "package engine\nvar note = \"under "+term+"\"")
	}
	guard(t, "K033", "internal/diag/diag.go", "package diag\nvar fix = \"sudo apt install labwc xwayland\"")
	for path, source := range map[string]string{
		"internal/driver/x11/x11_linux.go":           "package x11\nconst closeRequest = \"WM_DELETE_WINDOW\"",
		"internal/driver/wayland/window_linux.go":    "package wayland\nconst closeRequest = \"xdg_toplevel.close\"",
		"internal/driver/windows/session_windows.go": "package windows\nconst closeRequest = \"WM_CLOSE\"",
		"internal/diag/diag.go":                      "package diag\nvar fix = \"run kago on Windows or in Windows Sandbox; --block-input needs an elevated kago\"",
		"internal/diag/diag_test.go":                 "package diag\nvar want = \"labwc\"",
	} {
		if got := check(t.TempDir(), path, []byte(source)); len(got["K033"]) != 0 {
			t.Fatal("K033 rejected", path, got["K033"])
		}
	}
}

func TestDriverParity(t *testing.T) { rule(t, "K034") }
func TestDriverParityGuard(t *testing.T) {
	for _, body := range []string{
		"func stop() driver.Exit { return driver.Exit{Signal: \"SIGTERM\"} }",
		"func stop() (exit driver.Exit) { var e driver.Exit; return e }",
		"func name(s unix.Signal) string { return unix.SignalName(s) }",
		"func status(app *process.Child) { app.OwnStatus() }",
	} {
		for _, path := range []string{"internal/driver/x11/x11_linux.go", "internal/driver/wayland/window_linux.go", "internal/driver/internal/linuxhost/stop_linux.go", "internal/driver/windows/session_windows.go", "internal/driver/macos/session_darwin.go"} {
			guard(t, "K034", path, "package d\nimport (\n\"github.com/nao1215/kago/internal/driver\"\n\"github.com/nao1215/kago/internal/process\"\n\"golang.org/x/sys/unix\"\n)\n"+body)
		}
	}
	aliased := "package d\nimport (\ncontract \"github.com/nao1215/kago/internal/driver\"\nsys \"golang.org/x/sys/unix\"\n)\nvar _ = contract.Exit{}\nvar _ = sys.SignalName"
	if got := check(t.TempDir(), "internal/driver/wayland/window_linux.go", []byte(aliased)); len(got["K034"]) != 2 {
		t.Fatal("K034 missed an aliased import", got["K034"])
	}
	allowed := "package d\nimport \"github.com/nao1215/kago/internal/driver\"\nfunc stop() driver.Exit { return driver.Exit{} }"
	for _, path := range []string{"internal/driver/internal/kit/stop.go", "internal/driver/wayland/window_linux_test.go", "internal/engine/launch.go"} {
		if got := check(t.TempDir(), path, []byte(allowed)); len(got["K034"]) != 0 {
			t.Fatal("K034 rejected", path, got["K034"])
		}
	}
}

func TestHostOS(t *testing.T) { rule(t, "K041") }
func TestHostOSGuard(t *testing.T) {
	for _, path := range []string{"internal/spec/resolve.go", "internal/engine/launch.go"} {
		guard(t, "K041", path, "package p\nimport \"runtime\"\nvar goos = runtime.GOOS\n")
		guard(t, "K041", path, "package p\nimport rt \"runtime\"\nfunc windows() bool { return rt.GOOS == \"windows\" }\n")
	}
	if got := check(t.TempDir(), hostOSFile, []byte("package spec\nimport \"runtime\"\nvar goos = runtime.GOOS\n")); len(got["K041"]) != 0 {
		t.Fatalf("the host file was rejected: %v", got["K041"])
	}
}

func TestDragPathRule(t *testing.T) { rule(t, "K042") }
func TestDragPathRuleGuard(t *testing.T) {
	for _, path := range []string{"internal/driver/x11/input_linux.go", "internal/driver/windows/input_windows.go", "internal/driver/macos/input_darwin.go"} {
		guard(t, "K042", path, "package d\nfunc drag(p []int) {\n\tfor i := 1; i <= 5; i++ {\n\t\t_ = p[0] + (p[2]-p[0])*i/5\n\t}\n}\n")
	}
}

func TestClickGap(t *testing.T) { rule(t, "K046") }
func TestClickGapGuard(t *testing.T) {
	guard(t, "K046", "internal/driver/x11/input_linux.go", "package x11\nconst clickGap = 30\n")
	guard(t, "K046", "internal/driver/wayland/input_linux.go", "package wayland\nconst (\n\tother = 1\n\tclickGapMS = 30\n)\n")
	allowed := "package d\nimport \"github.com/nao1215/kago/internal/driver/internal/kit\"\nconst clickGap = kit.ClickGap\n"
	for path, source := range map[string]string{"internal/driver/windows/input_windows.go": allowed, "internal/driver/internal/kit/click.go": "package kit\nconst ClickGap = 30\n", "internal/driver/macos/pointer_darwin_test.go": "package macos\nconst clickGap = 30\n"} {
		if got := check(t.TempDir(), path, []byte(source)); len(got["K046"]) != 0 {
			t.Fatal("K046 rejected", path, got["K046"])
		}
	}
}

func TestPointerPoints(t *testing.T) { rule(t, "K047") }
func TestPointerPointsGuard(t *testing.T) {
	for _, path := range []string{"internal/driver/x11/input_linux.go", "internal/driver/windows/input_windows.go", "internal/driver/macos/pointer_darwin.go", "internal/driver/wayland/input_linux.go"} {
		guard(t, "K047", path, "package d\nimport \"github.com/nao1215/kago/internal/gui\"\nfunc f(in gui.Input) int { return len(in.Points) }\n")
	}
	allowed := "package d\nimport \"github.com/nao1215/kago/internal/gui\"\nfunc f(in gui.Input) int { p, _ := kit.PointerPoints(in); return len(p) }\n"
	for _, path := range []string{"internal/driver/x11/input_linux.go", "internal/driver/x11/input_linux_test.go", "internal/engine/input.go", "internal/driver/internal/kit/input.go"} {
		source := allowed
		if path != "internal/driver/x11/input_linux.go" {
			source = "package d\nimport \"github.com/nao1215/kago/internal/gui\"\nfunc f(in gui.Input) int { return len(in.Points) }\n"
		}
		if got := check(t.TempDir(), path, []byte(source)); len(got["K047"]) != 0 {
			t.Fatal("K047 rejected", path, got["K047"])
		}
	}
}

func TestStructSize(t *testing.T) { rule(t, "K043") }
func TestStructSizeGuard(t *testing.T) {
	// fields declares n fields: one embedded, one pair a, b and single names.
	fields := func(n int) string {
		source := "package d\ntype wide struct {\n\tio.Reader\n\ta, b int\n"
		for i := 3; i < n; i++ {
			source += "\tf" + strconv.Itoa(i) + " int\n"
		}
		return source + "}\n"
	}
	guard(t, "K043", "internal/engine/wide.go", fields(maxStructFields+1))
	guard(t, "K043", "internal/driver/windows/wide_windows.go", "package d\nfunc f() {\n\ttype wide struct{ "+strings.Repeat("_ int; ", maxStructFields+1)+"}\n}\n")
	for _, path := range []string{"internal/engine/wide.go", "internal/engine/wide_test.go"} {
		source := fields(maxStructFields)
		if strings.HasSuffix(path, "_test.go") {
			source = fields(maxStructFields + 10)
		}
		if got := check(t.TempDir(), path, []byte(source)); len(got["K043"]) != 0 {
			t.Fatal("K043 rejected", path, got["K043"])
		}
	}
	for name, limit := range pendingSplits {
		dot := strings.LastIndex(name, ".")
		path, typeName := name[:dot]+"/"+name[dot+1:]+".go", name[dot+1:]
		capped := func(n int) string { return strings.Replace(fields(n), "wide", typeName, 1) }
		if got := check(t.TempDir(), path, []byte(capped(limit))); len(got["K043"]) != 0 {
			t.Fatal("K043 rejected a struct at its cap", name, got["K043"])
		}
		guard(t, "K043", path, capped(limit+1))
	}
	if got := check(t.TempDir(), "internal/spec/steps.go", []byte(strings.Replace(fields(40), "wide", "Step", 1))); len(got["K043"]) != 0 {
		t.Fatal("K043 rejected a mirror struct", got["K043"])
	}
}

func TestTextKeys(t *testing.T) { rule(t, "K049") }
func TestTextKeysGuard(t *testing.T) {
	for _, path := range []string{"internal/driver/x11/keymap_linux.go", "internal/driver/wayland/keyboard_linux.go", "internal/driver/windows/input_windows.go", "internal/driver/macos/input_darwin.go"} {
		guard(t, "K049", path, "package d\nfunc f(r rune) string {\n\tif r == '\\n' {\n\t\treturn \"Return\"\n\t}\n\treturn \"\"\n}\n")
	}
	guard(t, "K049", "internal/driver/x11/keymap_linux.go", "package d\nvar keys = map[rune]string{'\\t': \"Tab\"}\n")
	allowed := "package d\nfunc f(r rune) bool { return r == '\\n' }\n"
	for _, path := range []string{"internal/driver/x11/keymap_linux_test.go", "internal/driver/internal/kit/text.go", "internal/engine/input.go"} {
		if got := Check(t.TempDir(), path, []byte(allowed)); len(got["K049"]) != 0 {
			t.Fatal("K049 rejected", path, got["K049"])
		}
	}
}
