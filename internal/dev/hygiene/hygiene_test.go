package hygiene

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nao1215/kago/internal/process"
)

func repository(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}
func rule(t *testing.T, id string) {
	t.Helper()
	all, err := Scan(repository(t))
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
	guard(t, "K001", "internal/engine/engine.go", "package engine\nimport _ \"github.com/nao1215/kago/internal/driver/linux\"\n")
}
func TestSleep(t *testing.T) { rule(t, "K002") }
func TestSleepGuard(t *testing.T) {
	guard(t, "K002", "internal/engine/engine.go", "package engine\nimport clock \"time\"\nfunc f(){clock.Sleep(1)}")
	for _, timer := range []string{"NewTicker(1)", "Tick(1)", "NewTimer(1)", "After(1)"} {
		guard(t, "K002", "internal/driver/linux/window_linux.go", "package linux\nimport \"time\"\nvar _ = time."+timer)
	}
	if got := Check(t.TempDir(), pollFile, []byte("package linux\nimport \"time\"\nvar _ = time.NewTicker(1)")); len(got["K002"]) != 0 {
		t.Fatal("K002 rejected the poll helper", got["K002"])
	}
}
func TestExec(t *testing.T) { rule(t, "K003") }
func TestExecGuard(t *testing.T) {
	guard(t, "K003", "internal/engine/engine.go", "package engine\nimport _ \"os/exec\"")
}
func TestCGO(t *testing.T) { rule(t, "K004") }
func TestCGOGuard(t *testing.T) {
	guard(t, "K004", "internal/engine/engine.go", "package engine\nimport \"C\"")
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
}
func TestDocs(t *testing.T) { rule(t, "K007") }
func TestDocsGuard(t *testing.T) {
	guard(t, "K007", "internal/engine/engine.go", "package engine\n// Wrong name.\nfunc Export(){}")
}

func TestEngineDefaults(t *testing.T) { rule(t, "K017") }
func TestEngineDefaultsGuard(t *testing.T) {
	guard(t, "K017", "internal/engine/engine.go", "package engine\nimport clock \"time\"\nfunc f() clock.Duration { return 30 * clock.Second }")
}

func TestAtomicOutput(t *testing.T) { rule(t, "K018") }
func TestAtomicOutputGuard(t *testing.T) {
	guard(t, "K018", "internal/engine/report.go", "package engine\nimport \"os\"\nfunc save(p string) error { return os.WriteFile(p, nil, 0600) }")
}

func TestExplainHint(t *testing.T) { rule(t, "K019") }
func TestExplainHintGuard(t *testing.T) {
	guard(t, "K019", "internal/engine/engine.go", "package engine\nconst hint = \"see kago explain KGO4003\"")
}

func TestValueRules(t *testing.T) { rule(t, "K020") }
func TestValueRulesGuard(t *testing.T) {
	for _, body := range []string{"s.Times > 2", "s.Repeat.Count >= 1001", "s.Window != \"active\"", "a.Size[0] < -1"} {
		guard(t, "K020", "internal/engine/spec.go", "package engine\nfunc validateStep(s Step, a App) bool { return "+body+" }")
	}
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
	files := map[string]string{"internal/engine/engine.go": "package engine\n", "internal/driver/linux/linux.go": "package linux\n"}
	for path, data := range files {
		target := filepath.Join(tmp, path)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	run := func() ([]byte, error) {
		return process.Run(ctx, tmp, os.Environ(), "go", "tool", "-modfile="+filepath.Join(root, "tools/go.mod"), "go-arch-lint", "check")
	}
	if out, err := run(); err != nil {
		t.Fatalf("valid fixture rejected: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(tmp, "internal/engine/engine.go"), []byte("package engine\nimport _ \"github.com/nao1215/kago/internal/driver/linux\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := run()
	if err == nil || !strings.Contains(strings.ToLower(string(out)), "depend") {
		t.Fatalf("forbidden import not rejected: %v\n%s", err, out)
	}
}

func TestSizeLimits(t *testing.T) { rule(t, "K024") }
func TestSizeLimitsGuard(t *testing.T) {
	for _, limit := range []string{"8192", "32_000_000"} {
		guard(t, "K024", "internal/driver/linux/capture_linux.go", "package linux\nfunc ok(w int) bool { return w <= "+limit+" }")
	}
}

func TestPlatformWiring(t *testing.T) { rule(t, "K025") }
func TestPlatformWiringGuard(t *testing.T) {
	for _, header := range []string{"", "//go:build e2e\n\n", "//go:build linux || darwin\n\n"} {
		guard(t, "K025", "internal/cli/cli.go", header+"package cli\nimport _ \""+linuxDriver+"\"\n")
	}
	for path, header := range map[string]string{"internal/cli/platform_linux.go": "", "internal/dev/integration/integration.go": "//go:build e2e && linux\n\n"} {
		if got := Check(t.TempDir(), path, []byte(header+"package cli\nimport _ \""+linuxDriver+"\"\n")); len(got["K025"]) != 0 {
			t.Fatal("K025 rejected a Linux-only file", path, got["K025"])
		}
	}
}
