package hygiene

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nao1215/kago/internal/process"
	"github.com/nao1215/kago/internal/spec"
)

func repository(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// scanRepository runs Scan over the repository once for every rule test: the
// sources do not change while the tests run, and each Scan type-checks the
// module for three systems.
var scanRepository = sync.OnceValues(func() (map[string][]string, error) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		return nil, err
	}
	return Scan(root)
})

func rule(t *testing.T, id string) {
	t.Helper()
	all, err := scanRepository()
	if err != nil {
		t.Fatal(err)
	}
	if len(all[id]) > 0 {
		t.Fatal(Format(id, all[id]))
	}
}
func guard(t *testing.T, id, path, source string) {
	t.Helper()
	got := Check(t.TempDir(), path, []byte(source))
	if len(got[id]) == 0 {
		t.Fatalf("%s accepted violating fixture", id)
	}
}
func TestDependencies(t *testing.T) { rule(t, "K001") }
func TestDependenciesGuard(t *testing.T) {
	guard(t, "K001", "tools/helper/helper.go", "package helper\n")
	guard(t, "K001", "internal/engine/engine.go", "package engine\nfunc {")
}
func TestSleep(t *testing.T) { rule(t, "K002") }
func TestSleepGuard(t *testing.T) {
	guard(t, "K002", "internal/engine/engine.go", "package engine\nimport clock \"time\"\nfunc f(){clock.Sleep(1)}")
	for _, timer := range []string{"NewTicker(1)", "Tick(1)", "NewTimer(1)", "After(1)"} {
		guard(t, "K002", "internal/driver/linux/window_linux.go", "package linux\nimport \"time\"\nvar _ = time."+timer)
		guard(t, "K002", "internal/driver/wayland/session_linux.go", "package wayland\nimport \"time\"\nvar _ = time."+timer)
		guard(t, "K002", "internal/driver/windows/window_windows.go", "package windows\nimport \"time\"\nvar _ = time."+timer)
	}
	guard(t, "K002", "internal/driver/driver.go", "package driver\nimport \"time\"\nvar _ = time.NewTicker(1)")
	guard(t, "K002", "internal/driver/macos/input_darwin.go", "package macos\nimport \"time\"\nvar _ = time.NewTimer(1)")
	if got := Check(t.TempDir(), pollFile, []byte("package driver\nimport \"time\"\nvar _ = time.NewTicker(1)")); len(got["K002"]) != 0 {
		t.Fatal("K002 rejected the poll helper", got["K002"])
	}
	for _, wait := range []string{"<-time.After(d)", "t := time.NewTimer(d); <-t.C", "time.AfterFunc(d, func() {})", "for range time.Tick(d) {}"} {
		guard(t, "K002", "internal/engine/shot.go", "package engine\nimport \"time\"\nfunc (e *execution) shot(d time.Duration) { "+wait+" }")
	}
	const driverImport = "\"github.com/nao1215/kago/internal/driver\""
	for _, call := range []string{"driver.Poll(ctx, d, nil, nil)", "driver.Pause(ctx, d)"} {
		guard(t, "K002", "internal/engine/launch.go", "package engine\nimport (\"context\"; \"time\"; "+driverImport+")\nfunc f(ctx context.Context, d time.Duration) { _ = "+call+" }")
	}
	guard(t, "K002", "internal/engine/launch.go", "package engine\nimport (\"context\"; \"time\"; dev "+driverImport+")\nfunc f(ctx context.Context, d time.Duration) { _ = dev.Pause(ctx, d) }")
	guard(t, "K002", "internal/engine/launch.go", "package engine\nimport (\"context\"; \"time\"; . "+driverImport+")\nfunc f(ctx context.Context, d time.Duration) { _ = Pause(ctx, d) }")
	if got := Check(t.TempDir(), "internal/driver/linux/window_linux.go", []byte("package linux\nimport (\"context\"; \"time\"; "+driverImport+")\nfunc f(ctx context.Context, d time.Duration) { _ = driver.Pause(ctx, d) }")); len(got["K002"]) != 0 {
		t.Fatal("K002 rejected a driver's own wait", got["K002"])
	}
	if got := Check(t.TempDir(), "internal/engine/launch_test.go", []byte("package engine\nimport (\"context\"; \"time\"; "+driverImport+")\nfunc f(ctx context.Context, d time.Duration) { _ = driver.Pause(ctx, d) }")); len(got["K002"]) != 0 {
		t.Fatal("K002 rejected a test's wait", got["K002"])
	}
	for name := range engineTimers {
		if got := Check(t.TempDir(), "internal/engine/wait.go", []byte("package engine\nimport \"time\"\nfunc "+name+"(d time.Duration) { t := time.NewTimer(d); <-t.C }")); len(got["K002"]) != 0 {
			t.Fatal("K002 rejected the timer a spec asks for in", name, got["K002"])
		}
	}
}
func TestCGO(t *testing.T) { rule(t, "K004") }
func TestCGOGuard(t *testing.T) {
	guard(t, "K004", "internal/engine/engine.go", "package engine\nimport \"C\"")
	guard(t, "K004", "internal/driver/macos/sys_darwin.go", "package macos\nimport \"C\"")
}
func TestComments(t *testing.T) { rule(t, "K005") }
func TestCommentsGuard(t *testing.T) {
	for _, s := range []string{"robust", "In conclusion", "日本語", "😀"} {
		guard(t, "K005", "internal/engine/engine.go", "package engine\n// "+s)
	}
}
func TestNames(t *testing.T) { rule(t, "K006") }
func TestNamesGuard(t *testing.T) {
	guard(t, "K006", "internal/engine/engine_more_test.go", "package engine")
	guard(t, "K006", "internal/engine/window_test.go", "package engine")
	guard(t, "K006", integrationDir+"window_more_test.go", "package integration")
	if got := Check(t.TempDir(), integrationDir+"window_test.go", []byte("package integration")); len(got["K006"]) != 0 {
		t.Fatal("K006 rejected an end-to-end test named after its area", got["K006"])
	}
	for _, name := range []string{"TestKeymap_LendsSpareKeys", "FuzzParse_Spec", "BenchmarkCompare_Large"} {
		guard(t, "K006", integrationDir+"window_test.go", "package integration\nfunc "+name+"() {}")
	}
	if got := Check(t.TempDir(), integrationDir+"window_test.go", []byte("package integration\nfunc TestKeymapLendsSpareKeys() {}\nfunc ExampleCompare_large() {}\nfunc (s suite) Test_helper() {}\nfunc helper_name() {}")); len(got["K006"]) != 0 {
		t.Fatal("K006 rejected a CamelCase test, an example suffix, a method or a helper", got["K006"])
	}
}
func TestDocs(t *testing.T) { rule(t, "K007") }
func TestDocsGuard(t *testing.T) {
	guard(t, "K007", "internal/engine/engine.go", "package engine\n// Wrong name.\nfunc Export(){}")
	guard(t, "K007", "internal/engine/engine.go", "package engine\n// Box holds a value.\ntype Box[T any] struct{ Value T }")
	generic := "package engine\n// Keep returns v.\nfunc Keep[T any](v T) T { return v }\n// Box holds a value.\ntype Box[T any] struct {\n\t// Value is the value.\n\tValue T\n}"
	if got := Check(t.TempDir(), "internal/engine/engine.go", []byte(generic)); len(got["K007"]) != 0 {
		t.Fatal("K007 asked a type parameter for a doc comment", got["K007"])
	}
}

func TestExplainHint(t *testing.T) { rule(t, "K019") }
func TestExplainHintGuard(t *testing.T) {
	guard(t, "K019", "internal/engine/engine.go", "package engine\nconst hint = \"see kago explain KGO4003\"")
}

func TestDecisionTests(t *testing.T) {
	if issues := CheckDecisionTests(Decisions, os.DirFS(".")); len(issues) > 0 {
		t.Fatal(issues)
	}
}
func TestDecisionTestsGuard(t *testing.T) {
	decisions := append([]Decision(nil), Decisions...)
	decisions = append(decisions, Decision{ID: "K999", Tests: "TestDoesNotExist"})
	if len(CheckDecisionTests(decisions, os.DirFS("."))) == 0 {
		t.Fatal("missing decision test accepted")
	}
}

func TestArchitectureContract(t *testing.T) {
	root := repository(t)
	tmp := t.TempDir()
	for _, name := range []string{".go-arch-lint.yml", "go.mod", "go.sum"} {
		// #nosec G304 -- The path is inside the repository scan or a test-owned directory.
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		// #nosec G703 -- The names are a fixed list copied into a test-owned temporary directory.
		if err := os.WriteFile(filepath.Join(tmp, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{"internal/spec/spec.go": "package spec\n", "internal/engine/engine.go": "package engine\n", "internal/driver/linux/linux.go": "package linux\n", "internal/process/process.go": "package process\n", "internal/dev/testapp/main.go": "package main\n", "internal/dev/integration/integration.go": "package integration\n", "internal/dev/hygiene/hygiene.go": "package hygiene\n"}
	write := func(path, data string) {
		target := filepath.Join(tmp, path)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		// #nosec G703 -- The fixture paths are fixed names inside the test-owned temporary directory.
		if err := os.WriteFile(target, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range files {
		write(path, data)
	}
	// The linter is built first, as make lint builds it: on a cold module
	// cache, downloading and compiling it takes longer than a check may.
	bin := filepath.Join(t.TempDir(), "go-arch-lint")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build, cancelBuild := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancelBuild()
	if out, err := process.Run(build, root, os.Environ(), "go", "build", "-modfile=tools/go.mod", "-o", bin, "github.com/fe3dback/go-arch-lint"); err != nil {
		t.Fatalf("build go-arch-lint: %v\n%s", err, out)
	}
	run := func() ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		return process.Run(ctx, tmp, os.Environ(), bin, "check")
	}
	write("internal/dev/testapp/main.go", "package main\nimport _ \"github.com/nao1215/kago/internal/process\"\n")
	if out, err := run(); err != nil {
		t.Fatalf("valid fixture rejected: %v\n%s", err, out)
	}
	for path, dep := range map[string]string{"internal/spec/spec.go": "engine", "internal/engine/engine.go": "driver/linux", "internal/dev/testapp/main.go": "engine", "internal/dev/integration/integration.go": "process", "internal/dev/hygiene/hygiene.go": "driver/linux"} {
		write(path, "package "+filepath.Base(filepath.Dir(path))+"\nimport _ \"github.com/nao1215/kago/internal/"+dep+"\"\n")
		out, err := run()
		if err == nil || !strings.Contains(strings.ToLower(string(out)), "depend") {
			t.Fatalf("%s importing %s not rejected: %v\n%s", path, dep, err, out)
		}
		write(path, files[path])
	}
}

// TestDepguardContract runs golangci-lint's depguard with the repository
// configuration; make lint sets KAGO_LINT_TOOLS=1 so a missing linter fails.
func TestDepguardContract(t *testing.T) {
	if err := process.CheckExecutable("golangci-lint"); err != nil {
		if os.Getenv("KAGO_LINT_TOOLS") == "1" {
			t.Fatal(err)
		}
		t.Skip("golangci-lint is not installed; make lint runs this test")
	}
	root := repository(t)
	tmp := t.TempDir()
	// #nosec G304 -- The configuration path is fixed inside the repository.
	config, err := os.ReadFile(filepath.Join(root, ".golangci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{".golangci.yml": string(config), "go.mod": "module github.com/nao1215/kago\n\ngo 1.26\n", "internal/process/process.go": "package process\nimport _ \"os/exec\"\n"}
	for path, data := range files {
		target := filepath.Join(tmp, path)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		// #nosec G703 -- The fixture paths are fixed names inside the test-owned temporary directory.
		if err := os.WriteFile(target, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	run := func() ([]byte, error) {
		return process.Run(ctx, tmp, os.Environ(), "golangci-lint", "run", "--enable-only", "depguard", "./...")
	}
	if out, err := run(); err != nil {
		t.Fatalf("process owner rejected: %v\n%s", err, out)
	}
	if err := os.MkdirAll(filepath.Join(tmp, "internal/engine"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "internal/engine/engine.go"), []byte("package engine\nimport _ \"os/exec\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := run(); err == nil || !strings.Contains(string(out), "os/exec") {
		t.Fatalf("os/exec outside the process owner not rejected: %v\n%s", err, out)
	}
}

func TestSizeLimits(t *testing.T) { rule(t, "K024") }
func TestSizeLimitsGuard(t *testing.T) {
	for _, limit := range []string{"8192", "32_000_000"} {
		guard(t, "K024", "internal/driver/linux/capture_linux.go", "package linux\nfunc ok(w int) bool { return w <= "+limit+" }")
		guard(t, "K024", "internal/driver/driver.go", "package driver\nconst side = "+limit)
	}
}

func TestPlatformWiring(t *testing.T) { rule(t, "K025") }
func TestPlatformWiringGuard(t *testing.T) {
	for _, family := range driverFamilies {
		for _, dir := range family.dirs {
			imp := importPath(dir)
			for _, header := range []string{"", "//go:build e2e\n\n", "//go:build " + family.goos + " || freebsd\n\n", "//go:build e2e && (linux || windows)\n\n"} {
				guard(t, "K025", "internal/cli/cli.go", header+"package cli\nimport _ \""+imp+"\"\n")
			}
			for path, header := range map[string]string{"internal/cli/platform_" + family.goos + ".go": "", "internal/dev/integration/integration.go": "//go:build e2e && " + family.goos + "\n\n"} {
				if got := Check(t.TempDir(), path, []byte(header+"package cli\nimport _ \""+imp+"\"\n")); len(got["K025"]) != 0 {
					t.Fatal("K025 rejected a file of its system", path, got["K025"])
				}
			}
		}
	}
	// A Linux file importing the Windows driver is still wired wrong.
	guard(t, "K025", "internal/cli/platform_linux.go", "package cli\nimport _ \""+importPath("internal/driver/windows/")+"\"\n")
}

// TestDriverFamiliesGuard proves that a new driver directory left out of
// its system's family, and a listed one that is gone or builds elsewhere,
// fail K002 and K025 instead of escaping both.
func TestDriverFamiliesGuard(t *testing.T) {
	files := fstest.MapFS{
		"internal/driver/driver.go":                   {},
		"internal/driver/linux/linux_linux.go":        {},
		"internal/driver/linux/linux_linux_test.go":   {},
		"internal/driver/wlroots/session_linux.go":    {},
		"internal/driver/darwin/darwin_darwin.go":     {},
		"internal/driver/portable/portable.go":        {},
		"internal/driver/portable/portable_linux.go":  {},
		"internal/driver/empty/README":                {},
		"internal/driver/win/session_windows.go":      {},
		"internal/driver/win/session_windows_test.go": {},
	}
	issues := CheckDriverFamily(files, "linux", []string{"internal/driver/linux/", "internal/driver/wlroots/"})
	if len(issues) != 0 {
		t.Fatal("the matching list rejected:", issues)
	}
	issues = CheckDriverFamily(files, "linux", []string{"internal/driver/linux/", "internal/driver/portable/"})
	if len(issues) != 2 || !strings.HasPrefix(issues[0], "internal/driver/wlroots/ ") || !strings.HasPrefix(issues[1], "internal/driver/portable/ ") {
		t.Fatal("a missing or wrong entry accepted:", issues)
	}
	if issues := CheckDriverFamily(files, "windows", []string{"internal/driver/win/"}); len(issues) != 0 {
		t.Fatal("the matching Windows list rejected:", issues)
	}
	if issues := CheckDriverFamily(files, "windows", nil); len(issues) != 1 || !strings.HasPrefix(issues[0], "internal/driver/win/ holds only windows files") {
		t.Fatal("a Windows driver missing from its family accepted:", issues)
	}
}

// TestScanOutsideRepository proves that a missing repository file is reported
// under its rule and a failed go list stops the scan, instead of either
// passing silently.
func TestScanOutsideRepository(t *testing.T) {
	all, err := Scan(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "go list") {
		t.Fatalf("want the go list failure, got %v", err)
	}
	for _, id := range []string{"K008", "K012", "K015", "K022", "K023"} {
		if len(all[id]) == 0 {
			t.Errorf("%s: missing input not reported; got %v", id, all)
		}
	}
}

func TestFormat(t *testing.T) {
	d := Decisions[0]
	got := Format(d.ID, []string{"a.go: first", "b.go: second"})
	for _, want := range []string{d.ID + " " + d.Name + ": a.go: first\nb.go: second\n", "Reason: " + d.Reason + "\n", "Fix: " + d.Fix + "\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	if got := Format("K000", []string{"x"}); got != "" {
		t.Fatalf("unknown rule formatted as %q", got)
	}
}

// TestBlankApproved names exactly the shots that declare allow_blank, also
// inside a repeat, so scan-shots still reports every other uniform image.
func TestBlankApproved(t *testing.T) {
	source := "version: '1'\napp: {command: app, size: [8, 8]}\nscenarios:\n  - name: start\n    steps:\n      - shot: {name: empty, allow_blank: true}\n      - shot: painted\n      - repeat: {count: 2, steps: [{shot: {name: again, allow_blank: true}}]}\n"
	suite, err := spec.Parse("blank.kago.yaml", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	got := BlankApproved(suite)
	if len(got) != 2 || !got["start/empty"] || !got["start/again"] || got["start/painted"] {
		t.Fatal("allow_blank shots:", got)
	}
}
